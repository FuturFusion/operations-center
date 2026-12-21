package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"path"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/expr-lang/expr"
	"github.com/google/uuid"
	"github.com/lxc/incus-os/incus-osd/api/images"
	"github.com/lxc/incus-os/incus-osd/manifests"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/lifecycle"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/expropts"
	"github.com/FuturFusion/operations-center/internal/util/iox"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/shared/api"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

const (
	defaultFetchLimit       = 10
	defaultLatestLimit      = 3
	defaultPendingGraceTime = 24 * time.Hour
)

// standaloneMemberID is the member ID of a server that is not clustered.
const standaloneMemberID = 1

type updateService struct {
	repo               provisioning.UpdateRepo
	filesRepo          provisioning.UpdateFilesRepo
	source             provisioning.UpdateSourcePort
	serverSvc          provisioning.ServerService
	fileTargets        provisioning.UpdateFileTargetPort
	latestLimit        int
	pendingGracePeriod time.Duration

	// refreshing holds the updates whose files this member refreshes.
	refreshing *sync.Map
}

var _ provisioning.UpdateService = &updateService{}

type Option func(service *updateService)

func WithLatestLimit(limit int) Option {
	return func(service *updateService) {
		service.latestLimit = limit
	}
}

// WithFileTargets lets other cluster members manage the update files they store.
func WithFileTargets(fileTargets provisioning.UpdateFileTargetPort) Option {
	return func(service *updateService) {
		service.fileTargets = fileTargets
	}
}

func WithPendingGracePeriod(pendingGracePeriod time.Duration) Option {
	return func(service *updateService) {
		service.pendingGracePeriod = pendingGracePeriod
	}
}

func (s *updateService) SetServerService(serverSvc provisioning.ServerService) {
	s.serverSvc = serverSvc
}

func New(repo provisioning.UpdateRepo, filesRepo provisioning.UpdateFilesRepo, source provisioning.UpdateSourcePort, serverSvc provisioning.ServerService, opts ...Option) *updateService {
	service := &updateService{
		repo:               repo,
		filesRepo:          filesRepo,
		source:             source,
		serverSvc:          serverSvc,
		latestLimit:        defaultLatestLimit,
		pendingGracePeriod: defaultPendingGraceTime,
		refreshing:         &sync.Map{},
	}

	for _, opt := range opts {
		opt(service)
	}

	// Register for the UpdatesValidateSignal to validate the updates filter
	// expression and the updates file filter expression.
	// The way through signals is chosen here to prevent a dependency cycle
	// between the config and the provisioning package.
	listenerKey := uuid.New().String()
	lifecycle.UpdatesValidateSignal.AddListenerWithErr(service.validateUpdatesConfig, listenerKey)
	runtime.AddCleanup(service, func(listenerKey string) {
		lifecycle.UpdatesValidateSignal.RemoveListener(listenerKey)
	}, listenerKey)

	return service
}

func (s updateService) CreateFromArchive(ctx context.Context, tarReader *tar.Reader) (uuid.UUID, error) {
	update, err := s.filesRepo.CreateFromArchive(ctx, tarReader)
	if err != nil {
		return uuid.UUID{}, err
	}

	update.Status = api.UpdateStatusReady

	update.MemberID, err = s.localMemberID(ctx)
	if err != nil {
		return uuid.UUID{}, errors.Join(err, s.filesRepo.Delete(ctx, *update))
	}

	err = update.Validate()
	if err != nil {
		return uuid.UUID{}, errors.Join(fmt.Errorf("Validate update: %w", err), s.filesRepo.Delete(ctx, *update))
	}

	err = transaction.Do(ctx, func(ctx context.Context) error {
		// The update might be stored by another cluster member already.
		_, err := s.repo.GetByUUID(ctx, update.UUID)
		if err == nil {
			return domain.NewErrorf(domain.ErrConstraintViolation, "", "Update %q exists already", update.UUID.String()).
				WithDetail("update", update.UUID.String())
		}

		if !errors.Is(err, domain.ErrNotFound) {
			return err
		}

		err = s.repo.Upsert(ctx, *update)
		if err != nil {
			return fmt.Errorf("Failed to persist the update from archive in the repository: %w", err)
		}

		err = s.repo.AssignChannels(ctx, update.UUID, update.Channels)
		if err != nil {
			return fmt.Errorf("Failed to assign default channel to update from archive in repository: %w", err)
		}

		return nil
	})
	if err != nil {
		return uuid.UUID{}, errors.Join(err, s.filesRepo.Delete(ctx, *update))
	}

	return update.UUID, nil
}

// Cleanup removes all updates that are not protected. An update is protected
// if a server uses or installs its version or if it was uploaded. Refresh
// cannot restore such updates. Pending updates are kept during the grace period.
func (s updateService) Cleanup(ctx context.Context) error {
	localMemberID, err := s.localMemberID(ctx)
	if err != nil {
		return err
	}

	// Select and delete the updates in one transaction. Otherwise an update that
	// becomes protected in between is lost.
	var removed provisioning.Updates
	err = transaction.Do(ctx, func(ctx context.Context) error {
		// Do retries this function. Start each attempt with an empty list.
		removed = nil

		servers, err := s.serverSvc.GetAll(ctx)
		if err != nil {
			return fmt.Errorf("Failed to get all servers during cleanup: %w", err)
		}

		updateVersionsInUse := versionsInUse(servers)

		updates, err := s.repo.GetAll(ctx)
		if err != nil {
			return fmt.Errorf("Failed to get all updates during cleanup: %w", err)
		}

		for _, update := range updates {
			// Refresh might still download this update. Without the files already
			// downloaded, the update would become ready with missing files.
			if update.Status == api.UpdateStatusPending && !s.isPendingExpired(update) {
				continue
			}

			if updateVersionsInUse[update.Version] || update.IsUploaded() {
				continue
			}

			err = s.repo.DeleteByUUID(ctx, update.UUID)
			if err != nil {
				return fmt.Errorf("Failed to delete update %v: %w", update.UUID, err)
			}

			removed = append(removed, update)
		}

		return nil
	})
	if err != nil {
		return err
	}

	// The updates are gone from the DB. Delete their files, even if the client
	// closed the connection.
	ctx = logger.DetachedContext(ctx)

	var errs []error
	for _, update := range removed {
		err = s.deleteFiles(ctx, localMemberID, update)
		if err != nil {
			errs = append(errs, fmt.Errorf("Failed to remove files of update %q: %w", update.UUID.String(), err))
		}
	}

	err = errors.Join(errs...)
	if err != nil {
		return fmt.Errorf("Failed to cleanup: %w", err)
	}

	return nil
}

// isPendingExpired reports whether the grace period of the pending update is over.
func (s updateService) isPendingExpired(update provisioning.Update) bool {
	return time.Since(update.LastUpdated) > s.pendingGracePeriod
}

// versionsInUse returns the versions used by the servers. The OS and the
// applications can have different versions, since they are updated separately.
// A staged OS version is in use, since the next reboot activates it. A
// triggered version is in use, since the server downloads its files.
func versionsInUse(servers provisioning.Servers) map[string]bool {
	versions := make(map[string]bool, len(servers))
	for _, server := range servers {
		versions[server.VersionData.OS.Version] = true
		versions[server.VersionData.OS.VersionNext] = true

		for _, application := range server.VersionData.Applications {
			versions[application.Version] = true
		}

		// The server reports a triggered version only after it is staged or installed.
		triggered := server.StatusInternal.Update.TriggeredUpdate()
		if triggered != nil {
			versions[triggered.OS] = true

			for _, version := range triggered.Applications {
				versions[version] = true
			}
		}
	}

	// Servers without a staged OS version report an empty version.
	delete(versions, "")

	return versions
}

// CleanupAll removes all updates, including the protected ones.
func (s updateService) CleanupAll(ctx context.Context) error {
	// Since we are going to delete all the updates anyway and because this
	// method is intended to be an escape hatch, which should also work, if
	// the disk is completely full and therefore writes to the DB would likely fail,
	// the updates are removed first and only after the DB is updated.
	err := s.filesRepo.CleanupAll(ctx)
	if err != nil {
		return fmt.Errorf("Failed to cleanup: %w", err)
	}

	if s.fileTargets != nil {
		err = s.fileTargets.DeleteAllFiles(ctx)
		if err != nil {
			return fmt.Errorf("Failed to cleanup on the other cluster members: %w", err)
		}
	}

	err = transaction.Do(ctx, func(ctx context.Context) error {
		updates, err := s.repo.GetAll(ctx)
		if err != nil {
			return fmt.Errorf("Failed to get all updates during cleanup: %w", err)
		}

		for _, update := range updates {
			err = s.repo.DeleteByUUID(ctx, update.UUID)
			if err != nil {
				return fmt.Errorf("Failed to delete update %v: %w", update.UUID, err)
			}
		}

		return nil
	})
	if err != nil {
		return err
	}

	return nil
}

// Prune ensures, that incomplete updates are removed and with this sets a clean
// stage for a subsequent refresh. Prune is normally only called on startup
// of the service.
// Prune removes the following updates:
//
//   - Updates, that are in pending state (most likely caused by shutdown of
//     the service or network interrupts while a refresh operation has been in
//     process.
//   - Updates in ready state, where files are missing (most likely caused
//     by a restore of the application's backuped state by IncusOS.
func (s updateService) Prune(ctx context.Context) error {
	localMemberID, err := s.localMemberID(ctx)
	if err != nil {
		return err
	}

	updates, err := s.repo.GetAll(ctx)
	if err != nil {
		return fmt.Errorf("Failed to get all updates during prune: %w", err)
	}

	// memberOf returns the ID of the member storing update.
	memberOf := func(update provisioning.Update) int64 {
		if s.isLocal(localMemberID, update) {
			return localMemberID
		}

		return update.MemberID
	}

	readyByMember := map[int64]provisioning.Updates{}
	for _, update := range updates {
		if update.Status == api.UpdateStatusReady {
			readyByMember[memberOf(update)] = append(readyByMember[memberOf(update)], update)
		}
	}

	// Each member checks the files of the updates it stores.
	incomplete := map[uuid.UUID]bool{}
	for memberID, memberUpdates := range readyByMember {
		var incompleteUUIDs []uuid.UUID
		if memberID == localMemberID {
			incompleteUUIDs, err = s.CheckLocalFiles(ctx, memberUpdates)
		} else {
			incompleteUUIDs, err = s.fileTargets.CheckFiles(ctx, memberID, memberUpdates)
		}

		if errors.Is(err, domain.ErrUnavailable) {
			slog.WarnContext(ctx, "Skipping the ready updates of an unreachable cluster member during prune", slog.Int64("member", memberID), logger.Err(err))
			continue
		}

		if err != nil {
			return fmt.Errorf("Failed to check the files of the updates during prune: %w", err)
		}

		for _, id := range incompleteUUIDs {
			incomplete[id] = true
		}
	}

	var removed provisioning.Updates
	err = transaction.Do(ctx, func(ctx context.Context) error {
		// Do retries this function. Start each attempt with an empty list.
		removed = nil

		for _, update := range updates {
			// Pending updates are pruned even on unreachable members, which delete the files on their next startup.
			if update.Status != api.UpdateStatusPending && !incomplete[update.UUID] {
				continue
			}

			err = s.repo.DeleteByUUID(ctx, update.UUID)
			if err != nil {
				return fmt.Errorf("Failed to delete update %v: %w", update.UUID, err)
			}

			removed = append(removed, update)
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("Failed to prune pending updates: %w", err)
	}

	var errs []error
	for _, update := range removed {
		err = s.deleteFiles(ctx, localMemberID, update)
		if err != nil {
			errs = append(errs, fmt.Errorf("Failed to remove files of update %q: %w", update.UUID.String(), err))
		}
	}

	err = errors.Join(errs...)
	if err != nil {
		return fmt.Errorf("Failed to prune pending updates: %w", err)
	}

	return nil
}

// CheckLocalFiles returns the updates whose files on this member are missing or incomplete.
func (s updateService) CheckLocalFiles(ctx context.Context, updates provisioning.Updates) ([]uuid.UUID, error) {
	var incomplete []uuid.UUID
	for _, update := range updates {
		for _, updateFile := range update.Files {
			rc, size, err := s.filesRepo.Get(ctx, update, updateFile.Filename)
			if rc != nil {
				_ = rc.Close()
			}

			if err != nil || updateFile.Size != size {
				// TODO: currently, we only check if the file exist and the file size
				// matches. We could be extra careful and also check if the hash
				// is correct, but this would be significantly slower and would
				// cause startup of the daemon to be significantly slower.
				incomplete = append(incomplete, update.UUID)
				break
			}
		}
	}

	return incomplete, nil
}

// RefreshLocalFiles downloads any missing files and the manifest of the update id stored on this member and deletes the files it no longer needs.
func (s updateService) RefreshLocalFiles(ctx context.Context, id uuid.UUID) error {
	_, running := s.refreshing.LoadOrStore(id, true)
	if running {
		return provisioning.ErrRefreshRunning
	}

	defer s.refreshing.Delete(id)

	update, err := s.repo.GetByUUID(ctx, id)
	if err != nil {
		return err
	}

	err = s.filesRepo.PruneFiles(ctx, *update)
	if err != nil {
		return fmt.Errorf("Failed to delete the files update %s no longer needs: %w", update.UUID, err)
	}

	err = s.downloadMissingFiles(ctx, *update)
	if err != nil {
		return err
	}

	// Fetch the manifest with the same rule as the leader. A failure only logs
	// a warning.
	if config.GetUpdates().Source != "" {
		s.storeManifest(ctx, *update)
	}

	return nil
}

// localMemberID returns the ID of this member.
func (s updateService) localMemberID(ctx context.Context) (int64, error) {
	if s.fileTargets == nil {
		return standaloneMemberID, nil
	}

	return s.fileTargets.LocalMemberID(ctx)
}

// isLocal reports whether update is stored on this member.
func (s updateService) isLocal(localMemberID int64, update provisioning.Update) bool {
	return s.fileTargets == nil || update.MemberID == localMemberID
}

// deleteFiles deletes the files of update on the member storing them. An unreachable member deletes them on its next startup.
func (s updateService) deleteFiles(ctx context.Context, localMemberID int64, update provisioning.Update) error {
	if s.isLocal(localMemberID, update) {
		return s.filesRepo.Delete(ctx, update)
	}

	err := s.fileTargets.DeleteFiles(ctx, update)
	if errors.Is(err, domain.ErrUnavailable) {
		slog.WarnContext(ctx, "Failed to delete the files of an update on its file target", slog.String("update", update.UUID.String()), logger.Err(err))
		return nil
	}

	return err
}

// getFile returns a file of update from the member storing it.
func (s updateService) getFile(ctx context.Context, update provisioning.Update, filename string) (io.ReadCloser, int, error) {
	localMemberID, err := s.localMemberID(ctx)
	if err != nil {
		return nil, 0, err
	}

	if s.isLocal(localMemberID, update) {
		return s.filesRepo.Get(ctx, update, filename)
	}

	return s.fileTargets.GetFile(ctx, update, filename)
}

func (s updateService) GetAll(ctx context.Context) (provisioning.Updates, error) {
	updates, err := s.repo.GetAll(ctx)
	if err != nil {
		return nil, err
	}

	sort.Sort(updates)

	return updates, nil
}

func (s updateService) GetAllUUIDs(ctx context.Context) ([]uuid.UUID, error) {
	return s.repo.GetAllUUIDs(ctx)
}

func (s updateService) GetAllWithFilter(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
	var err error
	var updates provisioning.Updates

	if filter.UUID == nil && filter.Origin == nil && filter.Status == nil && filter.Channel == nil {
		updates, err = s.repo.GetAll(ctx)
	} else {
		if filter.Channel != nil {
			updates, err = s.repo.GetUpdatesByAssignedChannelName(ctx, *filter.Channel, filter)
		} else {
			updates, err = s.repo.GetAllWithFilter(ctx, filter)
		}
	}

	if err != nil {
		return nil, err
	}

	if filter.UpstreamChannel != nil {
		n := 0
		for i := range updates {
			if !slices.Contains(updates[i].UpstreamChannels, *filter.UpstreamChannel) {
				continue
			}

			updates[n] = updates[i]
			n++
		}

		updates = updates[:n]
	}

	sort.Sort(updates)

	return updates, nil
}

func (s updateService) GetByUUID(ctx context.Context, id uuid.UUID) (*provisioning.Update, error) {
	return s.repo.GetByUUID(ctx, id)
}

func (s updateService) GetAllUUIDsWithFilter(ctx context.Context, filter provisioning.UpdateFilter) ([]uuid.UUID, error) {
	if filter == (provisioning.UpdateFilter{}) {
		updateIDs, err := s.repo.GetAllUUIDs(ctx)
		if err != nil {
			return nil, err
		}

		return updateIDs, nil
	}

	updates, err := s.GetAllWithFilter(ctx, filter)
	if err != nil {
		return nil, err
	}

	updateIDs := make([]uuid.UUID, 0, len(updates))
	for _, update := range updates {
		updateIDs = append(updateIDs, update.UUID)
	}

	return updateIDs, nil
}

func (s updateService) GetUpdatesByAssignedChannelName(ctx context.Context, channelName string) (provisioning.Updates, error) {
	updates, err := s.repo.GetUpdatesByAssignedChannelName(ctx, channelName)
	if err != nil {
		return nil, fmt.Errorf("Failed to get updates by channel %q: %w", channelName, err)
	}

	return updates, err
}

func (s updateService) Update(ctx context.Context, update provisioning.Update) error {
	err := update.Validate()
	if err != nil {
		return fmt.Errorf("Failed to validate update: %w", err)
	}

	return transaction.Do(ctx, func(ctx context.Context) error {
		err = s.repo.AssignChannels(ctx, update.UUID, update.Channels)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return domain.NewErrorf(domain.ErrNotFound, "", "Update %q can not be assigned to the channels %v, at least one of them does not exist", update.UUID.String(), update.Channels).
					WithHintf("Create the channel first or assign the update to an existing channel.").
					WithDetail("update", update.UUID.String()).
					WithDetail("channels", strings.Join(update.Channels, ", ")).
					WithCause(err)
			}

			return fmt.Errorf("Failed to assign channels %v to update %q: %w", update.Channels, update.UUID.String(), err)
		}

		err = s.repo.Upsert(ctx, update)
		if err != nil {
			return fmt.Errorf("Failed to update the update %q: %w", update.UUID.String(), err)
		}

		return nil
	})
}

func (s updateService) GetChangelog(ctx context.Context, currentID uuid.UUID, priorID uuid.UUID, architecture images.UpdateFileArchitecture) (api.UpdateChangelog, error) {
	if currentID == priorID {
		// There are no changes when comparing update with it self.
		return api.UpdateChangelog{}, nil
	}

	current, err := s.GetByUUID(ctx, currentID)
	if err != nil {
		return api.UpdateChangelog{}, fmt.Errorf("Failed to get current update %q: %w", currentID.String(), err)
	}

	prior := &provisioning.Update{}
	if priorID != uuid.Nil {
		prior, err = s.GetByUUID(ctx, priorID)
		if err != nil {
			return api.UpdateChangelog{}, fmt.Errorf("Failed to get prior update %q: %w", priorID.String(), err)
		}

		if current.Version < prior.Version {
			return api.UpdateChangelog{}, domain.NewValidationErrf("Version of current update %q (%s) is not after version of prior update %q (%s)", currentID.String(), current.Version, priorID.String(), prior.Version)
		}
	}

	changelog := api.UpdateChangelog{
		CurrentVersion: current.Version,
		PriorVersion:   prior.Version,
		Components:     map[string]images.ChangelogEntries{},
	}

	for _, f := range current.Files {
		if f.Type != images.UpdateFileTypeImageManifest {
			continue
		}

		parts := strings.Split(f.Filename, "/")
		if len(parts) != 2 {
			// invalid filename
			continue
		}

		archName := images.UpdateFileArchitecture(parts[0])
		componentName := strings.TrimSuffix(parts[1], ".manifest.json.gz")         // Trim the filename extension.
		componentName = strings.Replace(componentName, "_"+current.Version, "", 1) // Trim any version string.

		if archName != architecture {
			continue
		}

		var currentManifest manifests.IncusOSManifest
		var priorManifest manifests.IncusOSManifest

		err = s.readManifest(ctx, *current, f.Filename, &currentManifest)
		if err != nil {
			return api.UpdateChangelog{}, fmt.Errorf("Failed to read manifest of component %q for current update %q (%s): %w", componentName, currentID.String(), current.Version, err)
		}

		if priorID != uuid.Nil {
			// Replace the version string, if any, in the filename to use the previous version.
			priorFilename := strings.Replace(f.Filename, "_"+current.Version, "_"+prior.Version, 1)

			err = s.readManifest(ctx, *prior, priorFilename, &priorManifest)
			if err != nil {
				slog.WarnContext(ctx, "Failed to read prior manifest", slog.String("update_id", priorID.String()), slog.String("update_version", prior.Version), slog.String("filename", priorFilename), logger.Err(err))
			}
		}

		diff := manifests.Diff(priorManifest, currentManifest)
		if len(diff.Added) > 0 || len(diff.Updated) > 0 || len(diff.Removed) > 0 {
			changelog.Components[componentName] = diff
		}
	}

	return changelog, nil
}

func (s updateService) readManifest(ctx context.Context, update provisioning.Update, filename string, manifest *manifests.IncusOSManifest) (err error) {
	var manifestFileGz io.ReadCloser

	manifestFileGz, _, err = s.getFile(ctx, update, filename)
	if err != nil {
		return err
	}

	defer func() {
		closeErr := manifestFileGz.Close()
		err = errors.Join(err, closeErr)
	}()

	manifestFile, err := gzip.NewReader(manifestFileGz)
	if err != nil {
		return err
	}

	defer func() {
		closeErr := manifestFile.Close()
		err = errors.Join(err, closeErr)
	}()

	err = json.NewDecoder(manifestFile).Decode(manifest)
	if err != nil {
		return err
	}

	return nil
}

func (s updateService) GetChangelogByChannel(ctx context.Context, currentUUID uuid.UUID, channelName string, upstream bool, architecture images.UpdateFileArchitecture) (api.UpdateChangelog, error) {
	updateFilter := provisioning.UpdateFilter{}
	if upstream {
		updateFilter.UpstreamChannel = new(channelName)
	} else {
		updateFilter.Channel = new(channelName)
	}

	updates, err := s.GetAllWithFilter(ctx, updateFilter)
	if err != nil {
		return api.UpdateChangelog{}, fmt.Errorf("Failed to get updates: %w", err)
	}

	sort.Sort(updates)

	foundCurrent := false
	var currentVersion string
	var priorUUID uuid.UUID
	for _, update := range updates {
		if update.UUID == currentUUID {
			foundCurrent = true
			currentVersion = update.Version
			continue
		}

		// The sort order of updates with the same version is random.
		if !foundCurrent || update.Version == currentVersion {
			continue
		}

		priorUUID = update.UUID
		break
	}

	if !foundCurrent {
		return api.UpdateChangelog{}, domain.NewErrorf(domain.ErrNotFound, "", "Channel %q does not contain update %q", channelName, currentUUID.String()).
			WithDetail("channel", channelName).
			WithDetail("update", currentUUID.String())
	}

	changelog, err := s.GetChangelog(ctx, currentUUID, priorUUID, architecture)
	if err != nil {
		return api.UpdateChangelog{}, fmt.Errorf("Failed to generate changelog: %w", err)
	}

	changelog.Channel = channelName

	return changelog, nil
}

func (s updateService) GetUpdateAllFiles(ctx context.Context, id uuid.UUID) (provisioning.UpdateFiles, error) {
	update, err := s.repo.GetByUUID(ctx, id)
	if err != nil {
		return nil, err
	}

	return update.Files, nil
}

// GetUpdateFileByFilename returns a file of an update from the files repository.
//
// GetUpdateFileByFilename returns an io.ReadCloser that reads the contents of
// the specified release asset.
// It is the caller's responsibility to close the ReadCloser.
func (s updateService) GetUpdateFileByFilename(ctx context.Context, id uuid.UUID, filename string) (io.ReadCloser, int, error) {
	update, err := s.repo.GetByUUID(ctx, id)
	if err != nil {
		return nil, 0, err
	}

	found := false
	for _, f := range update.Files {
		if filename == f.Filename {
			found = true
			break
		}
	}

	if !found {
		return nil, 0, domain.NewErrorf(domain.ErrNotFound, "", "Update %q does not contain the file %q", id.String(), filename).
			WithDetail("update", id.String()).
			WithDetail("file", filename)
	}

	return s.getFile(ctx, *update, filename)
}

var updateVersionPattern = regexp.MustCompile(`^[0-9]+$`)

// Download downloads the update with the given version from the update
// source. The source can provide versions, which are no longer in its index.
// The update is assigned to channels. Without channels, the update is
// assigned to the default channel.
func (s updateService) Download(ctx context.Context, version string, channels []string) (_ uuid.UUID, err error) {
	if !updateVersionPattern.MatchString(version) {
		return uuid.Nil, domain.NewValidationErrf("Invalid version %q, a version only contains digits", version)
	}

	if config.GetUpdates().Source == "" {
		return uuid.Nil, provisioning.ErrUpdateSourceNotConfigured
	}

	if len(channels) == 0 {
		channels = []string{config.GetUpdates().UpdatesDefaultChannel}
	}

	update, err := s.source.GetByVersion(ctx, version)
	if err != nil {
		return uuid.Nil, err
	}

	// An explicit request overrules the update filter expression. The file
	// filter expression still applies, it selects the architectures.
	updates, err := s.filterUpdateFileByFilterExpression(provisioning.Updates{update})
	if err != nil {
		return uuid.Nil, err
	}

	update = updates[0]
	update.Channels = channels
	update.Status = api.UpdateStatusPending

	// This member downloads the files, so it stores them.
	update.MemberID, err = s.localMemberID(ctx)
	if err != nil {
		return uuid.Nil, err
	}

	err = update.Validate()
	if err != nil {
		return uuid.Nil, fmt.Errorf("Validate update: %w", err)
	}

	err = s.isSpaceAvailable(ctx, []provisioning.Update{update})
	if err != nil {
		return uuid.Nil, err
	}

	err = transaction.Do(ctx, func(ctx context.Context) error {
		_, err := s.repo.GetByUUID(ctx, update.UUID)
		if err == nil {
			return domain.NewErrorf(domain.ErrConstraintViolation, "", "Update %q with version %q is already present", update.UUID.String(), version).
				WithHintf("Assign the present update to the channels instead.").
				WithDetail("update", update.UUID.String()).
				WithDetail("version", version)
		}

		if !errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf("Failed to get update %q: %w", update.UUID.String(), err)
		}

		err = s.repo.Upsert(ctx, update)
		if err != nil {
			return fmt.Errorf("Failed to move update in pending state: %w", err)
		}

		// Check the channels before the download. A pending update must not
		// be visible in its channels, so remove the assignment again.
		err = s.assignChannels(ctx, update)
		if err != nil {
			return err
		}

		err = s.repo.AssignChannels(ctx, update.UUID, nil)
		if err != nil {
			return fmt.Errorf("Failed to remove channels of pending update %q: %w", update.UUID.String(), err)
		}

		return nil
	})
	if err != nil {
		return uuid.Nil, err
	}

	defer func() {
		if err == nil {
			return
		}

		s.removeFailedDownload(ctx, update)
	}()

	for _, updateFile := range update.Files {
		err = s.checkDownloadPending(ctx, update)
		if err != nil {
			return uuid.Nil, err
		}

		err = s.downloadFile(ctx, update, updateFile)
		if err != nil {
			return uuid.Nil, err
		}
	}

	err = s.fetchManifest(ctx, update)
	if err != nil {
		return uuid.Nil, fmt.Errorf("Failed to store manifest of update %q: %w", update.UUID.String(), err)
	}

	update.Status = api.UpdateStatusReady

	err = transaction.Do(ctx, func(ctx context.Context) error {
		// A dropped update is not recreated.
		err := s.checkDownloadPending(ctx, update)
		if err != nil {
			return err
		}

		err = s.repo.Upsert(ctx, update)
		if err != nil {
			return fmt.Errorf("Failed to persist the update %q in the repository: %w", update.UUID.String(), err)
		}

		return s.assignChannels(ctx, update)
	})
	if err != nil {
		return uuid.Nil, err
	}

	return update.UUID, nil
}

func (s updateService) assignChannels(ctx context.Context, update provisioning.Update) error {
	err := s.repo.AssignChannels(ctx, update.UUID, update.Channels)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.NewErrorf(domain.ErrNotFound, "", "Update %q can not be assigned to the channels %v, at least one of them does not exist", update.UUID.String(), update.Channels).
			WithHintf("Create the channel first or assign the update to an existing channel.").
			WithDetail("update", update.UUID.String()).
			WithDetail("channels", strings.Join(update.Channels, ", ")).
			WithCause(err)
	}

	if err != nil {
		return fmt.Errorf("Failed to assign channels %v to update %q: %w", update.Channels, update.UUID.String(), err)
	}

	return nil
}

// checkDownloadPending fails if update is no longer pending on this member,
// for example because a cleanup dropped it.
func (s updateService) checkDownloadPending(ctx context.Context, update provisioning.Update) error {
	current, err := s.getPending(ctx, update.UUID)
	if err != nil {
		return err
	}

	if !s.isPendingOn(update.MemberID, current) {
		return domain.NewErrorf(domain.ErrConstraintViolation, "", "Update %q was removed during the download", update.UUID.String()).
			WithHintf("Download the update again.").
			WithDetail("update", update.UUID.String())
	}

	return nil
}

// removeFailedDownload removes a partly downloaded update. A refresh would
// remove it too, but only after the pending grace period.
func (s updateService) removeFailedDownload(ctx context.Context, update provisioning.Update) {
	// The request context might be canceled already.
	ctx = context.WithoutCancel(ctx)

	current, err := s.getPending(ctx, update.UUID)
	if err != nil {
		slog.WarnContext(ctx, "Failed to remove failed update download", slog.String("update", update.UUID.String()), logger.Err(err))
		return
	}

	// Do not remove an update that was dropped and maybe added again.
	if !s.isPendingOn(update.MemberID, current) {
		err = s.abandonDownload(ctx, update.MemberID, update, current)
		if err != nil {
			slog.WarnContext(ctx, "Failed to remove files of failed update download", slog.String("update", update.UUID.String()), logger.Err(err))
		}

		return
	}

	err = s.filesRepo.Delete(ctx, update)
	if err != nil {
		slog.WarnContext(ctx, "Failed to remove files of failed update download", slog.String("update", update.UUID.String()), logger.Err(err))
	}

	err = s.repo.DeleteByUUID(ctx, update.UUID)
	if err != nil {
		slog.WarnContext(ctx, "Failed to remove failed update download", slog.String("update", update.UUID.String()), logger.Err(err))
	}
}

// GetArchive returns the update as tar archive and the exact size of the
// archive. CreateFromArchive accepts this archive, so an update can be moved
// to another Operations Center.
func (s updateService) GetArchive(ctx context.Context, id uuid.UUID) (io.ReadCloser, int, error) {
	update, err := s.repo.GetByUUID(ctx, id)
	if err != nil {
		return nil, 0, err
	}

	if update.Status != api.UpdateStatusReady {
		return nil, 0, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Update %q is not ready", id.String()).
			WithHintf("Wait for the download of the update to complete.").
			WithDetail("update", id.String()).
			WithDetail("status", update.Status.String())
	}

	filenames := make([]string, 0, len(update.Files)+1)
	filenames = append(filenames, provisioning.UpdateManifestFilename)
	for _, updateFile := range update.Files {
		filenames = append(filenames, updateFile.Filename)
	}

	// Check all files before the first byte is sent. An error after this
	// point only truncates the archive.
	for _, filename := range filenames {
		ok, err := s.filesRepo.Exists(ctx, *update, filename)
		if err != nil {
			return nil, 0, fmt.Errorf("Failed to check file %q of update %q: %w", filename, id.String(), err)
		}

		if ok {
			continue
		}

		if filename == provisioning.UpdateManifestFilename {
			hint := "A refresh fetches the manifest as long as the update source still provides it. Otherwise, export the update from another Operations Center that has the manifest."
			if update.URL == "" {
				hint = "Import the update again from an archive that contains its signed manifest."
			}

			return nil, 0, domain.NewErrorf(domain.ErrNotFound, "", "Update %q has no signed manifest", id.String()).
				WithHintf("%s", hint).
				WithDetail("update", id.String())
		}

		return nil, 0, domain.NewErrorf(domain.ErrNotFound, "", "File %q of update %q is missing", filename, id.String()).
			WithHintf("Refresh the updates to download the missing files.").
			WithDetail("update", id.String()).
			WithDetail("file", filename)
	}

	// Open all files up front. The sizes give the exact archive size, so the
	// client detects a truncated archive.
	entries, err := s.openArchiveEntries(ctx, *update, filenames)
	if err != nil {
		return nil, 0, err
	}

	size, err := archiveSize(entries)
	if err != nil {
		closeArchiveEntries(entries)
		return nil, 0, err
	}

	pr, pw := io.Pipe()
	go func() {
		defer closeArchiveEntries(entries)

		pw.CloseWithError(writeArchive(entries, pw))
	}()

	return pr, size, nil
}

type archiveEntry struct {
	header *tar.Header
	// content is nil for directories.
	content io.ReadCloser
}

func (s updateService) openArchiveEntries(ctx context.Context, update provisioning.Update, filenames []string) ([]archiveEntry, error) {
	entries := make([]archiveEntry, 0, len(filenames)+4)
	dirs := make(map[string]bool, 4)
	for _, filename := range filenames {
		// CreateFromArchive does not create missing parent directories.
		entries = appendArchiveDirs(entries, dirs, path.Dir(filename), update.PublishedAt)

		rc, size, err := s.filesRepo.Get(ctx, update, filename)
		if err != nil {
			closeArchiveEntries(entries)
			return nil, fmt.Errorf("Failed to open file %q of update %q: %w", filename, update.UUID.String(), err)
		}

		entries = append(entries, archiveEntry{
			header: &tar.Header{
				Typeflag: tar.TypeReg,
				Name:     filename,
				Mode:     0o644,
				Size:     int64(size),
				ModTime:  update.PublishedAt,
			},
			content: rc,
		})
	}

	return entries, nil
}

func appendArchiveDirs(entries []archiveEntry, dirs map[string]bool, dir string, modTime time.Time) []archiveEntry {
	if dir == "." || dir == "/" || dirs[dir] {
		return entries
	}

	entries = appendArchiveDirs(entries, dirs, path.Dir(dir), modTime)
	dirs[dir] = true

	return append(entries, archiveEntry{
		header: &tar.Header{
			Typeflag: tar.TypeDir,
			Name:     dir + "/",
			Mode:     0o755,
			ModTime:  modTime,
		},
	})
}

func closeArchiveEntries(entries []archiveEntry) {
	for _, entry := range entries {
		if entry.content != nil {
			_ = entry.content.Close()
		}
	}
}

// tarBlockSize is the block size of the tar format. Headers and file
// contents are padded to this size.
const tarBlockSize = 512

// archiveSize returns the exact size of the archive that writeArchive writes
// for the given entries.
func archiveSize(entries []archiveEntry) (int, error) {
	var size int64
	for _, entry := range entries {
		// The tar writer adds extra header blocks for long names or large
		// files. Let it encode the header to get its exact size.
		var counter byteCounter
		err := tar.NewWriter(&counter).WriteHeader(entry.header)
		if err != nil {
			return 0, fmt.Errorf("Failed to encode archive header for %q: %w", entry.header.Name, err)
		}

		size += counter.n
		size += (entry.header.Size + tarBlockSize - 1) / tarBlockSize * tarBlockSize
	}

	// The archive ends with two zero blocks.
	size += 2 * tarBlockSize

	return int(size), nil
}

type byteCounter struct {
	n int64
}

func (c *byteCounter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

func writeArchive(entries []archiveEntry, w io.Writer) error {
	tw := tar.NewWriter(w)

	for _, entry := range entries {
		err := tw.WriteHeader(entry.header)
		if err != nil {
			return fmt.Errorf("Failed to write archive header for %q: %w", entry.header.Name, err)
		}

		if entry.content == nil {
			continue
		}

		_, err = iox.SafeCopy(tw, entry.content)
		if err != nil {
			return fmt.Errorf("Failed to add file %q to archive: %w", entry.header.Name, err)
		}
	}

	return tw.Close()
}

// Refresh refreshes the updates from an origin.
//
// This operations is performed in the following steps:
//
//   - Get latest updates (up to the defined limit) from the origin.
//   - Get all existing updates from the DB.
//   - Merge the two sets such that updates already present in the DB take precedence over same updates from origin.
//   - Determine the resulting state using the following logic:
//     Sort the merged list of updates by "published at" date in descending order.
//     Pending updates are not considered. If pending updates are in pending state for more than `pendingGraceTime`, these updates are removed.
//     At least the most recent update for the default channel currently available in the DB is kept.
//     Select the n most recent updates for each channel from the merged list, such that for each component and channel
//     at least n updates are kept in the DB. n is defined by the parameter `latestLimit`.
//     Check the update against the set of all versions currently in use. If an update is still used, keep it.
//   - Supernumerary updates from origin are ignored (not downloaded). Supernumerary updates from the DB are marked
//     for removal.
//   - Remove the updates, which are marked for removal.
//   - Download the updates, that are part of the resulting state and not yet present on the system.
//   - Store the signed manifest of each update, if it is missing and the update source still provides it. The export
//     of an update needs it.
//
// If no update source is configured, Refresh only cleans up the updates in the
// repository and returns [provisioning.ErrUpdateSourceNotConfigured].
func (s updateService) Refresh(ctx context.Context) error {
	sourceConfigured := config.GetUpdates().Source != ""

	var originUpdates provisioning.Updates
	if sourceConfigured {
		var err error
		originUpdates, err = s.source.GetLatest(ctx, defaultFetchLimit)
		if err != nil {
			return fmt.Errorf("Failed to fetch latest updates: %w", err)
		}
	}

	// Filter updates from orign by filter expression.
	originUpdates, err := s.filterUpdatesByFilterExpression(originUpdates)
	if err != nil {
		return err
	}

	// Filter update files by architecture.
	originUpdates, err = s.filterUpdateFileByFilterExpression(originUpdates)
	if err != nil {
		return err
	}

	// Assign all updates from origin to the default channel.
	for i := range originUpdates {
		originUpdates[i].Channels = []string{config.GetUpdates().UpdatesDefaultChannel}
	}

	localMemberID, err := s.localMemberID(ctx)
	if err != nil {
		return err
	}

	toDownloadUpdates := make([]provisioning.Update, 0, len(originUpdates))
	var toRefreshUpdates []provisioning.Update
	var deleteUpdates []provisioning.Update
	err = transaction.Do(ctx, func(ctx context.Context) error {
		servers, err := s.serverSvc.GetAll(ctx)
		if err != nil {
			return fmt.Errorf("Failed to get all servers: %w", err)
		}

		updateVersionsInUse := versionsInUse(servers)

		dbUpdates, err := s.repo.GetAll(ctx)
		if err != nil {
			return fmt.Errorf("Failed to get all updates from repository: %w", err)
		}

		var toDeleteUpdates []provisioning.Update
		toDeleteUpdates, toRefreshUpdates, toDownloadUpdates = s.determineToDeleteAndToDownloadUpdates(dbUpdates, originUpdates, updateVersionsInUse)

		// Remove updates marked for removal, their files are removed after the transaction.
		deleteUpdates = toDeleteUpdates
		for _, update := range toDeleteUpdates {
			err = s.repo.DeleteByUUID(ctx, update.UUID)
			if err != nil {
				return fmt.Errorf("Failed to remove update %s from repository: %w", update.UUID, err)
			}
		}

		for _, update := range toRefreshUpdates {
			err = s.repo.Upsert(ctx, update)
			if err != nil {
				return fmt.Errorf("Failed to update update record %s in repository: %w", update.UUID, err)
			}
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("Unable to refresh updates from source: %w", err)
	}

	for _, update := range deleteUpdates {
		err = s.deleteFiles(ctx, localMemberID, update)
		if err != nil {
			return fmt.Errorf("Failed to forget update %s: %w", update.UUID, err)
		}
	}

	// Prune obsolete files from existing updates.
	for _, update := range toRefreshUpdates {
		if s.isLocal(localMemberID, update) {
			// Other members delete the files their updates no longer need on their refresh.
			err = s.filesRepo.PruneFiles(ctx, update)
			if err != nil {
				return fmt.Errorf("Failed to delete the files update %s no longer needs: %w", update.UUID, err)
			}

			err = s.downloadMissingFiles(ctx, update)
			if err != nil {
				return err
			}

			// Updates downloaded by older versions of Operations Center miss the
			// manifest. Fetch it while the update source still provides it.
			if sourceConfigured {
				s.storeManifest(ctx, update)
			}

			continue
		}

		// The member storing the update downloads its missing files itself.
		err = s.fileTargets.RefreshFiles(ctx, update)
		if errors.Is(err, domain.ErrUnavailable) {
			slog.WarnContext(ctx, "Skipping the refresh of an update of an unreachable cluster member", slog.String("update", update.UUID.String()), logger.Err(err))
			continue
		}

		if err != nil {
			return fmt.Errorf("Failed to refresh the files of update %s on its file target: %w", update.UUID, err)
		}
	}

	// Without update source, there is nothing to download.
	if !sourceConfigured {
		return provisioning.ErrUpdateSourceNotConfigured
	}

	if len(toDownloadUpdates) > 0 {
		// Make sure, we do have enough space left in the files repository before moving the state to pending.
		err = s.isSpaceAvailable(ctx, toDownloadUpdates)
		if err != nil {
			return err
		}

		// Move updates marked for download in pending state, this member stores them.
		for i, update := range toDownloadUpdates {
			// Overwrite origin with our value to ensure cleanup to work.
			update.Status = api.UpdateStatusPending
			update.MemberID = localMemberID

			err = update.Validate()
			if err != nil {
				return fmt.Errorf("Validate update: %w", err)
			}

			toDownloadUpdates[i] = update

			err = s.repo.Upsert(ctx, update)
			if err != nil {
				return fmt.Errorf("Failed to move update in pending state: %w", err)
			}
		}
	}

	for _, update := range toDownloadUpdates {
		// Make sure, we do have enough space left in the files repository before downloading the files.
		err = s.isSpaceAvailable(ctx, []provisioning.Update{update})
		if err != nil {
			return err
		}

		err = s.downloadPending(ctx, localMemberID, update)
		if err != nil {
			return err
		}
	}

	return nil
}

// downloadPending downloads the files of the pending update and marks it ready.
// Moving the files of this member drops its pending updates. The download then stops and deletes its files.
func (s updateService) downloadPending(ctx context.Context, localMemberID int64, update provisioning.Update) error {
	for _, updateFile := range update.Files {
		if ctx.Err() != nil {
			return fmt.Errorf("Stop refresh, context canceled: %w", context.Cause(ctx))
		}

		current, err := s.getPending(ctx, update.UUID)
		if err != nil {
			return err
		}

		if !s.isPendingOn(localMemberID, current) {
			return s.abandonDownload(ctx, localMemberID, update, current)
		}

		downloadErr := s.downloadFile(ctx, update, updateFile)
		if downloadErr == nil {
			continue
		}

		// Dropping the update deletes its files, which also fails a running download.
		current, err = s.getPending(ctx, update.UUID)
		if err != nil {
			return errors.Join(downloadErr, err)
		}

		if !s.isPendingOn(localMemberID, current) {
			return s.abandonDownload(ctx, localMemberID, update, current)
		}

		return downloadErr
	}

	s.storeManifest(ctx, update)

	update.Status = api.UpdateStatusReady

	var current *provisioning.Update
	err := transaction.Do(ctx, func(ctx context.Context) error {
		var err error
		current, err = s.getPending(ctx, update.UUID)
		if err != nil {
			return err
		}

		// A dropped update is not recreated.
		if !s.isPendingOn(localMemberID, current) {
			return nil
		}

		err = s.repo.Upsert(ctx, update)
		if err != nil {
			return fmt.Errorf("Failed to persist the update %q in the repository: %w", update.UUID.String(), err)
		}

		err = s.repo.AssignChannels(ctx, update.UUID, update.Channels)
		if err != nil {
			return fmt.Errorf("Failed to assign default channel to new update %q: %w", update.UUID.String(), err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	if !s.isPendingOn(localMemberID, current) {
		return s.abandonDownload(ctx, localMemberID, update, current)
	}

	return nil
}

// getPending returns the update id from the repository, or nil if it no longer exists.
func (s updateService) getPending(ctx context.Context, id uuid.UUID) (*provisioning.Update, error) {
	update, err := s.repo.GetByUUID(ctx, id)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("Failed to get the update %q from the repository: %w", id.String(), err)
	}

	return update, nil
}

// isPendingOn reports whether this member still downloads update.
func (s updateService) isPendingOn(localMemberID int64, update *provisioning.Update) bool {
	return update != nil && update.Status == api.UpdateStatusPending && s.isLocal(localMemberID, *update)
}

// abandonDownload stops the download of a dropped update. It deletes the downloaded files, unless this member stores the update again.
func (s updateService) abandonDownload(ctx context.Context, localMemberID int64, update provisioning.Update, current *provisioning.Update) error {
	slog.InfoContext(ctx, "Stopping the download of an update, which is no longer pending on this member", slog.String("update", update.UUID.String()))

	if current != nil && s.isLocal(localMemberID, *current) {
		return nil
	}

	err := s.filesRepo.Delete(ctx, update)
	if err != nil {
		return fmt.Errorf("Failed to delete the files of the dropped update %q: %w", update.UUID.String(), err)
	}

	return nil
}

func (s updateService) validateUpdatesConfig(ctx context.Context, su system.Updates) error {
	if su.FilterExpression != "" {
		_, err := expropts.Compile(
			su.FilterExpression,
			expr.Env(provisioning.ToExprUpdate(provisioning.Update{})),
			expr.AsBool(),
			expr.Patch(expropts.UnderlyingBaseTypePatcher{}),
			expr.Function("toFloat64", expropts.ToFloat64, new(func(any) float64)),
		)
		if err != nil {
			return domain.NewValidationErrf(`Invalid config, failed to compile filter expression: %v`, err)
		}
	}

	if su.FileFilterExpression != "" {
		_, err := expropts.Compile(
			su.FileFilterExpression,
			UpdateFileExprEnvFrom(provisioning.UpdateFile{}).ExprCompileOptions()...,
		)
		if err != nil {
			return domain.NewValidationErrf(`Invalid config, failed to compile file filter expression: %v`, err)
		}
	}

	return nil
}

func (s updateService) filterUpdatesByFilterExpression(updates provisioning.Updates) (provisioning.Updates, error) {
	if config.GetUpdates().FilterExpression != "" {
		// The filter expression is already compiled as part of the validation
		// of the config so we can assume the filter expression to compile without
		// error.
		// If not the case, the Run call will fail with a "program is nil" error.
		filterExpression, _ := expropts.Compile(
			config.GetUpdates().FilterExpression,
			expr.Env(provisioning.ToExprUpdate(provisioning.Update{})),
			expr.AsBool(),
			expr.Patch(expropts.UnderlyingBaseTypePatcher{}),
			expr.Function("toFloat64", expropts.ToFloat64, new(func(any) float64)),
		)

		n := 0
		for i := range updates {
			result, err := expr.Run(filterExpression, provisioning.ToExprUpdate(updates[i]))
			if err != nil {
				return nil, err
			}

			if !result.(bool) {
				continue
			}

			updates[n] = updates[i]
			n++
		}

		updates = updates[:n]
	}

	return updates, nil
}

type UpdateFileExprEnv struct {
	Filename     string `expr:"file_name"`
	Size         int    `expr:"size"`
	Sha256       string `expr:"sha256"`
	Component    string `expr:"component"`
	Type         string `expr:"type"`
	Architecture string `expr:"architecture"`
}

func (u UpdateFileExprEnv) ExprCompileOptions() []expr.Option {
	return []expr.Option{
		expr.Function("applies_to_architecture", func(params ...any) (any, error) {
			if len(params) < 2 {
				return nil, domain.NewErrorf(domain.ErrInvalidArgument, "", "'applies_to_architecture' expects <architecture> <expected_architecture>..., with at least one <expected_architecture>, but got %d argument(s)", len(params)).
					WithDetail("function", "applies_to_architecture").
					WithDetail("argument_count", strconv.Itoa(len(params)))
			}

			// Validate the arguments.
			arch, ok := params[0].(string)
			if !ok {
				return nil, domain.NewErrorf(domain.ErrInvalidArgument, "", "The first argument of 'applies_to_architecture' has to be a string, but is a %T", params[0]).
					WithDetail("function", "applies_to_architecture").
					WithDetail("argument", "1")
			}

			wantArchs := make([]string, 0, len(params)-1)
			for i, param := range params[1:] {
				wantArch, ok := param.(string)
				if !ok {
					return nil, domain.NewErrorf(domain.ErrInvalidArgument, "", "Argument %d of 'applies_to_architecture' has to be a string, but is a %T", i+2, param).
						WithDetail("function", "applies_to_architecture").
						WithDetail("argument", strconv.Itoa(i+2))
				}

				wantArchs = append(wantArchs, wantArch)
			}

			// Short cirquit if the provided architecture is empty (architecture agnostic).
			if arch == "" {
				return true, nil
			}

			if slices.Contains(wantArchs, arch) {
				return true, nil
			}

			return false, nil
		}),

		// Always compile with an empty struct for consistency.
		expr.Env(UpdateFileExprEnv{}),

		expr.AsBool(),
		expr.Patch(expropts.UnderlyingBaseTypePatcher{}),
		expr.Function("toFloat64", expropts.ToFloat64, new(func(any) float64)),
	}
}

func UpdateFileExprEnvFrom(u provisioning.UpdateFile) UpdateFileExprEnv {
	return UpdateFileExprEnv{
		Filename:     u.Filename,
		Size:         u.Size,
		Sha256:       u.Sha256,
		Component:    string(u.Component),
		Type:         string(u.Type),
		Architecture: string(u.Architecture),
	}
}

func (s updateService) filterUpdateFileByFilterExpression(updates provisioning.Updates) (provisioning.Updates, error) {
	if config.GetUpdates().FileFilterExpression == "" {
		return updates, nil
	}

	// The file filter expression is already compiled as part of the validation
	// of the config so we can assume the filter expression to compile without
	// error.
	// If not the case, the Run call will fail with a "program is nil" error.
	fileFilterExpression, _ := expropts.Compile(
		config.GetUpdates().FileFilterExpression,
		UpdateFileExprEnvFrom(provisioning.UpdateFile{}).ExprCompileOptions()...,
	)

	for i := range updates {
		n := 0
		for j := range updates[i].Files {
			result, err := expr.Run(fileFilterExpression, UpdateFileExprEnvFrom(updates[i].Files[j]))
			if err != nil {
				return nil, err
			}

			if !result.(bool) {
				continue
			}

			updates[i].Files[n] = updates[i].Files[j]
			n++
		}

		updates[i].Files = updates[i].Files[:n]
	}

	return updates, nil
}

// determineToDeleteAndToDownloadUpdates calculates the lists of updates, which are downloaded from
// upstream as well as the list of updates, that are to be removed from the DB.
//
// This implements the logic described in the function description of the Refresh method.
func (s updateService) determineToDeleteAndToDownloadUpdates(dbUpdates []provisioning.Update, originUpdates []provisioning.Update, updateVersionsInUse map[string]bool) (toDeleteUpdates []provisioning.Update, toRefreshUpdates []provisioning.Update, toDownloadUpdates []provisioning.Update) {
	// Merge dbUpdates and originUpdates to the desired end state.
	mergedUpdates := make([]provisioning.Update, 0, len(dbUpdates)+len(originUpdates))
	mergedUpdates = append(mergedUpdates, dbUpdates...)
	for _, originUpdate := range originUpdates {
		// Add updates from origin to the merged updates list, if they are not yet present.
		var found bool
		for i, update := range mergedUpdates {
			if originUpdate.UUID == update.UUID {
				found = true

				// replace Files in mergedUpdates with the Files entry from originUpdates,
				// since the current file filter expression has been applied there.
				mergedUpdates[i].Files = originUpdate.Files

				break
			}
		}

		if !found {
			mergedUpdates = append(mergedUpdates, originUpdate)
		}
	}

	// Make sure, all updates are sorted by published at date.
	sort.Slice(mergedUpdates, func(i, j int) bool {
		return mergedUpdates[i].PublishedAt.After(mergedUpdates[j].PublishedAt)
	})

	// Initialize requiredComponents for each channel and component with
	// latestLimit, which is the number of updates for each channel/component
	// combination, that should be kept available in the DB.
	requiredComponents := make(map[string]map[images.UpdateFileComponent]int, 10) // Assume a max of 10 channels as baseline.
	for _, update := range mergedUpdates {
		for _, channel := range update.Channels {
			for component := range images.UpdateFileComponents {
				_, ok := requiredComponents[channel]
				if !ok {
					requiredComponents[channel] = make(map[images.UpdateFileComponent]int, len(images.UpdateFileComponents))
				}

				requiredComponents[channel][component] = s.latestLimit
			}
		}
	}

	// If there are currently no updates in the DB, we don't need to reserve
	// a slot for the most recent update from the DB.
	mostRecentInDBFound := len(dbUpdates) == 0

	toDeleteUpdates = make([]provisioning.Update, 0, len(dbUpdates))
	toRefreshUpdates = make([]provisioning.Update, 0, len(dbUpdates))
	toDownloadUpdates = make([]provisioning.Update, 0, len(originUpdates))
	updateCount := 0
	for _, update := range mergedUpdates {
		// Mark updates in state pending for more than the defined grace time for deletion.
		if update.Status == api.UpdateStatusPending && s.isPendingExpired(update) {
			toDeleteUpdates = append(toDeleteUpdates, update)
			continue
		}

		switch update.Status {
		case api.UpdateStatusReady:
			// Update from the DB, already downloaded.
			if !providesMissingComponentsForChannels(requiredComponents, update) {
				// For all the channels and components, that is provided by this update
				// the latestLimit (minimum expected number of updates) is already met.
				// Check, that the update is not currently in use by any server.
				// If this is not the case, this update is marked for removal.
				if !updateVersionsInUse[update.Version] {
					toDeleteUpdates = append(toDeleteUpdates, update)

					continue
				}

				toRefreshUpdates = append(toRefreshUpdates, update)

				continue
			}

			updateRequiredComponents(requiredComponents, update)

			// Only update mostRecentInDBFound and updateCount, if the update is assigned to the default channel
			// and it is a full update containing all components.
			if slices.Contains(update.Channels, config.GetUpdates().UpdatesDefaultChannel) &&
				len(update.Components()) == len(images.UpdateFileComponents) {
				mostRecentInDBFound = true
				updateCount++
			}

			toRefreshUpdates = append(toRefreshUpdates, update)

		case api.UpdateStatusUnknown:
			mostRecentInDBHeadroom := 0
			if !mostRecentInDBFound {
				// If we have not yet found the most recent one from the DB, we keep one
				// slot as headroom.
				mostRecentInDBHeadroom = 1
			}

			if updateCount+mostRecentInDBHeadroom >= s.latestLimit {
				continue
			}

			toDownloadUpdates = append(toDownloadUpdates, update)

			updateRequiredComponents(requiredComponents, update)

			// Only update updateCount, if the update is a full update containing all components.
			if len(update.Components()) == len(images.UpdateFileComponents) {
				updateCount++
			}

		default:
			// Unlikely to happen, this would be an update in state pending, younger than grace time
			// so effectively an update the is fetched right now.
		}
	}

	return toDeleteUpdates, toRefreshUpdates, toDownloadUpdates
}

// providesMissingComponentsForChannels checks for all required components in all channels, if the given update
// does provide anything currently missing. If this is the case, true is returned, otherwise the return value is false.
func providesMissingComponentsForChannels(requiredComponents map[string]map[images.UpdateFileComponent]int, update provisioning.Update) bool {
	for _, f := range update.Files {
		for _, channel := range update.Channels {
			count, ok := requiredComponents[channel][f.Component]
			if ok && count > 0 {
				return true
			}
		}
	}

	return false
}

// updateRequiredComponents updates the requiredComponents for all components and for all channels, a given update
// covers.
func updateRequiredComponents(requiredComponents map[string]map[images.UpdateFileComponent]int, update provisioning.Update) {
	seenComponents := make(map[images.UpdateFileComponent]bool, len(images.UpdateFileComponents))
	for _, f := range update.Files {
		if seenComponents[f.Component] {
			continue
		}

		seenComponents[f.Component] = true

		for _, channel := range update.Channels {
			requiredComponents[channel][f.Component]--
		}
	}
}

func (s updateService) isSpaceAvailable(ctx context.Context, downloadUpdates []provisioning.Update) error {
	var requiredSpaceTotal int
	for _, update := range downloadUpdates {
		for _, f := range update.Files {
			requiredSpaceTotal += f.Size
		}
	}

	ui, err := s.filesRepo.UsageInformation(ctx)
	if err != nil {
		return fmt.Errorf("Failed to get usage information: %w", err)
	}

	if ui.TotalSpaceBytes < 1 {
		//domain-errors:internal Programmer error, the files repository reports nonsense.
		return fmt.Errorf("Files repository reported an invalid total space: %d", ui.TotalSpaceBytes)
	}

	if (float64(ui.AvailableSpaceBytes)-float64(requiredSpaceTotal))/float64(ui.TotalSpaceBytes) < 0.1 {
		return domain.NewErrorf(domain.ErrConstraintViolation, api.ErrorReasonInsufficientStorage, "Not enough space available in the files repository, %d bytes are required, %d bytes are available and 10%% of the total space is kept free after the download", requiredSpaceTotal, ui.AvailableSpaceBytes).
			WithHintf("Free space in the files repository, e.g. by removing updates which are no longer needed.").
			WithDetail("required_bytes", strconv.Itoa(requiredSpaceTotal)).
			WithDetail("available_bytes", strconv.FormatUint(ui.AvailableSpaceBytes, 10))
	}

	return nil
}

// downloadMissingFiles downloads the files of update not stored by this member.
func (s updateService) downloadMissingFiles(ctx context.Context, update provisioning.Update) error {
	// Without update source, the files are only pruned.
	if config.GetUpdates().Source == "" {
		return nil
	}

	// Make sure, we do have enough space left in the files repository before downloading the files.
	refreshUpdate := provisioning.Update{
		Version: update.Version,
		Files:   make(provisioning.UpdateFiles, 0, len(update.Files)),
	}

	for _, updateFile := range update.Files {
		ok, err := s.filesRepo.Exists(ctx, update, updateFile.Filename)
		if err != nil {
			return fmt.Errorf(`Failed to confirm existence for update file %s@%s: %w`, updateFile.Filename, update.Version, err)
		}

		if ok {
			// File already present, no need to download it again.
			continue
		}

		refreshUpdate.Files = append(refreshUpdate.Files, updateFile)
	}

	err := s.isSpaceAvailable(ctx, []provisioning.Update{refreshUpdate})
	if err != nil {
		return err
	}

	for _, updateFile := range refreshUpdate.Files {
		if ctx.Err() != nil {
			return fmt.Errorf("Stop refresh, context canceled: %w", context.Cause(ctx))
		}

		err = s.downloadFile(ctx, update, updateFile)
		if err != nil {
			return err
		}
	}

	return nil
}

// storeManifest stores the signed manifest of the update, if it is missing.
// Only the export of the update needs the manifest, so a failure does not
// fail the refresh.
func (s updateService) storeManifest(ctx context.Context, update provisioning.Update) {
	// An update added from an archive has no source URL, so the update source
	// can not provide its manifest.
	if update.URL == "" {
		return
	}

	err := s.fetchManifest(ctx, update)
	if errors.Is(err, domain.ErrNotFound) {
		// The update source no longer provides old versions. This is expected
		// on every refresh, so it is not a warning.
		slog.DebugContext(ctx, "Update source does not provide manifest of update", slog.String("update", update.UUID.String()), slog.String("version", update.Version), logger.Err(err))
		return
	}

	if err != nil {
		slog.WarnContext(ctx, "Failed to store manifest of update", slog.String("update", update.UUID.String()), slog.String("version", update.Version), logger.Err(err))
		return
	}
}

func (s updateService) fetchManifest(ctx context.Context, update provisioning.Update) (err error) {
	ok, err := s.filesRepo.Exists(ctx, update, provisioning.UpdateManifestFilename)
	if err != nil {
		return err
	}

	if ok {
		return nil
	}

	manifest, err := s.source.GetUpdateManifest(ctx, update)
	if err != nil {
		return err
	}

	commit, cancel, err := s.filesRepo.Put(ctx, update, provisioning.UpdateManifestFilename, io.NopCloser(bytes.NewReader(manifest)))
	defer func() {
		cancelErr := cancel()
		if cancelErr != nil {
			err = errors.Join(err, cancelErr)
		}
	}()
	if err != nil {
		return err
	}

	return commit()
}

func (s updateService) downloadFile(ctx context.Context, update provisioning.Update, updateFile provisioning.UpdateFile) (err error) {
	stream, _, err := s.source.GetUpdateFileByFilenameUnverified(ctx, update, updateFile.Filename)
	if err != nil {
		return fmt.Errorf(`Failed to fetch update file "%s@%s": %w`, updateFile.Filename, update.Version, err)
	}

	teeStream := stream
	var h hash.Hash

	if updateFile.Sha256 != "" {
		h = sha256.New()
		teeStream = iox.NewTeeReadCloser(stream, h)
	}

	commit, cancel, err := s.filesRepo.Put(ctx, update, updateFile.Filename, teeStream)
	defer func() {
		cancelErr := cancel()
		if cancelErr != nil {
			err = errors.Join(err, cancelErr)
		}
	}()
	if err != nil {
		return fmt.Errorf(`Failed to read stream for update file "%s@%s": %w`, updateFile.Filename, update.Version, err)
	}

	if updateFile.Sha256 != "" {
		checksum := hex.EncodeToString(h.Sum(nil))
		if updateFile.Sha256 != checksum {
			return domain.NewErrorf(domain.ErrConstraintViolation, "", "File %q of the update does not match the checksum the manifest declares for it", updateFile.Filename).
				WithHintf("The download is corrupt or the origin is inconsistent, try again and check the origin, if it keeps failing.").
				WithDetail("file", updateFile.Filename).
				WithDetail("expected_sha256", updateFile.Sha256).
				WithDetail("actual_sha256", checksum)
		}
	}

	return commit()
}

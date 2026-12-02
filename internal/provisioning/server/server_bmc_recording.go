package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/shared/api"
)

// GetBMCRecordings returns the recordings on this member.
func (s *serverService) GetBMCRecordings(ctx context.Context, name string) ([]api.BMCRecordingManifest, error) {
	server, err := s.getBMCRecordingServer(ctx, name)
	if err != nil {
		return nil, err
	}

	// Check this before the manifests are read. Otherwise, a recording that is
	// finalized in between looks incomplete.
	activeID := s.activeBMCRecordingID(*server)

	manifests, err := s.bmcRecording.GetAll(ctx, server.ID)
	if err != nil {
		return nil, err
	}

	member := s.bmcRecordingMemberName(ctx)
	for i := range manifests {
		manifests[i] = s.resolveBMCRecording(activeID, manifests[i], member)
	}

	return manifests, nil
}

// GetBMCRecordingsFromAllMembers returns the recordings on all members. It
// reports the members that could not be asked.
func (s *serverService) GetBMCRecordingsFromAllMembers(ctx context.Context, name string) (*api.BMCRecordings, error) {
	local, err := s.GetBMCRecordings(ctx, name)
	if err != nil {
		return nil, err
	}

	members, err := s.getBMCRecordingsFromOthers(ctx, name)
	if err != nil {
		return nil, err
	}

	recordings := &api.BMCRecordings{
		Recordings:         append([]api.BMCRecordingManifest{}, local...),
		UnavailableMembers: unavailableBMCRecordingMembers(ctx, members),
	}

	for _, member := range members {
		recordings.Recordings = append(recordings.Recordings, member.Recordings...)
	}

	// The ID is a UTC time stamp, so the order by ID is the order by time.
	slices.SortStableFunc(recordings.Recordings, func(a, b api.BMCRecordingManifest) int {
		return strings.Compare(b.RecordingID, a.RecordingID)
	})

	return recordings, nil
}

// GetBMCRecordingMemberID returns the ID of the member that stores the
// recording. It only fails with not found if all members could be asked.
func (s *serverService) GetBMCRecordingMemberID(ctx context.Context, name string, id string) (int64, error) {
	server, err := s.getBMCRecordingServerByID(ctx, name, id)
	if err != nil {
		return 0, err
	}

	if s.bmcRecordingMembers == nil {
		return 0, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "The BMC recordings of the cluster members are not available")
	}

	// A recording with an unreadable manifest is also on this member.
	ids, err := s.bmcRecording.GetIDs(ctx, server.ID)
	if err != nil {
		return 0, err
	}

	if slices.Contains(ids, id) {
		return s.bmcRecordingMembers.LocalMemberID(ctx)
	}

	members, err := s.getBMCRecordingsFromOthers(ctx, name)
	if err != nil {
		return 0, err
	}

	for _, member := range members {
		for _, recording := range member.Recordings {
			if recording.RecordingID == id {
				return member.MemberID, nil
			}
		}
	}

	unavailable := unavailableBMCRecordingMembers(ctx, members)
	if len(unavailable) > 0 {
		return 0, domain.NewErrorf(domain.ErrUnavailable, "", "BMC recording %q of server %q was not found, but these cluster members could not be asked: %s", id, name, strings.Join(unavailable, ", ")).
			WithHintf("Bring the cluster members back online.")
	}

	return 0, domain.NewErrorf(domain.ErrNotFound, "", "BMC recording %q of server %q not found", id, name)
}

func (s *serverService) getBMCRecordingsFromOthers(ctx context.Context, name string) ([]provisioning.BMCRecordingMember, error) {
	if s.bmcRecordingMembers == nil || !s.isClustered() {
		return nil, nil
	}

	members, err := s.bmcRecordingMembers.GetAllFromOthers(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("Failed to get the BMC recordings of the other cluster members: %w", err)
	}

	return members, nil
}

// unavailableBMCRecordingMembers returns the sorted names of the members that could not be asked.
func unavailableBMCRecordingMembers(ctx context.Context, members []provisioning.BMCRecordingMember) []string {
	names := []string{}
	for _, member := range members {
		if member.Err == nil {
			continue
		}

		slog.WarnContext(ctx, "Failed to get the BMC recordings of cluster member", slog.String("member", member.MemberName), logger.Err(member.Err))

		names = append(names, member.MemberName)
	}

	slices.Sort(names)

	return names
}

func (s *serverService) GetBMCRecording(ctx context.Context, name string, id string) (*api.BMCRecordingManifest, error) {
	_, manifest, err := s.getBMCRecording(ctx, name, id)

	return manifest, err
}

// GetBMCRecordingArchive returns the zip of a recording.
func (s *serverService) GetBMCRecordingArchive(ctx context.Context, name string, id string) (_ io.ReadCloser, size int, _ error) {
	server, manifest, err := s.getBMCRecording(ctx, name, id)
	if err != nil {
		return nil, 0, err
	}

	return s.bmcRecording.GetArchive(ctx, server.ID, *manifest, nil)
}

// GetAnonymizedBMCRecordingArchive returns the zip of a recording. The
// identifying values of the server are replaced. The archive still has to be
// checked before it is published.
func (s *serverService) GetAnonymizedBMCRecordingArchive(ctx context.Context, name string, id string) (_ io.ReadCloser, size int, _ error) {
	server, manifest, err := s.getBMCRecording(ctx, name, id)
	if err != nil {
		return nil, 0, err
	}

	manifest.Member = ""
	rewrite := provisioning.NewBMCRecordingRewrite(*server, *manifest, config.GetNetwork().OperationsCenterAddress)

	return s.bmcRecording.GetArchive(ctx, server.ID, *manifest, rewrite)
}

func (s *serverService) GetBMCRecordingFile(ctx context.Context, name string, id string, filename string) (_ io.ReadCloser, size int64, _ error) {
	server, manifest, err := s.getBMCRecording(ctx, name, id)
	if err != nil {
		return nil, 0, err
	}

	return s.bmcRecording.GetFile(ctx, server.ID, *manifest, filename)
}

func (s *serverService) DeleteBMCRecording(ctx context.Context, name string, id string) error {
	server, err := s.getBMCRecordingServerByID(ctx, name, id)
	if err != nil {
		return err
	}

	ids, err := s.bmcRecording.GetIDs(ctx, server.ID)
	if err != nil {
		return err
	}

	if !slices.Contains(ids, id) {
		return domain.NewErrorf(domain.ErrNotFound, "", "BMC recording %q of server %q not found", id, name)
	}

	if s.isActiveBMCRecording(*server, id) || s.isStandaloneDeploymentBMCRecording(*server, id) {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "BMC recording %q of server %q is still in progress", id, name).
			WithHintf("Wait for the deployment to finish or cancel it first.")
	}

	entry, ok := s.lookupBMCRecordingSession(server.ID)
	if ok && entry.id == id {
		s.interruptBMCRecordingSession(ctx, server.ID, provisioning.BMCRecordingReasonNotContinued)
	}

	return s.bmcRecording.DeleteByID(ctx, server.ID, id)
}

// isStandaloneDeploymentBMCRecording reports if the active deployment of a
// standalone Operations Center still references the recording. This is also
// true for an interrupted session. A delete drops that session. The next step
// then opens the recording again and hides the gap.
func (s *serverService) isStandaloneDeploymentBMCRecording(server provisioning.Server, id string) bool {
	deployment := server.StatusInternal.Deployment
	if s.isClustered() || deployment == nil || !deployment.IsActive() || deployment.BMCRecording == nil {
		return false
	}

	return deployment.BMCRecording.ID == id
}

// PruneBMCRecordings removes the expired recordings and the recordings of
// deleted servers on this member. It also closes the sessions that are no
// longer used, for example on a former leader.
func (s *serverService) PruneBMCRecordings(ctx context.Context) error {
	if s.bmcRecording == nil {
		return nil
	}

	// Get the servers last. A recording is only created after its server.
	serverIDs, err := s.bmcRecording.GetServerIDs(ctx)
	if err != nil {
		return err
	}

	serverIDs = append(serverIDs, s.bmcRecordingSessionServerIDs()...)
	slices.Sort(serverIDs)
	serverIDs = slices.Compact(serverIDs)

	if len(serverIDs) == 0 {
		return nil
	}

	servers, err := s.repo.GetAll(ctx)
	if err != nil {
		return fmt.Errorf("Failed to get servers to prune the BMC recordings: %w", err)
	}

	names := make(map[int64]string, len(servers))
	for _, server := range servers {
		names[server.ID] = server.Name
	}

	var errs []error
	for _, serverID := range serverIDs {
		name, ok := names[serverID]
		if !ok {
			s.interruptBMCRecordingSession(ctx, serverID, provisioning.BMCRecordingReasonServerDeleted)

			errs = append(errs, s.bmcRecording.DeleteAll(ctx, serverID))

			continue
		}

		errs = append(errs, s.pruneBMCRecordingsOfServer(ctx, serverID, name))
	}

	return errors.Join(errs...)
}

// pruneBMCRecordingsOfServer skips a server that is being deployed right now.
// The next run prunes its recordings.
func (s *serverService) pruneBMCRecordingsOfServer(ctx context.Context, serverID int64, name string) error {
	run := s.acquireDeploymentRun(name)
	defer s.releaseDeploymentRun(name, run)

	if !run.mu.TryLock() {
		return nil
	}

	defer run.mu.Unlock()

	server, err := s.repo.GetByName(ctx, name)
	if errors.Is(err, domain.ErrNotFound) || (err == nil && server.ID != serverID) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("Failed to get server %q to prune the BMC recordings: %w", name, err)
	}

	// Retry settlement if an earlier server read or recording removal failed.
	entry, ok := s.lookupBMCRecordingSession(serverID)
	if ok && (!server.StatusInternal.Deployment.IsActive() || !s.isActiveBMCRecording(*server, entry.id)) {
		s.settleBMCRecording(ctx, slog.With(slog.String("name", name)), serverID, name)
	}

	ids, err := s.bmcRecording.GetIDs(ctx, serverID)
	if err != nil {
		return err
	}

	var errs []error
	for _, id := range ids {
		startedAt, err := provisioning.BMCRecordingStartedAt(id)
		if err != nil {
			errs = append(errs, err)
			continue
		}

		if s.isActiveBMCRecording(*server, id) {
			continue
		}

		// A recording with an unreadable manifest can be complete.
		ttl := config.BMCRecordingCompleteTTL

		manifest, err := s.bmcRecording.GetByID(ctx, serverID, id)
		if err == nil && manifest.Status != api.BMCRecordingStatusComplete {
			ttl = config.BMCRecordingIncompleteTTL
		}

		if s.now().Sub(startedAt) < ttl {
			continue
		}

		errs = append(errs, s.bmcRecording.DeleteByID(ctx, serverID, id))
	}

	return errors.Join(errs...)
}

// isActiveBMCRecording reports if the recording is the active one of the server.
func (s *serverService) isActiveBMCRecording(server provisioning.Server, id string) bool {
	return id != "" && s.activeBMCRecordingID(server) == id
}

// activeBMCRecordingID returns the ID of the recording on this member that is
// in progress, empty if there is none. An open recording stays active after the
// end of the deployment until it is finalized. A standalone Operations Center
// opens the recording with the next step after a restart.
func (s *serverService) activeBMCRecordingID(server provisioning.Server) string {
	deployment := server.StatusInternal.Deployment
	if deployment == nil || deployment.BMCRecording == nil {
		return ""
	}

	id := deployment.BMCRecording.ID

	entry, ok := s.lookupBMCRecordingSession(server.ID)
	if ok && entry.id == id && !entry.session.Interrupted() {
		return id
	}

	if !ok && deployment.IsActive() && !s.isClustered() {
		return id
	}

	return ""
}

// resolveBMCRecording sets the status of a recording that has not ended in its
// manifest. A crashed member can not update its manifest.
func (s *serverService) resolveBMCRecording(activeID string, manifest api.BMCRecordingManifest, member string) api.BMCRecordingManifest {
	manifest.Member = member

	if manifest.Status == api.BMCRecordingStatusComplete {
		return manifest
	}

	if manifest.Status == api.BMCRecordingStatusRecording && activeID != "" && manifest.RecordingID == activeID {
		return manifest
	}

	manifest.Status = api.BMCRecordingStatusIncomplete
	if manifest.IncompleteReason == "" {
		manifest.IncompleteReason = provisioning.BMCRecordingReasonNotFinished
	}

	return manifest
}

// bmcRecordingMemberName returns the name of this member, empty if it is not
// clustered or not known. The name is only informational.
func (s *serverService) bmcRecordingMemberName(ctx context.Context) string {
	if s.operationsCenterMember == nil {
		return ""
	}

	member, err := s.operationsCenterMember(ctx)
	if err != nil {
		slog.WarnContext(ctx, "Failed to get the name of this cluster member", logger.Err(err))
		return ""
	}

	if member == nil {
		return ""
	}

	return member.Name
}

func (s *serverService) getBMCRecording(ctx context.Context, name string, id string) (*provisioning.Server, *api.BMCRecordingManifest, error) {
	server, err := s.getBMCRecordingServerByID(ctx, name, id)
	if err != nil {
		return nil, nil, err
	}

	// Check this before the manifest is read, as for the list.
	activeID := s.activeBMCRecordingID(*server)

	manifest, err := s.bmcRecording.GetByID(ctx, server.ID, id)
	if err != nil {
		return nil, nil, err
	}

	resolved := s.resolveBMCRecording(activeID, *manifest, s.bmcRecordingMemberName(ctx))

	return server, &resolved, nil
}

// getBMCRecordingServerByID also checks the ID of the recording.
func (s *serverService) getBMCRecordingServerByID(ctx context.Context, name string, id string) (*provisioning.Server, error) {
	server, err := s.getBMCRecordingServer(ctx, name)
	if err != nil {
		return nil, err
	}

	err = provisioning.ValidateBMCRecordingID(id)
	if err != nil {
		return nil, err
	}

	return server, nil
}

func (s *serverService) getBMCRecordingServer(ctx context.Context, name string) (*provisioning.Server, error) {
	if s.bmcRecording == nil {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Recording the BMC traffic is not available")
	}

	if name == "" {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server name cannot be empty")
	}

	server, err := s.repo.GetByName(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("Failed to get server %q by name: %w", name, err)
	}

	return server, nil
}

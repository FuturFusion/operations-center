package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/shared/api"
)

func (s *serverService) GetBMCRecordings(ctx context.Context, name string) ([]api.BMCRecordingManifest, error) {
	server, err := s.getBMCRecordingServer(ctx, name)
	if err != nil {
		return nil, err
	}

	manifests, err := s.bmcRecording.GetAll(ctx, server.ID)
	if err != nil {
		return nil, err
	}

	for i := range manifests {
		manifests[i] = s.resolveBMCRecording(*server, manifests[i])
	}

	return manifests, nil
}

func (s *serverService) GetBMCRecording(ctx context.Context, name string, id string) (*api.BMCRecordingManifest, error) {
	_, manifest, err := s.getBMCRecording(ctx, name, id)

	return manifest, err
}

// GetBMCRecordingArchive returns the zip of a recording. With anonymize, the
// identifying values of the server are replaced. The archive still has to be
// checked before it is published.
func (s *serverService) GetBMCRecordingArchive(ctx context.Context, name string, id string, anonymize bool) (_ io.ReadCloser, size int, _ error) {
	server, manifest, err := s.getBMCRecording(ctx, name, id)
	if err != nil {
		return nil, 0, err
	}

	var rewrite *provisioning.BMCRecordingRewrite
	if anonymize {
		rewrite = provisioning.NewBMCRecordingRewrite(*server, *manifest, config.GetNetwork().OperationsCenterAddress)
	}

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

// isActiveBMCRecording reports if the deployment of the server is recorded
// with this recording on this member. A standalone Operations Center opens the
// recording with the next step after a restart. An open recording stays active
// after the end of the deployment until it is finalized.
func (s *serverService) isActiveBMCRecording(server provisioning.Server, id string) bool {
	deployment := server.StatusInternal.Deployment
	if deployment == nil || deployment.BMCRecording == nil || deployment.BMCRecording.ID != id {
		return false
	}

	entry, ok := s.lookupBMCRecordingSession(server.ID)
	if !ok {
		return deployment.IsActive() && !s.isClustered()
	}

	return entry.id == id && !entry.session.Interrupted()
}

// resolveBMCRecording sets the status of a recording that has not ended in its
// manifest. A crashed member can not update its manifest.
func (s *serverService) resolveBMCRecording(server provisioning.Server, manifest api.BMCRecordingManifest) api.BMCRecordingManifest {
	if manifest.Status == api.BMCRecordingStatusComplete {
		return manifest
	}

	if manifest.Status == api.BMCRecordingStatusRecording && s.isActiveBMCRecording(server, manifest.RecordingID) {
		return manifest
	}

	manifest.Status = api.BMCRecordingStatusIncomplete
	if manifest.IncompleteReason == "" {
		manifest.IncompleteReason = provisioning.BMCRecordingReasonNotFinished
	}

	return manifest
}

func (s *serverService) getBMCRecording(ctx context.Context, name string, id string) (*provisioning.Server, *api.BMCRecordingManifest, error) {
	server, err := s.getBMCRecordingServerByID(ctx, name, id)
	if err != nil {
		return nil, nil, err
	}

	manifest, err := s.bmcRecording.GetByID(ctx, server.ID, id)
	if err != nil {
		return nil, nil, err
	}

	resolved := s.resolveBMCRecording(*server, *manifest)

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

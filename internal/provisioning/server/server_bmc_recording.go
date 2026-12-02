package server

import (
	"context"
	"fmt"
	"io"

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

	return s.bmcRecording.DeleteByID(ctx, server.ID, id)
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

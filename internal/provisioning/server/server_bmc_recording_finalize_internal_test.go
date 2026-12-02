package server

import (
	"context"
	"crypto/tls"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	repoMock "github.com/FuturFusion/operations-center/internal/provisioning/repo/mock"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/shared/api"
)

const finalizeTestRecordingID = "20261027T081500Z"

// finalizeTestSession stores the manifest like the real session, but runs
// beforeStore right before it.
type finalizeTestSession struct {
	testBMCRecordingSession

	manifest    *api.BMCRecordingManifest
	beforeStore func()
}

func (s *finalizeTestSession) Finalize(ctx context.Context, deployment provisioning.ServerDeployment) error {
	s.beforeStore()
	s.manifest.Status = api.BMCRecordingStatusComplete

	return nil
}

// newFinalizeTestService returns a service with an open recording, whose
// deployment has ended. The mock returns the stored manifest.
func newFinalizeTestService(t *testing.T) (*serverService, *finalizeTestSession, *repoMock.BMCRecordingRepoMock) {
	t.Helper()

	serverRepo := &repoMock.ServerRepoMock{
		GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
			return &provisioning.Server{
				ID:   7,
				Name: name,
				StatusInternal: provisioning.ServerStatusInternal{
					Deployment: &provisioning.ServerDeployment{
						State:        api.ServerDeploymentStateCompleted,
						BMCRecording: &provisioning.ServerDeploymentBMCRecording{ID: finalizeTestRecordingID},
					},
				},
			}, nil
		},
	}

	session := &finalizeTestSession{
		manifest:    &api.BMCRecordingManifest{RecordingID: finalizeTestRecordingID, Status: api.BMCRecordingStatusRecording},
		beforeStore: func() {},
	}

	recordingRepo := &repoMock.BMCRecordingRepoMock{
		GetByIDFunc: func(ctx context.Context, serverID int64, id string) (*api.BMCRecordingManifest, error) {
			manifest := *session.manifest

			return &manifest, nil
		},
		GetAllFunc: func(ctx context.Context, serverID int64) ([]api.BMCRecordingManifest, error) {
			return []api.BMCRecordingManifest{*session.manifest}, nil
		},
	}

	svc := New(serverRepo, nil, nil, nil, nil, nil, nil, tls.Certificate{},
		WithBMCRecordingRepo(recordingRepo),
		WithClustered(func() bool { return true }),
	)
	svc.bmcRecordingSessions[7] = bmcRecordingSession{id: finalizeTestRecordingID, session: session}

	return svc, session, recordingRepo
}

func TestServerService_BMCRecordingStatusUntilFinalized(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		get  func(ctx context.Context, svc *serverService) (api.BMCRecordingStatus, error)
	}{
		{
			name: "show",
			get: func(ctx context.Context, svc *serverService) (api.BMCRecordingStatus, error) {
				manifest, err := svc.GetBMCRecording(ctx, "one", finalizeTestRecordingID)
				if err != nil {
					return "", err
				}

				return manifest.Status, nil
			},
		},
		{
			name: "list",
			get: func(ctx context.Context, svc *serverService) (api.BMCRecordingStatus, error) {
				manifests, err := svc.GetBMCRecordings(ctx, "one")
				if err != nil {
					return "", err
				}

				return manifests[0].Status, nil
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name+" before and while the recording is finalized", func(t *testing.T) {
			t.Parallel()

			// Setup
			svc, session, _ := newFinalizeTestService(t)

			var (
				whileStatus api.BMCRecordingStatus
				errWhile    error
			)

			session.beforeStore = func() {
				whileStatus, errWhile = tc.get(t.Context(), svc)
			}

			// Run test
			beforeStatus, errBefore := tc.get(t.Context(), svc)
			svc.settleBMCRecording(t.Context(), slog.Default(), 7, "one")
			afterStatus, errAfter := tc.get(t.Context(), svc)

			// Assert
			require.NoError(t, errBefore)
			require.NoError(t, errWhile)
			require.NoError(t, errAfter)
			require.Equal(t, api.BMCRecordingStatusRecording, beforeStatus, "an ended deployment does not make the recording incomplete")
			require.Equal(t, api.BMCRecordingStatusRecording, whileStatus, "the session is kept until the manifest is written")
			require.Equal(t, api.BMCRecordingStatusComplete, afterStatus)
			require.Empty(t, svc.bmcRecordingSessions, "a finalized session is dropped")
		})

		t.Run(tc.name+" reads the manifest right before the recording is finalized", func(t *testing.T) {
			t.Parallel()

			// Setup
			svc, session, recordingRepo := newFinalizeTestService(t)

			recordingRepo.GetByIDFunc = func(ctx context.Context, serverID int64, id string) (*api.BMCRecordingManifest, error) {
				manifest := *session.manifest

				svc.settleBMCRecording(ctx, slog.Default(), 7, "one")

				return &manifest, nil
			}

			recordingRepo.GetAllFunc = func(ctx context.Context, serverID int64) ([]api.BMCRecordingManifest, error) {
				manifest := *session.manifest

				svc.settleBMCRecording(ctx, slog.Default(), 7, "one")

				return []api.BMCRecordingManifest{manifest}, nil
			}

			// Run test
			status, err := tc.get(t.Context(), svc)

			// Assert
			require.NoError(t, err)
			require.Equal(t, api.BMCRecordingStatusRecording, status, "an outdated manifest is not reported as incomplete")
			require.Equal(t, api.BMCRecordingStatusComplete, session.manifest.Status)
		})
	}
}

func TestServerService_DeleteBMCRecordingUntilFinalized(t *testing.T) {
	t.Parallel()

	// Setup
	svc, _, recordingRepo := newFinalizeTestService(t)

	recordingRepo.GetIDsFunc = func(ctx context.Context, serverID int64) ([]string, error) {
		return []string{finalizeTestRecordingID}, nil
	}

	recordingRepo.DeleteByIDFunc = func(ctx context.Context, serverID int64, id string) error {
		return nil
	}

	// Run test
	errBefore := svc.DeleteBMCRecording(t.Context(), "one", finalizeTestRecordingID)
	deletesBefore := len(recordingRepo.DeleteByIDCalls())

	svc.settleBMCRecording(t.Context(), slog.Default(), 7, "one")

	errAfter := svc.DeleteBMCRecording(t.Context(), "one", finalizeTestRecordingID)
	deletesAfter := len(recordingRepo.DeleteByIDCalls())

	// Assert
	errassert.OperationNotPermittedError(t, errBefore, "a recording can not be deleted before it is finalized")
	require.Zero(t, deletesBefore)
	require.NoError(t, errAfter)
	require.Equal(t, 1, deletesAfter)
}

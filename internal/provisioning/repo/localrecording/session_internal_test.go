package localrecording

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/util/testing/fsroot"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestSession_failedFile(t *testing.T) {
	t.Parallel()

	startedAt := time.Date(2026, 10, 27, 8, 15, 0, 0, time.UTC)

	tests := []struct {
		name string
		run  func(t *testing.T, session provisioning.BMCRecordingSession) error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "record",
			run: func(t *testing.T, session provisioning.BMCRecordingSession) error {
				t.Helper()

				session.Record(t.Context(), api.BMCRecordingExchange{Method: "GET"})

				return session.Finalize(t.Context(), provisioning.ServerDeployment{State: api.ServerDeploymentStateCompleted})
			},

			assertErr: require.NoError,
		},
		{
			name: "finalize",
			run: func(t *testing.T, session provisioning.BMCRecordingSession) error {
				t.Helper()

				return session.Finalize(t.Context(), provisioning.ServerDeployment{State: api.ServerDeploymentStateCompleted})
			},

			assertErr: require.Error,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := New(fsroot.Open(t, t.TempDir()))

			opened, err := repo.Open(t.Context(), provisioning.Server{ID: 7, Name: "one"}, provisioning.ServerDeployment{StartedAt: startedAt})
			require.NoError(t, err)

			recording, ok := opened.(*session)
			require.True(t, ok)

			// Every later access to the closed file fails.
			require.NoError(t, recording.file.Close())

			// Run test
			err = tc.run(t, recording)

			// Assert
			tc.assertErr(t, err)
			require.True(t, recording.Interrupted(), "a failure interrupts the recording")

			manifest, err := repo.GetByID(t.Context(), 7, provisioning.BMCRecordingID(startedAt))
			require.NoError(t, err)
			require.Equal(t, api.BMCRecordingStatusIncomplete, manifest.Status, "a recording with a gap is never complete")
			require.Equal(t, provisioning.BMCRecordingReasonWriteFailed, manifest.IncompleteReason)
		})
	}
}

func TestSession_failedManifestWrite(t *testing.T) {
	t.Parallel()

	// Setup
	startedAt := time.Date(2026, 10, 27, 8, 15, 0, 0, time.UTC)
	storageDir := t.TempDir()
	repo := New(fsroot.Open(t, storageDir))

	opened, err := repo.Open(t.Context(), provisioning.Server{ID: 7, Name: "one"}, provisioning.ServerDeployment{StartedAt: startedAt})
	require.NoError(t, err)

	recording, ok := opened.(*session)
	require.True(t, ok)

	recording.Record(t.Context(), api.BMCRecordingExchange{Method: "GET"})

	// A directory in place of the manifest fails every write of it.
	manifestPath := filepath.Join(storageDir, recording.dir, manifestFilename)
	require.NoError(t, os.Remove(manifestPath))
	require.NoError(t, os.Mkdir(manifestPath, 0o700))

	// Run test
	errFinalize := recording.Finalize(t.Context(), provisioning.ServerDeployment{State: api.ServerDeploymentStateCompleted})
	interrupted := recording.Interrupted()

	require.NoError(t, os.Remove(manifestPath))
	errInterrupt := recording.Interrupt(t.Context(), provisioning.BMCRecordingReasonNotContinued)

	// Assert
	require.Error(t, errFinalize, "the failed write is reported")
	require.True(t, interrupted, "a failed write interrupts the recording")
	require.NoError(t, errInterrupt, "a later interrupt stores the reason")

	manifest, err := repo.GetByID(t.Context(), 7, provisioning.BMCRecordingID(startedAt))
	require.NoError(t, err)
	require.Equal(t, api.BMCRecordingStatusIncomplete, manifest.Status, "a recording without its outcome is never complete")
	require.Equal(t, provisioning.BMCRecordingReasonWriteFailed, manifest.IncompleteReason, "the first reason is kept")
	require.Equal(t, int64(1), manifest.Exchanges, "the exchanges are counted")
}

package localrecording

import (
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

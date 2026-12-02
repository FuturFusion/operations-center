package localrecording_test

import (
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/localrecording"
	"github.com/FuturFusion/operations-center/internal/util/testing/fsroot"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestBMCRecording_GetArchiveAnonymizedAfterAddressChange(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		end  func(t *testing.T, session provisioning.BMCRecordingSession) error
	}{
		{
			name: "interrupted recording",
			end: func(t *testing.T, session provisioning.BMCRecordingSession) error {
				t.Helper()

				return session.Interrupt(t.Context(), provisioning.BMCRecordingReasonWriteFailed)
			},
		},
		{
			name: "recording that has not ended",
			end: func(t *testing.T, session provisioning.BMCRecordingSession) error {
				t.Helper()

				return nil
			},
		},
		{
			name: "complete recording",
			end: func(t *testing.T, session provisioning.BMCRecordingSession) error {
				t.Helper()

				return session.Finalize(t.Context(), testDeployment(startedAt))
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := localrecording.New(fsroot.Open(t, t.TempDir()), localrecording.WithOperationsCenterAddress(func() string {
				return "https://old-oc.corp.example.net:7443"
			}))

			// The media is not attached yet when the recording is opened.
			deployment := testDeployment(startedAt)
			deployment.MediaURL = ""

			session, err := repo.Open(t.Context(), testServer(), deployment)
			require.NoError(t, err)

			session.Record(t.Context(), api.BMCRecordingExchange{
				Method:      "POST",
				RequestBody: `{"Image":"https://OLD-OC.corp.example.net:7443/media/seed01.iso"}`,
			})
			require.NoError(t, tc.end(t, session))

			manifest, err := repo.GetByID(t.Context(), serverID, recordingID)
			require.NoError(t, err)

			rewrite := provisioning.NewBMCRecordingRewrite(testServer(), *manifest, "https://new-oc.corp.example.net:7443")

			// Run test
			rc, _, err := repo.GetArchive(t.Context(), serverID, *manifest, rewrite)
			require.NoError(t, err)

			defer rc.Close()

			content, err := io.ReadAll(rc)
			require.NoError(t, err)

			// Assert
			text := anonymizedArchiveText(t, content)

			require.Equal(t, "https://old-oc.corp.example.net:7443", manifest.OperationsCenterAddress)
			require.NotRegexp(t, "(?i)old-oc", text, "the address in the manifest and in the exchanges is replaced")
			require.Contains(t, text, "operations-center.example:7443/media/seed01.iso")
		})
	}
}

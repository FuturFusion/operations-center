package api_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/shared/api"
)

func TestBMCRecordingStatus_UnmarshalText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		text string

		want      api.BMCRecordingStatus
		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "recording",
			text: "recording",

			want:      api.BMCRecordingStatusRecording,
			assertErr: require.NoError,
		},
		{
			name: "complete",
			text: "complete",

			want:      api.BMCRecordingStatusComplete,
			assertErr: require.NoError,
		},
		{
			name: "incomplete",
			text: "incomplete",

			want:      api.BMCRecordingStatusIncomplete,
			assertErr: require.NoError,
		},
		{
			name: "error - empty",
			text: "",

			want:      "",
			assertErr: require.Error,
		},
		{
			name: "error - unknown",
			text: "foo",

			want:      "",
			assertErr: require.Error,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var status api.BMCRecordingStatus

			// Run test
			err := status.UnmarshalText([]byte(tc.text))

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.want, status, "only a known status is set")
		})
	}
}

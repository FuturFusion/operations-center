package image

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func Test_displaySecrets(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value string

		want string
	}{
		{
			name:  "no secret",
			value: "https://images.example.com",

			want: "https://images.example.com",
		},
		{
			name:  "hidden secrets",
			value: "https://[REDACTED]@images.example.com?token=[REDACTED]",

			want: "https://***@images.example.com?token=***",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := displaySecrets(tc.value)

			// Assert
			require.Equal(t, tc.want, got, "Every placeholder is shown as stars")
		})
	}
}

package provisioning

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_displaySecret(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value string

		want string
	}{
		{
			name:  "secret",
			value: "secret",

			want: "secret",
		},
		{
			name:  "hidden secret",
			value: api.Redacted,

			want: "***",
		},
		{
			name:  "empty",
			value: "",

			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := displaySecret(tc.value)

			// Assert
			require.Equal(t, tc.want, got, "The shown value")
		})
	}
}

package api

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/shared/api/system"
)

func Test_oidcEnabled(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		cfg  system.SecurityOIDC

		want bool
	}{
		{
			name: "not configured",
			cfg:  system.SecurityOIDC{},
			want: false,
		},
		{
			name: "issuer only",
			cfg:  system.SecurityOIDC{Issuer: "https://idp.example.com"},
			want: false,
		},
		{
			name: "client ID only",
			cfg:  system.SecurityOIDC{ClientID: "client"},
			want: false,
		},
		{
			name: "issuer and client ID",
			cfg:  system.SecurityOIDC{Issuer: "https://idp.example.com", ClientID: "client"},
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := oidcEnabled(tc.cfg)

			// Assert
			require.Equal(t, tc.want, got)
		})
	}
}

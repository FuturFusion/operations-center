package incus_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	incustls "github.com/lxc/incus/v7/shared/tls"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/adapter/incus"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	securitytls "github.com/FuturFusion/operations-center/internal/security/tls"
)

func TestClient_updateConfig_unavailable(t *testing.T) {
	t.Parallel()

	unavailable := func(t require.TestingT, err error, _ ...any) {
		require.ErrorIs(t, err, domain.ErrUnavailable)
		require.Equal(t, `Failed to connect to server "one"`, domain.UserMessage(err), "the message hides the technical details")
	}

	tests := []struct {
		name          string
		skipGetServer bool
		connectionURL func(server *httptest.Server) string

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:          "error - connection refused",
			skipGetServer: true,
			connectionURL: func(server *httptest.Server) string {
				server.Close()

				return server.URL
			},

			assertErr: unavailable,
		},
		{
			name:          "error - connection refused while connecting",
			skipGetServer: false,
			connectionURL: func(server *httptest.Server) string {
				server.Close()

				return server.URL
			},

			assertErr: unavailable,
		},
		{
			name:          "error - untrusted certificate",
			skipGetServer: true,
			connectionURL: func(server *httptest.Server) string { return server.URL },

			assertErr: unavailable,
		},
		{
			name:          "error - invalid connection URL",
			skipGetServer: true,
			connectionURL: func(server *httptest.Server) string { return ":" },

			assertErr: func(t require.TestingT, err error, _ ...any) {
				require.Error(t, err)
				require.NotErrorIs(t, err, domain.ErrUnavailable, "an invalid URL is not a connection failure")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			certPEM, keyPEM, err := incustls.GenerateMemCert(true, false)
			require.NoError(t, err)

			server := httptest.NewTLSServer(http.NotFoundHandler())
			t.Cleanup(server.Close)

			client := incus.New(securitytls.NewClientKeypairHolder(string(certPEM), string(keyPEM)), incus.WithSkipGetServer(tc.skipGetServer))

			target := provisioning.Server{
				Name:          "one",
				ConnectionURL: tc.connectionURL(server),
			}

			// Run test
			_, getErr := client.GetUpdateConfig(t.Context(), target)
			updateErr := client.UpdateUpdateConfig(t.Context(), target, provisioning.ServerSystemUpdate{})

			// Assert
			tc.assertErr(t, getErr)
			tc.assertErr(t, updateErr)
		})
	}
}

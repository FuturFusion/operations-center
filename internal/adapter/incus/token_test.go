package incus_test

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/adapter/incus"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/environment/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
)

func TestClient_GetSecurityConfig_self(t *testing.T) {
	t.Parallel()

	respond := func(statusCode int, body string) func(t *testing.T, listener net.Listener) {
		return func(t *testing.T, listener net.Listener) {
			t.Helper()

			mux := http.NewServeMux()
			mux.HandleFunc("GET /1.0", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"type": "sync", "metadata": {}}`))
			})
			mux.HandleFunc("GET /os/1.0/system/security", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(statusCode)
				_, _ = w.Write([]byte(body))
			})

			server := httptest.NewUnstartedServer(mux)
			_ = server.Listener.Close()
			server.Listener = listener
			server.Start()
			t.Cleanup(server.Close)
		}
	}

	refuse := func(t *testing.T, listener net.Listener) {
		t.Helper()

		// Keep the socket file, so the connection is refused.
		listener.(*net.UnixListener).SetUnlinkOnClose(false)
		require.NoError(t, listener.Close())
	}

	unavailable := func(t require.TestingT, err error, _ ...any) {
		require.ErrorIs(t, err, domain.ErrUnavailable)
		require.True(t, domain.IsRetryableError(err), "a failed connection is retryable")
		require.Equal(t, "Hypervisor OS is not reachable", domain.UserMessage(err), "the message hides the technical details")
	}

	tests := []struct {
		name  string
		serve func(t *testing.T, listener net.Listener)

		assertErr require.ErrorAssertionFunc
		wantCerts []string
	}{
		{
			name:  "success",
			serve: respond(http.StatusOK, `{"type": "sync", "metadata": {"config": {"custom_ca_certs": ["cert"]}}}`),

			assertErr: require.NoError,
			wantCerts: []string{"cert"},
		},
		{
			name:  "error - IncusOS down",
			serve: respond(http.StatusBadGateway, ""),

			assertErr: unavailable,
			wantCerts: nil,
		},
		{
			name:  "error - connection refused",
			serve: refuse,

			assertErr: func(t require.TestingT, err error, _ ...any) {
				unavailable(t, err)
				require.ErrorIs(t, err, syscall.ECONNREFUSED, "the cause is kept for the log")
			},
			wantCerts: nil,
		},
		{
			name:  "error - permanent",
			serve: respond(http.StatusInternalServerError, `{"type": "error", "error": "`+boom.Error.Error()+`", "error_code": 500}`),

			assertErr: func(t require.TestingT, err error, _ ...any) {
				require.ErrorContains(t, err, boom.Error.Error())
				require.NotErrorIs(t, err, domain.ErrUnavailable)
				require.False(t, domain.IsRetryableError(err), "a permanent error is not retryable")
			},
			wantCerts: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			// The path of a unix socket is limited to about 100 characters, t.TempDir contains the test name.
			dir, err := os.MkdirTemp("", "oc") //nolint:usetesting // See above.
			require.NoError(t, err)
			t.Cleanup(func() { _ = os.RemoveAll(dir) })

			socket := filepath.Join(dir, "s")
			listener, err := net.Listen("unix", socket)
			require.NoError(t, err)

			tc.serve(t, listener)

			client := incus.New(nil, incus.WithEnvironment(&mock.EnvironmentMock{
				GetUnixSocketFunc: func() string { return socket },
			}))

			// Run test
			got, err := client.GetSecurityConfig(t.Context(), provisioning.ServerSelf)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantCerts, got.Config.CustomCACerts)
		})
	}
}

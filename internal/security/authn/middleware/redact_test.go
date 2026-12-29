package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/security/authn/middleware"
	"github.com/FuturFusion/operations-center/internal/security/authn/unixsocket"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
)

func TestAutherWithSlog_redactsRequestURI(t *testing.T) {
	t.Parallel()

	const token = "b5e2c1a4-6f0d-4c39-9a53-0f1f6f3e7a11"

	tests := []struct {
		name string
		uri  string

		wantLog string
	}{
		{
			name: "token in query",
			uri:  "/1.0/provisioning/servers?token=" + token,

			wantLog: "POST /1.0/provisioning/servers?token=[REDACTED]",
		},
		{
			name: "token in path",
			uri:  "/1.0/provisioning/tokens/" + token + "/seeds/default",

			wantLog: "POST /1.0/provisioning/tokens/[REDACTED]/seeds/default",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, true, true)
			auther := middleware.NewAutherWithSlog(unixsocket.UnixSocket{})

			// Run test
			_, _, _, err := auther.Auth(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodPost, tc.uri, http.NoBody))

			// Assert
			require.NoError(t, err)
			require.Contains(t, logBuf.String(), tc.wantLog)
			require.NotContains(t, logBuf.String(), token)
		})
	}
}

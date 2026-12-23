package middleware_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/internal/security/authz/middleware"
	"github.com/FuturFusion/operations-center/internal/security/authz/unixsocket"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
)

func TestAuthorizerWithSlog_redactsURL(t *testing.T) {
	t.Parallel()

	const token = "b5e2c1a4-6f0d-4c39-9a53-0f1f6f3e7a11"

	tests := []struct {
		name string
		url  *url.URL
	}{
		{name: "first query parameter", url: &url.URL{Path: "/1.0/provisioning/servers/one", RawQuery: "token=" + token}},
		{name: "second query parameter", url: &url.URL{Path: "/1.0/provisioning/servers/one", RawQuery: "force=1&token=" + token}},
		{name: "path", url: &url.URL{Path: "/1.0/provisioning/tokens/" + token, RawQuery: ""}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, true, true)
			authorizer := middleware.NewAuthorizerWithSlog(unixsocket.New())
			details := &authz.RequestDetails{Protocol: "unix", URL: tc.url, Method: http.MethodPost}

			// Run test
			err := authorizer.CheckPermission(ctx, details, authz.ObjectServer(), authz.EntitlementCanView)

			// Assert
			require.NoError(t, err)
			require.Contains(t, logBuf.String(), "/1.0/provisioning/")
			require.Contains(t, logBuf.String(), "[REDACTED]")
			require.NotContains(t, logBuf.String(), token)
		})
	}
}

package openfga

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"

	openfga "github.com/openfga/go-sdk"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
)

func Test_isAuthorizationModelEqual(t *testing.T) {
	t.Parallel()

	loadModel := func(t *testing.T, body []byte) openfga.WriteAuthorizationModelRequest {
		t.Helper()

		var model openfga.WriteAuthorizationModelRequest
		err := json.Unmarshal(body, &model)
		require.NoError(t, err)

		return model
	}

	readFile := func(t *testing.T, name string) []byte {
		t.Helper()

		body, err := os.ReadFile(name)
		require.NoError(t, err)

		return body
	}

	// model_v1_openfga.json is model_v1.json as returned by OpenFGA.
	latestV1 := loadModel(t, readFile(t, "testdata/model_v1_openfga.json"))

	tests := []struct {
		name    string
		builtin []byte

		want bool
	}{
		{
			name:    "equal - same model in OpenFGA representation",
			builtin: readFile(t, "testdata/model_v1.json"),

			want: true,
		},
		{
			name:    "not equal - built in model has changed",
			builtin: []byte(authModel),

			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := isAuthorizationModelEqual(loadModel(t, tc.builtin), latestV1)
			require.NoError(t, err)

			require.Equal(t, tc.want, got)
		})
	}
}

func TestFGA_CheckPermission(t *testing.T) {
	t.Parallel()

	const token = "b5e2c1a4-6f0d-4c39-9a53-0f1f6f3e7a11"

	tests := []struct {
		name       string
		statusCode int
		body       string

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:       "allowed",
			statusCode: http.StatusOK,
			body:       `{"allowed": true}`,

			assertErr: require.NoError,
		},
		{
			name:       "denied",
			statusCode: http.StatusOK,
			body:       `{"allowed": false}`,

			assertErr: errassert.Contains("User does not have entitlement"),
		},
		{
			name:       "check fails",
			statusCode: http.StatusBadRequest,
			body:       `{"code": "validation_error", "message": "invalid"}`,

			assertErr: errassert.Contains("Failed to check OpenFGA relation"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.statusCode)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(svr.Close)

			fgaClient, err := newClient(svr.URL, "api-token", "01ARZ3NDEKTSV4RRFFQ69G5FAV")
			require.NoError(t, err)

			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, true)
			details := &authz.RequestDetails{
				Username: "user",
				Protocol: "oidc",
				Method:   http.MethodGet,
				URL:      &url.URL{Path: "/1.0/provisioning/tokens/" + token},
			}

			// Run test
			err = FGA{client: fgaClient}.CheckPermission(ctx, details, authz.ObjectServer(), authz.EntitlementCanView)

			// Assert
			tc.assertErr(t, err)
			require.Contains(t, logBuf.String(), "url=/1.0/provisioning/tokens/[REDACTED]")
			require.NotContains(t, logBuf.String(), token)
		})
	}
}

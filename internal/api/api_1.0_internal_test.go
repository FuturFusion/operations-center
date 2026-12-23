package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/security/authn"
	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_api10Get(t *testing.T) {
	t.Parallel()

	testEnvironment := api.ServerEnvironment{ServerClustered: true, ServerName: "oc01", ServerAddress: "192.0.2.11:8443", DeployableApplications: []string{"incus-lts-7.0", "migration-manager", "operations-center"}}

	tests := []struct {
		name    string
		request func() *http.Request

		oidcEnabled bool

		wantAuth        string
		wantAuthMethods []string
		wantEnvironment *api.ServerEnvironment
	}{
		{
			name: "untrusted - no authentication context values",
			request: func() *http.Request {
				return httptest.NewRequest(http.MethodGet, "/1.0", http.NoBody)
			},

			oidcEnabled: false,

			wantAuth:        api.AuthenticationUntrusted,
			wantAuthMethods: []string{api.AuthenticationMethodTLS},
			wantEnvironment: nil,
		},
		{
			name: "untrusted - not authenticated with empty protocol",
			request: func() *http.Request {
				return newRequestWithAuthContext(false, "")
			},

			oidcEnabled: false,

			wantAuth:        api.AuthenticationUntrusted,
			wantAuthMethods: []string{api.AuthenticationMethodTLS},
			wantEnvironment: nil,
		},
		{
			name: "untrusted - not authenticated with protocol present",
			request: func() *http.Request {
				return newRequestWithAuthContext(false, api.AuthenticationMethodTLS)
			},

			oidcEnabled: false,

			wantAuth:        api.AuthenticationUntrusted,
			wantAuthMethods: []string{api.AuthenticationMethodTLS},
			wantEnvironment: nil,
		},
		{
			name: "untrusted - authenticated without protocol",
			request: func() *http.Request {
				return newRequestWithAuthContext(true, "")
			},

			oidcEnabled: false,

			wantAuth:        api.AuthenticationUntrusted,
			wantAuthMethods: []string{api.AuthenticationMethodTLS},
			wantEnvironment: nil,
		},
		{
			name: "trusted - tls",
			request: func() *http.Request {
				return newRequestWithAuthContext(true, api.AuthenticationMethodTLS)
			},

			oidcEnabled: false,

			wantAuth:        api.AuthenticationMethodTLS,
			wantAuthMethods: []string{api.AuthenticationMethodTLS},
			wantEnvironment: &testEnvironment,
		},
		{
			name: "trusted - oidc",
			request: func() *http.Request {
				return newRequestWithAuthContext(true, api.AuthenticationMethodOIDC)
			},

			oidcEnabled: true,

			wantAuth:        api.AuthenticationMethodOIDC,
			wantAuthMethods: []string{api.AuthenticationMethodOIDC, api.AuthenticationMethodTLS},
			wantEnvironment: &testEnvironment,
		},
		{
			name: "trusted - unix",
			request: func() *http.Request {
				return newRequestWithAuthContext(true, api.AuthenticationMethodUnix)
			},

			oidcEnabled: false,

			wantAuth:        api.AuthenticationMethodUnix,
			wantAuthMethods: []string{api.AuthenticationMethodTLS},
			wantEnvironment: &testEnvironment,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()

			handler := &api10Handler{environment: func() api.ServerEnvironment { return testEnvironment }, oidcEnabled: func() bool { return tc.oidcEnabled }}

			err := handler.api10Get(tc.request()).Render(recorder)
			require.NoError(t, err)

			var apiResponse api.Response
			err = json.Unmarshal(recorder.Body.Bytes(), &apiResponse)
			require.NoError(t, err)

			var serverInfo api.ServerTrusted
			err = apiResponse.MetadataAsStruct(&serverInfo)
			require.NoError(t, err)

			require.Equal(t, tc.wantAuth, serverInfo.Auth)
			require.Equal(t, tc.wantAuthMethods, serverInfo.AuthMethods, "oidc is only listed if it is configured")
			require.Equal(t, tc.wantEnvironment, serverInfo.Environment, "only trusted clients get the environment")
		})
	}
}

func newRequestWithAuthContext(authenticated bool, protocol string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/1.0", http.NoBody)

	ctx := context.WithValue(req.Context(), authn.CtxAuthenticated, authenticated)
	ctx = context.WithValue(ctx, authn.CtxProtocol, protocol)

	return req.WithContext(ctx)
}

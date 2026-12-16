package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/security/authn"
	"github.com/FuturFusion/operations-center/internal/security/authz"
)

func Test_routeEntitlements(t *testing.T) {
	t.Parallel()

	registerServer := func(router Router, authorizer *authz.Authorizer) {
		registerProvisioningServerHandler(router, "", authorizer, nil, nil)
	}

	registerToken := func(router Router, authorizer *authz.Authorizer) {
		registerProvisioningTokenHandler(router, authorizer, nil, nil, forwarder{clustered: func() bool { return false }})
	}

	tests := []struct {
		name     string
		register func(router Router, authorizer *authz.Authorizer)
		method   string
		target   string

		wantEntitlement authz.Entitlement
	}{
		{
			name:     "server BMC dump",
			register: registerServer,
			method:   http.MethodPost,
			target:   "/one/bmc/:dump",

			wantEntitlement: authz.EntitlementCanDebug,
		},
		{
			name:     "token image post",
			register: registerToken,
			method:   http.MethodPost,
			target:   "/b32d0079-c48b-4957-b1cb-bef54125c861/image",

			wantEntitlement: authz.EntitlementCanCreate,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			viewer := &grantingAuthorizer{granted: []authz.Entitlement{authz.EntitlementCanView}}
			var authorizer authz.Authorizer = viewer

			authenticator := authn.New([]authn.Auther{dummyAuthenticator{}})
			serveMux := http.NewServeMux()
			router := newRouter(serveMux).AddMiddlewares(authenticator.Middleware())
			tc.register(router, &authorizer)

			req := httptest.NewRequest(tc.method, tc.target, nil)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()

			// Run test
			serveMux.ServeHTTP(rec, req)

			// Assert
			require.Equal(t, http.StatusForbidden, rec.Code, "A viewer is rejected")
			require.Equal(t, []authz.Entitlement{tc.wantEntitlement}, viewer.denied, "The route requires the expected entitlement")
		})
	}
}

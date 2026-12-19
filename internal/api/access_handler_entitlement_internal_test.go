package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	provisioningMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/security/authn"
	"github.com/FuturFusion/operations-center/internal/security/authz"
)

func Test_routeEntitlements(t *testing.T) {
	t.Parallel()

	registerServer := func(router Router, authorizer *authz.Authorizer) {
		registerProvisioningServerHandler(router, "", authorizer, nil, nil)
	}

	registerToken := func(router Router, authorizer *authz.Authorizer) {
		registerProvisioningTokenHandler(router, authorizer, &provisioningMock.TokenServiceMock{
			GetTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) (*provisioning.TokenSeed, error) {
				return &provisioning.TokenSeed{Name: name, Public: false}, nil
			},
		}, nil, forwarder{clustered: func() bool { return false }})
	}

	const tokenUUID = "b32d0079-c48b-4957-b1cb-bef54125c861"

	registerCluster := func(router Router, authorizer *authz.Authorizer) {
		registerProvisioningClusterHandler(router, authorizer, nil, nil, forwarder{clustered: func() bool { return false }})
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
			target:   "/" + tokenUUID + "/image",

			wantEntitlement: authz.EntitlementCanCreate,
		},
		{
			name:     "token list",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/",

			wantEntitlement: authz.EntitlementCanEdit,
		},
		{
			name:     "token get",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID,

			wantEntitlement: authz.EntitlementCanEdit,
		},
		{
			name:     "token image get",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID + "/image/" + tokenUUID,

			wantEntitlement: authz.EntitlementCanEdit,
		},
		{
			name:     "token provider config get",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID + "/provider-config",

			wantEntitlement: authz.EntitlementCanEdit,
		},
		{
			name:     "token seed list",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID + "/seeds",

			wantEntitlement: authz.EntitlementCanEdit,
		},
		{
			name:     "token seed get",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID + "/seeds/one",

			wantEntitlement: authz.EntitlementCanEdit,
		},
		{
			name:     "token seed image get of a private seed",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID + "/seeds/one/architecture/x86_64/type/iso/file.iso",

			wantEntitlement: authz.EntitlementCanEdit,
		},
		{
			name:     "cluster artifact archive get",
			register: registerCluster,
			method:   http.MethodGet,
			target:   "/one/artifacts/terraform-configuration?archive=zip",

			wantEntitlement: authz.EntitlementCanEdit,
		},
		{
			name:     "cluster artifact file get",
			register: registerCluster,
			method:   http.MethodGet,
			target:   "/one/artifacts/terraform-configuration/main.tf",

			wantEntitlement: authz.EntitlementCanEdit,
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

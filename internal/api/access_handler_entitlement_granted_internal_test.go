package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/lxc/incus-os/incus-osd/api/images"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	provisioningMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/security/authn"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/shared/api"
)

type grantingAuthorizer struct {
	granted []authz.Entitlement

	mu     sync.Mutex
	denied []authz.Entitlement
}

func (g *grantingAuthorizer) CheckPermission(ctx context.Context, details *authz.RequestDetails, object authz.Object, entitlement authz.Entitlement) error {
	if slices.Contains(g.granted, entitlement) {
		return nil
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.denied = append(g.denied, entitlement)

	return api.StatusErrorf(http.StatusForbidden, "User does not have entitlement %q on object %q", entitlement, object)
}

func Test_routeEntitlementsGranted(t *testing.T) {
	t.Parallel()

	registerServer := func(router Router, authorizer *authz.Authorizer) {
		registerProvisioningServerHandler(router, "", authorizer, &provisioningMock.ServerServiceMock{
			BMCDumpByNameFunc: func(ctx context.Context, name string, additionalEndpoints []string, skipPredefined bool, trace bool) (api.BMCDump, error) {
				return nil, domain.ErrNotFound
			},
		}, nil)
	}

	registerToken := func(router Router, authorizer *authz.Authorizer) {
		registerProvisioningTokenHandler(router, authorizer, &provisioningMock.TokenServiceMock{
			PreparePreSeededImageFunc: func(ctx context.Context, id uuid.UUID, imageType api.ImageType, architecture images.UpdateFileArchitecture, seedConfig provisioning.TokenImageSeedConfigs) (uuid.UUID, error) {
				return uuid.Nil, domain.ErrNotFound
			},
		}, nil, forwarder{clustered: func() bool { return false }})
	}

	const tokenUUID = "b32d0079-c48b-4957-b1cb-bef54125c861"

	tests := []struct {
		name     string
		register func(router Router, authorizer *authz.Authorizer)
		method   string
		target   string
		granted  []authz.Entitlement
	}{
		{
			name:     "server BMC dump",
			register: registerServer,
			method:   http.MethodPost,
			target:   "/one/bmc/:dump",
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanDebug},
		},
		{
			name:     "token image post",
			register: registerToken,
			method:   http.MethodPost,
			target:   "/" + tokenUUID + "/image",
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanCreate},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			granting := &grantingAuthorizer{granted: tc.granted}
			var authorizer authz.Authorizer = granting

			authenticator := authn.New([]authn.Auther{dummyAuthenticator{}})
			serveMux := http.NewServeMux()
			router := newRouter(serveMux).AddMiddlewares(authenticator.Middleware())
			tc.register(router, &authorizer)

			req := httptest.NewRequest(tc.method, tc.target, strings.NewReader("{}"))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()

			// Run test
			serveMux.ServeHTTP(rec, req)

			// Assert
			require.Equal(t, http.StatusNotFound, rec.Code, "The request reaches the service, which reports not found")
			require.Empty(t, granting.denied, "The route requires no entitlement beyond the granted ones")
		})
	}
}

package api

import (
	"context"
	"io"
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
			GetAllUUIDsFunc: func(ctx context.Context) ([]uuid.UUID, error) {
				return nil, domain.ErrNotFound
			},
			GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Token, error) {
				return nil, domain.ErrNotFound
			},
			GetPreSeededImageFunc: func(ctx context.Context, id uuid.UUID, imageUUID uuid.UUID) (io.ReadCloser, string, error) {
				return nil, "", domain.ErrNotFound
			},
			GetTokenProviderConfigFunc: func(ctx context.Context, id uuid.UUID) (*api.TokenProviderConfig, error) {
				return nil, domain.ErrNotFound
			},
			GetTokenSeedAllNamesFunc: func(ctx context.Context, id uuid.UUID) ([]string, error) {
				return nil, domain.ErrNotFound
			},
			GetTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) (*provisioning.TokenSeed, error) {
				switch name {
				case "private", "public":
					return &provisioning.TokenSeed{Name: name, Public: name == "public"}, nil
				}

				return nil, domain.ErrNotFound
			},
			GetSeekableTokenImageFromTokenSeedFunc: func(ctx context.Context, id uuid.UUID, name string, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string) (*provisioning.TokenImage, error) {
				return nil, domain.ErrNotFound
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
		{
			name:     "token list",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/",
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanEdit},
		},
		{
			name:     "token get",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID,
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanEdit},
		},
		{
			name:     "token image get",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID + "/image/" + tokenUUID,
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanEdit},
		},
		{
			name:     "token provider config get",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID + "/provider-config",
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanEdit},
		},
		{
			name:     "token seed list",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID + "/seeds",
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanEdit},
		},
		{
			name:     "token seed get",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID + "/seeds/unknown",
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanEdit},
		},
		{
			name:     "token seed image get of a private seed",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID + "/seeds/private/architecture/x86_64/type/iso/file.iso",
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanEdit},
		},
		{
			name:     "token seed image get of a public seed",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID + "/seeds/public/architecture/x86_64/type/iso/file.iso",
			granted:  []authz.Entitlement{authz.EntitlementCanView},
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

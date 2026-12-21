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

type recordingAuthorizer struct {
	granted []authz.Entitlement

	mu     sync.Mutex
	denied []authz.Entitlement
}

func (g *recordingAuthorizer) CheckPermission(ctx context.Context, details *authz.RequestDetails, object authz.Object, entitlement authz.Entitlement) error {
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

	const tokenUUID = "b32d0079-c48b-4957-b1cb-bef54125c861"

	type serviceMocks struct {
		server  *provisioningMock.ServerServiceMock
		token   *provisioningMock.TokenServiceMock
		cluster *provisioningMock.ClusterServiceMock
	}

	newServiceMocks := func() serviceMocks {
		return serviceMocks{
			server: &provisioningMock.ServerServiceMock{
				BMCDumpByNameFunc: func(ctx context.Context, name string, additionalEndpoints []string, skipPredefined bool, trace bool) (api.BMCDump, error) {
					return nil, domain.ErrNotFound
				},
			},
			token: &provisioningMock.TokenServiceMock{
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
			},
			cluster: &provisioningMock.ClusterServiceMock{
				GetClusterArtifactByNameFunc: func(ctx context.Context, clusterName string, artifactName string) (*provisioning.ClusterArtifact, error) {
					return nil, domain.ErrNotFound
				},
			},
		}
	}

	registerServer := func(router Router, authorizer *authz.Authorizer, mocks serviceMocks) {
		registerProvisioningServerHandler(router, "", authorizer, mocks.server, nil)
	}

	registerToken := func(router Router, authorizer *authz.Authorizer, mocks serviceMocks) {
		registerProvisioningTokenHandler(router, authorizer, mocks.token, nil, forwarder{clustered: func() bool { return false }})
	}

	registerCluster := func(router Router, authorizer *authz.Authorizer, mocks serviceMocks) {
		registerProvisioningClusterHandler(router, authorizer, mocks.cluster, nil, forwarder{clustered: func() bool { return false }})
	}

	tests := []struct {
		name     string
		register func(router Router, authorizer *authz.Authorizer, mocks serviceMocks)
		method   string
		target   string
		granted  []authz.Entitlement
		calls    func(mocks serviceMocks) int
	}{
		{
			name:     "server BMC dump",
			register: registerServer,
			method:   http.MethodPost,
			target:   "/one/bmc/:dump",
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanDebug},
			calls:    func(m serviceMocks) int { return len(m.server.BMCDumpByNameCalls()) },
		},
		{
			name:     "token image post",
			register: registerToken,
			method:   http.MethodPost,
			target:   "/" + tokenUUID + "/image",
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanEdit},
			calls:    func(m serviceMocks) int { return len(m.token.PreparePreSeededImageCalls()) },
		},
		{
			name:     "token list",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/",
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanEdit},
			calls:    func(m serviceMocks) int { return len(m.token.GetAllUUIDsCalls()) },
		},
		{
			name:     "token get",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID,
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanEdit},
			calls:    func(m serviceMocks) int { return len(m.token.GetByUUIDCalls()) },
		},
		{
			name:     "token image get",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID + "/image/" + tokenUUID,
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanEdit},
			calls:    func(m serviceMocks) int { return len(m.token.GetPreSeededImageCalls()) },
		},
		{
			name:     "token provider config get",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID + "/provider-config",
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanEdit},
			calls:    func(m serviceMocks) int { return len(m.token.GetTokenProviderConfigCalls()) },
		},
		{
			name:     "token seed list",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID + "/seeds",
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanEdit},
			calls:    func(m serviceMocks) int { return len(m.token.GetTokenSeedAllNamesCalls()) },
		},
		{
			name:     "token seed get",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID + "/seeds/unknown",
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanEdit},
			calls:    func(m serviceMocks) int { return len(m.token.GetTokenSeedByNameCalls()) },
		},
		{
			name:     "token seed image get of a private seed",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID + "/seeds/private/architecture/x86_64/type/iso/file.iso",
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanEdit},
			calls:    func(m serviceMocks) int { return len(m.token.GetSeekableTokenImageFromTokenSeedCalls()) },
		},
		{
			name:     "token seed image get of a public seed",
			register: registerToken,
			method:   http.MethodGet,
			target:   "/" + tokenUUID + "/seeds/public/architecture/x86_64/type/iso/file.iso",
			granted:  []authz.Entitlement{authz.EntitlementCanView},
			calls:    func(m serviceMocks) int { return len(m.token.GetSeekableTokenImageFromTokenSeedCalls()) },
		},
		{
			name:     "cluster artifact get",
			register: registerCluster,
			method:   http.MethodGet,
			target:   "/one/artifacts/terraform-configuration",
			granted:  []authz.Entitlement{authz.EntitlementCanView},
			calls:    func(m serviceMocks) int { return len(m.cluster.GetClusterArtifactByNameCalls()) },
		},
		{
			name:     "cluster artifact archive get",
			register: registerCluster,
			method:   http.MethodGet,
			target:   "/one/artifacts/terraform-configuration?archive=zip",
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanEdit},
			calls:    func(m serviceMocks) int { return len(m.cluster.GetClusterArtifactByNameCalls()) },
		},
		{
			name:     "cluster artifact file get",
			register: registerCluster,
			method:   http.MethodGet,
			target:   "/one/artifacts/terraform-configuration/main.tf",
			granted:  []authz.Entitlement{authz.EntitlementCanView, authz.EntitlementCanEdit},
			calls:    func(m serviceMocks) int { return len(m.cluster.GetClusterArtifactByNameCalls()) },
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			granting := &recordingAuthorizer{granted: tc.granted}
			var authorizer authz.Authorizer = granting
			mocks := newServiceMocks()

			authenticator := authn.New([]authn.Auther{dummyAuthenticator{}})
			serveMux := http.NewServeMux()
			router := newRouter(serveMux).AddMiddlewares(authenticator.Middleware())
			tc.register(router, &authorizer, mocks)

			req := httptest.NewRequest(tc.method, tc.target, strings.NewReader("{}"))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()

			// Run test
			serveMux.ServeHTTP(rec, req)

			// Assert
			require.Equal(t, http.StatusNotFound, rec.Code, "The request reaches the service, which reports not found")
			require.Equal(t, 1, tc.calls(mocks), "The request reaches the service method of the route")
			require.Empty(t, granting.denied, "The route requires no entitlement beyond the granted ones")
		})
	}
}

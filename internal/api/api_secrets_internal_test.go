package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	incusapi "github.com/lxc/incus/v7/shared/api"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/image"
	imageMock "github.com/FuturFusion/operations-center/internal/image/mock"
	"github.com/FuturFusion/operations-center/internal/inventory"
	inventoryMock "github.com/FuturFusion/operations-center/internal/inventory/mock"
	inventoryRepoMock "github.com/FuturFusion/operations-center/internal/inventory/repo/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	provisioningMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/security/authn"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_secretsInResponses(t *testing.T) {
	t.Parallel()

	server := provisioning.Server{
		Name: "one",
		BMCConfig: api.BMCConfig{
			APIType:  api.BMCAPITypeRedfishV1Generic,
			Endpoint: "https://bmc",
			Username: "admin",
			Password: secret,
		},
		OSData: api.OSData{
			Network: incusosapi.SystemNetwork{
				Config: &incusosapi.SystemNetworkConfig{
					Wireguard: []incusosapi.SystemNetworkWireguard{{Name: "wg0", PrivateKey: secret}},
				},
			},
			Security: incusosapi.SystemSecurity{
				State: incusosapi.SystemSecurityState{
					PoolRecoveryKeys: map[string]string{"local": secret},
				},
			},
		},
	}

	registerServer := func(router Router, authorizer *authz.Authorizer) {
		registerProvisioningServerHandler(router, "", authorizer, &provisioningMock.ServerServiceMock{
			GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
				return &server, nil
			},
			GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
				return provisioning.Servers{server}, nil
			},
		}, nil)
	}

	clusterTemplate := provisioning.ClusterTemplate{
		Name:                  "one",
		ServiceConfigTemplate: "tailscale:\n  auth_key: " + secret,
	}

	registerClusterTemplate := func(router Router, authorizer *authz.Authorizer) {
		registerProvisioningClusterTemplateHandler(router, authorizer, &provisioningMock.ClusterTemplateServiceMock{
			GetByNameFunc: func(ctx context.Context, name string) (*provisioning.ClusterTemplate, error) {
				return &clusterTemplate, nil
			},
			GetAllFunc: func(ctx context.Context) (provisioning.ClusterTemplates, error) {
				return provisioning.ClusterTemplates{clusterTemplate}, nil
			},
		})
	}

	imageSource := image.IncusImageSource{
		Name:             "one",
		URL:              "https://user:" + secret + "@images.example.com",
		FilterExpression: "true",
	}

	registerImageSource := func(router Router, authorizer *authz.Authorizer) {
		registerIncusImageSourcesAndImagesHandler(router, newRouter(http.NewServeMux()), authorizer, &imageMock.IncusImageSourceServiceMock{
			GetByNameFunc: func(ctx context.Context, name string) (*image.IncusImageSource, error) {
				return &imageSource, nil
			},
			GetAllFunc: func(ctx context.Context) (image.IncusImageSources, error) {
				return image.IncusImageSources{imageSource}, nil
			},
		}, nil, forwarder{})
	}

	instance := inventory.Instance{
		Name: "c1",
		Object: inventory.IncusInstanceFullWrapper{InstanceFull: incusapi.InstanceFull{Instance: incusapi.Instance{InstancePut: incusapi.InstancePut{
			Config: incusapi.ConfigMap{"cloud-init.user-data": secret},
		}}}},
	}

	registerInstance := func(router Router, authorizer *authz.Authorizer) {
		registerInventoryInstanceHandler(router, authorizer, inventory.NewInstanceService(&inventoryRepoMock.InstanceRepoMock{
			GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (inventory.Instance, error) {
				return instance, nil
			},
			GetAllWithFilterFunc: func(ctx context.Context, filter inventory.InstanceFilter) (inventory.Instances, error) {
				return inventory.Instances{instance}, nil
			},
		}, nil, nil))
	}

	profile := inventory.Profile{
		Name: "default",
		Object: inventory.IncusProfileWrapper{Profile: incusapi.Profile{ProfilePut: incusapi.ProfilePut{
			Config: incusapi.ConfigMap{"environment.TOKEN": secret},
		}}},
	}

	registerProfile := func(router Router, authorizer *authz.Authorizer) {
		registerInventoryProfileHandler(router, authorizer, inventory.NewProfileService(&inventoryRepoMock.ProfileRepoMock{
			GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (inventory.Profile, error) {
				return profile, nil
			},
			GetAllWithFilterFunc: func(ctx context.Context, filter inventory.ProfileFilter) (inventory.Profiles, error) {
				return inventory.Profiles{profile}, nil
			},
		}, nil, nil))
	}

	registerQuery := func(router Router, authorizer *authz.Authorizer) {
		registerInventoryQueryHandler(router, authorizer, &inventoryMock.InventoryAggregateServiceMock{
			GetAllWithFilterFunc: func(ctx context.Context, filter inventory.InventoryAggregateFilter) (inventory.InventoryAggregates, error) {
				return inventory.InventoryAggregates{{Cluster: "one", Instances: inventory.Instances{instance}, Profiles: inventory.Profiles{profile}}}, nil
			},
		})
	}

	uuidTarget := "/" + uuid.NewString()

	tests := []struct {
		name       string
		register   func(router Router, authorizer *authz.Authorizer)
		target     string
		authorizer authz.Authorizer

		assertBody func(t *testing.T, body string)
	}{
		{
			name:       "server get as viewer",
			register:   registerServer,
			target:     "/one",
			authorizer: viewer,

			assertBody: hidesSecret,
		},
		{
			name:       "server get as editor",
			register:   registerServer,
			target:     "/one",
			authorizer: editor,

			assertBody: showsSecret,
		},
		{
			name:       "server list as viewer",
			register:   registerServer,
			target:     "/?recursion=1",
			authorizer: viewer,

			assertBody: hidesSecret,
		},
		{
			name:       "server list as editor",
			register:   registerServer,
			target:     "/?recursion=1",
			authorizer: editor,

			assertBody: showsSecret,
		},
		{
			name:       "server system network get as viewer",
			register:   registerServer,
			target:     "/one/system/network",
			authorizer: viewer,

			assertBody: hidesSecret,
		},
		{
			name:       "server system network get as editor",
			register:   registerServer,
			target:     "/one/system/network",
			authorizer: editor,

			assertBody: showsSecret,
		},
		{
			name:       "cluster template get as viewer",
			register:   registerClusterTemplate,
			target:     "/one",
			authorizer: viewer,

			assertBody: hidesSecret,
		},
		{
			name:       "cluster template get as editor",
			register:   registerClusterTemplate,
			target:     "/one",
			authorizer: editor,

			assertBody: showsSecret,
		},
		{
			name:       "cluster template list as viewer",
			register:   registerClusterTemplate,
			target:     "/?recursion=1",
			authorizer: viewer,

			assertBody: hidesSecret,
		},
		{
			name:       "cluster template list as editor",
			register:   registerClusterTemplate,
			target:     "/?recursion=1",
			authorizer: editor,

			assertBody: showsSecret,
		},
		{
			name:       "image source get as viewer",
			register:   registerImageSource,
			target:     "/one",
			authorizer: viewer,

			assertBody: hidesSecret,
		},
		{
			name:       "image source get as editor",
			register:   registerImageSource,
			target:     "/one",
			authorizer: editor,

			assertBody: showsSecret,
		},
		{
			name:       "image source list as viewer",
			register:   registerImageSource,
			target:     "/?recursion=1",
			authorizer: viewer,

			assertBody: hidesSecret,
		},
		{
			name:       "image source list as editor",
			register:   registerImageSource,
			target:     "/?recursion=1",
			authorizer: editor,

			assertBody: showsSecret,
		},
		{
			name:       "inventory instance get as viewer",
			register:   registerInstance,
			target:     uuidTarget,
			authorizer: viewer,

			assertBody: hidesSecret,
		},
		{
			name:       "inventory instance get as editor",
			register:   registerInstance,
			target:     uuidTarget,
			authorizer: editor,

			assertBody: showsSecret,
		},
		{
			name:       "inventory instance list as viewer",
			register:   registerInstance,
			target:     "/?recursion=1",
			authorizer: viewer,

			assertBody: hidesSecret,
		},
		{
			name:       "inventory instance list as editor",
			register:   registerInstance,
			target:     "/?recursion=1",
			authorizer: editor,

			assertBody: showsSecret,
		},
		{
			name:       "inventory profile get as viewer",
			register:   registerProfile,
			target:     uuidTarget,
			authorizer: viewer,

			assertBody: hidesSecret,
		},
		{
			name:       "inventory profile get as editor",
			register:   registerProfile,
			target:     uuidTarget,
			authorizer: editor,

			assertBody: showsSecret,
		},
		{
			name:       "inventory profile list as viewer",
			register:   registerProfile,
			target:     "/?recursion=1",
			authorizer: viewer,

			assertBody: hidesSecret,
		},
		{
			name:       "inventory profile list as editor",
			register:   registerProfile,
			target:     "/?recursion=1",
			authorizer: editor,

			assertBody: showsSecret,
		},
		{
			name:       "inventory query as viewer",
			register:   registerQuery,
			target:     "/",
			authorizer: viewer,

			assertBody: hidesSecret,
		},
		{
			name:       "inventory query as editor",
			register:   registerQuery,
			target:     "/",
			authorizer: editor,

			assertBody: showsSecret,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			authenticator := authn.New([]authn.Auther{dummyAuthenticator{}})
			serveMux := http.NewServeMux()
			router := newRouter(serveMux).AddMiddlewares(authenticator.Middleware())
			tc.register(router, &tc.authorizer)

			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			rec := httptest.NewRecorder()

			// Run test
			serveMux.ServeHTTP(rec, req)

			// Assert
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			tc.assertBody(t, rec.Body.String())
		})
	}
}

// secret is the value of every secret in the responses of Test_secretsInResponses.
const secret = "s3cr3t-value"

func hidesSecret(t *testing.T, body string) {
	t.Helper()

	require.NotContains(t, body, secret, "The response does not contain the secret")
	require.Contains(t, body, api.Redacted, "The response contains the placeholder instead of the secret")
}

func showsSecret(t *testing.T, body string) {
	t.Helper()

	require.Contains(t, body, secret, "The response contains the secret")
	require.NotContains(t, body, api.Redacted, "The response does not contain the placeholder")
}

func Test_secretsInETag(t *testing.T) {
	t.Parallel()

	registerServer := func(router Router, authorizer *authz.Authorizer, secret string) {
		server := provisioning.Server{
			Name: "one",
			BMCConfig: api.BMCConfig{
				APIType:  api.BMCAPITypeRedfishV1Generic,
				Endpoint: "https://bmc",
				Password: secret,
			},
			OSData: api.OSData{
				Network: incusosapi.SystemNetwork{
					Config: &incusosapi.SystemNetworkConfig{
						Wireguard: []incusosapi.SystemNetworkWireguard{{Name: "wg0", PrivateKey: secret}},
					},
				},
			},
		}

		registerProvisioningServerHandler(router, "", authorizer, &provisioningMock.ServerServiceMock{
			GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
				return &server, nil
			},
		}, nil)
	}

	registerClusterTemplate := func(router Router, authorizer *authz.Authorizer, secret string) {
		registerProvisioningClusterTemplateHandler(router, authorizer, &provisioningMock.ClusterTemplateServiceMock{
			GetByNameFunc: func(ctx context.Context, name string) (*provisioning.ClusterTemplate, error) {
				return &provisioning.ClusterTemplate{Name: "one", ServiceConfigTemplate: secret}, nil
			},
		})
	}

	registerImageSource := func(router Router, authorizer *authz.Authorizer, secret string) {
		registerIncusImageSourcesAndImagesHandler(router, newRouter(http.NewServeMux()), authorizer, &imageMock.IncusImageSourceServiceMock{
			GetByNameFunc: func(ctx context.Context, name string) (*image.IncusImageSource, error) {
				return &image.IncusImageSource{Name: "one", URL: "https://images.example.com?token=" + secret}, nil
			},
		}, nil, forwarder{})
	}

	tests := []struct {
		name       string
		register   func(router Router, authorizer *authz.Authorizer, secret string)
		target     string
		authorizer authz.Authorizer

		assertETags func(t *testing.T, etag string, otherEtag string)
	}{
		{
			name:       "server get as viewer",
			register:   registerServer,
			target:     "/one",
			authorizer: viewer,

			assertETags: sameETags,
		},
		{
			name:       "server get as editor",
			register:   registerServer,
			target:     "/one",
			authorizer: editor,

			assertETags: differentETags,
		},
		{
			name:       "server system network get as viewer",
			register:   registerServer,
			target:     "/one/system/network",
			authorizer: viewer,

			assertETags: sameETags,
		},
		{
			name:       "server system network get as editor",
			register:   registerServer,
			target:     "/one/system/network",
			authorizer: editor,

			assertETags: differentETags,
		},
		{
			name:       "cluster template get as viewer",
			register:   registerClusterTemplate,
			target:     "/one",
			authorizer: viewer,

			assertETags: sameETags,
		},
		{
			name:       "cluster template get as editor",
			register:   registerClusterTemplate,
			target:     "/one",
			authorizer: editor,

			assertETags: differentETags,
		},
		{
			name:       "image source get as viewer",
			register:   registerImageSource,
			target:     "/one",
			authorizer: viewer,

			assertETags: sameETags,
		},
		{
			name:       "image source get as editor",
			register:   registerImageSource,
			target:     "/one",
			authorizer: editor,

			assertETags: differentETags,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			getETag := func(secret string) string {
				authenticator := authn.New([]authn.Auther{dummyAuthenticator{}})
				serveMux := http.NewServeMux()
				router := newRouter(serveMux).AddMiddlewares(authenticator.Middleware())
				tc.register(router, &tc.authorizer, secret)

				rec := httptest.NewRecorder()
				serveMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.target, nil))
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

				return rec.Header().Get("ETag")
			}

			// Run test
			etag := getETag("secret")
			otherETag := getETag("other-secret")

			// Assert
			tc.assertETags(t, etag, otherETag)
		})
	}
}

func sameETags(t *testing.T, etag string, otherETag string) {
	t.Helper()

	require.NotEmpty(t, etag, "The response has an ETag")
	require.Equal(t, etag, otherETag, "The ETag does not depend on a hidden secret")
}

func differentETags(t *testing.T, etag string, otherETag string) {
	t.Helper()

	require.NotEmpty(t, etag, "The response has an ETag")
	require.NotEqual(t, etag, otherETag, "The ETag depends on the secret")
}

func Test_canViewSecrets(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		authorizer grantingAuthorizer

		want bool
	}{
		{
			name:       "viewer",
			authorizer: viewer,

			want: false,
		},
		{
			name:       "editor",
			authorizer: editor,

			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			recorder := &probeRecorder{authorizer: tc.authorizer}
			var authorizer authz.Authorizer = recorder

			ctx := context.WithValue(t.Context(), authn.CtxAuthenticated, true)
			ctx = context.WithValue(ctx, authn.CtxUsername, "testuser")
			ctx = context.WithValue(ctx, authn.CtxProtocol, "testprotocol")
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)

			// Run test
			got := canViewSecrets(&authorizer, req)

			// Assert
			require.Equal(t, tc.want, got, "Only an editor can view secrets")
			require.Equal(t, []bool{true}, recorder.probes, "The check is marked as a probe, so a denial is not logged as a warning")
		})
	}
}

type probeRecorder struct {
	authorizer grantingAuthorizer
	probes     []bool
}

func (p *probeRecorder) CheckPermission(ctx context.Context, details *authz.RequestDetails, object authz.Object, entitlement authz.Entitlement) error {
	p.probes = append(p.probes, authz.IsProbe(ctx))

	return p.authorizer.CheckPermission(ctx, details, object, entitlement)
}

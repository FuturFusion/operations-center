package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	provisioningMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/security/authn"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_secretsInResponses(t *testing.T) {
	t.Parallel()

	const secret = "s3cr3t-value"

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

			assertBody: hidesSecret(secret),
		},
		{
			name:       "server get as editor",
			register:   registerServer,
			target:     "/one",
			authorizer: editor,

			assertBody: showsSecret(secret),
		},
		{
			name:       "server list as viewer",
			register:   registerServer,
			target:     "/?recursion=1",
			authorizer: viewer,

			assertBody: hidesSecret(secret),
		},
		{
			name:       "server list as editor",
			register:   registerServer,
			target:     "/?recursion=1",
			authorizer: editor,

			assertBody: showsSecret(secret),
		},
		{
			name:       "server system network get as viewer",
			register:   registerServer,
			target:     "/one/system/network",
			authorizer: viewer,

			assertBody: hidesSecret(secret),
		},
		{
			name:       "server system network get as editor",
			register:   registerServer,
			target:     "/one/system/network",
			authorizer: editor,

			assertBody: showsSecret(secret),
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

func hidesSecret(secret string) func(t *testing.T, body string) {
	return func(t *testing.T, body string) {
		t.Helper()

		require.NotContains(t, body, secret, "The response does not contain the secret")
		require.Contains(t, body, api.Redacted, "The response contains the placeholder instead of the secret")
	}
}

func showsSecret(secret string) func(t *testing.T, body string) {
	return func(t *testing.T, body string) {
		t.Helper()

		require.Contains(t, body, secret, "The response contains the secret")
		require.NotContains(t, body, api.Redacted, "The response does not contain the placeholder")
	}
}

func Test_secretsInETag(t *testing.T) {
	t.Parallel()

	serverWithSecret := func(secret string) provisioning.Server {
		return provisioning.Server{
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
	}

	tests := []struct {
		name       string
		target     string
		authorizer authz.Authorizer

		assertETags func(t *testing.T, etag string, otherEtag string)
	}{
		{
			name:       "server get as viewer",
			target:     "/one",
			authorizer: viewer,

			assertETags: sameETags,
		},
		{
			name:       "server get as editor",
			target:     "/one",
			authorizer: editor,

			assertETags: differentETags,
		},
		{
			name:       "server system network get as viewer",
			target:     "/one/system/network",
			authorizer: viewer,

			assertETags: sameETags,
		},
		{
			name:       "server system network get as editor",
			target:     "/one/system/network",
			authorizer: editor,

			assertETags: differentETags,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			getETag := func(server provisioning.Server) string {
				authenticator := authn.New([]authn.Auther{dummyAuthenticator{}})
				serveMux := http.NewServeMux()
				router := newRouter(serveMux).AddMiddlewares(authenticator.Middleware())
				registerProvisioningServerHandler(router, "", &tc.authorizer, &provisioningMock.ServerServiceMock{
					GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
						return &server, nil
					},
				}, nil)

				rec := httptest.NewRecorder()
				serveMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.target, nil))
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

				return rec.Header().Get("ETag")
			}

			// Run test
			etag := getETag(serverWithSecret("secret"))
			otherETag := getETag(serverWithSecret("other-secret"))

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

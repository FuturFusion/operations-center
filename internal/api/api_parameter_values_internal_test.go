package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/lxc/incus-os/incus-osd/api/images"
	"github.com/stretchr/testify/require"

	provisioningMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/security/authn"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_handlers_parameterValues(t *testing.T) {
	t.Parallel()

	const tokenUUID = "f1710b8e-cd77-4336-897a-96ff0e0ed529"

	tests := []struct {
		name   string
		method string
		target string

		wantStatus int
		wantCalls  []string
	}{
		{
			name:       "update changelog without architecture",
			method:     http.MethodGet,
			target:     "/updates/" + tokenUUID + "/changelog",
			wantStatus: http.StatusOK,
			wantCalls:  []string{"update changelog x86_64 upstream=false"},
		},
		{
			name:       "update changelog with architecture",
			method:     http.MethodGet,
			target:     "/updates/" + tokenUUID + "/changelog?architecture=aarch64",
			wantStatus: http.StatusOK,
			wantCalls:  []string{"update changelog aarch64 upstream=false"},
		},
		{
			name:       "update changelog with upstream",
			method:     http.MethodGet,
			target:     "/updates/" + tokenUUID + "/changelog?upstream=true",
			wantStatus: http.StatusOK,
			wantCalls:  []string{"update changelog x86_64 upstream=true"},
		},
		{
			name:       "error - update changelog with invalid upstream",
			method:     http.MethodGet,
			target:     "/updates/" + tokenUUID + "/changelog?upstream=yes",
			wantStatus: http.StatusBadRequest,
			wantCalls:  nil,
		},
		{
			name:       "error - update changelog with unknown architecture",
			method:     http.MethodGet,
			target:     "/updates/" + tokenUUID + "/changelog?architecture=riscv64",
			wantStatus: http.StatusBadRequest,
			wantCalls:  nil,
		},
		{
			name:       "channel changelog without architecture",
			method:     http.MethodGet,
			target:     "/channels/stable/changelog",
			wantStatus: http.StatusOK,
			wantCalls:  []string{"channel changelog x86_64"},
		},
		{
			name:       "error - channel changelog with unknown architecture",
			method:     http.MethodGet,
			target:     "/channels/stable/changelog?architecture=riscv64",
			wantStatus: http.StatusBadRequest,
			wantCalls:  nil,
		},
		{
			name:       "cluster delete without mode",
			method:     http.MethodDelete,
			target:     "/clusters/one",
			wantStatus: http.StatusOK,
			wantCalls:  []string{"delete"},
		},
		{
			name:       "cluster delete with mode force",
			method:     http.MethodDelete,
			target:     "/clusters/one?mode=force",
			wantStatus: http.StatusOK,
			wantCalls:  []string{"force delete"},
		},
		{
			name:       "error - cluster delete with unknown mode",
			method:     http.MethodDelete,
			target:     "/clusters/one?mode=forced",
			wantStatus: http.StatusBadRequest,
			wantCalls:  nil,
		},
		{
			name:       "cluster factory reset with token and token seed",
			method:     http.MethodDelete,
			target:     "/clusters/one?mode=factory-reset&token=" + tokenUUID + "&tokenSeedName=seed",
			wantStatus: http.StatusOK,
			wantCalls:  []string{"factory reset " + tokenUUID + " seed"},
		},
		{
			name:       "error - cluster factory reset with invalid token",
			method:     http.MethodDelete,
			target:     "/clusters/one?mode=factory-reset&token=invalid&tokenSeedName=seed",
			wantStatus: http.StatusBadRequest,
			wantCalls:  nil,
		},
		{
			name:       "server factory reset with token and token seed",
			method:     http.MethodPost,
			target:     "/servers/one/system/:factory-reset?token=" + tokenUUID + "&tokenSeedName=seed",
			wantStatus: http.StatusOK,
			wantCalls:  []string{"server factory reset " + tokenUUID + " seed"},
		},
		{
			name:       "error - server factory reset with invalid token",
			method:     http.MethodPost,
			target:     "/servers/one/system/:factory-reset?token=invalid&tokenSeedName=seed",
			wantStatus: http.StatusBadRequest,
			wantCalls:  nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var calls []string

			var authorizer authz.Authorizer = noopAuthorizer{}

			serveMux := http.NewServeMux()
			router := newRouter(serveMux)

			registerUpdateHandler(router.SubGroup("/updates"), &authorizer, &provisioningMock.UpdateServiceMock{
				GetChangelogByChannelFunc: func(ctx context.Context, id uuid.UUID, channelName string, upstream bool, architecture images.UpdateFileArchitecture) (api.UpdateChangelog, error) {
					calls = append(calls, fmt.Sprintf("update changelog %s upstream=%t", architecture, upstream))
					return api.UpdateChangelog{}, nil
				},
			}, forwarder{clustered: func() bool { return false }}, nil)
			registerChannelsHandler(router.SubGroup("/channels"), &authorizer, &provisioningMock.ChannelServiceMock{
				GetChangelogByNameFunc: func(ctx context.Context, name string, architecture images.UpdateFileArchitecture) (api.UpdateChangelogs, error) {
					calls = append(calls, "channel changelog "+string(architecture))
					return api.UpdateChangelogs{}, nil
				},
			})
			registerProvisioningClusterHandler(router.SubGroup("/clusters"), &authorizer, &provisioningMock.ClusterServiceMock{
				DeleteByNameFunc: func(ctx context.Context, name string, force bool) error {
					calls = append(calls, map[bool]string{false: "delete", true: "force delete"}[force])
					return nil
				},
				DeleteAndFactoryResetByNameFunc: func(ctx context.Context, name string, tokenID *uuid.UUID, tokenSeedName *string) error {
					calls = append(calls, "factory reset "+tokenID.String()+" "+*tokenSeedName)
					return nil
				},
			}, nil, forwarder{clustered: func() bool { return false }})
			registerProvisioningServerHandler(router.SubGroup("/servers"), "", &authorizer, &provisioningMock.ServerServiceMock{
				FactoryResetByNameFunc: func(ctx context.Context, name string, tokenID *uuid.UUID, tokenSeedName *string, force bool) error {
					calls = append(calls, "server factory reset "+tokenID.String()+" "+*tokenSeedName)
					return nil
				},
			}, nil)

			// Run test
			recorder := httptest.NewRecorder()
			ctx := context.WithValue(t.Context(), authn.CtxAuthenticated, true)
			ctx = context.WithValue(ctx, authn.CtxUsername, "testuser")
			ctx = context.WithValue(ctx, authn.CtxProtocol, api.AuthenticationMethodTLS)
			serveMux.ServeHTTP(recorder, httptest.NewRequestWithContext(ctx, tc.method, tc.target, http.NoBody))

			// Assert
			require.Equal(t, tc.wantStatus, recorder.Code, recorder.Body.String())
			require.Equal(t, tc.wantCalls, calls, "a rejected request must not reach the service")
		})
	}
}

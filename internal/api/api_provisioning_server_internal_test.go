package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	provisioningMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_serverHandler_serverPut(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		body                string
		cluster             *string
		ifMatch             string
		serviceGetByNameErr error
		serviceUpdateErr    error

		wantUpdateCalls  int
		wantUpdateSystem bool
		wantChannel      string
		wantStatusCode   int
	}{
		{
			name: "success",

			body:                `{"channel": "stable"}`,
			cluster:             nil,
			ifMatch:             "",
			serviceGetByNameErr: nil,
			serviceUpdateErr:    nil,

			wantUpdateCalls:  1,
			wantUpdateSystem: false,
			wantChannel:      "stable",
			wantStatusCode:   http.StatusOK,
		},
		{
			name: "success - channel changed",

			body:                `{"channel": "testing"}`,
			cluster:             nil,
			ifMatch:             "",
			serviceGetByNameErr: nil,
			serviceUpdateErr:    nil,

			wantUpdateCalls:  1,
			wantUpdateSystem: true,
			wantChannel:      "testing",
			wantStatusCode:   http.StatusOK,
		},
		{
			name: "success - clustered",

			body:                `{"channel": "stable"}`,
			cluster:             new("cluster"),
			ifMatch:             "",
			serviceGetByNameErr: nil,
			serviceUpdateErr:    nil,

			wantUpdateCalls:  1,
			wantUpdateSystem: false,
			wantChannel:      "stable",
			wantStatusCode:   http.StatusOK,
		},
		{
			name: "error - clustered, channel changed",

			body:                `{"channel": "testing"}`,
			cluster:             new("cluster"),
			ifMatch:             "",
			serviceGetByNameErr: nil,
			serviceUpdateErr:    api.StatusErrorf(http.StatusBadRequest, "The channel is managed by the cluster"),

			wantUpdateCalls:  1,
			wantUpdateSystem: true,
			wantChannel:      "testing",
			wantStatusCode:   http.StatusBadRequest,
		},
		{
			name: "error - service.GetByName",

			body:                `{"channel": "stable"}`,
			cluster:             nil,
			ifMatch:             "",
			serviceGetByNameErr: boom.Error,
			serviceUpdateErr:    nil,

			wantUpdateCalls:  0,
			wantUpdateSystem: false,
			wantChannel:      "",
			wantStatusCode:   http.StatusInternalServerError,
		},
		{
			name: "error - ETag mismatch",

			body:                `{"channel": "stable"}`,
			cluster:             nil,
			ifMatch:             `"invalid"`,
			serviceGetByNameErr: nil,
			serviceUpdateErr:    nil,

			wantUpdateCalls:  0,
			wantUpdateSystem: false,
			wantChannel:      "",
			wantStatusCode:   http.StatusPreconditionFailed,
		},
		{
			name: "error - service.Update",

			body:                `{"channel": "stable"}`,
			cluster:             nil,
			ifMatch:             "",
			serviceGetByNameErr: nil,
			serviceUpdateErr:    boom.Error,

			wantUpdateCalls:  1,
			wantUpdateSystem: false,
			wantChannel:      "stable",
			wantStatusCode:   http.StatusInternalServerError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			service := &provisioningMock.ServerServiceMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					require.False(t, transaction.IsActive(ctx), "the handler must not open a transaction, the update calls the BMC and the server API")

					return &provisioning.Server{Name: name, Channel: "stable", Cluster: tc.cluster}, tc.serviceGetByNameErr
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server, force bool, updateSystem bool, bmcConnectionTest bool) error {
					require.False(t, transaction.IsActive(ctx), "the handler must not open a transaction, the update calls the BMC and the server API")
					require.True(t, bmcConnectionTest, "an update through the API must test the BMC connection")
					require.False(t, force, "force disables the check for a cluster member")
					require.Equal(t, tc.wantChannel, server.Channel, "the service rejects a changed channel, the handler must pass it on")
					require.Equal(t, tc.wantUpdateSystem, updateSystem, "only a changed channel triggers an update of the system")

					return tc.serviceUpdateErr
				},
			}

			handler := &serverHandler{
				service: service,
			}

			req := httptest.NewRequest(http.MethodPut, "/one", strings.NewReader(tc.body))
			req.SetPathValue("name", "one")
			req.Header.Set("If-Match", tc.ifMatch)

			rec := httptest.NewRecorder()

			// Run test
			err := handler.serverPut(req).Render(rec)

			// Assert
			require.NoError(t, err, "rendering the response must not fail")
			require.Len(t, service.UpdateCalls(), tc.wantUpdateCalls)
			require.Equal(t, tc.wantStatusCode, rec.Code)
		})
	}
}

func Test_serverHandler_serverSystemNetworkPut(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string

		wantUpdateCalls int
		wantStatusCode  int
	}{
		{
			name: "success",
			body: `{"config": {"wireguard": [{"name": "wg0", "private_key": "secret"}]}}`,

			wantUpdateCalls: 1,
			wantStatusCode:  http.StatusOK,
		},
		{
			name: "error - secret is the placeholder of a hidden secret",
			body: `{"config": {"wireguard": [{"name": "wg0", "private_key": "[REDACTED]"}]}}`,

			wantUpdateCalls: 0,
			wantStatusCode:  http.StatusBadRequest,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			service := &provisioningMock.ServerServiceMock{
				UpdateSystemNetworkFunc: func(ctx context.Context, name string, systemNetwork api.ServerSystemNetwork) error {
					return nil
				},
			}

			handler := &serverHandler{
				service: service,
			}

			req := httptest.NewRequest(http.MethodPut, "/one/system/network", strings.NewReader(tc.body))
			req.SetPathValue("name", "one")

			rec := httptest.NewRecorder()

			// Run test
			err := handler.serverSystemNetworkPut(req).Render(rec)

			// Assert
			require.NoError(t, err, "rendering the response must not fail")
			require.Len(t, service.UpdateSystemNetworkCalls(), tc.wantUpdateCalls, "Only a configuration without the placeholder is applied")
			require.Equal(t, tc.wantStatusCode, rec.Code, "A configuration with the placeholder as a secret is rejected")
		})
	}
}

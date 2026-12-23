package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	provisioningMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/response"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_serverHandler_serverPut(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		ifMatch             string
		serviceGetByNameErr error
		serviceUpdateErr    error

		wantUpdateCalls int
		wantStatusCode  int
	}{
		{
			name: "success",

			wantUpdateCalls: 1,
			wantStatusCode:  http.StatusOK,
		},
		{
			name:                "error - service.GetByName",
			serviceGetByNameErr: boom.Error,

			wantUpdateCalls: 0,
			wantStatusCode:  http.StatusInternalServerError,
		},
		{
			name:    "error - ETag mismatch",
			ifMatch: `"invalid"`,

			wantUpdateCalls: 0,
			wantStatusCode:  http.StatusPreconditionFailed,
		},
		{
			name:             "error - service.Update",
			serviceUpdateErr: boom.Error,

			wantUpdateCalls: 1,
			wantStatusCode:  http.StatusInternalServerError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			service := &provisioningMock.ServerServiceMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					require.False(t, transaction.IsActive(ctx), "the handler must not open a transaction, the update calls the BMC and the server API")

					return &provisioning.Server{Name: name}, tc.serviceGetByNameErr
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server, force bool, updateSystem bool, bmcConnectionTest bool) error {
					require.False(t, transaction.IsActive(ctx), "the handler must not open a transaction, the update calls the BMC and the server API")
					require.True(t, bmcConnectionTest, "an update through the API must test the BMC connection")

					return tc.serviceUpdateErr
				},
			}

			handler := &serverHandler{
				service: service,
			}

			req := httptest.NewRequest(http.MethodPut, "/one", strings.NewReader(`{}`))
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

func Test_serverHandler_serverSystemUpdateGet(t *testing.T) {
	t.Parallel()

	config := incusosapi.SystemUpdateConfig{
		Channel:        "stable",
		CheckFrequency: "never",
	}

	configETag, err := response.EtagHash(config)
	require.NoError(t, err)

	tests := []struct {
		name string

		serviceGetSystemUpdate    api.ServerSystemUpdate
		serviceGetSystemUpdateErr error

		wantStatusCode int
		wantETag       string
		wantMetadata   api.ServerSystemUpdate
	}{
		{
			name: "success",

			serviceGetSystemUpdate: api.ServerSystemUpdate{
				Config: config,
				State:  incusosapi.SystemUpdateState{NeedsReboot: false},
			},
			serviceGetSystemUpdateErr: nil,

			wantStatusCode: http.StatusOK,
			wantETag:       strconv.Quote(configETag),
			wantMetadata: api.ServerSystemUpdate{
				Config: config,
				State:  incusosapi.SystemUpdateState{NeedsReboot: false},
			},
		},
		{
			name: "success - state does not change the ETag",

			serviceGetSystemUpdate: api.ServerSystemUpdate{
				Config: config,
				State:  incusosapi.SystemUpdateState{NeedsReboot: true},
			},
			serviceGetSystemUpdateErr: nil,

			wantStatusCode: http.StatusOK,
			wantETag:       strconv.Quote(configETag),
			wantMetadata: api.ServerSystemUpdate{
				Config: config,
				State:  incusosapi.SystemUpdateState{NeedsReboot: true},
			},
		},
		{
			name: "error - service.GetSystemUpdate - not found",

			serviceGetSystemUpdate:    api.ServerSystemUpdate{},
			serviceGetSystemUpdateErr: domain.ErrNotFound,

			wantStatusCode: http.StatusNotFound,
			wantETag:       "",
			wantMetadata:   api.ServerSystemUpdate{},
		},
		{
			name: "error - service.GetSystemUpdate",

			serviceGetSystemUpdate:    api.ServerSystemUpdate{},
			serviceGetSystemUpdateErr: boom.Error,

			wantStatusCode: http.StatusInternalServerError,
			wantETag:       "",
			wantMetadata:   api.ServerSystemUpdate{},
		},
		{
			name: "error - service.GetSystemUpdate - server unavailable",

			serviceGetSystemUpdate:    api.ServerSystemUpdate{},
			serviceGetSystemUpdateErr: domain.ErrUnavailable,

			wantStatusCode: http.StatusServiceUnavailable,
			wantETag:       "",
			wantMetadata:   api.ServerSystemUpdate{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var gotNames []string

			service := &provisioningMock.ServerServiceMock{
				GetSystemUpdateFunc: func(ctx context.Context, name string) (provisioning.ServerSystemUpdate, error) {
					gotNames = append(gotNames, name)

					return tc.serviceGetSystemUpdate, tc.serviceGetSystemUpdateErr
				},
			}

			handler := &serverHandler{
				service: service,
			}

			req := httptest.NewRequest(http.MethodGet, "/one/system/update", http.NoBody)
			req.SetPathValue("name", "one")

			rec := httptest.NewRecorder()

			// Run test
			renderErr := handler.serverSystemUpdateGet(req).Render(rec)

			// Assert
			var body struct {
				Metadata api.ServerSystemUpdate `json:"metadata"`
			}

			require.NoError(t, renderErr, "rendering the response must not fail")
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			require.Equal(t, tc.wantStatusCode, rec.Code)
			require.Equal(t, []string{"one"}, gotNames, "the configuration is read from the server in the path")
			require.Equal(t, tc.wantETag, rec.Header().Get("ETag"), "the ETag covers only the configuration")
			require.Equal(t, tc.wantMetadata, body.Metadata)
		})
	}
}

func Test_serverHandler_serverSystemUpdatePut(t *testing.T) {
	t.Parallel()

	current := api.ServerSystemUpdate{
		Config: incusosapi.SystemUpdateConfig{
			Channel:        "stable",
			CheckFrequency: "never",
		},
		State: incusosapi.SystemUpdateState{NeedsReboot: true},
	}

	currentETag, err := response.EtagHash(current.Config)
	require.NoError(t, err)

	type updateCall struct {
		name   string
		config provisioning.ServerSystemUpdate
	}

	testingUpdate := updateCall{
		name:   "one",
		config: api.ServerSystemUpdate{Config: incusosapi.SystemUpdateConfig{Channel: "testing"}},
	}

	tests := []struct {
		name string

		body                         string
		ifMatch                      string
		serviceGetSystemUpdateErr    error
		serviceUpdateSystemUpdateErr error

		wantGetCalls    []string
		wantUpdateCalls []updateCall
		wantStatusCode  int
	}{
		{
			name: "success - without If-Match",

			body:                         `{"config": {"channel": "testing"}}`,
			ifMatch:                      "",
			serviceGetSystemUpdateErr:    nil,
			serviceUpdateSystemUpdateErr: nil,

			wantGetCalls:    nil,
			wantUpdateCalls: []updateCall{testingUpdate},
			wantStatusCode:  http.StatusOK,
		},
		{
			name: "success - ETag matches",

			body:                         `{"config": {"channel": "testing"}}`,
			ifMatch:                      strconv.Quote(currentETag),
			serviceGetSystemUpdateErr:    nil,
			serviceUpdateSystemUpdateErr: nil,

			wantGetCalls:    []string{"one"},
			wantUpdateCalls: []updateCall{testingUpdate},
			wantStatusCode:  http.StatusOK,
		},
		{
			name: "error - invalid body",

			body:                         `{`,
			ifMatch:                      "",
			serviceGetSystemUpdateErr:    nil,
			serviceUpdateSystemUpdateErr: nil,

			wantGetCalls:    nil,
			wantUpdateCalls: nil,
			wantStatusCode:  http.StatusBadRequest,
		},
		{
			name: "error - ETag mismatch",

			body:                         `{"config": {"channel": "testing"}}`,
			ifMatch:                      `"invalid"`,
			serviceGetSystemUpdateErr:    nil,
			serviceUpdateSystemUpdateErr: nil,

			wantGetCalls:    []string{"one"},
			wantUpdateCalls: nil,
			wantStatusCode:  http.StatusPreconditionFailed,
		},
		{
			name: "error - service.GetSystemUpdate",

			body:                         `{"config": {"channel": "testing"}}`,
			ifMatch:                      strconv.Quote(currentETag),
			serviceGetSystemUpdateErr:    boom.Error,
			serviceUpdateSystemUpdateErr: nil,

			wantGetCalls:    []string{"one"},
			wantUpdateCalls: nil,
			wantStatusCode:  http.StatusInternalServerError,
		},
		{
			name: "error - service.UpdateSystemUpdate",

			body:                         `{"config": {"channel": "testing"}}`,
			ifMatch:                      "",
			serviceGetSystemUpdateErr:    nil,
			serviceUpdateSystemUpdateErr: boom.Error,

			wantGetCalls:    nil,
			wantUpdateCalls: []updateCall{testingUpdate},
			wantStatusCode:  http.StatusInternalServerError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var gotGetCalls []string
			var gotUpdateCalls []updateCall

			service := &provisioningMock.ServerServiceMock{
				GetSystemUpdateFunc: func(ctx context.Context, name string) (provisioning.ServerSystemUpdate, error) {
					gotGetCalls = append(gotGetCalls, name)

					return current, tc.serviceGetSystemUpdateErr
				},
				UpdateSystemUpdateFunc: func(ctx context.Context, name string, updateConfig provisioning.ServerSystemUpdate) error {
					gotUpdateCalls = append(gotUpdateCalls, updateCall{name: name, config: updateConfig})

					return tc.serviceUpdateSystemUpdateErr
				},
			}

			handler := &serverHandler{
				service: service,
			}

			req := httptest.NewRequest(http.MethodPut, "/one/system/update", strings.NewReader(tc.body))
			req.SetPathValue("name", "one")
			req.Header.Set("If-Match", tc.ifMatch)

			rec := httptest.NewRecorder()

			// Run test
			err := handler.serverSystemUpdatePut(req).Render(rec)

			// Assert
			require.NoError(t, err, "rendering the response must not fail")
			require.Equal(t, tc.wantStatusCode, rec.Code)
			require.Equal(t, tc.wantGetCalls, gotGetCalls, "the server is only asked if there is a precondition")
			require.Equal(t, tc.wantUpdateCalls, gotUpdateCalls, "a failed precondition does not change the server")
		})
	}
}

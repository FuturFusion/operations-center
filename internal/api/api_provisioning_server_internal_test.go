package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	provisioningMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/security/authn"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/response"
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

	current := api.ServerSystemNetwork{
		Config: &incusosapi.SystemNetworkConfig{
			Wireguard: []incusosapi.SystemNetworkWireguard{{Name: "wg0", PrivateKey: "current"}},
		},
		State: incusosapi.SystemNetworkState{ConfigurationInProcess: true},
	}

	currentETag, err := response.EtagHash(current.Config)
	require.NoError(t, err)

	tests := []struct {
		name string

		body                string
		ifMatch             string
		serviceGetByNameErr error
		serviceUpdateErr    error

		wantUpdateCalls []string
		wantStatusCode  int
	}{
		{
			name: "success - without If-Match",

			body:                `{"config": {"wireguard": [{"name": "wg0", "private_key": "secret"}]}}`,
			ifMatch:             "",
			serviceGetByNameErr: nil,
			serviceUpdateErr:    nil,

			wantUpdateCalls: []string{"one"},
			wantStatusCode:  http.StatusOK,
		},
		{
			name: "success - ETag matches",

			body:                `{"config": {"wireguard": [{"name": "wg0", "private_key": "secret"}]}}`,
			ifMatch:             strconv.Quote(currentETag),
			serviceGetByNameErr: nil,
			serviceUpdateErr:    nil,

			wantUpdateCalls: []string{"one"},
			wantStatusCode:  http.StatusOK,
		},
		{
			name: "error - invalid body",

			body:                `{`,
			ifMatch:             "",
			serviceGetByNameErr: nil,
			serviceUpdateErr:    nil,

			wantUpdateCalls: nil,
			wantStatusCode:  http.StatusBadRequest,
		},
		{
			name: "error - secret is the placeholder of a hidden secret",

			body:                `{"config": {"wireguard": [{"name": "wg0", "private_key": "[REDACTED]"}]}}`,
			ifMatch:             "",
			serviceGetByNameErr: nil,
			serviceUpdateErr:    nil,

			wantUpdateCalls: nil,
			wantStatusCode:  http.StatusBadRequest,
		},
		{
			name: "error - service.GetByName",

			body:                `{"config": {"wireguard": [{"name": "wg0", "private_key": "secret"}]}}`,
			ifMatch:             "",
			serviceGetByNameErr: boom.Error,
			serviceUpdateErr:    nil,

			wantUpdateCalls: nil,
			wantStatusCode:  http.StatusInternalServerError,
		},
		{
			name: "error - ETag mismatch",

			body:                `{"config": {"wireguard": [{"name": "wg0", "private_key": "secret"}]}}`,
			ifMatch:             `"invalid"`,
			serviceGetByNameErr: nil,
			serviceUpdateErr:    nil,

			wantUpdateCalls: nil,
			wantStatusCode:  http.StatusPreconditionFailed,
		},
		{
			name: "error - service.UpdateSystemNetwork",

			body:                `{"config": {"wireguard": [{"name": "wg0", "private_key": "secret"}]}}`,
			ifMatch:             "",
			serviceGetByNameErr: nil,
			serviceUpdateErr:    boom.Error,

			wantUpdateCalls: []string{"one"},
			wantStatusCode:  http.StatusInternalServerError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var gotUpdateCalls []string

			service := &provisioningMock.ServerServiceMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return &provisioning.Server{Name: name, OSData: api.OSData{Network: current}}, tc.serviceGetByNameErr
				},
				UpdateSystemNetworkFunc: func(ctx context.Context, name string, systemNetwork api.ServerSystemNetwork) error {
					gotUpdateCalls = append(gotUpdateCalls, name)

					return tc.serviceUpdateErr
				},
			}

			handler := &serverHandler{
				service: service,
			}

			req := httptest.NewRequest(http.MethodPut, "/one/system/network", strings.NewReader(tc.body))
			req.SetPathValue("name", "one")
			req.Header.Set("If-Match", tc.ifMatch)

			rec := httptest.NewRecorder()

			// Run test
			err := handler.serverSystemNetworkPut(req).Render(rec)

			// Assert
			require.NoError(t, err, "rendering the response must not fail")
			require.Equal(t, tc.wantStatusCode, rec.Code)
			require.Equal(t, tc.wantUpdateCalls, gotUpdateCalls, "a rejected request does not change the server")
		})
	}
}

func Test_serverHandler_serverSystemStoragePut(t *testing.T) {
	t.Parallel()

	current := api.ServerSystemStorage{
		Config: incusosapi.SystemStorageConfig{
			ScrubSchedule: "0 4 * * 0",
			Pools:         []incusosapi.SystemStoragePool{{Name: "local", Type: "zfs-raid0", State: "ONLINE"}},
		},
	}

	currentETag, err := response.EtagHash(storageETag(current))
	require.NoError(t, err)

	tests := []struct {
		name string

		body                string
		ifMatch             string
		serviceGetByNameErr error
		serviceUpdateErr    error

		wantUpdateCalls []string
		wantStatusCode  int
	}{
		{
			name: "success - without If-Match",

			body:                `{"config": {"scrub_schedule": "0 5 * * 0"}}`,
			ifMatch:             "",
			serviceGetByNameErr: nil,
			serviceUpdateErr:    nil,

			wantUpdateCalls: []string{"one"},
			wantStatusCode:  http.StatusOK,
		},
		{
			name: "success - ETag matches",

			body:                `{"config": {"scrub_schedule": "0 5 * * 0"}}`,
			ifMatch:             strconv.Quote(currentETag),
			serviceGetByNameErr: nil,
			serviceUpdateErr:    nil,

			wantUpdateCalls: []string{"one"},
			wantStatusCode:  http.StatusOK,
		},
		{
			name: "error - invalid body",

			body:                `{`,
			ifMatch:             "",
			serviceGetByNameErr: nil,
			serviceUpdateErr:    nil,

			wantUpdateCalls: nil,
			wantStatusCode:  http.StatusBadRequest,
		},
		{
			name: "error - service.GetByName",

			body:                `{"config": {"scrub_schedule": "0 5 * * 0"}}`,
			ifMatch:             "",
			serviceGetByNameErr: boom.Error,
			serviceUpdateErr:    nil,

			wantUpdateCalls: nil,
			wantStatusCode:  http.StatusInternalServerError,
		},
		{
			name: "error - ETag mismatch",

			body:                `{"config": {"scrub_schedule": "0 5 * * 0"}}`,
			ifMatch:             `"invalid"`,
			serviceGetByNameErr: nil,
			serviceUpdateErr:    nil,

			wantUpdateCalls: nil,
			wantStatusCode:  http.StatusPreconditionFailed,
		},
		{
			name: "error - service.UpdateSystemStorage",

			body:                `{"config": {"scrub_schedule": "0 5 * * 0"}}`,
			ifMatch:             "",
			serviceGetByNameErr: nil,
			serviceUpdateErr:    boom.Error,

			wantUpdateCalls: []string{"one"},
			wantStatusCode:  http.StatusInternalServerError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var gotUpdateCalls []string

			service := &provisioningMock.ServerServiceMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return &provisioning.Server{Name: name, OSData: api.OSData{Storage: current}}, tc.serviceGetByNameErr
				},
				UpdateSystemStorageFunc: func(ctx context.Context, name string, systemStorage api.ServerSystemStorage) error {
					gotUpdateCalls = append(gotUpdateCalls, name)

					return tc.serviceUpdateErr
				},
			}

			handler := &serverHandler{
				service: service,
			}

			req := httptest.NewRequest(http.MethodPut, "/one/system/storage", strings.NewReader(tc.body))
			req.SetPathValue("name", "one")
			req.Header.Set("If-Match", tc.ifMatch)

			rec := httptest.NewRecorder()

			// Run test
			err := handler.serverSystemStoragePut(req).Render(rec)

			// Assert
			require.NoError(t, err, "rendering the response must not fail")
			require.Equal(t, tc.wantStatusCode, rec.Code)
			require.Equal(t, tc.wantUpdateCalls, gotUpdateCalls, "a rejected request does not change the server")
		})
	}
}

func Test_serverHandler_serverSystemNetworkGet_ETag(t *testing.T) {
	t.Parallel()

	config := incusosapi.SystemNetworkConfig{
		Wireguard: []incusosapi.SystemNetworkWireguard{{Name: "wg0"}},
	}

	configETag, err := response.EtagHash(config)
	require.NoError(t, err)

	tests := []struct {
		name  string
		state incusosapi.SystemNetworkState

		wantETag string
	}{
		{
			name:  "state unchanged",
			state: incusosapi.SystemNetworkState{ConfigurationInProcess: false},

			wantETag: strconv.Quote(configETag),
		},
		{
			name:  "state changed",
			state: incusosapi.SystemNetworkState{ConfigurationInProcess: true},

			wantETag: strconv.Quote(configETag),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			authenticator := authn.New([]authn.Auther{dummyAuthenticator{}})
			serveMux := http.NewServeMux()
			router := newRouter(serveMux).AddMiddlewares(authenticator.Middleware())

			var authorizer authz.Authorizer = editor
			registerProvisioningServerHandler(router, "", &authorizer, &provisioningMock.ServerServiceMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return &provisioning.Server{
						Name:   name,
						OSData: api.OSData{Network: api.ServerSystemNetwork{Config: &config, State: tc.state}},
					}, nil
				},
			}, nil)

			rec := httptest.NewRecorder()

			// Run test
			serveMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/one/system/network", http.NoBody))

			// Assert
			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, tc.wantETag, rec.Header().Get("ETag"), "the ETag covers only the configuration")
		})
	}
}

func Test_serverHandler_serverSystemStorageGet_ETag(t *testing.T) {
	t.Parallel()

	storage := func(scrubSchedule string, devices []string, usage int) api.ServerSystemStorage {
		return api.ServerSystemStorage{
			Config: incusosapi.SystemStorageConfig{
				ScrubSchedule: scrubSchedule,
				Pools: []incusosapi.SystemStoragePool{
					{
						Name:                      "local",
						Type:                      "zfs-raid0",
						Devices:                   devices,
						PoolAllocatedSpaceInBytes: usage,
					},
					{
						Name:    "remote",
						Type:    "zfs-raid0",
						Devices: []string{"sdx"},
					},
				},
			},
			State: incusosapi.SystemStorageState{
				RootPartition: incusosapi.SystemStorageRootPartition{AvailableInBytes: usage},
			},
		}
	}

	reorderedPools := storage("daily", []string{"sda"}, 1)
	slices.Reverse(reorderedPools.Config.Pools)

	tests := []struct {
		name string

		storage api.ServerSystemStorage

		assertETag require.ComparisonAssertionFunc
	}{
		{
			name:       "state changed",
			storage:    storage("daily", []string{"sda"}, 2),
			assertETag: require.Equal,
		},
		{
			name:       "order of the pools changed",
			storage:    reorderedPools,
			assertETag: require.Equal,
		},
		{
			name:       "schedule changed",
			storage:    storage("weekly", []string{"sda"}, 1),
			assertETag: require.NotEqual,
		},
		{
			name:       "devices of a pool changed",
			storage:    storage("daily", []string{"sda", "sdb"}, 1),
			assertETag: require.NotEqual,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			originalETag, err := response.EtagHash(storageETag(storage("daily", []string{"sda"}, 1)))
			require.NoError(t, err)

			handler := &serverHandler{
				service: &provisioningMock.ServerServiceMock{
					GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
						return &provisioning.Server{Name: name, OSData: api.OSData{Storage: tc.storage}}, nil
					},
				},
			}

			req := httptest.NewRequest(http.MethodGet, "/one/system/storage", http.NoBody)
			req.SetPathValue("name", "one")

			rec := httptest.NewRecorder()

			// Run test
			err = handler.serverSystemStorageGet(req).Render(rec)

			// Assert
			require.NoError(t, err, "rendering the response must not fail")
			require.Equal(t, http.StatusOK, rec.Code)
			tc.assertETag(t, strconv.Quote(originalETag), rec.Header().Get("ETag"), "only a change of the configuration changes the ETag")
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

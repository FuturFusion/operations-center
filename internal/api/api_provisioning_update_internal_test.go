package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	hostenv "github.com/FuturFusion/operations-center/internal/environment"
	envMock "github.com/FuturFusion/operations-center/internal/environment/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	provisioningMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
)

func Test_updateHandler_updatesRefreshPost(t *testing.T) {
	tests := []struct {
		name           string
		source         string
		target         string
		serviceRefresh func(ctx context.Context, endTerm func()) error

		wantRefreshCalls        int
		wantStatusCode          int
		wantResponseBodyContain string
	}{
		{
			name:           "success - wait",
			source:         "https://updates.example.com",
			target:         "/:refresh?wait=true",
			serviceRefresh: refreshReturns(nil),

			wantRefreshCalls:        1,
			wantStatusCode:          http.StatusOK,
			wantResponseBodyContain: `"status":"Success"`,
		},
		{
			name:           "error - wait - service.Refresh",
			source:         "https://updates.example.com",
			target:         "/:refresh?wait=true",
			serviceRefresh: refreshReturns(boom.Error),

			wantRefreshCalls:        1,
			wantStatusCode:          http.StatusInternalServerError,
			wantResponseBodyContain: `"error_code":500`,
		},
		{
			name:   "error - wait - leadership term ends and service.Refresh skips the canceled calls",
			source: "https://updates.example.com",
			target: "/:refresh?wait=true",
			serviceRefresh: func(ctx context.Context, endTerm func()) error {
				endTerm()
				<-ctx.Done()

				return nil
			},

			wantRefreshCalls:        1,
			wantStatusCode:          http.StatusServiceUnavailable,
			wantResponseBodyContain: "The refresh was interrupted by a leadership change",
		},
		{
			name:   "error - wait - leadership term ends and service.Refresh is canceled",
			source: "https://updates.example.com",
			target: "/:refresh?wait=true",
			serviceRefresh: func(ctx context.Context, endTerm func()) error {
				endTerm()
				<-ctx.Done()

				return fmt.Errorf("Failed to refresh: %w", ctx.Err())
			},

			wantRefreshCalls:        1,
			wantStatusCode:          http.StatusServiceUnavailable,
			wantResponseBodyContain: "The refresh was interrupted by a leadership change",
		},
		{
			name:   "error - wait - leadership term ends and service.Refresh fails for another reason",
			source: "https://updates.example.com",
			target: "/:refresh?wait=true",
			serviceRefresh: func(ctx context.Context, endTerm func()) error {
				endTerm()
				<-ctx.Done()

				return boom.Error
			},

			wantRefreshCalls:        1,
			wantStatusCode:          http.StatusInternalServerError,
			wantResponseBodyContain: `"error_code":500`,
		},
		{
			name:           "error - wait - no update source configured",
			source:         "",
			target:         "/:refresh?wait=true",
			serviceRefresh: refreshReturns(nil),

			wantRefreshCalls:        0,
			wantStatusCode:          http.StatusBadRequest,
			wantResponseBodyContain: "No update source is configured",
		},
		{
			name:           "error - background - no update source configured",
			source:         "",
			target:         "/:refresh",
			serviceRefresh: refreshReturns(nil),

			wantRefreshCalls:        0,
			wantStatusCode:          http.StatusBadRequest,
			wantResponseBodyContain: "No update source is configured",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{
				OSFunc: func() hostenv.OS { return hostenv.OSOther },
				HasIncusOSStateDirFunc: func() bool {
					return false
				},
			}, nil)

			updatesCfg := config.GetUpdates().UpdatesPut
			updatesCfg.Source = tc.source
			err := config.UpdateUpdates(t.Context(), updatesCfg)
			require.NoError(t, err)

			term, endTerm := context.WithCancel(context.Background())
			defer endTerm()

			service := &provisioningMock.UpdateServiceMock{
				RefreshFunc: func(ctx context.Context) error {
					return tc.serviceRefresh(ctx, endTerm)
				},
			}

			handler := &updateHandler{
				service: service,
				leaderContext: func(ctx context.Context) (context.Context, context.CancelFunc, bool) {
					leaderCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
					stop := context.AfterFunc(term, cancel)

					return leaderCtx, func() {
						stop()
						cancel()
					}, true
				},
			}

			req := httptest.NewRequest(http.MethodPost, tc.target, http.NoBody)
			rec := httptest.NewRecorder()

			// Run test
			err = handler.updatesRefreshPost(req).Render(rec)

			// Assert
			require.NoError(t, err, "rendering the response must not fail")
			require.Len(t, service.RefreshCalls(), tc.wantRefreshCalls, "unexpected number of refresh calls")
			require.Equal(t, tc.wantStatusCode, rec.Code, "unexpected status code")
			require.Contains(t, rec.Body.String(), tc.wantResponseBodyContain, "unexpected response body")
		})
	}
}

func refreshReturns(err error) func(ctx context.Context, endTerm func()) error {
	return func(ctx context.Context, endTerm func()) error {
		return err
	}
}

func Test_updateHandler_updatesDelete(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                 string
		target               string
		serviceCleanupErr    error
		serviceCleanupAllErr error

		wantCleanupCalls        int
		wantCleanupAllCalls     int
		wantStatusCode          int
		wantResponseBodyContain string
	}{
		{
			name:                 "success - default",
			target:               "/",
			serviceCleanupErr:    nil,
			serviceCleanupAllErr: nil,

			wantCleanupCalls:        1,
			wantCleanupAllCalls:     0,
			wantStatusCode:          http.StatusOK,
			wantResponseBodyContain: `"status":"Success"`,
		},
		{
			name:                 "success - force=false",
			target:               "/?force=false",
			serviceCleanupErr:    nil,
			serviceCleanupAllErr: nil,

			wantCleanupCalls:        1,
			wantCleanupAllCalls:     0,
			wantStatusCode:          http.StatusOK,
			wantResponseBodyContain: `"status":"Success"`,
		},
		{
			name:                 "success - force=true",
			target:               "/?force=true",
			serviceCleanupErr:    nil,
			serviceCleanupAllErr: nil,

			wantCleanupCalls:        0,
			wantCleanupAllCalls:     1,
			wantStatusCode:          http.StatusOK,
			wantResponseBodyContain: `"status":"Success"`,
		},
		{
			name:                 "error - invalid force",
			target:               "/?force=invalid",
			serviceCleanupErr:    nil,
			serviceCleanupAllErr: nil,

			wantCleanupCalls:        0,
			wantCleanupAllCalls:     0,
			wantStatusCode:          http.StatusBadRequest,
			wantResponseBodyContain: `"error_code":400`,
		},
		{
			name:                 "error - service.Cleanup",
			target:               "/",
			serviceCleanupErr:    boom.Error,
			serviceCleanupAllErr: nil,

			wantCleanupCalls:        1,
			wantCleanupAllCalls:     0,
			wantStatusCode:          http.StatusInternalServerError,
			wantResponseBodyContain: `"error_code":500`,
		},
		{
			name:                 "error - service.CleanupAll",
			target:               "/?force=true",
			serviceCleanupErr:    nil,
			serviceCleanupAllErr: boom.Error,

			wantCleanupCalls:        0,
			wantCleanupAllCalls:     1,
			wantStatusCode:          http.StatusInternalServerError,
			wantResponseBodyContain: `"error_code":500`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			service := &provisioningMock.UpdateServiceMock{
				CleanupFunc: func(ctx context.Context) error {
					return tc.serviceCleanupErr
				},
				CleanupAllFunc: func(ctx context.Context) error {
					return tc.serviceCleanupAllErr
				},
			}

			handler := &updateHandler{
				service: service,
			}

			req := httptest.NewRequest(http.MethodDelete, tc.target, http.NoBody)
			rec := httptest.NewRecorder()

			// Run test
			err := handler.updatesDelete(req).Render(rec)

			// Assert
			require.NoError(t, err, "rendering the response must not fail")
			require.Len(t, service.CleanupCalls(), tc.wantCleanupCalls, "unexpected number of cleanup calls")
			require.Len(t, service.CleanupAllCalls(), tc.wantCleanupAllCalls, "unexpected number of cleanup all calls")
			require.Equal(t, tc.wantStatusCode, rec.Code, "unexpected status code")
			require.Contains(t, rec.Body.String(), tc.wantResponseBodyContain, "unexpected response body")
		})
	}
}

func Test_updateHandler_updateArchiveGet(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                 string
		method               string
		target               string
		uuid                 string
		serviceGetByUUIDErr  error
		serviceGetArchive    string
		serviceGetArchiveErr error

		wantGetByUUIDCalls  int
		wantGetArchiveCalls int
		wantStatusCode      int
		wantContentLength   string
		assertBody          func(t *testing.T, body string)
	}{
		{
			name:                 "success",
			method:               http.MethodGet,
			target:               "/" + updateArchiveTestUUID + "/archive",
			uuid:                 updateArchiveTestUUID,
			serviceGetByUUIDErr:  nil,
			serviceGetArchive:    "archive content",
			serviceGetArchiveErr: nil,

			wantGetByUUIDCalls:  1,
			wantGetArchiveCalls: 1,
			wantStatusCode:      http.StatusOK,
			wantContentLength:   "15",
			assertBody:          bodyContains("archive content"),
		},
		{
			name:                 "error - invalid uuid",
			method:               http.MethodGet,
			target:               "/invalid/archive",
			uuid:                 "invalid",
			serviceGetByUUIDErr:  nil,
			serviceGetArchive:    "",
			serviceGetArchiveErr: nil,

			wantGetByUUIDCalls:  0,
			wantGetArchiveCalls: 0,
			wantStatusCode:      http.StatusBadRequest,
			wantContentLength:   "",
			assertBody:          bodyContains(`"error_code":400`),
		},
		{
			name:                 "error - service.GetByUUID",
			method:               http.MethodGet,
			target:               "/" + updateArchiveTestUUID + "/archive",
			uuid:                 updateArchiveTestUUID,
			serviceGetByUUIDErr:  domain.ErrNotFound,
			serviceGetArchive:    "",
			serviceGetArchiveErr: nil,

			wantGetByUUIDCalls:  1,
			wantGetArchiveCalls: 0,
			wantStatusCode:      http.StatusNotFound,
			wantContentLength:   "",
			assertBody:          bodyContains(`"error_code":404`),
		},
		{
			name:                 "error - service.GetArchive",
			method:               http.MethodGet,
			target:               "/" + updateArchiveTestUUID + "/archive",
			uuid:                 updateArchiveTestUUID,
			serviceGetByUUIDErr:  nil,
			serviceGetArchive:    "",
			serviceGetArchiveErr: boom.Error,

			wantGetByUUIDCalls:  1,
			wantGetArchiveCalls: 1,
			wantStatusCode:      http.StatusInternalServerError,
			wantContentLength:   "",
			assertBody:          bodyContains(`"error_code":500`),
		},
		{
			name:                 "success - HEAD",
			method:               http.MethodHead,
			target:               "/" + updateArchiveTestUUID + "/archive",
			uuid:                 updateArchiveTestUUID,
			serviceGetByUUIDErr:  nil,
			serviceGetArchive:    "archive content",
			serviceGetArchiveErr: nil,

			wantGetByUUIDCalls:  1,
			wantGetArchiveCalls: 1,
			wantStatusCode:      http.StatusOK,
			wantContentLength:   "15",
			assertBody: func(t *testing.T, body string) {
				t.Helper()

				require.Empty(t, body, "expect no body for a HEAD request")
			},
		},
		{
			name:                 "error - HEAD service.GetArchive",
			method:               http.MethodHead,
			target:               "/" + updateArchiveTestUUID + "/archive",
			uuid:                 updateArchiveTestUUID,
			serviceGetByUUIDErr:  nil,
			serviceGetArchive:    "",
			serviceGetArchiveErr: boom.Error,

			wantGetByUUIDCalls:  1,
			wantGetArchiveCalls: 1,
			wantStatusCode:      http.StatusInternalServerError,
			wantContentLength:   "",
			assertBody:          bodyContains(`"error_code":500`),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			service := &provisioningMock.UpdateServiceMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Update, error) {
					return &provisioning.Update{UUID: id}, tc.serviceGetByUUIDErr
				},
				GetArchiveFunc: func(ctx context.Context, id uuid.UUID) (io.ReadCloser, int, error) {
					return io.NopCloser(strings.NewReader(tc.serviceGetArchive)), len(tc.serviceGetArchive), tc.serviceGetArchiveErr
				},
			}

			handler := &updateHandler{
				service: service,
				forward: forwarder{clustered: func() bool { return false }},
			}

			req := httptest.NewRequest(tc.method, tc.target, http.NoBody)
			req.SetPathValue("uuid", tc.uuid)
			rec := httptest.NewRecorder()

			// Run test
			err := handler.updateArchiveGet(req).Render(rec)

			// Assert
			require.NoError(t, err, "rendering the response must not fail")
			require.Len(t, service.GetByUUIDCalls(), tc.wantGetByUUIDCalls, "unexpected number of get by UUID calls")
			require.Len(t, service.GetArchiveCalls(), tc.wantGetArchiveCalls, "unexpected number of get archive calls")
			require.Equal(t, tc.wantStatusCode, rec.Code, "unexpected status code")
			require.Equal(t, tc.wantContentLength, rec.Header().Get("Content-Length"), "unexpected content length")
			tc.assertBody(t, rec.Body.String())
		})
	}
}

func bodyContains(want string) func(t *testing.T, body string) {
	return func(t *testing.T, body string) {
		t.Helper()

		require.Contains(t, body, want, "unexpected response body")
	}
}

const updateArchiveTestUUID = "3b9d0f85-67b4-480e-b369-fef25e9d8ccc"

func Test_updateHandler_updatesDownloadPost(t *testing.T) {
	t.Parallel()

	downloadLeaderContext := func(ctx context.Context) (context.Context, context.CancelFunc, bool) {
		leaderCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		return leaderCtx, cancel, true
	}

	tests := []struct {
		name               string
		body               string
		leaderContext      func(ctx context.Context) (context.Context, context.CancelFunc, bool)
		serviceDownloadErr error

		wantVersions            []string
		wantChannels            [][]string
		wantStatusCode          int
		wantLocation            string
		wantResponseBodyContain string
	}{
		{
			name:               "success",
			body:               `{"version":"202610272234","channels":["legacy"]}`,
			leaderContext:      downloadLeaderContext,
			serviceDownloadErr: nil,

			wantVersions:            []string{"202610272234"},
			wantChannels:            [][]string{{"legacy"}},
			wantStatusCode:          http.StatusCreated,
			wantLocation:            "/1.0/provisioning/updates/" + updateArchiveTestUUID,
			wantResponseBodyContain: `"type":"sync"`,
		},
		{
			name:               "error - invalid body",
			body:               `{`,
			leaderContext:      downloadLeaderContext,
			serviceDownloadErr: nil,

			wantVersions:            nil,
			wantChannels:            nil,
			wantStatusCode:          http.StatusBadRequest,
			wantLocation:            "",
			wantResponseBodyContain: `"error_code":400`,
		},
		{
			name:               "error - service.Download",
			body:               `{"version":"202610272234"}`,
			leaderContext:      downloadLeaderContext,
			serviceDownloadErr: boom.Error,

			wantVersions:            []string{"202610272234"},
			wantChannels:            [][]string{nil},
			wantStatusCode:          http.StatusInternalServerError,
			wantLocation:            "",
			wantResponseBodyContain: `"error_code":500`,
		},
		{
			name: "error - not leader",
			body: `{"version":"202610272234"}`,
			leaderContext: func(ctx context.Context) (context.Context, context.CancelFunc, bool) {
				return nil, nil, false
			},
			serviceDownloadErr: nil,

			wantVersions:            nil,
			wantChannels:            nil,
			wantStatusCode:          http.StatusServiceUnavailable,
			wantLocation:            "",
			wantResponseBodyContain: "This member is not the cluster leader",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			service := &provisioningMock.UpdateServiceMock{
				DownloadFunc: func(ctx context.Context, version string, channels []string) (uuid.UUID, error) {
					return uuid.MustParse(updateArchiveTestUUID), tc.serviceDownloadErr
				},
			}

			handler := &updateHandler{
				service:       service,
				leaderContext: tc.leaderContext,
			}

			req := httptest.NewRequest(http.MethodPost, "/:download", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()

			// Run test
			err := handler.updatesDownloadPost(req).Render(rec)

			// Assert
			require.NoError(t, err, "rendering the response must not fail")
			var gotVersions []string
			var gotChannels [][]string
			for _, call := range service.DownloadCalls() {
				gotVersions = append(gotVersions, call.Version)
				gotChannels = append(gotChannels, call.Channels)
			}

			require.Equal(t, tc.wantVersions, gotVersions, "unexpected versions requested")
			require.Equal(t, tc.wantChannels, gotChannels, "unexpected channels requested")
			require.Equal(t, tc.wantStatusCode, rec.Code, "unexpected status code")
			require.Equal(t, tc.wantLocation, rec.Header().Get("Location"), "unexpected location")
			require.Contains(t, rec.Body.String(), tc.wantResponseBodyContain, "unexpected response body")
		})
	}
}

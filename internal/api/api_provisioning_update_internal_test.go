package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	envMock "github.com/FuturFusion/operations-center/internal/environment/mock"
	provisioningMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
)

func Test_updateHandler_updatesRefreshPost(t *testing.T) {
	tests := []struct {
		name              string
		source            string
		target            string
		serviceRefreshErr error

		wantRefreshCalls        int
		wantStatusCode          int
		wantResponseBodyContain string
	}{
		{
			name:              "success - wait",
			source:            "https://updates.example.com",
			target:            "/:refresh?wait=true",
			serviceRefreshErr: nil,

			wantRefreshCalls:        1,
			wantStatusCode:          http.StatusOK,
			wantResponseBodyContain: `"status":"Success"`,
		},
		{
			name:              "error - wait - service.Refresh",
			source:            "https://updates.example.com",
			target:            "/:refresh?wait=true",
			serviceRefreshErr: boom.Error,

			wantRefreshCalls:        1,
			wantStatusCode:          http.StatusInternalServerError,
			wantResponseBodyContain: `"error_code":500`,
		},
		{
			name:              "error - wait - no update source configured",
			source:            "",
			target:            "/:refresh?wait=true",
			serviceRefreshErr: nil,

			wantRefreshCalls:        0,
			wantStatusCode:          http.StatusBadRequest,
			wantResponseBodyContain: "No update source is configured",
		},
		{
			name:              "error - background - no update source configured",
			source:            "",
			target:            "/:refresh",
			serviceRefreshErr: nil,

			wantRefreshCalls:        0,
			wantStatusCode:          http.StatusBadRequest,
			wantResponseBodyContain: "No update source is configured",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{
				IsIncusOSFunc: func() bool {
					return false
				},
			}, nil)

			updatesCfg := config.GetUpdates().UpdatesPut
			updatesCfg.Source = tc.source
			err := config.UpdateUpdates(t.Context(), updatesCfg)
			require.NoError(t, err)

			service := &provisioningMock.UpdateServiceMock{
				RefreshFunc: func(ctx context.Context) error {
					return tc.serviceRefreshErr
				},
			}

			handler := &updateHandler{
				service: service,
				leaderContext: func(ctx context.Context) (context.Context, context.CancelFunc, bool) {
					ctx, cancel := context.WithCancel(ctx)
					return ctx, cancel, true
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

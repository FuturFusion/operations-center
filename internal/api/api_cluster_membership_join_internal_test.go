package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	clusterSvc "github.com/FuturFusion/operations-center/internal/cluster"
	clusterMock "github.com/FuturFusion/operations-center/internal/cluster/mock"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_membershipHandler_joinPost(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		requestBody string
		joinErr     error

		wantStatus   int
		wantRestarts int
	}{
		{
			name:        "success",
			requestBody: `{}`,
			joinErr:     nil,

			wantStatus:   http.StatusOK,
			wantRestarts: 1,
		},
		{
			name:        "error - invalid body",
			requestBody: `{`,
			joinErr:     nil,

			wantStatus:   http.StatusBadRequest,
			wantRestarts: 0,
		},
		{
			name:        "error - validation",
			requestBody: `{}`,
			joinErr:     domain.NewValidationErrf("Invalid join token"),

			wantStatus:   http.StatusBadRequest,
			wantRestarts: 0,
		},
		{
			name:        "error - internal",
			requestBody: `{}`,
			joinErr:     boom.Error,

			wantStatus:   http.StatusInternalServerError,
			wantRestarts: 0,
		},
		{
			name:        "error - reset to a standalone server",
			requestBody: `{}`,
			joinErr:     domain.NewErrorf(domain.ErrUnavailable, "", "Failed to join").WithCause(fmt.Errorf("%w (%w)", boom.Error, clusterSvc.ErrJoinReset)),

			wantStatus:   http.StatusServiceUnavailable,
			wantRestarts: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			restarts := 0
			handler := &membershipHandler{
				service: &clusterMock.MembershipServiceMock{
					JoinFunc: func(ctx context.Context, req api.ClusterJoinPost) error {
						return tc.joinErr
					},
				},
				restart: func() { restarts++ },
			}
			request := httptest.NewRequest(http.MethodPost, "/1.0/membership/:join", strings.NewReader(tc.requestBody))
			recorder := httptest.NewRecorder()

			// Run test
			err := handler.joinPost(request).Render(recorder)

			// Assert
			require.NoError(t, err)
			require.Equal(t, tc.wantStatus, recorder.Code, recorder.Body.String())
			require.Equal(t, tc.wantRestarts, restarts)
		})
	}
}

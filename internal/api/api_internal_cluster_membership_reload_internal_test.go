package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cowsql/go-cowsql/driver"
	"github.com/stretchr/testify/require"

	clusterMock "github.com/FuturFusion/operations-center/internal/cluster/mock"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/util/response"
)

func TestMembershipHandler_reloadConfigPost(t *testing.T) {
	t.Parallel()

	running := func(t *testing.T) context.Context {
		t.Helper()

		return t.Context()
	}

	canceled := func(t *testing.T) context.Context {
		t.Helper()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		return ctx
	}

	tests := []struct {
		name      string
		ctx       func(t *testing.T) context.Context
		reloadErr error

		wantCode int
	}{
		{
			name:      "success",
			ctx:       running,
			reloadErr: nil,

			wantCode: http.StatusOK,
		},
		{
			name:      "database still initializing",
			ctx:       running,
			reloadErr: domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster database is still initializing"),

			wantCode: http.StatusBadRequest,
		},
		{
			name:      "no database leader",
			ctx:       running,
			reloadErr: fmt.Errorf("Failed to reload shared config: %w", driver.ErrNoAvailableLeader),

			wantCode: http.StatusInternalServerError,
		},
		{
			name:      "request canceled by the leader",
			ctx:       canceled,
			reloadErr: fmt.Errorf("Failed to reload shared config: %w", context.Canceled),

			wantCode: response.StatusClientClosedRequest,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			service := &clusterMock.MembershipServiceMock{
				ReloadSharedConfigFunc: func(context.Context) error {
					return tc.reloadErr
				},
			}

			handler := &membershipHandler{service: service}
			req := httptest.NewRequestWithContext(tc.ctx(t), http.MethodPost, "/internal/membership/:reload-config", nil)
			rec := httptest.NewRecorder()

			// Run test
			response.With(handler.reloadConfigPost)(rec, req)

			// Assert
			require.Equal(t, tc.wantCode, rec.Code, rec.Body.String())
			require.Len(t, service.ReloadSharedConfigCalls(), 1, "the shared config is reloaded once")
		})
	}
}

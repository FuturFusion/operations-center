package api

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	imageMock "github.com/FuturFusion/operations-center/internal/image/mock"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/warning"
	warningMock "github.com/FuturFusion/operations-center/internal/warning/mock"
	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_refreshImageSources(t *testing.T) {
	t.Parallel()

	scope := api.WarningScope{Scope: "refresh", EntityType: "image_sources", Entity: "-"}

	tests := []struct {
		name                   string
		refreshAllSkipped      []string
		refreshAllErr          error
		assertErr              require.ErrorAssertionFunc
		wantEmittedScopes      []api.WarningScope
		wantRemovedStaleScopes []api.WarningScope
	}{
		{
			name:                   "success - all sources refreshed",
			refreshAllSkipped:      nil,
			refreshAllErr:          nil,
			assertErr:              require.NoError,
			wantEmittedScopes:      nil,
			wantRemovedStaleScopes: []api.WarningScope{scope},
		},
		{
			name:                   "success - sources with a running refresh skipped",
			refreshAllSkipped:      []string{"one"},
			refreshAllErr:          nil,
			assertErr:              require.NoError,
			wantEmittedScopes:      nil,
			wantRemovedStaleScopes: nil,
		},
		{
			name:                   "error - RefreshAll",
			refreshAllSkipped:      nil,
			refreshAllErr:          boom.Error,
			assertErr:              boom.ErrorIs,
			wantEmittedScopes:      []api.WarningScope{scope},
			wantRemovedStaleScopes: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			imageSourceSvc := &imageMock.IncusImageSourceServiceMock{
				RefreshAllFunc: func(ctx context.Context) ([]string, error) {
					return tc.refreshAllSkipped, tc.refreshAllErr
				},
			}

			var emittedScopes []api.WarningScope
			var removedStaleScopes []api.WarningScope
			warningSvc := &warningMock.WarningServiceMock{
				EmitFunc: func(ctx context.Context, w warning.Warning) {
					emittedScopes = append(emittedScopes, api.WarningScope{Scope: w.Scope, EntityType: w.EntityType, Entity: w.Entity})
				},
				RemoveStaleFunc: func(ctx context.Context, scope api.WarningScope, newWarnings warning.Warnings) {
					removedStaleScopes = append(removedStaleScopes, scope)
				},
			}

			// Run test
			err := refreshImageSources(t.Context(), imageSourceSvc, warningSvc)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantEmittedScopes, emittedScopes, "A failed refresh emits a warning")
			require.Equal(t, tc.wantRemovedStaleScopes, removedStaleScopes, "Only a refresh of all sources removes the warning")
		})
	}
}

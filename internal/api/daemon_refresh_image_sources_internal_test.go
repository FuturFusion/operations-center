package api

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	imageMock "github.com/FuturFusion/operations-center/internal/image/mock"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/warning"
	warningMock "github.com/FuturFusion/operations-center/internal/warning/mock"
	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_refreshImageSources(t *testing.T) {
	t.Parallel()

	scope := api.WarningScope{Scope: "refresh", EntityType: "image_sources", Entity: "-"}

	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()

	severalErr := errors.Join(domain.NewErrorf(nil, "", "Image source one failed").WithCause(boom.Error), domain.NewErrorf(nil, "", "Image source two failed"))
	canceledErr := errors.Join(boom.Error, context.Canceled)

	tests := []struct {
		name                   string
		ctx                    context.Context
		refreshAllSkipped      []string
		refreshAllErr          error
		assertErr              require.ErrorAssertionFunc
		wantEmittedScopes      []api.WarningScope
		wantTypes              []api.WarningType
		wantCauses             []error
		wantMessages           []string
		wantRemovedStaleScopes []api.WarningScope
		wantKeptMessages       []string
		wantCalls              []string
	}{
		{
			name:                   "success - all sources refreshed",
			ctx:                    t.Context(),
			refreshAllSkipped:      nil,
			refreshAllErr:          nil,
			assertErr:              require.NoError,
			wantEmittedScopes:      nil,
			wantTypes:              nil,
			wantCauses:             nil,
			wantMessages:           nil,
			wantRemovedStaleScopes: []api.WarningScope{scope},
			wantKeptMessages:       nil,
			wantCalls:              []string{"RemoveStale"},
		},
		{
			name:                   "success - sources with a running refresh skipped",
			ctx:                    t.Context(),
			refreshAllSkipped:      []string{"one"},
			refreshAllErr:          nil,
			assertErr:              require.NoError,
			wantEmittedScopes:      nil,
			wantTypes:              nil,
			wantCauses:             nil,
			wantMessages:           nil,
			wantRemovedStaleScopes: nil,
			wantKeptMessages:       nil,
			wantCalls:              nil,
		},
		{
			name:                   "error - RefreshAll without checking a source",
			ctx:                    t.Context(),
			refreshAllSkipped:      nil,
			refreshAllErr:          boom.Error,
			assertErr:              boom.ErrorIs,
			wantEmittedScopes:      []api.WarningScope{scope},
			wantTypes:              []api.WarningType{api.WarningTypeUpdateRefreshFailed},
			wantCauses:             []error{boom.Error},
			wantMessages:           []string{"Refresh image sources failed: boom!"},
			wantRemovedStaleScopes: nil,
			wantKeptMessages:       nil,
			wantCalls:              []string{"Emit"},
		},
		{
			name:                   "error - several sources failed",
			ctx:                    t.Context(),
			refreshAllSkipped:      nil,
			refreshAllErr:          severalErr,
			assertErr:              boom.ErrorIs,
			wantEmittedScopes:      []api.WarningScope{scope},
			wantTypes:              []api.WarningType{api.WarningTypeUpdateRefreshFailed},
			wantCauses:             []error{severalErr},
			wantMessages:           []string{"Refresh image sources failed: Image source one failed", "Refresh image sources failed: Image source two failed"},
			wantRemovedStaleScopes: []api.WarningScope{scope},
			wantKeptMessages:       []string{"Refresh image sources failed: Image source one failed", "Refresh image sources failed: Image source two failed"},
			wantCalls:              []string{"Emit", "RemoveStale"},
		},
		{
			name:                   "error - RefreshAll with skipped sources",
			ctx:                    t.Context(),
			refreshAllSkipped:      []string{"one"},
			refreshAllErr:          errors.Join(boom.Error),
			assertErr:              boom.ErrorIs,
			wantEmittedScopes:      []api.WarningScope{scope},
			wantTypes:              []api.WarningType{api.WarningTypeUpdateRefreshFailed},
			wantCauses:             []error{errors.Join(boom.Error)},
			wantMessages:           []string{"Refresh image sources failed: boom!"},
			wantRemovedStaleScopes: nil,
			wantKeptMessages:       nil,
			wantCalls:              []string{"Emit"},
		},
		{
			name:                   "error - context done before all sources are checked",
			ctx:                    canceledCtx,
			refreshAllSkipped:      nil,
			refreshAllErr:          canceledErr,
			assertErr:              boom.ErrorIs,
			wantEmittedScopes:      []api.WarningScope{scope},
			wantTypes:              []api.WarningType{api.WarningTypeUpdateRefreshFailed},
			wantCauses:             []error{canceledErr},
			wantMessages:           []string{"Refresh image sources failed: boom!", "Refresh image sources failed: context canceled"},
			wantRemovedStaleScopes: nil,
			wantKeptMessages:       nil,
			wantCalls:              []string{"Emit"},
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
			var types []api.WarningType
			var causes []error
			var messages []string
			var removedStaleScopes []api.WarningScope
			var keptMessages []string
			var calls []string
			warningSvc := &warningMock.WarningServiceMock{
				EmitFunc: func(ctx context.Context, w warning.Warning) {
					calls = append(calls, "Emit")
					emittedScopes = append(emittedScopes, api.WarningScope{Scope: w.Scope, EntityType: w.EntityType, Entity: w.Entity})
					types = append(types, w.Type)
					causes = append(causes, w.Cause)
					messages = append(messages, w.Messages...)
				},
				RemoveStaleFunc: func(ctx context.Context, scope api.WarningScope, newWarnings warning.Warnings) {
					calls = append(calls, "RemoveStale")
					removedStaleScopes = append(removedStaleScopes, scope)
					for _, w := range newWarnings {
						keptMessages = append(keptMessages, w.Messages...)
					}
				},
			}

			// Run test
			err := refreshImageSources(tc.ctx, imageSourceSvc, warningSvc)

			// Assert
			tc.assertErr(t, err, "The error of the refresh is returned")
			require.Equal(t, tc.wantEmittedScopes, emittedScopes, "A failed refresh emits a warning")
			require.Equal(t, tc.wantTypes, types, "The warning has the type of a failed refresh")
			require.Equal(t, tc.wantCauses, causes, "The warning keeps the cause for the log")
			require.Equal(t, tc.wantMessages, messages, "The warning names every failed source")
			require.Equal(t, tc.wantRemovedStaleScopes, removedStaleScopes, "A skipped or unchecked source keeps the messages of the previous refresh")
			require.Equal(t, tc.wantKeptMessages, keptMessages, "The messages of the current failures are not stale")
			require.Equal(t, tc.wantCalls, calls, "Emit runs before RemoveStale to keep the count and the first occurrence of the warning")
		})
	}
}

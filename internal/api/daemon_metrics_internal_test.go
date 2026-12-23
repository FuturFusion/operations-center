package api

import (
	"testing"

	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	hostenv "github.com/FuturFusion/operations-center/internal/environment"
	"github.com/FuturFusion/operations-center/internal/environment/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/sqlite/entities"
	"github.com/FuturFusion/operations-center/internal/sql/cowsql/cowsqltest"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/metrics"
	"github.com/FuturFusion/operations-center/internal/util/testing/callseries"
	apisystem "github.com/FuturFusion/operations-center/shared/api/system"
)

func TestDaemon_componentMetrics(t *testing.T) {
	// Setup
	config.InitTest(t, &mock.EnvironmentMock{
		OSFunc:                 func() hostenv.OS { return hostenv.OSOther },
		HasIncusOSStateDirFunc: func() bool { return false },
		ClusteredFunc:          func() bool { return false },
	}, nil)
	t.Cleanup(func() { metrics.Apply(false, nil) })

	db, err := cowsqltest.Open(t)
	require.NoError(t, err)

	t.Cleanup(func() { require.NoError(t, db.Close()) })

	tx := transaction.Enable(db)
	stmts, err := entities.PrepareStmts(tx.(transaction.Preparer), false)
	require.NoError(t, err)

	ctx := entities.WithPreparedStmts(t.Context(), stmts)

	d := &Daemon{}
	channelSvc := d.setupChannelService(tx, nil)

	tests := []struct {
		name       string
		components []string

		wantSeries map[string]float64
	}{
		{
			name:       "default - component disabled",
			components: []string{"runtime"},

			wantSeries: map[string]float64{},
		},
		{
			name:       "parent enabled - service and repo record",
			components: []string{"provisioning"},

			wantSeries: map[string]float64{
				"operations_center_component_calls_total{method=GetByName}":                       1,
				"operations_center_component_call_duration_seconds{method=GetByName}":             1,
				"operations_center_component_call_errors_total{method=GetByName,retryable=false}": 1,
			},
		},
		{
			name:       "disabled again - series are gone",
			components: []string{"api"},

			wantSeries: map[string]float64{},
		},
	}

	// The cases run in order, each one changes the settings of the previous one.
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Run test
			err := config.UpdateLocalSettings(t.Context(), apisystem.SettingsLocalPut{
				LogLevel:          "WARN",
				MetricsEnabled:    true,
				MetricsComponents: tc.components,
			})
			require.NoError(t, err)

			_, err = channelSvc.GetByName(ctx, "missing")

			// Assert
			require.ErrorIs(t, err, domain.ErrNotFound, "the decorators pass on the error")
			require.Equal(t, tc.wantSeries, callseries.Gather(t, metrics.Gatherer(), "provisioning.channel_service"), "series of the service")
			require.Equal(t, tc.wantSeries, callseries.Gather(t, metrics.Gatherer(), "provisioning.channel_repo"), "series of the repository")
		})
	}
}

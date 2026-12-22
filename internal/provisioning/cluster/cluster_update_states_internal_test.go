package cluster

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	adapterMock "github.com/FuturFusion/operations-center/internal/provisioning/adapter/mock"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_clusterService_checkRestoreMembersOnline(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	member := func(name string, inMaintenance api.InMaintenanceState) provisioning.Server {
		return provisioning.Server{
			Name: name,
			VersionData: api.ServerVersionData{
				InMaintenance: new(inMaintenance),
			},
		}
	}

	tests := []struct {
		name              string
		servers           provisioning.Servers
		lastStatusUpdated time.Time
		statuses          map[string]string
		statusesErr       error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:              "members online",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.NotInMaintenance)},
			lastStatusUpdated: now,
			statuses:          map[string]string{"one": "Evacuated", "two": "Online"},
			statusesErr:       nil,

			assertErr: require.NoError,
		},
		{
			name:              "other member evacuated by Operations Center",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.InMaintenanceEvacuated)},
			lastStatusUpdated: now,
			statuses:          map[string]string{"one": "Evacuated", "two": "Evacuated"},
			statusesErr:       nil,

			assertErr: require.NoError,
		},
		{
			name:              "other member evacuated outside of Operations Center",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.NotInMaintenance)},
			lastStatusUpdated: now,
			statuses:          map[string]string{"one": "Evacuated", "two": "Evacuated"},
			statusesErr:       nil,

			assertErr: errassert.RetryableErrorContains("Cluster members not online: two (Evacuated)"),
		},
		{
			name:              "member missing",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.NotInMaintenance)},
			lastStatusUpdated: now,
			statuses:          map[string]string{"one": "Evacuated"},
			statusesErr:       nil,

			assertErr: errassert.RetryableErrorContains("Cluster reports 1 members, expected 2"),
		},
		{
			name:              "member statuses not available",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.NotInMaintenance)},
			lastStatusUpdated: now,
			statuses:          nil,
			statusesErr:       boom.Error,

			assertErr: errassert.RetryableBoomError,
		},
		{
			name:              "member offline at the limit",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.NotInMaintenance)},
			lastStatusUpdated: now.Add(-config.ClusterRollingUpdateMembersOnlineTimeout),
			statuses:          map[string]string{"one": "Evacuated", "two": "Offline"},
			statusesErr:       nil,

			assertErr: errassert.RetryableErrorContains("two (Offline)"),
		},
		{
			name:              "member offline beyond the limit",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.NotInMaintenance)},
			lastStatusUpdated: now.Add(-config.ClusterRollingUpdateMembersOnlineTimeout - time.Second),
			statuses:          map[string]string{"one": "Evacuated", "two": "Offline"},
			statusesErr:       nil,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrTerminal, a...)
				require.ErrorContains(tt, err, `Server "one" does not see all cluster members online after 15m0s: Cluster members not online: two (Offline)`, a...)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			s := &clusterService{
				client: &adapterMock.ClusterClientPortMock{
					GetClusterMemberStatusesFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (map[string]string, error) {
						return tc.statuses, tc.statusesErr
					},
				},
				now: func() time.Time { return now },
			}

			server := tc.servers[0]
			server.LastStatusUpdated = tc.lastStatusUpdated

			// Run test
			err := s.checkRestoreMembersOnline(t.Context(), tc.servers, server)

			// Assert
			tc.assertErr(t, err, "only members online, or evacuated by Operations Center, let the restore go ahead")
		})
	}
}

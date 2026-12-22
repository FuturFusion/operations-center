package cluster

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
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
		runStartedAt      time.Time
		statuses          map[string]string
		statusesErr       error
		reachableErrs     map[string]error

		assertErr        require.ErrorAssertionFunc
		wantReachableVia []string
	}{
		{
			name:              "members online",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.NotInMaintenance)},
			lastStatusUpdated: now,
			runStartedAt:      now.Add(-24 * time.Hour),
			statuses:          map[string]string{"one": "Evacuated", "two": "Online"},
			statusesErr:       nil,
			reachableErrs:     nil,

			assertErr:        require.NoError,
			wantReachableVia: []string{"two"},
		},
		{
			name:              "other member evacuated",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.InMaintenanceEvacuated)},
			lastStatusUpdated: now,
			runStartedAt:      now.Add(-24 * time.Hour),
			statuses:          map[string]string{"one": "Evacuated", "two": "Evacuated"},
			statusesErr:       nil,
			reachableErrs:     nil,

			assertErr:        require.NoError,
			wantReachableVia: nil,
		},
		{
			name:              "other member evacuated since the last poll",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.NotInMaintenance)},
			lastStatusUpdated: now,
			runStartedAt:      now.Add(-24 * time.Hour),
			statuses:          map[string]string{"one": "Evacuated", "two": "Evacuated"},
			statusesErr:       nil,
			reachableErrs:     nil,

			assertErr:        errassert.RetryableErrorContains("Cluster members not online: two (Evacuated)"),
			wantReachableVia: nil,
		},
		{
			name:              "member missing",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.NotInMaintenance)},
			lastStatusUpdated: now,
			runStartedAt:      now.Add(-24 * time.Hour),
			statuses:          map[string]string{"one": "Evacuated"},
			statusesErr:       nil,
			reachableErrs:     nil,

			assertErr:        errassert.RetryableErrorContains("Cluster reports 1 members, expected 2"),
			wantReachableVia: nil,
		},
		{
			name:              "member statuses not available",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.NotInMaintenance)},
			lastStatusUpdated: now,
			runStartedAt:      now.Add(-24 * time.Hour),
			statuses:          nil,
			statusesErr:       boom.Error,
			reachableErrs:     nil,

			assertErr:        errassert.RetryableBoomError,
			wantReachableVia: nil,
		},
		{
			name:              "member offline at the limit",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.NotInMaintenance)},
			lastStatusUpdated: now.Add(-config.ClusterRollingUpdateMembersOnlineTimeout),
			runStartedAt:      now.Add(-24 * time.Hour),
			statuses:          map[string]string{"one": "Evacuated", "two": "Offline"},
			statusesErr:       nil,
			reachableErrs:     nil,

			assertErr:        errassert.RetryableErrorContains("two (Offline)"),
			wantReachableVia: nil,
		},
		{
			name:              "member offline beyond the limit",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.NotInMaintenance)},
			lastStatusUpdated: now.Add(-config.ClusterRollingUpdateMembersOnlineTimeout - time.Second),
			runStartedAt:      now.Add(-24 * time.Hour),
			statuses:          map[string]string{"one": "Evacuated", "two": "Offline"},
			statusesErr:       nil,
			reachableErrs:     nil,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrTerminal, a...)
				require.ErrorContains(tt, err, `Server "one" is not ready for the restore after 15m0s: Cluster members not online: two (Offline)`, a...)
			},
			wantReachableVia: nil,
		},
		{
			name:              "server left evacuated by an earlier run, member offline at the limit",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.NotInMaintenance)},
			lastStatusUpdated: now.Add(-24 * time.Hour),
			runStartedAt:      now.Add(-config.ClusterRollingUpdateMembersOnlineTimeout),
			statuses:          map[string]string{"one": "Evacuated", "two": "Offline"},
			statusesErr:       nil,
			reachableErrs:     nil,

			assertErr:        errassert.RetryableErrorContains("two (Offline)"),
			wantReachableVia: nil,
		},
		{
			name:              "server left evacuated by an earlier run, member offline beyond the limit",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.NotInMaintenance)},
			lastStatusUpdated: now.Add(-24 * time.Hour),
			runStartedAt:      now.Add(-config.ClusterRollingUpdateMembersOnlineTimeout - time.Second),
			statuses:          map[string]string{"one": "Evacuated", "two": "Offline"},
			statusesErr:       nil,
			reachableErrs:     nil,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrTerminal, a...)
				require.ErrorContains(tt, err, "two (Offline)", a...)
			},
			wantReachableVia: nil,
		},
		{
			name:              "server reachable through all members in service",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.NotInMaintenance), member("three", api.InMaintenanceEvacuated), member("four", api.NotInMaintenance)},
			lastStatusUpdated: now,
			runStartedAt:      now.Add(-24 * time.Hour),
			statuses:          map[string]string{"one": "Evacuated", "two": "Online", "three": "Evacuated", "four": "Online"},
			statusesErr:       nil,
			reachableErrs:     nil,

			assertErr:        require.NoError,
			wantReachableVia: []string{"two", "four"},
		},
		{
			name:              "server not reachable through one member",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.NotInMaintenance), member("three", api.InMaintenanceEvacuated), member("four", api.NotInMaintenance)},
			lastStatusUpdated: now,
			runStartedAt:      now.Add(-24 * time.Hour),
			statuses:          map[string]string{"one": "Evacuated", "two": "Online", "three": "Evacuated", "four": "Online"},
			statusesErr:       nil,
			reachableErrs:     map[string]error{"four": errors.New(`Cluster member "one" is offline`)},

			assertErr:        errassert.RetryableErrorContains(`Cluster member "one" is offline`),
			wantReachableVia: []string{"two", "four"},
		},
		{
			name:              "server not reachable through one member beyond the limit",
			servers:           provisioning.Servers{member("one", api.InMaintenanceEvacuated), member("two", api.NotInMaintenance), member("three", api.InMaintenanceEvacuated), member("four", api.NotInMaintenance)},
			lastStatusUpdated: now.Add(-config.ClusterRollingUpdateMembersOnlineTimeout - time.Second),
			runStartedAt:      now.Add(-24 * time.Hour),
			statuses:          map[string]string{"one": "Evacuated", "two": "Online", "three": "Evacuated", "four": "Online"},
			statusesErr:       nil,
			reachableErrs:     map[string]error{"four": errors.New(`Cluster member "one" is offline`)},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrTerminal, a...)
				require.ErrorContains(tt, err, `Server "one" is not ready for the restore after 15m0s: Cluster member "one" is offline`, a...)
			},
			wantReachableVia: []string{"two", "four"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			client := &adapterMock.ClusterClientPortMock{
				GetClusterMemberStatusesFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (map[string]string, error) {
					return tc.statuses, tc.statusesErr
				},
				CheckClusterMemberReachableFunc: func(ctx context.Context, endpoint provisioning.Endpoint, memberName string) error {
					return tc.reachableErrs[endpoint.GetName()]
				},
			}

			s := &clusterService{
				client: client,
				now:    func() time.Time { return now },
			}

			server := tc.servers[0]
			server.LastStatusUpdated = tc.lastStatusUpdated
			server.StatusInternal.Update = &provisioning.ServerUpdate{StartedAt: tc.runStartedAt}

			// Run test
			err := s.checkRestoreMembersOnline(t.Context(), tc.servers, server)

			// Assert
			tc.assertErr(t, err, "only members online, or evacuated at the last poll, let the restore go ahead")

			var reachableVia []string
			for _, call := range client.CheckClusterMemberReachableCalls() {
				require.Equal(t, "one", call.MemberName, "only the rebooted server is checked")
				reachableVia = append(reachableVia, call.Endpoint.GetName())
			}

			require.Equal(t, tc.wantReachableVia, reachableVia, "every member in service is asked, evacuated members are not")
		})
	}
}

func Test_clusterService_checkRestoreMembersOnline_memberHangs(t *testing.T) {
	t.Parallel()

	hang := func(ctx context.Context) error {
		<-ctx.Done()

		return ctx.Err()
	}

	tests := []struct {
		name         string
		statusesErr  func(ctx context.Context) error
		reachableErr func(ctx context.Context) error
	}{
		{
			name:         "member statuses",
			statusesErr:  hang,
			reachableErr: func(ctx context.Context) error { return nil },
		},
		{
			name:         "member reachable",
			statusesErr:  func(ctx context.Context) error { return nil },
			reachableErr: hang,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				// Setup
				start := time.Now()

				s := &clusterService{
					client: &adapterMock.ClusterClientPortMock{
						GetClusterMemberStatusesFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (map[string]string, error) {
							return map[string]string{"one": "Evacuated", "two": "Online"}, tc.statusesErr(ctx)
						},
						CheckClusterMemberReachableFunc: func(ctx context.Context, endpoint provisioning.Endpoint, memberName string) error {
							return tc.reachableErr(ctx)
						},
					},
					now: time.Now,
				}

				servers := provisioning.Servers{
					{Name: "one", LastStatusUpdated: start},
					{Name: "two", LastStatusUpdated: start},
				}

				// Run test
				err := s.checkRestoreMembersOnline(t.Context(), servers, servers[0])

				// Assert
				errassert.RetryableErrorContains(context.DeadlineExceeded.Error())(t, err)
				require.Equal(t, config.ClusterRollingUpdateMembersOnlineRequestTimeout, time.Since(start), "a member, that does not answer, does not block the control loop")
			})
		})
	}
}

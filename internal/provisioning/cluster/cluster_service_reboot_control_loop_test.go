package cluster_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	adapterMock "github.com/FuturFusion/operations-center/internal/provisioning/adapter/mock"
	"github.com/FuturFusion/operations-center/internal/util/ptr"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
	"github.com/FuturFusion/operations-center/shared/api"
)

// rebootOnlyServerClient returns a client mock, which drives the given world
// through an on demand rolling reboot, i.e. without ever applying an update.
func rebootOnlyServerClient(world *serverWorld) *adapterMock.ServerClientPortMock {
	return &adapterMock.ServerClientPortMock{
		IncusClientFunc: adapterMock.IncusClientWithoutMeshNetwork,
		UpdateUpdateConfigFunc: func(ctx context.Context, server provisioning.Server, providerConfig provisioning.ServerSystemUpdate) error {
			return nil
		},
		PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
			if world.isRebooting(endpoint.GetName()) {
				return domain.NewRetryableErr(errors.New("rebooting"))
			}

			return nil
		},
		IsReadyFunc: func(ctx context.Context, server provisioning.Server) error {
			return nil
		},
		GetResourcesFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (api.HardwareData, error) {
			return api.HardwareData{}, nil
		},
		GetOSDataFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (api.OSData, error) {
			return api.OSData{
				Network: incusosapi.SystemNetwork{
					State: incusosapi.SystemNetworkState{
						Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
							"eth0": {
								Addresses: []string{"192.168.0.100"},
								Roles:     []string{"management"},
							},
						},
					},
				},
			}, nil
		},
		GetVersionDataFunc: func(ctx context.Context, server provisioning.Server) (api.ServerVersionData, error) {
			return world.getVersionData(server.Name), nil
		},
		GetServerTypeFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (api.ServerType, error) {
			return api.ServerTypeIncus, nil
		},
		UpdateOSFunc: func(ctx context.Context, server provisioning.Server, osOnly bool) error {
			return errors.New("no update must be triggered during an on demand rolling reboot")
		},
		UpdateApplicationFunc: func(ctx context.Context, server provisioning.Server, application string) error {
			return errors.New("no application update must be triggered during an on demand rolling reboot")
		},
		EvacuateFunc: func(ctx context.Context, server provisioning.Server, callback func(ctx context.Context, err error)) error {
			world.set(server.Name, versionDataRebootOnlyEvacuating, false)
			world.deferTransition(serverWorldTransition{
				server:      server.Name,
				versionData: versionDataRebootOnlyEvacuated,
				callback:    callback,
			})

			return nil
		},
		RebootFunc: func(ctx context.Context, server provisioning.Server) error {
			world.set(server.Name, versionDataRebootOnlyEvacuated, true)
			world.deferTransition(serverWorldTransition{
				server:      server.Name,
				versionData: versionDataRebootOnlyEvacuated,
			})

			return nil
		},
		RestoreFunc: func(ctx context.Context, server provisioning.Server, restoreModeSkip bool, callback func(ctx context.Context, err error)) error {
			world.set(server.Name, versionDataRebootOnlyRestoring, false)
			world.deferTransition(serverWorldTransition{
				server:      server.Name,
				versionData: versionDataRebootOnlyRestored,
				callback:    callback,
			})

			return nil
		},
	}
}

// rebootOnlyWorld returns a world, which reports what the given servers have been
// registered with, minus the fields, that are calculated during polling.
func rebootOnlyWorld(servers ...provisioning.Server) *serverWorld {
	versionData := make(map[string]api.ServerVersionData, len(servers))
	for _, server := range servers {
		versionData[server.Name] = api.ServerVersionData{
			OS:            server.VersionData.OS,
			Applications:  slices.Clone(server.VersionData.Applications),
			UpdateChannel: server.VersionData.UpdateChannel,
		}
	}

	return newServerWorld(versionData)
}

// setupRebootOnlyCluster wires up a cluster service backed by a real SQLite
// schema, with the given servers already registered and up to date.
func setupRebootOnlyCluster(t *testing.T, ctx context.Context, listenerName string, servers ...provisioning.Server) (provisioning.ClusterService, *serverWorld, *log.SyncBuffer) {
	t.Helper()

	world := rebootOnlyWorld(servers...)

	// The most recent available version matches the installed one, nothing is
	// pending for any of the servers.
	clusterSvc, _, logBuf := setupControlLoopCluster(t, ctx, listenerName, rebootOnlyServerClient(world), "1", servers...)

	return clusterSvc, world, logBuf
}

func setupRebootOnlyClusterWithRetryBackoff(t *testing.T, ctx context.Context, listenerName string, retryBackoff time.Duration, servers ...provisioning.Server) (provisioning.ClusterService, *serverWorld, *controlLoopEnv) {
	t.Helper()

	world := rebootOnlyWorld(servers...)

	env := setupControlLoopEnv(t, ctx, servers...)
	env.rollingUpdateStepRetryBackoff = retryBackoff

	clusterSvc, _ := newControlLoopServices(t, env, listenerName, rebootOnlyServerClient(world), "1")

	return clusterSvc, world, env
}

// driveRebootToCompletion runs the control loop until the rolling reboot has
// finished and returns the progress descriptions, a user would have observed.
func driveRebootToCompletion(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, world *serverWorld, iterations int, beforeIteration ...func(ctx context.Context)) []string {
	t.Helper()

	var observed []string

	success := false
	for range iterations {
		c, err := clusterSvc.GetByName(ctx, "clusterA")
		require.NoError(t, err)
		if c.UpdateStatus.InProgressStatus.InProgress == api.ClusterUpdateInProgressInactive {
			success = true
			break
		}

		require.Empty(t, c.UpdateStatus.InProgressStatus.Error)

		// Observe the progress the same way a user does.
		observed = append(observed, ptr.From(c.UpdateStatus.InProgressStatus.StatusDescription))

		// A server completes an action, which has been triggered on it, asynchronously.
		// Let it complete only if it was already running before this iteration, so that
		// the state, the action leads to, is reported at least once.
		pending := world.pendingCount()

		for _, hook := range beforeIteration {
			hook(ctx)
		}

		err = clusterSvc.ClusterUpdateControlLoop(ctx, nil)
		if !domain.IsRetryableError(err) {
			require.NoError(t, err)
		}

		if pending > 0 {
			world.release(ctx)
		}

		time.Sleep(controlLoopInterval)
	}

	require.True(t, success, "rolling reboot did not complete, observed: %v", observed)

	return observed
}

func TestClusterService_ClusterRollingRebootControlLoopSingleNodeCluster(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*50)
		defer cancel()

		clusterSvc, world, logBuf := setupRebootOnlyCluster(t, ctx, "ClusterRollingRebootCycleSingleNodeCluster", clusterMemberServer(t, "one"))

		err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
		require.NoError(t, err)

		c, err := clusterSvc.GetByName(ctx, "clusterA")
		require.NoError(t, err)
		require.Equal(t, api.ClusterUpdateInProgressRollingReboot, c.UpdateStatus.InProgressStatus.InProgress)
		require.Equal(t, []string{"one"}, c.UpdateStatus.InProgressStatus.PendingReboot)

		observed := driveRebootToCompletion(t, ctx, clusterSvc, world, 100)

		requireProgressOnlyMovesForward(t, observed)

		require.Equal(t, []string{
			`[1/7] evacuation pending server "one"`,
			`[2/7] evacuating server "one"`,
			`[3/7] in maintenance, reboot pending server "one"`,
			`[4/7] in maintenance, rebooting server "one"`,
			`[5/7] in maintenance, restore pending server "one"`,
			`[6/7] restoring server "one"`,
			`[7/7] post restore server "one"`,
		}, clusterUpdateStatesFromLog(t, logBuf.String()))
	})
}

func TestClusterService_ClusterRollingRebootControlLoopMultiNodeCluster(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*100)
		defer cancel()

		clusterSvc, world, logBuf := setupRebootOnlyCluster(
			t, ctx, "ClusterRollingRebootCycleMultiNodeCluster",
			clusterMemberServer(t, "serverA"),
			clusterMemberServer(t, "serverB"),
			clusterMemberServer(t, "serverC"),
		)

		err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
		require.NoError(t, err)

		c, err := clusterSvc.GetByName(ctx, "clusterA")
		require.NoError(t, err)
		require.Equal(t, []string{"serverA", "serverB", "serverC"}, c.UpdateStatus.InProgressStatus.PendingReboot)

		observed := driveRebootToCompletion(t, ctx, clusterSvc, world, 200)

		requireProgressOnlyMovesForward(t, observed)

		require.Equal(t, []string{
			`[ 1/21] evacuation pending server "serverA"`,
			`[ 2/21] evacuating server "serverA"`,
			`[ 3/21] in maintenance, reboot pending server "serverA"`,
			`[ 4/21] in maintenance, rebooting server "serverA"`,
			`[ 5/21] in maintenance, restore pending server "serverA"`,
			`[ 6/21] restoring server "serverA"`,
			`[ 7/21] post restore server "serverA"`,
			`[ 8/21] evacuation pending server "serverB"`,
			`[ 9/21] evacuating server "serverB"`,
			`[10/21] in maintenance, reboot pending server "serverB"`,
			`[11/21] in maintenance, rebooting server "serverB"`,
			`[12/21] in maintenance, restore pending server "serverB"`,
			`[13/21] restoring server "serverB"`,
			`[14/21] post restore server "serverB"`,
			`[15/21] evacuation pending server "serverC"`,
			`[16/21] evacuating server "serverC"`,
			`[17/21] in maintenance, reboot pending server "serverC"`,
			`[18/21] in maintenance, rebooting server "serverC"`,
			`[19/21] in maintenance, restore pending server "serverC"`,
			`[20/21] restoring server "serverC"`,
			`[21/21] post restore server "serverC"`,
		}, clusterUpdateStatesFromLog(t, logBuf.String()))
	})
}

func TestClusterService_ClusterRollingRebootControlLoopMarksServerRebooted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*50)
		defer cancel()

		clusterSvc, world, _ := setupRebootOnlyCluster(t, ctx, "ClusterRollingRebootCycleMarksServerRebooted", clusterMemberServer(t, "one"))

		err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
		require.NoError(t, err)

		// Drive the loop until the reboot of the single server has been triggered.
		rebooted := false
		for range 100 {
			c, err := clusterSvc.GetByName(ctx, "clusterA")
			require.NoError(t, err)
			require.Empty(t, c.UpdateStatus.InProgressStatus.Error)

			if !slices.Contains(c.UpdateStatus.InProgressStatus.PendingReboot, "one") {
				rebooted = true
				break
			}

			pending := world.pendingCount()

			err = clusterSvc.ClusterUpdateControlLoop(ctx, nil)
			if !domain.IsRetryableError(err) {
				require.NoError(t, err)
			}

			if pending > 0 {
				world.release(ctx)
			}

			time.Sleep(controlLoopInterval)
		}

		require.True(t, rebooted, "server was not dropped from the pending reboot list")

		c, err := clusterSvc.GetByName(ctx, "clusterA")
		require.NoError(t, err)
		require.Empty(t, c.UpdateStatus.InProgressStatus.PendingReboot)
		require.Equal(t, api.ClusterUpdateInProgressRollingReboot, c.UpdateStatus.InProgressStatus.InProgress)
	})
}

func TestClusterService_LaunchClusterRebootRejectsUnsuitableServers(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(server *provisioning.Server)
		wantErrIs string
	}{
		{
			name: "server is evacuating",
			mutate: func(server *provisioning.Server) {
				server.StatusDetail = api.ServerStatusDetailReadyEvacuating
			},
			wantErrIs: "is busy",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*50)
				defer cancel()

				server := clusterMemberServer(t, "one")
				tc.mutate(&server)

				clusterSvc, _, _ := setupRebootOnlyCluster(t, ctx, "ClusterRollingRebootReject"+tc.name, server)

				err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
				var verr domain.ErrValidation
				require.ErrorAs(t, err, &verr)
				require.ErrorContains(t, err, tc.wantErrIs)

				c, err := clusterSvc.GetByName(ctx, "clusterA")
				require.NoError(t, err)
				require.Equal(t, api.ClusterUpdateInProgressInactive, c.UpdateStatus.InProgressStatus.InProgress)
				require.Empty(t, c.UpdateStatus.InProgressStatus.PendingReboot)
			})
		})
	}
}

func TestClusterService_LaunchClusterRebootRejectsSecondRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*50)
		defer cancel()

		clusterSvc, _, _ := setupRebootOnlyCluster(t, ctx, "ClusterRollingRebootRejectsSecondRun", clusterMemberServer(t, "one"))

		err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
		require.NoError(t, err)

		err = clusterSvc.LaunchClusterReboot(ctx, "clusterA")
		require.ErrorIs(t, err, domain.ErrOperationNotPermitted)

		err = clusterSvc.AbortClusterOperation(ctx, "clusterA")
		require.NoError(t, err)

		c, err := clusterSvc.GetByName(ctx, "clusterA")
		require.NoError(t, err)
		require.Equal(t, api.ClusterUpdateInProgressInactive, c.UpdateStatus.InProgressStatus.InProgress)
		require.Empty(t, c.UpdateStatus.InProgressStatus.PendingReboot)
	})
}

func TestClusterService_ClusterRollingRebootControlLoopFailingRestore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*200)
		defer cancel()

		clusterSvc, world, _ := setupRebootOnlyCluster(t, ctx, "ClusterRollingRebootFailingRestore", clusterMemberServer(t, "one"))

		err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
		require.NoError(t, err)

		restoreAttempts := 0
		terminal := ""
		var observed []string

		for range 300 {
			c, err := clusterSvc.GetByName(ctx, "clusterA")
			require.NoError(t, err)

			if c.UpdateStatus.InProgressStatus.InProgress == api.ClusterUpdateInProgressError {
				terminal = c.UpdateStatus.InProgressStatus.Error
				break
			}

			if c.UpdateStatus.InProgressStatus.InProgress == api.ClusterUpdateInProgressInactive {
				break
			}

			description := ptr.From(c.UpdateStatus.InProgressStatus.StatusDescription)
			observed = append(observed, description)

			pending := world.pendingCount()

			err = clusterSvc.ClusterUpdateControlLoop(ctx, nil)
			if !domain.IsRetryableError(err) && !errors.Is(err, domain.ErrTerminal) {
				require.NoError(t, err)
			}

			if pending > 0 {
				if strings.Contains(description, "restoring") {
					restoreAttempts++
					world.releaseWithErr(ctx, versionDataRebootOnlyEvacuated, errors.New("restore failed"))
				} else {
					world.release(ctx)
				}
			}

			time.Sleep(controlLoopInterval)
		}

		t.Logf("restore attempts: %d, observed: %v", restoreAttempts, dedupe(observed))

		require.NotEmpty(t, terminal, "rolling reboot did not report a terminal error, observed: %v", dedupe(observed))
		require.GreaterOrEqual(t, restoreAttempts, 2, "restore has not been retried")
	})
}

func TestClusterService_ClusterRollingRebootControlLoopBacksOffBetweenRestoreAttempts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*200)
		defer cancel()

		const retryBackoff = 30 * time.Second

		clusterSvc, world, env := setupRebootOnlyClusterWithRetryBackoff(t, ctx, "ClusterRollingRebootBacksOffBetweenRestoreAttempts", retryBackoff, clusterMemberServer(t, "one"))

		err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
		require.NoError(t, err)

		restoreAttempts := 0

		// drive advances the rolling reboot by one iteration of the control loop and
		// fails every restore, which the previous iteration has triggered.
		drive := func() {
			c, err := clusterSvc.GetByName(ctx, "clusterA")
			require.NoError(t, err)

			description := ptr.From(c.UpdateStatus.InProgressStatus.StatusDescription)
			pending := world.pendingCount()

			err = clusterSvc.ClusterUpdateControlLoop(ctx, nil)
			if !domain.IsRetryableError(err) && !errors.Is(err, domain.ErrTerminal) {
				require.NoError(t, err)
			}

			if pending > 0 {
				if strings.Contains(description, "restoring") {
					restoreAttempts++
					world.releaseWithErr(ctx, versionDataRebootOnlyEvacuated, errors.New("restore failed"))
				} else {
					world.release(ctx)
				}
			}

			time.Sleep(controlLoopInterval)
		}

		// Drive the rolling reboot up to the first failed restore.
		for range 300 {
			if restoreAttempts > 0 {
				break
			}

			drive()
		}

		require.Equal(t, 1, restoreAttempts, "the restore has not been attempted at all")

		// For as long as the backoff has not elapsed, the failed attempt is not
		// retried, no matter how often the control loop picks the server up.
		for range 50 {
			drive()
		}

		require.Equal(t, 1, restoreAttempts, "the restore has been retried within the backoff")

		// Past the backoff, the next attempt is granted.
		env.clock.advance(retryBackoff + time.Second)

		for range 300 {
			if restoreAttempts > 1 {
				break
			}

			drive()
		}

		require.Equal(t, 2, restoreAttempts, "the restore has not been retried after the backoff")
	})
}

func TestClusterService_ClusterRollingRebootControlLoopTransientRestoreFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*200)
		defer cancel()

		clusterSvc, world, logBuf := setupRebootOnlyCluster(t, ctx, "ClusterRollingRebootTransientRestoreFailure", clusterMemberServer(t, "one"))

		err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
		require.NoError(t, err)

		restoreFailed := false
		success := false
		var observed []string

		for range 300 {
			c, err := clusterSvc.GetByName(ctx, "clusterA")
			require.NoError(t, err)
			require.Empty(t, c.UpdateStatus.InProgressStatus.Error)

			if c.UpdateStatus.InProgressStatus.InProgress == api.ClusterUpdateInProgressInactive {
				success = true
				break
			}

			description := ptr.From(c.UpdateStatus.InProgressStatus.StatusDescription)
			observed = append(observed, description)

			pending := world.pendingCount()

			err = clusterSvc.ClusterUpdateControlLoop(ctx, nil)
			if !domain.IsRetryableError(err) {
				require.NoError(t, err)
			}

			if pending > 0 {
				if !restoreFailed && strings.Contains(description, "restoring") {
					restoreFailed = true
					world.releaseWithErr(ctx, versionDataRebootOnlyEvacuated, errors.New("restore failed"))
				} else {
					world.release(ctx)
				}
			}

			time.Sleep(controlLoopInterval)
		}

		require.True(t, restoreFailed, "restore did not fail, observed: %v", dedupe(observed))
		require.True(t, success, "rolling reboot did not complete, observed: %v", dedupe(observed))

		requireProgressOnlyMovesForward(t, observed)

		require.Equal(t, []string{
			`[1/7] evacuation pending server "one"`,
			`[2/7] evacuating server "one"`,
			`[3/7] in maintenance, reboot pending server "one"`,
			`[4/7] in maintenance, rebooting server "one"`,
			`[5/7] in maintenance, restore pending server "one"`,
			`[6/7] restoring server "one"`,
			`[5/7] in maintenance, restore pending server "one"`,
			`[6/7] restoring server "one"`,
			`[7/7] post restore server "one"`,
		}, clusterUpdateStatesFromLog(t, logBuf.String()))
	})
}

// driveRebootToEnd runs the control loop until the rolling reboot has ended and
// returns the error, it ended with. The first restore, that has been triggered,
// is handed to completeRestore instead of being completed.
func driveRebootToEnd(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, world *serverWorld, completeRestore func(ctx context.Context)) string {
	t.Helper()

	for range 300 {
		c, err := clusterSvc.GetByName(ctx, "clusterA")
		require.NoError(t, err)

		switch c.UpdateStatus.InProgressStatus.InProgress {
		case api.ClusterUpdateInProgressError:
			return c.UpdateStatus.InProgressStatus.Error

		case api.ClusterUpdateInProgressInactive:
			return ""
		}

		description := ptr.From(c.UpdateStatus.InProgressStatus.StatusDescription)
		pending := world.pendingCount()

		err = clusterSvc.ClusterUpdateControlLoop(ctx, nil)
		if !domain.IsRetryableError(err) && !errors.Is(err, domain.ErrTerminal) {
			require.NoError(t, err)
		}

		if pending > 0 {
			if completeRestore != nil && strings.Contains(description, "restoring") {
				completeRestore(ctx)
				completeRestore = nil
			} else {
				world.release(ctx)
			}
		}

		time.Sleep(controlLoopInterval)
	}

	c, err := clusterSvc.GetByName(ctx, "clusterA")
	require.NoError(t, err)

	require.Fail(t, "rolling reboot did not end", "last state: %q", ptr.From(c.UpdateStatus.InProgressStatus.StatusDescription))

	return ""
}

// memberRestored reports the cluster member back in service, the way Incus does
// with the cluster-member-restored event.
func memberRestored(t *testing.T, ctx context.Context, serverSvc provisioning.ServerService, world *serverWorld, name string) {
	t.Helper()

	world.set(name, versionDataRebootOnlyRestored, false)

	err := serverSvc.ResyncByName(ctx, "clusterA", domain.LifecycleEvent{
		ResourceType: domain.ResourceTypeServer,
		Operation:    domain.LifecycleOperationRestore,
		Source:       domain.LifecycleSource{Name: name},
	})
	require.NoError(t, err)
}

func TestClusterService_ClusterRollingRebootControlLoopRestoreFailureWithMemberInService(t *testing.T) {
	// Incus puts the member back into service and sends the event, even if it
	// fails to move instances back.
	restoreErr := errors.New("Failed to restore instances:\n - default/mini-alpine-0: Failed to connect to source events: Target cluster member is unavailable")

	tests := []struct {
		name            string
		completeRestore func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, serverSvc provisioning.ServerService, world *serverWorld, clock *testClock)
	}{
		{
			name: "failure before the restored event",
			completeRestore: func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, serverSvc provisioning.ServerService, world *serverWorld, clock *testClock) {
				t.Helper()

				world.releaseWithErr(ctx, versionDataRebootOnlyRestored, restoreErr)
				memberRestored(t, ctx, serverSvc, world, "one")
			},
		},
		{
			name: "restored event before the failure",
			completeRestore: func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, serverSvc provisioning.ServerService, world *serverWorld, clock *testClock) {
				t.Helper()

				memberRestored(t, ctx, serverSvc, world, "one")
				world.releaseWithErr(ctx, versionDataRebootOnlyRestored, restoreErr)
			},
		},
		{
			name: "failure long after the restored event",
			completeRestore: func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, serverSvc provisioning.ServerService, world *serverWorld, clock *testClock) {
				t.Helper()

				memberRestored(t, ctx, serverSvc, world, "one")

				for range 5 {
					clock.advance(10 * time.Minute)

					err := clusterSvc.ClusterUpdateControlLoop(ctx, nil)
					require.NoError(t, err, "the run waits for the outcome of the restore beyond the post restore delay")
				}

				world.releaseWithErr(ctx, versionDataRebootOnlyRestored, restoreErr)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*200)
				defer cancel()

				// Setup
				server := clusterMemberServer(t, "one")
				world := rebootOnlyWorld(server)
				serverClient := rebootOnlyServerClient(world)

				env := setupControlLoopEnv(t, ctx, server)
				clusterSvc, serverSvc := newControlLoopServices(t, env, t.Name(), serverClient, "1")

				err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
				require.NoError(t, err)

				// Run test
				runErr := driveRebootToEnd(t, ctx, clusterSvc, world, func(ctx context.Context) {
					tc.completeRestore(t, ctx, clusterSvc, serverSvc, world, env.clock)
				})

				// Assert
				require.Contains(t, runErr, `Failed to restore server "one"`, "the failed restore ends the run")
				require.Contains(t, runErr, "Target cluster member is unavailable", "the run reports the error of Incus")
				require.Len(t, serverClient.RestoreCalls(), 1, "a restore, which put the member back into service, is not retried")
			})
		})
	}
}

func TestClusterService_ClusterRollingRebootControlLoopRestoreWaitsForMembersOnline(t *testing.T) {
	// memberStatuses reports the rebooted server evacuated and the other one as given.
	memberStatuses := func(endpoint provisioning.Endpoint, otherStatus string) map[string]string {
		other := "two"
		if endpoint.GetName() == "two" {
			other = "one"
		}

		return map[string]string{
			endpoint.GetName(): "Evacuated",
			other:              otherStatus,
		}
	}

	completeAllRestores := func(env *controlLoopEnv, world *serverWorld) func(ctx context.Context) {
		return nil
	}

	inService := func(t *testing.T) []provisioning.Server {
		t.Helper()

		return []provisioning.Server{clusterMemberServer(t, "one"), clusterMemberServer(t, "two")}
	}

	tests := []struct {
		name            string
		servers         func(t *testing.T) []provisioning.Server
		statuses        func(env *controlLoopEnv, endpoint provisioning.Endpoint, call int) (map[string]string, error)
		completeRestore func(env *controlLoopEnv, world *serverWorld) func(ctx context.Context)

		assertRunErr     require.ValueAssertionFunc
		wantRestoreCalls int
		wantStatusChecks int
	}{
		{
			name:    "members online",
			servers: inService,
			statuses: func(env *controlLoopEnv, endpoint provisioning.Endpoint, call int) (map[string]string, error) {
				return memberStatuses(endpoint, "Online"), nil
			},
			completeRestore: completeAllRestores,

			assertRunErr:     require.Empty,
			wantRestoreCalls: 2,
			wantStatusChecks: 2,
		},
		{
			name:    "member online after more checks than the restore has attempts",
			servers: inService,
			statuses: func(env *controlLoopEnv, endpoint provisioning.Endpoint, call int) (map[string]string, error) {
				if call < 5 {
					return memberStatuses(endpoint, "Offline"), nil
				}

				return memberStatuses(endpoint, "Online"), nil
			},
			completeRestore: completeAllRestores,

			assertRunErr:     require.Empty,
			wantRestoreCalls: 2,
			wantStatusChecks: 7,
		},
		{
			name:    "member statuses not available after more checks than the restore has attempts",
			servers: inService,
			statuses: func(env *controlLoopEnv, endpoint provisioning.Endpoint, call int) (map[string]string, error) {
				if call < 5 {
					return nil, boom.Error
				}

				return memberStatuses(endpoint, "Online"), nil
			},
			completeRestore: completeAllRestores,

			assertRunErr:     require.Empty,
			wantRestoreCalls: 2,
			wantStatusChecks: 7,
		},
		{
			name: "other member kept evacuated",
			servers: func(t *testing.T) []provisioning.Server {
				t.Helper()

				two := clusterMemberServer(t, "two")
				two.VersionData.InMaintenance = new(api.InMaintenanceEvacuated)
				two.VersionData.Applications[0].InMaintenance = api.InMaintenanceEvacuated

				return []provisioning.Server{clusterMemberServer(t, "one"), two}
			},
			statuses: func(env *controlLoopEnv, endpoint provisioning.Endpoint, call int) (map[string]string, error) {
				return memberStatuses(endpoint, "Evacuated"), nil
			},
			completeRestore: completeAllRestores,

			assertRunErr:     require.Empty,
			wantRestoreCalls: 1,
			wantStatusChecks: 1,
		},
		{
			name:    "other member evacuated outside of Operations Center beyond the limit",
			servers: inService,
			statuses: func(env *controlLoopEnv, endpoint provisioning.Endpoint, call int) (map[string]string, error) {
				env.clock.advance(config.ClusterRollingUpdateMembersOnlineTimeout + time.Minute)

				return memberStatuses(endpoint, "Evacuated"), nil
			},
			completeRestore: completeAllRestores,

			assertRunErr: func(tt require.TestingT, runErr any, msgAndArgs ...any) {
				require.Contains(tt, runErr, `Server "one" does not see all cluster members online`, msgAndArgs...)
				require.Contains(tt, runErr, "two (Evacuated)", msgAndArgs...)
			},
			wantRestoreCalls: 0,
			wantStatusChecks: 1,
		},
		{
			name:    "member offline beyond the limit",
			servers: inService,
			statuses: func(env *controlLoopEnv, endpoint provisioning.Endpoint, call int) (map[string]string, error) {
				env.clock.advance(config.ClusterRollingUpdateMembersOnlineTimeout + time.Minute)

				return memberStatuses(endpoint, "Offline"), nil
			},
			completeRestore: completeAllRestores,

			assertRunErr: func(tt require.TestingT, runErr any, msgAndArgs ...any) {
				require.Contains(tt, runErr, `Server "one" does not see all cluster members online`, msgAndArgs...)
				require.Contains(tt, runErr, "two (Offline)", msgAndArgs...)
			},
			wantRestoreCalls: 0,
			wantStatusChecks: 1,
		},
		{
			name:    "member offline once, after a stalled restore",
			servers: inService,
			statuses: func(env *controlLoopEnv, endpoint provisioning.Endpoint, call int) (map[string]string, error) {
				// The second check is the one of server "two". Server "one" is not
				// checked again, when its stalled restore is retried.
				if call == 1 {
					return memberStatuses(endpoint, "Offline"), nil
				}

				return memberStatuses(endpoint, "Online"), nil
			},
			completeRestore: func(env *controlLoopEnv, world *serverWorld) func(ctx context.Context) {
				return func(ctx context.Context) {
					world.drop()
					env.clock.advance(config.ClusterRollingUpdateRestoreTimeout + time.Minute)
				}
			},

			assertRunErr:     require.Empty,
			wantRestoreCalls: 3,
			wantStatusChecks: 3,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*200)
				defer cancel()

				// Setup
				servers := tc.servers(t)
				world := rebootOnlyWorld(servers...)
				serverClient := rebootOnlyServerClient(world)

				env := setupControlLoopEnv(t, ctx, servers...)

				calls := 0
				env.clusterClient.GetClusterMemberStatusesFunc = func(ctx context.Context, endpoint provisioning.Endpoint) (map[string]string, error) {
					statuses, err := tc.statuses(env, endpoint, calls)
					calls++

					return statuses, err
				}

				clusterSvc, _ := newControlLoopServices(t, env, t.Name(), serverClient, "1")

				err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
				require.NoError(t, err)

				// Run test
				runErr := driveRebootToEnd(t, ctx, clusterSvc, world, tc.completeRestore(env, world))

				// Assert
				tc.assertRunErr(t, runErr, "the run ends once the members are online or the limit is reached")
				require.Len(t, serverClient.RestoreCalls(), tc.wantRestoreCalls, "the restore is only triggered with all members online")
				statusCalls := env.clusterClient.GetClusterMemberStatusesCalls()
				require.Len(t, statusCalls, tc.wantStatusChecks, "only the trigger of the restore waits for the members to be online")
				require.Equal(t, "one", statusCalls[0].Endpoint.GetName(), "the rebooted server is asked for the member statuses")
			})
		})
	}
}

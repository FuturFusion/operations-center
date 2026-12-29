package cluster_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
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

func TestClusterService_ClusterRollingRebootControlLoopCanceledDuringPoll(t *testing.T) {
	tests := []struct {
		name         string
		statusDetail api.ServerStatusDetail

		wantEvacuateCalls int
		wantRebootCalls   int
	}{
		{
			name:         "server evacuating",
			statusDetail: api.ServerStatusDetailReadyEvacuating,

			wantEvacuateCalls: 1,
			wantRebootCalls:   0,
		},
		{
			name:         "server rebooting",
			statusDetail: api.ServerStatusDetailOfflineRebooting,

			wantEvacuateCalls: 1,
			wantRebootCalls:   1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*200)
				defer cancel()

				// Setup
				servers := []provisioning.Server{clusterMemberServer(t, "one"), clusterMemberServer(t, "two")}
				world := rebootOnlyWorld(servers...)
				serverClient := rebootOnlyServerClient(world)

				env := setupControlLoopEnv(t, ctx, servers...)
				clusterSvc, serverSvc := newControlLoopServices(t, env, t.Name(), serverClient, "1")

				err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
				require.NoError(t, err)

				require.Eventually(t, func() bool {
					server, err := serverSvc.GetByName(ctx, "one")
					require.NoError(t, err)

					if server.StatusDetail == tc.statusDetail {
						return true
					}

					world.release(ctx)
					err = clusterSvc.ClusterUpdateControlLoop(ctx, nil)
					require.NoError(t, err)

					return false
				}, time.Minute, time.Millisecond, "server reaches the state")

				ping := serverClient.PingFunc
				cancelRun := sync.OnceValue(func() error {
					return clusterSvc.AbortClusterOperation(ctx, "clusterA")
				})
				serverClient.PingFunc = func(ctx context.Context, endpoint provisioning.Endpoint) error {
					require.NoError(t, cancelRun())

					return ping(ctx, endpoint)
				}

				// Run test
				err = clusterSvc.ClusterUpdateControlLoop(ctx, nil)

				// Assert
				require.NoError(t, err)

				cluster, err := clusterSvc.GetByName(ctx, "clusterA")
				require.NoError(t, err)
				require.Equal(t, api.ClusterUpdateInProgressInactive, cluster.UpdateStatus.InProgressStatus.InProgress, "the run stays canceled")
				require.Empty(t, cluster.UpdateStatus.InProgressStatus.Error)
				require.Len(t, serverClient.EvacuateCalls(), tc.wantEvacuateCalls, "no step is triggered after the cancel")
				require.Len(t, serverClient.RebootCalls(), tc.wantRebootCalls, "no step is triggered after the cancel")

				world.drop()
			})
		})
	}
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

func TestClusterService_ClusterRollingRebootControlLoopFailingRebootTrigger(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*200)
		defer cancel()

		// Setup
		server := clusterMemberServer(t, "one")
		world := rebootOnlyWorld(server)
		serverClient := rebootOnlyServerClient(world)
		reboot := serverClient.RebootFunc
		rebootFuncs := []func(ctx context.Context, server provisioning.Server) error{
			func(ctx context.Context, server provisioning.Server) error { return boom.Error },
			reboot,
		}

		serverClient.RebootFunc = func(ctx context.Context, server provisioning.Server) error {
			next := rebootFuncs[0]
			rebootFuncs = rebootFuncs[1:]

			return next(ctx, server)
		}

		env := setupControlLoopEnv(t, ctx, server)
		clusterSvc, _ := newControlLoopServices(t, env, t.Name(), serverClient, "1")

		err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
		require.NoError(t, err)

		// Run test
		// The failed trigger is not retryable, so the control loop returns it.
		for range 20 {
			_ = clusterSvc.ClusterUpdateControlLoop(ctx, nil)
			world.release(ctx)
			time.Sleep(controlLoopInterval)
		}

		// Assert
		c, err := clusterSvc.GetByName(ctx, "clusterA")
		require.NoError(t, err)
		require.Equal(t, api.ClusterUpdateInProgressInactive, c.UpdateStatus.InProgressStatus.InProgress, "the run completes")
		require.Empty(t, rebootFuncs, "the reboot is triggered again after the failed attempt")
		require.Len(t, serverClient.RestoreCalls(), 1, "the server is restored after the reboot")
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

// memberRestored reports the cluster member "one" back in service, the way Incus does
// with the cluster-member-restored event.
func memberRestored(t *testing.T, ctx context.Context, serverSvc provisioning.ServerService, world *serverWorld) {
	t.Helper()

	memberRestoredByName(t, ctx, serverSvc, world, "one")
}

func memberRestoredByName(t *testing.T, ctx context.Context, serverSvc provisioning.ServerService, world *serverWorld, name string) {
	t.Helper()

	world.set(name, versionDataRebootOnlyRestored, false)

	err := serverSvc.ResyncByName(ctx, "clusterA", domain.LifecycleEvent{
		ResourceType: domain.ResourceTypeServer,
		Operation:    domain.LifecycleOperationRestore,
		Source:       domain.LifecycleSource{Name: name},
	})
	require.NoError(t, err)
}

// evacuatedServers returns the names of the servers, which are evacuated.
func evacuatedServers(t *testing.T, ctx context.Context, serverSvc provisioning.ServerService) []string {
	t.Helper()

	servers, err := serverSvc.GetAllWithFilter(ctx, provisioning.ServerFilter{Cluster: new("clusterA")})
	require.NoError(t, err)

	var evacuated []string
	for _, server := range servers {
		if ptr.From(server.VersionData.InMaintenance) == api.InMaintenanceEvacuated {
			evacuated = append(evacuated, server.Name)
		}
	}

	return evacuated
}

func TestClusterService_ClusterRollingRebootControlLoopRestoreConnectionLost(t *testing.T) {
	connectionLostErr := fmt.Errorf("%w: Lost connection to the event listener", provisioning.ErrOperationOutcomeUnknown)

	tests := []struct {
		name            string
		completeRestore func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, serverSvc provisioning.ServerService, world *serverWorld)
		advance         time.Duration

		wantRestoreCalls int
	}{
		{
			name: "member back in service before the connection is lost",
			completeRestore: func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, serverSvc provisioning.ServerService, world *serverWorld) {
				t.Helper()

				memberRestored(t, ctx, serverSvc, world)
				world.releaseWithErr(ctx, versionDataRebootOnlyRestored, connectionLostErr)
			},
			advance: provisioning.ServerUpdateStepRestore.Timeout() + time.Minute,

			wantRestoreCalls: 1,
		},
		{
			name: "member back in service after the connection is lost",
			completeRestore: func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, serverSvc provisioning.ServerService, world *serverWorld) {
				t.Helper()

				world.releaseWithErr(ctx, versionDataRebootOnlyRestored, connectionLostErr)
				memberRestored(t, ctx, serverSvc, world)
			},
			advance: provisioning.ServerUpdateStepRestore.Timeout() + time.Minute,

			wantRestoreCalls: 1,
		},
		{
			name: "member still evacuated",
			completeRestore: func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, serverSvc provisioning.ServerService, world *serverWorld) {
				t.Helper()

				world.releaseWithErr(ctx, versionDataRebootOnlyEvacuated, connectionLostErr)
			},
			advance: 0,

			wantRestoreCalls: 2,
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

				var statusWithoutOutcome api.ClusterUpdateInProgress

				// Run test
				runErr := driveRebootToEnd(t, ctx, clusterSvc, world, func(ctx context.Context) {
					tc.completeRestore(t, ctx, clusterSvc, serverSvc, world)

					err := clusterSvc.ClusterUpdateControlLoop(ctx, nil)
					require.NoError(t, err)

					c, err := clusterSvc.GetByName(ctx, "clusterA")
					require.NoError(t, err)

					statusWithoutOutcome = c.UpdateStatus.InProgressStatus.InProgress

					env.clock.advance(tc.advance)
				})

				// Assert
				require.Empty(t, runErr, "a lost connection is not a failed restore")
				require.Equal(t, api.ClusterUpdateInProgressRollingReboot, statusWithoutOutcome, "the run does not end without an outcome")
				require.Len(t, serverClient.RestoreCalls(), tc.wantRestoreCalls, "only a member, which is still evacuated, is restored again")
			})
		})
	}
}

func TestClusterService_ClusterRollingRebootControlLoopRestoreOutcomeAfterMissedPoll(t *testing.T) {
	missPoll := func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, world *serverWorld) {
		t.Helper()

		world.set("one", versionDataRebootOnlyRestored, true)

		err := clusterSvc.ClusterUpdateControlLoop(ctx, nil)
		require.NoError(t, err, "the run waits for the restore to settle")
	}

	answerPoll := func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, world *serverWorld) {
		t.Helper()

		world.set("one", versionDataRebootOnlyRestored, false)

		err := clusterSvc.ClusterUpdateControlLoop(ctx, nil)
		require.NoError(t, err, "the run waits for the restore to settle")
	}

	tests := []struct {
		name            string
		completeRestore func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, world *serverWorld, clock *testClock)

		assertRunErr      require.ValueAssertionFunc
		wantEvacuateCalls int
	}{
		{
			name: "failure while the server is unresponsive",
			completeRestore: func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, world *serverWorld, clock *testClock) {
				t.Helper()

				missPoll(t, ctx, clusterSvc, world)
				world.releaseWithErr(ctx, versionDataRebootOnlyRestored, errors.New("Failed to restore instances"))
			},

			assertRunErr: func(tt require.TestingT, runErr any, msgAndArgs ...any) {
				require.Contains(tt, runErr, `Server "one" is back in service, but a restore attempt failed`, msgAndArgs...)
			},
			wantEvacuateCalls: 1,
		},
		{
			name: "failure after the server is back",
			completeRestore: func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, world *serverWorld, clock *testClock) {
				t.Helper()

				missPoll(t, ctx, clusterSvc, world)
				answerPoll(t, ctx, clusterSvc, world)
				world.releaseWithErr(ctx, versionDataRebootOnlyRestored, errors.New("Failed to restore instances"))
			},

			assertRunErr: func(tt require.TestingT, runErr any, msgAndArgs ...any) {
				require.Contains(tt, runErr, `Server "one" is back in service, but a restore attempt failed`, msgAndArgs...)
			},
			wantEvacuateCalls: 1,
		},
		{
			name: "success after the server is back",
			completeRestore: func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, world *serverWorld, clock *testClock) {
				t.Helper()

				missPoll(t, ctx, clusterSvc, world)
				answerPoll(t, ctx, clusterSvc, world)
				world.release(ctx)
			},

			assertRunErr:      require.Empty,
			wantEvacuateCalls: 2,
		},
		{
			name: "success while the server is unresponsive",
			completeRestore: func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, world *serverWorld, clock *testClock) {
				t.Helper()

				missPoll(t, ctx, clusterSvc, world)
				world.release(ctx)
				answerPoll(t, ctx, clusterSvc, world)
			},

			assertRunErr:      require.Empty,
			wantEvacuateCalls: 2,
		},
		{
			name: "missed poll after the success",
			completeRestore: func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, world *serverWorld, clock *testClock) {
				t.Helper()

				world.release(ctx)
				missPoll(t, ctx, clusterSvc, world)
				answerPoll(t, ctx, clusterSvc, world)
			},

			assertRunErr:      require.Empty,
			wantEvacuateCalls: 2,
		},
		{
			name: "success long after the restored event",
			completeRestore: func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, world *serverWorld, clock *testClock) {
				t.Helper()

				clock.advance(10 * time.Minute)
				world.release(ctx)

				for range 2 {
					err := clusterSvc.ClusterUpdateControlLoop(ctx, nil)
					require.NoError(t, err, "the post restore delay starts at the success of the restore")
				}
			},

			assertRunErr:      require.Empty,
			wantEvacuateCalls: 2,
		},
		{
			name: "no outcome within the restore timeout",
			completeRestore: func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, world *serverWorld, clock *testClock) {
				t.Helper()

				missPoll(t, ctx, clusterSvc, world)
				answerPoll(t, ctx, clusterSvc, world)
				world.drop()
				clock.advance(provisioning.ServerUpdateStepRestore.Timeout() + time.Minute)
			},

			assertRunErr:      require.Empty,
			wantEvacuateCalls: 2,
		},
		{
			name: "no outcome within the restore timeout while the server is unresponsive",
			completeRestore: func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, world *serverWorld, clock *testClock) {
				t.Helper()

				missPoll(t, ctx, clusterSvc, world)
				world.drop()
				clock.advance(provisioning.ServerUpdateStepRestore.Timeout() + time.Minute)
				answerPoll(t, ctx, clusterSvc, world)
			},

			assertRunErr:      require.Empty,
			wantEvacuateCalls: 2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*200)
				defer cancel()

				// Setup
				servers := []provisioning.Server{clusterMemberServer(t, "one"), clusterMemberServer(t, "two")}
				world := rebootOnlyWorld(servers...)
				serverClient := rebootOnlyServerClient(world)

				env := setupControlLoopEnv(t, ctx, servers...)
				clusterSvc, serverSvc := newControlLoopServices(t, env, t.Name(), serverClient, "1")

				err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
				require.NoError(t, err)

				evacuateCallsBeforeOutcome := 0

				// Run test
				runErr := driveRebootToEnd(t, ctx, clusterSvc, world, func(ctx context.Context) {
					memberRestored(t, ctx, serverSvc, world)
					tc.completeRestore(t, ctx, clusterSvc, world, env.clock)
					evacuateCallsBeforeOutcome = len(serverClient.EvacuateCalls())
				})

				// Assert
				tc.assertRunErr(t, runErr, "the outcome of the restore decides the run")
				require.Equal(t, 1, evacuateCallsBeforeOutcome, "the next server is not evacuated before the outcome of the restore and the post restore delay")
				require.Len(t, serverClient.EvacuateCalls(), tc.wantEvacuateCalls, "the next server is only evacuated, if the restore has not failed")
			})
		})
	}
}

func TestClusterService_ClusterRollingRebootControlLoopRestoreSucceedsAfterFailure(t *testing.T) {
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
			world.releaseWithErr(ctx, versionDataRebootOnlyEvacuated, errors.New("Failed to restore instances"))

			err := clusterSvc.ClusterUpdateControlLoop(ctx, nil)
			require.NoError(t, err)
			require.Equal(t, 1, world.pendingCount(), "the restore is triggered again")

			memberRestored(t, ctx, serverSvc, world)

			err = clusterSvc.ClusterUpdateControlLoop(ctx, nil)
			require.NoError(t, err, "the earlier failure does not end the run, while the next attempt is running")

			world.release(ctx)
		})

		// Assert
		require.Empty(t, runErr, "the successful attempt decides the run")
		require.Len(t, serverClient.RestoreCalls(), 2, "the failed restore is retried once")
	})
}

func TestClusterService_ClusterRollingRebootControlLoopRestoreOutcomeOfCanceledRun(t *testing.T) {
	tests := []struct {
		name       string
		restoreErr error
	}{
		{
			name:       "late success",
			restoreErr: nil,
		},
		{
			name:       "late failure",
			restoreErr: errors.New("Failed to restore instances"),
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
					memberRestored(t, ctx, serverSvc, world)

					err := clusterSvc.AbortClusterOperation(ctx, "clusterA")
					require.NoError(t, err)

					err = serverSvc.PollServers(ctx, provisioning.ServerFilter{Cluster: new("clusterA")}, true)
					require.NoError(t, err)

					err = clusterSvc.LaunchClusterReboot(ctx, "clusterA")
					require.NoError(t, err)

					world.releaseWithErr(ctx, versionDataRebootOnlyRestored, tc.restoreErr)
				})

				// Assert
				require.Empty(t, runErr, "the outcome of the canceled run does not affect the next run")
				require.Len(t, serverClient.RebootCalls(), 2, "the next run reboots the server")
				require.Len(t, serverClient.RestoreCalls(), 2, "the next run restores the server")
			})
		})
	}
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
				memberRestored(t, ctx, serverSvc, world)
			},
		},
		{
			name: "restored event before the failure",
			completeRestore: func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, serverSvc provisioning.ServerService, world *serverWorld, clock *testClock) {
				t.Helper()

				memberRestored(t, ctx, serverSvc, world)
				world.releaseWithErr(ctx, versionDataRebootOnlyRestored, restoreErr)
			},
		},
		{
			name: "failure long after the restored event",
			completeRestore: func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, serverSvc provisioning.ServerService, world *serverWorld, clock *testClock) {
				t.Helper()

				memberRestored(t, ctx, serverSvc, world)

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
				require.Contains(t, runErr, `Server "one" is back in service, but a restore attempt failed`, "the failed restore ends the run")
				require.Contains(t, runErr, "Target cluster member is unavailable", "the run reports the error of Incus")
				require.Contains(t, runErr, `Check that all instances are back on server "one", cancel the operation and start it again.`, "the error tells how to continue")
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
			name:    "other member in service at the last poll, but evacuated beyond the limit",
			servers: inService,
			statuses: func(env *controlLoopEnv, endpoint provisioning.Endpoint, call int) (map[string]string, error) {
				env.clock.advance(config.ClusterRollingUpdateMembersOnlineTimeout + time.Minute)

				return memberStatuses(endpoint, "Evacuated"), nil
			},
			completeRestore: completeAllRestores,

			assertRunErr: func(tt require.TestingT, runErr any, msgAndArgs ...any) {
				require.Contains(tt, runErr, `Server "one" is not ready for the restore`, msgAndArgs...)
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
				require.Contains(tt, runErr, `Server "one" is not ready for the restore`, msgAndArgs...)
				require.Contains(tt, runErr, "two (Offline)", msgAndArgs...)
			},
			wantRestoreCalls: 0,
			wantStatusChecks: 1,
		},
		{
			name:    "member statuses not available for a retryable reason beyond the limit",
			servers: inService,
			statuses: func(env *controlLoopEnv, endpoint provisioning.Endpoint, call int) (map[string]string, error) {
				env.clock.advance(config.ClusterRollingUpdateMembersOnlineTimeout + time.Minute)

				return nil, domain.NewRetryableErr(errors.New("Daemon is starting up"))
			},
			completeRestore: completeAllRestores,

			assertRunErr: func(tt require.TestingT, runErr any, msgAndArgs ...any) {
				require.Contains(tt, runErr, `Server "one" is not ready for the restore`, msgAndArgs...)
				require.Contains(tt, runErr, "Daemon is starting up", msgAndArgs...)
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

func TestClusterService_ClusterRollingRebootControlLoopRelaunchAfterFailure(t *testing.T) {
	poll := func(t *testing.T, ctx context.Context, serverSvc provisioning.ServerService) {
		t.Helper()

		err := serverSvc.PollServers(ctx, provisioning.ServerFilter{Cluster: new("clusterA")}, true)
		require.NoError(t, err)
	}

	tests := []struct {
		name         string
		failedServer string
		betweenRuns  func(t *testing.T, ctx context.Context, serverSvc provisioning.ServerService, world *serverWorld)

		wantRestored  []string
		wantEvacuated []string
	}{
		{
			name:         "first server left evacuated",
			failedServer: "one",
			betweenRuns: func(t *testing.T, ctx context.Context, serverSvc provisioning.ServerService, world *serverWorld) {
				t.Helper()
			},

			wantRestored:  []string{"one", "two"},
			wantEvacuated: nil,
		},
		{
			name:         "second server left evacuated",
			failedServer: "two",
			betweenRuns: func(t *testing.T, ctx context.Context, serverSvc provisioning.ServerService, world *serverWorld) {
				t.Helper()
			},

			wantRestored:  []string{"two", "one"},
			wantEvacuated: nil,
		},
		{
			name:         "server restored and evacuated by the user, seen by polls",
			failedServer: "one",
			betweenRuns: func(t *testing.T, ctx context.Context, serverSvc provisioning.ServerService, world *serverWorld) {
				t.Helper()

				world.set("one", versionDataRebootOnlyRestored, false)
				poll(t, ctx, serverSvc)
				world.set("one", versionDataRebootOnlyEvacuated, false)
				poll(t, ctx, serverSvc)
			},

			wantRestored:  []string{"two"},
			wantEvacuated: []string{"one"},
		},
		{
			name:         "server restored and evacuated by the user, seen by the restored event",
			failedServer: "one",
			betweenRuns: func(t *testing.T, ctx context.Context, serverSvc provisioning.ServerService, world *serverWorld) {
				t.Helper()

				memberRestored(t, ctx, serverSvc, world)
				world.set("one", versionDataRebootOnlyEvacuated, false)
			},

			wantRestored:  []string{"two"},
			wantEvacuated: []string{"one"},
		},
		{
			name:         "server evacuated by the user with Operations Center",
			failedServer: "one",
			betweenRuns: func(t *testing.T, ctx context.Context, serverSvc provisioning.ServerService, world *serverWorld) {
				t.Helper()

				err := serverSvc.EvacuateSystemByName(ctx, "one", false, false)
				require.NoError(t, err)

				world.release(ctx)
				poll(t, ctx, serverSvc)
				poll(t, ctx, serverSvc)
			},

			wantRestored:  []string{"two"},
			wantEvacuated: []string{"one"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*400)
				defer cancel()

				// Setup
				servers := []provisioning.Server{clusterMemberServer(t, "one"), clusterMemberServer(t, "two")}
				world := rebootOnlyWorld(servers...)
				serverClient := rebootOnlyServerClient(world)

				env := setupControlLoopEnv(t, ctx, servers...)
				membersOnline := env.clusterClient.GetClusterMemberStatusesFunc
				env.clusterClient.GetClusterMemberStatusesFunc = func(ctx context.Context, endpoint provisioning.Endpoint) (map[string]string, error) {
					if endpoint.GetName() != tc.failedServer {
						return membersOnline(ctx, endpoint)
					}

					env.clock.advance(config.ClusterRollingUpdateMembersOnlineTimeout + time.Minute)

					return nil, boom.Error
				}

				clusterSvc, serverSvc := newControlLoopServices(t, env, t.Name(), serverClient, "1")

				err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
				require.NoError(t, err)

				firstRunErr := driveRebootToEnd(t, ctx, clusterSvc, world, nil)
				require.Contains(t, firstRunErr, "is not ready for the restore")

				err = clusterSvc.AbortClusterOperation(ctx, "clusterA")
				require.NoError(t, err)

				tc.betweenRuns(t, ctx, serverSvc, world)

				env.clusterClient.GetClusterMemberStatusesFunc = membersOnline
				restoredBefore := len(serverClient.RestoreCalls())

				// Run test
				err = clusterSvc.LaunchClusterReboot(ctx, "clusterA")
				require.NoError(t, err)

				runErr := driveRebootToEnd(t, ctx, clusterSvc, world, func(ctx context.Context) {
					memberRestoredByName(t, ctx, serverSvc, world, tc.wantRestored[0])

					err := clusterSvc.ClusterUpdateControlLoop(ctx, nil)
					require.NoError(t, err, "the restored event does not change the order of the servers")

					world.release(ctx)
				})

				// Assert
				require.Empty(t, runErr, "the relaunched run completes")

				restoreCalls := serverClient.RestoreCalls()[restoredBefore:]
				restored := make([]string, 0, len(restoreCalls))
				for _, call := range restoreCalls {
					restored = append(restored, call.Server.Name)
				}

				require.Equal(t, tc.wantRestored, restored, "the server left evacuated by the earlier run is restored first")

				require.Equal(t, tc.wantEvacuated, evacuatedServers(t, ctx, serverSvc), "only a server evacuated by the user stays evacuated")
			})
		})
	}
}

func TestClusterService_ClusterRollingRebootControlLoopServerRestoredByUserBeforeItsTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*200)
		defer cancel()

		// Setup
		two := clusterMemberServer(t, "two")
		two.VersionData.InMaintenance = new(api.InMaintenanceEvacuated)
		two.VersionData.Applications[0].InMaintenance = api.InMaintenanceEvacuated

		servers := []provisioning.Server{clusterMemberServer(t, "one"), two}
		world := rebootOnlyWorld(servers...)
		serverClient := rebootOnlyServerClient(world)

		env := setupControlLoopEnv(t, ctx, servers...)
		clusterSvc, serverSvc := newControlLoopServices(t, env, t.Name(), serverClient, "1")

		err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
		require.NoError(t, err)

		// Run test
		runErr := driveRebootToEnd(t, ctx, clusterSvc, world, func(ctx context.Context) {
			memberRestoredByName(t, ctx, serverSvc, world, "two")
			world.release(ctx)
		})

		// Assert
		require.Empty(t, runErr, "the run completes")
		require.Len(t, serverClient.RestoreCalls(), 2, "the run restores every server it has evacuated")
		require.Empty(t, evacuatedServers(t, ctx, serverSvc), "a server, which the user has put back into service, does not stay evacuated")
	})
}

func TestClusterService_ClusterRollingRebootControlLoopServerEvacuatedByUserAfterFailedEvacuation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*400)
		defer cancel()

		// Setup
		server := clusterMemberServer(t, "one")
		world := rebootOnlyWorld(server)
		serverClient := rebootOnlyServerClient(world)
		serverClient.EvacuateFunc = func(ctx context.Context, server provisioning.Server, callback func(ctx context.Context, err error)) error {
			return domain.NewRetryableErr(boom.Error)
		}

		env := setupControlLoopEnv(t, ctx, server)
		clusterSvc, serverSvc := newControlLoopServices(t, env, t.Name(), serverClient, "1")

		poll := func() {
			err := serverSvc.PollServers(ctx, provisioning.ServerFilter{Cluster: new("clusterA")}, true)
			require.NoError(t, err)
		}

		err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
		require.NoError(t, err)

		firstRunErr := driveRebootToEnd(t, ctx, clusterSvc, world, nil)
		require.Contains(t, firstRunErr, boom.Error.Error())

		// The user evacuates the server, before the failed run is canceled.
		poll()
		world.set("one", versionDataRebootOnlyEvacuated, false)
		poll()

		err = clusterSvc.AbortClusterOperation(ctx, "clusterA")
		require.NoError(t, err)

		// Run test
		err = clusterSvc.LaunchClusterReboot(ctx, "clusterA")
		require.NoError(t, err)

		runErr := driveRebootToEnd(t, ctx, clusterSvc, world, nil)

		// Assert
		require.Empty(t, runErr, "the relaunched run completes")
		require.Empty(t, serverClient.RestoreCalls(), "the run does not restore a server evacuated by the user")
		require.Equal(t, []string{"one"}, evacuatedServers(t, ctx, serverSvc), "a server evacuated by the user stays evacuated")
	})
}

func TestClusterService_ClusterRollingRebootControlLoopServerEvacuatedByUserAfterCanceledEvacuation(t *testing.T) {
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

		err = clusterSvc.ClusterUpdateControlLoop(ctx, nil)
		require.NoError(t, err)
		require.Len(t, serverClient.EvacuateCalls(), 1, "the run evacuates the server")

		err = clusterSvc.AbortClusterOperation(ctx, "clusterA")
		require.NoError(t, err)

		world.releaseFailure(ctx, versionDataRebootOnlyRestored, boom.Error)

		// The user evacuates the server in Incus, before a poll reports it in service.
		world.set("one", versionDataRebootOnlyEvacuated, false)
		err = serverSvc.ResyncByName(ctx, "clusterA", domain.LifecycleEvent{
			ResourceType: domain.ResourceTypeServer,
			Operation:    domain.LifecycleOperationEvacuate,
			Source:       domain.LifecycleSource{Name: "one"},
		})
		require.NoError(t, err)

		// Run test
		err = clusterSvc.LaunchClusterReboot(ctx, "clusterA")
		require.NoError(t, err)

		runErr := driveRebootToEnd(t, ctx, clusterSvc, world, nil)

		// Assert
		require.Empty(t, runErr, "the relaunched run completes")
		require.Empty(t, serverClient.RestoreCalls(), "the run does not restore a server evacuated by the user")
		require.Equal(t, []string{"one"}, evacuatedServers(t, ctx, serverSvc), "a server evacuated by the user stays evacuated")
	})
}

func TestClusterService_ClusterRollingRebootControlLoopEvacuatedDuringPoll(t *testing.T) {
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

		err = clusterSvc.ClusterUpdateControlLoop(ctx, nil)
		require.NoError(t, err)
		require.Len(t, serverClient.EvacuateCalls(), 1)

		// The poll asks for the server type after it has fetched the version data.
		world.set("one", versionDataRebootOnlyRestored, false)
		serverClient.GetServerTypeFunc = func(ctx context.Context, endpoint provisioning.Endpoint) (api.ServerType, error) {
			env.clock.advance(time.Second)
			world.release(ctx)

			err := serverSvc.ResyncByName(ctx, "clusterA", domain.LifecycleEvent{
				ResourceType: domain.ResourceTypeServer,
				Operation:    domain.LifecycleOperationEvacuate,
				Source:       domain.LifecycleSource{Name: "one"},
			})
			require.NoError(t, err)

			return api.ServerTypeIncus, nil
		}

		// Run test
		err = serverSvc.PollServers(ctx, provisioning.ServerFilter{Cluster: new("clusterA")}, true)

		// Assert
		require.NoError(t, err)

		stored, err := env.serverDB.GetByName(ctx, "one")
		require.NoError(t, err)
		require.True(t, stored.StatusInternal.Update.WasEvacuatedByRun(), "version data from before the evacuation does not put the server back into service")
	})
}

func TestClusterService_ClusterRollingRebootControlLoopRelaunchedDuringPoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*200)
		defer cancel()

		// Setup
		server := clusterMemberServer(t, "one")
		world := rebootOnlyWorld(server)
		serverClient := rebootOnlyServerClient(world)

		env := setupControlLoopEnv(t, ctx, server)
		clusterSvc, _ := newControlLoopServices(t, env, t.Name(), serverClient, "1")

		err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
		require.NoError(t, err)

		ping := serverClient.PingFunc
		serverClient.PingFunc = func(ctx context.Context, endpoint provisioning.Endpoint) error {
			// The launch polls the server as well.
			serverClient.PingFunc = ping

			err := clusterSvc.AbortClusterOperation(ctx, "clusterA")
			require.NoError(t, err)

			env.clock.advance(time.Second)

			err = clusterSvc.LaunchClusterReboot(ctx, "clusterA")
			require.NoError(t, err)

			return ping(ctx, endpoint)
		}

		// Run test
		err = clusterSvc.ClusterUpdateControlLoop(ctx, nil)

		// Assert
		require.NoError(t, err)
		require.Empty(t, serverClient.EvacuateCalls(), "the canceled run does not act for the new run")

		runErr := driveRebootToEnd(t, ctx, clusterSvc, world, nil)
		require.Empty(t, runErr, "the new run completes")
		require.Len(t, serverClient.EvacuateCalls(), 1)
	})
}

func TestClusterService_ClusterRollingRebootControlLoopCanceledDuringMemberChecks(t *testing.T) {
	abort := func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, env *controlLoopEnv) {
		t.Helper()

		err := clusterSvc.AbortClusterOperation(ctx, "clusterA")
		require.NoError(t, err)

		env.clock.advance(time.Second)
	}

	tests := []struct {
		name         string
		duringChecks func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, env *controlLoopEnv)

		wantInProgress api.ClusterUpdateInProgress
	}{
		{
			name:         "canceled",
			duringChecks: abort,

			wantInProgress: api.ClusterUpdateInProgressInactive,
		},
		{
			name: "canceled and started again",
			duringChecks: func(t *testing.T, ctx context.Context, clusterSvc provisioning.ClusterService, env *controlLoopEnv) {
				t.Helper()

				abort(t, ctx, clusterSvc, env)

				err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
				require.NoError(t, err)
			},

			wantInProgress: api.ClusterUpdateInProgressRollingReboot,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*200)
				defer cancel()

				// Setup
				servers := []provisioning.Server{clusterMemberServer(t, "one"), clusterMemberServer(t, "two")}
				world := rebootOnlyWorld(servers...)
				serverClient := rebootOnlyServerClient(world)

				env := setupControlLoopEnv(t, ctx, servers...)
				clusterSvc, _ := newControlLoopServices(t, env, t.Name(), serverClient, "1")

				checked := false
				env.clusterClient.CheckClusterMemberReachableFunc = func(ctx context.Context, endpoint provisioning.Endpoint, memberName string) error {
					checked = true
					tc.duringChecks(t, ctx, clusterSvc, env)

					return nil
				}

				err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
				require.NoError(t, err)

				// Run test
				for range 100 {
					if checked {
						break
					}

					err = clusterSvc.ClusterUpdateControlLoop(ctx, nil)
					require.NoError(t, err)

					world.release(ctx)
				}

				// Assert
				require.True(t, checked, "the run reaches the member checks")
				require.Empty(t, serverClient.RestoreCalls(), "the canceled run does not restore the server")

				cluster, err := clusterSvc.GetByName(ctx, "clusterA")
				require.NoError(t, err)
				require.Equal(t, tc.wantInProgress, cluster.UpdateStatus.InProgressStatus.InProgress)
				require.Empty(t, cluster.UpdateStatus.InProgressStatus.Error)
			})
		})
	}
}

func TestClusterService_ClusterRollingRebootControlLoopRebootOutcome(t *testing.T) {
	tests := []struct {
		name   string
		reboot func(world *serverWorld, clock *testClock, server provisioning.Server) error

		assertRunErr     require.ValueAssertionFunc
		wantRestoreCalls int
	}{
		{
			name: "response lost",
			reboot: func(world *serverWorld, clock *testClock, server provisioning.Server) error {
				world.set(server.Name, versionDataRebootOnlyEvacuated, true)
				world.deferTransition(serverWorldTransition{
					server:      server.Name,
					versionData: versionDataRebootOnlyEvacuated,
				})

				return domain.NewRetryableErr(fmt.Errorf("%w: EOF", provisioning.ErrOperationOutcomeUnknown))
			},

			assertRunErr:     require.Empty,
			wantRestoreCalls: 1,
		},
		{
			name: "server does not come back",
			reboot: func(world *serverWorld, clock *testClock, server provisioning.Server) error {
				world.set(server.Name, versionDataRebootOnlyEvacuated, true)
				clock.advance(config.ClusterRollingUpdateRebootTimeout)

				return nil
			},

			assertRunErr: func(tt require.TestingT, runErr any, msgAndArgs ...any) {
				require.Contains(tt, runErr, `Server "one" did not complete reboot within 15m0s`, msgAndArgs...)
			},
			wantRestoreCalls: 0,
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
				env := setupControlLoopEnv(t, ctx, server)

				serverClient := rebootOnlyServerClient(world)
				serverClient.RebootFunc = func(ctx context.Context, server provisioning.Server) error {
					return tc.reboot(world, env.clock, server)
				}

				clusterSvc, _ := newControlLoopServices(t, env, t.Name(), serverClient, "1")

				err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
				require.NoError(t, err)

				// Run test
				runErr := driveRebootToEnd(t, ctx, clusterSvc, world, nil)

				// Assert
				tc.assertRunErr(t, runErr, "the wait for the server decides the run")
				require.Len(t, serverClient.RebootCalls(), 1, "the server is rebooted once")
				require.Len(t, serverClient.RestoreCalls(), tc.wantRestoreCalls)
			})
		})
	}
}

func TestClusterService_ClusterRollingRebootControlLoopHoldsForServer(t *testing.T) {
	tests := []struct {
		name         string
		server       string
		status       api.ServerStatus
		statusDetail api.ServerStatusDetail
		advance      time.Duration

		assertRunErr      require.ValueAssertionFunc
		wantEvacuateCalls int
	}{
		{
			name:         "next server pending",
			server:       "one",
			status:       api.ServerStatusPending,
			statusDetail: api.ServerStatusDetailPendingReconfiguring,
			advance:      0,

			assertRunErr:      require.Empty,
			wantEvacuateCalls: 2,
		},
		{
			name:         "waiting server pending",
			server:       "two",
			status:       api.ServerStatusPending,
			statusDetail: api.ServerStatusDetailPendingReconfiguring,
			advance:      0,

			assertRunErr:      require.Empty,
			wantEvacuateCalls: 2,
		},
		{
			name:         "next server rebooted by the user",
			server:       "one",
			status:       api.ServerStatusOffline,
			statusDetail: api.ServerStatusDetailOfflineRebooting,
			advance:      0,

			assertRunErr:      require.Empty,
			wantEvacuateCalls: 2,
		},
		{
			name:         "waiting server rebooted by the user",
			server:       "two",
			status:       api.ServerStatusOffline,
			statusDetail: api.ServerStatusDetailOfflineRebooting,
			advance:      0,

			assertRunErr:      require.Empty,
			wantEvacuateCalls: 2,
		},
		{
			name:         "waiting server pending beyond the limit",
			server:       "two",
			status:       api.ServerStatusPending,
			statusDetail: api.ServerStatusDetailPendingReconfiguring,
			advance:      config.ClusterRollingUpdateServerStateTimeout + time.Minute,

			assertRunErr: func(tt require.TestingT, runErr any, msgAndArgs ...any) {
				require.Contains(tt, runErr, `server "two" did not become ready within 15m0s, status "pending, re-configuring"`, msgAndArgs...)
			},
			wantEvacuateCalls: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*200)
				defer cancel()

				// Setup
				servers := []provisioning.Server{clusterMemberServer(t, "one"), clusterMemberServer(t, "two")}
				world := rebootOnlyWorld(servers...)
				serverClient := rebootOnlyServerClient(world)

				env := setupControlLoopEnv(t, ctx, servers...)
				clusterSvc, _ := newControlLoopServices(t, env, t.Name(), serverClient, "1")

				err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
				require.NoError(t, err)

				server, err := env.serverDB.GetByName(ctx, tc.server)
				require.NoError(t, err)

				server.Status = tc.status
				server.StatusDetail = tc.statusDetail
				server.LastStatusUpdated = env.clock.Now()
				err = env.serverDB.Update(ctx, *server)
				require.NoError(t, err)

				world.set(tc.server, versionDataRebootOnlyRestored, true)

				// Run test
				holdErr := clusterSvc.ClusterUpdateControlLoop(ctx, nil)
				evacuateCallsOnHold := len(serverClient.EvacuateCalls())

				env.clock.advance(tc.advance)
				_ = clusterSvc.ClusterUpdateControlLoop(ctx, nil)
				world.set(tc.server, versionDataRebootOnlyRestored, false)

				runErr := driveRebootToEnd(t, ctx, clusterSvc, world, nil)

				// Assert
				require.NoError(t, holdErr, "the run waits for the server")
				require.Zero(t, evacuateCallsOnHold, "no server is evacuated during the wait")
				tc.assertRunErr(t, runErr, "the run only fails beyond the limit")
				require.Len(t, serverClient.EvacuateCalls(), tc.wantEvacuateCalls)
			})
		})
	}
}

func TestClusterService_ClusterRollingRebootControlLoopServerEvacuatedByUserAfterCancelDuringPostRestoreDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*400)
		defer cancel()

		// Setup
		server := clusterMemberServer(t, "one")
		world := rebootOnlyWorld(server)
		serverClient := rebootOnlyServerClient(world)

		env := setupControlLoopEnv(t, ctx, server)
		clusterSvc, serverSvc := newControlLoopServices(t, env, t.Name(), serverClient, "1")

		poll := func() {
			err := serverSvc.PollServers(ctx, provisioning.ServerFilter{Cluster: new("clusterA")}, true)
			require.NoError(t, err)
		}

		err := clusterSvc.LaunchClusterReboot(ctx, "clusterA")
		require.NoError(t, err)

		// The first run ends, when the restore has succeeded and the delay runs.
		_ = driveRebootToEnd(t, ctx, clusterSvc, world, func(ctx context.Context) {
			world.release(ctx)
			poll()

			err := clusterSvc.AbortClusterOperation(ctx, "clusterA")
			require.NoError(t, err)
		})

		poll()
		world.set("one", versionDataRebootOnlyEvacuated, false)
		poll()

		// Run test
		err = clusterSvc.LaunchClusterReboot(ctx, "clusterA")
		require.NoError(t, err)

		runErr := driveRebootToEnd(t, ctx, clusterSvc, world, nil)

		// Assert
		require.Empty(t, runErr, "the relaunched run completes")
		require.Len(t, serverClient.RestoreCalls(), 1, "only the first run restores the server")
		require.Equal(t, []string{"one"}, evacuatedServers(t, ctx, serverSvc), "a server evacuated by the user stays evacuated")
	})
}

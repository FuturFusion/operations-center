package cluster_test

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"os"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	incustls "github.com/lxc/incus/v7/shared/tls"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/lifecycle"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	adapterMock "github.com/FuturFusion/operations-center/internal/provisioning/adapter/mock"
	provisioningCluster "github.com/FuturFusion/operations-center/internal/provisioning/cluster"
	serviceMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/sqlite"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/sqlite/entities"
	provisioningServer "github.com/FuturFusion/operations-center/internal/provisioning/server"
	"github.com/FuturFusion/operations-center/internal/sql/cowsql/cowsqltest"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/ptr"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
	"github.com/FuturFusion/operations-center/internal/util/testing/queue"
	"github.com/FuturFusion/operations-center/internal/util/testing/uuidgen"
	"github.com/FuturFusion/operations-center/internal/warning"
	"github.com/FuturFusion/operations-center/shared/api"
)

const (
	asyncActionsDelay   = 100 * time.Millisecond
	controlLoopInterval = 10 * time.Millisecond
)

func TestClusterService_ClusterUpdateControlLoopSingleNodeCluster(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		drainDelayedLifecycleSignals(t)

		// Test data
		certPEM, _, err := incustls.GenerateMemCert(false, false)
		require.NoError(t, err)

		fingerprint, err := incustls.CertFingerprintStr(string(certPEM))
		require.NoError(t, err)

		clusterA := provisioning.Cluster{
			Name:          "clusterA",
			ConnectionURL: "https://cluster-one/",
			Certificate:   new(string(certPEM)),
			Fingerprint:   fingerprint,
			Status:        api.ClusterStatusReady,
			ServerNames:   []string{"serverA"},
			Channel:       "stable",
			Config: api.ClusterConfig{
				RollingRestart: api.ClusterConfigRollingRestart{
					PostRestoreDelay: (2 * controlLoopInterval).String(),
				},
			},
		}

		serverA := provisioning.Server{
			Name:          "one",
			Cluster:       new("clusterA"),
			Type:          api.ServerTypeIncus,
			ConnectionURL: "https://one/",
			Certificate:   new(string(certPEM)),
			Fingerprint:   fingerprint,
			HardwareData:  api.HardwareData{},
			VersionData: api.ServerVersionData{
				OS: api.OSVersionData{
					Name:        "incusos",
					Version:     "1",
					VersionNext: "1",
					NeedsReboot: true,
				},
				Applications: []api.ApplicationVersionData{
					{
						Name:          "incus",
						Version:       "1",
						InMaintenance: api.NotInMaintenance,
					},
				},
				NeedsUpdate:   new(true),
				InMaintenance: new(api.NotInMaintenance),
				UpdateChannel: "stable",
			},
			Status:       api.ServerStatusReady,
			StatusDetail: api.ServerStatusDetailNone,
			Channel:      "stable",
		}

		world := newServerWorld(map[string]api.ServerVersionData{
			"one": {
				OS: api.OSVersionData{
					Name:        "incusos",
					Version:     "1",
					VersionNext: "1",
					NeedsReboot: false,
				},
				Applications: []api.ApplicationVersionData{
					{
						Name:          "incus",
						Version:       "1",
						InMaintenance: api.NotInMaintenance,
					},
				},
				UpdateChannel: "stable",
			},
		})

		// Setup
		ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*50)
		defer cancel()

		logBuf := &log.SyncBuffer{}
		var logSink io.Writer = logBuf
		if testing.Verbose() {
			logSink = io.MultiWriter(os.Stdout, logBuf)
		}

		err = logger.InitLogger(logSink, "", false, true, true)
		require.NoError(t, err)

		db, err := cowsqltest.Open(t)
		require.NoError(t, err)

		t.Cleanup(func() {
			err := db.Close()
			require.NoError(t, err)
		})

		tx := transaction.Enable(db)
		entities.PreparedStmts, err = entities.PrepareStmts(tx.(transaction.Preparer), false)
		require.NoError(t, err)

		clusterDB := sqlite.NewCluster(tx)
		serverDB := sqlite.NewServer(tx)

		_, err = clusterDB.Create(ctx, clusterA)
		require.NoError(t, err)
		_, err = serverDB.Create(ctx, serverA)
		require.NoError(t, err)

		channelSvc := &serviceMock.ChannelServiceMock{
			GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Channel, error) {
				return &provisioning.Channel{}, nil
			},
		}

		updateSvc := &serviceMock.UpdateServiceMock{
			GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
				return provisioning.Updates{
					{
						ID:      2,
						UUID:    uuidgen.FromPattern(t, "2"),
						Version: "2",
						Files: provisioning.UpdateFiles{
							{
								Filename: "x86_64/IncusOS_20260610.img.gz",
							},
							{
								Filename: "x86_64/incus.raw.gz",
							},
						},
					},
				}, nil
			},
		}

		serverClient := rollingUpdateServerClient(world)

		serverSvc := provisioningServer.New(
			serverDB, serverClient, nil, nil, nil, channelSvc, updateSvc, tls.Certificate{},
			provisioningServer.WithRebootStatusUpdateGracePeriod(0),
		)

		clusterSvc := provisioningCluster.New(
			clusterDB, nil, membersOnlineClusterClient("one"), serverSvc, nil, nil, nil, nil,
			provisioningCluster.WithPendingUpdateRecheckInterval(controlLoopInterval),
			provisioningCluster.WithWarningEmitter(provisioning.LogWarningService{}),
		)

		serverSvc.SetClusterService(clusterSvc)

		// Trigger ClusterUpdateControlLoop also from server lifecycle events.
		lifecycle.ServerLifecycleSignal.AddListenerWithErr(func(ctx context.Context, slm lifecycle.ServerLifecycleMessage) error {
			err := clusterSvc.ClusterUpdateControlLoop(ctx, slm.Cluster)
			if err != nil {
				slog.ErrorContext(ctx, "Failed to handle server lifecycle event", logger.Err(err), slog.String("server", slm.Server), slog.String("cluster", ptr.From(slm.Cluster)), slog.String("update_state", slm.ServerUpdateState.String()))
			}

			return err
		}, "ClusterUpdateCycleSingleNodeCluster")
		t.Cleanup(func() {
			lifecycle.ServerLifecycleSignal.RemoveListener("ClusterUpdateCycleSingleNodeCluster")
		})

		// Run test
		err = clusterSvc.LaunchClusterUpdate(ctx, "clusterA", api.ClusterUpdatePost{Reboot: true})
		require.NoError(t, err)

		var observed []string

		success := false
		for range 100 {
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

			err = clusterSvc.ClusterUpdateControlLoop(ctx, nil)
			if !domain.IsRetryableError(err) {
				require.NoError(t, err)
			}

			if pending > 0 {
				world.release(ctx)
			}

			time.Sleep(controlLoopInterval)
		}

		require.True(t, success)

		requireProgressOnlyMovesForward(t, observed)

		require.Equal(t, []string{
			`[1/9] update pending server "one"`,
			`[2/9] updating server "one"`,
			`[3/9] evacuation pending server "one"`,
			`[4/9] evacuating server "one"`,
			`[5/9] in maintenance, reboot pending server "one"`,
			`[6/9] in maintenance, rebooting server "one"`,
			`[7/9] in maintenance, restore pending server "one"`,
			`[8/9] restoring server "one"`,
			`[9/9] post restore server "one"`,
		}, clusterUpdateStatesFromLog(t, logBuf.String()))
	})
}

func TestClusterService_ClusterUpdateControlLoopMultiNodeCluster(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		drainDelayedLifecycleSignals(t)

		// Test data
		certPEMA, _, err := incustls.GenerateMemCert(false, false)
		require.NoError(t, err)

		certPEMB, _, err := incustls.GenerateMemCert(false, false)
		require.NoError(t, err)

		certPEMC, _, err := incustls.GenerateMemCert(false, false)
		require.NoError(t, err)

		fingerprintA, err := incustls.CertFingerprintStr(string(certPEMA))
		require.NoError(t, err)

		fingerprintB, err := incustls.CertFingerprintStr(string(certPEMB))
		require.NoError(t, err)

		fingerprintC, err := incustls.CertFingerprintStr(string(certPEMC))
		require.NoError(t, err)

		clusterA := provisioning.Cluster{
			Name:          "clusterA",
			ConnectionURL: "https://cluster-one/",
			Certificate:   new(string(certPEMA)),
			Fingerprint:   fingerprintA,
			Status:        api.ClusterStatusReady,
			ServerNames:   []string{"serverA", "serverB", "serverC"},
			Channel:       "stable",
			Config: api.ClusterConfig{
				RollingRestart: api.ClusterConfigRollingRestart{
					PostRestoreDelay: (2 * controlLoopInterval).String(),
				},
			},
		}

		serverA := provisioning.Server{
			Name:          "serverA",
			Cluster:       new("clusterA"),
			Type:          api.ServerTypeIncus,
			ConnectionURL: "https://serverA/",
			Certificate:   new(string(certPEMA)),
			Fingerprint:   fingerprintA,
			HardwareData:  api.HardwareData{},
			VersionData: api.ServerVersionData{
				OS: api.OSVersionData{
					Name:        "incusos",
					Version:     "1",
					VersionNext: "1",
					NeedsReboot: true,
				},
				Applications: []api.ApplicationVersionData{
					{
						Name:          "incus",
						Version:       "1",
						InMaintenance: api.NotInMaintenance,
					},
				},
				NeedsUpdate:   new(true),
				InMaintenance: new(api.NotInMaintenance),
				UpdateChannel: "stable",
			},
			Status:       api.ServerStatusReady,
			StatusDetail: api.ServerStatusDetailNone,
			Channel:      "stable",
		}

		serverB := provisioning.Server{
			Name:          "serverB",
			Cluster:       new("clusterA"),
			Type:          api.ServerTypeIncus,
			ConnectionURL: "https://serverB/",
			Certificate:   new(string(certPEMB)),
			Fingerprint:   fingerprintB,
			HardwareData:  api.HardwareData{},
			VersionData: api.ServerVersionData{
				OS: api.OSVersionData{
					Name:        "incusos",
					Version:     "1",
					VersionNext: "1",
					NeedsReboot: true,
				},
				Applications: []api.ApplicationVersionData{
					{
						Name:          "incus",
						Version:       "1",
						InMaintenance: api.NotInMaintenance,
					},
				},
				NeedsUpdate:   new(true),
				InMaintenance: new(api.NotInMaintenance),
				UpdateChannel: "stable",
			},
			Status:       api.ServerStatusReady,
			StatusDetail: api.ServerStatusDetailNone,
			Channel:      "stable",
		}

		serverC := provisioning.Server{
			Name:          "serverC",
			Cluster:       new("clusterA"),
			Type:          api.ServerTypeIncus,
			ConnectionURL: "https://serverC/",
			Certificate:   new(string(certPEMC)),
			Fingerprint:   fingerprintC,
			HardwareData:  api.HardwareData{},
			VersionData: api.ServerVersionData{
				OS: api.OSVersionData{
					Name:        "incusos",
					Version:     "1",
					VersionNext: "1",
					NeedsReboot: true,
				},
				Applications: []api.ApplicationVersionData{
					{
						Name:          "incus",
						Version:       "1",
						InMaintenance: api.NotInMaintenance,
					},
				},
				NeedsUpdate:   new(true),
				InMaintenance: new(api.NotInMaintenance),
				UpdateChannel: "stable",
			},
			Status:       api.ServerStatusReady,
			StatusDetail: api.ServerStatusDetailNone,
			Channel:      "stable",
		}

		world := newServerWorld(map[string]api.ServerVersionData{
			"serverA": versionDataInitial,
			"serverB": versionDataInitial,
			"serverC": versionDataInitial,
		})

		// Setup
		ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*75)
		defer cancel()

		logBuf := &log.SyncBuffer{}
		var logSink io.Writer = logBuf
		if testing.Verbose() {
			logSink = io.MultiWriter(os.Stdout, logBuf)
		}

		err = logger.InitLogger(logSink, "", false, true, true)
		require.NoError(t, err)

		db, err := cowsqltest.Open(t)
		require.NoError(t, err)

		t.Cleanup(func() {
			err := db.Close()
			require.NoError(t, err)
		})

		tx := transaction.Enable(db)
		entities.PreparedStmts, err = entities.PrepareStmts(tx.(transaction.Preparer), false)
		require.NoError(t, err)

		clusterDB := sqlite.NewCluster(tx)
		serverDB := sqlite.NewServer(tx)

		_, err = clusterDB.Create(ctx, clusterA)
		require.NoError(t, err)
		_, err = serverDB.Create(ctx, serverA)
		require.NoError(t, err)
		_, err = serverDB.Create(ctx, serverB)
		require.NoError(t, err)
		_, err = serverDB.Create(ctx, serverC)
		require.NoError(t, err)

		channelSvc := &serviceMock.ChannelServiceMock{
			GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Channel, error) {
				return &provisioning.Channel{}, nil
			},
		}

		updateSvc := &serviceMock.UpdateServiceMock{
			GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
				return provisioning.Updates{
					{
						ID:      2,
						UUID:    uuidgen.FromPattern(t, "2"),
						Version: "2",
						Files: provisioning.UpdateFiles{
							{
								Filename: "x86_64/IncusOS_20260610.img.gz",
							},
							{
								Filename: "x86_64/incus.raw.gz",
							},
						},
					},
				}, nil
			},
		}

		serverClient := rollingUpdateServerClient(world)

		serverSvc := provisioningServer.New(
			serverDB, serverClient, nil, nil, nil, channelSvc, updateSvc, tls.Certificate{},
			provisioningServer.WithRebootStatusUpdateGracePeriod(0),
		)

		clusterSvc := provisioningCluster.New(
			clusterDB, nil, membersOnlineClusterClient("serverA", "serverB", "serverC"), serverSvc, nil, nil, nil, nil,
			provisioningCluster.WithPendingUpdateRecheckInterval(controlLoopInterval),
		)

		serverSvc.SetClusterService(clusterSvc)

		// Trigger ClusterUpdateControlLoop also from server lifecycle events.
		lifecycle.ServerLifecycleSignal.AddListenerWithErr(func(ctx context.Context, slm lifecycle.ServerLifecycleMessage) error {
			err := clusterSvc.ClusterUpdateControlLoop(ctx, slm.Cluster)
			if err != nil {
				slog.ErrorContext(ctx, "Failed to handle server lifecycle event", logger.Err(err), slog.String("server", slm.Server), slog.String("cluster", ptr.From(slm.Cluster)), slog.String("update_state", slm.ServerUpdateState.String()))
			}

			return err
		}, "ClusterUpdateCycleMultiNodeCluster")
		t.Cleanup(func() {
			lifecycle.ServerLifecycleSignal.RemoveListener("ClusterUpdateCycleMultiNodeCluster")
		})

		// Run test
		err = clusterSvc.LaunchClusterUpdate(ctx, "clusterA", api.ClusterUpdatePost{Reboot: true})
		require.NoError(t, err)

		var observed []string

		success := false
		for range 200 {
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

			err = clusterSvc.ClusterUpdateControlLoop(ctx, nil)
			if !domain.IsRetryableError(err) {
				require.NoError(t, err)
			}

			if pending > 0 {
				world.release(ctx)
			}

			time.Sleep(controlLoopInterval)
		}

		require.True(t, success)

		requireProgressOnlyMovesForward(t, observed)

		require.Equal(t, []string{
			`[ 1/27] update pending server "serverA"`,
			`[ 2/27] updating server "serverA"`,
			`[ 3/27] update pending server "serverB"`,
			`[ 4/27] updating server "serverB"`,
			`[ 5/27] update pending server "serverC"`,
			`[ 6/27] updating server "serverC"`,
			`[ 7/27] evacuation pending server "serverA"`,
			`[ 8/27] evacuating server "serverA"`,
			`[ 9/27] in maintenance, reboot pending server "serverA"`,
			`[10/27] in maintenance, rebooting server "serverA"`,
			`[11/27] in maintenance, restore pending server "serverA"`,
			`[12/27] restoring server "serverA"`,
			`[13/27] post restore server "serverA"`,
			`[14/27] evacuation pending server "serverB"`,
			`[15/27] evacuating server "serverB"`,
			`[16/27] in maintenance, reboot pending server "serverB"`,
			`[17/27] in maintenance, rebooting server "serverB"`,
			`[18/27] in maintenance, restore pending server "serverB"`,
			`[19/27] restoring server "serverB"`,
			`[20/27] post restore server "serverB"`,
			`[21/27] evacuation pending server "serverC"`,
			`[22/27] evacuating server "serverC"`,
			`[23/27] in maintenance, reboot pending server "serverC"`,
			`[24/27] in maintenance, rebooting server "serverC"`,
			`[25/27] in maintenance, restore pending server "serverC"`,
			`[26/27] restoring server "serverC"`,
			`[27/27] post restore server "serverC"`,
		}, clusterUpdateStatesFromLog(t, logBuf.String()))
	})
}

func TestClusterService_ClusterUpdateControlLoop(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                           string
		repoGetAll                     []queue.Item[provisioning.Clusters]
		repoGetByNameErrs              queue.Errs
		repoUpdateErr                  error
		serverSvcPollServersErr        error
		serverSvcGetAllWithFilter      []queue.Item[provisioning.Servers]
		serverSvcUpdateByNameErrs      queue.Errs
		serverSvcRebootSystemByNameErr error
		serverSvcKeepEvacuatedErr      error

		assertLog log.MatcherFunc
		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success - no clusters with in progress update",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{},
			},

			assertLog: log.NotContains("Rolling update of cluster failed"),
			assertErr: require.NoError,
		},
		{
			name: "success - executeRollingRestartNextStep - 1st and 3rd server manually evacuated before",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:          "server1",
							ConnectionURL: "https://server1:8443",
							Cluster:       new("cluster"),
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							StatusInternal: provisioning.ServerStatusInternal{
								Update: &provisioning.ServerUpdate{KeepEvacuated: true},
							},
							VersionData: api.ServerVersionData{
								NeedsUpdate:   new(false),
								NeedsReboot:   new(false),
								InMaintenance: new(api.InMaintenanceEvacuated),
								Applications: []api.ApplicationVersionData{
									{
										Name: "incus",
									},
								},
							},
						},
						{
							Name:          "server2",
							ConnectionURL: "https://server1:8443",
							Cluster:       new("cluster"),
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							StatusInternal: provisioning.ServerStatusInternal{
								Update: &provisioning.ServerUpdate{RebootPending: true},
							},
							VersionData: api.ServerVersionData{
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.InMaintenanceEvacuated),
								Applications: []api.ApplicationVersionData{
									{
										Name: "incus",
									},
								},
							},
						},
						{
							Name:          "server3",
							ConnectionURL: "https://server2:8443",
							Cluster:       new("cluster"),
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							StatusInternal: provisioning.ServerStatusInternal{
								Update: &provisioning.ServerUpdate{KeepEvacuated: true, RebootPending: true},
							},
							VersionData: api.ServerVersionData{
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.InMaintenanceEvacuated),
								Applications: []api.ApplicationVersionData{
									{
										Name: "incus",
									},
								},
							},
						},
					},
				},
			},

			assertLog: log.NotContains("Rolling update of cluster failed"),
			assertErr: require.NoError,
		},
		{
			name: "error - GetAllWithFilter",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Err: boom.Error,
				},
			},

			assertLog: log.NotContains("Rolling update of cluster failed"),
			assertErr: boom.ErrorIs,
		},
		{
			name: "error - cluster has in progress error",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
									Error:      "error",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
			},

			assertLog: log.Match(`DBG .* Cluster rolling update control loop in progress status error cluster=one err=error`),
			assertErr: require.NoError,
		},
		{
			name: "error - serverSvc.PollServers",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
			},
			serverSvcPollServersErr: boom.Error,

			assertLog: log.NotContains("Rolling update of cluster failed"),
			assertErr: boom.ErrorIs,
		},
		{
			name: "error - serverSvc.GetAllWithFilter",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Err: boom.Error,
				},
			},

			assertLog: log.NotContains("Rolling update of cluster failed"),
			assertErr: boom.ErrorIs,
		},
		{
			name: "error - cluster without servers",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{},
			},

			assertLog: log.NotContains("Rolling update of cluster failed"),
			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrNotFound)
			},
		},
		{
			name: "error - repo.GetByName after the poll",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressApplyUpdate,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:   "server",
							Status: api.ServerStatusReady,
						},
					},
				},
			},
			repoGetByNameErrs: queue.Errs{
				boom.Error,
			},

			assertLog: log.NotContains("Rolling update of cluster failed"),
			assertErr: boom.ErrorIs,
		},
		{
			name: "error - executeRollingRestartNextStep - server in undefined state",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:          "server",
							ConnectionURL: "https://server:8443",
							Status:        api.ServerStatusUnknown, // server state undefined
						},
					},
				},
			},

			assertLog: log.Match(`ERR .* Rolling update of cluster failed cluster=one`),
			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrTerminal)
				require.ErrorContains(tt, err, `The rolling update cannot continue, server "server" did not become ready within 15m0s, status "unknown"`)
			},
		},

		{
			name: "error - executeRollingUpdate - serverSvc.UpdateSystemByName",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:   "server",
							Status: api.ServerStatusReady,
							VersionData: api.ServerVersionData{
								NeedsUpdate: new(true),
							},
						},
					},
				},
			},
			serverSvcUpdateByNameErrs: queue.Errs{
				boom.Error,
			},

			assertLog: log.NotContains("Rolling update of cluster failed"),
			assertErr: boom.ErrorIs,
		},
		{
			name: "error - executeRollingUpdate - serverSvc.KeepEvacuatedByCluster",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:   "server",
							Status: api.ServerStatusReady,
						},
					},
				},
			},
			serverSvcKeepEvacuatedErr: boom.Error,

			assertLog: log.NotContains("Rolling update of cluster failed"),
			assertErr: boom.ErrorIs,
		},
		{
			name: "error - executeRollingUpdate - repo.GetByName",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:   "server",
							Status: api.ServerStatusReady,
						},
					},
				},
			},
			repoGetByNameErrs: queue.Errs{
				nil, // after the poll
				boom.Error,
			},

			assertLog: log.NotContains("Rolling update of cluster failed"),
			assertErr: boom.ErrorIs,
		},
		{
			name: "error - executeRollingUpdate - repo.Update",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:   "server",
							Status: api.ServerStatusReady,
						},
					},
				},
			},
			repoUpdateErr: boom.Error,

			assertLog: log.NotContains("Rolling update of cluster failed"),
			assertErr: boom.ErrorIs,
		},

		{
			name: "error - executeRollingRestartNextStep - server in updating state",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "server",
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailReadyUpdatingOS,
						},
					},
				},
			},

			assertLog: log.Match(`ERR .* Rolling update of cluster failed cluster=one`),
			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrTerminal)
				require.ErrorContains(tt, err, `The rolling reboot is blocked, server "server" is updating while a cluster wide reboot cycle is ongoing`)
			},
		},
		{
			name: "error - executeRollingRestartNextStep - server rebooting beyond the limit",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:          "server",
							ConnectionURL: "https://server:8443",
							Status:        api.ServerStatusOffline,
							StatusDetail:  api.ServerStatusDetailOfflineRebooting,
							VersionData:   api.ServerVersionData{},
						},
					},
				},
			},

			assertLog: log.Match(`ERR .* Rolling update of cluster failed cluster=one`),
			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrTerminal)
				require.ErrorContains(tt, err, `The rolling update cannot continue, server "server" did not become ready within 15m0s, status "offline, rebooting"`)
			},
		},
		{
			name: "error - executeRollingRestartNextStep - server update state not supported",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:          "server",
							ConnectionURL: "https://server:8443",
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								NeedsReboot: new(true),
							},
						},
					},
				},
			},

			assertLog: log.Match(`ERR .* Rolling update of cluster failed cluster=one`),
			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrTerminal)
				require.ErrorContains(tt, err, `The rolling update cannot continue, state "reboot pending" of server "server" is not supported`)
			},
		},
		{
			name: "error - executeRollingRestartNextStep - 2nd server undefined state",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "server",
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								NeedsUpdate:   new(false),
								NeedsReboot:   new(false),
								InMaintenance: new(api.InMaintenanceEvacuated),
							},
						},
						{
							Name:          "server",
							ConnectionURL: "https://server:8443",
							Status:        api.ServerStatusUnknown, // server state undefined
						},
					},
				},
			},

			assertLog: log.Match(`ERR .* Rolling update of cluster failed cluster=one`),
			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrTerminal)
				require.ErrorContains(tt, err, `The rolling update cannot continue, server "server" did not become ready within 15m0s, status "unknown"`)
			},
		},
		{
			name: "error - executeRollingRestartNextStep - 2nd server updating",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "server1",
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								NeedsUpdate:   new(false),
								NeedsReboot:   new(false),
								InMaintenance: new(api.InMaintenanceEvacuated),
							},
						},
						{
							Name:         "server2",
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailReadyUpdatingOS,
						},
					},
				},
			},

			assertLog: log.Match(`ERR .* Rolling update of cluster failed cluster=one`),
			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrTerminal)
				require.ErrorContains(tt, err, `The rolling reboot is blocked, server "server2" is updating while a cluster wide reboot cycle is ongoing`)
			},
		},
		{
			name: "error - executeRollingRestartNextStep - 2nd server evacuated",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "server1",
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								NeedsUpdate:   new(false),
								NeedsReboot:   new(false),
								InMaintenance: new(api.InMaintenanceEvacuated),
							},
						},
						{
							Name:          "server2",
							ConnectionURL: "https://server2:8443",
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								NeedsUpdate:   new(false),
								NeedsReboot:   new(false),
								InMaintenance: new(api.InMaintenanceEvacuated),
								Applications: []api.ApplicationVersionData{
									{
										Name: "incus",
									},
								},
							},
						},
					},
				},
			},

			assertLog: log.Match(`ERR .* Rolling update of cluster failed cluster=one`),
			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrTerminal)
				require.ErrorContains(tt, err, `The rolling update is blocked, server "server2" is being updated out of turn, state in maintenance, restore pending`)
			},
		},
		{
			name: "error - executeRollingRestartNextStep - nextAction - retryable",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:          "server",
							Cluster:       new("cluster"),
							ConnectionURL: "https://server:8443",
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.InMaintenanceEvacuated),
								Applications: []api.ApplicationVersionData{
									{
										Name: "incus",
									},
								},
							},
						},
					},
				},
			},
			serverSvcRebootSystemByNameErr: domain.NewRetryableErr(boom.Error),

			assertLog: log.NotContains("Rolling update of cluster failed"),
			assertErr: require.NoError,
		},
		{
			name: "error - executeRollingRestartNextStep - nextAction - terminal error",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:          "server",
							Cluster:       new("cluster"),
							ConnectionURL: "https://server:8443",
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.InMaintenanceEvacuated),
								Applications: []api.ApplicationVersionData{
									{
										Name: "incus",
									},
								},
							},
						},
					},
				},
			},
			serverSvcRebootSystemByNameErr: errors.Join(boom.Error, domain.ErrTerminal),

			assertLog: log.Match(`ERR .* Rolling update of cluster failed cluster=one`),
			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrTerminal)
				boom.ErrorIs(tt, err)
			},
		},
		{
			name: "error - executeRollingRestartNextStep - nextAction - terminal error - failed update",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:          "server",
							Cluster:       new("cluster"),
							ConnectionURL: "https://server:8443",
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.InMaintenanceEvacuated),
								Applications: []api.ApplicationVersionData{
									{
										Name: "incus",
									},
								},
							},
						},
					},
				},
			},
			serverSvcRebootSystemByNameErr: domain.ErrTerminal,
			repoUpdateErr:                  boom.Error,

			assertLog: log.Match(`ERR .* Rolling update of cluster failed cluster=one`),
			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrTerminal)
				boom.ErrorIs(tt, err)
			},
		},
		{
			name: "error - executeRollingRestartNextStep - nextAction",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:          "server",
							Cluster:       new("cluster"),
							ConnectionURL: "https://server:8443",
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.InMaintenanceEvacuated),
								Applications: []api.ApplicationVersionData{
									{
										Name: "incus",
									},
								},
							},
						},
					},
				},
			},
			serverSvcRebootSystemByNameErr: boom.Error,

			assertLog: log.NotContains("Rolling update of cluster failed"),
			assertErr: boom.ErrorIs,
		},
		{
			name: "error - executeRollingRestartNextStep - update done - repo.GetByName",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:          "server",
							Cluster:       new("cluster"),
							ConnectionURL: "https://server:8443",
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData:   api.ServerVersionData{},
						},
					},
				},
			},
			repoGetByNameErrs: queue.Errs{
				nil, // after the poll
				boom.Error,
			},

			assertLog: log.NotContains("Rolling update of cluster failed"),
			assertErr: boom.ErrorIs,
		},
		{
			name: "error - executeRollingRestartNextStep - update done - repo.Update",
			repoGetAll: []queue.Item[provisioning.Clusters]{
				{
					Value: provisioning.Clusters{
						{
							Name: "one",
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{
									InProgress: api.ClusterUpdateInProgressRollingRestart,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// cluster GetAllWithFilter
				{},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:          "server",
							Cluster:       new("cluster"),
							ConnectionURL: "https://server:8443",
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData:   api.ServerVersionData{},
						},
					},
				},
			},
			repoUpdateErr: boom.Error,

			assertLog: log.NotContains("Rolling update of cluster failed"),
			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			var clusters provisioning.Clusters
			repo := &mock.ClusterRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Clusters, error) {
					var err error
					clusters, err = queue.Pop(t, &tc.repoGetAll)

					return clusters, err
				},
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					cluster := clusters[0]

					return &cluster, tc.repoGetByNameErrs.PopOrNil(t)
				},
				UpdateFunc: func(ctx context.Context, cluster provisioning.Cluster) error {
					return tc.repoUpdateErr
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return tc.serverSvcPollServersErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return queue.Pop(t, &tc.serverSvcGetAllWithFilter)
				},
				UpdateSystemByNameFunc: func(ctx context.Context, name string, updateRequest api.ServerUpdatePost, force bool) error {
					return tc.serverSvcUpdateByNameErrs.Pop(t)
				},
				RebootSystemByNameFunc: func(ctx context.Context, name string, force bool) error {
					return tc.serverSvcRebootSystemByNameErr
				},
				RestoreSystemByNameFunc: func(ctx context.Context, name string, clusterUpdate bool, force bool, restoreModeSkip bool) error {
					return nil
				},
				KeepEvacuatedByClusterFunc: func(ctx context.Context, clusterName string) error {
					return tc.serverSvcKeepEvacuatedErr
				},
				EndUpdateRunByClusterFunc: func(ctx context.Context, clusterName string) error {
					return nil
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, nil, serverSvc, nil, nil, nil, nil)

			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, true)

			// Run test
			err := clusterSvc.ClusterUpdateControlLoop(ctx, nil)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
			require.Empty(t, tc.repoGetAll)
			require.Empty(t, tc.repoGetByNameErrs)
			require.Empty(t, tc.serverSvcGetAllWithFilter)
			require.Empty(t, tc.serverSvcUpdateByNameErrs)
		})
	}
}

func TestClusterService_ClusterUpdateControlLoop_warnings(t *testing.T) {
	t.Parallel()

	fixedDate := time.Date(2025, 3, 12, 10, 57, 43, 0, time.UTC)

	serverWith := func(needsReboot bool, inMaintenance api.InMaintenanceState) provisioning.Server {
		return provisioning.Server{
			Name:          "server",
			ConnectionURL: "https://server:8443",
			Cluster:       new("one"),
			Status:        api.ServerStatusReady,
			StatusDetail:  api.ServerStatusDetailNone,
			StatusInternal: provisioning.ServerStatusInternal{
				Update: &provisioning.ServerUpdate{RebootPending: needsReboot},
			},
			VersionData: api.ServerVersionData{
				NeedsUpdate:   new(false),
				NeedsReboot:   new(needsReboot),
				InMaintenance: new(inMaintenance),
				Applications:  []api.ApplicationVersionData{{Name: "incus"}},
			},
		}
	}

	needsUpdate := serverWith(false, api.NotInMaintenance)
	needsUpdate.VersionData.NeedsUpdate = new(true)

	updateStalled := serverWith(false, api.NotInMaintenance)
	updateStalled.StatusDetail = api.ServerStatusDetailReadyUpdatingOS

	pending := serverWith(true, api.InMaintenanceEvacuated)
	pending.Status = api.ServerStatusPending
	pending.LastStatusUpdated = fixedDate

	pollServers := api.WarningScope{Scope: "poll_servers", EntityType: "cluster", Entity: "one"}
	rollingUpdate := api.WarningScope{Scope: "rolling_update", EntityType: "cluster", Entity: "one"}

	tests := []struct {
		name             string
		inProgress       api.ClusterUpdateInProgress
		server           provisioning.Server
		pollServersErr   error
		rebootByNameErr  error
		updateByNameErr  error
		wantErr          require.ErrorAssertionFunc
		wantEmitted      []api.WarningScope
		wantMessages     []string
		wantRemovedStale []api.WarningScope
		wantStatus       []api.ClusterUpdateInProgressStatus
	}{
		{
			name:             "refresh of the servers failed",
			inProgress:       api.ClusterUpdateInProgressRollingRestart,
			server:           serverWith(true, api.InMaintenanceEvacuated),
			pollServersErr:   boom.Error,
			rebootByNameErr:  nil,
			updateByNameErr:  nil,
			wantErr:          boom.ErrorIs,
			wantEmitted:      []api.WarningScope{pollServers},
			wantMessages:     []string{"Rolling cluster update blocked, failed to refresh server state information: boom!"},
			wantRemovedStale: nil,
			wantStatus:       nil,
		},
		{
			name:             "refresh of the servers failed, retryable",
			inProgress:       api.ClusterUpdateInProgressRollingRestart,
			server:           serverWith(true, api.InMaintenanceEvacuated),
			pollServersErr:   domain.NewRetryableErr(boom.Error),
			rebootByNameErr:  nil,
			updateByNameErr:  nil,
			wantErr:          require.NoError,
			wantEmitted:      nil,
			wantMessages:     nil,
			wantRemovedStale: []api.WarningScope{rollingUpdate},
			wantStatus:       nil,
		},
		{
			name:             "next action failed",
			inProgress:       api.ClusterUpdateInProgressRollingRestart,
			server:           serverWith(true, api.InMaintenanceEvacuated),
			pollServersErr:   nil,
			rebootByNameErr:  domain.NewRetryableErr(boom.Error),
			updateByNameErr:  nil,
			wantErr:          require.NoError,
			wantEmitted:      []api.WarningScope{rollingUpdate},
			wantMessages:     []string{`Rolling cluster update next action [5/9] in maintenance, reboot pending server "server": boom!`},
			wantRemovedStale: []api.WarningScope{pollServers},
			wantStatus:       nil,
		},
		{
			name:             "run waits for a pending server",
			inProgress:       api.ClusterUpdateInProgressRollingRestart,
			server:           pending,
			pollServersErr:   nil,
			rebootByNameErr:  nil,
			updateByNameErr:  nil,
			wantErr:          require.NoError,
			wantEmitted:      []api.WarningScope{rollingUpdate},
			wantMessages:     []string{`Rolling cluster update next action [1/9] undefined server "server": The rolling update waits for server "server", status "pending"`},
			wantRemovedStale: []api.WarningScope{pollServers},
			wantStatus:       nil,
		},
		{
			name:             "next action succeeded",
			inProgress:       api.ClusterUpdateInProgressRollingRestart,
			server:           serverWith(true, api.InMaintenanceEvacuated),
			pollServersErr:   nil,
			rebootByNameErr:  nil,
			updateByNameErr:  nil,
			wantErr:          require.NoError,
			wantEmitted:      nil,
			wantMessages:     nil,
			wantRemovedStale: []api.WarningScope{pollServers, rollingUpdate},
			wantStatus:       nil,
		},
		{
			name:             "update done",
			inProgress:       api.ClusterUpdateInProgressRollingRestart,
			server:           serverWith(false, api.NotInMaintenance),
			pollServersErr:   nil,
			rebootByNameErr:  nil,
			updateByNameErr:  nil,
			wantErr:          require.NoError,
			wantEmitted:      nil,
			wantMessages:     nil,
			wantRemovedStale: []api.WarningScope{pollServers, rollingUpdate},
			wantStatus:       []api.ClusterUpdateInProgressStatus{{LastUpdated: fixedDate}},
		},
		{
			name:             "server update failed, retryable",
			inProgress:       api.ClusterUpdateInProgressApplyUpdate,
			server:           needsUpdate,
			pollServersErr:   nil,
			rebootByNameErr:  nil,
			updateByNameErr:  domain.NewRetryableErr(boom.Error),
			wantErr:          require.NoError,
			wantEmitted:      []api.WarningScope{rollingUpdate},
			wantMessages:     []string{`Rolling cluster update next action [1/2] update pending server "server": boom!`},
			wantRemovedStale: []api.WarningScope{pollServers},
			wantStatus:       nil,
		},
		{
			name:             "server update failed, terminal",
			inProgress:       api.ClusterUpdateInProgressApplyUpdate,
			server:           needsUpdate,
			pollServersErr:   nil,
			rebootByNameErr:  nil,
			updateByNameErr:  domain.NewErrorf(domain.ErrTerminal, "", "No attempts left"),
			wantErr:          errassert.TerminalError,
			wantEmitted:      nil,
			wantMessages:     nil,
			wantRemovedStale: []api.WarningScope{pollServers},
			wantStatus:       []api.ClusterUpdateInProgressStatus{{InProgress: api.ClusterUpdateInProgressError, Error: "No attempts left", LastUpdated: fixedDate}},
		},
		{
			name:             "server update did not complete in time",
			inProgress:       api.ClusterUpdateInProgressApplyUpdate,
			server:           updateStalled,
			pollServersErr:   nil,
			rebootByNameErr:  nil,
			updateByNameErr:  nil,
			wantErr:          errassert.TerminalError,
			wantEmitted:      nil,
			wantMessages:     nil,
			wantRemovedStale: []api.WarningScope{pollServers},
			wantStatus:       []api.ClusterUpdateInProgressStatus{{InProgress: api.ClusterUpdateInProgressError, Error: `Server "server" did not complete update within ` + provisioning.ServerUpdateStepUpdate.Timeout().String() + `. Resolve the reported problem on server "server", cancel the operation and start it again.`, LastUpdated: fixedDate}},
		},
		{
			name:             "server update triggered",
			inProgress:       api.ClusterUpdateInProgressApplyUpdate,
			server:           needsUpdate,
			pollServersErr:   nil,
			rebootByNameErr:  nil,
			updateByNameErr:  nil,
			wantErr:          require.NoError,
			wantEmitted:      nil,
			wantMessages:     nil,
			wantRemovedStale: []api.WarningScope{pollServers, rollingUpdate},
			wantStatus:       nil,
		},
		{
			name:             "all servers updated",
			inProgress:       api.ClusterUpdateInProgressApplyUpdate,
			server:           serverWith(false, api.NotInMaintenance),
			pollServersErr:   nil,
			rebootByNameErr:  nil,
			updateByNameErr:  nil,
			wantErr:          require.NoError,
			wantEmitted:      nil,
			wantMessages:     nil,
			wantRemovedStale: []api.WarningScope{pollServers, rollingUpdate},
			wantStatus:       []api.ClusterUpdateInProgressStatus{{LastUpdated: fixedDate}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			cluster := provisioning.Cluster{
				Name: "one",
				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: tc.inProgress,
					},
				},
			}

			var updatedStatus []api.ClusterUpdateInProgressStatus
			repo := &mock.ClusterRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Clusters, error) {
					return provisioning.Clusters{cluster}, nil
				},
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return &cluster, nil
				},
				UpdateFunc: func(ctx context.Context, cluster provisioning.Cluster) error {
					status := cluster.UpdateStatus.InProgressStatus
					status.StatusDescription = nil // Derived from the state of the servers.
					updatedStatus = append(updatedStatus, status)
					return nil
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return tc.pollServersErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return provisioning.Servers{tc.server}, nil
				},
				RebootSystemByNameFunc: func(ctx context.Context, name string, force bool) error {
					return tc.rebootByNameErr
				},
				UpdateSystemByNameFunc: func(ctx context.Context, name string, updateRequest api.ServerUpdatePost, force bool) error {
					return tc.updateByNameErr
				},
				EndUpdateRunByClusterFunc: func(ctx context.Context, clusterName string) error {
					return nil
				},
			}

			var emitted []api.WarningScope
			var messages []string
			var removedStale []api.WarningScope
			warningSvc := &adapterMock.WarningServicePortMock{
				EmitFunc: func(ctx context.Context, w warning.Warning) {
					emitted = append(emitted, api.WarningScope{Scope: w.Scope, EntityType: w.EntityType, Entity: w.Entity})
					messages = append(messages, w.Messages...)
				},
				RemoveStaleFunc: func(ctx context.Context, scope api.WarningScope, newWarnings warning.Warnings) {
					removedStale = append(removedStale, scope)
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, nil, serverSvc, nil, nil, nil, nil, provisioningCluster.WithWarningEmitter(warningSvc), provisioningCluster.WithNow(func() time.Time { return fixedDate }))

			// Run test
			err := clusterSvc.ClusterUpdateControlLoop(t.Context(), nil)

			// Assert
			tc.wantErr(t, err)
			require.Equal(t, tc.wantEmitted, emitted)
			require.Equal(t, tc.wantMessages, messages, "the message names the progress of the update")
			require.Equal(t, tc.wantRemovedStale, removedStale)
			require.Equal(t, tc.wantStatus, updatedStatus, "only a terminal error or the end of the phase changes the status")
		})
	}
}

func TestClusterService_ClusterUpdateControlLoopCanceledDuringFailingStep(t *testing.T) {
	// Setup
	cluster := provisioning.Cluster{
		Name: "one",
		UpdateStatus: api.ClusterUpdateStatus{
			InProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressApplyUpdate,
			},
		},
	}

	repo := &mock.ClusterRepoMock{
		GetAllFunc: func(ctx context.Context) (provisioning.Clusters, error) {
			return provisioning.Clusters{cluster}, nil
		},
		GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
			current := cluster

			return &current, nil
		},
		UpdateFunc: func(ctx context.Context, updated provisioning.Cluster) error {
			cluster = updated

			return nil
		},
	}

	serverSvc := &serviceMock.ServerServiceMock{
		PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
			return nil
		},
		GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
			return provisioning.Servers{
				{
					Name:        "server",
					Status:      api.ServerStatusReady,
					VersionData: api.ServerVersionData{NeedsUpdate: new(true)},
				},
			}, nil
		},
		UpdateSystemByNameFunc: func(ctx context.Context, name string, updateRequest api.ServerUpdatePost, force bool) error {
			// The user cancels the run, while the step fails.
			cluster.UpdateStatus.InProgressStatus = api.ClusterUpdateInProgressStatus{}

			return domain.NewErrorf(domain.ErrTerminal, "", "Out of attempts")
		},
	}

	clusterSvc := provisioningCluster.New(repo, nil, nil, serverSvc, nil, nil, nil, nil)

	logBuf := &log.SyncBuffer{}
	ctx := logger.ContextWithTestLogger(t, logBuf, false, true)

	// Run test
	err := clusterSvc.ClusterUpdateControlLoop(ctx, nil)

	// Assert
	require.NoError(t, err)
	require.Len(t, serverSvc.UpdateSystemByNameCalls(), 1)
	require.Empty(t, repo.UpdateCalls(), "the error of a canceled run is not recorded")
	log.NotContains("Rolling update of cluster failed")(t, logBuf)
}

func TestClusterService_ClusterUpdateControlLoopApplicationsOnlyAcrossRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*100)
		defer cancel()

		server := clusterMemberServer(t, "one")

		// The OS is named after its update file, so it is reported as outdated as well.
		versionDataOutdated := versionData("1", "1", false, "1", api.NotInMaintenance)
		versionDataOutdated.OS.Name = "IncusOS"
		versionDataApplicationUpdated := versionData("1", "1", false, "2", api.NotInMaintenance)
		versionDataApplicationUpdated.OS.Name = "IncusOS"

		world := newServerWorld(map[string]api.ServerVersionData{
			"one": versionDataOutdated,
		})

		serverClient := rollingUpdateServerClient(world)
		serverClient.UpdateApplicationFunc = func(ctx context.Context, server provisioning.Server, application string) error {
			world.deferTransition(serverWorldTransition{
				server:      server.Name,
				versionData: versionDataApplicationUpdated,
			})

			return nil
		}

		env := setupControlLoopEnv(t, ctx, server)
		clusterSvc, _ := newControlLoopServices(t, env, t.Name(), serverClient, "2")

		err := clusterSvc.LaunchClusterUpdate(ctx, "clusterA", api.ClusterUpdatePost{Applications: []string{"incus"}})
		require.NoError(t, err)

		restarted := false

		success := driveRollingUpdate(t, ctx, clusterSvc, world, func(i int) bool {
			if restarted || world.pendingCount() == 0 {
				return false
			}

			// The scope of the run has to survive the restart, it is only kept in the database.
			clusterSvc, _ = newControlLoopServices(t, env, t.Name()+"Restarted", serverClient, "2")
			restarted = true

			return false
		})

		require.True(t, restarted, "the application update was never triggered")
		require.True(t, success, "the rolling update did not complete")

		require.Empty(t, serverClient.UpdateOSCalls())
		require.Len(t, serverClient.UpdateApplicationCalls(), 1)

		cluster, err := clusterSvc.GetByName(ctx, "clusterA")
		require.NoError(t, err)
		require.Empty(t, cluster.UpdateStatus.InProgressStatus.Applications)
		require.Contains(t, cluster.UpdateStatus.NeedsUpdate, "one")
	})
}

func TestClusterService_ClusterUpdateControlLoopServerEvacuatedByUserInUpdatePhase(t *testing.T) {
	tests := []struct {
		name string

		// versionDataAfterUpdate is what the servers report after their update.
		versionDataAfterUpdate map[string]api.ServerVersionData

		wantRestored  []string
		wantEvacuated []string
	}{
		{
			name: "first server",
			versionDataAfterUpdate: map[string]api.ServerVersionData{
				"one": versionDataEvacuated,
				"two": versionDataUpdated,
			},

			wantRestored:  []string{"two"},
			wantEvacuated: []string{"one"},
		},
		{
			name: "second server",
			versionDataAfterUpdate: map[string]api.ServerVersionData{
				"one": versionDataUpdated,
				"two": versionDataEvacuated,
			},

			wantRestored:  []string{"one"},
			wantEvacuated: []string{"two"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*200)
				defer cancel()

				// Setup
				world := newServerWorld(map[string]api.ServerVersionData{
					"one": versionDataInitial,
					"two": versionDataInitial,
				})

				serverClient := rollingUpdateServerClient(world)
				serverClient.UpdateOSFunc = func(ctx context.Context, server provisioning.Server, osOnly bool) error {
					world.deferTransition(serverWorldTransition{
						server:      server.Name,
						versionData: tc.versionDataAfterUpdate[server.Name],
					})

					return nil
				}

				env := setupControlLoopEnv(t, ctx, clusterMemberServer(t, "one"), clusterMemberServer(t, "two"))
				clusterSvc, serverSvc := newControlLoopServices(t, env, t.Name(), serverClient, "2")

				err := clusterSvc.LaunchClusterUpdate(ctx, "clusterA", api.ClusterUpdatePost{Reboot: true})
				require.NoError(t, err)

				// Run test
				runErr := driveRebootToEnd(t, ctx, clusterSvc, world, nil)

				// Assert
				restored := make([]string, 0, len(serverClient.RestoreCalls()))
				for _, call := range serverClient.RestoreCalls() {
					restored = append(restored, call.Server.Name)
				}

				require.Empty(t, runErr, "the run completes")
				require.Len(t, serverClient.RebootCalls(), 2, "a server evacuated by the user is rebooted as well")
				require.Equal(t, tc.wantRestored, restored, "the run only restores the server it has evacuated")
				require.Equal(t, tc.wantEvacuated, evacuatedServers(t, ctx, serverSvc), "a server evacuated by the user stays evacuated")
			})
		})
	}
}

func TestClusterService_ClusterUpdateControlLoopServerEvacuatedByUserDuringLastPollOfUpdatePhase(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), asyncActionsDelay*200)
		defer cancel()

		// Setup
		world := newServerWorld(map[string]api.ServerVersionData{
			"one": versionDataInitial,
			"two": versionDataInitial,
		})

		serverClient := rollingUpdateServerClient(world)
		env := setupControlLoopEnv(t, ctx, clusterMemberServer(t, "one"), clusterMemberServer(t, "two"))
		clusterSvc, serverSvc := newControlLoopServices(t, env, t.Name(), serverClient, "2")

		evacuate := sync.OnceFunc(func() {
			env.clock.advance(time.Second)
			world.set("one", versionDataEvacuated, false)

			err := serverSvc.ResyncByName(ctx, "clusterA", domain.LifecycleEvent{
				ResourceType: domain.ResourceTypeServer,
				Operation:    domain.LifecycleOperationEvacuate,
				Source:       domain.LifecycleSource{Name: "one"},
			})
			require.NoError(t, err)
		})

		// The poll asks for the server type after it has fetched the version data.
		serverClient.GetServerTypeFunc = func(ctx context.Context, endpoint provisioning.Endpoint) (api.ServerType, error) {
			if endpoint.GetName() == "one" && world.getVersionData("two").OS.VersionNext == "2" {
				evacuate()
			}

			return api.ServerTypeIncus, nil
		}

		err := clusterSvc.LaunchClusterUpdate(ctx, "clusterA", api.ClusterUpdatePost{Reboot: true})
		require.NoError(t, err)

		// Run test
		runErr := driveRebootToEnd(t, ctx, clusterSvc, world, nil)

		// Assert
		require.Empty(t, runErr, "the run completes")
		require.Len(t, serverClient.RestoreCalls(), 1, "the run only restores the server it has evacuated")
		require.Equal(t, "two", serverClient.RestoreCalls()[0].Server.Name)
		require.Equal(t, []string{"one"}, evacuatedServers(t, ctx, serverSvc), "a server evacuated by the user stays evacuated")
	})
}

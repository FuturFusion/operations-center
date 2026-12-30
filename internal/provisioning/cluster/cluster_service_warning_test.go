package cluster_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/maniartech/signals"
	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	envMock "github.com/FuturFusion/operations-center/internal/environment/mock"
	"github.com/FuturFusion/operations-center/internal/lifecycle"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	adapterMock "github.com/FuturFusion/operations-center/internal/provisioning/adapter/mock"
	provisioningCluster "github.com/FuturFusion/operations-center/internal/provisioning/cluster"
	serviceMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/mock"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/uuidgen"
	"github.com/FuturFusion/operations-center/internal/warning"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestClusterService_removesWarnings(t *testing.T) {
	// Not parallel, the factory reset reads the global daemon config.
	config.InitTest(t, &envMock.EnvironmentMock{}, nil)

	tests := []struct {
		name           string
		run            func(ctx context.Context, clusterSvc provisioning.ClusterService) error
		serverNames    []string
		serverNamesErr error
		repoErr        error

		assertErr       require.ErrorAssertionFunc
		wantDeleteCalls int
		wantEvents      []string
	}{
		{
			name: "rename",
			run: func(ctx context.Context, clusterSvc provisioning.ClusterService) error {
				return clusterSvc.Rename(ctx, "one", "two")
			},
			serverNames:    []string{"server1", "server2"},
			serverNamesErr: nil,
			repoErr:        nil,

			assertErr:       require.NoError,
			wantDeleteCalls: 0,
			wantEvents:      []string{"signal", "cluster/one"},
		},
		{
			name: "rename failed",
			run: func(ctx context.Context, clusterSvc provisioning.ClusterService) error {
				return clusterSvc.Rename(ctx, "one", "two")
			},
			serverNames:    []string{"server1", "server2"},
			serverNamesErr: nil,
			repoErr:        boom.Error,

			assertErr:       boom.ErrorIs,
			wantDeleteCalls: 0,
			wantEvents:      nil,
		},
		{
			name: "delete",
			run: func(ctx context.Context, clusterSvc provisioning.ClusterService) error {
				return clusterSvc.DeleteByName(ctx, "one", false)
			},
			serverNames:    nil,
			serverNamesErr: nil,
			repoErr:        nil,

			assertErr:       require.NoError,
			wantDeleteCalls: 1,
			wantEvents:      []string{"signal", "cluster/one"},
		},
		{
			name: "forced delete, removes the servers too",
			run: func(ctx context.Context, clusterSvc provisioning.ClusterService) error {
				return clusterSvc.DeleteByName(ctx, "one", true)
			},
			serverNames:    []string{"server1", "server2"},
			serverNamesErr: nil,
			repoErr:        nil,

			assertErr:       require.NoError,
			wantDeleteCalls: 1,
			wantEvents:      []string{"signal", "cluster/one", "server/server1", "server/server2"},
		},
		{
			name: "forced delete failed",
			run: func(ctx context.Context, clusterSvc provisioning.ClusterService) error {
				return clusterSvc.DeleteByName(ctx, "one", true)
			},
			serverNames:    []string{"server1", "server2"},
			serverNamesErr: nil,
			repoErr:        boom.Error,

			assertErr:       boom.ErrorIs,
			wantDeleteCalls: 1,
			wantEvents:      nil,
		},
		{
			name: "forced delete, get servers failed",
			run: func(ctx context.Context, clusterSvc provisioning.ClusterService) error {
				return clusterSvc.DeleteByName(ctx, "one", true)
			},
			serverNames:    nil,
			serverNamesErr: boom.Error,
			repoErr:        nil,

			assertErr:       boom.ErrorIs,
			wantDeleteCalls: 0,
			wantEvents:      nil,
		},
		{
			name: "factory reset, removes the servers too",
			run: func(ctx context.Context, clusterSvc provisioning.ClusterService) error {
				return clusterSvc.DeleteAndFactoryResetByName(ctx, "one", new(uuidgen.FromPattern(t, "1")), nil)
			},
			serverNames:    []string{"server1", "server2"},
			serverNamesErr: nil,
			repoErr:        nil,

			assertErr:       require.NoError,
			wantDeleteCalls: 1,
			wantEvents:      []string{"signal", "cluster/one", "server/server1", "server/server2"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return &provisioning.Cluster{Name: name, Status: api.ClusterStatusPending}, nil
				},
				RenameFunc: func(ctx context.Context, oldName string, newName string) error {
					return tc.repoErr
				},
				DeleteByNameFunc: func(ctx context.Context, name string) error {
					return tc.repoErr
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				GetAllNamesWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) ([]string, error) {
					require.Equal(t, provisioning.ServerFilter{Cluster: new("one")}, filter, "only the servers of the cluster are affected")
					return tc.serverNames, tc.serverNamesErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					require.Equal(t, provisioning.ServerFilter{Cluster: new("one")}, filter, "only the servers of the cluster are affected")

					servers := make(provisioning.Servers, 0, len(tc.serverNames))
					for _, name := range tc.serverNames {
						servers = append(servers, provisioning.Server{Name: name})
					}

					return servers, nil
				},
			}

			tokenSvc := &serviceMock.TokenServiceMock{
				GetTokenProviderConfigFunc: func(ctx context.Context, id uuid.UUID) (*api.TokenProviderConfig, error) {
					return &api.TokenProviderConfig{}, nil
				},
			}

			client := &adapterMock.ClusterClientPortMock{
				PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
					return nil
				},
				SystemFactoryResetFunc: func(ctx context.Context, endpoint provisioning.Endpoint, allowTPMResetFailure bool, seeds provisioning.TokenImageSeedConfigs, providerConfig api.TokenProviderConfig) error {
					return nil
				},
			}

			previousSignal := lifecycle.ClusterUpdateSignal
			lifecycle.ClusterUpdateSignal = signals.NewSync[lifecycle.ClusterUpdateMessage]()
			t.Cleanup(func() { lifecycle.ClusterUpdateSignal = previousSignal })

			var events []string
			lifecycle.ClusterUpdateSignal.AddListener(func(ctx context.Context, cum lifecycle.ClusterUpdateMessage) {
				events = append(events, "signal")
			})

			warningSvc := &adapterMock.WarningServicePortMock{
				RemoveByEntityFunc: func(ctx context.Context, entityType string, entities ...string) {
					for _, entity := range entities {
						events = append(events, entityType+"/"+entity)
					}
				},
			}

			clusterSvc := provisioningCluster.New(
				repo, nil, client, serverSvc, tokenSvc, nil, nil, nil,
				provisioningCluster.WithDeployableApplications(domain.DeployablePrimaryApplications()),
				provisioningCluster.WithWarningEmitter(warningSvc),
			)

			// Run test
			err := tc.run(t.Context(), clusterSvc)

			// Assert
			tc.assertErr(t, err)
			require.Len(t, repo.DeleteByNameCalls(), tc.wantDeleteCalls)
			require.Equal(t, tc.wantEvents, events, "the signal stops the event handler before the warnings are removed")
		})
	}
}

func TestClusterService_rollingUpdateWarnings(t *testing.T) {
	t.Parallel()

	launchUpdate := func(ctx context.Context, clusterSvc provisioning.ClusterService) error {
		return clusterSvc.LaunchClusterUpdate(ctx, "one", api.ClusterUpdatePost{})
	}

	launchReboot := func(ctx context.Context, clusterSvc provisioning.ClusterService) error {
		return clusterSvc.LaunchClusterReboot(ctx, "one")
	}

	allRemoved := []api.WarningScope{
		{Scope: "poll_servers", EntityType: "cluster", Entity: "one"},
		{Scope: "rolling_update", EntityType: "cluster", Entity: "one"},
	}

	tests := []struct {
		name        string
		run         func(ctx context.Context, clusterSvc provisioning.ClusterService) error
		beginRunErr error

		assertErr   require.ErrorAssertionFunc
		wantRemoved []api.WarningScope
	}{
		{
			name:        "update started",
			run:         launchUpdate,
			beginRunErr: nil,

			assertErr:   require.NoError,
			wantRemoved: allRemoved,
		},
		{
			name:        "update not started",
			run:         launchUpdate,
			beginRunErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantRemoved: nil,
		},
		{
			name:        "reboot started",
			run:         launchReboot,
			beginRunErr: nil,

			assertErr:   require.NoError,
			wantRemoved: allRemoved,
		},
		{
			name:        "reboot not started",
			run:         launchReboot,
			beginRunErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantRemoved: nil,
		},
		{
			name: "canceled",
			run: func(ctx context.Context, clusterSvc provisioning.ClusterService) error {
				return clusterSvc.AbortClusterOperation(ctx, "one")
			},
			beginRunErr: nil,

			assertErr:   require.NoError,
			wantRemoved: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			server := provisioning.Server{
				Name:         "server1",
				Cluster:      new("one"),
				Status:       api.ServerStatusReady,
				StatusDetail: api.ServerStatusDetailNone,
				VersionData: api.ServerVersionData{
					NeedsUpdate:   new(true),
					NeedsReboot:   new(false),
					InMaintenance: new(api.NotInMaintenance),
				},
			}

			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return &provisioning.Cluster{
						Name:         name,
						Status:       api.ClusterStatusReady,
						ServerNames:  []string{"server1"},
						Channel:      "stable",
						UpdateStatus: api.ClusterUpdateStatus{NeedsUpdate: []string{"server1"}},
					}, nil
				},
				UpdateFunc: func(ctx context.Context, cluster provisioning.Cluster) error {
					return nil
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return nil
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return provisioning.Servers{server}, nil
				},
				BeginUpdateRunByClusterFunc: func(ctx context.Context, clusterName string, reboot bool) error {
					return tc.beginRunErr
				},
				EndUpdateRunByClusterFunc: func(ctx context.Context, clusterName string) error {
					return nil
				},
			}

			var removed []api.WarningScope
			warningSvc := &adapterMock.WarningServicePortMock{
				RemoveStaleFunc: func(ctx context.Context, scope api.WarningScope, newWarnings warning.Warnings) {
					removed = append(removed, scope)
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, nil, serverSvc, nil, nil, nil, nil, provisioningCluster.WithWarningEmitter(warningSvc))

			// Run test
			err := tc.run(t.Context(), clusterSvc)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantRemoved, removed)
		})
	}
}

func TestClusterService_warningsOfGoneCluster(t *testing.T) {
	t.Parallel()

	resync := func(ctx context.Context, clusterSvc provisioning.ClusterService) error {
		return clusterSvc.ResyncInventory(ctx)
	}

	controlLoop := func(ctx context.Context, clusterSvc provisioning.ClusterService) error {
		return clusterSvc.ClusterUpdateControlLoop(ctx, nil)
	}

	tests := []struct {
		name           string
		run            func(ctx context.Context, clusterSvc provisioning.ClusterService) error
		pollServersErr error
		getByNameErr   error

		assertErr  require.ErrorAssertionFunc
		wantEvents []string
	}{
		{
			name:           "inventory resync, cluster is gone",
			run:            resync,
			pollServersErr: nil,
			getByNameErr:   domain.ErrNotFound,

			assertErr:  boom.ErrorIs,
			wantEvents: []string{"emit inventory_resync", "remove cluster/one"},
		},
		{
			name:           "inventory resync, cluster lookup failed",
			run:            resync,
			pollServersErr: nil,
			getByNameErr:   errors.New("lookup failed"),

			assertErr:  boom.ErrorIs,
			wantEvents: []string{"emit inventory_resync"},
		},
		{
			name:           "refresh of the servers, cluster is gone",
			run:            controlLoop,
			pollServersErr: boom.Error,
			getByNameErr:   domain.ErrNotFound,

			assertErr:  boom.ErrorIs,
			wantEvents: []string{"emit poll_servers", "remove cluster/one"},
		},
		{
			name:           "rolling update action, cluster is gone",
			run:            controlLoop,
			pollServersErr: nil,
			getByNameErr:   domain.ErrNotFound,

			assertErr:  require.NoError,
			wantEvents: []string{"emit rolling_update", "remove cluster/one"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var events []string
			repo := &mock.ClusterRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Clusters, error) {
					return provisioning.Clusters{{
						Name: "one",
						UpdateStatus: api.ClusterUpdateStatus{
							InProgressStatus: api.ClusterUpdateInProgressStatus{InProgress: api.ClusterUpdateInProgressApplyUpdate},
						},
					}}, nil
				},
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					// The cluster is gone by the time the warning is emitted.
					if len(events) == 0 {
						return &provisioning.Cluster{
							Name: name,
							UpdateStatus: api.ClusterUpdateStatus{
								InProgressStatus: api.ClusterUpdateInProgressStatus{InProgress: api.ClusterUpdateInProgressApplyUpdate},
							},
						}, nil
					}

					return nil, tc.getByNameErr
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return tc.pollServersErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return provisioning.Servers{{
						Name:        "server1",
						Status:      api.ServerStatusReady,
						VersionData: api.ServerVersionData{NeedsUpdate: new(true)},
					}}, nil
				},
				UpdateSystemByNameFunc: func(ctx context.Context, name string, updateRequest api.ServerUpdatePost, force bool) error {
					return domain.NewRetryableErr(boom.Error)
				},
			}

			inventorySyncer := &serviceMock.InventorySyncerMock{
				SyncClusterFunc: func(ctx context.Context, clusterName string) error {
					return boom.Error
				},
			}

			warningSvc := &adapterMock.WarningServicePortMock{
				EmitFunc: func(ctx context.Context, w warning.Warning) {
					events = append(events, "emit "+w.Scope)
				},
				RemoveStaleFunc: func(ctx context.Context, scope api.WarningScope, newWarnings warning.Warnings) {},
				RemoveByEntityFunc: func(ctx context.Context, entityType string, entities ...string) {
					for _, entity := range entities {
						events = append(events, "remove "+entityType+"/"+entity)
					}
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, nil, serverSvc, nil, nil, nil, nil, provisioningCluster.WithWarningEmitter(warningSvc))
			clusterSvc.SetInventorySyncers(map[domain.ResourceType]provisioning.InventorySyncer{"test": inventorySyncer})

			// Run test
			err := tc.run(t.Context(), clusterSvc)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantEvents, events, "a warning of a cluster that is gone must not stay")
		})
	}
}

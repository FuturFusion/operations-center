package inventory_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	incusapi "github.com/lxc/incus/v7/shared/api"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/inventory"
	serviceMock "github.com/FuturFusion/operations-center/internal/inventory/mock"
	repoMock "github.com/FuturFusion/operations-center/internal/inventory/repo/mock"
	serverMock "github.com/FuturFusion/operations-center/internal/inventory/server/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/shared/api"
)

type inventorySyncer interface {
	SyncCluster(ctx context.Context, clusterName string) error
	ResyncByName(ctx context.Context, clusterName string, event domain.LifecycleEvent) error
	ResyncByUUID(ctx context.Context, id uuid.UUID) error
}

func TestServices_storeNoSecrets(t *testing.T) {
	t.Parallel()

	newClusterSvc := func() *serviceMock.ProvisioningClusterServiceMock {
		return &serviceMock.ProvisioningClusterServiceMock{
			GetEndpointFunc: func(ctx context.Context, name string) (provisioning.Endpoint, error) {
				return provisioning.ClusterEndpoint{{ConnectionURL: "https://server-one/"}}, nil
			},
		}
	}

	kinds := []struct {
		name       string
		event      domain.LifecycleEvent
		retrieved  func() any
		newService func(t *testing.T, retrieved any, store func(object any)) inventorySyncer

		wantStored any
	}{
		{
			name: "network",
			event: domain.LifecycleEvent{
				ResourceType: domain.ResourceTypeNetwork,
				Operation:    domain.LifecycleOperationCreate,
				Source:       domain.LifecycleSource{ProjectName: "default", Name: "net"},
			},
			retrieved: func() any {
				return incusapi.Network{
					Name:    "net",
					Project: "default",
					NetworkPut: incusapi.NetworkPut{Config: map[string]string{
						"bgp.peers.a.password": "secret",
						"ipv4.address":         "10.0.0.1/24",
					}},
				}
			},
			newService: func(t *testing.T, retrieved any, store func(object any)) inventorySyncer {
				t.Helper()

				network, ok := retrieved.(incusapi.Network)
				require.True(t, ok, "The retrieved object is a network")

				repo := &repoMock.NetworkRepoMock{
					GetAllWithFilterFunc: func(ctx context.Context, filter inventory.NetworkFilter) (inventory.Networks, error) {
						return nil, nil
					},
					DeleteWithFilterFunc: func(ctx context.Context, filter inventory.NetworkFilter) error {
						return nil
					},
					GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (inventory.Network, error) {
						return inventory.Network{Cluster: "one", ProjectName: "default", Name: "net"}, nil
					},
					CreateFunc: func(ctx context.Context, network inventory.Network) (inventory.Network, error) {
						store(network.Object)
						return network, nil
					},
					UpdateByUUIDFunc: func(ctx context.Context, network inventory.Network) (inventory.Network, error) {
						store(network.Object)
						return network, nil
					},
				}

				client := &serverMock.NetworkServerClientMock{
					GetNetworksFunc: func(ctx context.Context, endpoint provisioning.Endpoint) ([]incusapi.Network, error) {
						return []incusapi.Network{network}, nil
					},
					GetNetworkByNameFunc: func(ctx context.Context, endpoint provisioning.Endpoint, projectName string, networkName string) (incusapi.Network, error) {
						return network, nil
					},
				}

				return inventory.NewNetworkService(repo, newClusterSvc(), client)
			},

			wantStored: inventory.IncusNetworkWrapper{Network: incusapi.Network{
				Name:    "net",
				Project: "default",
				NetworkPut: incusapi.NetworkPut{Config: map[string]string{
					"bgp.peers.a.password": api.Redacted,
					"ipv4.address":         "10.0.0.1/24",
				}},
			}},
		},
		{
			name: "network integration",
			event: domain.LifecycleEvent{
				ResourceType: domain.ResourceTypeNetworkIntegration,
				Operation:    domain.LifecycleOperationCreate,
				Source:       domain.LifecycleSource{Name: "ovn"},
			},
			retrieved: func() any {
				return incusapi.NetworkIntegration{
					Name: "ovn",
					NetworkIntegrationPut: incusapi.NetworkIntegrationPut{Config: map[string]string{
						"ovn.client_key":  "-----BEGIN EC PRIVATE KEY-----",
						"ovn.client_cert": "-----BEGIN CERTIFICATE-----",
					}},
				}
			},
			newService: func(t *testing.T, retrieved any, store func(object any)) inventorySyncer {
				t.Helper()

				networkIntegration, ok := retrieved.(incusapi.NetworkIntegration)
				require.True(t, ok, "The retrieved object is a network integration")

				repo := &repoMock.NetworkIntegrationRepoMock{
					GetAllWithFilterFunc: func(ctx context.Context, filter inventory.NetworkIntegrationFilter) (inventory.NetworkIntegrations, error) {
						return nil, nil
					},
					DeleteWithFilterFunc: func(ctx context.Context, filter inventory.NetworkIntegrationFilter) error {
						return nil
					},
					GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (inventory.NetworkIntegration, error) {
						return inventory.NetworkIntegration{Cluster: "one", Name: "ovn"}, nil
					},
					CreateFunc: func(ctx context.Context, networkIntegration inventory.NetworkIntegration) (inventory.NetworkIntegration, error) {
						store(networkIntegration.Object)
						return networkIntegration, nil
					},
					UpdateByUUIDFunc: func(ctx context.Context, networkIntegration inventory.NetworkIntegration) (inventory.NetworkIntegration, error) {
						store(networkIntegration.Object)
						return networkIntegration, nil
					},
				}

				client := &serverMock.NetworkIntegrationServerClientMock{
					GetNetworkIntegrationsFunc: func(ctx context.Context, endpoint provisioning.Endpoint) ([]incusapi.NetworkIntegration, error) {
						return []incusapi.NetworkIntegration{networkIntegration}, nil
					},
					GetNetworkIntegrationByNameFunc: func(ctx context.Context, endpoint provisioning.Endpoint, networkIntegrationName string) (incusapi.NetworkIntegration, error) {
						return networkIntegration, nil
					},
				}

				return inventory.NewNetworkIntegrationService(repo, newClusterSvc(), client)
			},

			wantStored: inventory.IncusNetworkIntegrationWrapper{NetworkIntegration: incusapi.NetworkIntegration{
				Name: "ovn",
				NetworkIntegrationPut: incusapi.NetworkIntegrationPut{Config: map[string]string{
					"ovn.client_key":  api.Redacted,
					"ovn.client_cert": "-----BEGIN CERTIFICATE-----",
				}},
			}},
		},
		{
			name: "network zone",
			event: domain.LifecycleEvent{
				ResourceType: domain.ResourceTypeNetworkZone,
				Operation:    domain.LifecycleOperationCreate,
				Source:       domain.LifecycleSource{ProjectName: "default", Name: "example.com"},
			},
			retrieved: func() any {
				return incusapi.NetworkZone{
					Name:    "example.com",
					Project: "default",
					NetworkZonePut: incusapi.NetworkZonePut{Config: map[string]string{
						"peers.ns1.key":     "secret",
						"peers.ns1.address": "10.0.0.2",
					}},
				}
			},
			newService: func(t *testing.T, retrieved any, store func(object any)) inventorySyncer {
				t.Helper()

				networkZone, ok := retrieved.(incusapi.NetworkZone)
				require.True(t, ok, "The retrieved object is a network zone")

				repo := &repoMock.NetworkZoneRepoMock{
					GetAllWithFilterFunc: func(ctx context.Context, filter inventory.NetworkZoneFilter) (inventory.NetworkZones, error) {
						return nil, nil
					},
					DeleteWithFilterFunc: func(ctx context.Context, filter inventory.NetworkZoneFilter) error {
						return nil
					},
					GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (inventory.NetworkZone, error) {
						return inventory.NetworkZone{Cluster: "one", ProjectName: "default", Name: "example.com"}, nil
					},
					CreateFunc: func(ctx context.Context, networkZone inventory.NetworkZone) (inventory.NetworkZone, error) {
						store(networkZone.Object)
						return networkZone, nil
					},
					UpdateByUUIDFunc: func(ctx context.Context, networkZone inventory.NetworkZone) (inventory.NetworkZone, error) {
						store(networkZone.Object)
						return networkZone, nil
					},
				}

				client := &serverMock.NetworkZoneServerClientMock{
					GetNetworkZonesFunc: func(ctx context.Context, endpoint provisioning.Endpoint) ([]incusapi.NetworkZone, error) {
						return []incusapi.NetworkZone{networkZone}, nil
					},
					GetNetworkZoneByNameFunc: func(ctx context.Context, endpoint provisioning.Endpoint, projectName string, networkZoneName string) (incusapi.NetworkZone, error) {
						return networkZone, nil
					},
				}

				return inventory.NewNetworkZoneService(repo, newClusterSvc(), client)
			},

			wantStored: inventory.IncusNetworkZoneWrapper{NetworkZone: incusapi.NetworkZone{
				Name:    "example.com",
				Project: "default",
				NetworkZonePut: incusapi.NetworkZonePut{Config: map[string]string{
					"peers.ns1.key":     api.Redacted,
					"peers.ns1.address": "10.0.0.2",
				}},
			}},
		},
		{
			name: "storage pool",
			event: domain.LifecycleEvent{
				ResourceType: domain.ResourceTypeStoragePool,
				Operation:    domain.LifecycleOperationCreate,
				Source:       domain.LifecycleSource{Name: "pool"},
			},
			retrieved: func() any {
				return incusapi.StoragePool{
					Name: "pool",
					StoragePoolPut: incusapi.StoragePoolPut{Config: map[string]string{
						"truenas.api_key": "secret",
						"size":            "10GiB",
					}},
				}
			},
			newService: func(t *testing.T, retrieved any, store func(object any)) inventorySyncer {
				t.Helper()

				storagePool, ok := retrieved.(incusapi.StoragePool)
				require.True(t, ok, "The retrieved object is a storage pool")

				repo := &repoMock.StoragePoolRepoMock{
					GetAllWithFilterFunc: func(ctx context.Context, filter inventory.StoragePoolFilter) (inventory.StoragePools, error) {
						return nil, nil
					},
					DeleteWithFilterFunc: func(ctx context.Context, filter inventory.StoragePoolFilter) error {
						return nil
					},
					GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (inventory.StoragePool, error) {
						return inventory.StoragePool{Cluster: "one", Name: "pool"}, nil
					},
					CreateFunc: func(ctx context.Context, storagePool inventory.StoragePool) (inventory.StoragePool, error) {
						store(storagePool.Object)
						return storagePool, nil
					},
					UpdateByUUIDFunc: func(ctx context.Context, storagePool inventory.StoragePool) (inventory.StoragePool, error) {
						store(storagePool.Object)
						return storagePool, nil
					},
				}

				client := &serverMock.StoragePoolServerClientMock{
					GetStoragePoolsFunc: func(ctx context.Context, endpoint provisioning.Endpoint) ([]incusapi.StoragePool, error) {
						return []incusapi.StoragePool{storagePool}, nil
					},
					GetStoragePoolByNameFunc: func(ctx context.Context, endpoint provisioning.Endpoint, storagePoolName string) (incusapi.StoragePool, error) {
						return storagePool, nil
					},
				}

				return inventory.NewStoragePoolService(repo, newClusterSvc(), client)
			},

			wantStored: inventory.IncusStoragePoolWrapper{StoragePool: incusapi.StoragePool{
				Name: "pool",
				StoragePoolPut: incusapi.StoragePoolPut{Config: map[string]string{
					"truenas.api_key": api.Redacted,
					"size":            "10GiB",
				}},
			}},
		},
		{
			name: "storage bucket",
			event: domain.LifecycleEvent{
				ResourceType: domain.ResourceTypeStorageBucket,
				Operation:    domain.LifecycleOperationCreate,
				Source:       domain.LifecycleSource{ProjectName: "default", ParentName: "pool", Name: "bucket"},
			},
			retrieved: func() any {
				return incusapi.StorageBucketFull{
					StorageBucket: incusapi.StorageBucket{
						Name:    "bucket",
						Project: "default",
						StorageBucketPut: incusapi.StorageBucketPut{Config: map[string]string{
							"size": "1GiB",
						}},
					},
					Keys: []incusapi.StorageBucketKey{
						{Name: "admin", StorageBucketKeyPut: incusapi.StorageBucketKeyPut{Role: "admin", AccessKey: "access", SecretKey: "secret"}},
					},
				}
			},
			newService: func(t *testing.T, retrieved any, store func(object any)) inventorySyncer {
				t.Helper()

				storageBucket, ok := retrieved.(incusapi.StorageBucketFull)
				require.True(t, ok, "The retrieved object is a storage bucket")

				repo := &repoMock.StorageBucketRepoMock{
					GetAllWithFilterFunc: func(ctx context.Context, filter inventory.StorageBucketFilter) (inventory.StorageBuckets, error) {
						return nil, nil
					},
					DeleteWithFilterFunc: func(ctx context.Context, filter inventory.StorageBucketFilter) error {
						return nil
					},
					GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (inventory.StorageBucket, error) {
						return inventory.StorageBucket{Cluster: "one", ProjectName: "default", StoragePoolName: "pool", Name: "bucket"}, nil
					},
					CreateFunc: func(ctx context.Context, storageBucket inventory.StorageBucket) (inventory.StorageBucket, error) {
						store(storageBucket.Object)
						return storageBucket, nil
					},
					UpdateByUUIDFunc: func(ctx context.Context, storageBucket inventory.StorageBucket) (inventory.StorageBucket, error) {
						store(storageBucket.Object)
						return storageBucket, nil
					},
				}

				client := &serverMock.StorageBucketServerClientMock{
					GetStorageBucketsFunc: func(ctx context.Context, endpoint provisioning.Endpoint, storagePoolName string) ([]incusapi.StorageBucketFull, error) {
						return []incusapi.StorageBucketFull{storageBucket}, nil
					},
					GetStorageBucketByNameFunc: func(ctx context.Context, endpoint provisioning.Endpoint, projectName string, storagePoolName string, storageBucketName string) (incusapi.StorageBucketFull, error) {
						return storageBucket, nil
					},
				}

				parentClient := &serverMock.StoragePoolServerClientMock{
					GetStoragePoolsFunc: func(ctx context.Context, endpoint provisioning.Endpoint) ([]incusapi.StoragePool, error) {
						return []incusapi.StoragePool{{Name: "pool"}}, nil
					},
				}

				return inventory.NewStorageBucketService(repo, newClusterSvc(), client, parentClient)
			},

			wantStored: inventory.IncusStorageBucketFullWrapper{StorageBucketFull: incusapi.StorageBucketFull{
				StorageBucket: incusapi.StorageBucket{
					Name:    "bucket",
					Project: "default",
					StorageBucketPut: incusapi.StorageBucketPut{Config: map[string]string{
						"size": "1GiB",
					}},
				},
				Keys: []incusapi.StorageBucketKey{
					{Name: "admin", StorageBucketKeyPut: incusapi.StorageBucketKeyPut{Role: "admin", AccessKey: "access", SecretKey: api.Redacted}},
				},
			}},
		},
	}

	paths := []struct {
		name string
		run  func(ctx context.Context, service inventorySyncer, event domain.LifecycleEvent) error
	}{
		{
			name: "sync cluster",
			run: func(ctx context.Context, service inventorySyncer, event domain.LifecycleEvent) error {
				return service.SyncCluster(ctx, "one")
			},
		},
		{
			name: "create event",
			run: func(ctx context.Context, service inventorySyncer, event domain.LifecycleEvent) error {
				return service.ResyncByName(ctx, "one", event)
			},
		},
		{
			name: "resync",
			run: func(ctx context.Context, service inventorySyncer, event domain.LifecycleEvent) error {
				return service.ResyncByUUID(ctx, uuid.New())
			},
		},
	}

	for _, kind := range kinds {
		for _, path := range paths {
			t.Run(kind.name+"/"+path.name, func(t *testing.T) {
				t.Parallel()

				// Setup
				retrieved := kind.retrieved()

				var stored []any
				service := kind.newService(t, retrieved, func(object any) {
					stored = append(stored, object)
				})

				// Run test
				err := path.run(t.Context(), service, kind.event)

				// Assert
				require.NoError(t, err)
				require.Equal(t, []any{kind.wantStored}, stored, "The stored object contains no secret")
				require.Equal(t, kind.retrieved(), retrieved, "The retrieved object keeps its secret")
			})
		}
	}
}

func TestInstanceService_GetAllWithFilter_secrets(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		expression string

		wantCount int
	}{
		{
			name:       "public value",
			expression: `object.config["limits.cpu"] == "2"`,

			wantCount: 1,
		},
		{
			name:       "secret value",
			expression: `object.config["user.password"] == "secret"`,

			wantCount: 0,
		},
		{
			name:       "secret value in expanded config",
			expression: `object.expanded_config["user.password"] == "secret"`,

			wantCount: 0,
		},
		{
			name:       "secret value in JSON",
			expression: `toJSON(object.config) contains "secret"`,

			wantCount: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			config := incusapi.ConfigMap{"user.password": "secret", "limits.cpu": "2"}
			instance := inventory.Instance{
				Cluster: "one",
				Name:    "c1",
				Object: inventory.IncusInstanceFullWrapper{InstanceFull: incusapi.InstanceFull{Instance: incusapi.Instance{
					InstancePut:    incusapi.InstancePut{Config: config},
					ExpandedConfig: config,
				}}},
			}

			repo := &repoMock.InstanceRepoMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter inventory.InstanceFilter) (inventory.Instances, error) {
					return inventory.Instances{instance}, nil
				},
			}

			service := inventory.NewInstanceService(repo, nil, nil)

			// Run test
			got, err := service.GetAllWithFilter(t.Context(), inventory.InstanceFilter{Expression: &tc.expression})

			// Assert
			require.NoError(t, err)
			require.Len(t, got, tc.wantCount, "The filter does not see the secret")
		})
	}
}

func TestInstanceService_GetAllWithFilter_keepsSecrets(t *testing.T) {
	t.Parallel()

	// Setup
	instance := inventory.Instance{
		Name: "c1",
		Object: inventory.IncusInstanceFullWrapper{InstanceFull: incusapi.InstanceFull{Instance: incusapi.Instance{
			InstancePut: incusapi.InstancePut{Config: incusapi.ConfigMap{"user.password": "secret"}},
		}}},
	}

	repo := &repoMock.InstanceRepoMock{
		GetAllWithFilterFunc: func(ctx context.Context, filter inventory.InstanceFilter) (inventory.Instances, error) {
			return inventory.Instances{instance}, nil
		},
	}

	service := inventory.NewInstanceService(repo, nil, nil)

	// Run test
	got, err := service.GetAllWithFilter(t.Context(), inventory.InstanceFilter{Expression: new("true")})

	// Assert
	require.NoError(t, err)
	require.Len(t, got, 1, "The filter matches the instance")
	require.Equal(t, "secret", got[0].Object.Config["user.password"], "The result keeps the secret, the handler hides it")
}

func TestProfileService_GetAllWithFilter_secrets(t *testing.T) {
	t.Parallel()

	// Setup
	profile := inventory.Profile{
		Name: "default",
		Object: inventory.IncusProfileWrapper{Profile: incusapi.Profile{
			ProfilePut: incusapi.ProfilePut{Config: incusapi.ConfigMap{"environment.TOKEN": "secret"}},
		}},
	}

	repo := &repoMock.ProfileRepoMock{
		GetAllWithFilterFunc: func(ctx context.Context, filter inventory.ProfileFilter) (inventory.Profiles, error) {
			return inventory.Profiles{profile}, nil
		},
	}

	service := inventory.NewProfileService(repo, nil, nil)

	// Run test
	got, err := service.GetAllWithFilter(t.Context(), inventory.ProfileFilter{Expression: new(`toJSON(object.config) contains "secret"`)})

	// Assert
	require.NoError(t, err)
	require.Empty(t, got, "The filter does not see the secret")
}

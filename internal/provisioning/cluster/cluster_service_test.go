package cluster_test

import (
	"bytes"
	"cmp"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	incusclient "github.com/lxc/incus/v7/client"
	incusapi "github.com/lxc/incus/v7/shared/api"
	incustls "github.com/lxc/incus/v7/shared/tls"
	"github.com/maniartech/signals"
	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	envMock "github.com/FuturFusion/operations-center/internal/environment/mock"
	"github.com/FuturFusion/operations-center/internal/inventory"
	inventoryServiceMock "github.com/FuturFusion/operations-center/internal/inventory/mock"
	"github.com/FuturFusion/operations-center/internal/lifecycle"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	adapterMock "github.com/FuturFusion/operations-center/internal/provisioning/adapter/mock"
	provisioningCluster "github.com/FuturFusion/operations-center/internal/provisioning/cluster"
	serviceMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/mock"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/response"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
	"github.com/FuturFusion/operations-center/internal/util/testing/queue"
	"github.com/FuturFusion/operations-center/internal/util/testing/retrytx"
	"github.com/FuturFusion/operations-center/internal/util/testing/testcert"
	"github.com/FuturFusion/operations-center/internal/util/testing/uuidgen"
	"github.com/FuturFusion/operations-center/internal/warning"
	"github.com/FuturFusion/operations-center/shared/api"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

// defaultTestOSData is returned by the GetOSData mocks, if a test case does not
// define its own OS data. It contains a network interface usable for the internal
// mesh network, which is required for the terraform configuration to be rendered.
var defaultTestOSData = api.OSData{
	Network: incusosapi.SystemNetwork{
		State: incusosapi.SystemNetworkState{
			Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
				"eth0": {
					Addresses: []string{
						"192.168.0.100",
					},
					Roles: []string{
						incusosapi.SystemNetworkInterfaceRoleManagement,
					},
				},
			},
		},
	},
}

func osDataOrDefault(osData api.OSData) api.OSData {
	if reflect.DeepEqual(osData, api.OSData{}) {
		return defaultTestOSData
	}

	return osData
}

// memberStatusesCall gets cancelRequest to cancel the context of the request
// to Create.
type memberStatusesCall func(ctx context.Context, cancelRequest context.CancelFunc) (map[string]string, error)

func allMembersOnline(serverNames []string) map[string]string {
	statuses := make(map[string]string, len(serverNames))
	for _, name := range serverNames {
		statuses[name] = "Online"
	}

	return statuses
}

func memberStatuses(statuses map[string]string) memberStatusesCall {
	return func(context.Context, context.CancelFunc) (map[string]string, error) {
		return statuses, nil
	}
}

func memberStatusesErr(err error) memberStatusesCall {
	return func(context.Context, context.CancelFunc) (map[string]string, error) {
		return nil, err
	}
}

// memberStatusesUntilDeadline blocks like a request to an unreachable server.
func memberStatusesUntilDeadline(ctx context.Context, _ context.CancelFunc) (map[string]string, error) {
	<-ctx.Done()

	return nil, domain.NewRetryableErr(fmt.Errorf("Failed to get cluster members: %w", ctx.Err()))
}

// memberStatusesCancelRequest reports an offline member and cancels the
// request, like a client that goes away during the wait.
func memberStatusesCancelRequest(_ context.Context, cancelRequest context.CancelFunc) (map[string]string, error) {
	cancelRequest()

	return map[string]string{"server1": "Online", "server2": "Offline"}, nil
}

func requireClusterMembersOnlineTimeout(contains string) require.ErrorAssertionFunc {
	return func(tt require.TestingT, err error, a ...any) {
		require.ErrorIs(tt, err, context.DeadlineExceeded, a...)
		require.ErrorContains(tt, err, `Members of cluster "one" not online after`, a...)
		require.ErrorContains(tt, err, contains, a...)
		require.False(tt, domain.IsRetryableError(err), "a retry of the request fails, because the cluster already exists")
		require.Equal(tt, http.StatusInternalServerError, response.SmartError(err).Code(), "the last client error must not decide the HTTP status")
	}
}

func requireClusterMembersOnlineCanceled(tt require.TestingT, err error, a ...any) {
	require.ErrorIs(tt, err, context.Canceled, a...)
	require.ErrorContains(tt, err, `Stopped waiting for members of cluster "one" to come online`, a...)
	require.ErrorContains(tt, err, "last error: Cluster members not online: server2 (Offline)", a...)
	require.NotContains(tt, err.Error(), "not online after", "a canceled request must not be reported as timeout")
}

func TestClusterService_Create(t *testing.T) {
	config.InitTest(t, &envMock.EnvironmentMock{}, nil)

	tests := []struct {
		name                                              string
		meshTunnelInterfaceDetectionTimeout               time.Duration
		cluster                                           provisioning.Cluster
		repoExistsByName                                  bool
		repoExistsByNameErr                               error
		repoCreateErr                                     error
		repoUpdateErr                                     error
		repoDeleteByNameErr                               error
		localArtifactRepoCreateClusterArtifactFromPathErr error
		clientPingErr                                     error
		clientUpdateOSServiceErr                          error
		clientSetServerConfig                             []queue.Item[struct{}]
		clientEnableClusterCertificate                    string
		clientEnableClusterErr                            error
		clientGetClusterNodeNamesErr                      error
		clientGetClusterJoinToken                         string
		clientGetClusterJoinTokenErr                      error
		clientJoinClusterErr                              error
		clientGetOSData                                   api.OSData
		clientGetOSDataErr                                error
		clientGetNodeSpecificConfigKeysErr                error
		clientGetClusterMemberStatuses                    []memberStatusesCall
		clusterMembersOnlineTimeout                       time.Duration
		clusterMembersOnlineRetryDelay                    time.Duration
		clientGetRemoteCertificateErr                     error
		clientIncusClientErr                              error
		incusClientGetCertificateFingerprints             []string
		incusClientGetCertificateFingerprintsErr          error
		serverSvcGetByName                                []queue.Item[*provisioning.Server]
		serverSvcUpdateErr                                error
		serverSvcUpdateSystemUpdateErr                    error
		serverSvcPollServerErr                            error
		serverSvcGetAllWithFilter                         provisioning.Servers
		serverSvcGetAllWithFilterErr                      error
		provisionerApply                                  []queue.Item[struct{}]
		provisionerInitErr                                error
		provisionerSeedCertificateErr                     error
		inventorySyncerSyncClusterErr                     error
		trustedClientCertificates                         []string
		wantProvisionedClientCertificates                 []string
		wantKnownClientCertificates                       []string
		wantOSServiceConfig                               []osServiceConfig
		wantRemovedClusters                               []string

		assertErr     require.ErrorAssertionFunc
		signalHandler func(t *testing.T, called *bool) func(ctx context.Context, cum lifecycle.ClusterUpdateMessage)
	}{
		{
			name:                              "success",
			trustedClientCertificates:         []string{testcert.ClientCertificate},
			wantProvisionedClientCertificates: []string{testcert.ClientCertificate},
			wantKnownClientCertificates:       []string{},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerNames: []string{"server1", "server2"},
				ServerType:  api.ServerTypeIncus,
				ServicesConfig: map[string]any{
					"lvm": map[string]any{
						"enabled": true,
					},
				},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			clientGetOSData:                api.OSData{},
			provisionerApply: []queue.Item[struct{}]{
				{}, // success
			},
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "server1", name: "lvm", config: map[string]any{"enabled": true, "system_id": int64(0)}},
				{serverName: "server2", name: "lvm", config: map[string]any{"enabled": true, "system_id": int64(0)}},
			},

			assertErr:     require.NoError,
			signalHandler: requireCallSignalHandler,
		},
		{
			name:                              "success - cluster members online after retry",
			trustedClientCertificates:         []string{testcert.ClientCertificate},
			wantProvisionedClientCertificates: []string{testcert.ClientCertificate},
			wantKnownClientCertificates:       []string{},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerNames: []string{"server1", "server2"},
				ServerType:  api.ServerTypeIncus,
				ServicesConfig: map[string]any{
					"lvm": map[string]any{
						"enabled": true,
					},
				},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			clientGetOSData:                api.OSData{},
			clientGetClusterMemberStatuses: []memberStatusesCall{
				memberStatuses(map[string]string{"server1": "Online"}),
				memberStatuses(map[string]string{"server1": "Online", "server2": "Offline"}),
				memberStatuses(map[string]string{"server1": "Online", "server2": "Online"}),
			},
			provisionerApply: []queue.Item[struct{}]{
				{}, // success
			},
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "server1", name: "lvm", config: map[string]any{"enabled": true, "system_id": int64(0)}},
				{serverName: "server2", name: "lvm", config: map[string]any{"enabled": true, "system_id": int64(0)}},
			},

			assertErr:     require.NoError,
			signalHandler: requireCallSignalHandler,
		},
		{
			name:                              "success - cluster members online after client error",
			trustedClientCertificates:         []string{testcert.ClientCertificate},
			wantProvisionedClientCertificates: []string{testcert.ClientCertificate},
			wantKnownClientCertificates:       []string{},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerNames: []string{"server1", "server2"},
				ServerType:  api.ServerTypeIncus,
				ServicesConfig: map[string]any{
					"lvm": map[string]any{
						"enabled": true,
					},
				},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			clientGetOSData:                api.OSData{},
			clientGetClusterMemberStatuses: []memberStatusesCall{
				memberStatusesErr(domain.NewRetryableErr(boom.Error)),
				memberStatuses(map[string]string{"server1": "Online", "server2": "Online"}),
			},
			provisionerApply: []queue.Item[struct{}]{
				{}, // success
			},
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "server1", name: "lvm", config: map[string]any{"enabled": true, "system_id": int64(0)}},
				{serverName: "server2", name: "lvm", config: map[string]any{"enabled": true, "system_id": int64(0)}},
			},

			assertErr:     require.NoError,
			signalHandler: requireCallSignalHandler,
		},
		{
			name:                              "success - ovn tunnel address is member dependent",
			trustedClientCertificates:         []string{testcert.ClientCertificate},
			wantProvisionedClientCertificates: []string{testcert.ClientCertificate},
			wantKnownClientCertificates:       []string{},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerNames: []string{"server1", "server2"},
				ServerType:  api.ServerTypeIncus,
				ServicesConfig: map[string]any{
					"ovn": map[string]any{
						"enabled":        true,
						"database":       "tcp:10.0.0.1:6642",
						"tunnel_address": "10.0.0.1",
					},
				},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"10.0.0.1",
											},
											Roles: []string{
												"management",
												"cluster",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"10.0.0.2",
											},
											Roles: []string{
												"management",
												"cluster",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			clientGetOSData:                api.OSData{},
			provisionerApply: []queue.Item[struct{}]{
				{}, // success
			},
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "server1", name: "ovn", config: map[string]any{"enabled": true, "database": "tcp:10.0.0.1:6642", "tunnel_address": "10.0.0.1"}},
				{serverName: "server2", name: "ovn", config: map[string]any{"enabled": true, "database": "tcp:10.0.0.1:6642", "tunnel_address": "10.0.0.2"}},
			},

			assertErr:     require.NoError,
			signalHandler: requireCallSignalHandler,
		},
		{
			name:                              "success - linstor listen address is member dependent",
			trustedClientCertificates:         []string{testcert.ClientCertificate},
			wantProvisionedClientCertificates: []string{testcert.ClientCertificate},
			wantKnownClientCertificates:       []string{},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerNames: []string{"server1", "server2"},
				ServerType:  api.ServerTypeIncus,
				ServicesConfig: map[string]any{
					"linstor": map[string]any{
						"enabled":        true,
						"listen_address": "10.0.0.1:3366",
					},
				},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"10.0.0.1",
											},
											Roles: []string{
												"management",
												"cluster",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"10.0.0.2",
											},
											Roles: []string{
												"management",
												"cluster",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			clientGetOSData:                api.OSData{},
			provisionerApply: []queue.Item[struct{}]{
				{}, // success
			},
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "server1", name: "linstor", config: map[string]any{"enabled": true, "listen_address": "10.0.0.1:3366"}},
				{serverName: "server2", name: "linstor", config: map[string]any{"enabled": true, "listen_address": "10.0.0.2:3366"}},
			},

			assertErr:     require.NoError,
			signalHandler: requireCallSignalHandler,
		},
		{
			name:                              "success - empty ovn tunnel address is kept",
			trustedClientCertificates:         []string{testcert.ClientCertificate},
			wantProvisionedClientCertificates: []string{testcert.ClientCertificate},
			wantKnownClientCertificates:       []string{},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerNames: []string{"server1", "server2"},
				ServerType:  api.ServerTypeIncus,
				ServicesConfig: map[string]any{
					"ovn": map[string]any{
						"enabled":        true,
						"database":       "tcp:10.0.0.1:6642",
						"tunnel_address": "",
					},
				},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"10.0.0.1",
											},
											Roles: []string{
												"management",
												"cluster",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"10.0.0.2",
											},
											Roles: []string{
												"management",
												"cluster",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			clientGetOSData:                api.OSData{},
			provisionerApply: []queue.Item[struct{}]{
				{}, // success
			},
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "server1", name: "ovn", config: map[string]any{"enabled": true, "database": "tcp:10.0.0.1:6642", "tunnel_address": ""}},
				{serverName: "server2", name: "ovn", config: map[string]any{"enabled": true, "database": "tcp:10.0.0.1:6642", "tunnel_address": ""}},
			},

			assertErr:     require.NoError,
			signalHandler: requireCallSignalHandler,
		},
		{
			name:                      "error - validation",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "", // invalid
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - repo.ExistsByName cluster already exists",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			repoExistsByName: true, // cluster with the same name already exists

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Cluster with name "one" already exists`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - repo.ExistsByName",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			repoExistsByNameErr: boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - serverSvc.GetByName",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Err: boom.Error,
				},
			},

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - server already part of cluster",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Cluster: new("cluster-foo"), // already part of cluster.
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Server "server1" is already part of cluster "cluster-foo"`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - server not in ready state",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusPending, // server not in ready state
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Server "server1" is not in ready state and can therefore not be used for clustering`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - server not in same update channel",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "testing", // channel does not match cluster's update channel
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Server "server1" update channel "testing" does not match channel requested for cluster "stable"`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - server requires update",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
							NeedsUpdate: new(true), // server requires update
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Server "server1" not ready to be clustered (needs update: true, needs reboot: false, in maintenance: not in maintenance)`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - server does not have incus application",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "operations-center", // not incus application
									Version: "1",
								},
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Server "server1" does not have application Incus`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - incus application version mismatch",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "2", // Incus application version mismatch
								},
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Incus version is not the same on all servers, found "1" and "2"`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - incus application name mismatch",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus-lts-7.0", // Incus application mismatch
									Version: "1",
								},
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Incus application is not the same on all servers, found "incus" and "incus-lts-7.0"`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - repo.Create",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientEnableClusterCertificate: "certificate",
			repoCreateErr:                  boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - server has wrong type",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeMigrationManager, // wrong type, incus expected.
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Server "server2" has type "migration-manager" but "incus" was expected`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - client.Ping",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientPingErr: boom.Error,

			wantRemovedClusters: []string{"one"},

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - client.Ping and repo.DeleteByName",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientPingErr:       boom.Error,
			repoDeleteByNameErr: errors.New("delete failed"), // Only logged, the error of the ping is returned.

			wantRemovedClusters: []string{"one"},

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - invalid os service config",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
				ServicesConfig: map[string]any{
					"lvm": []string{}, // invalid, not a map[string]any

				},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},

			wantRemovedClusters: []string{"one"},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Invalid configuration for OS service "lvm" of server "server1", the configuration is not an object`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - lvm enabled not bool",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
				ServicesConfig: map[string]any{
					"lvm": map[string]any{
						"enabled": "", // invalid, not bool
					},
				},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},

			wantRemovedClusters: []string{"one"},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Invalid configuration for OS service "lvm" of server "server1", "enabled" is not a bool`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - ovn tunnel address not string",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
				ServicesConfig: map[string]any{
					"ovn": map[string]any{
						"tunnel_address": 1, // invalid, not string
					},
				},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},

			wantRemovedClusters: []string{"one"},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Invalid configuration for OS service "ovn", "tunnel_address" is not a string`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - ovn tunnel address not assigned to any server",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
				ServicesConfig: map[string]any{
					"ovn": map[string]any{
						"tunnel_address": "10.0.0.1", // invalid, not assigned to a server
					},
				},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},

			wantRemovedClusters: []string{"one"},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Invalid configuration for OS service "ovn", the "tunnel_address" "10.0.0.1" is not assigned to a network interface with a role on any of the servers`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - linstor listen address not assigned to any server",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
				ServicesConfig: map[string]any{
					"linstor": map[string]any{
						"listen_address": "10.0.0.1:3366", // invalid, not assigned to a server
					},
				},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},

			wantRemovedClusters: []string{"one"},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Invalid configuration for OS service "linstor", the host of the "listen_address" "10.0.0.1:3366" is not assigned to a network interface with a role on any of the servers`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - invalid os service config",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
				ServicesConfig: map[string]any{
					"lvm": map[string]any{
						"enabled": true,
					},
				},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						ID:      2001, // invalid, server ID must not be > 2000 for LVM system_id.
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},

			wantRemovedClusters: []string{"one"},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `The OS service "lvm" can not be enabled on server "server1"`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - client.UpdateOSService",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
				ServicesConfig: map[string]any{
					"lvm": map[string]any{
						"enabled": true,
					},
				},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientUpdateOSServiceErr: boom.Error,
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "server1", name: "lvm", config: map[string]any{"enabled": true, "system_id": int64(0)}},
			},

			wantRemovedClusters: []string{"one"},

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - server without ip address on cluster interface",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{},
											Roles: []string{
												"cluster",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{},
											Roles: []string{
												"cluster",
											},
										},
									},
								},
							},
						},
					},
				},
			},

			wantRemovedClusters: []string{"one"},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `does not have an IP address on a network interface with the role "cluster" or "management"`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - client.SetServerConfig",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				// Server 1
				{
					Err: boom.Error,
				},
			},

			wantRemovedClusters: []string{"one"},

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - server without ip address on management interface",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{}, // no ip present on management interface
											Roles: []string{
												"management",
											},
										},
										"eth1": {
											Addresses: []string{
												"10.1.1.1",
											},
											Roles: []string{
												"cluster",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
										"eth1": {
											Addresses: []string{
												"10.1.1.1",
											},
											Roles: []string{
												"cluster",
											},
										},
									},
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
			},

			wantRemovedClusters: []string{"one"},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `does not have an IP address on a network interface with the role "management"`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - client.EnableCluster",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterErr: boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - client.GetClusterNodeNames",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			clientGetClusterNodeNamesErr:   boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - client.GetClusterJoinToken",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			clientGetClusterJoinTokenErr:   boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - client.JoinCluster",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			clientJoinClusterErr:           boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - serverSvc.GetByName - 2nd transaction",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Err: boom.Error,
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - server already part of cluster - 2nd transaction",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Cluster: new("cluster-foo"), // added to a cluster since the first check.
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Server "server1" was not part of a cluster, but is now part of "cluster-foo"`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - repo.Update",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			repoUpdateErr:                  boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - serverSvc.Update",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			serverSvcUpdateErr:             boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - client.GetOSData",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			clientGetOSDataErr:             boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - client.GetNodeSpecificConfigKeys",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate:     "certificate",
			clientGetNodeSpecificConfigKeysErr: boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                           "error - client.GetClusterMemberStatuses until timeout",
			clusterMembersOnlineTimeout:    50 * time.Millisecond,
			clusterMembersOnlineRetryDelay: time.Minute,
			trustedClientCertificates:      []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			clientGetClusterMemberStatuses: []memberStatusesCall{
				memberStatusesErr(domain.NewRetryableErr(boom.Error)),
			},

			assertErr:     requireClusterMembersOnlineTimeout("last error: boom!"),
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                           "error - cluster members not online before timeout",
			clusterMembersOnlineTimeout:    50 * time.Millisecond,
			clusterMembersOnlineRetryDelay: time.Minute,
			trustedClientCertificates:      []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			clientGetClusterMemberStatuses: []memberStatusesCall{
				memberStatuses(map[string]string{"server1": "Online", "server2": "Offline"}),
			},

			assertErr:     requireClusterMembersOnlineTimeout("last error: Cluster members not online: server2 (Offline)"),
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                           "error - status call cut off by the deadline keeps the previous diagnosis",
			clusterMembersOnlineTimeout:    50 * time.Millisecond,
			clusterMembersOnlineRetryDelay: 0,
			trustedClientCertificates:      []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			clientGetClusterMemberStatuses: []memberStatusesCall{
				memberStatuses(map[string]string{"server1": "Online", "server2": "Offline"}),
				memberStatusesUntilDeadline,
			},

			assertErr:     requireClusterMembersOnlineTimeout("last error: Cluster members not online: server2 (Offline)"),
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                           "error - request canceled while waiting for cluster members",
			clusterMembersOnlineTimeout:    time.Minute,
			clusterMembersOnlineRetryDelay: time.Minute,
			trustedClientCertificates:      []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			clientGetClusterMemberStatuses: []memberStatusesCall{
				memberStatusesCancelRequest,
			},

			assertErr:     requireClusterMembersOnlineCanceled,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - incusClient.GetCertificateFingerprints",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate:           "certificate",
			incusClientGetCertificateFingerprintsErr: boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                      "error - provisioner.Init",
			trustedClientCertificates: []string{testcert.ClientCertificate},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			provisionerInitErr:             boom.Error,

			// The cluster does already trust the certificate, since it has been
			// applied with the seed config of the servers, so it is not provisioned
			// a second time.
			incusClientGetCertificateFingerprints: []string{testcert.ClientCertificateFingerprint},
			wantProvisionedClientCertificates:     []string{},
			wantKnownClientCertificates:           []string{testcert.ClientCertificate},

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                              "error - provisioner.Apply",
			trustedClientCertificates:         []string{testcert.ClientCertificate},
			wantProvisionedClientCertificates: []string{testcert.ClientCertificate},
			wantKnownClientCertificates:       []string{},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			provisionerApply: []queue.Item[struct{}]{
				{
					Err: boom.Error,
				},
			},

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                              "error - provisioner.Apply - retry three times",
			trustedClientCertificates:         []string{testcert.ClientCertificate},
			wantProvisionedClientCertificates: []string{testcert.ClientCertificate},
			wantKnownClientCertificates:       []string{},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			provisionerApply: []queue.Item[struct{}]{
				{
					Err: domain.NewRetryableErr(boom.Error), // retryable error
				},
				{
					Err: domain.NewRetryableErr(boom.Error), // retryable error
				},
				{
					Err: domain.NewRetryableErr(boom.Error), // retryable error
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{},
			},

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                              "error - provisioner.Apply - retry - serverSvc.PollServer",
			trustedClientCertificates:         []string{testcert.ClientCertificate},
			wantProvisionedClientCertificates: []string{testcert.ClientCertificate},
			wantKnownClientCertificates:       []string{},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			provisionerApply: []queue.Item[struct{}]{
				{
					Err: domain.NewRetryableErr(boom.Error), // retryable error
				},
			},
			serverSvcPollServerErr: boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                              "error - provisioner.Apply - retry - serverSvc.GetAllWithFilter",
			trustedClientCertificates:         []string{testcert.ClientCertificate},
			wantProvisionedClientCertificates: []string{testcert.ClientCertificate},
			wantKnownClientCertificates:       []string{},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			provisionerApply: []queue.Item[struct{}]{
				{
					Err: domain.NewRetryableErr(boom.Error), // retryable error
				},
			},
			serverSvcGetAllWithFilterErr: boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                              "error - provisioner.Apply - retry - serverSvc.GetAllWithFilter - none nill certificate",
			trustedClientCertificates:         []string{testcert.ClientCertificate},
			wantProvisionedClientCertificates: []string{testcert.ClientCertificate},
			wantKnownClientCertificates:       []string{},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			provisionerApply: []queue.Item[struct{}]{
				{
					Err: domain.NewRetryableErr(boom.Error), // retryable error
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					ClusterCertificate: new("none nil"), // none nil certificate
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Cluster certificate is not nil after polling the server, but we expected a publicly valid certificate")
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                              "error - provisioner.Apply - retry - client.GetRemoteCertificate",
			trustedClientCertificates:         []string{testcert.ClientCertificate},
			wantProvisionedClientCertificates: []string{testcert.ClientCertificate},
			wantKnownClientCertificates:       []string{},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			provisionerApply: []queue.Item[struct{}]{
				{
					Err: domain.NewRetryableErr(boom.Error), // retryable error
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{},
			},
			clientGetRemoteCertificateErr: boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                              "error - provisioner.Apply - retry - serverSvc.SeedCertificate",
			trustedClientCertificates:         []string{testcert.ClientCertificate},
			wantProvisionedClientCertificates: []string{testcert.ClientCertificate},
			wantKnownClientCertificates:       []string{},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			provisionerApply: []queue.Item[struct{}]{
				{
					Err: domain.NewRetryableErr(boom.Error), // retryable error
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{},
			},
			provisionerSeedCertificateErr: boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                              "error - localArtifactRepo.CreateClusterArtifactFromPath",
			trustedClientCertificates:         []string{testcert.ClientCertificate},
			wantProvisionedClientCertificates: []string{testcert.ClientCertificate},
			wantKnownClientCertificates:       []string{},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			provisionerApply: []queue.Item[struct{}]{
				{}, // success
			},
			localArtifactRepoCreateClusterArtifactFromPathErr: boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                              "error - inventory syncer error",
			trustedClientCertificates:         []string{testcert.ClientCertificate},
			wantProvisionedClientCertificates: []string{testcert.ClientCertificate},
			wantKnownClientCertificates:       []string{},
			cluster: provisioning.Cluster{
				Name:        "one",
				ServerType:  api.ServerTypeIncus,
				ServerNames: []string{"server1", "server2"},
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
						OSData: api.OSData{
							Network: incusosapi.SystemNetwork{
								State: incusosapi.SystemNetworkState{
									Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
										"eth0": {
											Addresses: []string{
												"192.168.0.100",
											},
											Roles: []string{
												"management",
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server1",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
				{
					Value: &provisioning.Server{
						Name:    "server2",
						Type:    api.ServerTypeIncus,
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			clientSetServerConfig: []queue.Item[struct{}]{
				{}, // Server 1
				{}, // Server 2
			},
			clientEnableClusterCertificate: "certificate",
			provisionerApply: []queue.Item[struct{}]{
				{}, // success
			},
			inventorySyncerSyncClusterErr: boom.Error,

			assertErr:     require.NoError, // inventory syncer error is just logged and does not fail cluster creation.
			signalHandler: requireCallSignalHandler,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{
				HasIncusOSStateDirFunc: func() bool { return false },
			}, nil)

			requestCtx, cancelRequest := context.WithCancel(t.Context())
			defer cancelRequest()

			err := config.UpdateSecurity(t.Context(), system.SecurityPut{
				TrustedTLSClientCertificates: tc.trustedClientCertificates,
			})
			require.NoError(t, err)

			t.Cleanup(func() {
				config.InitTest(t, &envMock.EnvironmentMock{}, nil)
			})

			var gotRemovedClusters []string

			repo := &mock.ClusterRepoMock{
				ExistsByNameFunc: func(ctx context.Context, name string) (bool, error) {
					return tc.repoExistsByName, tc.repoExistsByNameErr
				},
				CreateFunc: func(ctx context.Context, in provisioning.Cluster) (int64, error) {
					return 0, tc.repoCreateErr
				},
				UpdateFunc: func(ctx context.Context, cluster provisioning.Cluster) error {
					return tc.repoUpdateErr
				},
				DeleteByNameFunc: func(ctx context.Context, name string) error {
					gotRemovedClusters = append(gotRemovedClusters, name)
					return tc.repoDeleteByNameErr
				},
			}

			localArtifactRepo := &mock.ClusterArtifactRepoMock{
				CreateClusterArtifactFromPathFunc: func(ctx context.Context, artifact provisioning.ClusterArtifact, path string, ignoredFiles []string) (int64, error) {
					return 0, tc.localArtifactRepoCreateClusterArtifactFromPathErr
				},
			}

			var gotOSServiceConfig []osServiceConfig

			client := &adapterMock.ClusterClientPortMock{
				PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
					return tc.clientPingErr
				},
				UpdateOSServiceFunc: func(ctx context.Context, server provisioning.Server, name string, config any) error {
					cfg, ok := config.(map[string]any)
					require.True(t, ok, "expect the service config to be a map")

					gotOSServiceConfig = append(gotOSServiceConfig, osServiceConfig{
						serverName: server.Name,
						name:       name,
						config:     maps.Clone(cfg),
					})

					return tc.clientUpdateOSServiceErr
				},
				SetServerConfigFunc: func(ctx context.Context, endpoint provisioning.Endpoint, config map[string]string) error {
					_, err := queue.Pop(t, &tc.clientSetServerConfig)
					return err
				},
				EnableClusterFunc: func(ctx context.Context, server provisioning.Server) (string, error) {
					return tc.clientEnableClusterCertificate, tc.clientEnableClusterErr
				},
				GetClusterNodeNamesFunc: func(ctx context.Context, endpoint provisioning.Endpoint) ([]string, error) {
					return []string{"one"}, tc.clientGetClusterNodeNamesErr
				},
				GetClusterJoinTokenFunc: func(ctx context.Context, endpoint provisioning.Endpoint, memberName string) (string, error) {
					return tc.clientGetClusterJoinToken, tc.clientGetClusterJoinTokenErr
				},
				JoinClusterFunc: func(ctx context.Context, server provisioning.Server, joinToken string, serverAddressOfClusterRole string, endpoint provisioning.Endpoint, config []api.ClusterMemberConfigKey) error {
					return tc.clientJoinClusterErr
				},
				GetOSDataFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (api.OSData, error) {
					return osDataOrDefault(tc.clientGetOSData), tc.clientGetOSDataErr
				},
				GetClusterMemberStatusesFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (map[string]string, error) {
					if tc.clientGetClusterMemberStatuses == nil {
						return allMembersOnline(tc.cluster.ServerNames), nil
					}

					require.NotEmpty(t, tc.clientGetClusterMemberStatuses, "unexpected call of GetClusterMemberStatuses")
					call := tc.clientGetClusterMemberStatuses[0]
					tc.clientGetClusterMemberStatuses = tc.clientGetClusterMemberStatuses[1:]

					return call(ctx, cancelRequest)
				},
				GetNodeSpecificConfigKeysFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (map[string]map[string]bool, error) {
					return nil, tc.clientGetNodeSpecificConfigKeysErr
				},
				GetRemoteCertificateFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (*x509.Certificate, error) {
					return &x509.Certificate{}, tc.clientGetRemoteCertificateErr
				},
				IncusClientFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (incusclient.InstanceServer, error) {
					return &adapterMock.InstanceServerMock{
						GetCertificateFingerprintsFunc: func() ([]string, error) {
							return tc.incusClientGetCertificateFingerprints, tc.incusClientGetCertificateFingerprintsErr
						},
					}, tc.clientIncusClientErr
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					server, err := queue.Pop(t, &tc.serverSvcGetByName)
					return server, err
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server, force bool, updateSystem bool, bmcConnectionTest bool) error {
					return tc.serverSvcUpdateErr
				},
				UpdateSystemUpdateFunc: func(ctx context.Context, name string, updateConfig provisioning.ServerSystemUpdate) error {
					return tc.serverSvcUpdateSystemUpdateErr
				},
				PollServerFunc: func(ctx context.Context, server provisioning.Server, updateServerConfiguration bool) error {
					return tc.serverSvcPollServerErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return tc.serverSvcGetAllWithFilter, tc.serverSvcGetAllWithFilterErr
				},
			}

			provisioner := &adapterMock.ClusterProvisioningPortMock{
				InitFunc: func(ctx context.Context, clusterName string, provisioningConfig provisioning.ClusterProvisioningConfig) (string, func() error, error) {
					require.Equal(t, tc.wantProvisionedClientCertificates, provisioningConfig.TrustedClientCertificates)
					require.Equal(t, tc.wantKnownClientCertificates, provisioningConfig.KnownTrustedClientCertificates)

					return "", func() error { return nil }, tc.provisionerInitErr
				},
				ApplyFunc: func(ctx context.Context, cluster provisioning.Cluster) error {
					_, err := queue.Pop(t, &tc.provisionerApply)
					return err
				},
				SeedCertificateFunc: func(ctx context.Context, clusterName string, certificate string) error {
					return tc.provisionerSeedCertificateErr
				},
			}

			inventorySyncer := &serviceMock.InventorySyncerMock{
				SyncClusterFunc: func(ctx context.Context, clusterName string) error {
					return tc.inventorySyncerSyncClusterErr
				},
			}

			oldClusterUpdateSignal := lifecycle.ClusterUpdateSignal
			lifecycle.ClusterUpdateSignal = signals.NewSync[lifecycle.ClusterUpdateMessage]()
			defer func() {
				lifecycle.ClusterUpdateSignal = oldClusterUpdateSignal
			}()

			clusterSvc := provisioningCluster.New(
				repo,
				localArtifactRepo,
				client,
				serverSvc,
				nil,
				map[domain.ResourceType]provisioning.InventorySyncer{domain.ResourceTypeImage: inventorySyncer},
				provisioner,
				nil,
				provisioningCluster.WithCreateRetryTimeout(0),
				provisioningCluster.WithCreateClusterConnectionTestTimeout(0),
				provisioningCluster.WithCreateClusterCertificateNotBeforeDelay(0),
				provisioningCluster.WithMeshTunnelInterfaceDetectionTimeout(tc.meshTunnelInterfaceDetectionTimeout),
				provisioningCluster.WithMeshTunnelInterfaceDetectionRetryDelay(0),
				provisioningCluster.WithClusterMembersOnlineTimeout(cmp.Or(tc.clusterMembersOnlineTimeout, time.Minute)),
				provisioningCluster.WithClusterMembersOnlineRetryDelay(tc.clusterMembersOnlineRetryDelay),
			)

			var signalHandlerCalled bool
			lifecycle.ClusterUpdateSignal.AddListener(tc.signalHandler(t, &signalHandlerCalled))

			// Run test
			_, err = clusterSvc.Create(requestCtx, tc.cluster)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantOSServiceConfig, gotOSServiceConfig, "expect the service config pushed to each server")
			require.Equal(t, tc.wantRemovedClusters, gotRemovedClusters, "expect the pending cluster record to be removed, if the creation fails before clustering is enabled")
			require.Empty(t, tc.clientSetServerConfig)
			require.Empty(t, tc.serverSvcGetByName)
			require.Empty(t, tc.provisionerApply)
			require.Empty(t, tc.clientGetClusterMemberStatuses, "expect all queued cluster member statuses to be consumed")
			require.True(t, signalHandlerCalled, "expected signal handler to called, but it was not OR no call was expected, but it got called")
		})
	}
}

// Not parallel, since it registers the transactor of all transactions.
func TestClusterService_Create_retry(t *testing.T) {
	// Setup
	config.InitTest(t, &envMock.EnvironmentMock{
		HasIncusOSStateDirFunc: func() bool { return false },
	}, nil)

	retrytx.Register(t)

	incusServer := func(id int64, name string) *provisioning.Server {
		server := readyServerForClustering(id, name)
		server.Type = api.ServerTypeIncus

		return server
	}

	serverSvcGetByName := []queue.Item[*provisioning.Server]{
		{Value: incusServer(1, "server1")},
		{Value: incusServer(2, "server2")},
		{Value: incusServer(1, "server1")},
		{Value: incusServer(2, "server2")},
	}

	repoCreateErrs := []queue.Item[struct{}]{
		{Err: errors.New("database is locked")},
		{},
	}

	repo := &mock.ClusterRepoMock{
		ExistsByNameFunc: func(ctx context.Context, name string) (bool, error) {
			return false, nil
		},
		CreateFunc: func(ctx context.Context, in provisioning.Cluster) (int64, error) {
			return 1, queue.PopErr(t, &repoCreateErrs)
		},
		DeleteByNameFunc: func(ctx context.Context, name string) error {
			return nil
		},
	}

	var gotPingedServers []string

	client := &adapterMock.ClusterClientPortMock{
		PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
			gotPingedServers = append(gotPingedServers, endpoint.GetName())
			return nil
		},
	}

	serverSvc := &serviceMock.ServerServiceMock{
		GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
			return queue.Pop(t, &serverSvcGetByName)
		},
	}

	clusterSvc := provisioningCluster.New(repo, nil, client, serverSvc, nil, nil, nil, nil)

	// Run test
	_, err := clusterSvc.Create(t.Context(), provisioning.Cluster{
		Name:          "one",
		ConnectionURL: "https://cluster.one:8443",
		ServerNames:   []string{"server1", "server2"},
		ServerType:    api.ServerTypeIncus,
		Channel:       "stable",
	})

	// Assert
	require.ErrorContains(t, err, `Server "server1" does not have an IP address`, "expect the creation to stop, since the servers have no network interface with a role")
	require.Equal(t, []string{"server1", "server2"}, gotPingedServers, "expect each server once, even if the transaction is retried")
	require.Empty(t, serverSvcGetByName, "expect the servers to be read again by the retried transaction")
	require.Empty(t, repoCreateErrs, "expect the transaction to be retried once")
}

type osServiceConfig struct {
	serverName string
	name       string
	config     any
}

func readyServerForClustering(id int64, name string) *provisioning.Server {
	return &provisioning.Server{
		ID:      id,
		Name:    name,
		Status:  api.ServerStatusReady,
		Channel: "stable",
		VersionData: api.ServerVersionData{
			NeedsUpdate:   new(false),
			NeedsReboot:   new(false),
			InMaintenance: new(api.NotInMaintenance),
			OS: api.OSVersionData{
				Name:    "os",
				Version: "1",
			},
			Applications: []api.ApplicationVersionData{
				{
					Name:    "incus",
					Version: "1",
				},
				{
					Name:    "incus-ceph",
					Version: "1",
				},
				{
					Name:    "incus-linstor",
					Version: "1",
				},
			},
		},
	}
}

func TestClusterService_AddServers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                                  string
		meshTunnelInterfaceDetectionTimeout   time.Duration
		argServerNames                        []string
		argSkipPostJoinOperations             bool
		argCopyServicesConfig                 bool
		repoGetByName                         *provisioning.Cluster
		repoGetByNameErr                      error
		serverSvcGetByName                    []queue.Item[*provisioning.Server]
		serverSvcGetAllWithFilter             provisioning.Servers
		serverSvcGetAllWithFilterErr          error
		clientGetOSServiceLVM                 []queue.Item[incusosapi.ServiceLVM]
		clientGetOSServiceISCSI               []queue.Item[incusosapi.ServiceISCSI]
		clientGetOSServiceMultipath           []queue.Item[incusosapi.ServiceMultipath]
		clientGetOSServiceNVME                []queue.Item[incusosapi.ServiceNVME]
		clientGetOSServiceCeph                []queue.Item[incusosapi.ServiceCeph]
		clientGetOSServiceLinstor             []queue.Item[incusosapi.ServiceLinstor]
		clientGetOSServiceOVN                 []queue.Item[incusosapi.ServiceOVN]
		clientUpdateOSServiceErrs             queue.Errs
		clientGetNetworkConfigErr             error
		clientIncusClientErr                  queue.Errs
		incusClientGetCluster                 *incusapi.Cluster
		incusClientGetClusterErr              error
		incusClientGetStoragePool             *incusapi.StoragePool
		incusClientGetStoragePoolErr          error
		incusClientGetNetwork                 *incusapi.Network
		incusClientGetNetworkErr              error
		incusClientCreateStoragePoolVolumeErr error
		clientGetClusterJoinTokenErr          error
		clientJoinClusterErr                  error
		clientGetOSData                       api.OSData
		clientGetOSDataQueue                  []queue.Item[api.OSData]
		clientGetOSDataErr                    error
		clientSetServerConfigErr              error
		serverSvcUpdateErr                    error
		serverSvcUpdateSystemUpdateErr        error

		serverSvcReconcileMeshTunnelLocalAddressErr error

		assertErr                   require.ErrorAssertionFunc
		wantOSServiceConfig         []osServiceConfig
		wantUpdateSystemUpdateCalls int
	}{
		{
			name:           "success",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
				// Before update.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster: &incusapi.Cluster{
				MemberConfig: []incusapi.ClusterMemberConfigKey{
					{
						Entity: "storage-pool",
						Name:   "local",
						Key:    "source",
					},
					{
						Entity: "network",
						Name:   "incusbr0",
						Key:    "nic",
					},
				},
			},
			incusClientGetStoragePool: &incusapi.StoragePool{
				StoragePoolPut: incusapi.StoragePoolPut{
					Config: incusapi.ConfigMap{
						"source": "incus",
					},
				},
			},
			incusClientGetNetwork: &incusapi.Network{
				NetworkPut: incusapi.NetworkPut{
					Config: incusapi.ConfigMap{
						"nic": "eth0",
					},
				},
			},

			assertErr:                   require.NoError,
			wantUpdateSystemUpdateCalls: 1,
		},
		{
			name:           "success - reconcile mesh tunnel local address fails",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
				// Before update.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster: &incusapi.Cluster{
				MemberConfig: []incusapi.ClusterMemberConfigKey{
					{
						Entity: "storage-pool",
						Name:   "local",
						Key:    "source",
					},
					{
						Entity: "network",
						Name:   "incusbr0",
						Key:    "nic",
					},
				},
			},
			incusClientGetStoragePool: &incusapi.StoragePool{
				StoragePoolPut: incusapi.StoragePoolPut{
					Config: incusapi.ConfigMap{
						"source": "incus",
					},
				},
			},
			incusClientGetNetwork: &incusapi.Network{
				NetworkPut: incusapi.NetworkPut{
					Config: incusapi.ConfigMap{
						"nic": "eth0",
					},
				},
			},

			serverSvcReconcileMeshTunnelLocalAddressErr: boom.Error,

			assertErr:                   require.NoError,
			wantUpdateSystemUpdateCalls: 1,
		},
		{
			name:                                "success - mesh tunnel interface only available after retry",
			meshTunnelInterfaceDetectionTimeout: time.Minute,
			argServerNames:                      []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
				// Before update.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster: &incusapi.Cluster{
				MemberConfig: []incusapi.ClusterMemberConfigKey{
					{
						Entity: "storage-pool",
						Name:   "local",
						Key:    "source",
					},
					{
						Entity: "network",
						Name:   "incusbr0",
						Key:    "nic",
					},
				},
			},
			incusClientGetStoragePool: &incusapi.StoragePool{
				StoragePoolPut: incusapi.StoragePoolPut{
					Config: incusapi.ConfigMap{
						"source": "incus",
					},
				},
			},
			incusClientGetNetwork: &incusapi.Network{
				NetworkPut: incusapi.NetworkPut{
					Config: incusapi.ConfigMap{
						"nic": "eth0",
					},
				},
			},

			clientGetOSDataQueue: []queue.Item[api.OSData]{
				// IncusOS is still reconfiguring networking, no interface has the
				// implicit "management"/"cluster" role assigned yet.
				{
					Value: api.OSData{
						Network: incusosapi.SystemNetwork{
							State: incusosapi.SystemNetworkState{
								Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
									"eth0": {},
								},
							},
						},
					},
				},
				{
					Value: defaultTestOSData,
				},
			},

			assertErr:                   require.NoError,
			wantUpdateSystemUpdateCalls: 1,
		},
		{
			name:           "error - no network interface for the internal mesh network",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
				// Before update.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster: &incusapi.Cluster{
				MemberConfig: []incusapi.ClusterMemberConfigKey{
					{
						Entity: "storage-pool",
						Name:   "local",
						Key:    "source",
					},
					{
						Entity: "network",
						Name:   "incusbr0",
						Key:    "nic",
					},
				},
			},
			incusClientGetStoragePool: &incusapi.StoragePool{
				StoragePoolPut: incusapi.StoragePoolPut{
					Config: incusapi.ConfigMap{
						"source": "incus",
					},
				},
			},
			incusClientGetNetwork: &incusapi.Network{
				NetworkPut: incusapi.NetworkPut{
					Config: incusapi.ConfigMap{
						"nic": "eth0",
					},
				},
			},

			clientGetOSData: api.OSData{
				Network: incusosapi.SystemNetwork{
					State: incusosapi.SystemNetworkState{
						Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
							"eth0": {},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Server "new": The server does not have a network interface with the role "cluster" or "management"`)
			},
			wantUpdateSystemUpdateCalls: 1,
		},
		{
			name:                      "success - skipPostJoinOperations",
			argServerNames:            []string{"new"},
			argSkipPostJoinOperations: true,
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
				// Before update.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster: &incusapi.Cluster{},

			assertErr:                   require.NoError,
			wantUpdateSystemUpdateCalls: 1,
		},

		{
			name:             "error - repo.GetByName",
			repoGetByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:           "error - no additional servers provided to join the cluster",
			argServerNames: []string{}, // no servers provided
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, "Empty list of servers provided to join the cluster")
			},
		},
		{
			name:                  "success - copyServicesConfig",
			argServerNames:        []string{"new-1", "new-2"},
			argCopyServicesConfig: true,
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{Value: readyServerForClustering(11, "new-1")},
				{Value: readyServerForClustering(12, "new-2")},
				// Before update.
				{Value: readyServerForClustering(11, "new-1")},
				{Value: readyServerForClustering(12, "new-2")},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					ID:      1,
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// Copy source: "one".
				{
					Value: incusosapi.ServiceLVM{
						State:  incusosapi.ServiceLVMState{VGs: []incusosapi.ServiceLVMVG{{VGName: "vg0"}}},
						Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 1},
					},
				},
				// Copy targets, current config: "new-1", "new-2".
				{Value: incusosapi.ServiceLVM{}},
				{Value: incusosapi.ServiceLVM{}},
				// Consistency check: "one" (reference), "new-1", "new-2".
				{Value: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 1}}},
				{Value: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 11}}},
				{Value: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 12}}},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				// Copy source: "one".
				{
					Value: incusosapi.ServiceISCSI{
						State: incusosapi.ServiceISCSIState{InitiatorName: "iqn.one"},
						Config: incusosapi.ServiceISCSIConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceISCSITarget{{Target: "iqn.target", Address: "10.0.0.1", Port: 3260}},
						},
					},
				},
				// Copy targets, current config: "new-1", "new-2".
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
				// Consistency check: "one" (reference), "new-1", "new-2".
				{Value: incusosapi.ServiceISCSI{Config: incusosapi.ServiceISCSIConfig{Enabled: true, Targets: []incusosapi.ServiceISCSITarget{{Target: "iqn.target", Address: "10.0.0.1", Port: 3260}}}}},
				{Value: incusosapi.ServiceISCSI{Config: incusosapi.ServiceISCSIConfig{Enabled: true, Targets: []incusosapi.ServiceISCSITarget{{Target: "iqn.target", Address: "10.0.0.1", Port: 3260}}}}},
				{Value: incusosapi.ServiceISCSI{Config: incusosapi.ServiceISCSIConfig{Enabled: true, Targets: []incusosapi.ServiceISCSITarget{{Target: "iqn.target", Address: "10.0.0.1", Port: 3260}}}}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// Copy source: "one".
				{
					Value: incusosapi.ServiceMultipath{
						State:  incusosapi.ServiceMultipathState{Devices: map[string]incusosapi.ServiceMultipathDevice{"dev": {Vendor: "vendor"}}},
						Config: incusosapi.ServiceMultipathConfig{Enabled: true, WWNs: []string{"wwn-1"}},
					},
				},
				// Copy targets, current config: "new-1", "new-2".
				{Value: incusosapi.ServiceMultipath{}},
				{Value: incusosapi.ServiceMultipath{}},
				// Consistency check: "one" (reference), "new-1", "new-2".
				{Value: incusosapi.ServiceMultipath{Config: incusosapi.ServiceMultipathConfig{Enabled: true, WWNs: []string{"wwn-1"}}}},
				{Value: incusosapi.ServiceMultipath{Config: incusosapi.ServiceMultipathConfig{Enabled: true, WWNs: []string{"wwn-1"}}}},
				{Value: incusosapi.ServiceMultipath{Config: incusosapi.ServiceMultipathConfig{Enabled: true, WWNs: []string{"wwn-1"}}}},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// Copy source: "one".
				{
					Value: incusosapi.ServiceNVME{
						State:  incusosapi.ServiceNVMEState{HostID: "host-id-one"},
						Config: incusosapi.ServiceNVMEConfig{Enabled: true},
					},
				},
				// Copy targets, current config: "new-1", "new-2".
				{Value: incusosapi.ServiceNVME{}},
				{Value: incusosapi.ServiceNVME{}},
				// Consistency check: "one" (reference), "new-1", "new-2".
				{Value: incusosapi.ServiceNVME{Config: incusosapi.ServiceNVMEConfig{Enabled: true}}},
				{Value: incusosapi.ServiceNVME{Config: incusosapi.ServiceNVMEConfig{Enabled: true}}},
				{Value: incusosapi.ServiceNVME{Config: incusosapi.ServiceNVMEConfig{Enabled: true}}},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				// Copy source: "one".
				{
					Value: incusosapi.ServiceCeph{
						State: incusosapi.ServiceCephState{FSID: "fsid-one"},
						Config: incusosapi.ServiceCephConfig{
							Enabled:  true,
							Clusters: map[string]incusosapi.ServiceCephCluster{"ceph": {FSID: "fsid", Monitors: []string{"10.0.0.1"}}},
						},
					},
				},
				// Copy targets, current config: "new-1", "new-2".
				{Value: incusosapi.ServiceCeph{}},
				{Value: incusosapi.ServiceCeph{}},
				// Consistency check: "one" (reference), "new-1", "new-2".
				{Value: incusosapi.ServiceCeph{Config: incusosapi.ServiceCephConfig{Enabled: true, Clusters: map[string]incusosapi.ServiceCephCluster{"ceph": {FSID: "fsid", Monitors: []string{"10.0.0.1"}}}}}},
				{Value: incusosapi.ServiceCeph{Config: incusosapi.ServiceCephConfig{Enabled: true, Clusters: map[string]incusosapi.ServiceCephCluster{"ceph": {FSID: "fsid", Monitors: []string{"10.0.0.1"}}}}}},
				{Value: incusosapi.ServiceCeph{Config: incusosapi.ServiceCephConfig{Enabled: true, Clusters: map[string]incusosapi.ServiceCephCluster{"ceph": {FSID: "fsid", Monitors: []string{"10.0.0.1"}}}}}},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				// Copy source: "one".
				{
					Value: incusosapi.ServiceLinstor{
						Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "[::]:3366"},
					},
				},
				// Copy targets, current config: "new-1", "new-2".
				{Value: incusosapi.ServiceLinstor{}},
				{Value: incusosapi.ServiceLinstor{}},
				// Consistency check: "one" (reference), "new-1", "new-2".
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "[::]:3366"}}},
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "[::]:3366"}}},
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "[::]:3366"}}},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				// Copy source: "one".
				{Value: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Enabled: true, Database: "ssl:[fd00::1]:6641", TunnelProtocol: "geneve"}}},
				// Copy targets, current config: "new-1", "new-2".
				{Value: incusosapi.ServiceOVN{}},
				{Value: incusosapi.ServiceOVN{}},
				// Consistency check: "one" (reference), "new-1", "new-2".
				{Value: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Enabled: true, Database: "ssl:[fd00::1]:6641", TunnelProtocol: "geneve"}}},
				{Value: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Enabled: true, Database: "ssl:[fd00::1]:6641", TunnelProtocol: "geneve"}}},
				{Value: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Enabled: true, Database: "ssl:[fd00::1]:6641", TunnelProtocol: "geneve"}}},
			},
			incusClientGetCluster: &incusapi.Cluster{},

			assertErr:                   require.NoError,
			wantUpdateSystemUpdateCalls: 2,
			// The state of the source server is never copied and the LVM system_id is
			// derived from the ID of the respective target server.
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new-1", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 11}}},
				{serverName: "new-1", name: "iscsi", config: incusosapi.ServiceISCSI{Config: incusosapi.ServiceISCSIConfig{
					Enabled: true,
					Targets: []incusosapi.ServiceISCSITarget{{Target: "iqn.target", Address: "10.0.0.1", Port: 3260}},
				}}},
				{serverName: "new-1", name: "multipath", config: incusosapi.ServiceMultipath{Config: incusosapi.ServiceMultipathConfig{Enabled: true, WWNs: []string{"wwn-1"}}}},
				{serverName: "new-1", name: "nvme", config: incusosapi.ServiceNVME{Config: incusosapi.ServiceNVMEConfig{Enabled: true}}},
				{serverName: "new-1", name: "ceph", config: incusosapi.ServiceCeph{Config: incusosapi.ServiceCephConfig{
					Enabled:  true,
					Clusters: map[string]incusosapi.ServiceCephCluster{"ceph": {FSID: "fsid", Monitors: []string{"10.0.0.1"}}},
				}}},
				{serverName: "new-1", name: "linstor", config: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "[::]:3366"}}},
				{serverName: "new-1", name: "ovn", config: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Enabled: true, Database: "ssl:[fd00::1]:6641", TunnelProtocol: "geneve"}}},
				{serverName: "new-2", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 12}}},
				{serverName: "new-2", name: "iscsi", config: incusosapi.ServiceISCSI{Config: incusosapi.ServiceISCSIConfig{
					Enabled: true,
					Targets: []incusosapi.ServiceISCSITarget{{Target: "iqn.target", Address: "10.0.0.1", Port: 3260}},
				}}},
				{serverName: "new-2", name: "multipath", config: incusosapi.ServiceMultipath{Config: incusosapi.ServiceMultipathConfig{Enabled: true, WWNs: []string{"wwn-1"}}}},
				{serverName: "new-2", name: "nvme", config: incusosapi.ServiceNVME{Config: incusosapi.ServiceNVMEConfig{Enabled: true}}},
				{serverName: "new-2", name: "ceph", config: incusosapi.ServiceCeph{Config: incusosapi.ServiceCephConfig{
					Enabled:  true,
					Clusters: map[string]incusosapi.ServiceCephCluster{"ceph": {FSID: "fsid", Monitors: []string{"10.0.0.1"}}},
				}}},
				{serverName: "new-2", name: "linstor", config: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "[::]:3366"}}},
				{serverName: "new-2", name: "ovn", config: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Enabled: true, Database: "ssl:[fd00::1]:6641", TunnelProtocol: "geneve"}}},
			},
		},
		{
			name:                  "success - copyServicesConfig - lvm disabled on source",
			argServerNames:        []string{"new"},
			argCopyServicesConfig: true,
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{Value: readyServerForClustering(11, "new")},
				// Before update.
				{Value: readyServerForClustering(11, "new")},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					ID:      1,
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// Copy source: "one". A disabled LVM service does not get a system_id
				// assigned, the system_id of the source server is never copied over.
				{Value: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: false, SystemID: 1}}},
				// Copy target, current config: "new".
				{Value: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: false, SystemID: 91}}},
				// Consistency check: "one" (reference), "new".
				{Value: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: false}}},
				{Value: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: false}}},
			},
			incusClientGetCluster: &incusapi.Cluster{},

			assertErr:                   require.NoError,
			wantUpdateSystemUpdateCalls: 1,
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: false, SystemID: 91}}},
				{serverName: "new", name: "iscsi", config: incusosapi.ServiceISCSI{}},
				{serverName: "new", name: "multipath", config: incusosapi.ServiceMultipath{}},
				{serverName: "new", name: "nvme", config: incusosapi.ServiceNVME{}},
				{serverName: "new", name: "ceph", config: incusosapi.ServiceCeph{}},
				{serverName: "new", name: "linstor", config: incusosapi.ServiceLinstor{}},
				{serverName: "new", name: "ovn", config: incusosapi.ServiceOVN{}},
			},
		},
		{
			name:                  "error - copyServicesConfig - undone if the consistency check fails",
			argServerNames:        []string{"new"},
			argCopyServicesConfig: true,
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{Value: readyServerForClustering(11, "new")},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					ID:      1,
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// Copy source: "one".
				{Value: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 1}}},
				// Copy target, current config: "new".
				{Value: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{SystemID: 91}}},
				// Consistency check: "one" (reference), "new" with a conflicting system_id.
				{Value: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 1}}},
				{Value: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 1}}},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				// Copy source: "one".
				{Value: incusosapi.ServiceISCSI{}},
				// Copy target, current config: "new".
				{Value: incusosapi.ServiceISCSI{Config: incusosapi.ServiceISCSIConfig{Targets: []incusosapi.ServiceISCSITarget{{Target: "iqn.current"}}}}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// Copy source: "one".
				{Value: incusosapi.ServiceMultipath{}},
				// Copy target, current config: "new".
				{Value: incusosapi.ServiceMultipath{Config: incusosapi.ServiceMultipathConfig{WWNs: []string{"wwn-current"}}}},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// Copy source: "one".
				{Value: incusosapi.ServiceNVME{}},
				// Copy target, current config: "new".
				{Value: incusosapi.ServiceNVME{}},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				// Copy source: "one".
				{Value: incusosapi.ServiceCeph{}},
				// Copy target, current config: "new".
				{Value: incusosapi.ServiceCeph{Config: incusosapi.ServiceCephConfig{Clusters: map[string]incusosapi.ServiceCephCluster{"current": {FSID: "fsid-current"}}}}},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				// Copy source: "one".
				{Value: incusosapi.ServiceLinstor{}},
				// Copy target, current config: "new".
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{ListenAddress: "[::]:3366"}}},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				// Copy source: "one".
				{Value: incusosapi.ServiceOVN{}},
				// Copy target, current config: "new".
				{Value: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Database: "ssl:[fd00::1]:6641"}}},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, "Server configuration is inconsistent")
			},
			// The server does not join the cluster, so the copied services config is
			// restored in reverse order to not leave the server attached to the
			// storage of the cluster.
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 11}}},
				{serverName: "new", name: "iscsi", config: incusosapi.ServiceISCSI{}},
				{serverName: "new", name: "multipath", config: incusosapi.ServiceMultipath{}},
				{serverName: "new", name: "nvme", config: incusosapi.ServiceNVME{}},
				{serverName: "new", name: "ceph", config: incusosapi.ServiceCeph{}},
				{serverName: "new", name: "linstor", config: incusosapi.ServiceLinstor{}},
				{serverName: "new", name: "ovn", config: incusosapi.ServiceOVN{}},
				{serverName: "new", name: "ovn", config: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Database: "ssl:[fd00::1]:6641"}}},
				{serverName: "new", name: "linstor", config: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{ListenAddress: "[::]:3366"}}},
				{serverName: "new", name: "ceph", config: incusosapi.ServiceCeph{Config: incusosapi.ServiceCephConfig{Clusters: map[string]incusosapi.ServiceCephCluster{"current": {FSID: "fsid-current"}}}}},
				{serverName: "new", name: "nvme", config: incusosapi.ServiceNVME{}},
				{serverName: "new", name: "multipath", config: incusosapi.ServiceMultipath{Config: incusosapi.ServiceMultipathConfig{WWNs: []string{"wwn-current"}}}},
				{serverName: "new", name: "iscsi", config: incusosapi.ServiceISCSI{Config: incusosapi.ServiceISCSIConfig{Targets: []incusosapi.ServiceISCSITarget{{Target: "iqn.current"}}}}},
				{serverName: "new", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{SystemID: 91}}},
			},
		},
		{
			name:                  "error - copyServicesConfig - lvm enabled with server ID > 2000",
			argServerNames:        []string{"new"},
			argCopyServicesConfig: true,
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{Value: readyServerForClustering(2001, "new")},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					ID:      1,
					Name:    "one",
					Cluster: new("cluster"),
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// Copy source: "one".
				{Value: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 1}}},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, "can not enable LVM on servers with internal ID > 2000")
			},
		},
		{
			name:                  "error - copyServicesConfig - client.GetOSServiceLVM",
			argServerNames:        []string{"new"},
			argCopyServicesConfig: true,
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{Value: readyServerForClustering(11, "new")},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					ID:      1,
					Name:    "one",
					Cluster: new("cluster"),
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// Copy source: "one".
				{Err: boom.Error},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:                  "error - copyServicesConfig - client.UpdateOSService",
			argServerNames:        []string{"new"},
			argCopyServicesConfig: true,
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{Value: readyServerForClustering(11, "new")},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					ID:      1,
					Name:    "one",
					Cluster: new("cluster"),
				},
			},
			clientUpdateOSServiceErrs: queue.Errs{boom.Error},

			assertErr: boom.ErrorIs,
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new", name: "lvm", config: incusosapi.ServiceLVM{}},
			},
		},
		{
			name:           "error - cluster without any servers",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{Value: readyServerForClustering(11, "new")},
			},
			serverSvcGetAllWithFilter: nil,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Cluster "cluster" does not have any servers`)
			},
		},
		{
			name:           "error - serverSvc.GetByName",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:           "error - additional server already clustered",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Cluster: new("some-cluster"), // server already clustered
						Status:  api.ServerStatusOffline,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(true),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Server "new" is already part of cluster "some-cluster"`)
			},
		},
		{
			name:           "error - additional server wrong state",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusOffline, // invalid
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(true),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Server "new" is not in ready state and can therefore not be used for clustering`)
			},
		},
		{
			name:           "error - additional server wrong update channel",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "invalid", // mismatch
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(true),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Server "new" update channel "invalid" does not match channel requested for cluster "stable"`)
			},
		},
		{
			name:           "error - additional server needs update",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(true), // needs update
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Server "new" not ready to be clustered`)
			},
		},
		{
			name:           "error - additional server without incus",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "operations-center", // not incus
									Version: "1",
								},
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Server "new" does not have application Incus`)
			},
		},
		{
			name:           "error - checkClusteringServerConsistency",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilterErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:           "error - checkClusteringServerConsistency",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfigErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:           "error - checkClusteringServerConsistency - version mismatch",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "2", // version mismatch
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, "Server configuration is inconsistent: OS version mismatch")
			},
		},
		{
			name:           "error - client.IncusClient - 1st",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientIncusClientErr: queue.Errs{
				boom.Error,
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:           "error - incusClient.GetCluster",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetClusterErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:           "error - incusClient.GetStoragePool",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster: &incusapi.Cluster{
				MemberConfig: []incusapi.ClusterMemberConfigKey{
					{
						Entity: "storage-pool",
						Name:   "local",
						Key:    "source",
					},
				},
			},
			incusClientGetStoragePoolErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:           "error - incusClient.GetNetwork",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster: &incusapi.Cluster{
				MemberConfig: []incusapi.ClusterMemberConfigKey{
					{
						Entity: "network",
						Name:   "incusbr0",
						Key:    "nic",
					},
				},
			},
			incusClientGetStoragePool: &incusapi.StoragePool{
				StoragePoolPut: incusapi.StoragePoolPut{
					Config: incusapi.ConfigMap{
						"source": "incus",
					},
				},
			},
			incusClientGetNetworkErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:           "error - client.GetClusterJoinToken",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster:        &incusapi.Cluster{},
			clientGetClusterJoinTokenErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:           "error - client.JoinCluster",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster: &incusapi.Cluster{},
			clientJoinClusterErr:  boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:           "error - serverSvc.GetByName - 2nd",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
				// Before update.
				{
					Err: boom.Error,
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster: &incusapi.Cluster{},

			assertErr: boom.ErrorIs,
		},
		{
			name:           "error - serverSvc.GetByName - already clustered",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
				// Before update.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Cluster: new("some-cluster"), // already clustered
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster: &incusapi.Cluster{},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, "was not part of a cluster, but is now part of")
			},
		},
		{
			name:           "error - serverSvc.Update",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
				// Before update.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster: &incusapi.Cluster{},
			serverSvcUpdateErr:    boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:           "error - serverSvc.UpdateSystemUpdate - all servers are tried",
			argServerNames: []string{"new-1", "new-2"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{Value: readyServerForClustering(11, "new-1")},
				{Value: readyServerForClustering(12, "new-2")},
				// Before update.
				{Value: readyServerForClustering(11, "new-1")},
				{Value: readyServerForClustering(12, "new-2")},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster:          &incusapi.Cluster{},
			serverSvcUpdateSystemUpdateErr: boom.Error,

			assertErr:                   boom.ErrorIs,
			wantUpdateSystemUpdateCalls: 2,
		},
		{
			name:           "error - server joined a cluster meanwhile",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{Value: readyServerForClustering(11, "new")},
				// Before update.
				{
					Value: func() *provisioning.Server {
						server := readyServerForClustering(11, "new")
						server.Cluster = new("other")

						return server
					}(),
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster: &incusapi.Cluster{},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
				require.ErrorContains(tt, err, `Server "new" was not part of a cluster, but is now part of "other"`, a...)
			},
		},
		{
			name:           "error - client.GetOSData",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
				// Before update.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster: &incusapi.Cluster{},
			clientGetOSDataErr:    boom.Error,

			assertErr:                   boom.ErrorIs,
			wantUpdateSystemUpdateCalls: 1,
		},
		{
			name:           "error - client.IncusClient - 2nd",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
				// Before update.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster: &incusapi.Cluster{},
			clientIncusClientErr: queue.Errs{
				nil,
				boom.Error,
			},

			assertErr:                   boom.ErrorIs,
			wantUpdateSystemUpdateCalls: 1,
		},
		{
			name:           "error - incusClient.CreateStoragePoolVolume",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
				// Before update.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster:                 &incusapi.Cluster{},
			incusClientCreateStoragePoolVolumeErr: boom.Error,

			assertErr:                   boom.ErrorIs,
			wantUpdateSystemUpdateCalls: 1,
		},
		{
			name:           "error - client.SetServerConfig",
			argServerNames: []string{"new"},
			repoGetByName: &provisioning.Cluster{
				Name:    "cluster",
				Channel: "stable",
			},
			serverSvcGetByName: []queue.Item[*provisioning.Server]{
				// Pre check validation.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
				// Before update.
				{
					Value: &provisioning.Server{
						Name:    "new",
						Status:  api.ServerStatusReady,
						Channel: "stable",
						VersionData: api.ServerVersionData{
							NeedsUpdate:   new(false),
							NeedsReboot:   new(false),
							InMaintenance: new(api.NotInMaintenance),
							OS: api.OSVersionData{
								Name:    "os",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
								{
									Name:    "incus-ceph",
									Version: "1",
								},
								{
									Name:    "incus-linstor",
									Version: "1",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:    "one",
					Cluster: new("cluster"),
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Name:    "os",
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			incusClientGetCluster:    &incusapi.Cluster{},
			clientSetServerConfigErr: boom.Error,

			assertErr:                   boom.ErrorIs,
			wantUpdateSystemUpdateCalls: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
			}

			var gotOSServiceConfig []osServiceConfig

			var incusClient *adapterMock.InstanceServerMock

			incusClient = &adapterMock.InstanceServerMock{
				GetClusterFunc: func() (*incusapi.Cluster, string, error) {
					return tc.incusClientGetCluster, "", tc.incusClientGetClusterErr
				},
				UseTargetFunc: func(name string) incusclient.InstanceServer {
					return incusClient
				},
				GetStoragePoolFunc: func(name string) (*incusapi.StoragePool, string, error) {
					return tc.incusClientGetStoragePool, "", tc.incusClientGetStoragePoolErr
				},
				GetNetworkFunc: func(name string) (*incusapi.Network, string, error) {
					return tc.incusClientGetNetwork, "", tc.incusClientGetNetworkErr
				},
				CreateStoragePoolVolumeFunc: func(pool string, volume incusapi.StorageVolumesPost) error {
					return tc.incusClientCreateStoragePoolVolumeErr
				},
			}

			client := &adapterMock.ClusterClientPortMock{
				GetNetworkConfigFunc: func(ctx context.Context, server provisioning.Server) (provisioning.ServerSystemNetwork, error) {
					return incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{},
					}, tc.clientGetNetworkConfigErr
				},
				GetStorageConfigFunc: func(ctx context.Context, server provisioning.Server) (provisioning.ServerSystemStorage, error) {
					return provisioning.ServerSystemStorage{}, nil
				},
				GetOSServiceLVMFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceLVM, error) {
					if len(tc.clientGetOSServiceLVM) == 0 {
						return incusosapi.ServiceLVM{}, nil
					}

					return queue.Pop(t, &tc.clientGetOSServiceLVM)
				},
				GetOSServiceISCSIFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceISCSI, error) {
					if len(tc.clientGetOSServiceISCSI) == 0 {
						return incusosapi.ServiceISCSI{}, nil
					}

					return queue.Pop(t, &tc.clientGetOSServiceISCSI)
				},
				GetOSServiceMultipathFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceMultipath, error) {
					if len(tc.clientGetOSServiceMultipath) == 0 {
						return incusosapi.ServiceMultipath{}, nil
					}

					return queue.Pop(t, &tc.clientGetOSServiceMultipath)
				},
				GetOSServiceNVMEFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceNVME, error) {
					if len(tc.clientGetOSServiceNVME) == 0 {
						return incusosapi.ServiceNVME{}, nil
					}

					return queue.Pop(t, &tc.clientGetOSServiceNVME)
				},
				GetOSServiceCephFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceCeph, error) {
					if len(tc.clientGetOSServiceCeph) == 0 {
						return incusosapi.ServiceCeph{}, nil
					}

					return queue.Pop(t, &tc.clientGetOSServiceCeph)
				},
				GetOSServiceLinstorFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceLinstor, error) {
					if len(tc.clientGetOSServiceLinstor) == 0 {
						return incusosapi.ServiceLinstor{}, nil
					}

					return queue.Pop(t, &tc.clientGetOSServiceLinstor)
				},
				GetOSServiceOVNFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceOVN, error) {
					if len(tc.clientGetOSServiceOVN) == 0 {
						return incusosapi.ServiceOVN{}, nil
					}

					return queue.Pop(t, &tc.clientGetOSServiceOVN)
				},
				UpdateOSServiceFunc: func(ctx context.Context, server provisioning.Server, name string, config any) error {
					gotOSServiceConfig = append(gotOSServiceConfig, osServiceConfig{
						serverName: server.Name,
						name:       name,
						config:     config,
					})

					return tc.clientUpdateOSServiceErrs.PopOrNil(t)
				},
				IncusClientFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (incusclient.InstanceServer, error) {
					return incusClient, tc.clientIncusClientErr.PopOrNil(t)
				},
				GetClusterJoinTokenFunc: func(ctx context.Context, endpoint provisioning.Endpoint, memberName string) (string, error) {
					return "", tc.clientGetClusterJoinTokenErr
				},
				JoinClusterFunc: func(ctx context.Context, server provisioning.Server, joinToken, serverAddressOfClusterRole string, endpoint provisioning.Endpoint, config []api.ClusterMemberConfigKey) error {
					return tc.clientJoinClusterErr
				},
				GetOSDataFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (api.OSData, error) {
					if len(tc.clientGetOSDataQueue) > 0 {
						return queue.PopRetainLast(t, &tc.clientGetOSDataQueue)
					}

					return osDataOrDefault(tc.clientGetOSData), tc.clientGetOSDataErr
				},
				SetServerConfigFunc: func(ctx context.Context, endpoint provisioning.Endpoint, config map[string]string) error {
					return tc.clientSetServerConfigErr
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return queue.Pop(t, &tc.serverSvcGetByName)
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return tc.serverSvcGetAllWithFilter, tc.serverSvcGetAllWithFilterErr
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server, force, updateSystem, bmcConnectionTest bool) error {
					require.False(t, updateSystem, "the update channel must not be set inside of the transaction")

					return tc.serverSvcUpdateErr
				},
				UpdateSystemUpdateFunc: func(ctx context.Context, name string, updateConfig provisioning.ServerSystemUpdate) error {
					require.False(t, transaction.IsActive(ctx), "the update channel must be set outside of the transaction")
					require.Equal(t, tc.repoGetByName.Channel, updateConfig.Config.Channel, "the servers must follow the update channel of the cluster")

					return tc.serverSvcUpdateSystemUpdateErr
				},
				ReconcileMeshTunnelLocalAddressFunc: func(ctx context.Context, server provisioning.Server) error {
					return tc.serverSvcReconcileMeshTunnelLocalAddressErr
				},
			}

			clusterSvc := provisioningCluster.New(
				repo,
				nil,
				client,
				serverSvc,
				nil,
				nil,
				nil,
				nil,
				provisioningCluster.WithMeshTunnelInterfaceDetectionTimeout(tc.meshTunnelInterfaceDetectionTimeout),
				provisioningCluster.WithMeshTunnelInterfaceDetectionRetryDelay(0),
			)

			// Run test
			err := clusterSvc.AddServers(t.Context(), "cluster", tc.argServerNames, tc.argSkipPostJoinOperations, tc.argCopyServicesConfig)

			// Assert
			tc.assertErr(t, err)

			require.Equal(t, tc.wantOSServiceConfig, gotOSServiceConfig)
			require.Len(t, serverSvc.UpdateSystemUpdateCalls(), tc.wantUpdateSystemUpdateCalls, "the update channel must be set once for each server, which joined the cluster")

			require.Empty(t, tc.serverSvcGetByName)
			require.Empty(t, tc.clientIncusClientErr)
			require.Empty(t, tc.clientGetOSServiceLVM)
			require.Empty(t, tc.clientGetOSServiceISCSI)
			require.Empty(t, tc.clientGetOSServiceMultipath)
			require.Empty(t, tc.clientGetOSServiceNVME)
			require.Empty(t, tc.clientGetOSServiceCeph)
			require.Empty(t, tc.clientGetOSServiceLinstor)
			require.Empty(t, tc.clientGetOSServiceOVN)
			require.Empty(t, tc.clientUpdateOSServiceErrs)
		})
	}
}

func TestClusterService_copyServicesConfigFromClusterMember(t *testing.T) {
	t.Parallel()

	servicesApplications := []api.ApplicationVersionData{
		{Name: "incus", Version: "1"},
		{Name: "incus-ceph", Version: "1"},
		{Name: "incus-linstor", Version: "1"},
	}

	targetServer := func(id int64, name string) provisioning.Server {
		return provisioning.Server{
			ID:          id,
			Name:        name,
			VersionData: api.ServerVersionData{Applications: servicesApplications},
		}
	}

	sourceServer := provisioning.Server{
		ID:          1,
		Name:        "one",
		VersionData: api.ServerVersionData{Applications: servicesApplications},
		OSData: api.OSData{
			Network: incusosapi.SystemNetwork{
				State: incusosapi.SystemNetworkState{
					Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
						"eth0": {
							Addresses: []string{"10.0.0.1"},
							Roles:     []string{"cluster"},
						},
					},
				},
			},
		},
	}

	// Services config, which is already present on the target servers before the
	// copy. It is restored, if the copy needs to be undone.
	currentLVM := func(systemID int) incusosapi.ServiceLVM {
		return incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{SystemID: systemID}}
	}

	currentISCSI := func(serverName string) incusosapi.ServiceISCSI {
		return incusosapi.ServiceISCSI{Config: incusosapi.ServiceISCSIConfig{Targets: []incusosapi.ServiceISCSITarget{{Target: "iqn.current." + serverName}}}}
	}

	currentMultipath := func(serverName string) incusosapi.ServiceMultipath {
		return incusosapi.ServiceMultipath{Config: incusosapi.ServiceMultipathConfig{WWNs: []string{"wwn-current-" + serverName}}}
	}

	currentNVME := incusosapi.ServiceNVME{}

	currentCeph := func(serverName string) incusosapi.ServiceCeph {
		return incusosapi.ServiceCeph{Config: incusosapi.ServiceCephConfig{Clusters: map[string]incusosapi.ServiceCephCluster{"current": {FSID: "fsid-current-" + serverName}}}}
	}

	currentLinstor := incusosapi.ServiceLinstor{}

	currentOVN := incusosapi.ServiceOVN{}

	serverWithClusterRoleAddress := func(id int64, name string, address string) provisioning.Server {
		return provisioning.Server{
			ID:          id,
			Name:        name,
			VersionData: api.ServerVersionData{Applications: servicesApplications},
			OSData: api.OSData{
				Network: incusosapi.SystemNetwork{
					State: incusosapi.SystemNetworkState{
						Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
							"eth0": {
								Addresses: []string{address},
								Roles:     []string{"cluster"},
							},
						},
					},
				},
			},
		}
	}

	tests := []struct {
		name                        string
		sourceServer                *provisioning.Server
		targetServers               []provisioning.Server
		clientGetOSServiceLVM       []queue.Item[incusosapi.ServiceLVM]
		clientGetOSServiceISCSI     []queue.Item[incusosapi.ServiceISCSI]
		clientGetOSServiceMultipath []queue.Item[incusosapi.ServiceMultipath]
		clientGetOSServiceNVME      []queue.Item[incusosapi.ServiceNVME]
		clientGetOSServiceCeph      []queue.Item[incusosapi.ServiceCeph]
		clientGetOSServiceLinstor   []queue.Item[incusosapi.ServiceLinstor]
		clientGetOSServiceOVN       []queue.Item[incusosapi.ServiceOVN]
		clientUpdateOSServiceErrs   queue.Errs

		assertErr           require.ErrorAssertionFunc
		wantOSServiceConfig []osServiceConfig
	}{
		{
			name: "success",
			targetServers: []provisioning.Server{
				targetServer(11, "new-1"),
				targetServer(12, "new-2"),
			},
			// The services config is read from the source server exactly once,
			// independent of the number of target servers. The current config of the
			// target servers is read to be able to undo the copy.
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{
					Value: incusosapi.ServiceLVM{
						State:  incusosapi.ServiceLVMState{VGs: []incusosapi.ServiceLVMVG{{VGName: "vg0"}}},
						Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 1},
					},
				},
				{Value: currentLVM(91)},
				{Value: currentLVM(92)},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{
					Value: incusosapi.ServiceISCSI{
						State: incusosapi.ServiceISCSIState{InitiatorName: "iqn.one"},
						Config: incusosapi.ServiceISCSIConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceISCSITarget{{Target: "iqn.target", Address: "10.0.0.1", Port: 3260}},
						},
					},
				},
				{Value: currentISCSI("new-1")},
				{Value: currentISCSI("new-2")},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{
					Value: incusosapi.ServiceMultipath{
						State:  incusosapi.ServiceMultipathState{Devices: map[string]incusosapi.ServiceMultipathDevice{"dev": {Vendor: "vendor"}}},
						Config: incusosapi.ServiceMultipathConfig{Enabled: true, WWNs: []string{"wwn-1"}},
					},
				},
				{Value: currentMultipath("new-1")},
				{Value: currentMultipath("new-2")},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{
					Value: incusosapi.ServiceNVME{
						State:  incusosapi.ServiceNVMEState{HostID: "host-id-one"},
						Config: incusosapi.ServiceNVMEConfig{Enabled: true},
					},
				},
				{Value: currentNVME},
				{Value: currentNVME},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{
					Value: incusosapi.ServiceCeph{
						State: incusosapi.ServiceCephState{FSID: "fsid-one"},
						Config: incusosapi.ServiceCephConfig{
							Enabled:  true,
							Clusters: map[string]incusosapi.ServiceCephCluster{"ceph": {FSID: "fsid", Monitors: []string{"10.0.0.1"}}},
						},
					},
				},
				{Value: currentCeph("new-1")},
				{Value: currentCeph("new-2")},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{
					Value: incusosapi.ServiceLinstor{
						State:  incusosapi.ServiceLinstorState{},
						Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "[::]:3366"},
					},
				},
				{Value: currentLinstor},
				{Value: currentLinstor},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: currentOVN},
				{Value: currentOVN},
			},

			assertErr: require.NoError,
			// The state of the source server is never copied and the LVM system_id is
			// derived from the ID of the respective target server.
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new-1", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 11}}},
				{serverName: "new-1", name: "iscsi", config: incusosapi.ServiceISCSI{Config: incusosapi.ServiceISCSIConfig{
					Enabled: true,
					Targets: []incusosapi.ServiceISCSITarget{{Target: "iqn.target", Address: "10.0.0.1", Port: 3260}},
				}}},
				{serverName: "new-1", name: "multipath", config: incusosapi.ServiceMultipath{Config: incusosapi.ServiceMultipathConfig{Enabled: true, WWNs: []string{"wwn-1"}}}},
				{serverName: "new-1", name: "nvme", config: incusosapi.ServiceNVME{Config: incusosapi.ServiceNVMEConfig{Enabled: true}}},
				{serverName: "new-1", name: "ceph", config: incusosapi.ServiceCeph{Config: incusosapi.ServiceCephConfig{
					Enabled:  true,
					Clusters: map[string]incusosapi.ServiceCephCluster{"ceph": {FSID: "fsid", Monitors: []string{"10.0.0.1"}}},
				}}},
				{serverName: "new-1", name: "linstor", config: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "[::]:3366"}}},
				{serverName: "new-1", name: "ovn", config: incusosapi.ServiceOVN{}},
				{serverName: "new-2", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 12}}},
				{serverName: "new-2", name: "iscsi", config: incusosapi.ServiceISCSI{Config: incusosapi.ServiceISCSIConfig{
					Enabled: true,
					Targets: []incusosapi.ServiceISCSITarget{{Target: "iqn.target", Address: "10.0.0.1", Port: 3260}},
				}}},
				{serverName: "new-2", name: "multipath", config: incusosapi.ServiceMultipath{Config: incusosapi.ServiceMultipathConfig{Enabled: true, WWNs: []string{"wwn-1"}}}},
				{serverName: "new-2", name: "nvme", config: incusosapi.ServiceNVME{Config: incusosapi.ServiceNVMEConfig{Enabled: true}}},
				{serverName: "new-2", name: "ceph", config: incusosapi.ServiceCeph{Config: incusosapi.ServiceCephConfig{
					Enabled:  true,
					Clusters: map[string]incusosapi.ServiceCephCluster{"ceph": {FSID: "fsid", Monitors: []string{"10.0.0.1"}}},
				}}},
				{serverName: "new-2", name: "linstor", config: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "[::]:3366"}}},
				{serverName: "new-2", name: "ovn", config: incusosapi.ServiceOVN{}},
			},
		},
		{
			name:          "success - without target servers",
			targetServers: nil,
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Value: incusosapi.ServiceLinstor{}},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
			},

			assertErr: require.NoError,
		},
		{
			// The ceph and linstor services are not available on a source server
			// without the respective application, so their config is not copied.
			name:          "success - source server without incus-ceph and incus-linstor application",
			sourceServer:  &provisioning.Server{ID: 1, Name: "one"},
			targetServers: []provisioning.Server{targetServer(11, "new")},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Value: currentLVM(91)},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: currentISCSI("new")},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: currentMultipath("new")},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: currentNVME},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: currentOVN},
			},

			assertErr: require.NoError,
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{SystemID: 91}}},
				{serverName: "new", name: "iscsi", config: incusosapi.ServiceISCSI{}},
				{serverName: "new", name: "multipath", config: incusosapi.ServiceMultipath{}},
				{serverName: "new", name: "nvme", config: incusosapi.ServiceNVME{}},
				{serverName: "new", name: "ovn", config: incusosapi.ServiceOVN{}},
			},
		},
		{
			// The ceph and linstor services are not available on a target server
			// without the respective application, so their config is not copied.
			name:          "success - target server without incus-ceph and incus-linstor application",
			targetServers: []provisioning.Server{{ID: 11, Name: "new"}},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Value: currentLVM(91)},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: currentISCSI("new")},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: currentMultipath("new")},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: currentNVME},
			},
			// The config of the source server is still read, only the target server
			// is skipped.
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Value: incusosapi.ServiceLinstor{}},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: currentOVN},
			},

			assertErr: require.NoError,
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{SystemID: 91}}},
				{serverName: "new", name: "iscsi", config: incusosapi.ServiceISCSI{}},
				{serverName: "new", name: "multipath", config: incusosapi.ServiceMultipath{}},
				{serverName: "new", name: "nvme", config: incusosapi.ServiceNVME{}},
				{serverName: "new", name: "ovn", config: incusosapi.ServiceOVN{}},
			},
		},
		{
			name: "success - lvm disabled on source server",
			targetServers: []provisioning.Server{
				targetServer(11, "new"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// A disabled LVM service does not get a system_id assigned, the
				// system_id of the source server is never copied over.
				{Value: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: false, SystemID: 1}}},
				{Value: currentLVM(91)},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: currentISCSI("new")},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: currentMultipath("new")},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: currentNVME},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
				{Value: currentCeph("new")},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Value: incusosapi.ServiceLinstor{}},
				{Value: currentLinstor},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: currentOVN},
			},

			assertErr: require.NoError,
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: false, SystemID: 91}}},
				{serverName: "new", name: "iscsi", config: incusosapi.ServiceISCSI{}},
				{serverName: "new", name: "multipath", config: incusosapi.ServiceMultipath{}},
				{serverName: "new", name: "nvme", config: incusosapi.ServiceNVME{}},
				{serverName: "new", name: "ceph", config: incusosapi.ServiceCeph{}},
				{serverName: "new", name: "linstor", config: incusosapi.ServiceLinstor{}},
				{serverName: "new", name: "ovn", config: incusosapi.ServiceOVN{}},
			},
		},
		{
			name: "success - lvm already enabled on target server",
			targetServers: []provisioning.Server{
				targetServer(11, "new"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 1}}},
				// LVM does not need to be enabled, so the system_id already assigned
				// to the target server is kept.
				{Value: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 42}}},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: currentISCSI("new")},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: currentMultipath("new")},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: currentNVME},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
				{Value: currentCeph("new")},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Value: incusosapi.ServiceLinstor{}},
				{Value: currentLinstor},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: currentOVN},
			},

			assertErr: require.NoError,
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 42}}},
				{serverName: "new", name: "iscsi", config: incusosapi.ServiceISCSI{}},
				{serverName: "new", name: "multipath", config: incusosapi.ServiceMultipath{}},
				{serverName: "new", name: "nvme", config: incusosapi.ServiceNVME{}},
				{serverName: "new", name: "ceph", config: incusosapi.ServiceCeph{}},
				{serverName: "new", name: "linstor", config: incusosapi.ServiceLinstor{}},
				{serverName: "new", name: "ovn", config: incusosapi.ServiceOVN{}},
			},
		},
		{
			name: "error - client.GetOSServiceLVM - source server",
			targetServers: []provisioning.Server{
				targetServer(11, "new"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Err: boom.Error},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - client.GetOSServiceISCSI - source server",
			targetServers: []provisioning.Server{
				targetServer(11, "new"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Err: boom.Error},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - client.GetOSServiceMultipath - source server",
			targetServers: []provisioning.Server{
				targetServer(11, "new"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Err: boom.Error},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - client.GetOSServiceNVME - source server",
			targetServers: []provisioning.Server{
				targetServer(11, "new"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Err: boom.Error},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - client.GetOSServiceCeph - source server",
			targetServers: []provisioning.Server{
				targetServer(11, "new"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Err: boom.Error},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - client.GetOSServiceLinstor - source server",
			targetServers: []provisioning.Server{
				targetServer(11, "new"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Err: boom.Error},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - client.GetOSServiceLVM - target server",
			targetServers: []provisioning.Server{
				targetServer(11, "new"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Err: boom.Error},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Value: incusosapi.ServiceLinstor{}},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
			},

			assertErr: boom.ErrorIs,
			// The current config of all target servers is read before the first
			// server is updated, so no config is copied at all.
			wantOSServiceConfig: nil,
		},
		{
			name: "error - client.GetOSServiceNVME - second target server",
			targetServers: []provisioning.Server{
				targetServer(11, "new-1"),
				targetServer(12, "new-2"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Value: currentLVM(91)},
				{Value: currentLVM(92)},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: currentISCSI("new-1")},
				{Value: currentISCSI("new-2")},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: currentMultipath("new-1")},
				{Value: currentMultipath("new-2")},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: currentNVME},
				{Err: boom.Error},
			},
			// The current config of the second target server is not read anymore
			// after the failure.
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
				{Value: currentCeph("new-1")},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Value: incusosapi.ServiceLinstor{}},
				{Value: currentLinstor},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: currentOVN},
			},

			assertErr:           boom.ErrorIs,
			wantOSServiceConfig: nil,
		},
		{
			name: "error - lvm enabled with server ID > 2000",
			targetServers: []provisioning.Server{
				targetServer(11, "new-1"),
				targetServer(2001, "new-2"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true, SystemID: 1}}},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Value: incusosapi.ServiceLinstor{}},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, "can not enable LVM on servers with internal ID > 2000")
			},
			// The precondition is verified for all target servers before the first
			// server is updated, so no config is copied at all.
			wantOSServiceConfig: nil,
		},
		{
			name: "success - member dependent linstor listen address and ovn tunnel address",
			targetServers: []provisioning.Server{
				serverWithClusterRoleAddress(11, "new-1", "10.0.0.11"),
				serverWithClusterRoleAddress(12, "new-2", "10.0.0.12"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Value: currentLVM(91)},
				{Value: currentLVM(92)},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: currentISCSI("new-1")},
				{Value: currentISCSI("new-2")},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: currentMultipath("new-1")},
				{Value: currentMultipath("new-2")},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: currentNVME},
				{Value: currentNVME},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
				{Value: currentCeph("new-1")},
				{Value: currentCeph("new-2")},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "10.0.0.1:3366"}}},
				{Value: currentLinstor},
				{Value: currentLinstor},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Enabled: true, TunnelAddress: "10.0.0.1"}}},
				{Value: currentOVN},
				{Value: currentOVN},
			},

			assertErr: require.NoError,
			// The linstor listen address and the ovn tunnel address of the source
			// server are replaced by the respective address of the target server.
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new-1", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{SystemID: 91}}},
				{serverName: "new-1", name: "iscsi", config: incusosapi.ServiceISCSI{}},
				{serverName: "new-1", name: "multipath", config: incusosapi.ServiceMultipath{}},
				{serverName: "new-1", name: "nvme", config: incusosapi.ServiceNVME{}},
				{serverName: "new-1", name: "ceph", config: incusosapi.ServiceCeph{}},
				{serverName: "new-1", name: "linstor", config: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "10.0.0.11:3366"}}},
				{serverName: "new-1", name: "ovn", config: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Enabled: true, TunnelAddress: "10.0.0.11"}}},
				{serverName: "new-2", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{SystemID: 92}}},
				{serverName: "new-2", name: "iscsi", config: incusosapi.ServiceISCSI{}},
				{serverName: "new-2", name: "multipath", config: incusosapi.ServiceMultipath{}},
				{serverName: "new-2", name: "nvme", config: incusosapi.ServiceNVME{}},
				{serverName: "new-2", name: "ceph", config: incusosapi.ServiceCeph{}},
				{serverName: "new-2", name: "linstor", config: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "10.0.0.12:3366"}}},
				{serverName: "new-2", name: "ovn", config: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Enabled: true, TunnelAddress: "10.0.0.12"}}},
			},
		},
		{
			name: "error - target server without an address for the linstor listen address",
			targetServers: []provisioning.Server{
				targetServer(11, "new"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Value: currentLVM(91)},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: currentISCSI("new")},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: currentMultipath("new")},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: currentNVME},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
				{Value: currentCeph("new")},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "10.0.0.1:3366"}}},
				{Value: currentLinstor},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: currentOVN},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr)
				require.ErrorContains(tt, err, `Failed to derive the linstor listen address for server "new"`)
			},
		},
		{
			name: "error - client.UpdateOSService - lvm",
			targetServers: []provisioning.Server{
				targetServer(11, "new"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Value: currentLVM(91)},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: currentISCSI("new")},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: currentMultipath("new")},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: currentNVME},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
				{Value: currentCeph("new")},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Value: incusosapi.ServiceLinstor{}},
				{Value: currentLinstor},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: currentOVN},
			},
			clientUpdateOSServiceErrs: queue.Errs{boom.Error},

			assertErr: boom.ErrorIs,
			// Nothing has been updated successfully, so there is nothing to undo.
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{SystemID: 91}}},
			},
		},
		{
			name: "error - client.UpdateOSService - iscsi",
			targetServers: []provisioning.Server{
				targetServer(11, "new"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Value: currentLVM(91)},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: currentISCSI("new")},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: currentMultipath("new")},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: currentNVME},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
				{Value: currentCeph("new")},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Value: incusosapi.ServiceLinstor{}},
				{Value: currentLinstor},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: currentOVN},
			},
			clientUpdateOSServiceErrs: queue.Errs{nil, boom.Error},

			assertErr: boom.ErrorIs,
			// The previously copied lvm config is restored.
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{SystemID: 91}}},
				{serverName: "new", name: "iscsi", config: incusosapi.ServiceISCSI{}},
				{serverName: "new", name: "lvm", config: currentLVM(91)},
			},
		},
		{
			name: "error - client.UpdateOSService - multipath",
			targetServers: []provisioning.Server{
				targetServer(11, "new"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Value: currentLVM(91)},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: currentISCSI("new")},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: currentMultipath("new")},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: currentNVME},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
				{Value: currentCeph("new")},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Value: incusosapi.ServiceLinstor{}},
				{Value: currentLinstor},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: currentOVN},
			},
			clientUpdateOSServiceErrs: queue.Errs{nil, nil, boom.Error},

			assertErr: boom.ErrorIs,
			// The previously copied configs are restored in reverse order.
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{SystemID: 91}}},
				{serverName: "new", name: "iscsi", config: incusosapi.ServiceISCSI{}},
				{serverName: "new", name: "multipath", config: incusosapi.ServiceMultipath{}},
				{serverName: "new", name: "iscsi", config: currentISCSI("new")},
				{serverName: "new", name: "lvm", config: currentLVM(91)},
			},
		},
		{
			name: "error - client.UpdateOSService - nvme",
			targetServers: []provisioning.Server{
				targetServer(11, "new"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Value: currentLVM(91)},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: currentISCSI("new")},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: currentMultipath("new")},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: currentNVME},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
				{Value: currentCeph("new")},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Value: incusosapi.ServiceLinstor{}},
				{Value: currentLinstor},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: currentOVN},
			},
			clientUpdateOSServiceErrs: queue.Errs{nil, nil, nil, boom.Error},

			assertErr: boom.ErrorIs,
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{SystemID: 91}}},
				{serverName: "new", name: "iscsi", config: incusosapi.ServiceISCSI{}},
				{serverName: "new", name: "multipath", config: incusosapi.ServiceMultipath{}},
				{serverName: "new", name: "nvme", config: incusosapi.ServiceNVME{}},
				{serverName: "new", name: "multipath", config: currentMultipath("new")},
				{serverName: "new", name: "iscsi", config: currentISCSI("new")},
				{serverName: "new", name: "lvm", config: currentLVM(91)},
			},
		},
		{
			name: "error - client.UpdateOSService - ceph",
			targetServers: []provisioning.Server{
				targetServer(11, "new"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Value: currentLVM(91)},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: currentISCSI("new")},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: currentMultipath("new")},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: currentNVME},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
				{Value: currentCeph("new")},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Value: incusosapi.ServiceLinstor{}},
				{Value: currentLinstor},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: currentOVN},
			},
			clientUpdateOSServiceErrs: queue.Errs{nil, nil, nil, nil, boom.Error},

			assertErr: boom.ErrorIs,
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{SystemID: 91}}},
				{serverName: "new", name: "iscsi", config: incusosapi.ServiceISCSI{}},
				{serverName: "new", name: "multipath", config: incusosapi.ServiceMultipath{}},
				{serverName: "new", name: "nvme", config: incusosapi.ServiceNVME{}},
				{serverName: "new", name: "ceph", config: incusosapi.ServiceCeph{}},
				{serverName: "new", name: "nvme", config: currentNVME},
				{serverName: "new", name: "multipath", config: currentMultipath("new")},
				{serverName: "new", name: "iscsi", config: currentISCSI("new")},
				{serverName: "new", name: "lvm", config: currentLVM(91)},
			},
		},
		{
			name: "error - client.UpdateOSService - linstor",
			targetServers: []provisioning.Server{
				targetServer(11, "new"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Value: currentLVM(91)},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: currentISCSI("new")},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: currentMultipath("new")},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: currentNVME},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
				{Value: currentCeph("new")},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Value: incusosapi.ServiceLinstor{}},
				{Value: currentLinstor},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: currentOVN},
			},
			clientUpdateOSServiceErrs: queue.Errs{nil, nil, nil, nil, nil, boom.Error},

			assertErr: boom.ErrorIs,
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{SystemID: 91}}},
				{serverName: "new", name: "iscsi", config: incusosapi.ServiceISCSI{}},
				{serverName: "new", name: "multipath", config: incusosapi.ServiceMultipath{}},
				{serverName: "new", name: "nvme", config: incusosapi.ServiceNVME{}},
				{serverName: "new", name: "ceph", config: incusosapi.ServiceCeph{}},
				{serverName: "new", name: "linstor", config: incusosapi.ServiceLinstor{}},
				{serverName: "new", name: "ceph", config: currentCeph("new")},
				{serverName: "new", name: "nvme", config: currentNVME},
				{serverName: "new", name: "multipath", config: currentMultipath("new")},
				{serverName: "new", name: "iscsi", config: currentISCSI("new")},
				{serverName: "new", name: "lvm", config: currentLVM(91)},
			},
		},
		{
			name: "error - client.UpdateOSService - ovn",
			targetServers: []provisioning.Server{
				targetServer(11, "new"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Value: currentLVM(91)},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: currentISCSI("new")},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: currentMultipath("new")},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: currentNVME},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
				{Value: currentCeph("new")},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Value: incusosapi.ServiceLinstor{}},
				{Value: currentLinstor},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: currentOVN},
			},
			clientUpdateOSServiceErrs: queue.Errs{nil, nil, nil, nil, nil, nil, boom.Error},

			assertErr: boom.ErrorIs,
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{SystemID: 91}}},
				{serverName: "new", name: "iscsi", config: incusosapi.ServiceISCSI{}},
				{serverName: "new", name: "multipath", config: incusosapi.ServiceMultipath{}},
				{serverName: "new", name: "nvme", config: incusosapi.ServiceNVME{}},
				{serverName: "new", name: "ceph", config: incusosapi.ServiceCeph{}},
				{serverName: "new", name: "linstor", config: incusosapi.ServiceLinstor{}},
				{serverName: "new", name: "ovn", config: incusosapi.ServiceOVN{}},
				{serverName: "new", name: "linstor", config: currentLinstor},
				{serverName: "new", name: "ceph", config: currentCeph("new")},
				{serverName: "new", name: "nvme", config: currentNVME},
				{serverName: "new", name: "multipath", config: currentMultipath("new")},
				{serverName: "new", name: "iscsi", config: currentISCSI("new")},
				{serverName: "new", name: "lvm", config: currentLVM(91)},
			},
		},
		{
			name: "error - client.UpdateOSService - second target server",
			targetServers: []provisioning.Server{
				targetServer(11, "new-1"),
				targetServer(12, "new-2"),
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Value: currentLVM(91)},
				{Value: currentLVM(92)},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: currentISCSI("new-1")},
				{Value: currentISCSI("new-2")},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: currentMultipath("new-1")},
				{Value: currentMultipath("new-2")},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: currentNVME},
				{Value: currentNVME},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				{Value: incusosapi.ServiceCeph{}},
				{Value: currentCeph("new-1")},
				{Value: currentCeph("new-2")},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				{Value: incusosapi.ServiceLinstor{}},
				{Value: currentLinstor},
				{Value: currentLinstor},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: currentOVN},
				{Value: currentOVN},
			},
			clientUpdateOSServiceErrs: queue.Errs{nil, nil, nil, nil, nil, nil, nil, boom.Error},

			assertErr: boom.ErrorIs,
			// The config copied to the first target server is restored as well.
			wantOSServiceConfig: []osServiceConfig{
				{serverName: "new-1", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{SystemID: 91}}},
				{serverName: "new-1", name: "iscsi", config: incusosapi.ServiceISCSI{}},
				{serverName: "new-1", name: "multipath", config: incusosapi.ServiceMultipath{}},
				{serverName: "new-1", name: "nvme", config: incusosapi.ServiceNVME{}},
				{serverName: "new-1", name: "ceph", config: incusosapi.ServiceCeph{}},
				{serverName: "new-1", name: "linstor", config: incusosapi.ServiceLinstor{}},
				{serverName: "new-1", name: "ovn", config: incusosapi.ServiceOVN{}},
				{serverName: "new-2", name: "lvm", config: incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{SystemID: 92}}},
				{serverName: "new-1", name: "ovn", config: currentOVN},
				{serverName: "new-1", name: "linstor", config: currentLinstor},
				{serverName: "new-1", name: "ceph", config: currentCeph("new-1")},
				{serverName: "new-1", name: "nvme", config: currentNVME},
				{serverName: "new-1", name: "multipath", config: currentMultipath("new-1")},
				{serverName: "new-1", name: "iscsi", config: currentISCSI("new-1")},
				{serverName: "new-1", name: "lvm", config: currentLVM(91)},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			var gotOSServiceConfig []osServiceConfig

			client := &adapterMock.ClusterClientPortMock{
				GetOSServiceLVMFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceLVM, error) {
					return queue.Pop(t, &tc.clientGetOSServiceLVM)
				},
				GetOSServiceISCSIFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceISCSI, error) {
					return queue.Pop(t, &tc.clientGetOSServiceISCSI)
				},
				GetOSServiceMultipathFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceMultipath, error) {
					return queue.Pop(t, &tc.clientGetOSServiceMultipath)
				},
				GetOSServiceNVMEFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceNVME, error) {
					return queue.Pop(t, &tc.clientGetOSServiceNVME)
				},
				GetOSServiceCephFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceCeph, error) {
					return queue.Pop(t, &tc.clientGetOSServiceCeph)
				},
				GetOSServiceLinstorFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceLinstor, error) {
					return queue.Pop(t, &tc.clientGetOSServiceLinstor)
				},
				GetOSServiceOVNFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceOVN, error) {
					return queue.Pop(t, &tc.clientGetOSServiceOVN)
				},
				UpdateOSServiceFunc: func(ctx context.Context, server provisioning.Server, name string, config any) error {
					gotOSServiceConfig = append(gotOSServiceConfig, osServiceConfig{
						serverName: server.Name,
						name:       name,
						config:     config,
					})

					return tc.clientUpdateOSServiceErrs.PopOrNil(t)
				},
			}

			clusterSvc := provisioningCluster.New(
				nil,
				nil,
				client,
				nil,
				nil,
				nil,
				nil,
				nil,
			)

			// Run test
			source := sourceServer
			if tc.sourceServer != nil {
				source = *tc.sourceServer
			}

			err := clusterSvc.CopyServicesConfigFromClusterMember(t.Context(), source, tc.targetServers)

			// Assert
			tc.assertErr(t, err)

			require.Equal(t, tc.wantOSServiceConfig, gotOSServiceConfig)

			require.Empty(t, tc.clientGetOSServiceLVM)
			require.Empty(t, tc.clientGetOSServiceISCSI)
			require.Empty(t, tc.clientGetOSServiceMultipath)
			require.Empty(t, tc.clientGetOSServiceNVME)
			require.Empty(t, tc.clientGetOSServiceCeph)
			require.Empty(t, tc.clientGetOSServiceLinstor)
			require.Empty(t, tc.clientGetOSServiceOVN)
			require.Empty(t, tc.clientUpdateOSServiceErrs)
		})
	}
}

func TestClusterService_checkClusteringServerConsistency(t *testing.T) {
	t.Parallel()

	const servicesConfigMismatchHint = "Configure the service on all servers or copy the services configuration from an existing cluster member."
	const lvmConfigMismatchHint = servicesConfigMismatchHint + " Align skip_discards of existing cluster members with the cluster bulk action update_lvm_config. Change io_timeout and watchdog_timeout of existing cluster members directly on the servers. An older IncusOS version ignores LVM settings it does not support. If an added server does not keep the copied settings, update IncusOS on this server."

	assertInconsistent := func(message string, hint string) require.ErrorAssertionFunc {
		return func(tt require.TestingT, err error, a ...any) {
			errassert.DomainError(domain.ErrOperationNotPermitted, "")(tt, err, a...)
			errassert.UserMessageContains("Server configuration is inconsistent: "+message)(tt, err, a...)
			errassert.HintIs(hint)(tt, err, a...)
		}
	}

	tests := []struct {
		name                        string
		servers                     []provisioning.Server
		clientGetNetworkConfig      []queue.Item[provisioning.ServerSystemNetwork]
		clientGetStorageConfig      []queue.Item[provisioning.ServerSystemStorage]
		clientGetOSServiceLVM       []queue.Item[incusosapi.ServiceLVM]
		clientGetOSServiceISCSI     []queue.Item[incusosapi.ServiceISCSI]
		clientGetOSServiceMultipath []queue.Item[incusosapi.ServiceMultipath]
		clientGetOSServiceNVME      []queue.Item[incusosapi.ServiceNVME]
		clientGetOSServiceCeph      []queue.Item[incusosapi.ServiceCeph]
		clientGetOSServiceLinstor   []queue.Item[incusosapi.ServiceLinstor]
		clientGetOSServiceOVN       []queue.Item[incusosapi.ServiceOVN]
		clientUpdateOSService       []queue.Item[incusosapi.ServiceLVM] // Value is the expected service config.

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success - single server",
			servers: []provisioning.Server{
				{},
			},

			assertErr: require.NoError,
		},
		{
			name: "success - no LVM",
			servers: []provisioning.Server{
				{
					ID:   1,
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
							{
								Name:    "gpu-support",
								Version: "1",
							},
							{
								Name:    "debug",
								Version: "1",
							},
						},
					},
				},
				{
					ID:   2,
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
							// gpu-support and debug are missing, but this is ok.
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled: false,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled: false,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				// one (reference)
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				// one (reference)
				{
					Value: incusosapi.ServiceLinstor{
						Config: incusosapi.ServiceLinstorConfig{
							Enabled:       true,
							ListenAddress: "[::]:3366",
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLinstor{
						Config: incusosapi.ServiceLinstorConfig{
							Enabled:       true,
							ListenAddress: "[::]:3366",
						},
					},
				},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: incusosapi.ServiceOVN{}},
			},

			assertErr: require.NoError,
		},
		{
			// The ceph and linstor services are not available on servers without the
			// respective application, so their configuration is not compared.
			name: "success - without incus-ceph and incus-linstor application",
			servers: []provisioning.Server{
				{
					ID:   1,
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
				{
					ID:   2,
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				{Value: incusosapi.SystemNetwork{Config: &incusosapi.SystemNetworkConfig{}}},
				{Value: incusosapi.SystemNetwork{Config: &incusosapi.SystemNetworkConfig{}}},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				{Value: incusosapi.SystemStorage{}},
				{Value: incusosapi.SystemStorage{}},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Value: incusosapi.ServiceLVM{}},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: incusosapi.ServiceMultipath{}},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: incusosapi.ServiceNVME{}},
			},
			// No ceph and linstor service configuration is fetched.
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: incusosapi.ServiceOVN{}},
			},

			assertErr: require.NoError,
		},
		{
			name: "success - auto fix LVM",
			servers: []provisioning.Server{
				{
					ID:   1,
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
							{
								Name:    "gpu-support",
								Version: "1",
							},
							{
								Name:    "debug",
								Version: "1",
							},
						},
					},
				},
				{
					ID:   2,
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
							// gpu-support and debug are missing, but this is ok.
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:         true,
							SystemID:        1,
							IOTimeout:       5,
							WatchdogTimeout: 30,
							SkipDiscards:    true,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled: false,
						},
					},
				},
				// two, read back after LVM is enabled.
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:         true,
							SystemID:        2,
							IOTimeout:       5,
							WatchdogTimeout: 30,
							SkipDiscards:    true,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientUpdateOSService: []queue.Item[incusosapi.ServiceLVM]{
				// two gets the LVM settings of the reference and its own system_id.
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:         true,
							SystemID:        2,
							IOTimeout:       5,
							WatchdogTimeout: 30,
							SkipDiscards:    true,
						},
					},
				},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				// one (reference)
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				// one (reference)
				{
					Value: incusosapi.ServiceLinstor{
						Config: incusosapi.ServiceLinstorConfig{
							Enabled:       true,
							ListenAddress: "[::]:3366",
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLinstor{
						Config: incusosapi.ServiceLinstorConfig{
							Enabled:       true,
							ListenAddress: "[::]:3366",
						},
					},
				},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: incusosapi.ServiceOVN{}},
			},

			assertErr: require.NoError,
		},

		{
			name:    "error - empty servers list",
			servers: []provisioning.Server{},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(t, err, "Unable to check clustering server consistency for empty servers list")
			},
		},
		{
			name: "error - os version mismatch",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "2", // mismatch
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},

			assertErr: assertInconsistent("OS version mismatch", ""),
		},
		{
			name: "error - application list mismatch",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "2", // mismatch
							},
						},
					},
				},
			},

			assertErr: assertInconsistent("Application list mismatch", ""),
		},
		{
			name: "error - client.GetNetworkConfig - reference",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - network config nil - reference",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: nil, // no network config
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(t, err, `Server "one" () does not have any network config`)
			},
		},
		{
			name: "error - network config nil",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									Name: "uplink",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: nil, // no network config
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(t, err, `Server "two" () does not have any network config`)
			},
		},
		{
			name: "error - client.GetNetworkConfig",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - network config mismatch",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										2, // mismatch
									},
								},
							},
						},
					},
				},
			},

			assertErr: assertInconsistent("Network interface and bond names and vlans configuration mismatch", ""),
		},
		{
			name: "error - network config bond mismatch",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									Name: "uplink",
									VLANTags: []int{
										1,
									},
								},
							},
							Bonds: []incusosapi.SystemNetworkBond{
								{
									Name: "bond0",
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									Name: "uplink",
									VLANTags: []int{
										1, // interfaces match
									},
								},
							},
							Bonds: []incusosapi.SystemNetworkBond{
								{
									Name: "bond0",
									VLANTags: []int{
										2, // bond mismatch
									},
								},
							},
						},
					},
				},
			},

			assertErr: assertInconsistent("Network interface and bond names and vlans configuration mismatch", ""),
		},
		{
			name: "error - client.GetStorageConfig - reference",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - client.GetStorageConfig",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - storage config mismatch",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "mismatch", // mismatch
									Type: "custom",
								},
							},
						},
					},
				},
			},

			assertErr: assertInconsistent("Storage pool configuration mismatch", ""),
		},
		{
			name: "success - storage config only differs in read-only pool state",
			servers: []provisioning.Server{
				{
					ID:   1,
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
				{
					ID:   2,
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				{Value: incusosapi.SystemNetwork{Config: &incusosapi.SystemNetworkConfig{}}},
				{Value: incusosapi.SystemNetwork{Config: &incusosapi.SystemNetworkConfig{}}},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							ScrubSchedule: "0 4 * * 0",
							Pools: []incusosapi.SystemStoragePool{
								{
									Name:    "local",
									Type:    "zfs-raid0",
									Devices: []string{"/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_incus_root-part11"},

									// Read-only pool state.
									Managed: true,
									State:   "ONLINE",
									LastScrub: &incusosapi.SystemStoragePoolScrubStatus{
										State:     incusosapi.SystemStoragePoolScrubFinished,
										StartTime: time.Date(2026, 9, 1, 9, 0, 0, 0, time.UTC),
										EndTime:   time.Date(2026, 9, 1, 9, 1, 0, 0, time.UTC),
										Progress:  "100.00%",
									},
									LastTrim: &incusosapi.SystemStoragePoolTrimStatus{
										State:          incusosapi.SystemStoragePoolTrimFinished,
										LastActionTime: time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC),
										Progress:       "100.00%",
									},
									EncryptionKeyStatus:       "available",
									RawPoolSizeInBytes:        17716740096,
									UsablePoolSizeInBytes:     17716740096,
									PoolAllocatedSpaceInBytes: 18817024,
									Volumes: []incusosapi.SystemStoragePoolVolume{
										{
											Name:         "incus",
											UsageInBytes: 16322560,
											Use:          "incus",
										},
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							ScrubSchedule: "0 4 * * 0",
							Pools: []incusosapi.SystemStoragePool{
								{
									Name:    "local",
									Type:    "zfs-raid0",
									Devices: []string{"/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_incus_root-part11"},

									// Read-only pool state, differing from the reference.
									Managed:                   true,
									State:                     "ONLINE",
									EncryptionKeyStatus:       "available",
									RawPoolSizeInBytes:        17716740096,
									UsablePoolSizeInBytes:     17716740096,
									PoolAllocatedSpaceInBytes: 4804608,
									Volumes: []incusosapi.SystemStoragePoolVolume{
										{
											Name:         "incus",
											UsageInBytes: 2965504,
											Use:          "incus",
										},
									},
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Value: incusosapi.ServiceLVM{}},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: incusosapi.ServiceMultipath{}},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: incusosapi.ServiceNVME{}},
			},
			// No ceph and linstor service configuration is fetched.
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: incusosapi.ServiceOVN{}},
			},

			assertErr: require.NoError,
		},
		{
			// Device paths contain the disk serial number.
			name: "success - storage pools with server specific devices",
			servers: []provisioning.Server{
				{
					ID:   1,
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
				{
					ID:   2,
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				{Value: incusosapi.SystemNetwork{Config: &incusosapi.SystemNetworkConfig{}}},
				{Value: incusosapi.SystemNetwork{Config: &incusosapi.SystemNetworkConfig{}}},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name:    "local",
									Type:    "zfs-raid0",
									Devices: []string{"/dev/disk/by-id/nvme-disk-one-part11"},
									Cache:   []string{"/dev/disk/by-id/nvme-cache-one"},
									Log:     []string{"/dev/disk/by-id/nvme-log-one"},
									Special: &incusosapi.SystemStoragePoolSpecial{
										Type:    "zfs-raid1",
										Devices: []string{"/dev/disk/by-id/nvme-special-one"},
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name:    "local",
									Type:    "zfs-raid0",
									Devices: []string{"/dev/disk/by-id/nvme-disk-two-part11"},
									Cache:   []string{"/dev/disk/by-id/nvme-cache-two"},
									Log:     []string{"/dev/disk/by-id/nvme-log-two"},
									Special: &incusosapi.SystemStoragePoolSpecial{
										Type:    "zfs-raid1",
										Devices: []string{"/dev/disk/by-id/nvme-special-two"},
									},
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Value: incusosapi.ServiceLVM{}},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: incusosapi.ServiceMultipath{}},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: incusosapi.ServiceNVME{}},
			},
			// No ceph and linstor service configuration is fetched.
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: incusosapi.ServiceOVN{}},
			},

			assertErr: require.NoError,
		},
		{
			name: "error - storage pool special type mismatch",
			servers: []provisioning.Server{
				{
					ID:   1,
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
				{
					ID:   2,
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				{Value: incusosapi.SystemNetwork{Config: &incusosapi.SystemNetworkConfig{}}},
				{Value: incusosapi.SystemNetwork{Config: &incusosapi.SystemNetworkConfig{}}},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name:    "local",
									Type:    "zfs-raid0",
									Devices: []string{"/dev/disk/by-id/nvme-disk-one-part11"},
									Cache:   []string{"/dev/disk/by-id/nvme-cache-one"},
									Log:     []string{"/dev/disk/by-id/nvme-log-one"},
									Special: &incusosapi.SystemStoragePoolSpecial{
										Type:    "zfs-raid1",
										Devices: []string{"/dev/disk/by-id/nvme-special-one"},
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name:    "local",
									Type:    "zfs-raid0",
									Devices: []string{"/dev/disk/by-id/nvme-disk-two-part11"},
									Cache:   []string{"/dev/disk/by-id/nvme-cache-two"},
									Log:     []string{"/dev/disk/by-id/nvme-log-two"},
									Special: &incusosapi.SystemStoragePoolSpecial{
										Type:    "zfs-raid0", // mismatch
										Devices: []string{"/dev/disk/by-id/nvme-special-two"},
									},
								},
							},
						},
					},
				},
			},

			assertErr: assertInconsistent("Storage pool configuration mismatch", ""),
		},
		{
			// IncusOS does not return the storage pools in a stable order.
			name: "success - storage pools in different order",
			servers: []provisioning.Server{
				{
					ID:   1,
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
				{
					ID:   2,
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				{Value: incusosapi.SystemNetwork{Config: &incusosapi.SystemNetworkConfig{}}},
				{Value: incusosapi.SystemNetwork{Config: &incusosapi.SystemNetworkConfig{}}},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "zfs-raid0",
								},
								{
									Name: "data",
									Type: "zfs-raid1",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "data",
									Type: "zfs-raid1",
								},
								{
									Name: "local",
									Type: "zfs-raid0",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: incusosapi.ServiceLVM{}},
				{Value: incusosapi.ServiceLVM{}},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{Value: incusosapi.ServiceMultipath{}},
				{Value: incusosapi.ServiceMultipath{}},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{Value: incusosapi.ServiceNVME{}},
				{Value: incusosapi.ServiceNVME{}},
			},
			// No ceph and linstor service configuration is fetched.
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				{Value: incusosapi.ServiceOVN{}},
				{Value: incusosapi.ServiceOVN{}},
			},

			assertErr: require.NoError,
		},
		{
			name: "error - storage scrub schedule mismatch",
			servers: []provisioning.Server{
				{
					ID:   1,
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
				{
					ID:   2,
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				{Value: incusosapi.SystemNetwork{Config: &incusosapi.SystemNetworkConfig{}}},
				{Value: incusosapi.SystemNetwork{Config: &incusosapi.SystemNetworkConfig{}}},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							ScrubSchedule: "0 4 * * 0",
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							ScrubSchedule: "0 4 * * 1", // mismatch
						},
					},
				},
			},

			assertErr: assertInconsistent("Storage scrub schedule mismatch", ""),
		},
		{
			name: "error - client.GetOSServiceLVM - reference",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - client.GetOSServiceLVM",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - service LVM enabled mismatch",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  false,
							SystemID: 0,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true, // mismatch
							SystemID: 1,
						},
					},
				},
			},

			assertErr: assertInconsistent("LVM enabled mismatch", servicesConfigMismatchHint),
		},
		{
			name: "error - service LVM on servers with internal ID > 2000",
			servers: []provisioning.Server{
				{
					ID:   1,
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					ID:   2001,
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 0,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  false, // mismatch
							SystemID: 0,
						},
					},
				},
			},

			assertErr: assertInconsistent(`Failed to enable OS service "lvm" on "two": can not enable LVM on servers with internal ID > 2000`, ""),
		},
		{
			name: "error - client.UpdateOSService",
			servers: []provisioning.Server{
				{
					ID:   1,
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					ID:   2,
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 0,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  false, // mismatch
							SystemID: 0,
						},
					},
				},
			},
			clientUpdateOSService: []queue.Item[incusosapi.ServiceLVM]{
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - service LVM system ID conflict",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1, // system ID conflict
						},
					},
				},
			},

			assertErr: assertInconsistent("LVM configuration mismatch, found multiple systems with system_id 1", ""),
		},
		{
			name: "error - service LVM watchdog timeout mismatch",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:         true,
							SystemID:        1,
							IOTimeout:       5,
							WatchdogTimeout: 30,
							SkipDiscards:    true,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:         true,
							SystemID:        2,
							IOTimeout:       5,
							WatchdogTimeout: 60, // mismatch
							SkipDiscards:    true,
						},
					},
				},
			},

			assertErr: assertInconsistent("LVM configuration mismatch, found io_timeout 5, watchdog_timeout 30, skip_discards true (one) and io_timeout 5, watchdog_timeout 60, skip_discards true (two)", lvmConfigMismatchHint),
		},
		{
			name: "error - service LVM io timeout mismatch",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:         true,
							SystemID:        1,
							IOTimeout:       5,
							WatchdogTimeout: 30,
							SkipDiscards:    true,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:         true,
							SystemID:        2,
							IOTimeout:       10, // mismatch
							WatchdogTimeout: 30,
							SkipDiscards:    true,
						},
					},
				},
			},

			assertErr: assertInconsistent("LVM configuration mismatch, found io_timeout 5, watchdog_timeout 30, skip_discards true (one) and io_timeout 10, watchdog_timeout 30, skip_discards true (two)", lvmConfigMismatchHint),
		},
		{
			name: "error - service LVM skip discards mismatch",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:         true,
							SystemID:        1,
							IOTimeout:       5,
							WatchdogTimeout: 30,
							SkipDiscards:    true,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:         true,
							SystemID:        2,
							IOTimeout:       5,
							WatchdogTimeout: 30,
							SkipDiscards:    false, // mismatch
						},
					},
				},
			},

			assertErr: assertInconsistent("LVM configuration mismatch, found io_timeout 5, watchdog_timeout 30, skip_discards true (one) and io_timeout 5, watchdog_timeout 30, skip_discards false (two)", lvmConfigMismatchHint),
		},
		{
			name: "error - service LVM default timeouts are equal to explicit defaults - system ID conflict",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:         true,
							SystemID:        1,
							IOTimeout:       0,
							WatchdogTimeout: 0,
							SkipDiscards:    false,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:         true,
							SystemID:        1, // system ID conflict
							IOTimeout:       10,
							WatchdogTimeout: 60,
							SkipDiscards:    false,
						},
					},
				},
			},

			assertErr: assertInconsistent("LVM configuration mismatch, found multiple systems with system_id 1", ""),
		},
		{
			name: "error - client.GetOSServiceMultipath - reference",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - client.GetOSServiceMultipath",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - service Multipath not equal",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"bar"}, // mismatch
						},
					},
				},
			},

			assertErr: assertInconsistent("Multipath configuration mismatch", servicesConfigMismatchHint),
		},
		{
			name: "error - client.GetOSServiceNVME - reference",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - client.GetOSServiceNVME",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
				// two
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - service NVME not equal",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      0, // port mismatch
								},
							},
						},
					},
				},
			},

			assertErr: assertInconsistent("NVME configuration mismatch", servicesConfigMismatchHint),
		},
		{
			name: "error - client.GetOSServiceCeph - reference",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				// one (reference)
				{Err: boom.Error},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - client.GetOSServiceCeph",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				// one (reference)
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
				// two
				{Err: boom.Error},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - service Ceph not equal",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				// one (reference)
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "other-fsid", // fsid mismatch
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
			},

			assertErr: assertInconsistent("Ceph configuration mismatch", servicesConfigMismatchHint),
		},
		{
			name: "error - client.GetOSServiceLinstor - reference",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				// one (reference)
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				// one (reference)
				{Err: boom.Error},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - client.GetOSServiceLinstor",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				// one (reference)
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				// one (reference)
				{
					Value: incusosapi.ServiceLinstor{
						Config: incusosapi.ServiceLinstorConfig{
							Enabled:       true,
							ListenAddress: "[::]:3366",
						},
					},
				},
				// two
				{Err: boom.Error},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - Linstor listen address not equal for a wildcard reference",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				// one (reference)
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				// one (reference)
				{
					Value: incusosapi.ServiceLinstor{
						Config: incusosapi.ServiceLinstorConfig{
							Enabled:       true,
							ListenAddress: "[::]:3366",
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLinstor{
						Config: incusosapi.ServiceLinstorConfig{
							Enabled:       true,
							ListenAddress: "10.0.0.2:3366", // listen address mismatch
						},
					},
				},
			},

			assertErr: assertInconsistent(`Linstor listen address mismatch, found "[::]:3366" (one) and "10.0.0.2:3366" (two), expected "[::]:3366" for two`, servicesConfigMismatchHint),
		},
		{
			name: "success - member dependent Linstor listen address",
			servers: []provisioning.Server{
				{
					Name: "one",
					OSData: api.OSData{
						Network: incusosapi.SystemNetwork{
							State: incusosapi.SystemNetworkState{
								Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
									"eth0": {
										Addresses: []string{"10.0.0.1"},
										Roles:     []string{"cluster"},
									},
								},
							},
						},
					},
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					OSData: api.OSData{
						Network: incusosapi.SystemNetwork{
							State: incusosapi.SystemNetworkState{
								Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
									"eth0": {
										Addresses: []string{"10.0.0.2"},
										Roles:     []string{"cluster"},
									},
								},
							},
						},
					},
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				// one (reference)
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				// one (reference)
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "10.0.0.1:3366"}}},
				// two
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "10.0.0.2:3366"}}},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				// one (reference)
				{Value: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Enabled: true, Database: "ssl:[fd00::1]:6641"}}},
				// two
				{Value: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Enabled: true, Database: "ssl:[fd00::1]:6641"}}},
			},

			assertErr: require.NoError,
		},
		{
			name: "error - Linstor listen address of another member",
			servers: []provisioning.Server{
				{
					Name: "one",
					OSData: api.OSData{
						Network: incusosapi.SystemNetwork{
							State: incusosapi.SystemNetworkState{
								Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
									"eth0": {
										Addresses: []string{"10.0.0.1"},
										Roles:     []string{"cluster"},
									},
								},
							},
						},
					},
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					OSData: api.OSData{
						Network: incusosapi.SystemNetwork{
							State: incusosapi.SystemNetworkState{
								Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
									"eth0": {
										Addresses: []string{"10.0.0.2"},
										Roles:     []string{"cluster"},
									},
								},
							},
						},
					},
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				// one (reference)
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				// one (reference)
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "10.0.0.1:3366"}}},
				// two
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "10.0.0.3:3366"}}}, // not the address of "two"
			},

			assertErr: assertInconsistent(`Linstor listen address mismatch, found "10.0.0.1:3366" (one) and "10.0.0.3:3366" (two), expected "10.0.0.2:3366" for two`, servicesConfigMismatchHint),
		},
		{
			name: "error - Linstor listen address without network state",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				// one (reference)
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				// one (reference)
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "10.0.0.1:3366"}}},
				// two
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "10.0.0.2:3366"}}},
			},

			assertErr: assertInconsistent("Linstor listen address mismatch, failed to derive the listen address for two", ""),
		},
		{
			name: "error - service Linstor not equal",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				// one (reference)
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				// one (reference)
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "[::]:3366", TLSServerKey: "key-one"}}},
				// two
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "[::]:3366", TLSServerKey: "key-two"}}}, // key mismatch
			},

			assertErr: assertInconsistent("Linstor configuration mismatch", servicesConfigMismatchHint),
		},
		{
			name: "success - member dependent OVN tunnel address",
			servers: []provisioning.Server{
				{
					Name: "one",
					OSData: api.OSData{
						Network: incusosapi.SystemNetwork{
							State: incusosapi.SystemNetworkState{
								Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
									"eth0": {
										Addresses: []string{"10.0.0.1"},
										Roles:     []string{"cluster"},
									},
								},
							},
						},
					},
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					OSData: api.OSData{
						Network: incusosapi.SystemNetwork{
							State: incusosapi.SystemNetworkState{
								Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
									"eth0": {
										Addresses: []string{"10.0.0.2"},
										Roles:     []string{"cluster"},
									},
								},
							},
						},
					},
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				// one (reference)
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				// one (reference)
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "[::]:3366"}}},
				// two
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "[::]:3366"}}},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				// one (reference)
				{Value: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Enabled: true, TunnelAddress: "10.0.0.1"}}},
				// two
				{Value: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Enabled: true, TunnelAddress: "10.0.0.2"}}},
			},

			assertErr: require.NoError,
		},
		{
			name: "error - OVN tunnel address of another member",
			servers: []provisioning.Server{
				{
					Name: "one",
					OSData: api.OSData{
						Network: incusosapi.SystemNetwork{
							State: incusosapi.SystemNetworkState{
								Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
									"eth0": {
										Addresses: []string{"10.0.0.1"},
										Roles:     []string{"cluster"},
									},
								},
							},
						},
					},
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					OSData: api.OSData{
						Network: incusosapi.SystemNetwork{
							State: incusosapi.SystemNetworkState{
								Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
									"eth0": {
										Addresses: []string{"10.0.0.2"},
										Roles:     []string{"cluster"},
									},
								},
							},
						},
					},
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				// one (reference)
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				// one (reference)
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "[::]:3366"}}},
				// two
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "[::]:3366"}}},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				// one (reference)
				{Value: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Enabled: true, TunnelAddress: "10.0.0.1"}}},
				// two
				{Value: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Enabled: true, TunnelAddress: "10.0.0.3"}}},
			},

			assertErr: assertInconsistent(`OVN tunnel address mismatch, found "10.0.0.1" (one) and "10.0.0.3" (two), expected "10.0.0.2" for two`, servicesConfigMismatchHint),
		},
		{
			name: "error - service OVN not equal",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{Value: incusosapi.ServiceISCSI{}},
				{Value: incusosapi.ServiceISCSI{}},
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				// one (reference)
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"foo"},
						},
					},
				},
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				// one (reference)
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "tcp",
									Address:   "localhost",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			clientGetOSServiceCeph: []queue.Item[incusosapi.ServiceCeph]{
				// one (reference)
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceCeph{
						Config: incusosapi.ServiceCephConfig{
							Enabled: true,
							Clusters: map[string]incusosapi.ServiceCephCluster{
								"ceph": {
									FSID:     "fsid",
									Monitors: []string{"10.0.0.1"},
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLinstor: []queue.Item[incusosapi.ServiceLinstor]{
				// one (reference)
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "[::]:3366"}}},
				// two
				{Value: incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{Enabled: true, ListenAddress: "[::]:3366"}}},
			},
			clientGetOSServiceOVN: []queue.Item[incusosapi.ServiceOVN]{
				// one (reference)
				{Value: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Enabled: true, Database: "ssl:[fd00::1]:6641"}}},
				// two
				{Value: incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{Enabled: true, Database: "ssl:[fd00::2]:6641"}}},
			},

			assertErr: assertInconsistent("OVN configuration mismatch", servicesConfigMismatchHint),
		},
		{
			name: "error - service iSCSI not equal",
			servers: []provisioning.Server{
				{
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				// one (reference)
				{Value: incusosapi.ServiceISCSI{Config: incusosapi.ServiceISCSIConfig{Enabled: true, Targets: []incusosapi.ServiceISCSITarget{{Target: "iqn.one"}}}}},
				// two
				{Value: incusosapi.ServiceISCSI{Config: incusosapi.ServiceISCSIConfig{Enabled: true, Targets: []incusosapi.ServiceISCSITarget{{Target: "iqn.two"}}}}},
			},

			assertErr: assertInconsistent("iSCSI configuration mismatch", servicesConfigMismatchHint),
		},
		{
			name: "error - service iSCSI not equal - revert enabled LVM",
			servers: []provisioning.Server{
				{
					ID:   1,
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
				{
					ID:   2,
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
							{
								Name:    "incus-ceph",
								Version: "1",
							},
							{
								Name:    "incus-linstor",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				// one (reference)
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{
							Interfaces: []incusosapi.SystemNetworkInterface{
								{
									VLANTags: []int{
										1,
									},
								},
							},
						},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				// one (reference)
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
				// two
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{
							Pools: []incusosapi.SystemStoragePool{
								{
									Name: "local",
									Type: "custom",
								},
							},
						},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two, the state is read only and is not written back on revert.
				{
					Value: incusosapi.ServiceLVM{
						State: incusosapi.ServiceLVMState{
							PVs: []incusosapi.ServiceLVMPV{
								{
									PVName: "/dev/sdb",
								},
							},
						},
						Config: incusosapi.ServiceLVMConfig{
							Enabled: false,
						},
					},
				},
				// two, read back after LVM is enabled.
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientUpdateOSService: []queue.Item[incusosapi.ServiceLVM]{
				// LVM is enabled on two.
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
				// The later iSCSI mismatch reverts two to its previous config.
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled: false,
						},
					},
				},
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				// one (reference)
				{Value: incusosapi.ServiceISCSI{Config: incusosapi.ServiceISCSIConfig{Enabled: true, Targets: []incusosapi.ServiceISCSITarget{{Target: "iqn.one"}}}}},
				// two
				{Value: incusosapi.ServiceISCSI{Config: incusosapi.ServiceISCSIConfig{Enabled: true, Targets: []incusosapi.ServiceISCSITarget{{Target: "iqn.two"}}}}},
			},

			assertErr: assertInconsistent("iSCSI configuration mismatch", servicesConfigMismatchHint),
		},
		{
			name: "error - LVM system_id conflict with a later server - revert enabled LVM",
			servers: []provisioning.Server{
				{
					ID:   1,
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
				{
					ID:   3,
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
				{
					ID:   4,
					Name: "three",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{},
					},
				},
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{},
					},
				},
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{},
					},
				},
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{},
					},
				},
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// two, LVM is not enabled. Its ID gives system_id 3.
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  false,
							SystemID: 0,
						},
					},
				},
				// two, read back after LVM is enabled.
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 3,
						},
					},
				},
				// three, already uses system_id 3.
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 3,
						},
					},
				},
			},
			clientUpdateOSService: []queue.Item[incusosapi.ServiceLVM]{
				// LVM is enabled on two.
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 3,
						},
					},
				},
				// The conflict with three reverts two to its previous config.
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  false,
							SystemID: 0,
						},
					},
				},
			},

			assertErr: assertInconsistent("LVM configuration mismatch, found multiple systems with system_id 3", ""),
		},
		{
			name: "error - read back client.GetOSServiceLVM - revert enabled LVM",
			servers: []provisioning.Server{
				{
					ID:   1,
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
				{
					ID:   2,
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{},
					},
				},
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{},
					},
				},
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:      true,
							SystemID:     1,
							SkipDiscards: true,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  false,
							SystemID: 0,
						},
					},
				},
				// two, read back after LVM is enabled.
				{Err: boom.Error},
			},
			clientUpdateOSService: []queue.Item[incusosapi.ServiceLVM]{
				// LVM is enabled on two.
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:      true,
							SystemID:     2,
							SkipDiscards: true,
						},
					},
				},
				// The failed read back reverts two to its previous config.
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  false,
							SystemID: 0,
						},
					},
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - added server drops skip_discards - revert enabled LVM",
			servers: []provisioning.Server{
				{
					ID:   1,
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
				{
					ID:   2,
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{},
					},
				},
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{},
					},
				},
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:      true,
							SystemID:     1,
							SkipDiscards: true,
						},
					},
				},
				// two
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  false,
							SystemID: 0,
						},
					},
				},
				// two, read back after LVM is enabled. Old IncusOS drops skip_discards.
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
			},
			clientUpdateOSService: []queue.Item[incusosapi.ServiceLVM]{
				// LVM is enabled on two.
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:      true,
							SystemID:     2,
							SkipDiscards: true,
						},
					},
				},
				// The mismatch reverts two to its previous config.
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  false,
							SystemID: 0,
						},
					},
				},
			},

			assertErr: assertInconsistent(`Server "two" did not apply the LVM settings io_timeout 10, watchdog_timeout 60, skip_discards true, found io_timeout 10, watchdog_timeout 60, skip_discards false. Its IncusOS version does not support them`, ""),
		},
		{
			name: "error - LVM system_id conflict detected before LVM is enabled",
			servers: []provisioning.Server{
				{
					ID:   1,
					Name: "one",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
				{
					ID:   3,
					Name: "three",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
				{
					ID:   2,
					Name: "two",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "1",
							},
						},
					},
				},
			},
			clientGetNetworkConfig: []queue.Item[provisioning.ServerSystemNetwork]{
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{},
					},
				},
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{},
					},
				},
				{
					Value: incusosapi.SystemNetwork{
						Config: &incusosapi.SystemNetworkConfig{},
					},
				},
			},
			clientGetStorageConfig: []queue.Item[provisioning.ServerSystemStorage]{
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{},
					},
				},
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{},
					},
				},
				{
					Value: incusosapi.SystemStorage{
						Config: incusosapi.SystemStorageConfig{},
					},
				},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// one (reference)
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 1,
						},
					},
				},
				// three, an existing member uses system_id 2.
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  true,
							SystemID: 2,
						},
					},
				},
				// two, LVM is not enabled. Its ID would give system_id 2.
				{
					Value: incusosapi.ServiceLVM{
						Config: incusosapi.ServiceLVMConfig{
							Enabled:  false,
							SystemID: 0,
						},
					},
				},
			},

			assertErr: assertInconsistent("LVM configuration mismatch, found multiple systems with system_id 2", ""),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			client := &adapterMock.ClusterClientPortMock{
				GetNetworkConfigFunc: func(ctx context.Context, server provisioning.Server) (provisioning.ServerSystemNetwork, error) {
					return queue.Pop(t, &tc.clientGetNetworkConfig)
				},
				GetStorageConfigFunc: func(ctx context.Context, server provisioning.Server) (provisioning.ServerSystemStorage, error) {
					return queue.Pop(t, &tc.clientGetStorageConfig)
				},
				GetOSServiceLVMFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceLVM, error) {
					return queue.Pop(t, &tc.clientGetOSServiceLVM)
				},
				GetOSServiceISCSIFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceISCSI, error) {
					return queue.Pop(t, &tc.clientGetOSServiceISCSI)
				},
				GetOSServiceMultipathFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceMultipath, error) {
					return queue.Pop(t, &tc.clientGetOSServiceMultipath)
				},
				GetOSServiceNVMEFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceNVME, error) {
					return queue.Pop(t, &tc.clientGetOSServiceNVME)
				},
				GetOSServiceCephFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceCeph, error) {
					return queue.Pop(t, &tc.clientGetOSServiceCeph)
				},
				GetOSServiceLinstorFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceLinstor, error) {
					return queue.Pop(t, &tc.clientGetOSServiceLinstor)
				},
				GetOSServiceOVNFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceOVN, error) {
					return queue.Pop(t, &tc.clientGetOSServiceOVN)
				},
				UpdateOSServiceFunc: func(ctx context.Context, server provisioning.Server, name string, config any) error {
					wantConfig, err := queue.Pop(t, &tc.clientUpdateOSService)
					require.Equal(t, "lvm", name, "only the lvm service is updated")
					require.Equal(t, wantConfig, config, "the lvm settings of the cluster are applied")
					return err
				},
			}

			clusterSvc := provisioningCluster.New(
				nil,
				nil,
				client,
				nil,
				nil,
				nil,
				nil,
				nil,
			)

			// Run test
			err := clusterSvc.CheckClusteringServerConsistency(t.Context(), tc.servers)

			// Assert
			tc.assertErr(t, err)

			require.Empty(t, tc.clientGetNetworkConfig)
			require.Empty(t, tc.clientGetStorageConfig)
			require.Empty(t, tc.clientGetOSServiceLVM)
			require.Empty(t, tc.clientGetOSServiceISCSI)
			require.Empty(t, tc.clientGetOSServiceMultipath)
			require.Empty(t, tc.clientGetOSServiceNVME)
			require.Empty(t, tc.clientGetOSServiceCeph)
			require.Empty(t, tc.clientGetOSServiceLinstor)
			require.Empty(t, tc.clientGetOSServiceOVN)
			require.Empty(t, tc.clientUpdateOSService)
		})
	}
}

func TestSystemStoragePool_fieldCount(t *testing.T) {
	t.Parallel()

	require.Equal(t, 21, reflect.TypeOf(incusosapi.SystemStoragePool{}).NumField(), "number of fields in incusosapi.SystemStoragePool changed, revisit read only and server specific device fields in checkClusteringServerConsistency")
}

func TestClusterService_RemoveServer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                                   string
		serverSvcGetAllWithFilter              provisioning.Servers
		serverSvcGetAllWithFilterErr           error
		inventorySyncerErr                     error
		inventorySvcGetAllWithFilter           []queue.Item[inventory.InventoryAggregates]
		clientIncusClientErr                   error
		serverSvcUpdateErr                     queue.Errs
		incusClientGetClusterMemberErr         error
		incusClientUpdateClusterMemberErr      error
		incusClientGetServerErr                error
		incusClientUpdateServerErr             error
		incusClientDeleteStoragePoolVolumeErrs queue.Errs
		serverSvcFactoryResetByNameErr         error
		serverSvcDetachFromClusterErr          error
		clientPingErrs                         queue.Errs
		incusClientDeleteClusterMemberErr      error
		incusClientHasExtension                bool
		forceArg                               bool

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name:                    "success",
			incusClientHasExtension: true,
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "serverTwo",
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{
					Value: inventory.InventoryAggregates{
						{
							StorageVolumes: inventory.StorageVolumes{
								{
									Name: "custom/backups",
								},
								{
									Name: "custom/images",
								},
								{
									Name: "custom/logs",
								},
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},

		{
			name:                         "error - serverSvc.GetAllWithFilter",
			serverSvcGetAllWithFilterErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name: "error - cluster minimum size",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name: "serverOne",
				},
				// cluster only has 1 server
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				errassert.DomainError(domain.ErrOperationNotPermitted, api.ErrorReasonClusterTooSmall)(tt, err, a...)
				errassert.UserMessageContains(`Cluster "one" has 1 servers, removing 1 of them would leave the cluster without any server`)(tt, err, a...)
				errassert.HintIs("Keep at least one server in the cluster or delete the cluster instead.")(tt, err, a...)
			},
			assertLog: log.Empty,
		},
		{
			name: "error - server not part of cluster",
			serverSvcGetAllWithFilter: provisioning.Servers{
				// serverOne is not part of cluster
				{
					Name: "serverTwo",
				},
				{
					Name: "serverThree",
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				errassert.DomainError(domain.ErrNotFound, api.ErrorReasonServerNotClusterMember)(tt, err, a...)
				errassert.UserMessageContains(`Server "serverOne" is not a member of cluster "one"`)(tt, err, a...)
			},
			assertLog: log.Empty,
		},
		{
			name: "error - server not evacuated",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
				},
				{
					Name: "serverTwo",
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				errassert.DomainError(domain.ErrOperationNotPermitted, api.ErrorReasonServerNotEvacuated)(tt, err, a...)
				errassert.UserMessageContains(`Server "serverOne" can not be removed from cluster "one", it is not evacuated`)(tt, err, a...)
				errassert.HintIs("Evacuate the server first or use the force option.")(tt, err, a...)
			},
			assertLog: log.Empty,
		},
		{
			name: "error - ResyncInventoryByName",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "serverTwo",
				},
			},
			inventorySyncerErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name: "error - inventorySvc.GetAllWithFilter",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "serverTwo",
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name: "error - local resources - instances",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "serverTwo",
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{
					Value: inventory.InventoryAggregates{
						{
							Instances: inventory.Instances{
								{
									Name: "instance",
								},
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				errassert.ReasonIs(api.ErrorReasonServerHasInstances)(tt, err, a...)
				errassert.UserMessageContains(`Server "serverOne" can not be removed from cluster "one", it still has instances (instance)`)(tt, err, a...)
				errassert.HintIs("Move or delete the instances first or use the force option.")(tt, err, a...)
			},
			assertLog: log.Empty,
		},
		{
			name: "error - local resources - storage volumes",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "serverTwo",
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{
					Value: inventory.InventoryAggregates{
						{
							StorageVolumes: inventory.StorageVolumes{
								{
									Name: "custom/some_volume",
								},
								{
									Name: "image/some_image",
								},
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				errassert.ReasonIs(api.ErrorReasonServerHasCustomVolumes)(tt, err, a...)
				errassert.UserMessageContains(`Server "serverOne" can not be removed from cluster "one", it still has custom storage volumes`)(tt, err, a...)
				errassert.HintIs("Move or delete the custom storage volumes first or use the force option.")(tt, err, a...)
			},
			assertLog: log.Empty,
		},
		{
			name: "error - local resources - image only present on removed server",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "serverTwo",
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{
					Value: inventory.InventoryAggregates{},
				},
				{
					Err: boom.Error,
				},
			},
			incusClientHasExtension: true,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name: "error - local resources - image only present on removed server",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "serverTwo",
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{
					Value: inventory.InventoryAggregates{
						{
							Images: inventory.Images{
								{
									Cluster:     "one",
									ProjectName: "default",
									Name:        "img-fingerprint",
									Object: inventory.IncusImageWrapper{
										Image: incusapi.Image{
											Locations: []string{"serverOne"},
										},
									},
								},
							},
						},
					},
				},
			},
			incusClientHasExtension: true,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				errassert.ReasonIs(api.ErrorReasonImagesOnlyOnRemovedServers)(tt, err, a...)
				errassert.UserMessageContains("are only present on the servers being removed")(tt, err, a...)
				errassert.HintIs("Copy the images to a server, which stays in the cluster, or use the force option.")(tt, err, a...)
			},
			assertLog: log.Empty,
		},
		{
			name: "success - image also present on surviving server",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "serverTwo",
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{
					Value: inventory.InventoryAggregates{
						{
							Images: inventory.Images{
								{
									Cluster:     "one",
									ProjectName: "default",
									Name:        "img-fingerprint",
									Object: inventory.IncusImageWrapper{
										Image: incusapi.Image{
											Locations: []string{"serverOne", "serverTwo"},
										},
									},
								},
							},
						},
					},
				},
			},
			incusClientHasExtension: true,

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name: "success - image_locations extension not supported, check skipped",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "serverTwo",
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{
					Value: inventory.InventoryAggregates{},
				},
			},
			incusClientHasExtension: false,

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name: "error - client.IncusClient",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "serverTwo",
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{},
			},
			clientIncusClientErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name: "error - incusClient.GetClusterMember",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "serverTwo",
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{},
			},
			incusClientGetClusterMemberErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name: "error - incusClient.UpdateClusterMember",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "serverTwo",
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{},
			},
			incusClientUpdateClusterMemberErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name: "error - incusClient.GetServer",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "serverTwo",
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{},
			},
			incusClientGetServerErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name: "error - incusClient.UpdateServer",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "serverTwo",
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{},
			},
			incusClientUpdateServerErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name: "error - incusClient.DeleteStoragePoolVolume",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "serverTwo",
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{},
			},
			incusClientDeleteStoragePoolVolumeErrs: queue.Errs{
				domain.NewErrorf(domain.ErrNotFound, "", "Storage pool not found"),
				boom.Error,
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name: "error - serverSvc.FactoryResetByName",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "serverTwo",
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{},
			},
			serverSvcFactoryResetByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name: "error - incusClient.DeleteClusterMember",
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "serverTwo",
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{},
			},
			incusClientDeleteClusterMemberErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},

		{
			name:                    "success - force with unreachable server",
			forceArg:                true,
			incusClientHasExtension: true,
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					// Server is neither evacuated nor reachable.
					Name:   "serverOne",
					Status: api.ServerStatusOffline,
				},
				{
					Name:   "serverTwo",
					Status: api.ServerStatusReady,
				},
			},
			inventorySyncerErr: boom.Error,
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{},
			},
			incusClientGetServerErr:        boom.Error,
			serverSvcFactoryResetByNameErr: boom.Error, // must not be called

			assertErr: require.NoError,
			assertLog: log.Contains("Forceful server removal"),
		},
		{
			name:                    "success - force with lost local resources",
			forceArg:                true,
			incusClientHasExtension: true,
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusOffline,
				},
				{
					Name:   "serverTwo",
					Status: api.ServerStatusReady,
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{
					Value: inventory.InventoryAggregates{
						{
							Instances: inventory.Instances{
								{
									Name: "instanceOne",
								},
							},
							StorageVolumes: inventory.StorageVolumes{
								{
									Name: "custom/data",
								},
							},
							Images: inventory.Images{
								{
									Name:        "imageOne",
									ProjectName: "default",
									Object: inventory.IncusImageWrapper{
										Image: incusapi.Image{
											Locations: []string{"serverOne"},
										},
									},
								},
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Contains("Forceful server removal ignores blocking condition"),
		},
		{
			name:     "success - force with server already removed from incus cluster",
			forceArg: true,
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusOffline,
				},
				{
					Name:   "serverTwo",
					Status: api.ServerStatusReady,
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{},
			},
			incusClientDeleteClusterMemberErr: domain.NewErrorf(domain.ErrNotFound, "", "Cluster member not found"),

			assertErr: require.NoError,
			assertLog: log.Contains("Forceful server removal"),
		},
		{
			name:     "error - force - no reachable server left in cluster",
			forceArg: true,
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusOffline,
				},
				{
					Name:   "serverTwo",
					Status: api.ServerStatusOffline,
				},
			},
			clientPingErrs: queue.Errs{boom.Error},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				errassert.UserMessageContains(`None of the remaining servers of cluster "one" is reachable to perform the removal`)(tt, err, a...)
			},
			assertLog: log.Empty,
		},
		{
			name:     "error - force - serverSvc.DetachFromCluster",
			forceArg: true,
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusOffline,
				},
				{
					Name:   "serverTwo",
					Status: api.ServerStatusReady,
				},
			},
			inventorySvcGetAllWithFilter: []queue.Item[inventory.InventoryAggregates]{
				{},
			},
			serverSvcDetachFromClusterErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Contains("Forceful server removal"),
		},
		{
			name:     "error - force - cluster minimum size",
			forceArg: true,
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name: "serverOne",
				},
				// cluster only has 1 server
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				errassert.DomainError(domain.ErrOperationNotPermitted, api.ErrorReasonClusterTooSmall)(tt, err, a...)
				errassert.UserMessageContains(`Cluster "one" has 1 servers, removing 1 of them would leave the cluster without any server`)(tt, err, a...)
				errassert.HintIs("Keep at least one server in the cluster or delete the cluster instead.")(tt, err, a...)
			},
			assertLog: log.Empty,
		},
		{
			name:     "error - force - server not part of cluster",
			forceArg: true,
			serverSvcGetAllWithFilter: provisioning.Servers{
				// serverOne is not part of cluster
				{
					Name: "serverTwo",
				},
				{
					Name: "serverThree",
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrNotFound)
			},
			assertLog: log.Empty,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, true)

			repo := &mock.ClusterRepoMock{}

			serverSvc := &serviceMock.ServerServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return tc.serverSvcGetAllWithFilter, tc.serverSvcGetAllWithFilterErr
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server, force, updateSystem, bmcConnectionTest bool) error {
					return tc.serverSvcUpdateErr.PopOrNil(t)
				},
				FactoryResetByNameFunc: func(ctx context.Context, name string, tokenID *uuid.UUID, tokenSeedName *string, force bool) error {
					return tc.serverSvcFactoryResetByNameErr
				},
				DetachFromClusterFunc: func(ctx context.Context, name string) error {
					return tc.serverSvcDetachFromClusterErr
				},
			}

			var incusClient *adapterMock.InstanceServerMock
			incusClient = &adapterMock.InstanceServerMock{
				HasExtensionFunc: func(extension string) bool {
					return tc.incusClientHasExtension
				},
				GetClusterMemberFunc: func(name string) (*incusapi.ClusterMember, string, error) {
					return &incusapi.ClusterMember{}, "", tc.incusClientGetClusterMemberErr
				},
				UpdateClusterMemberFunc: func(name string, member incusapi.ClusterMemberPut, ETag string) error {
					return tc.incusClientUpdateClusterMemberErr
				},
				UseTargetFunc: func(name string) incusclient.InstanceServer {
					return incusClient
				},
				GetServerFunc: func() (*incusapi.Server, string, error) {
					return &incusapi.Server{
						ServerUntrusted: incusapi.ServerUntrusted{
							ServerPut: incusapi.ServerPut{
								Config: incusapi.ConfigMap{
									"storage.backups": "local/backups",
									"storage.images":  "local/images",
									"storage.logs":    "local/logs",
								},
							},
						},
					}, "", tc.incusClientGetServerErr
				},
				UpdateServerFunc: func(server incusapi.ServerPut, ETag string) error {
					return tc.incusClientUpdateServerErr
				},
				DeleteStoragePoolVolumeFunc: func(pool, volType, name string) error {
					return tc.incusClientDeleteStoragePoolVolumeErrs.PopOrNil(t)
				},
				DeleteClusterMemberFunc: func(name string, force bool) error {
					return tc.incusClientDeleteClusterMemberErr
				},
			}

			client := &adapterMock.ClusterClientPortMock{
				IncusClientFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (provisioning.InstanceServer, error) {
					return incusClient, tc.clientIncusClientErr
				},
				PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
					return tc.clientPingErrs.PopOrNil(t)
				},
			}

			inventorySvc := &inventoryServiceMock.InventoryAggregateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter inventory.InventoryAggregateFilter) (inventory.InventoryAggregates, error) {
					return queue.PopRetainLast(t, &tc.inventorySvcGetAllWithFilter)
				},
			}

			inventorySyncer := &serviceMock.InventorySyncerMock{
				SyncClusterFunc: func(ctx context.Context, clusterName string) error {
					return tc.inventorySyncerErr
				},
			}

			clusterSvc := provisioningCluster.New(
				repo,
				nil,
				client,
				serverSvc,
				nil,
				map[domain.ResourceType]provisioning.InventorySyncer{
					"test": inventorySyncer,
				},
				nil,
				inventorySvc,
				provisioningCluster.WithRemoveServerFactoryResetWaitDelay(0),
				provisioningCluster.WithRemoveServerDeleteClusterMemberRetryDelay(0),
				provisioningCluster.WithRemoveServerDeleteClusterMemberRetryTimeout(100*time.Millisecond),
			)

			// Run test
			err := clusterSvc.RemoveServer(ctx, "one", []string{"serverOne"}, tc.forceArg)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
		})
	}
}

func TestClusterService_GetAll(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		repoGetAllClusters provisioning.Clusters
		repoGetAllErr      error

		assertErr require.ErrorAssertionFunc
		count     int
	}{
		{
			name: "success",
			repoGetAllClusters: provisioning.Clusters{
				provisioning.Cluster{
					Name:          "one",
					ServerNames:   []string{"server1", "server2"},
					ConnectionURL: "http://one/",
				},
				provisioning.Cluster{
					Name:          "one",
					ServerNames:   []string{"server1", "server2"},
					ConnectionURL: "http://one/",
				},
			},

			assertErr: require.NoError,
			count:     2,
		},
		{
			name:          "error - repo",
			repoGetAllErr: boom.Error,

			assertErr: boom.ErrorIs,
			count:     0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &mock.ClusterRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Clusters, error) {
					return tc.repoGetAllClusters, tc.repoGetAllErr
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, nil, nil, nil, nil, nil, nil)

			// Run test
			clusters, err := clusterSvc.GetAll(context.Background())

			// Assert
			tc.assertErr(t, err)
			require.Len(t, clusters, tc.count)
		})
	}
}

func TestClusterService_GetAllWithFilter(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                      string
		filter                    provisioning.ClusterFilter
		repoGetAllWithFilter      provisioning.Clusters
		repoGetAllWithFilterErr   error
		serverSvcGetAllWithFilter []queue.Item[provisioning.Servers]

		assertErr require.ErrorAssertionFunc
		count     int
	}{
		{
			name:   "success - no filter expression",
			filter: provisioning.ClusterFilter{},
			repoGetAllWithFilter: provisioning.Clusters{
				provisioning.Cluster{
					Name: "one",
				},
				provisioning.Cluster{
					Name: "two",
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				{
					Value: provisioning.Servers{
						{
							Name: "server1",
							VersionData: api.ServerVersionData{
								NeedsUpdate:   new(false),
								NeedsReboot:   new(false),
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name: "server2",
							VersionData: api.ServerVersionData{
								NeedsUpdate:   new(false),
								NeedsReboot:   new(false),
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
				{
					Value: provisioning.Servers{
						{
							Name: "serverA",
							VersionData: api.ServerVersionData{
								NeedsUpdate:   new(false),
								NeedsReboot:   new(false),
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name: "serverB",
							VersionData: api.ServerVersionData{
								NeedsUpdate:   new(false),
								NeedsReboot:   new(false),
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			count:     2,
		},
		{
			name: "success - with filter expression",
			filter: provisioning.ClusterFilter{
				Expression: new(`name == "one"`),
			},
			repoGetAllWithFilter: provisioning.Clusters{
				provisioning.Cluster{
					Name: "one",
				},
				provisioning.Cluster{
					Name: "two",
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				{
					Value: provisioning.Servers{
						{
							Name: "server1",
							VersionData: api.ServerVersionData{
								NeedsUpdate:   new(false),
								NeedsReboot:   new(false),
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name: "server2",
							VersionData: api.ServerVersionData{
								NeedsUpdate:   new(false),
								NeedsReboot:   new(false),
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			count:     1,
		},
		{
			name: "error - non bool expression",
			filter: provisioning.ClusterFilter{
				Expression: new(`"string"`), // invalid, does evaluate to string instead of boolean.
			},
			repoGetAllWithFilter: provisioning.Clusters{
				provisioning.Cluster{
					Name: "one",
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(tt, err, "Failed to compile filter expression:")
			},
			count: 0,
		},
		{
			name: "error - filter expression too long",
			filter: provisioning.ClusterFilter{
				Expression: new(strings.Repeat("(", 500_000)),
			},

			assertErr: errassert.ValidationErrorContains("Expression is too long"),
			count:     0,
		},
		{
			name: "error - filter expression run",
			filter: provisioning.ClusterFilter{
				Expression: new(`fromBase64("~invalid") == ""`), // invalid, returns runtime error during evauluation of the expression.
			},
			repoGetAllWithFilter: provisioning.Clusters{
				provisioning.Cluster{
					Name: "one",
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(t, err, "Failed to execute filter expression:")
			},
			count: 0,
		},
		{
			name:                    "error - repo",
			repoGetAllWithFilterErr: boom.Error,

			assertErr: boom.ErrorIs,
			count:     0,
		},
		{
			name:   "error - serverSvc.GetAllWithFilter",
			filter: provisioning.ClusterFilter{},
			repoGetAllWithFilter: provisioning.Clusters{
				provisioning.Cluster{
					Name: "one",
				},
				provisioning.Cluster{
					Name: "two",
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &mock.ClusterRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Clusters, error) {
					return tc.repoGetAllWithFilter, tc.repoGetAllWithFilterErr
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return queue.Pop(t, &tc.serverSvcGetAllWithFilter)
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, nil, serverSvc, nil, nil, nil, nil)

			// Run test
			cluster, err := clusterSvc.GetAllWithFilter(context.Background(), tc.filter)

			// Assert
			tc.assertErr(t, err)
			require.Len(t, cluster, tc.count)
			require.Empty(t, tc.serverSvcGetAllWithFilter)
		})
	}
}

func TestClusterService_GetAllNames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		repoGetAllNames    []string
		repoGetAllNamesErr error

		assertErr require.ErrorAssertionFunc
		count     int
	}{
		{
			name: "success",
			repoGetAllNames: []string{
				"one", "two",
			},

			assertErr: require.NoError,
			count:     2,
		},
		{
			name:               "error - repo",
			repoGetAllNamesErr: boom.Error,

			assertErr: boom.ErrorIs,
			count:     0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &mock.ClusterRepoMock{
				GetAllNamesFunc: func(ctx context.Context) ([]string, error) {
					return tc.repoGetAllNames, tc.repoGetAllNamesErr
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, nil, nil, nil, nil, nil, nil)

			// Run test
			clusterNames, err := clusterSvc.GetAllNames(context.Background())

			// Assert
			tc.assertErr(t, err)
			require.Len(t, clusterNames, tc.count)
		})
	}
}

func TestClusterService_GetAllNamesWithFilter(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                         string
		filter                       provisioning.ClusterFilter
		repoGetAllNamesWithFilter    []string
		repoGetAllNamesWithFilterErr error

		assertErr require.ErrorAssertionFunc
		count     int
	}{
		{
			name:   "success - no filter expression",
			filter: provisioning.ClusterFilter{},
			repoGetAllNamesWithFilter: []string{
				"one", "two",
			},

			assertErr: require.NoError,
			count:     2,
		},
		{
			name: "success - with filter expression",
			filter: provisioning.ClusterFilter{
				Expression: new(`name matches "one"`),
			},
			repoGetAllNamesWithFilter: []string{
				"one", "two",
			},

			assertErr: require.NoError,
			count:     1,
		},
		{
			name: "error - non bool expression",
			filter: provisioning.ClusterFilter{
				Expression: new(`"string"`), // invalid, does evaluate to string instead of boolean.
			},
			repoGetAllNamesWithFilter: []string{
				"one",
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(tt, err, "Failed to compile filter expression:")
			},
			count: 0,
		},
		{
			name: "error - filter expression too long",
			filter: provisioning.ClusterFilter{
				Expression: new(strings.Repeat("(", 500_000)),
			},

			assertErr: errassert.ValidationErrorContains("Expression is too long"),
			count:     0,
		},
		{
			name: "error - filter expression run",
			filter: provisioning.ClusterFilter{
				Expression: new(`fromBase64("~invalid") == ""`), // invalid, returns runtime error during evauluation of the expression.
			},
			repoGetAllNamesWithFilter: []string{
				"one",
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(tt, err, "Failed to execute filter expression:")
			},
			count: 0,
		},
		{
			name:                         "error - repo",
			repoGetAllNamesWithFilterErr: boom.Error,

			assertErr: boom.ErrorIs,
			count:     0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &mock.ClusterRepoMock{
				GetAllNamesFunc: func(ctx context.Context) ([]string, error) {
					return tc.repoGetAllNamesWithFilter, tc.repoGetAllNamesWithFilterErr
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, nil, nil, nil, nil, nil, nil)

			// Run test
			clusterIDs, err := clusterSvc.GetAllNamesWithFilter(context.Background(), tc.filter)

			// Assert
			tc.assertErr(t, err)
			require.Len(t, clusterIDs, tc.count)
		})
	}
}

func TestClusterService_GetByName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                         string
		nameArg                      string
		repoGetByNameCluster         *provisioning.Cluster
		repoGetByNameErr             error
		serverSvcGetAllWithFilter    provisioning.Servers
		serverSvcGetAllWithFilterErr error

		assertErr   require.ErrorAssertionFunc
		wantCluster *provisioning.Cluster
	}{
		{
			name:    "success",
			nameArg: "one",
			repoGetByNameCluster: &provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name: "server1",
					VersionData: api.ServerVersionData{
						NeedsUpdate:   new(false),
						NeedsReboot:   new(false),
						InMaintenance: new(api.NotInMaintenance),
					},
				},
				{
					Name: "server2",
					VersionData: api.ServerVersionData{
						NeedsUpdate:   new(false),
						NeedsReboot:   new(false),
						InMaintenance: new(api.NotInMaintenance),
					},
				},
			},

			assertErr: require.NoError,
			wantCluster: &provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
				UpdateStatus: api.ClusterUpdateStatus{
					NeedsUpdate:   []string{},
					NeedsReboot:   []string{},
					InMaintenance: []string{},
				},
			},
		},
		{
			name:    "success - with update status",
			nameArg: "one",
			repoGetByNameCluster: &provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2", "server3", "server4"},
				ConnectionURL: "http://one/",
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name: "server1",
					VersionData: api.ServerVersionData{
						NeedsUpdate:   new(true),
						NeedsReboot:   new(false),
						InMaintenance: new(api.NotInMaintenance),
					},
				},
				{
					Name: "server2",
					VersionData: api.ServerVersionData{
						NeedsUpdate:   new(false),
						NeedsReboot:   new(true),
						InMaintenance: new(api.NotInMaintenance),
					},
				},
				{
					Name: "server3",
					VersionData: api.ServerVersionData{
						NeedsUpdate:   new(false),
						NeedsReboot:   new(false),
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{
					Name: "server4",
					VersionData: api.ServerVersionData{
						NeedsUpdate:   new(false),
						NeedsReboot:   new(false),
						InMaintenance: new(api.InMaintenanceRestoring),
					},
				},
			},

			assertErr: require.NoError,
			wantCluster: &provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2", "server3", "server4"},
				ConnectionURL: "http://one/",
				UpdateStatus: api.ClusterUpdateStatus{
					NeedsUpdate:   []string{"server1"},
					NeedsReboot:   []string{"server2"},
					InMaintenance: []string{"server3", "server4"},
				},
			},
		},
		{
			name:    "success - with update status error",
			nameArg: "one",
			repoGetByNameCluster: &provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1"},
				ConnectionURL: "http://one/",
				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressError,
						Error:      "error",
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					Name: "server1",
					VersionData: api.ServerVersionData{
						NeedsUpdate:   new(true),
						NeedsReboot:   new(false),
						InMaintenance: new(api.NotInMaintenance),
					},
				},
			},

			assertErr: require.NoError,
			wantCluster: &provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1"},
				ConnectionURL: "http://one/",
				UpdateStatus: api.ClusterUpdateStatus{
					NeedsUpdate:   []string{"server1"},
					NeedsReboot:   []string{},
					InMaintenance: []string{},
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress:        api.ClusterUpdateInProgressError,
						Error:             "error",
						StatusDescription: new("error"),
					},
				},
			},
		},
		{
			name:    "error - name empty",
			nameArg: "", // invalid

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
			},
		},
		{
			name:             "error - repo",
			nameArg:          "one",
			repoGetByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:    "error - serverSvc.GetAllWithFilter",
			nameArg: "one",
			repoGetByNameCluster: &provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
			},
			serverSvcGetAllWithFilterErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByNameCluster, tc.repoGetByNameErr
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return tc.serverSvcGetAllWithFilter, tc.serverSvcGetAllWithFilterErr
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, nil, serverSvc, nil, nil, nil, nil)

			// Run test
			cluster, err := clusterSvc.GetByName(context.Background(), tc.nameArg)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantCluster, cluster)
		})
	}
}

func TestClusterService_Update(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                         string
		argUpdateServers             bool
		cluster                      provisioning.Cluster
		repoGetByName                *provisioning.Cluster
		repoGetByNameErr             error
		repoUpdateErrs               queue.Errs
		serverSvcGetAllWithFilter    []provisioning.Server
		serverSvcGetAllWithFilterErr error
		serverSvcUpdateErrs          queue.Errs

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name:             "success",
			argUpdateServers: true,
			cluster: provisioning.Cluster{
				Name:          "one",
				ConnectionURL: "http://one/",
				Channel:       "stable",
			},
			repoGetByName: &provisioning.Cluster{
				Name:          "one",
				ConnectionURL: "http://one/",
				Channel:       "stable",
			},
			serverSvcGetAllWithFilter: []provisioning.Server{
				{
					Name: "one",
				},
				{
					Name: "two",
				},
			},

			assertErr: require.NoError,
			assertLog: log.Noop,
		},
		{
			name:             "success - without servers update",
			argUpdateServers: false,
			cluster: provisioning.Cluster{
				Name:          "one",
				ConnectionURL: "http://one/",
				Channel:       "stable",
			},

			assertErr: require.NoError,
			assertLog: log.Noop,
		},
		{
			name: "error - validation",
			cluster: provisioning.Cluster{
				Name:          "one",
				ConnectionURL: ":|\\", // invalid
				Channel:       "stable",
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
			assertLog: log.Noop,
		},
		{
			name: "error - repo.GetByName",
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server3"},
				ConnectionURL: "http://one/",
				Channel:       "stable",
			},
			repoGetByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Noop,
		},
		{
			name: "error - repo.Update",
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server3"},
				ConnectionURL: "http://one/",
				Channel:       "stable",
			},
			repoUpdateErrs: queue.Errs{
				boom.Error,
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Noop,
		},
		{
			name:             "error - serverSvc.GetAllNamesWithFilter",
			argUpdateServers: true,
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server3"},
				ConnectionURL: "http://one/",
				Channel:       "stable",
			},
			serverSvcGetAllWithFilterErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Noop,
		},
		{
			name:             "error - serverSvc.Update",
			argUpdateServers: true,
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server3"},
				ConnectionURL: "http://one/",
				Channel:       "stable",
			},
			repoGetByName: &provisioning.Cluster{
				Name:          "one",
				ConnectionURL: "http://one/",
				Channel:       "stable",
			},
			serverSvcGetAllWithFilter: []provisioning.Server{
				{
					Name: "one",
				},
				{
					Name: "two",
				},
			},
			serverSvcUpdateErrs: queue.Errs{
				boom.Error,
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Noop,
		},
		{
			name:             "error - serverSvc.Update - 2nd update - reverter errors",
			argUpdateServers: true,
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server3"},
				ConnectionURL: "http://one/",
				Channel:       "stable",
			},
			repoGetByName: &provisioning.Cluster{
				Name:          "one",
				ConnectionURL: "http://one/",
				Channel:       "stable",
			},
			serverSvcGetAllWithFilter: []provisioning.Server{
				{
					Name: "one",
				},
				{
					Name: "two",
				},
			},
			repoUpdateErrs: queue.Errs{
				nil,
				boom.Error,
			},
			serverSvcUpdateErrs: queue.Errs{
				nil,
				boom.Error,
				boom.Error,
			},

			assertErr: boom.ErrorIs,
			assertLog: func(t log.TestifyT, logBuf fmt.Stringer) {
				t.Helper()
				log.Contains("Failed to restore previous cluster state after failed to update servers of the cluster cluster=one err=boom!")(t, logBuf)
				log.Contains("Failed to restore previous server state after failed to update member server of cluster cluster=one server=one err=boom!")(t, logBuf)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, true)

			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
				UpdateFunc: func(ctx context.Context, in provisioning.Cluster) error {
					return tc.repoUpdateErrs.PopOrNil(t)
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return tc.serverSvcGetAllWithFilter, tc.serverSvcGetAllWithFilterErr
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server, force, updateSystem, bmcConnectionTest bool) error {
					return tc.serverSvcUpdateErrs.PopOrNil(t)
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, nil, serverSvc, nil, nil, nil, nil)

			// Run test
			err := clusterSvc.Update(ctx, tc.cluster, tc.argUpdateServers)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)

			require.Empty(t, tc.repoUpdateErrs)
			require.Empty(t, tc.serverSvcUpdateErrs)
		})
	}
}

func TestClusterService_Rename(t *testing.T) {
	tests := []struct {
		name          string
		oldName       string
		newName       string
		repoRenameErr error
		signalHandler func(t *testing.T, called *bool) func(ctx context.Context, cum lifecycle.ClusterUpdateMessage)

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:    "success",
			oldName: "one",
			newName: "one new",

			assertErr:     require.NoError,
			signalHandler: requireCallSignalHandler,
		},
		{
			name:    "error - old name empty",
			oldName: "", // invalid
			newName: "one new",

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:    "error - new name empty",
			oldName: "one",
			newName: "", // invalid

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:    "error - new name with path separator",
			oldName: "one",
			newName: "../../escape", // invalid

			assertErr:     errassert.ValidationErrorContains(`Invalid cluster, name can not contain any of`),
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:    "error - new name is parent directory",
			oldName: "one",
			newName: "..", // invalid

			assertErr:     errassert.ValidationErrorContains(`Invalid cluster, name can not be ".."`),
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:          "error - repo.Rename",
			oldName:       "one",
			newName:       "one new",
			repoRenameErr: boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &mock.ClusterRepoMock{
				RenameFunc: func(ctx context.Context, oldName string, newName string) error {
					require.Equal(t, tc.oldName, oldName)
					require.Equal(t, tc.newName, newName)
					return tc.repoRenameErr
				},
			}

			oldClusterUpdateSignal := lifecycle.ClusterUpdateSignal
			lifecycle.ClusterUpdateSignal = signals.NewSync[lifecycle.ClusterUpdateMessage]()
			defer func() {
				lifecycle.ClusterUpdateSignal = oldClusterUpdateSignal
			}()

			clusterSvc := provisioningCluster.New(repo, nil, nil, nil, nil, nil, nil, nil)

			var signalHandlerCalled bool
			lifecycle.ClusterUpdateSignal.AddListener(tc.signalHandler(t, &signalHandlerCalled))

			var signalsBeforeCommit int
			lifecycle.ClusterUpdateSignal.AddListener(func(ctx context.Context, cum lifecycle.ClusterUpdateMessage) {
				signalsBeforeCommit++
			})

			ctx, trans := transaction.Begin(context.Background())

			// Run test
			err := clusterSvc.Rename(ctx, tc.oldName, tc.newName)
			gotSignalsBeforeCommit := signalsBeforeCommit
			commitErr := trans.Commit()

			// Assert
			tc.assertErr(t, err)
			require.NoError(t, commitErr)
			require.Zero(t, gotSignalsBeforeCommit, "expect no signal before the rename is committed, because the listeners act on the new name")
			require.True(t, signalHandlerCalled, "expected signal handler to called, but it was not OR no call was expected, but it got called")
		})
	}
}

func TestClusterService_DeleteByName(t *testing.T) {
	tests := []struct {
		name                                string
		nameArg                             string
		force                               bool
		repoGetByNameCluster                *provisioning.Cluster
		repoGetByNameErr                    error
		repoDeleteByNameErr                 error
		serverSvcGetAllNamesWithFilterNames []string
		serverSvcGetAllNamesWithFilterErr   error

		assertErr     require.ErrorAssertionFunc
		signalHandler func(t *testing.T, called *bool) func(ctx context.Context, cum lifecycle.ClusterUpdateMessage)
	}{
		{
			name:    "success",
			nameArg: "one",
			repoGetByNameCluster: &provisioning.Cluster{
				UUID:   uuidgen.FromPattern(t, "1"),
				Status: api.ClusterStatusPending,
			},

			assertErr:     require.NoError,
			signalHandler: requireCallSignalHandler,
		},
		{
			name:    "success - force",
			nameArg: "one",
			force:   true,
			repoGetByNameCluster: &provisioning.Cluster{
				UUID:   uuidgen.FromPattern(t, "1"),
				Status: api.ClusterStatusPending,
			},

			assertErr:     require.NoError,
			signalHandler: requireCallSignalHandler,
		},
		{
			name:    "error - name empty",
			nameArg: "", // invalid

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                 "error - force - repo.DeleteByName",
			nameArg:              "one",
			force:                true,
			repoGetByNameCluster: &provisioning.Cluster{},
			repoDeleteByNameErr:  boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:             "error - force - repo.GetByName",
			nameArg:          "one",
			force:            true,
			repoGetByNameErr: boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:             "error - repo.GetByName",
			nameArg:          "one",
			repoGetByNameErr: boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:    "error - cluster state ready",
			nameArg: "one",
			repoGetByNameCluster: &provisioning.Cluster{
				Status: api.ClusterStatusReady,
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
				require.ErrorContains(tt, err, `can not be deleted while it is in state "ready"`)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:                 "error - cluster state not set",
			nameArg:              "one",
			repoGetByNameCluster: &provisioning.Cluster{},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
				require.ErrorContains(tt, err, "can not be deleted, its state is invalid")
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:    "error - cluster with linked servers",
			nameArg: "one",
			repoGetByNameCluster: &provisioning.Cluster{
				Status: api.ClusterStatusPending,
			},
			serverSvcGetAllNamesWithFilterNames: []string{"one"},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
				require.ErrorContains(tt, err, "still has 1 servers ([one])")
				errassert.HintIs("Remove the servers from the cluster first.")(tt, err, a...)
			},
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:    "error - serverSvc.GetallNamesWithFilter",
			nameArg: "one",
			repoGetByNameCluster: &provisioning.Cluster{
				Status: api.ClusterStatusPending,
			},
			serverSvcGetAllNamesWithFilterErr: boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
		{
			name:    "error - repo.DeleteByID",
			nameArg: "one",
			repoGetByNameCluster: &provisioning.Cluster{
				Status: api.ClusterStatusPending,
			},
			repoDeleteByNameErr: boom.Error,

			assertErr:     boom.ErrorIs,
			signalHandler: requireNoCallSignalHandler,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByNameCluster, tc.repoGetByNameErr
				},
				DeleteByNameFunc: func(ctx context.Context, name string) error {
					return tc.repoDeleteByNameErr
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				GetAllNamesWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) ([]string, error) {
					return tc.serverSvcGetAllNamesWithFilterNames, tc.serverSvcGetAllNamesWithFilterErr
				},
			}

			oldClusterUpdateSignal := lifecycle.ClusterUpdateSignal
			lifecycle.ClusterUpdateSignal = signals.NewSync[lifecycle.ClusterUpdateMessage]()
			defer func() {
				lifecycle.ClusterUpdateSignal = oldClusterUpdateSignal
			}()

			clusterSvc := provisioningCluster.New(repo, nil, nil, serverSvc, nil, nil, nil, nil)

			var signalHandlerCalled bool
			lifecycle.ClusterUpdateSignal.AddListener(tc.signalHandler(t, &signalHandlerCalled))

			var deletedUUID uuid.UUID
			lifecycle.ClusterUpdateSignal.AddListener(func(ctx context.Context, cum lifecycle.ClusterUpdateMessage) {
				deletedUUID = cum.UUID
			})

			// Run test
			err := clusterSvc.DeleteByName(context.Background(), tc.nameArg, tc.force)

			// Assert
			tc.assertErr(t, err)
			require.True(t, signalHandlerCalled, "expected signal handler to called, but it was not OR no call was expected, but it got called")

			// The UUID allows to remove the files of the cluster.
			if err == nil {
				require.Equal(t, tc.repoGetByNameCluster.UUID, deletedUUID)
			}
		})
	}
}

func TestDeleteAndFactoryResetByName(t *testing.T) {
	tests := []struct {
		name             string
		nameArg          string
		tokenArg         *uuid.UUID
		tokenSeedNameArg *string

		serverSvcGetAllWithFilter         provisioning.Servers
		serverSvcGetAllWithFilterErr      error
		clientPingErr                     error
		clientSystemFactoryResetErr       error
		tokenSvcGetTokenSeedByName        *provisioning.TokenSeed
		tokenSvcGetTokenSeedByNameErr     error
		tokenSvcCreate                    provisioning.Token
		tokenSvcCreateErr                 error
		tokenSvcGetTokenProviderConfig    *api.TokenProviderConfig
		tokenSvcGetTokenProviderConfigErr error
		repoDeleteByNameErr               error
		trustedClientCertificates         []string

		assertErr                   require.ErrorAssertionFunc
		wantApplicationsSeed        api.SeedApplications
		wantSystemFactoryResetCalls int
		signalHandler               func(t *testing.T, called *bool) func(ctx context.Context, cum lifecycle.ClusterUpdateMessage)
	}{
		{
			name:                      "success",
			nameArg:                   "one",
			trustedClientCertificates: []string{testcert.ClientCertificate},

			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					VersionData: api.ServerVersionData{
						Applications: []api.ApplicationVersionData{
							{
								Name: "debug",
							},
							{
								Name: "incus-lts-7.0",
							},
						},
					},
				},
				{},
			},
			tokenSvcCreate: provisioning.Token{
				UUID: uuidgen.FromPattern(t, "1"),
			},
			tokenSvcGetTokenProviderConfig: &api.TokenProviderConfig{
				Version: "1",
				SystemProviderConfig: incusosapi.SystemProviderConfig{
					Name: "operations-center",
					Config: map[string]string{
						"server_url":   "https://1.2.3.4:8443",
						"server_token": uuidgen.FromPattern(t, "1").String(),
					},
				},
			},

			assertErr: require.NoError,
			wantApplicationsSeed: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "incus-lts-7.0",
					},
				},
			},
			wantSystemFactoryResetCalls: 2,
			signalHandler:               requireCallSignalHandler,
		},
		{
			name:     "success - with token",
			nameArg:  "one",
			tokenArg: new(uuidgen.FromPattern(t, "1")),

			serverSvcGetAllWithFilter: provisioning.Servers{
				{},
				{},
			},
			tokenSvcGetTokenProviderConfig: &api.TokenProviderConfig{
				Version: "1",
				SystemProviderConfig: incusosapi.SystemProviderConfig{
					Name: "operations-center",
					Config: map[string]string{
						"server_url":   "https://1.2.3.4:8443",
						"server_token": uuidgen.FromPattern(t, "1").String(),
					},
				},
			},

			assertErr: require.NoError,
			wantApplicationsSeed: api.SeedApplications{
				Version:      "1",
				Applications: []api.SeedApplication{},
			},
			wantSystemFactoryResetCalls: 2,
			signalHandler:               requireCallSignalHandler,
		},
		{
			name:             "success - with token and tokenSeedName",
			nameArg:          "one",
			tokenArg:         new(uuidgen.FromPattern(t, "1")),
			tokenSeedNameArg: new("token-seed-name"),

			serverSvcGetAllWithFilter: provisioning.Servers{
				{},
				{},
			},
			tokenSvcGetTokenSeedByName: &provisioning.TokenSeed{
				Token: uuidgen.FromPattern(t, "1"),
			},
			tokenSvcGetTokenProviderConfig: &api.TokenProviderConfig{
				Version: "1",
				SystemProviderConfig: incusosapi.SystemProviderConfig{
					Name: "operations-center",
					Config: map[string]string{
						"server_url":   "https://1.2.3.4:8443",
						"server_token": uuidgen.FromPattern(t, "1").String(),
					},
				},
			},

			assertErr: require.NoError,
			wantApplicationsSeed: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "incus",
					},
				},
			},
			wantSystemFactoryResetCalls: 2,
			signalHandler:               requireCallSignalHandler,
		},
		{
			name:             "success - with token and tokenSeedName with applications and without version",
			nameArg:          "one",
			tokenArg:         new(uuidgen.FromPattern(t, "1")),
			tokenSeedNameArg: new("token-seed-name"),

			serverSvcGetAllWithFilter: provisioning.Servers{
				{},
				{},
			},
			tokenSvcGetTokenSeedByName: &provisioning.TokenSeed{
				Token: uuidgen.FromPattern(t, "1"),
				Seeds: provisioning.TokenImageSeedConfigs{
					Applications: api.SeedApplications{
						Version: "",
						Applications: []api.SeedApplication{
							{
								Name: "incus-lts-7.0",
							},
							{
								Name: "debug",
							},
						},
					},
				},
			},
			tokenSvcGetTokenProviderConfig: &api.TokenProviderConfig{
				Version: "1",
				SystemProviderConfig: incusosapi.SystemProviderConfig{
					Name: "operations-center",
					Config: map[string]string{
						"server_url":   "https://1.2.3.4:8443",
						"server_token": uuidgen.FromPattern(t, "1").String(),
					},
				},
			},

			assertErr: require.NoError,
			wantApplicationsSeed: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "incus-lts-7.0",
					},
					{
						Name: "debug",
					},
				},
			},
			wantSystemFactoryResetCalls: 2,
			signalHandler:               requireCallSignalHandler,
		},
		{
			name:    "error - name empty",
			nameArg: "", // invalid

			serverSvcGetAllWithFilterErr: boom.Error,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
			},
			wantApplicationsSeed:        api.SeedApplications{},
			wantSystemFactoryResetCalls: 0,
			signalHandler:               requireNoCallSignalHandler,
		},
		{
			name:    "error - serverSvc.GetAllWithFilter",
			nameArg: "one",

			serverSvcGetAllWithFilterErr: boom.Error,

			assertErr:                   boom.ErrorIs,
			wantApplicationsSeed:        api.SeedApplications{},
			wantSystemFactoryResetCalls: 0,
			signalHandler:               requireNoCallSignalHandler,
		},
		{
			name:    "error - no servers",
			nameArg: "one",

			serverSvcGetAllWithFilter: provisioning.Servers{},

			assertErr: func(tt require.TestingT, err error, a ...any) {
			},
			wantApplicationsSeed:        api.SeedApplications{},
			wantSystemFactoryResetCalls: 0,
			signalHandler:               requireNoCallSignalHandler,
		},
		{
			name:    "error - client.Ping",
			nameArg: "one",

			serverSvcGetAllWithFilter: provisioning.Servers{
				{},
				{},
			},
			clientPingErr: boom.Error,

			assertErr:                   boom.ErrorIs,
			wantApplicationsSeed:        api.SeedApplications{},
			wantSystemFactoryResetCalls: 0,
			signalHandler:               requireNoCallSignalHandler,
		},
		{
			name:             "error - tokenSeedName without token",
			nameArg:          "one",
			tokenSeedNameArg: new("token-seed-name"),

			serverSvcGetAllWithFilter: provisioning.Servers{
				{},
				{},
			},

			assertErr:                   errassert.ValidationErrorContains("requires a token"),
			wantApplicationsSeed:        api.SeedApplications{},
			wantSystemFactoryResetCalls: 0,
			signalHandler:               requireNoCallSignalHandler,
		},
		{
			name:             "error - tokenSvc.GetTokenSeedByName",
			nameArg:          "one",
			tokenArg:         new(uuidgen.FromPattern(t, "1")),
			tokenSeedNameArg: new("token-seed-name"),

			serverSvcGetAllWithFilter: provisioning.Servers{
				{},
				{},
			},
			tokenSvcGetTokenSeedByNameErr: boom.Error,

			assertErr:                   boom.ErrorIs,
			wantApplicationsSeed:        api.SeedApplications{},
			wantSystemFactoryResetCalls: 0,
			signalHandler:               requireNoCallSignalHandler,
		},
		{
			name:    "error - tokenSvc.Create",
			nameArg: "one",

			serverSvcGetAllWithFilter: provisioning.Servers{
				{},
				{},
			},
			tokenSvcCreateErr: boom.Error,

			assertErr:                   boom.ErrorIs,
			wantApplicationsSeed:        api.SeedApplications{},
			wantSystemFactoryResetCalls: 0,
			signalHandler:               requireNoCallSignalHandler,
		},
		{
			name:    "error - tokenSvc.GetTokenProviderConfig",
			nameArg: "one",

			serverSvcGetAllWithFilter: provisioning.Servers{
				{},
				{},
			},
			tokenSvcCreate: provisioning.Token{
				UUID: uuidgen.FromPattern(t, "1"),
			},
			tokenSvcGetTokenProviderConfigErr: boom.Error,

			assertErr:                   boom.ErrorIs,
			wantApplicationsSeed:        api.SeedApplications{},
			wantSystemFactoryResetCalls: 0,
			signalHandler:               requireNoCallSignalHandler,
		},
		{
			name:    "error - client.SystemFactoryReset",
			nameArg: "one",

			serverSvcGetAllWithFilter: provisioning.Servers{
				{},
				{},
			},
			tokenSvcCreate: provisioning.Token{
				UUID: uuidgen.FromPattern(t, "1"),
			},
			tokenSvcGetTokenProviderConfig: &api.TokenProviderConfig{
				Version: "1",
				SystemProviderConfig: incusosapi.SystemProviderConfig{
					Name: "operations-center",
					Config: map[string]string{
						"server_url":   "https://1.2.3.4:8443",
						"server_token": uuidgen.FromPattern(t, "1").String(),
					},
				},
			},
			clientSystemFactoryResetErr: boom.Error,

			assertErr: boom.ErrorIs,
			wantApplicationsSeed: api.SeedApplications{
				Version:      "1",
				Applications: []api.SeedApplication{},
			},
			wantSystemFactoryResetCalls: 1,
			signalHandler:               requireNoCallSignalHandler,
		},
		{
			name:    "error - repo.DeleteByName",
			nameArg: "one",

			serverSvcGetAllWithFilter: provisioning.Servers{
				{},
				{},
			},
			tokenSvcCreate: provisioning.Token{
				UUID: uuidgen.FromPattern(t, "1"),
			},
			tokenSvcGetTokenProviderConfig: &api.TokenProviderConfig{
				Version: "1",
				SystemProviderConfig: incusosapi.SystemProviderConfig{
					Name: "operations-center",
					Config: map[string]string{
						"server_url":   "https://1.2.3.4:8443",
						"server_token": uuidgen.FromPattern(t, "1").String(),
					},
				},
			},
			repoDeleteByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
			wantApplicationsSeed: api.SeedApplications{
				Version:      "1",
				Applications: []api.SeedApplication{},
			},
			wantSystemFactoryResetCalls: 2,
			signalHandler:               requireNoCallSignalHandler,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{
				HasIncusOSStateDirFunc: func() bool { return false },
			}, nil)

			err := config.UpdateSecurity(t.Context(), system.SecurityPut{
				TrustedTLSClientCertificates: tc.trustedClientCertificates,
			})
			require.NoError(t, err)

			t.Cleanup(func() {
				config.InitTest(t, &envMock.EnvironmentMock{}, nil)
			})

			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return &provisioning.Cluster{UUID: uuidgen.FromPattern(t, "1")}, nil
				},
				DeleteByNameFunc: func(ctx context.Context, name string) error {
					return tc.repoDeleteByNameErr
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return tc.serverSvcGetAllWithFilter, tc.serverSvcGetAllWithFilterErr
				},
			}

			tokenSvc := &serviceMock.TokenServiceMock{
				GetTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) (*provisioning.TokenSeed, error) {
					return tc.tokenSvcGetTokenSeedByName, tc.tokenSvcGetTokenSeedByNameErr
				},
				CreateFunc: func(ctx context.Context, token provisioning.Token) (provisioning.Token, error) {
					return tc.tokenSvcCreate, tc.tokenSvcCreateErr
				},
				GetTokenProviderConfigFunc: func(ctx context.Context, id uuid.UUID) (*api.TokenProviderConfig, error) {
					return tc.tokenSvcGetTokenProviderConfig, tc.tokenSvcGetTokenProviderConfigErr
				},
			}

			client := &adapterMock.ClusterClientPortMock{
				PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
					return tc.clientPingErr
				},
				SystemFactoryResetFunc: func(ctx context.Context, endpoint provisioning.Endpoint, allowTPMResetFailure bool, seeds provisioning.TokenImageSeedConfigs, providerConfig api.TokenProviderConfig) error {
					// The servers are deployed again, so they trust the same clients as
					// any other system deployed by Operations Center.
					require.Equal(t, tc.trustedClientCertificates, seeds.OperationsCenter.TrustedClientCertificates)
					require.Equal(t, tc.trustedClientCertificates, seeds.MigrationManager.TrustedClientCertificates)

					for i, certificate := range tc.trustedClientCertificates {
						require.Equal(t, certificate, seeds.Incus.Preseed.Certificates[i].Certificate)
					}

					return tc.clientSystemFactoryResetErr
				},
			}

			oldClusterUpdateSignal := lifecycle.ClusterUpdateSignal
			lifecycle.ClusterUpdateSignal = signals.NewSync[lifecycle.ClusterUpdateMessage]()
			defer func() {
				lifecycle.ClusterUpdateSignal = oldClusterUpdateSignal
			}()

			clusterSvc := provisioningCluster.New(repo, nil, client, serverSvc, tokenSvc, nil, nil, nil, provisioningCluster.WithDeployableApplications(domain.DeployablePrimaryApplications()))

			var signalHandlerCalled bool
			lifecycle.ClusterUpdateSignal.AddListener(tc.signalHandler(t, &signalHandlerCalled))

			// Run test
			err = clusterSvc.DeleteAndFactoryResetByName(context.Background(), tc.nameArg, tc.tokenArg, tc.tokenSeedNameArg)

			// Assert
			tc.assertErr(t, err)
			require.Len(t, client.SystemFactoryResetCalls(), tc.wantSystemFactoryResetCalls, "SystemFactoryReset call count")
			for _, call := range client.SystemFactoryResetCalls() {
				require.Equal(t, tc.wantApplicationsSeed, call.Seeds.Applications, "applications seed sent to the factory reset")
			}

			require.True(t, signalHandlerCalled, "expected signal handler to called, but it was not OR no call was expected, but it got called")
		})
	}
}

func TestDeleteAndFactoryResetByName_deployableApplications(t *testing.T) {
	tests := []struct {
		name                   string
		deployableApplications []string
		seedApplications       []api.SeedApplication

		assertErr                   require.ErrorAssertionFunc
		wantSystemFactoryResetCalls int
		wantApplications            []api.SeedApplication
		signalHandler               func(t *testing.T, called *bool) func(ctx context.Context, cum lifecycle.ClusterUpdateMessage)
	}{
		{
			name:                   "success - default application on HypervisorOS",
			deployableApplications: domain.DeployablePrimaryApplicationsHypervisorOS(),
			seedApplications:       nil,

			assertErr:                   require.NoError,
			wantSystemFactoryResetCalls: 1,
			wantApplications:            []api.SeedApplication{{Name: "incus-lts-7.0"}},
			signalHandler:               requireCallSignalHandler,
		},
		{
			name:                   "success - incus if not on HypervisorOS",
			deployableApplications: domain.DeployablePrimaryApplications(),
			seedApplications:       []api.SeedApplication{{Name: "incus"}},

			assertErr:                   require.NoError,
			wantSystemFactoryResetCalls: 1,
			wantApplications:            []api.SeedApplication{{Name: "incus"}},
			signalHandler:               requireCallSignalHandler,
		},
		{
			name:                   "error - stored token seed with incus on HypervisorOS",
			deployableApplications: domain.DeployablePrimaryApplicationsHypervisorOS(),
			seedApplications:       []api.SeedApplication{{Name: "incus"}},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrInvalidArgument, a...)
				require.ErrorContains(tt, err, `Application "incus" can not be deployed by this Operations Center`, a...)
			},
			wantSystemFactoryResetCalls: 0,
			wantApplications:            nil,
			signalHandler:               requireNoCallSignalHandler,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{}, nil)

			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return &provisioning.Cluster{UUID: uuidgen.FromPattern(t, "1")}, nil
				},
				DeleteByNameFunc: func(ctx context.Context, name string) error {
					return nil
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return provisioning.Servers{{Name: "server01"}}, nil
				},
			}

			tokenSvc := &serviceMock.TokenServiceMock{
				GetTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) (*provisioning.TokenSeed, error) {
					return &provisioning.TokenSeed{
						Seeds: provisioning.TokenImageSeedConfigs{
							Applications: api.SeedApplications{
								Version:      "1",
								Applications: tc.seedApplications,
							},
						},
					}, nil
				},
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

			oldClusterUpdateSignal := lifecycle.ClusterUpdateSignal
			lifecycle.ClusterUpdateSignal = signals.NewSync[lifecycle.ClusterUpdateMessage]()
			defer func() {
				lifecycle.ClusterUpdateSignal = oldClusterUpdateSignal
			}()

			clusterSvc := provisioningCluster.New(repo, nil, client, serverSvc, tokenSvc, nil, nil, nil, provisioningCluster.WithDeployableApplications(tc.deployableApplications))

			var signalHandlerCalled bool
			lifecycle.ClusterUpdateSignal.AddListener(tc.signalHandler(t, &signalHandlerCalled))

			// Run test
			err := clusterSvc.DeleteAndFactoryResetByName(t.Context(), "one", new(uuidgen.FromPattern(t, "1")), new("some_seed"))

			// Assert
			tc.assertErr(t, err)
			calls := client.SystemFactoryResetCalls()
			require.Len(t, calls, tc.wantSystemFactoryResetCalls, "SystemFactoryReset call count")
			for _, call := range calls {
				require.Equal(t, tc.wantApplications, call.Seeds.Applications.Applications, "applications sent to the factory reset")
			}

			require.True(t, signalHandlerCalled, "signal handler call does not match the expectation")
		})
	}
}

func TestClusterService_ResyncInventory(t *testing.T) {
	t.Parallel()

	inventoryResyncScope := func(clusterName string) api.WarningScope {
		return api.WarningScope{
			Scope:      "inventory_resync",
			EntityType: "cluster",
			Entity:     clusterName,
		}
	}

	tests := []struct {
		name                string
		ctx                 context.Context
		repoGetAllClusters  provisioning.Clusters
		repoGetAllErr       error
		inventorySyncerErrs map[string]error

		assertErr                require.ErrorAssertionFunc
		wantEmittedWarningScopes []api.WarningScope
		wantRemovedStaleScopes   []api.WarningScope
	}{
		{
			name:               "success - empty cluster list",
			ctx:                context.Background(),
			repoGetAllClusters: provisioning.Clusters{},

			assertErr: require.NoError,
		},
		{
			name: "success",
			ctx:  context.Background(),
			repoGetAllClusters: provisioning.Clusters{
				{
					Name: "one",
				},
				{
					Name: "two",
				},
			},

			assertErr: require.NoError,
			wantRemovedStaleScopes: []api.WarningScope{
				inventoryResyncScope("one"),
				inventoryResyncScope("two"),
			},
		},
		{
			name:          "error - GetAll",
			ctx:           context.Background(),
			repoGetAllErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - Context done",
			ctx: func() context.Context {
				ctx, cancel := context.WithCancel(context.Background())
				cancel() // context canceled
				return ctx
			}(),
			repoGetAllClusters: provisioning.Clusters{
				{
					Name: "one",
				},
			},

			assertErr: require.Error,
		},
		{
			name: "error - ResyncInventoryByName",
			ctx:  context.Background(),
			repoGetAllClusters: provisioning.Clusters{
				{
					Name: "one",
				},
				{
					Name: "two",
				},
			},
			inventorySyncerErrs: map[string]error{
				"one": boom.Error,
			},

			assertErr: boom.ErrorIs,
			wantEmittedWarningScopes: []api.WarningScope{
				inventoryResyncScope("one"),
			},
			wantRemovedStaleScopes: []api.WarningScope{
				inventoryResyncScope("two"),
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &mock.ClusterRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Clusters, error) {
					return tc.repoGetAllClusters, tc.repoGetAllErr
				},
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return &provisioning.Cluster{Name: name}, nil
				},
			}

			inventorySyncer := &serviceMock.InventorySyncerMock{
				SyncClusterFunc: func(ctx context.Context, clusterName string) error {
					return tc.inventorySyncerErrs[clusterName]
				},
			}

			var gotEmittedWarningScopes []api.WarningScope
			var gotRemovedStaleScopes []api.WarningScope

			warningSvc := &adapterMock.WarningServicePortMock{
				EmitFunc: func(ctx context.Context, w warning.Warning) {
					gotEmittedWarningScopes = append(gotEmittedWarningScopes, api.WarningScope{
						Scope:      w.Scope,
						EntityType: w.EntityType,
						Entity:     w.Entity,
					})
				},
				RemoveStaleFunc: func(ctx context.Context, scope api.WarningScope, newWarnings warning.Warnings) {
					gotRemovedStaleScopes = append(gotRemovedStaleScopes, scope)
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, nil, nil, nil, nil, nil, nil, provisioningCluster.WithWarningEmitter(warningSvc))
			clusterSvc.SetInventorySyncers(
				map[domain.ResourceType]provisioning.InventorySyncer{
					"test": inventorySyncer,
				},
			)

			// Run test
			err := clusterSvc.ResyncInventory(tc.ctx)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantEmittedWarningScopes, gotEmittedWarningScopes, "expect a warning for each cluster with a failed inventory resync")
			require.Equal(t, tc.wantRemovedStaleScopes, gotRemovedStaleScopes, "expect the warnings to be cleared only for the clusters with a successful inventory resync")
		})
	}
}

func TestClusterService_ResyncInventoryByName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		nameArg            string
		inventorySyncerErr error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:    "success",
			nameArg: "one",

			assertErr: require.NoError,
		},
		{
			name:    "error - name empty",
			nameArg: "", // invalid

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
			},
		},
		{
			name:               "error - sync cluster",
			nameArg:            "one",
			inventorySyncerErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inventorySyncer := &serviceMock.InventorySyncerMock{
				SyncClusterFunc: func(ctx context.Context, clusterName string) error {
					return tc.inventorySyncerErr
				},
			}

			clusterSvc := provisioningCluster.New(nil, nil, nil, nil, nil, nil, nil, nil)
			clusterSvc.SetInventorySyncers(map[domain.ResourceType]provisioning.InventorySyncer{"test": inventorySyncer})

			// Run test
			err := clusterSvc.ResyncInventoryByName(context.Background(), tc.nameArg)

			// Assert
			tc.assertErr(t, err)
		})
	}
}

func TestClusterService_IsInstanceLifecycleOperationPermitted(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                      string
		argName                   string
		repoGetByName             *provisioning.Cluster
		repoGetByNameErr          error
		serverSvcPollServersErr   error
		serverSvcGetAllWithFilter provisioning.Servers

		want bool
	}{
		{
			name:    "success - not clustered",
			argName: "", // no cluster name, therefore not clustered

			want: true,
		},
		{
			name:          "success - no update in progress",
			argName:       "one",
			repoGetByName: &provisioning.Cluster{},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{},
			},

			want: true,
		},
		{
			name:    "success - update in progress",
			argName: "one",
			repoGetByName: &provisioning.Cluster{
				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressRollingRestart,
					},
				},
			},
			serverSvcGetAllWithFilter: provisioning.Servers{
				{},
			},

			want: false,
		},
		{
			name:             "error - repo.GetByName",
			argName:          "one",
			repoGetByNameErr: boom.Error,

			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return tc.serverSvcPollServersErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return tc.serverSvcGetAllWithFilter, nil
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, nil, serverSvc, nil, nil, nil, nil)

			// Run test
			got := clusterSvc.IsInstanceLifecycleOperationPermitted(t.Context(), tc.argName)

			// Assert
			require.Equal(t, tc.want, got)
		})
	}
}

func TestClusterService_LaunchClusterUpdate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                      string
		request                   api.ClusterUpdatePost
		repoGetByName             *provisioning.Cluster
		repoGetByNameErr          error
		repoUpdate                []queue.Item[api.ClusterUpdateInProgressStatus] // api.ClusterUpdateInProgressStatus used for assertions in repo.Update
		tamperContext             func(ctx context.Context, t *testing.T) context.Context
		serverSvcPollServers      error
		serverSvcGetAllWithFilter []queue.Item[provisioning.Servers]

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name: "success - cluster already up to date",
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name: "success - update servers",
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			repoUpdate: []queue.Item[api.ClusterUpdateInProgressStatus]{
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdate,
					},
				},
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdate,
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{
						{
							Name:         "A",
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								OS: api.OSVersionData{
									Version:          "1",
									VersionNext:      "1",
									AvailableVersion: new("2"),
									NeedsReboot:      false,
								},
								Applications: []api.ApplicationVersionData{
									{
										Name:             "incus",
										Version:          "1",
										AvailableVersion: new("2"),
										NeedsUpdate:      new(true),
									},
								},
								NeedsUpdate:   new(true),
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
				// GetAllWithFilter, needs update
				{
					Value: provisioning.Servers{
						{
							Name:         "A",
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								OS: api.OSVersionData{
									Version:          "1",
									VersionNext:      "1",
									AvailableVersion: new("2"),
									NeedsReboot:      false,
								},
								Applications: []api.ApplicationVersionData{
									{
										Name:             "incus",
										Version:          "1",
										AvailableVersion: new("2"),
										NeedsUpdate:      new(true),
									},
								},
								NeedsUpdate:   new(true),
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name:    "success - update servers with reboot",
			request: api.ClusterUpdatePost{Reboot: true},
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			repoUpdate: []queue.Item[api.ClusterUpdateInProgressStatus]{
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
					},
				},
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{
						{
							Name:         "A",
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								OS: api.OSVersionData{
									Version:          "1",
									VersionNext:      "1",
									AvailableVersion: new("2"),
									NeedsReboot:      false,
								},
								Applications: []api.ApplicationVersionData{
									{
										Name:             "incus",
										Version:          "1",
										AvailableVersion: new("2"),
										NeedsUpdate:      new(true),
									},
								},
								NeedsUpdate:   new(true),
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
				// GetAllWithFilter, needs update
				{
					Value: provisioning.Servers{
						{
							Name:         "A",
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								OS: api.OSVersionData{
									Version:          "1",
									VersionNext:      "1",
									AvailableVersion: new("2"),
									NeedsReboot:      false,
								},
								Applications: []api.ApplicationVersionData{
									{
										Name:             "incus",
										Version:          "1",
										AvailableVersion: new("2"),
										NeedsUpdate:      new(true),
									},
								},
								NeedsUpdate:   new(true),
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name: "success - server in maintenance - evacuated manually",
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			repoUpdate: []queue.Item[api.ClusterUpdateInProgressStatus]{
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdate,
					},
				},
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdate,
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{
						{
							Name:          "A",
							ConnectionURL: "https://a:8443/",
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								OS: api.OSVersionData{
									Version:          "1",
									VersionNext:      "2",
									AvailableVersion: new("2"),
									NeedsReboot:      true,
								},
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.InMaintenanceEvacuated),
							},
						},
					},
				},
				// GetAllWithFilter, needs update
				{
					Value: provisioning.Servers{
						{
							Name:          "A",
							ConnectionURL: "https://a:8443/",
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								OS: api.OSVersionData{
									Version:          "1",
									VersionNext:      "2",
									AvailableVersion: new("2"),
									NeedsReboot:      true,
								},
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.InMaintenanceEvacuated),
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},

		{
			name: "error - GetByName",
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Err: boom.Error,
				},
			},
			serverSvcPollServers: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name: "error - cluster update already in progress",
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressRollingRestart,
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
			},
			serverSvcPollServers: boom.Error,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
			},
			assertLog: log.Empty,
		},
		{
			name: "error - Update - apply update",
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			repoUpdate: []queue.Item[api.ClusterUpdateInProgressStatus]{
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdate,
					},
					Err: boom.Error,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{
						{
							Name:          "A",
							ConnectionURL: "https://a:8443/",
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								OS: api.OSVersionData{
									Version:          "1",
									VersionNext:      "2",
									AvailableVersion: new("2"),
									NeedsReboot:      true,
								},
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.InMaintenanceEvacuated),
							},
						},
					},
				},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name: "error - serverSvc.PollServers",
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			repoUpdate: []queue.Item[api.ClusterUpdateInProgressStatus]{
				// Update
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdate,
					},
				},
				// Update reverter
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{
						{
							Name:          "A",
							ConnectionURL: "https://a:8443/",
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								OS: api.OSVersionData{
									Version:          "1",
									VersionNext:      "2",
									AvailableVersion: new("2"),
									NeedsReboot:      true,
								},
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.InMaintenanceEvacuated),
							},
						},
					},
				},
			},
			serverSvcPollServers: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name: "error - serverSvc.PollServers - revert error",
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			repoUpdate: []queue.Item[api.ClusterUpdateInProgressStatus]{
				// Update
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdate,
					},
				},
				// Update reverter
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
					Err: boom.Error,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{
						{
							Name:          "A",
							ConnectionURL: "https://a:8443/",
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								OS: api.OSVersionData{
									Version:          "1",
									VersionNext:      "2",
									AvailableVersion: new("2"),
									NeedsReboot:      true,
								},
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.InMaintenanceEvacuated),
							},
						},
					},
				},
			},
			serverSvcPollServers: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Contains(boom.Error.Error()),
		},
		{
			name: "error - serverSvc.GetAllWithFilter does not return any servers",
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			repoUpdate: []queue.Item[api.ClusterUpdateInProgressStatus]{
				// Update
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdate,
					},
				},
				// Update reverter
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{
						{
							Name:          "A",
							ConnectionURL: "https://a:8443/",
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								OS: api.OSVersionData{
									Version:          "1",
									VersionNext:      "2",
									AvailableVersion: new("2"),
									NeedsReboot:      true,
								},
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.InMaintenanceEvacuated),
							},
						},
					},
				},
				// GetAllWithFilter, needs update
				{
					Value: nil, // No servers found.
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrNotFound, a...)
			},
			assertLog: log.Empty,
		},
		{
			name: "error - serverSvc.GetAllWithFilter",
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			repoUpdate: []queue.Item[api.ClusterUpdateInProgressStatus]{
				// Update
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdate,
					},
				},
				// Update reverter
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{
						{
							Name:          "A",
							ConnectionURL: "https://a:8443/",
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								OS: api.OSVersionData{
									Version:          "1",
									VersionNext:      "2",
									AvailableVersion: new("2"),
									NeedsReboot:      true,
								},
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.InMaintenanceEvacuated),
							},
						},
					},
				},
				// GetAllWithFilter, needs update
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name: "error - server not ready",
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			repoUpdate: []queue.Item[api.ClusterUpdateInProgressStatus]{
				// Update
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdate,
					},
				},
				// Update reverter
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{
						{
							Name:          "A",
							ConnectionURL: "https://a:8443/",
							Status:        api.ServerStatusOffline,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								OS: api.OSVersionData{
									Version:          "1",
									VersionNext:      "2",
									AvailableVersion: new("2"),
									NeedsReboot:      true,
								},
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.InMaintenanceEvacuated),
							},
						},
					},
				},
				// GetAllWithFilter, needs update
				{
					Value: provisioning.Servers{
						{
							Name:   "A",
							Status: api.ServerStatusOffline,
							VersionData: api.ServerVersionData{
								OS: api.OSVersionData{
									Version:          "1",
									VersionNext:      "2",
									AvailableVersion: new("2"),
									NeedsReboot:      true,
								},
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(t, err, `is in state`)
			},
			assertLog: log.Empty,
		},
		{
			name: "error - server in maintenance - evacuating",
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			repoUpdate: []queue.Item[api.ClusterUpdateInProgressStatus]{
				// Update
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdate,
					},
				},
				// Update reverter
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{
						{
							Name:          "A",
							ConnectionURL: "https://a:8443/",
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								OS: api.OSVersionData{
									Version:          "1",
									VersionNext:      "2",
									AvailableVersion: new("2"),
									NeedsReboot:      true,
								},
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.InMaintenanceEvacuating),
							},
						},
					},
				},
				// GetAllWithFilter, needs update
				{
					Value: provisioning.Servers{
						{
							Name:          "A",
							ConnectionURL: "https://a:8443/",
							Status:        api.ServerStatusReady,
							StatusDetail:  api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								OS: api.OSVersionData{
									Version:          "1",
									VersionNext:      "2",
									AvailableVersion: new("2"),
									NeedsReboot:      true,
								},
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.InMaintenanceEvacuating),
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(t, err, `Server "A" (https://a:8443/) is in maintenance state "evacuating"`)
			},
			assertLog: log.Empty,
		},
		{
			name: "error - applications combined with os only",
			request: api.ClusterUpdatePost{
				Applications: []string{"incus"},
				OSOnly:       true,
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
			assertLog: log.Empty,
		},
		{
			name: "error - applications combined with reboot",
			request: api.ClusterUpdatePost{
				Applications: []string{"incus"},
				Reboot:       true,
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
			assertLog: log.Empty,
		},
		{
			name: "error - application not installed on any server",
			request: api.ClusterUpdatePost{
				Applications: []string{"incus-ceph"},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetAllWithFilter, installed applications
				{
					Value: provisioning.Servers{
						rebootReadyServer(func(server *provisioning.Server) {
							server.VersionData.Applications = []api.ApplicationVersionData{
								{Name: "incus"},
							}
						}),
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(tt, err, `is not installed on any server`)
			},
			assertLog: log.Empty,
		},
		{
			name: "error - applications - cluster already up to date",
			request: api.ClusterUpdatePost{
				Applications: []string{"incus"},
			},
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetAllWithFilter, installed applications
				{
					Value: provisioning.Servers{
						rebootReadyServer(func(server *provisioning.Server) {
							server.VersionData.Applications = []api.ApplicationVersionData{
								{Name: "incus"},
							}
						}),
					},
				},
				// GetByName
				{},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(tt, err, `needs an update of the requested applications`)
			},
			assertLog: log.Empty,
		},
		{
			name: "error - applications - only OS outdated",
			request: api.ClusterUpdatePost{
				Applications: []string{"incus"},
			},
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			repoUpdate: []queue.Item[api.ClusterUpdateInProgressStatus]{
				// Update
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress:   api.ClusterUpdateInProgressApplyUpdate,
						Applications: []string{"incus"},
					},
				},
				// Update reverter
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetAllWithFilter, installed applications
				{
					Value: provisioning.Servers{
						rebootReadyServer(func(server *provisioning.Server) {
							server.VersionData.Applications = []api.ApplicationVersionData{
								{Name: "incus"},
							}
						}),
					},
				},
				// GetByName
				{
					Value: provisioning.Servers{
						rebootReadyServer(func(server *provisioning.Server) {
							server.VersionData.NeedsUpdate = new(true)
						}),
					},
				},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						rebootReadyServer(func(server *provisioning.Server) {
							server.VersionData.OS.NeedsUpdate = new(true)
							server.VersionData.NeedsUpdate = new(true)
							server.VersionData.Applications = []api.ApplicationVersionData{
								{Name: "incus", NeedsUpdate: new(false)},
							}
						}),
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(tt, err, `needs an update of the requested applications`)
			},
			assertLog: log.Empty,
		},
		{
			name: "success - application installed on a subset of the servers",
			request: api.ClusterUpdatePost{
				Applications: []string{"gpu-support"},
			},
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			repoUpdate: []queue.Item[api.ClusterUpdateInProgressStatus]{
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress:   api.ClusterUpdateInProgressApplyUpdate,
						Applications: []string{"gpu-support"},
					},
				},
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress:   api.ClusterUpdateInProgressApplyUpdate,
						Applications: []string{"gpu-support"},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetAllWithFilter, installed applications
				{
					Value: provisioning.Servers{
						rebootReadyServer(func(server *provisioning.Server) {
							server.VersionData.Applications = []api.ApplicationVersionData{
								{Name: "gpu-support"},
							}
						}),
						rebootReadyServer(func(server *provisioning.Server) {
							server.Name = "B"
						}),
					},
				},
				// GetByName
				{
					Value: provisioning.Servers{
						rebootReadyServer(func(server *provisioning.Server) {
							server.VersionData.NeedsUpdate = new(true)
						}),
					},
				},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						rebootReadyServer(func(server *provisioning.Server) {
							server.VersionData.NeedsUpdate = new(true)
							server.VersionData.Applications = []api.ApplicationVersionData{
								{Name: "gpu-support", NeedsUpdate: new(true)},
							}
						}),
						rebootReadyServer(func(server *provisioning.Server) {
							server.Name = "B"
						}),
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name: "success - os only with reboot",
			request: api.ClusterUpdatePost{
				OSOnly: true,
				Reboot: true,
			},
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			repoUpdate: []queue.Item[api.ClusterUpdateInProgressStatus]{
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
						OSOnly:     true,
					},
				},
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
						OSOnly:     true,
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{
						rebootReadyServer(func(server *provisioning.Server) {
							server.VersionData.NeedsUpdate = new(true)
						}),
					},
				},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						rebootReadyServer(func(server *provisioning.Server) {
							server.VersionData.OS.NeedsUpdate = new(true)
							server.VersionData.NeedsUpdate = new(true)
						}),
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name: "error - repo.Update - after verification",
			repoGetByName: &provisioning.Cluster{
				Name:    "one",
				Channel: "stable",

				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			repoUpdate: []queue.Item[api.ClusterUpdateInProgressStatus]{
				// Update pre validation
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdate,
					},
				},
				// Update post validation
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdate,
					},
					Err: boom.Error,
				},
				// Update reverter
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{
						{
							Name:         "A",
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								OS: api.OSVersionData{
									Version:          "1",
									VersionNext:      "2",
									AvailableVersion: new("2"),
									NeedsReboot:      true,
								},
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "A",
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								OS: api.OSVersionData{
									Version:          "1",
									VersionNext:      "2",
									AvailableVersion: new("2"),
									NeedsReboot:      true,
								},
								NeedsUpdate:   new(false),
								NeedsReboot:   new(true),
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
	}

	fixedTime := time.Date(2026, 3, 12, 8, 54, 35, 123, time.UTC)

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, false)

			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
				UpdateFunc: func(ctx context.Context, cluster provisioning.Cluster) error {
					inProgressStatus, err := queue.Pop(t, &tc.repoUpdate)

					require.Equal(t, fixedTime, cluster.UpdateStatus.InProgressStatus.LastUpdated)
					require.Equal(t, inProgressStatus.InProgress, cluster.UpdateStatus.InProgressStatus.InProgress)
					require.Equal(t, inProgressStatus.Applications, cluster.UpdateStatus.InProgressStatus.Applications)
					require.Equal(t, inProgressStatus.OSOnly, cluster.UpdateStatus.InProgressStatus.OSOnly)
					return err
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return tc.serverSvcPollServers
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return queue.Pop(t, &tc.serverSvcGetAllWithFilter)
				},
				BeginUpdateRunByClusterFunc: func(ctx context.Context, clusterName string, rebootPending bool) error {
					return nil
				},
				EndUpdateRunByClusterFunc: func(ctx context.Context, clusterName string) error {
					return nil
				},
			}

			clusterSvc := provisioningCluster.New(
				repo, nil, nil, serverSvc, nil, nil, nil, nil,
				provisioningCluster.WithNow(func() time.Time {
					return fixedTime
				}),
				provisioningCluster.WithPendingUpdateRecheckInterval(0),
			)

			// Run test
			if tc.tamperContext != nil {
				ctx = tc.tamperContext(ctx, t)
			}

			err := clusterSvc.LaunchClusterUpdate(ctx, "one", tc.request)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
			require.Empty(t, tc.repoUpdate)
			require.Empty(t, tc.serverSvcGetAllWithFilter)
		})
	}
}

func rebootReadyServer(mutators ...func(server *provisioning.Server)) provisioning.Server {
	server := provisioning.Server{
		Name:          "A",
		ConnectionURL: "https://a:8443/",
		Status:        api.ServerStatusReady,
		StatusDetail:  api.ServerStatusDetailNone,
		VersionData: api.ServerVersionData{
			OS: api.OSVersionData{
				Version:     "1",
				VersionNext: "1",
				NeedsReboot: false,
			},
			NeedsUpdate:   new(false),
			NeedsReboot:   new(false),
			InMaintenance: new(api.NotInMaintenance),
		},
	}

	for _, mutate := range mutators {
		mutate(&server)
	}

	return server
}

func TestClusterService_LaunchClusterReboot(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                      string
		repoGetByName             []queue.Item[*provisioning.Cluster]
		repoUpdate                []queue.Item[api.ClusterUpdateInProgressStatus] // api.ClusterUpdateInProgressStatus used for assertions in repo.Update
		serverSvcPollServers      error
		serverSvcGetAllWithFilter []queue.Item[provisioning.Servers]

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "error - repo.GetByName",
			repoGetByName: []queue.Item[*provisioning.Cluster]{
				// GetByName
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - GetByName - serverSvc.GetAllWithFilter",
			repoGetByName: []queue.Item[*provisioning.Cluster]{
				// GetByName
				{
					Value: &provisioning.Cluster{
						Name: "one",
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - serverSvc.PollServers",
			repoGetByName: []queue.Item[*provisioning.Cluster]{
				// GetByName
				{
					Value: &provisioning.Cluster{
						Name: "one",
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{rebootReadyServer()},
				},
			},
			serverSvcPollServers: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - serverSvc.GetAllWithFilter",
			repoGetByName: []queue.Item[*provisioning.Cluster]{
				// GetByName
				{
					Value: &provisioning.Cluster{
						Name: "one",
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{rebootReadyServer()},
				},
				// GetAllWithFilter
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - serverSvc.GetAllWithFilter does not return any servers",
			repoGetByName: []queue.Item[*provisioning.Cluster]{
				// GetByName
				{
					Value: &provisioning.Cluster{
						Name: "one",
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{rebootReadyServer()},
				},
				// GetAllWithFilter
				{
					Value: nil, // No servers found.
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrNotFound, a...)
			},
		},
		{
			name: "error - server not ready",
			repoGetByName: []queue.Item[*provisioning.Cluster]{
				// GetByName
				{
					Value: &provisioning.Cluster{
						Name: "one",
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{rebootReadyServer()},
				},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						rebootReadyServer(func(server *provisioning.Server) {
							server.Status = api.ServerStatusOffline
						}),
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(tt, err, `Server "A" (https://a:8443/) is in state "offline"`, a...)
			},
		},
		{
			name: "error - server in maintenance - evacuating",
			repoGetByName: []queue.Item[*provisioning.Cluster]{
				// GetByName
				{
					Value: &provisioning.Cluster{
						Name: "one",
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{rebootReadyServer()},
				},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						rebootReadyServer(func(server *provisioning.Server) {
							server.VersionData.InMaintenance = new(api.InMaintenanceEvacuating)
						}),
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(tt, err, `Server "A" (https://a:8443/) is in maintenance state "evacuating"`, a...)
			},
		},
		{
			name: "error - server in maintenance - restoring",
			repoGetByName: []queue.Item[*provisioning.Cluster]{
				// GetByName
				{
					Value: &provisioning.Cluster{
						Name: "one",
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{rebootReadyServer()},
				},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						rebootReadyServer(func(server *provisioning.Server) {
							server.VersionData.InMaintenance = new(api.InMaintenanceRestoring)
						}),
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(tt, err, `Server "A" (https://a:8443/) is in maintenance state "restoring"`, a...)
			},
		},
		{
			name: "error - server with unknown maintenance state",
			repoGetByName: []queue.Item[*provisioning.Cluster]{
				// GetByName
				{
					Value: &provisioning.Cluster{
						Name: "one",
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{rebootReadyServer()},
				},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{
						rebootReadyServer(func(server *provisioning.Server) {
							server.VersionData.InMaintenance = nil
						}),
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(tt, err, `Server "A" (https://a:8443/) is in maintenance state`, a...)
			},
		},
		{
			name: "error - repo.GetByName in transaction",
			repoGetByName: []queue.Item[*provisioning.Cluster]{
				// GetByName
				{
					Value: &provisioning.Cluster{
						Name: "one",
					},
				},
				// GetByName in transaction
				{
					Err: boom.Error,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{rebootReadyServer()},
				},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{rebootReadyServer()},
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - cluster update already in progress - started in the meantime",
			repoGetByName: []queue.Item[*provisioning.Cluster]{
				// GetByName
				{
					Value: &provisioning.Cluster{
						Name: "one",
					},
				},
				// GetByName in transaction
				{
					Value: &provisioning.Cluster{
						Name: "one",

						UpdateStatus: api.ClusterUpdateStatus{
							InProgressStatus: api.ClusterUpdateInProgressStatus{
								InProgress: api.ClusterUpdateInProgressApplyUpdate,
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{rebootReadyServer()},
				},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{rebootReadyServer()},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
			},
		},
		{
			name: "error - repo.Update",
			repoGetByName: []queue.Item[*provisioning.Cluster]{
				// GetByName
				{
					Value: &provisioning.Cluster{
						Name: "one",
					},
				},
				// GetByName in transaction
				{
					Value: &provisioning.Cluster{
						Name: "one",
					},
				},
			},
			repoUpdate: []queue.Item[api.ClusterUpdateInProgressStatus]{
				{
					Value: api.ClusterUpdateInProgressStatus{
						InProgress:    api.ClusterUpdateInProgressRollingReboot,
						PendingReboot: []string{"A"},
					},
					Err: boom.Error,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{
					Value: provisioning.Servers{rebootReadyServer()},
				},
				// GetAllWithFilter
				{
					Value: provisioning.Servers{rebootReadyServer()},
				},
			},

			assertErr: boom.ErrorIs,
		},
	}

	fixedTime := time.Date(2026, 3, 12, 8, 54, 35, 123, time.UTC)

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return queue.Pop(t, &tc.repoGetByName)
				},
				UpdateFunc: func(ctx context.Context, cluster provisioning.Cluster) error {
					inProgressStatus, err := queue.Pop(t, &tc.repoUpdate)

					require.Equal(t, fixedTime, cluster.UpdateStatus.InProgressStatus.LastUpdated)
					require.Equal(t, inProgressStatus.InProgress, cluster.UpdateStatus.InProgressStatus.InProgress)
					return err
				},
			}

			var beginUpdateRun []bool

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return tc.serverSvcPollServers
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return queue.Pop(t, &tc.serverSvcGetAllWithFilter)
				},
				BeginUpdateRunByClusterFunc: func(ctx context.Context, clusterName string, rebootPending bool) error {
					beginUpdateRun = append(beginUpdateRun, rebootPending)
					return nil
				},
				EndUpdateRunByClusterFunc: func(ctx context.Context, clusterName string) error {
					return nil
				},
			}

			clusterSvc := provisioningCluster.New(
				repo, nil, nil, serverSvc, nil, nil, nil, nil,
				provisioningCluster.WithNow(func() time.Time {
					return fixedTime
				}),
			)

			// Run test
			err := clusterSvc.LaunchClusterReboot(t.Context(), "one")

			// Assert
			tc.assertErr(t, err)
			require.Empty(t, tc.repoGetByName)
			require.Empty(t, tc.repoUpdate)
			require.Empty(t, tc.serverSvcGetAllWithFilter)
		})
	}
}

func TestClusterService_AbortClusterOperation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		repoGetByName    *provisioning.Cluster
		repoGetByNameErr error
		repoUpdateErr    error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:          "success",
			repoGetByName: &provisioning.Cluster{},

			assertErr: require.NoError,
		},
		{
			name:             "error - repo.GetByName",
			repoGetByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:          "error - repo.GetByName",
			repoGetByName: &provisioning.Cluster{},
			repoUpdateErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	fixedTime := time.Date(2026, 3, 12, 8, 54, 35, 123, time.UTC)

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
				UpdateFunc: func(ctx context.Context, cluster provisioning.Cluster) error {
					require.Equal(t, fixedTime, cluster.UpdateStatus.InProgressStatus.LastUpdated)
					require.False(t, cluster.IsUpdateInProgress())
					return tc.repoUpdateErr
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				EndUpdateRunByClusterFunc: func(ctx context.Context, clusterName string) error {
					return nil
				},
			}

			clusterSvc := provisioningCluster.New(
				repo, nil, nil, serverSvc, nil, nil, nil, nil,
				provisioningCluster.WithNow(func() time.Time {
					return fixedTime
				}),
			)

			// Run test
			err := clusterSvc.AbortClusterOperation(t.Context(), "one")

			// Assert
			tc.assertErr(t, err)
		})
	}
}

func TestClusterService_AddServerSystemNetworkVLANTags(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                      string
		nameArg                   string
		interfaceNameArg          string
		vlanTagsArg               []int
		repoGetByName             *provisioning.Cluster
		repoGetByNameErr          error
		serverSvcPollServersErr   error
		serverSvcGetAllWithFilter []queue.Item[provisioning.Servers]
		clientUpdateNetworkConfig []queue.Item[*incusosapi.SystemNetworkConfig] // Value is the expected value.

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name:             "success",
			nameArg:          "one",
			interfaceNameArg: "uplink",
			vlanTagsArg:      []int{10, 20, 100},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										Interfaces: []incusosapi.SystemNetworkInterface{
											{
												Name:     "uplink",
												VLANTags: []int{10, 50}, // vlan tag 10 already present
											},
										},
									},
								},
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										Interfaces: []incusosapi.SystemNetworkInterface{
											{
												Name:     "uplink",
												VLANTags: []int{10, 50}, // vlan tag 10 already present
											},
										},
									},
								},
							},
						},
					},
				},
			},
			clientUpdateNetworkConfig: []queue.Item[*incusosapi.SystemNetworkConfig]{
				{
					Value: &incusosapi.SystemNetworkConfig{
						Interfaces: []incusosapi.SystemNetworkInterface{
							{
								Name:     "uplink",
								VLANTags: []int{10, 50, 20, 100}, // Expect the updated set of VLAN tags.
							},
						},
					},
				},
				{
					Value: &incusosapi.SystemNetworkConfig{
						Interfaces: []incusosapi.SystemNetworkInterface{
							{
								Name:     "uplink",
								VLANTags: []int{10, 50, 20, 100}, // Expect the updated set of VLAN tags.
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name:             "success - bond without any interfaces",
			nameArg:          "one",
			interfaceNameArg: "bond0",
			vlanTagsArg:      []int{10, 20, 100},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										Bonds: []incusosapi.SystemNetworkBond{
											{
												Name:     "bond0",
												VLANTags: []int{10, 50}, // vlan tag 10 already present
											},
										},
									},
								},
							},
						},
					},
				},
			},
			clientUpdateNetworkConfig: []queue.Item[*incusosapi.SystemNetworkConfig]{
				{
					Value: &incusosapi.SystemNetworkConfig{
						Bonds: []incusosapi.SystemNetworkBond{
							{
								Name:     "bond0",
								VLANTags: []int{10, 50, 20, 100}, // Expect the updated set of VLAN tags.
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name:             "success - bond next to unrelated interfaces",
			nameArg:          "one",
			interfaceNameArg: "bond0",
			vlanTagsArg:      []int{10, 20, 100},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										Interfaces: []incusosapi.SystemNetworkInterface{
											{
												Name:     "uplink",
												VLANTags: []int{50},
											},
										},
										Bonds: []incusosapi.SystemNetworkBond{
											{
												Name:     "bond0",
												VLANTags: []int{10},
											},
										},
									},
								},
							},
						},
					},
				},
			},
			clientUpdateNetworkConfig: []queue.Item[*incusosapi.SystemNetworkConfig]{
				{
					Value: &incusosapi.SystemNetworkConfig{
						Interfaces: []incusosapi.SystemNetworkInterface{
							{
								Name:     "uplink",
								VLANTags: []int{50}, // Expect the interface to be left untouched.
							},
						},
						Bonds: []incusosapi.SystemNetworkBond{
							{
								Name:     "bond0",
								VLANTags: []int{10, 20, 100}, // Expect the updated set of VLAN tags.
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},

		{
			name:             "error - GetByName error",
			nameArg:          "one",
			interfaceNameArg: "uplink",
			vlanTagsArg:      []int{10, 20, 100},
			repoGetByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:             "error - cluster Status not ready",
			nameArg:          "one",
			interfaceNameArg: "uplink",
			vlanTagsArg:      []int{10, 20, 100},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusPending, // not ready
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
			},
			assertLog: log.Empty,
		},
		{
			name:             "error - serverSvc.PollServers",
			nameArg:          "one",
			interfaceNameArg: "uplink",
			vlanTagsArg:      []int{10, 20, 100},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcPollServersErr: boom.Error,
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:             "error - cluster without members",
			nameArg:          "one",
			interfaceNameArg: "uplink",
			vlanTagsArg:      []int{10, 20, 100},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter - no servers found
				{},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
			},
			assertLog: log.Empty,
		},
		{
			name:             "error - serverSvc.GetAllWithFilter",
			nameArg:          "one",
			interfaceNameArg: "uplink",
			vlanTagsArg:      []int{10, 20, 100},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:             "error - server status not ready",
			nameArg:          "one",
			interfaceNameArg: "uplink",
			vlanTagsArg:      []int{10, 20, 100},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusOffline, // server offline
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
			},
			assertLog: log.Empty,
		},
		{
			name:             "error - server without network config",
			nameArg:          "one",
			interfaceNameArg: "uplink",
			vlanTagsArg:      []int{10, 20, 100},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: nil, // no network config present
								},
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(t, err, `does not have any network config`)
			},
			assertLog: log.Empty,
		},
		{
			name:             "error - network interface and bond missing on server",
			nameArg:          "one",
			interfaceNameArg: "uplink",
			vlanTagsArg:      []int{10, 20, 100},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										Interfaces: []incusosapi.SystemNetworkInterface{}, // no matching network interface
										Bonds: []incusosapi.SystemNetworkBond{
											{
												Name: "bond0", // no matching bond either
											},
										},
									},
								},
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(t, err, `does not have interface or bond "uplink"`)
			},
			assertLog: log.Empty,
		},
		{
			name:             "error - serverSvc.AddSystemNetworkVLAN - revert serverSvc.ReomveSystemNetworkVLAN",
			nameArg:          "one",
			interfaceNameArg: "uplink",
			vlanTagsArg:      []int{10, 20, 100},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										Interfaces: []incusosapi.SystemNetworkInterface{
											{
												Name:     "uplink",
												VLANTags: []int{10, 50},
											},
										},
									},
								},
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										Interfaces: []incusosapi.SystemNetworkInterface{
											{
												Name:     "uplink",
												VLANTags: []int{10, 50},
											},
										},
									},
								},
							},
						},
					},
				},
			},
			clientUpdateNetworkConfig: []queue.Item[*incusosapi.SystemNetworkConfig]{
				// Update first server.
				{
					Value: &incusosapi.SystemNetworkConfig{
						Interfaces: []incusosapi.SystemNetworkInterface{
							{
								Name:     "uplink",
								VLANTags: []int{10, 50, 20, 100}, // Expect the updated set of VLANTags
							},
						},
					},
				},
				// Update second server fails.
				{
					Value: &incusosapi.SystemNetworkConfig{
						Interfaces: []incusosapi.SystemNetworkInterface{
							{
								Name:     "uplink",
								VLANTags: []int{10, 50, 20, 100}, // Expect the updated set of VLANTags
							},
						},
					},
					Err: errors.New("error"),
				},
				// Revert of update on first server fails.
				{
					Value: &incusosapi.SystemNetworkConfig{
						Interfaces: []incusosapi.SystemNetworkInterface{
							{
								Name:     "uplink",
								VLANTags: []int{10, 50}, // Expect only the original set of VLANTags
							},
						},
					},
					Err: boom.Error,
				},
			},

			assertErr: require.Error,
			assertLog: log.Match("Failed to revert previously updated network configuration.*" + boom.Error.Error()),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, false)

			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
			}

			client := &adapterMock.ClusterClientPortMock{
				UpdateNetworkConfigFunc: func(ctx context.Context, server provisioning.Server) error {
					wantConfig, err := queue.Pop(t, &tc.clientUpdateNetworkConfig)

					require.Equal(t, wantConfig, server.OSData.Network.Config)

					return err
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return tc.serverSvcPollServersErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return queue.Pop(t, &tc.serverSvcGetAllWithFilter)
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, client, serverSvc, nil, nil, nil, nil)

			// Run test
			err := clusterSvc.AddServerSystemNetworkVLANTags(ctx, tc.nameArg, tc.interfaceNameArg, tc.vlanTagsArg)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
			require.Empty(t, tc.serverSvcGetAllWithFilter)
			require.Empty(t, tc.clientUpdateNetworkConfig)
		})
	}
}

func TestClusterService_RemoveServerSystemNetworkVLANTags(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                      string
		nameArg                   string
		interfaceNameArg          string
		vlanTagsArg               []int
		repoGetByName             *provisioning.Cluster
		repoGetByNameErr          error
		serverSvcPollServersErr   error
		serverSvcGetAllWithFilter []queue.Item[provisioning.Servers]
		clientUpdateNetworkConfig []queue.Item[*incusosapi.SystemNetworkConfig] // Value is the expected value.

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name:             "success",
			nameArg:          "one",
			interfaceNameArg: "uplink",
			vlanTagsArg:      []int{10, 30},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										Interfaces: []incusosapi.SystemNetworkInterface{
											{
												Name:     "uplink",
												VLANTags: []int{10, 50},
											},
										},
									},
								},
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										Interfaces: []incusosapi.SystemNetworkInterface{
											{
												Name:     "uplink",
												VLANTags: []int{10, 50},
											},
										},
									},
								},
							},
						},
					},
				},
			},
			clientUpdateNetworkConfig: []queue.Item[*incusosapi.SystemNetworkConfig]{
				{
					Value: &incusosapi.SystemNetworkConfig{
						Interfaces: []incusosapi.SystemNetworkInterface{
							{
								Name:     "uplink",
								VLANTags: []int{50}, // Expect the updated set of VLAN tags.
							},
						},
					},
				},
				{
					Value: &incusosapi.SystemNetworkConfig{
						Interfaces: []incusosapi.SystemNetworkInterface{
							{
								Name:     "uplink",
								VLANTags: []int{50}, // Expect the updated set of VLAN tags.
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name:             "success - bond next to unrelated interfaces",
			nameArg:          "one",
			interfaceNameArg: "bond0",
			vlanTagsArg:      []int{10, 30},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										Interfaces: []incusosapi.SystemNetworkInterface{
											{
												Name:     "uplink",
												VLANTags: []int{10, 50},
											},
										},
										Bonds: []incusosapi.SystemNetworkBond{
											{
												Name:     "bond0",
												VLANTags: []int{10, 50},
											},
										},
									},
								},
							},
						},
					},
				},
			},
			clientUpdateNetworkConfig: []queue.Item[*incusosapi.SystemNetworkConfig]{
				{
					Value: &incusosapi.SystemNetworkConfig{
						Interfaces: []incusosapi.SystemNetworkInterface{
							{
								Name:     "uplink",
								VLANTags: []int{10, 50}, // Expect the interface to be left untouched.
							},
						},
						Bonds: []incusosapi.SystemNetworkBond{
							{
								Name:     "bond0",
								VLANTags: []int{50}, // Expect the updated set of VLAN tags.
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},

		{
			name:                    "error - GetByName error",
			nameArg:                 "one",
			interfaceNameArg:        "uplink",
			vlanTagsArg:             []int{10},
			repoGetByNameErr:        boom.Error,
			serverSvcPollServersErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:             "error - server without network config",
			nameArg:          "one",
			interfaceNameArg: "uplink",
			vlanTagsArg:      []int{10},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: nil, // no network config present
								},
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(t, err, `does not have any network config`)
			},
			assertLog: log.Empty,
		},
		{
			name:             "error - network interface and bond missing on server",
			nameArg:          "one",
			interfaceNameArg: "uplink",
			vlanTagsArg:      []int{10},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										Interfaces: []incusosapi.SystemNetworkInterface{}, // no matching network interface
										Bonds: []incusosapi.SystemNetworkBond{
											{
												Name: "bond0", // no matching bond either
											},
										},
									},
								},
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(t, err, `does not have interface or bond "uplink"`)
			},
			assertLog: log.Empty,
		},
		{
			name:             "error - serverSvc.ReomveSystemNetworkVLAN - revert serverSvc.AddSystemNetworkVLAN",
			nameArg:          "one",
			interfaceNameArg: "uplink",
			vlanTagsArg:      []int{10, 30},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										Interfaces: []incusosapi.SystemNetworkInterface{
											{
												Name:     "uplink",
												VLANTags: []int{10, 50},
											},
										},
									},
								},
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										Interfaces: []incusosapi.SystemNetworkInterface{
											{
												Name:     "uplink",
												VLANTags: []int{10, 50},
											},
										},
									},
								},
							},
						},
					},
				},
			},
			clientUpdateNetworkConfig: []queue.Item[*incusosapi.SystemNetworkConfig]{
				// Update on first server.
				{
					Value: &incusosapi.SystemNetworkConfig{
						Interfaces: []incusosapi.SystemNetworkInterface{
							{
								Name:     "uplink",
								VLANTags: []int{50}, // Expect the updated set of VLAN tags.
							},
						},
					},
				},
				// Update on second server fails.
				{
					Value: &incusosapi.SystemNetworkConfig{
						Interfaces: []incusosapi.SystemNetworkInterface{
							{
								Name:     "uplink",
								VLANTags: []int{50}, // Expect the updated set of VLAN tags.
							},
						},
					},
					Err: errors.New("error"),
				},
				// Revert on first server fails.
				{
					Value: &incusosapi.SystemNetworkConfig{
						Interfaces: []incusosapi.SystemNetworkInterface{
							{
								Name:     "uplink",
								VLANTags: []int{10, 50}, // Expect the original set of VLAN tags.
							},
						},
					},
					Err: boom.Error,
				},
			},

			assertErr: require.Error,
			assertLog: log.Match("Failed to revert previously updated network configuration.*" + boom.Error.Error()),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, false)

			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
			}

			client := &adapterMock.ClusterClientPortMock{
				UpdateNetworkConfigFunc: func(ctx context.Context, server provisioning.Server) error {
					_, err := queue.Pop(t, &tc.clientUpdateNetworkConfig)
					return err
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return tc.serverSvcPollServersErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return queue.Pop(t, &tc.serverSvcGetAllWithFilter)
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, client, serverSvc, nil, nil, nil, nil)

			// Run test
			err := clusterSvc.RemoveServerSystemNetworkVLANTags(ctx, tc.nameArg, tc.interfaceNameArg, tc.vlanTagsArg)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
			require.Empty(t, tc.serverSvcGetAllWithFilter)
			require.Empty(t, tc.clientUpdateNetworkConfig)
		})
	}
}

func TestClusterService_UpdateSystemLogging(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                         string
		nameArg                      string
		loggingConfigArg             provisioning.ServerSystemLogging
		repoGetByName                *provisioning.Cluster
		repoGetByNameErr             error
		serverSvcPollServersErr      error
		serverSvcGetAllWithFilter    []queue.Item[provisioning.Servers]
		serverSvcGetSystemLogging    []queue.Item[provisioning.ServerSystemLogging]
		serverSvcUpdateSystemLogging []queue.Item[struct{}]

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name:             "success",
			nameArg:          "one",
			loggingConfigArg: incusosapi.SystemLogging{},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										VLANs: []incusosapi.SystemNetworkVLAN{
											{
												Name: "first",
											},
										},
									},
								},
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										VLANs: []incusosapi.SystemNetworkVLAN{
											{
												Name: "first",
											},
										},
									},
								},
							},
						},
					},
				},
			},
			serverSvcGetSystemLogging: []queue.Item[provisioning.ServerSystemLogging]{
				{},
				{},
			},
			serverSvcUpdateSystemLogging: []queue.Item[struct{}]{
				{},
				{},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},

		{
			name:                    "error - GetByName error",
			nameArg:                 "one",
			loggingConfigArg:        incusosapi.SystemLogging{},
			repoGetByNameErr:        boom.Error,
			serverSvcPollServersErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:             "error - serverSvc.GetSystemLogging",
			nameArg:          "one",
			loggingConfigArg: incusosapi.SystemLogging{},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										VLANs: []incusosapi.SystemNetworkVLAN{
											{
												Name: "first",
											},
										},
									},
								},
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										VLANs: []incusosapi.SystemNetworkVLAN{
											{
												Name: "first",
											},
										},
									},
								},
							},
						},
					},
				},
			},
			serverSvcGetSystemLogging: []queue.Item[provisioning.ServerSystemLogging]{
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:             "error - serverSvc.UpdateSystemLogging - revert",
			nameArg:          "one",
			loggingConfigArg: incusosapi.SystemLogging{},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										VLANs: []incusosapi.SystemNetworkVLAN{
											{
												Name: "first",
											},
										},
									},
								},
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										VLANs: []incusosapi.SystemNetworkVLAN{
											{
												Name: "first",
											},
										},
									},
								},
							},
						},
					},
				},
			},
			serverSvcGetSystemLogging: []queue.Item[provisioning.ServerSystemLogging]{
				{},
				{},
			},
			serverSvcUpdateSystemLogging: []queue.Item[struct{}]{
				// Update server one
				{},
				// Update server two
				{
					Err: errors.New("error"),
				},
				// Revert server one
				{
					Err: boom.Error,
				},
			},

			assertErr: require.Error,
			assertLog: log.Match("Failed to revert previously updated logging config.*" + boom.Error.Error()),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, false)

			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return tc.serverSvcPollServersErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return queue.Pop(t, &tc.serverSvcGetAllWithFilter)
				},
				GetSystemLoggingFunc: func(ctx context.Context, name string) (provisioning.ServerSystemLogging, error) {
					return queue.Pop(t, &tc.serverSvcGetSystemLogging)
				},
				UpdateSystemLoggingFunc: func(ctx context.Context, name string, config provisioning.ServerSystemLogging) error {
					_, err := queue.Pop(t, &tc.serverSvcUpdateSystemLogging)
					return err
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, nil, serverSvc, nil, nil, nil, nil)

			// Run test
			err := clusterSvc.UpdateSystemLogging(ctx, tc.nameArg, tc.loggingConfigArg)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
			require.Empty(t, tc.serverSvcGetAllWithFilter)
			require.Empty(t, tc.serverSvcGetSystemLogging)
			require.Empty(t, tc.serverSvcUpdateSystemLogging)
		})
	}
}

func TestClusterService_UpdateSystemLogging_revertAfterClientWentAway(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	repo := &mock.ClusterRepoMock{
		GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
			return &provisioning.Cluster{Name: name, Status: api.ClusterStatusReady}, nil
		},
	}

	servers := []queue.Item[provisioning.Servers]{
		// GetByName
		{},
		// serverSvc.GetAllWithFilter
		{
			Value: provisioning.Servers{
				{Name: "one", Cluster: new("one"), Status: api.ServerStatusReady, VersionData: api.ServerVersionData{InMaintenance: new(api.NotInMaintenance)}},
				{Name: "two", Cluster: new("one"), Status: api.ServerStatusReady, VersionData: api.ServerVersionData{InMaintenance: new(api.NotInMaintenance)}},
			},
		},
	}

	var updates []error
	serverSvc := &serviceMock.ServerServiceMock{
		PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
			return nil
		},
		GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
			return queue.Pop(t, &servers)
		},
		GetSystemLoggingFunc: func(ctx context.Context, name string) (provisioning.ServerSystemLogging, error) {
			return provisioning.ServerSystemLogging{}, nil
		},
		UpdateSystemLoggingFunc: func(ctx context.Context, name string, config provisioning.ServerSystemLogging) error {
			// The client goes away while server two is updated.
			if len(updates) == 1 {
				cancel()
			}

			updates = append(updates, ctx.Err())
			return ctx.Err()
		},
	}

	clusterSvc := provisioningCluster.New(repo, nil, nil, serverSvc, nil, nil, nil, nil)

	err := clusterSvc.UpdateSystemLogging(ctx, "one", incusosapi.SystemLogging{})
	require.ErrorIs(t, err, context.Canceled)

	// Server one is updated, server two fails and server one is reverted.
	require.Len(t, updates, 3)
	require.NoError(t, updates[2], "the revert runs after the client went away")
}

func TestClusterService_UpdateSystemKernel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                        string
		nameArg                     string
		kernelConfigArg             provisioning.ServerSystemKernel
		repoGetByName               *provisioning.Cluster
		repoGetByNameErr            error
		serverSvcPollServersErr     error
		serverSvcGetAllWithFilter   []queue.Item[provisioning.Servers]
		serverSvcGetSystemKernel    []queue.Item[provisioning.ServerSystemKernel]
		serverSvcUpdateSystemKernel []queue.Item[struct{}]

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name:            "success",
			nameArg:         "one",
			kernelConfigArg: incusosapi.SystemKernel{},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										VLANs: []incusosapi.SystemNetworkVLAN{
											{
												Name: "first",
											},
										},
									},
								},
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										VLANs: []incusosapi.SystemNetworkVLAN{
											{
												Name: "first",
											},
										},
									},
								},
							},
						},
					},
				},
			},
			serverSvcGetSystemKernel: []queue.Item[provisioning.ServerSystemKernel]{
				{},
				{},
			},
			serverSvcUpdateSystemKernel: []queue.Item[struct{}]{
				{},
				{},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},

		{
			name:                    "error - GetByName error",
			nameArg:                 "one",
			kernelConfigArg:         incusosapi.SystemKernel{},
			repoGetByNameErr:        boom.Error,
			serverSvcPollServersErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:            "error - serverSvc.GetSystemKernel",
			nameArg:         "one",
			kernelConfigArg: incusosapi.SystemKernel{},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										VLANs: []incusosapi.SystemNetworkVLAN{
											{
												Name: "first",
											},
										},
									},
								},
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										VLANs: []incusosapi.SystemNetworkVLAN{
											{
												Name: "first",
											},
										},
									},
								},
							},
						},
					},
				},
			},
			serverSvcGetSystemKernel: []queue.Item[provisioning.ServerSystemKernel]{
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:            "error - serverSvc.UpdateSystemKernel - revert",
			nameArg:         "one",
			kernelConfigArg: incusosapi.SystemKernel{},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										VLANs: []incusosapi.SystemNetworkVLAN{
											{
												Name: "first",
											},
										},
									},
								},
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										VLANs: []incusosapi.SystemNetworkVLAN{
											{
												Name: "first",
											},
										},
									},
								},
							},
						},
					},
				},
			},
			serverSvcGetSystemKernel: []queue.Item[provisioning.ServerSystemKernel]{
				{},
				{},
			},
			serverSvcUpdateSystemKernel: []queue.Item[struct{}]{
				// Update server one
				{},
				// Update server two
				{
					Err: errors.New("error"),
				},
				// Revert server one
				{
					Err: boom.Error,
				},
			},

			assertErr: require.Error,
			assertLog: log.Match("Failed to revert previously updated kernel config.*" + boom.Error.Error()),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, false)

			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return tc.serverSvcPollServersErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return queue.Pop(t, &tc.serverSvcGetAllWithFilter)
				},
				GetSystemKernelFunc: func(ctx context.Context, name string) (provisioning.ServerSystemKernel, error) {
					return queue.Pop(t, &tc.serverSvcGetSystemKernel)
				},
				UpdateSystemKernelFunc: func(ctx context.Context, name string, config provisioning.ServerSystemKernel) error {
					_, err := queue.Pop(t, &tc.serverSvcUpdateSystemKernel)
					return err
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, nil, serverSvc, nil, nil, nil, nil)

			// Run test
			err := clusterSvc.UpdateSystemKernel(ctx, tc.nameArg, tc.kernelConfigArg)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
			require.Empty(t, tc.serverSvcGetAllWithFilter)
			require.Empty(t, tc.serverSvcGetSystemKernel)
			require.Empty(t, tc.serverSvcUpdateSystemKernel)
		})
	}
}

func TestClusterService_AddApplication(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                      string
		nameArg                   string
		applicationNameArg        string
		repoGetByName             *provisioning.Cluster
		repoGetByNameErr          error
		serverSvcPollServersErr   error
		serverSvcGetAllWithFilter []queue.Item[provisioning.Servers]
		serverSvcAddApplication   []queue.Item[struct{}]

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name:               "success",
			nameArg:            "one",
			applicationNameArg: "debug",
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										VLANs: []incusosapi.SystemNetworkVLAN{
											{
												Name: "first",
											},
										},
									},
								},
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										VLANs: []incusosapi.SystemNetworkVLAN{
											{
												Name: "first",
											},
										},
									},
								},
							},
						},
					},
				},
			},
			serverSvcAddApplication: []queue.Item[struct{}]{
				{},
				{},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},

		{
			name:                    "error - GetByName error",
			nameArg:                 "one",
			applicationNameArg:      "debug",
			repoGetByNameErr:        boom.Error,
			serverSvcPollServersErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:               "error - serverSvc.AddApplication",
			nameArg:            "one",
			applicationNameArg: "debug",
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										VLANs: []incusosapi.SystemNetworkVLAN{
											{
												Name: "first",
											},
										},
									},
								},
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
							OSData: api.OSData{
								Network: incusosapi.SystemNetwork{
									Config: &incusosapi.SystemNetworkConfig{
										VLANs: []incusosapi.SystemNetworkVLAN{
											{
												Name: "first",
											},
										},
									},
								},
							},
						},
					},
				},
			},
			serverSvcAddApplication: []queue.Item[struct{}]{
				{},
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return tc.serverSvcPollServersErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return queue.Pop(t, &tc.serverSvcGetAllWithFilter)
				},
				AddApplicationFunc: func(ctx context.Context, name, applicationName string) error {
					_, err := queue.Pop(t, &tc.serverSvcAddApplication)
					return err
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, nil, serverSvc, nil, nil, nil, nil)

			// Run test
			err := clusterSvc.AddApplication(context.Background(), tc.nameArg, tc.applicationNameArg)

			// Assert
			tc.assertErr(t, err)
			require.Empty(t, tc.serverSvcGetAllWithFilter)
			require.Empty(t, tc.serverSvcAddApplication)
		})
	}
}

func TestClusterService_AddStorageTargetISCSI(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                      string
		nameArg                   string
		targetArg                 incusosapi.ServiceISCSITarget
		repoGetByName             *provisioning.Cluster
		repoGetByNameErr          error
		clientGetOSServiceISCSI   []queue.Item[incusosapi.ServiceISCSI]
		clientUpdateOSService     []queue.Item[bool] // bool is the expected value for the enabled flag of the service.
		serverSvcPollServersErr   error
		serverSvcGetAllWithFilter []queue.Item[provisioning.Servers]

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name:    "success",
			nameArg: "one",
			targetArg: incusosapi.ServiceISCSITarget{
				Target:  "target",
				Address: "address",
				Port:    1234,
			},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{
					Value: incusosapi.ServiceISCSI{
						Config: incusosapi.ServiceISCSIConfig{
							Enabled: false, // false on purpose
							Targets: []incusosapi.ServiceISCSITarget{},
						},
					},
				},
				{
					Value: incusosapi.ServiceISCSI{
						Config: incusosapi.ServiceISCSIConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceISCSITarget{},
						},
					},
				},
			},
			clientUpdateOSService: []queue.Item[bool]{
				{
					Value: true,
				},
				{
					Value: true,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},

		{
			name:    "error - GetByName error",
			nameArg: "one",
			targetArg: incusosapi.ServiceISCSITarget{
				Target:  "target",
				Address: "address",
				Port:    1234,
			},
			repoGetByNameErr:        boom.Error,
			serverSvcPollServersErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:    "error - client.GetOSServiceISCSI",
			nameArg: "one",
			targetArg: incusosapi.ServiceISCSITarget{
				Target:  "target",
				Address: "address",
				Port:    1234,
			},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{
					Err: boom.Error,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:    "error - iscsi service target already present",
			nameArg: "one",
			targetArg: incusosapi.ServiceISCSITarget{
				Target:  "target",
				Address: "address",
				Port:    1234,
			},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{
					Value: incusosapi.ServiceISCSI{
						Config: incusosapi.ServiceISCSIConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceISCSITarget{
								{
									Target:  "target",
									Address: "address",
									Port:    1234,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Service iscsi target "target" (address:1234) already defined on server`)
			},
			assertLog: log.Empty,
		},
		{
			name:    "error - client.UpdateOSService - revert client.UpdateOSService",
			nameArg: "one",
			targetArg: incusosapi.ServiceISCSITarget{
				Target:  "target",
				Address: "address",
				Port:    1234,
			},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{
					Value: incusosapi.ServiceISCSI{
						Config: incusosapi.ServiceISCSIConfig{
							Enabled: false, // false on purpose
							Targets: []incusosapi.ServiceISCSITarget{},
						},
					},
				},
				{
					Value: incusosapi.ServiceISCSI{
						Config: incusosapi.ServiceISCSIConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceISCSITarget{},
						},
					},
				},
			},
			clientUpdateOSService: []queue.Item[bool]{
				// First update successful.
				{
					Value: true,
				},
				// Second update error.
				{
					Value: true,
					Err:   errors.New("error"),
				},
				// Revert of first update error.
				{
					Value: false,
					Err:   boom.Error,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: require.Error,
			assertLog: log.Match("Failed to revert previously updated iscsi service config.*" + boom.Error.Error()),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, false)

			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
			}

			client := &adapterMock.ClusterClientPortMock{
				GetOSServiceISCSIFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceISCSI, error) {
					config, err := queue.Pop(t, &tc.clientGetOSServiceISCSI)
					return config, err
				},
				UpdateOSServiceFunc: func(ctx context.Context, server provisioning.Server, name string, config any) error {
					wantEnabled, err := queue.Pop(t, &tc.clientUpdateOSService)
					require.Equal(t, wantEnabled, config.(incusosapi.ServiceISCSI).Config.Enabled)
					return err
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return tc.serverSvcPollServersErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return queue.Pop(t, &tc.serverSvcGetAllWithFilter)
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, client, serverSvc, nil, nil, nil, nil)

			// Run test
			err := clusterSvc.AddStorageTargetISCSI(ctx, tc.nameArg, tc.targetArg)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
			require.Empty(t, tc.serverSvcGetAllWithFilter)
			require.Empty(t, tc.clientGetOSServiceISCSI)
			require.Empty(t, tc.clientUpdateOSService)
		})
	}
}

func TestClusterService_RemoveStorageTargetISCSI(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                      string
		nameArg                   string
		targetArg                 incusosapi.ServiceISCSITarget
		repoGetByName             *provisioning.Cluster
		repoGetByNameErr          error
		clientGetOSServiceISCSI   []queue.Item[incusosapi.ServiceISCSI]
		clientUpdateOSService     []queue.Item[bool] // bool is the expected value for the enabled flag of the service.
		serverSvcPollServersErr   error
		serverSvcGetAllWithFilter []queue.Item[provisioning.Servers]

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name:    "success",
			nameArg: "one",
			targetArg: incusosapi.ServiceISCSITarget{
				Target:  "target",
				Address: "address",
				Port:    1234,
			},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{
					Value: incusosapi.ServiceISCSI{
						Config: incusosapi.ServiceISCSIConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceISCSITarget{
								{
									Target:  "target",
									Address: "address",
									Port:    1234,
								},
								{
									Target:  "keep",
									Address: "keep",
									Port:    1234,
								},
							},
						},
					},
				},
				{
					Value: incusosapi.ServiceISCSI{
						Config: incusosapi.ServiceISCSIConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceISCSITarget{
								{
									Target:  "target",
									Address: "address",
									Port:    1234,
								},
								{
									Target:  "keep",
									Address: "keep",
									Port:    1234,
								},
							},
						},
					},
				},
			},
			clientUpdateOSService: []queue.Item[bool]{
				{
					Value: true,
				},
				{
					Value: true,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},

		{
			name:    "error - GetByName error",
			nameArg: "one",
			targetArg: incusosapi.ServiceISCSITarget{
				Target:  "target",
				Address: "address",
				Port:    1234,
			},
			repoGetByNameErr:        boom.Error,
			serverSvcPollServersErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:    "error - client.GetOSServiceISCSI",
			nameArg: "one",
			targetArg: incusosapi.ServiceISCSITarget{
				Target:  "target",
				Address: "address",
				Port:    1234,
			},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{
					Err: boom.Error,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:    "error - iscsi service target missing",
			nameArg: "one",
			targetArg: incusosapi.ServiceISCSITarget{
				Target:  "target",
				Address: "address",
				Port:    1234,
			},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{
					Value: incusosapi.ServiceISCSI{
						Config: incusosapi.ServiceISCSIConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceISCSITarget{}, // target missing
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Service iscsi target "target" (address:1234) does not exist on server`)
			},
			assertLog: log.Empty,
		},
		{
			name:    "error - client.UpdateOSService - revert client.UpdateOSService",
			nameArg: "one",
			targetArg: incusosapi.ServiceISCSITarget{
				Target:  "target",
				Address: "address",
				Port:    1234,
			},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceISCSI: []queue.Item[incusosapi.ServiceISCSI]{
				{
					Value: incusosapi.ServiceISCSI{
						Config: incusosapi.ServiceISCSIConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceISCSITarget{
								{
									Target:  "target",
									Address: "address",
									Port:    1234,
								},
							},
						},
					},
				},
				{
					Value: incusosapi.ServiceISCSI{
						Config: incusosapi.ServiceISCSIConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceISCSITarget{
								{
									Target:  "target",
									Address: "address",
									Port:    1234,
								},
							},
						},
					},
				},
			},
			clientUpdateOSService: []queue.Item[bool]{
				// First update successful.
				{
					Value: true,
				},
				// Second update error.
				{
					Value: true,
					Err:   errors.New("error"),
				},
				// Revert of first update error.
				{
					Value: true,
					Err:   boom.Error,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: require.Error,
			assertLog: log.Match("Failed to revert previously updated iscsi service config.*" + boom.Error.Error()),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, false)

			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
			}

			client := &adapterMock.ClusterClientPortMock{
				GetOSServiceISCSIFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceISCSI, error) {
					config, err := queue.Pop(t, &tc.clientGetOSServiceISCSI)
					return config, err
				},
				UpdateOSServiceFunc: func(ctx context.Context, server provisioning.Server, name string, config any) error {
					wantEnabled, err := queue.Pop(t, &tc.clientUpdateOSService)
					require.Equal(t, wantEnabled, config.(incusosapi.ServiceISCSI).Config.Enabled)
					return err
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return tc.serverSvcPollServersErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return queue.Pop(t, &tc.serverSvcGetAllWithFilter)
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, client, serverSvc, nil, nil, nil, nil)

			// Run test
			err := clusterSvc.RemoveStorageTargetISCSI(ctx, tc.nameArg, tc.targetArg)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
			require.Empty(t, tc.serverSvcGetAllWithFilter)
			require.Empty(t, tc.clientGetOSServiceISCSI)
			require.Empty(t, tc.clientUpdateOSService)
		})
	}
}

func TestClusterService_AddStorageTargetMultipath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                        string
		nameArg                     string
		targetArg                   string
		repoGetByName               *provisioning.Cluster
		repoGetByNameErr            error
		clientGetOSServiceMultipath []queue.Item[incusosapi.ServiceMultipath]
		clientUpdateOSService       []queue.Item[bool] // bool is the expected value for the enabled flag of the service.
		serverSvcPollServersErr     error
		serverSvcGetAllWithFilter   []queue.Item[provisioning.Servers]

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name:      "success",
			nameArg:   "one",
			targetArg: "target",
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: false, // false on purpose
							WWNs:    []string{},
						},
					},
				},
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{},
						},
					},
				},
			},
			clientUpdateOSService: []queue.Item[bool]{
				{
					Value: true,
				},
				{
					Value: true,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},

		{
			name:                    "error - GetByName error",
			nameArg:                 "one",
			targetArg:               "target",
			repoGetByNameErr:        boom.Error,
			serverSvcPollServersErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:      "error - client.GetOSServiceMultipath",
			nameArg:   "one",
			targetArg: "target",
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{
					Err: boom.Error,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:      "error - multipath service target already present",
			nameArg:   "one",
			targetArg: "target",
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"target"},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Service multipath target "target" already defined on server`)
			},
			assertLog: log.Empty,
		},
		{
			name:      "error - client.UpdateOSService - revert client.UpdateOSService",
			nameArg:   "one",
			targetArg: "target",
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: false, // false on purpose
							WWNs:    []string{},
						},
					},
				},
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{},
						},
					},
				},
			},
			clientUpdateOSService: []queue.Item[bool]{
				// First update successful.
				{
					Value: true,
				},
				// Second update error.
				{
					Value: true,
					Err:   errors.New("error"),
				},
				// Revert of first update error.
				{
					Value: false,
					Err:   boom.Error,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: require.Error,
			assertLog: log.Match("Failed to revert previously updated multipath service config.*" + boom.Error.Error()),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, false)

			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
			}

			client := &adapterMock.ClusterClientPortMock{
				GetOSServiceMultipathFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceMultipath, error) {
					config, err := queue.Pop(t, &tc.clientGetOSServiceMultipath)
					return config, err
				},
				UpdateOSServiceFunc: func(ctx context.Context, server provisioning.Server, name string, config any) error {
					wantEnabled, err := queue.Pop(t, &tc.clientUpdateOSService)
					require.Equal(t, wantEnabled, config.(incusosapi.ServiceMultipath).Config.Enabled)
					return err
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return tc.serverSvcPollServersErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return queue.Pop(t, &tc.serverSvcGetAllWithFilter)
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, client, serverSvc, nil, nil, nil, nil)

			// Run test
			err := clusterSvc.AddStorageTargetMultipath(ctx, tc.nameArg, tc.targetArg)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
			require.Empty(t, tc.serverSvcGetAllWithFilter)
			require.Empty(t, tc.clientGetOSServiceMultipath)
			require.Empty(t, tc.clientUpdateOSService)
		})
	}
}

func TestClusterService_RemoveStorageTargetMultipath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                        string
		nameArg                     string
		targetArg                   string
		repoGetByName               *provisioning.Cluster
		repoGetByNameErr            error
		clientGetOSServiceMultipath []queue.Item[incusosapi.ServiceMultipath]
		clientUpdateOSService       []queue.Item[bool] // bool is the expected value for the enabled flag of the service.
		serverSvcPollServersErr     error
		serverSvcGetAllWithFilter   []queue.Item[provisioning.Servers]

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name:      "success",
			nameArg:   "one",
			targetArg: "target",
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: false, // false on purpose
							WWNs:    []string{"target", "keep"},
						},
					},
				},
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"target", "keep"},
						},
					},
				},
			},
			clientUpdateOSService: []queue.Item[bool]{
				{
					Value: true,
				},
				{
					Value: true,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},

		{
			name:                    "error - GetByName error",
			nameArg:                 "one",
			targetArg:               "target",
			repoGetByNameErr:        boom.Error,
			serverSvcPollServersErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:      "error - client.GetOSServiceMultipath",
			nameArg:   "one",
			targetArg: "target",
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{
					Err: boom.Error,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:      "error - multipath service target missing",
			nameArg:   "one",
			targetArg: "target",
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{}, // target missing
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Service multipath target "target" does not exist on server`)
			},
			assertLog: log.Empty,
		},
		{
			name:      "error - client.UpdateOSService - revert client.UpdateOSService",
			nameArg:   "one",
			targetArg: "target",
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceMultipath: []queue.Item[incusosapi.ServiceMultipath]{
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: false, // false on purpose
							WWNs:    []string{"target"},
						},
					},
				},
				{
					Value: incusosapi.ServiceMultipath{
						Config: incusosapi.ServiceMultipathConfig{
							Enabled: true,
							WWNs:    []string{"target"},
						},
					},
				},
			},
			clientUpdateOSService: []queue.Item[bool]{
				// First update successful.
				{
					Value: true,
				},
				// Second update error.
				{
					Value: true,
					Err:   errors.New("error"),
				},
				// Revert of first update error.
				{
					Value: false,
					Err:   boom.Error,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: require.Error,
			assertLog: log.Match("Failed to revert previously updated multipath service config.*" + boom.Error.Error()),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, false)

			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
			}

			client := &adapterMock.ClusterClientPortMock{
				GetOSServiceMultipathFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceMultipath, error) {
					config, err := queue.Pop(t, &tc.clientGetOSServiceMultipath)
					return config, err
				},
				UpdateOSServiceFunc: func(ctx context.Context, server provisioning.Server, name string, config any) error {
					wantEnabled, err := queue.Pop(t, &tc.clientUpdateOSService)
					require.Equal(t, wantEnabled, config.(incusosapi.ServiceMultipath).Config.Enabled)
					return err
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return tc.serverSvcPollServersErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return queue.Pop(t, &tc.serverSvcGetAllWithFilter)
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, client, serverSvc, nil, nil, nil, nil)

			// Run test
			err := clusterSvc.RemoveStorageTargetMultipath(ctx, tc.nameArg, tc.targetArg)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
			require.Empty(t, tc.serverSvcGetAllWithFilter)
			require.Empty(t, tc.clientGetOSServiceMultipath)
			require.Empty(t, tc.clientUpdateOSService)
		})
	}
}

func TestClusterService_AddStorageTargetNVME(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                      string
		nameArg                   string
		targetArg                 incusosapi.ServiceNVMETarget
		repoGetByName             *provisioning.Cluster
		repoGetByNameErr          error
		clientGetOSServiceNVM     []queue.Item[incusosapi.ServiceNVME]
		clientUpdateOSService     []queue.Item[bool] // bool is the expected value for the enabled flag of the service.
		serverSvcPollServersErr   error
		serverSvcGetAllWithFilter []queue.Item[provisioning.Servers]

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name:    "success",
			nameArg: "one",
			targetArg: incusosapi.ServiceNVMETarget{
				Transport: "target",
				Address:   "address",
				Port:      1234,
			},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceNVM: []queue.Item[incusosapi.ServiceNVME]{
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: false, // false on purpose
							Targets: []incusosapi.ServiceNVMETarget{},
						},
					},
				},
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{},
						},
					},
				},
			},
			clientUpdateOSService: []queue.Item[bool]{
				{
					Value: true,
				},
				{
					Value: true,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},

		{
			name:    "error - GetByName error",
			nameArg: "one",
			targetArg: incusosapi.ServiceNVMETarget{
				Transport: "target",
				Address:   "address",
				Port:      1234,
			},
			repoGetByNameErr:        boom.Error,
			serverSvcPollServersErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:    "error - client.GetOSServiceNVME",
			nameArg: "one",
			targetArg: incusosapi.ServiceNVMETarget{
				Transport: "target",
				Address:   "address",
				Port:      1234,
			},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceNVM: []queue.Item[incusosapi.ServiceNVME]{
				{
					Err: boom.Error,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:    "error - nvme service target already present",
			nameArg: "one",
			targetArg: incusosapi.ServiceNVMETarget{
				Transport: "target",
				Address:   "address",
				Port:      1234,
			},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceNVM: []queue.Item[incusosapi.ServiceNVME]{
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "target",
									Address:   "address",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Service nvme transport "target" (address:1234) already defined on server`)
			},
			assertLog: log.Empty,
		},
		{
			name:    "error - client.UpdateOSService - revert client.UpdateOSService",
			nameArg: "one",
			targetArg: incusosapi.ServiceNVMETarget{
				Transport: "target",
				Address:   "address",
				Port:      1234,
			},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceNVM: []queue.Item[incusosapi.ServiceNVME]{
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: false, // false on purpose
							Targets: []incusosapi.ServiceNVMETarget{},
						},
					},
				},
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{},
						},
					},
				},
			},
			clientUpdateOSService: []queue.Item[bool]{
				// First update successful.
				{
					Value: true,
				},
				// Second update error.
				{
					Value: true,
					Err:   errors.New("error"),
				},
				// Revert of first update error.
				{
					Value: false,
					Err:   boom.Error,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: require.Error,
			assertLog: log.Match("Failed to revert previously updated nvme service config.*" + boom.Error.Error()),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, false)

			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
			}

			client := &adapterMock.ClusterClientPortMock{
				GetOSServiceNVMEFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceNVME, error) {
					config, err := queue.Pop(t, &tc.clientGetOSServiceNVM)
					return config, err
				},
				UpdateOSServiceFunc: func(ctx context.Context, server provisioning.Server, name string, config any) error {
					wantEnabled, err := queue.Pop(t, &tc.clientUpdateOSService)
					require.Equal(t, wantEnabled, config.(incusosapi.ServiceNVME).Config.Enabled)
					return err
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return tc.serverSvcPollServersErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return queue.Pop(t, &tc.serverSvcGetAllWithFilter)
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, client, serverSvc, nil, nil, nil, nil)

			// Run test
			err := clusterSvc.AddStorageTargetNVME(ctx, tc.nameArg, tc.targetArg)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
			require.Empty(t, tc.serverSvcGetAllWithFilter)
			require.Empty(t, tc.clientGetOSServiceNVM)
			require.Empty(t, tc.clientUpdateOSService)
		})
	}
}

func TestClusterService_RemoveStorageTargetNVME(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                      string
		nameArg                   string
		targetArg                 incusosapi.ServiceNVMETarget
		repoGetByName             *provisioning.Cluster
		repoGetByNameErr          error
		clientGetOSServiceNVME    []queue.Item[incusosapi.ServiceNVME]
		clientUpdateOSService     []queue.Item[bool] // bool is the expected value for the enabled flag of the service.
		serverSvcPollServersErr   error
		serverSvcGetAllWithFilter []queue.Item[provisioning.Servers]

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name:    "success",
			nameArg: "one",
			targetArg: incusosapi.ServiceNVMETarget{
				Transport: "target",
				Address:   "address",
				Port:      1234,
			},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: false, // false on purpose
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "target",
									Address:   "address",
									Port:      1234,
								},
								{
									Transport: "keep",
									Address:   "keep",
									Port:      1234,
								},
							},
						},
					},
				},
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "target",
									Address:   "address",
									Port:      1234,
								},
								{
									Transport: "keep",
									Address:   "keep",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			clientUpdateOSService: []queue.Item[bool]{
				{
					Value: true,
				},
				{
					Value: true,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},

		{
			name:    "error - GetByName error",
			nameArg: "one",
			targetArg: incusosapi.ServiceNVMETarget{
				Transport: "target",
				Address:   "address",
				Port:      1234,
			},
			repoGetByNameErr:        boom.Error,
			serverSvcPollServersErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:    "error - client.GetOSServiceNVME",
			nameArg: "one",
			targetArg: incusosapi.ServiceNVMETarget{
				Transport: "target",
				Address:   "address",
				Port:      1234,
			},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{
					Err: boom.Error,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:    "error - nvme service target missing",
			nameArg: "one",
			targetArg: incusosapi.ServiceNVMETarget{
				Transport: "target",
				Address:   "address",
				Port:      1234,
			},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{}, // target missing
						},
					},
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Service nvme transport "target" (address:1234) does not exist on server`)
			},
			assertLog: log.Empty,
		},
		{
			name:    "error - client.UpdateOSService - revert client.UpdateOSService",
			nameArg: "one",
			targetArg: incusosapi.ServiceNVMETarget{
				Transport: "target",
				Address:   "address",
				Port:      1234,
			},
			repoGetByName: &provisioning.Cluster{
				Name:   "one",
				Status: api.ClusterStatusReady,
			},
			clientGetOSServiceNVME: []queue.Item[incusosapi.ServiceNVME]{
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: false, // false on purpose
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "target",
									Address:   "address",
									Port:      1234,
								},
							},
						},
					},
				},
				{
					Value: incusosapi.ServiceNVME{
						Config: incusosapi.ServiceNVMEConfig{
							Enabled: true,
							Targets: []incusosapi.ServiceNVMETarget{
								{
									Transport: "target",
									Address:   "address",
									Port:      1234,
								},
							},
						},
					},
				},
			},
			clientUpdateOSService: []queue.Item[bool]{
				// First update successful.
				{
					Value: true,
				},
				// Second update error.
				{
					Value: true,
					Err:   errors.New("error"),
				},
				// Revert of first update error.
				{
					Value: false,
					Err:   boom.Error,
				},
			},
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{
					Value: provisioning.Servers{
						{
							Name:         "one",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
						{
							Name:         "two",
							Cluster:      new("one"),
							Status:       api.ServerStatusReady,
							StatusDetail: api.ServerStatusDetailNone,
							VersionData: api.ServerVersionData{
								InMaintenance: new(api.NotInMaintenance),
							},
						},
					},
				},
			},

			assertErr: require.Error,
			assertLog: log.Match("Failed to revert previously updated nvme service config.*" + boom.Error.Error()),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, false)

			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
			}

			client := &adapterMock.ClusterClientPortMock{
				GetOSServiceNVMEFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceNVME, error) {
					config, err := queue.Pop(t, &tc.clientGetOSServiceNVME)
					return config, err
				},
				UpdateOSServiceFunc: func(ctx context.Context, server provisioning.Server, name string, config any) error {
					wantEnabled, err := queue.Pop(t, &tc.clientUpdateOSService)
					require.Equal(t, wantEnabled, config.(incusosapi.ServiceNVME).Config.Enabled)
					return err
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return tc.serverSvcPollServersErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return queue.Pop(t, &tc.serverSvcGetAllWithFilter)
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, client, serverSvc, nil, nil, nil, nil)

			// Run test
			err := clusterSvc.RemoveStorageTargetNVME(ctx, tc.nameArg, tc.targetArg)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
			require.Empty(t, tc.serverSvcGetAllWithFilter)
			require.Empty(t, tc.clientGetOSServiceNVME)
			require.Empty(t, tc.clientUpdateOSService)
		})
	}
}

func TestClusterService_StartLifecycleEventsMonitor(t *testing.T) {
	doneChannel := func() chan struct{} {
		t.Helper()
		return make(chan struct{})
	}

	doneNonBlocking := func() chan struct{} {
		t.Helper()
		ch := make(chan struct{})
		close(ch)
		return ch
	}

	tests := []struct {
		name                           string
		initDone                       func() chan struct{}
		repoGetAllClusters             provisioning.Clusters
		repoGetAllErr                  error
		serverSvcGetAllWithFilterErr   error
		clientSubscribeLifecycleEvent  []queue.Item[func(cancel func()) (chan domain.LifecycleEvent, chan error, error)]
		inventorySyncerResyncByNameErr error

		assertErr           require.ErrorAssertionFunc
		wantProcessedEvents int
		assertLog           log.MatcherFunc
	}{
		{
			name:     "success - one cluster and one event",
			initDone: doneChannel,
			repoGetAllClusters: provisioning.Clusters{
				{
					Name: "one",
				},
			},
			clientSubscribeLifecycleEvent: []queue.Item[func(cancel func()) (chan domain.LifecycleEvent, chan error, error)]{
				{
					Value: func(_ func()) (chan domain.LifecycleEvent, chan error, error) {
						t.Helper()

						events := make(chan domain.LifecycleEvent, 1)
						events <- domain.LifecycleEvent{
							ResourceType: domain.ResourceTypeImage,
						}

						return events, nil, nil
					},
				},
			},

			assertErr:           require.NoError,
			wantProcessedEvents: 1,
			assertLog:           log.Noop,
		},
		{
			name:          "error - GetAll",
			initDone:      doneNonBlocking,
			repoGetAllErr: boom.Error,

			assertErr: require.Error,
			assertLog: log.Noop,
		},
		{
			name:     "error - GetEndpoint",
			initDone: doneNonBlocking,
			repoGetAllClusters: provisioning.Clusters{
				{
					Name: "one",
				},
			},
			serverSvcGetAllWithFilterErr: boom.Error,

			assertErr: require.NoError,
			assertLog: log.Contains("Failed to start lifecycle monitor"),
		},
		{
			name:     "error - client.SubscribeLifecycleEvents - ctx.Done",
			initDone: doneChannel,
			repoGetAllClusters: provisioning.Clusters{
				{
					Name: "one",
				},
			},
			clientSubscribeLifecycleEvent: []queue.Item[func(cancel func()) (chan domain.LifecycleEvent, chan error, error)]{
				{
					Value: func(_ func()) (chan domain.LifecycleEvent, chan error, error) {
						return nil, nil, boom.Error
					},
				},
				{
					Value: func(cancel func()) (chan domain.LifecycleEvent, chan error, error) {
						cancel()

						return nil, nil, boom.Error
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.Contains("Failed to re-establish event stream"),
		},
		{
			name:     "error - client.SubscribeLifecycleEvents - retry",
			initDone: doneChannel,
			repoGetAllClusters: provisioning.Clusters{
				{
					Name: "one",
				},
			},
			clientSubscribeLifecycleEvent: []queue.Item[func(cancel func()) (chan domain.LifecycleEvent, chan error, error)]{
				{
					Value: func(_ func()) (chan domain.LifecycleEvent, chan error, error) {
						return nil, nil, boom.Error
					},
				},
				{
					Value: func(_ func()) (chan domain.LifecycleEvent, chan error, error) {
						events := make(chan domain.LifecycleEvent, 1)
						events <- domain.LifecycleEvent{
							ResourceType: domain.ResourceTypeImage,
						}

						return events, nil, nil
					},
				},
			},

			assertErr:           require.NoError,
			wantProcessedEvents: 1,
			assertLog:           log.Contains("Failed to re-establish event stream"),
		},
		{
			name:     "error - unavailable inventory syncer",
			initDone: doneChannel,
			repoGetAllClusters: provisioning.Clusters{
				{
					Name: "one",
				},
			},
			clientSubscribeLifecycleEvent: []queue.Item[func(cancel func()) (chan domain.LifecycleEvent, chan error, error)]{
				{
					Value: func(_ func()) (chan domain.LifecycleEvent, chan error, error) {
						t.Helper()

						events := make(chan domain.LifecycleEvent, 2)
						events <- domain.LifecycleEvent{
							ResourceType: domain.ResourceType("unavailable"), // unavailable inventory syncer
						}

						events <- domain.LifecycleEvent{
							ResourceType: domain.ResourceTypeImage,
						}

						return events, nil, nil
					},
				},
			},
			inventorySyncerResyncByNameErr: boom.Error,

			assertErr:           require.NoError,
			wantProcessedEvents: 1,
			assertLog:           log.Contains("No inventory syncer available for the resource type"),
		},
		{
			name:     "error - inventorySyncer.ResyncByName",
			initDone: doneChannel,
			repoGetAllClusters: provisioning.Clusters{
				{
					Name: "one",
				},
			},
			clientSubscribeLifecycleEvent: []queue.Item[func(cancel func()) (chan domain.LifecycleEvent, chan error, error)]{
				{
					Value: func(_ func()) (chan domain.LifecycleEvent, chan error, error) {
						t.Helper()

						events := make(chan domain.LifecycleEvent, 1)
						events <- domain.LifecycleEvent{
							ResourceType: domain.ResourceTypeImage,
						}

						return events, nil, nil
					},
				},
			},
			inventorySyncerResyncByNameErr: boom.Error,

			assertErr:           require.NoError,
			wantProcessedEvents: 1,
			assertLog:           log.Contains("Failed to resync"),
		},
		{
			name:     "error - Lifecycle subscription ended",
			initDone: doneChannel,
			repoGetAllClusters: provisioning.Clusters{
				{
					Name: "one",
				},
			},
			clientSubscribeLifecycleEvent: []queue.Item[func(cancel func()) (chan domain.LifecycleEvent, chan error, error)]{
				{
					Value: func(_ func()) (chan domain.LifecycleEvent, chan error, error) {
						t.Helper()

						errChan := make(chan error, 1)
						errChan <- boom.Error

						return nil, errChan, nil
					},
				},
				{
					Value: func(_ func()) (chan domain.LifecycleEvent, chan error, error) {
						t.Helper()

						events := make(chan domain.LifecycleEvent, 1)
						events <- domain.LifecycleEvent{
							ResourceType: domain.ResourceTypeImage,
						}

						return events, nil, nil
					},
				},
			},

			assertErr:           require.NoError,
			wantProcessedEvents: 1,
			assertLog:           log.Contains("Lifecycle events subscription ended"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// Setup
				cancableCtx, cancel := context.WithCancel(t.Context())
				defer cancel()

				logBuf := &log.SyncBuffer{}
				err := logger.InitLogger(logBuf, "", false, false, false)
				require.NoError(t, err)

				done := tc.initDone()

				repo := &mock.ClusterRepoMock{
					GetAllFunc: func(ctx context.Context) (provisioning.Clusters, error) {
						return tc.repoGetAllClusters, tc.repoGetAllErr
					},
				}

				serverSvc := &serviceMock.ServerServiceMock{
					GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
						return provisioning.Servers{}, tc.serverSvcGetAllWithFilterErr
					},
				}

				client := &adapterMock.ClusterClientPortMock{
					SubscribeLifecycleEventsFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (chan domain.LifecycleEvent, chan error, error) {
						call, _ := queue.PopRetainLast(t, &tc.clientSubscribeLifecycleEvent)
						return call(cancel)
					},
				}

				processedEvents := 0
				processedEventsMu := sync.Mutex{}

				inventorySyncer := &serviceMock.InventorySyncerMock{
					ResyncByNameFunc: func(ctx context.Context, clusterName string, sourceDetails domain.LifecycleEvent) error {
						processedEventsMu.Lock()
						defer processedEventsMu.Unlock()

						processedEvents++

						if processedEvents == tc.wantProcessedEvents {
							defer close(done)
						}

						return tc.inventorySyncerResyncByNameErr
					},
				}

				clusterSvc := provisioningCluster.New(
					repo,
					nil,
					client,
					serverSvc,
					nil,
					map[domain.ResourceType]provisioning.InventorySyncer{domain.ResourceTypeImage: inventorySyncer},
					nil,
					nil,
				)

				// Run test
				err = clusterSvc.StartLifecycleEventsMonitor(cancableCtx)
				t.Cleanup(lifecycle.ClusterUpdateSignal.Reset)

				select {
				case <-done:
				case <-cancableCtx.Done():
				case <-t.Context().Done():
					t.Fatal("Test context canceled before test ended")

				case <-time.After(1000 * time.Millisecond):
					t.Error("Test timeout reached before test ended")
				}

				// Wait for the handler goroutines to exit, so all log entries are written.
				cancel()
				synctest.Wait()

				// Assert
				tc.assertErr(t, err)
				processedEventsMu.Lock()
				require.Equal(t, tc.wantProcessedEvents, processedEvents)
				processedEventsMu.Unlock()
				tc.assertLog(t, logBuf)
			})
		})
	}
}

func TestClusterService_StartLifecycleEventsMonitor_AddListener(t *testing.T) {
	tests := []struct {
		name                          string
		serverSvcGetAllWithFilterErrs map[string]error
		updateMessage                 lifecycle.ClusterUpdateMessage

		assertLog        log.MatcherFunc
		wantRunningNames []string
		wantStoppedNames []string
	}{
		{
			name: "success register cluster",
			updateMessage: lifecycle.ClusterUpdateMessage{
				Operation: lifecycle.ClusterUpdateOperationCreate,
				Name:      "new",
			},

			assertLog:        log.Noop,
			wantRunningNames: []string{"existing", "new"},
		},
		{
			name: "error - register cluster - startLifecycleEventHandler",
			updateMessage: lifecycle.ClusterUpdateMessage{
				Operation: lifecycle.ClusterUpdateOperationCreate,
				Name:      "new",
			},
			serverSvcGetAllWithFilterErrs: map[string]error{
				"new": boom.Error,
			},

			assertLog:        log.Contains("Failed to start lifecycle monitor"),
			wantRunningNames: []string{"existing"},
		},
		{
			name: "success delete cluster",
			updateMessage: lifecycle.ClusterUpdateMessage{
				Operation: lifecycle.ClusterUpdateOperationDelete,
				Name:      "existing",
			},

			assertLog:        log.Noop,
			wantStoppedNames: []string{"existing"},
		},
		{
			name: "success delete unknown cluster",
			updateMessage: lifecycle.ClusterUpdateMessage{
				Operation: lifecycle.ClusterUpdateOperationDelete,
				Name:      "unknown",
			},

			assertLog:        log.Noop,
			wantRunningNames: []string{"existing"},
		},
		{
			name: "success rename cluster",
			updateMessage: lifecycle.ClusterUpdateMessage{
				Operation: lifecycle.ClusterUpdateOperationRename,
				Name:      "renamed",
				OldName:   "existing",
			},

			assertLog:        log.Noop,
			wantRunningNames: []string{"renamed"},
			wantStoppedNames: []string{"existing"},
		},
		{
			name: "success rename cluster without running monitor",
			updateMessage: lifecycle.ClusterUpdateMessage{
				Operation: lifecycle.ClusterUpdateOperationRename,
				Name:      "renamed",
				OldName:   "unknown",
			},

			assertLog:        log.Noop,
			wantRunningNames: []string{"existing", "renamed"},
		},
		{
			name: "error - rename cluster - startLifecycleEventHandler",
			updateMessage: lifecycle.ClusterUpdateMessage{
				Operation: lifecycle.ClusterUpdateOperationRename,
				Name:      "renamed",
				OldName:   "existing",
			},
			serverSvcGetAllWithFilterErrs: map[string]error{
				"renamed": boom.Error,
			},

			assertLog:        log.Contains("Failed to start lifecycle monitor"),
			wantStoppedNames: []string{"existing"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// Setup
				cancableCtx, cancel := context.WithCancel(t.Context())
				defer cancel()

				logBuf := &log.SyncBuffer{}
				err := logger.InitLogger(logBuf, "", false, false, false)
				require.NoError(t, err)

				repo := &mock.ClusterRepoMock{
					GetAllFunc: func(ctx context.Context) (provisioning.Clusters, error) {
						return provisioning.Clusters{
							{
								Name: "existing",
							},
						}, nil
					},
				}

				serverSvc := &serviceMock.ServerServiceMock{
					GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
						return provisioning.Servers{
							{
								Name:    "server",
								Cluster: filter.Cluster,
							},
						}, tc.serverSvcGetAllWithFilterErrs[*filter.Cluster]
					},
				}

				// The context of each subscription tells, if the monitor of the cluster
				// is still running.
				subscriptions := map[string]context.Context{}
				subscriptionsMu := sync.Mutex{}

				client := &adapterMock.ClusterClientPortMock{
					SubscribeLifecycleEventsFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (chan domain.LifecycleEvent, chan error, error) {
						subscriptionsMu.Lock()
						defer subscriptionsMu.Unlock()

						subscriptions[endpoint.GetName()] = ctx

						return nil, nil, nil
					},
				}

				inventorySyncer := &serviceMock.InventorySyncerMock{
					ResyncByNameFunc: func(ctx context.Context, clusterName string, sourceDetails domain.LifecycleEvent) error {
						return nil
					},
				}

				oldClusterUpdateSignal := lifecycle.ClusterUpdateSignal
				lifecycle.ClusterUpdateSignal = signals.NewSync[lifecycle.ClusterUpdateMessage]()
				defer func() {
					lifecycle.ClusterUpdateSignal = oldClusterUpdateSignal
				}()

				clusterSvc := provisioningCluster.New(
					repo,
					nil,
					client,
					serverSvc,
					nil,
					map[domain.ResourceType]provisioning.InventorySyncer{"test": inventorySyncer},
					nil,
					nil,
				)

				// Run test
				err = clusterSvc.StartLifecycleEventsMonitor(cancableCtx)
				t.Cleanup(lifecycle.ClusterUpdateSignal.Reset)

				lifecycle.ClusterUpdateSignal.Emit(cancableCtx, tc.updateMessage)

				// The monitors subscribe in their own goroutine.
				synctest.Wait()

				// Assert
				require.NoError(t, err)
				tc.assertLog(t, logBuf)

				subscriptionsMu.Lock()
				require.ElementsMatch(t, append(slices.Clone(tc.wantRunningNames), tc.wantStoppedNames...), slices.Collect(maps.Keys(subscriptions)), "expect a subscription for each started monitor")

				for _, name := range tc.wantRunningNames {
					require.NoError(t, subscriptions[name].Err(), "expect monitor of cluster %q to be running", name)
				}

				for _, name := range tc.wantStoppedNames {
					require.Error(t, subscriptions[name].Err(), "expect monitor of cluster %q to be stopped", name)
				}

				subscriptionsMu.Unlock()

				// Stop the handlers, so the synctest bubble can end.
				cancel()
				synctest.Wait()

				subscriptionsMu.Lock()
				for _, name := range tc.wantRunningNames {
					require.Error(t, subscriptions[name].Err(), "expect monitor of cluster %q to be stopped with the monitor context", name)
				}

				subscriptionsMu.Unlock()
			})
		})
	}
}

func TestClusterService_UpdateCertificate(t *testing.T) {
	t.Parallel()

	certPEM, keyPEM, err := incustls.GenerateMemCert(true, false)
	require.NoError(t, err)

	tests := []struct {
		name                              string
		certificatePEM                    string
		keyPEM                            string
		serverSvcGetAllWithFilter         provisioning.Servers
		serverSvcGetAllWithFilterErr      error
		repoGetByName                     *provisioning.Cluster
		repoGetByNameErr                  error
		clientUpdateClusterCertificateErr error
		repoUpdateErr                     error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:           "success",
			certificatePEM: string(certPEM),
			keyPEM:         string(keyPEM),
			serverSvcGetAllWithFilter: provisioning.Servers{
				{
					ConnectionURL: "http://one/",
					Certificate:   new("cert"),
				},
			},
			repoGetByName: &provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
			},

			assertErr: require.NoError,
		},
		{
			name:           "error - invalid certificate pair",
			certificatePEM: "invalid", // invalid
			keyPEM:         "invalid", // invalid

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(t, err, "Failed to validate key pair:")
			},
		},
		{
			name:                         "error - serverSvc.GetAllWithFilter",
			certificatePEM:               string(certPEM),
			keyPEM:                       string(keyPEM),
			serverSvcGetAllWithFilterErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:                              "error - client.UpdateClusterCertificate",
			certificatePEM:                    string(certPEM),
			keyPEM:                            string(keyPEM),
			clientUpdateClusterCertificateErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:             "error - repo.GetByName",
			certificatePEM:   string(certPEM),
			keyPEM:           string(keyPEM),
			repoGetByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:           "error - repo.Update",
			certificatePEM: string(certPEM),
			keyPEM:         string(keyPEM),
			repoGetByName: &provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
			},

			repoUpdateErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
				UpdateFunc: func(ctx context.Context, in provisioning.Cluster) error {
					return tc.repoUpdateErr
				},
			}

			client := &adapterMock.ClusterClientPortMock{
				UpdateClusterCertificateFunc: func(ctx context.Context, endpoint provisioning.Endpoint, certificatePEM, keyPEM string) error {
					return tc.clientUpdateClusterCertificateErr
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return tc.serverSvcGetAllWithFilter, tc.serverSvcGetAllWithFilterErr
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, client, serverSvc, nil, nil, nil, nil)

			// Run test
			err := clusterSvc.UpdateCertificate(context.Background(), "cluster", tc.certificatePEM, tc.keyPEM)

			// Assert
			tc.assertErr(t, err)
		})
	}
}

func TestClusterService_GetClusterArtifactAll(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                                  string
		argClusterName                        string
		artifactsRepoGetClusterArtifactAll    provisioning.ClusterArtifacts
		artifactsRepoGetClusterArtifactAllErr error

		assertErr require.ErrorAssertionFunc
		count     int
	}{
		{
			name:           "success",
			argClusterName: "cluster",
			artifactsRepoGetClusterArtifactAll: provisioning.ClusterArtifacts{
				{
					ID:      1,
					Cluster: "cluster",
					Name:    "one",
				},
				{
					ID:      2,
					Cluster: "cluster",
					Name:    "two",
				},
			},

			assertErr: require.NoError,
			count:     2,
		},
		{
			name:           "error - clusterName empty",
			argClusterName: "", // empty

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
			},
			count: 0,
		},
		{
			name:                                  "error - artifactRepo.GetClusterArtifactAll",
			argClusterName:                        "cluster",
			artifactsRepoGetClusterArtifactAllErr: boom.Error,

			assertErr: boom.ErrorIs,
			count:     0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			artifactsRepo := &mock.ClusterArtifactRepoMock{
				GetClusterArtifactAllFunc: func(ctx context.Context, clusterName string) (provisioning.ClusterArtifacts, error) {
					return tc.artifactsRepoGetClusterArtifactAll, tc.artifactsRepoGetClusterArtifactAllErr
				},
			}

			clusterSvc := provisioningCluster.New(nil, artifactsRepo, nil, nil, nil, nil, nil, nil)

			// Run test
			artifacts, err := clusterSvc.GetClusterArtifactAll(context.Background(), tc.argClusterName)

			// Assert
			tc.assertErr(t, err)
			require.Len(t, artifacts, tc.count)
		})
	}
}

func TestClusterService_GetClusterArtifactAllNames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                                       string
		argClusterName                             string
		artifactsRepoGetClusterArtifactAllNames    []string
		artifactsRepoGetClusterArtifactAllNamesErr error

		assertErr require.ErrorAssertionFunc
		count     int
	}{
		{
			name:           "success",
			argClusterName: "cluster",
			artifactsRepoGetClusterArtifactAllNames: []string{
				"one", "two",
			},

			assertErr: require.NoError,
			count:     2,
		},
		{
			name:           "error - clusterName empty",
			argClusterName: "", // empty

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
			},
			count: 0,
		},
		{
			name:           "error - artifactRepo.GetClusterArtifactAllNames",
			argClusterName: "cluster",
			artifactsRepoGetClusterArtifactAllNamesErr: boom.Error,

			assertErr: boom.ErrorIs,
			count:     0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			artifactsRepo := &mock.ClusterArtifactRepoMock{
				GetClusterArtifactAllNamesFunc: func(ctx context.Context, clusterName string) ([]string, error) {
					return tc.artifactsRepoGetClusterArtifactAllNames, tc.artifactsRepoGetClusterArtifactAllNamesErr
				},
			}

			clusterSvc := provisioningCluster.New(nil, artifactsRepo, nil, nil, nil, nil, nil, nil)

			// Run test
			names, err := clusterSvc.GetClusterArtifactAllNames(context.Background(), tc.argClusterName)

			// Assert
			tc.assertErr(t, err)
			require.Len(t, names, tc.count)
		})
	}
}

func TestClusterService_GetClusterArtifactByName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                                     string
		argClusterName                           string
		argArtifactName                          string
		artifactsRepoGetClusterArtifactByName    *provisioning.ClusterArtifact
		artifactsRepoGetClusterArtifactByNameErr error

		assertErr require.ErrorAssertionFunc
		want      *provisioning.ClusterArtifact
	}{
		{
			name:            "success",
			argClusterName:  "cluster",
			argArtifactName: "one",
			artifactsRepoGetClusterArtifactByName: &provisioning.ClusterArtifact{
				ID:      1,
				Cluster: "cluster",
				Name:    "one",
			},

			assertErr: require.NoError,
			want: &provisioning.ClusterArtifact{
				ID:      1,
				Cluster: "cluster",
				Name:    "one",
			},
		},
		{
			name:            "error - clusterName empty",
			argClusterName:  "", // empty
			argArtifactName: "one",

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
			},
		},
		{
			name:            "error - artifactName empty",
			argClusterName:  "cluster",
			argArtifactName: "", // empty

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
			},
		},
		{
			name:                                     "error - artifactsRepo.GetClusterArtifactByName",
			argClusterName:                           "cluster",
			argArtifactName:                          "one",
			artifactsRepoGetClusterArtifactByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			artifactsRepo := &mock.ClusterArtifactRepoMock{
				GetClusterArtifactByNameFunc: func(ctx context.Context, clusterName, artifactName string) (*provisioning.ClusterArtifact, error) {
					return tc.artifactsRepoGetClusterArtifactByName, tc.artifactsRepoGetClusterArtifactByNameErr
				},
			}

			clusterSvc := provisioningCluster.New(nil, artifactsRepo, nil, nil, nil, nil, nil, nil)

			// Run test
			got, err := clusterSvc.GetClusterArtifactByName(context.Background(), tc.argClusterName, tc.argArtifactName)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestClusterService_GetClusterArtifactFileByName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                                     string
		argClusterName                           string
		argArtifactName                          string
		argFilename                              string
		artifactsRepoGetClusterArtifactByName    *provisioning.ClusterArtifact
		artifactsRepoGetClusterArtifactByNameErr error

		assertErr require.ErrorAssertionFunc
		want      *provisioning.ClusterArtifactFile
	}{
		{
			name:            "success",
			argClusterName:  "cluster",
			argArtifactName: "one",
			argFilename:     "somefile.txt",
			artifactsRepoGetClusterArtifactByName: &provisioning.ClusterArtifact{
				ID:      1,
				Cluster: "cluster",
				Name:    "one",
				Files: provisioning.ClusterArtifactFiles{
					{
						Name:     "somefile.txt",
						MimeType: "text/plain",
						Size:     10,
					},
				},
			},

			assertErr: require.NoError,
			want: &provisioning.ClusterArtifactFile{
				Name:     "somefile.txt",
				MimeType: "text/plain",
				Size:     10,
			},
		},
		{
			name:            "error - filename empty",
			argClusterName:  "cluster",
			argArtifactName: "one",
			argFilename:     "", // empty

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
			},
		},
		{
			name:                                     "error - artifactRepo.GetClusterArtifactByName",
			argClusterName:                           "cluster",
			argArtifactName:                          "one",
			argFilename:                              "somefile.txt",
			artifactsRepoGetClusterArtifactByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:            "error - file not found",
			argClusterName:  "cluster",
			argArtifactName: "one",
			argFilename:     "somefile.txt",
			artifactsRepoGetClusterArtifactByName: &provisioning.ClusterArtifact{
				ID:      1,
				Cluster: "cluster",
				Name:    "one",
				Files: provisioning.ClusterArtifactFiles{
					{
						Name:     "otherfile.txt", // filename does not match
						MimeType: "text/plain",
						Size:     10,
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrNotFound, a...)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			artifactsRepo := &mock.ClusterArtifactRepoMock{
				GetClusterArtifactByNameFunc: func(ctx context.Context, clusterName, artifactName string) (*provisioning.ClusterArtifact, error) {
					return tc.artifactsRepoGetClusterArtifactByName, tc.artifactsRepoGetClusterArtifactByNameErr
				},
			}

			clusterSvc := provisioningCluster.New(nil, artifactsRepo, nil, nil, nil, nil, nil, nil)

			// Run test
			got, err := clusterSvc.GetClusterArtifactFileByName(context.Background(), tc.argClusterName, tc.argArtifactName, tc.argFilename)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestClusterService_GetClusterArtifactArchiveByName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                                             string
		argClusterName                                   string
		argArtifactName                                  string
		argFilename                                      string
		artifactsRepoGetClusterArtifactArchiveByNameRC   io.ReadCloser
		artifactsRepoGetClusterArtifactArchiveByNameSize int
		artifactsRepoGetClusterArtifactArchiveByNameErr  error

		assertErr require.ErrorAssertionFunc
		assert    func(t *testing.T, rc io.ReadCloser, size int)
	}{
		{
			name:            "success",
			argClusterName:  "cluster",
			argArtifactName: "one",
			argFilename:     "somefile.txt",
			artifactsRepoGetClusterArtifactArchiveByNameRC:   io.NopCloser(bytes.NewBufferString(`foobar`)),
			artifactsRepoGetClusterArtifactArchiveByNameSize: 6,

			assertErr: require.NoError,
			assert: func(t *testing.T, rc io.ReadCloser, size int) {
				t.Helper()

				body, err := io.ReadAll(rc)
				require.NoError(t, err)
				require.Equal(t, []byte(`foobar`), body)
				require.Equal(t, 6, size)
			},
		},
		{
			name: "error - artifactsRepo.GetClusterArtifactArchiveByNameFunc",
			artifactsRepoGetClusterArtifactArchiveByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
			assert: func(t *testing.T, rc io.ReadCloser, size int) {
				t.Helper()

				require.Nil(t, rc)
				require.Zero(t, size)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			artifactsRepo := &mock.ClusterArtifactRepoMock{
				GetClusterArtifactArchiveByNameFunc: func(ctx context.Context, clusterName, artifactName string, archiveType provisioning.ClusterArtifactArchiveType) (io.ReadCloser, int, error) {
					return tc.artifactsRepoGetClusterArtifactArchiveByNameRC, tc.artifactsRepoGetClusterArtifactArchiveByNameSize, tc.artifactsRepoGetClusterArtifactArchiveByNameErr
				},
			}

			clusterSvc := provisioningCluster.New(nil, artifactsRepo, nil, nil, nil, nil, nil, nil)

			zipArchiveType, ok := provisioning.ClusterArtifactArchiveTypes[provisioning.ClusterArtifactArchiveTypeExtZip]
			require.True(t, ok)

			// Run test
			rc, size, err := clusterSvc.GetClusterArtifactArchiveByName(context.Background(), tc.argClusterName, tc.argArtifactName, zipArchiveType)

			// Assert
			tc.assertErr(t, err)
			tc.assert(t, rc, size)
		})
	}
}

func requireNoCallSignalHandler(t *testing.T, called *bool) func(ctx context.Context, cum lifecycle.ClusterUpdateMessage) {
	t.Helper()

	*called = true

	return func(ctx context.Context, cum lifecycle.ClusterUpdateMessage) {
		// No call was expected. If we get called anyway, reset called.
		*called = false
	}
}

func requireCallSignalHandler(t *testing.T, called *bool) func(ctx context.Context, cum lifecycle.ClusterUpdateMessage) {
	t.Helper()

	return func(ctx context.Context, cum lifecycle.ClusterUpdateMessage) {
		*called = true
	}
}

func TestClusterService_Create_CancelWhileWaitingForCertificate(t *testing.T) {
	// Setup
	config.InitTest(t, &envMock.EnvironmentMock{
		HasIncusOSStateDirFunc: func() bool { return false },
	}, nil)

	err := config.UpdateSecurity(t.Context(), system.SecurityPut{})
	require.NoError(t, err)

	t.Cleanup(func() {
		config.InitTest(t, &envMock.EnvironmentMock{}, nil)
	})

	oldClusterUpdateSignal := lifecycle.ClusterUpdateSignal
	lifecycle.ClusterUpdateSignal = signals.NewSync[lifecycle.ClusterUpdateMessage]()
	t.Cleanup(func() {
		lifecycle.ClusterUpdateSignal = oldClusterUpdateSignal
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var joinClusterCalled bool

	repo := &mock.ClusterRepoMock{
		ExistsByNameFunc: func(ctx context.Context, name string) (bool, error) { return false, nil },
		CreateFunc:       func(ctx context.Context, in provisioning.Cluster) (int64, error) { return 0, nil },
		UpdateFunc:       func(ctx context.Context, cluster provisioning.Cluster) error { return nil },
		DeleteByNameFunc: func(ctx context.Context, name string) error { return nil },
	}

	client := &adapterMock.ClusterClientPortMock{
		PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error { return nil },
		UpdateOSServiceFunc: func(ctx context.Context, server provisioning.Server, name string, config any) error {
			return nil
		},
		SetServerConfigFunc: func(ctx context.Context, endpoint provisioning.Endpoint, config map[string]string) error {
			return nil
		},
		EnableClusterFunc: func(ctx context.Context, server provisioning.Server) (string, error) {
			return "certificate", nil
		},
		GetClusterNodeNamesFunc: func(ctx context.Context, endpoint provisioning.Endpoint) ([]string, error) {
			return []string{"one"}, nil
		},
		GetClusterJoinTokenFunc: func(ctx context.Context, endpoint provisioning.Endpoint, memberName string) (string, error) {
			// Cancel right before the wait for the certificate starts.
			cancel()

			return "token", nil
		},
		JoinClusterFunc: func(ctx context.Context, server provisioning.Server, joinToken string, serverAddressOfClusterRole string, endpoint provisioning.Endpoint, config []api.ClusterMemberConfigKey) error {
			joinClusterCalled = true

			return nil
		},
		GetOSDataFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (api.OSData, error) {
			return defaultTestOSData, nil
		},
		GetNodeSpecificConfigKeysFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (map[string]map[string]bool, error) {
			return nil, nil
		},
		GetRemoteCertificateFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (*x509.Certificate, error) {
			return &x509.Certificate{}, nil
		},
		IncusClientFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (incusclient.InstanceServer, error) {
			return &adapterMock.InstanceServerMock{
				GetCertificateFingerprintsFunc: func() ([]string, error) { return nil, nil },
			}, nil
		},
	}

	servers := []*provisioning.Server{
		readyServerForClustering(1, "server1"),
		readyServerForClustering(2, "server2"),
	}

	for _, server := range servers {
		server.Type = api.ServerTypeIncus
		server.OSData = defaultTestOSData
	}

	serverSvc := &serviceMock.ServerServiceMock{
		GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
			return servers[slices.IndexFunc(servers, func(s *provisioning.Server) bool { return s.Name == name })], nil
		},
		UpdateFunc: func(ctx context.Context, server provisioning.Server, force bool, updateSystem bool, bmcConnectionTest bool) error {
			return nil
		},
		UpdateSystemUpdateFunc: func(ctx context.Context, name string, updateConfig provisioning.ServerSystemUpdate) error {
			return nil
		},
		PollServerFunc: func(ctx context.Context, server provisioning.Server, updateServerConfiguration bool) error {
			return nil
		},
		GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
			return nil, nil
		},
	}

	provisioner := &adapterMock.ClusterProvisioningPortMock{
		InitFunc: func(ctx context.Context, clusterName string, provisioningConfig provisioning.ClusterProvisioningConfig) (string, func() error, error) {
			return "", func() error { return nil }, nil
		},
		ApplyFunc: func(ctx context.Context, cluster provisioning.Cluster) error { return nil },
		SeedCertificateFunc: func(ctx context.Context, clusterName string, certificate string) error {
			return nil
		},
	}

	clusterSvc := provisioningCluster.New(
		repo,
		&mock.ClusterArtifactRepoMock{},
		client,
		serverSvc,
		nil,
		nil,
		provisioner,
		nil,
		provisioningCluster.WithCreateRetryTimeout(0),
		provisioningCluster.WithCreateClusterConnectionTestTimeout(0),
		provisioningCluster.WithCreateClusterCertificateNotBeforeDelay(time.Hour),
		provisioningCluster.WithMeshTunnelInterfaceDetectionTimeout(0),
		provisioningCluster.WithMeshTunnelInterfaceDetectionRetryDelay(0),
	)

	// Run test
	_, err = clusterSvc.Create(ctx, provisioning.Cluster{
		Name:        "one",
		ServerNames: []string{"server1", "server2"},
		ServerType:  api.ServerTypeIncus,
	})

	// Assert
	require.ErrorIs(t, err, context.Canceled, "expect the wait for the certificate to stop on context cancellation")
	require.False(t, joinClusterCalled, "expect no server to join after cancellation")
}

func TestClusterService_RemoveServer_CancelAfterFactoryReset(t *testing.T) {
	t.Parallel()

	// Setup
	ctx, cancel := context.WithCancel(logger.ContextWithTestLogger(t, &log.SyncBuffer{}, false, true))
	defer cancel()

	var deleteClusterMemberCalls int

	serverSvc := &serviceMock.ServerServiceMock{
		GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
			return provisioning.Servers{
				{
					Name:   "serverOne",
					Status: api.ServerStatusReady,
					VersionData: api.ServerVersionData{
						InMaintenance: new(api.InMaintenanceEvacuated),
					},
				},
				{Name: "serverTwo"},
			}, nil
		},
		UpdateFunc: func(ctx context.Context, server provisioning.Server, force, updateSystem, bmcConnectionTest bool) error {
			return nil
		},
		FactoryResetByNameFunc: func(ctx context.Context, name string, tokenID *uuid.UUID, tokenSeedName *string, force bool) error {
			// Cancel right after the factory reset started.
			cancel()

			return nil
		},
	}

	var incusClient *adapterMock.InstanceServerMock
	incusClient = &adapterMock.InstanceServerMock{
		HasExtensionFunc: func(extension string) bool { return true },
		GetClusterMemberFunc: func(name string) (*incusapi.ClusterMember, string, error) {
			return &incusapi.ClusterMember{}, "", nil
		},
		UpdateClusterMemberFunc: func(name string, member incusapi.ClusterMemberPut, ETag string) error {
			return nil
		},
		UseTargetFunc: func(name string) incusclient.InstanceServer { return incusClient },
		GetServerFunc: func() (*incusapi.Server, string, error) {
			return &incusapi.Server{}, "", nil
		},
		UpdateServerFunc: func(server incusapi.ServerPut, ETag string) error { return nil },
		DeleteStoragePoolVolumeFunc: func(pool, volType, name string) error {
			return nil
		},
		DeleteClusterMemberFunc: func(name string, force bool) error {
			deleteClusterMemberCalls++
			// Fail the first call, so the retry loop checks the context.
			if deleteClusterMemberCalls == 1 {
				return boom.Error
			}

			return nil
		},
	}

	client := &adapterMock.ClusterClientPortMock{
		IncusClientFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (provisioning.InstanceServer, error) {
			return incusClient, nil
		},
		PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error { return nil },
	}

	inventorySvc := &inventoryServiceMock.InventoryAggregateServiceMock{
		GetAllWithFilterFunc: func(ctx context.Context, filter inventory.InventoryAggregateFilter) (inventory.InventoryAggregates, error) {
			return inventory.InventoryAggregates{}, nil
		},
	}

	clusterSvc := provisioningCluster.New(
		&mock.ClusterRepoMock{},
		nil,
		client,
		serverSvc,
		nil,
		nil,
		nil,
		inventorySvc,
		provisioningCluster.WithRemoveServerFactoryResetWaitDelay(time.Millisecond),
		provisioningCluster.WithRemoveServerDeleteClusterMemberRetryDelay(10*time.Millisecond),
	)

	// Run test
	err := clusterSvc.RemoveServer(ctx, "one", []string{"serverOne"}, false)

	// Assert
	require.NoError(t, err, "expect the removal to finish after the factory reset started")
	require.Equal(t, 2, deleteClusterMemberCalls, "expect the deletion to be retried despite the cancellation")
}

func TestClusterService_UpdateLVMConfig(t *testing.T) {
	t.Parallel()

	newServer := func(name string) provisioning.Server {
		return provisioning.Server{
			Name:         name,
			Cluster:      new("one"),
			Status:       api.ServerStatusReady,
			StatusDetail: api.ServerStatusDetailNone,
			VersionData: api.ServerVersionData{
				InMaintenance: new(api.NotInMaintenance),
			},
		}
	}

	clusterServers := provisioning.Servers{newServer("one"), newServer("two")}
	threeClusterServers := provisioning.Servers{newServer("one"), newServer("two"), newServer("three")}

	errUpdate := errors.New("update failed")

	lvmConfigWithSkipDiscards := func(systemID int) incusosapi.ServiceLVM {
		return incusosapi.ServiceLVM{
			Config: incusosapi.ServiceLVMConfig{
				Enabled:         true,
				SystemID:        systemID,
				IOTimeout:       5,
				WatchdogTimeout: 30,
				SkipDiscards:    true,
			},
		}
	}

	lvmConfigWithDiscards := func(systemID int) incusosapi.ServiceLVM {
		lvmConfig := lvmConfigWithSkipDiscards(systemID)
		lvmConfig.Config.SkipDiscards = false
		return lvmConfig
	}

	withIOTimeout := func(lvmConfig incusosapi.ServiceLVM, ioTimeout int) incusosapi.ServiceLVM {
		lvmConfig.Config.IOTimeout = ioTimeout
		return lvmConfig
	}

	// GetByName changes the cluster. Each test case needs its own.
	readyCluster := func() *provisioning.Cluster {
		return &provisioning.Cluster{
			Name:   "one",
			Status: api.ClusterStatusReady,
		}
	}

	tests := []struct {
		name                      string
		lvmConfigArg              provisioning.ClusterBulkUpdateLVMConfig
		repoGetByName             *provisioning.Cluster
		repoGetByNameErr          error
		serverSvcGetAllWithFilter []queue.Item[provisioning.Servers]
		clientGetOSServiceLVM     []queue.Item[incusosapi.ServiceLVM]
		clientUpdateOSService     []queue.Item[incusosapi.ServiceLVM] // Value is the expected service config.

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name:          "success",
			lvmConfigArg:  provisioning.ClusterBulkUpdateLVMConfig{SkipDiscards: new(true)},
			repoGetByName: readyCluster(),
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{Value: clusterServers},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// Current config of server one.
				{Value: lvmConfigWithDiscards(1)},
				// Current config of server two, already up to date.
				{Value: lvmConfigWithSkipDiscards(2)},
				// Applied config of server one.
				{Value: lvmConfigWithSkipDiscards(1)},
			},
			clientUpdateOSService: []queue.Item[incusosapi.ServiceLVM]{
				{Value: lvmConfigWithSkipDiscards(1)},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name:          "success - disable skip_discards",
			lvmConfigArg:  provisioning.ClusterBulkUpdateLVMConfig{SkipDiscards: new(false)},
			repoGetByName: readyCluster(),
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{Value: clusterServers},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// Current config of server one and two.
				{Value: lvmConfigWithSkipDiscards(1)},
				{Value: lvmConfigWithSkipDiscards(2)},
				// Applied config of server one and two.
				{Value: lvmConfigWithDiscards(1)},
				{Value: lvmConfigWithDiscards(2)},
			},
			clientUpdateOSService: []queue.Item[incusosapi.ServiceLVM]{
				{Value: lvmConfigWithDiscards(1)},
				{Value: lvmConfigWithDiscards(2)},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name:          "success - all servers up to date",
			lvmConfigArg:  provisioning.ClusterBulkUpdateLVMConfig{SkipDiscards: new(true)},
			repoGetByName: readyCluster(),
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{Value: clusterServers},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: lvmConfigWithSkipDiscards(1)},
				{Value: lvmConfigWithSkipDiscards(2)},
			},
			clientUpdateOSService: []queue.Item[incusosapi.ServiceLVM]{},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name:         "error - skip_discards missing",
			lvmConfigArg: provisioning.ClusterBulkUpdateLVMConfig{},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(tt, err, `Missing "skip_discards"`, a...)
			},
			assertLog: log.Empty,
		},
		{
			name:             "error - GetByName",
			lvmConfigArg:     provisioning.ClusterBulkUpdateLVMConfig{SkipDiscards: new(true)},
			repoGetByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:          "error - client.GetOSServiceLVM",
			lvmConfigArg:  provisioning.ClusterBulkUpdateLVMConfig{SkipDiscards: new(true)},
			repoGetByName: readyCluster(),
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{Value: clusterServers},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Err: boom.Error},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:          "error - lvm service not enabled",
			lvmConfigArg:  provisioning.ClusterBulkUpdateLVMConfig{SkipDiscards: new(true)},
			repoGetByName: readyCluster(),
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{Value: clusterServers},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: lvmConfigWithDiscards(1)},
				{Value: incusosapi.ServiceLVM{}},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
				require.ErrorContains(tt, err, `Service lvm is not enabled on server "two"`, a...)
			},
			assertLog: log.Empty,
		},
		{
			name:          "error - client.UpdateOSService - revert client.UpdateOSService",
			lvmConfigArg:  provisioning.ClusterBulkUpdateLVMConfig{SkipDiscards: new(true)},
			repoGetByName: readyCluster(),
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{Value: clusterServers},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// Current config of server one and two.
				{Value: lvmConfigWithDiscards(1)},
				{Value: lvmConfigWithDiscards(2)},
				// Applied config of server one.
				{Value: lvmConfigWithSkipDiscards(1)},
				// Revert of server one reads the config again.
				{Value: lvmConfigWithSkipDiscards(1)},
			},
			clientUpdateOSService: []queue.Item[incusosapi.ServiceLVM]{
				// Update of server one successful.
				{Value: lvmConfigWithSkipDiscards(1)},
				// Update of server two error.
				{Value: lvmConfigWithSkipDiscards(2), Err: errUpdate},
				// Revert of server one error.
				{Value: lvmConfigWithDiscards(1), Err: boom.Error},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, errUpdate, a...)
				require.ErrorContains(tt, err, `Failed to update lvm service config on server "two"`, a...)
				require.ErrorIs(tt, err, boom.Error, "the revert error is returned")
				require.ErrorContains(tt, err, `Failed to revert lvm service config on server "one"`, a...)
				errassert.DomainError(domain.ErrTerminal, "")(tt, err, a...)
				errassert.HintIs(`Check skip_discards on all members of cluster "one" and run the cluster bulk action update_lvm_config again.`)(tt, err, a...)
			},
			assertLog: log.Match("Failed to revert previously updated lvm service config.*" + boom.Error.Error()),
		},
		{
			name:          "error - client.UpdateOSService - revert client.GetOSServiceLVM",
			lvmConfigArg:  provisioning.ClusterBulkUpdateLVMConfig{SkipDiscards: new(true)},
			repoGetByName: readyCluster(),
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{Value: clusterServers},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// Current config of server one and two.
				{Value: lvmConfigWithDiscards(1)},
				{Value: lvmConfigWithDiscards(2)},
				// Applied config of server one.
				{Value: lvmConfigWithSkipDiscards(1)},
				// Revert of server one fails to read the config again.
				{Err: boom.Error},
			},
			clientUpdateOSService: []queue.Item[incusosapi.ServiceLVM]{
				// Update of server one successful.
				{Value: lvmConfigWithSkipDiscards(1)},
				// Update of server two error.
				{Value: lvmConfigWithSkipDiscards(2), Err: errUpdate},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, errUpdate, a...)
				require.ErrorIs(tt, err, boom.Error, "the revert error is returned")
				require.ErrorContains(tt, err, `Failed to revert lvm service config on server "one" (): Failed to get lvm service config`, a...)
				errassert.DomainError(domain.ErrTerminal, "")(tt, err, a...)
				errassert.HintIs(`Check skip_discards on all members of cluster "one" and run the cluster bulk action update_lvm_config again.`)(tt, err, a...)
			},
			assertLog: log.Match("Failed to revert previously updated lvm service config.*" + boom.Error.Error()),
		},
		{
			name:          "error - client.UpdateOSService on third server - revert all updated servers",
			lvmConfigArg:  provisioning.ClusterBulkUpdateLVMConfig{SkipDiscards: new(true)},
			repoGetByName: readyCluster(),
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{Value: threeClusterServers},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				// Current config of server one, two and three.
				{Value: lvmConfigWithDiscards(1)},
				{Value: lvmConfigWithDiscards(2)},
				{Value: lvmConfigWithDiscards(3)},
				// Applied config of server one and two.
				{Value: lvmConfigWithSkipDiscards(1)},
				{Value: lvmConfigWithSkipDiscards(2)},
				// Revert in reverse order reads the config again.
				{Value: lvmConfigWithSkipDiscards(2)},
				// io_timeout of server one changed after the update.
				{Value: withIOTimeout(lvmConfigWithSkipDiscards(1), 7)},
			},
			clientUpdateOSService: []queue.Item[incusosapi.ServiceLVM]{
				// Update of server one and two successful.
				{Value: lvmConfigWithSkipDiscards(1)},
				{Value: lvmConfigWithSkipDiscards(2)},
				// Update of server three error.
				{Value: lvmConfigWithSkipDiscards(3), Err: errUpdate},
				// Revert in reverse order, each server gets its own system_id.
				{Value: lvmConfigWithDiscards(2)},
				// Revert only changes skip_discards and keeps the changed io_timeout.
				{Value: withIOTimeout(lvmConfigWithDiscards(1), 7)},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, errUpdate, a...)
				require.ErrorContains(tt, err, `Failed to update lvm service config on server "three"`, a...)
				require.NotErrorIs(tt, err, domain.ErrTerminal, "all reverts are successful")
			},
			assertLog: log.Empty,
		},
		{
			name:          "error - read back client.GetOSServiceLVM",
			lvmConfigArg:  provisioning.ClusterBulkUpdateLVMConfig{SkipDiscards: new(true)},
			repoGetByName: readyCluster(),
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{Value: clusterServers},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: lvmConfigWithDiscards(1)},
				{Value: lvmConfigWithSkipDiscards(2)},
				{Err: boom.Error},
				// Revert of server one reads the config again.
				{Value: lvmConfigWithSkipDiscards(1)},
			},
			clientUpdateOSService: []queue.Item[incusosapi.ServiceLVM]{
				{Value: lvmConfigWithSkipDiscards(1)},
				// Revert of server one.
				{Value: lvmConfigWithDiscards(1)},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:          "error - skip_discards not supported by IncusOS",
			lvmConfigArg:  provisioning.ClusterBulkUpdateLVMConfig{SkipDiscards: new(true)},
			repoGetByName: readyCluster(),
			serverSvcGetAllWithFilter: []queue.Item[provisioning.Servers]{
				// GetByName
				{},
				// serverSvc.GetAllWithFilter
				{Value: clusterServers},
			},
			clientGetOSServiceLVM: []queue.Item[incusosapi.ServiceLVM]{
				{Value: lvmConfigWithDiscards(1)},
				{Value: lvmConfigWithSkipDiscards(2)},
				// Old IncusOS drops the unknown setting.
				{Value: lvmConfigWithDiscards(1)},
				// Revert of server one reads the config again.
				{Value: lvmConfigWithDiscards(1)},
			},
			clientUpdateOSService: []queue.Item[incusosapi.ServiceLVM]{
				{Value: lvmConfigWithSkipDiscards(1)},
				// Revert of server one.
				{Value: lvmConfigWithDiscards(1)},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
				require.ErrorContains(tt, err, `Server "one" () did not apply "skip_discards"`, a...)
			},
			assertLog: log.Empty,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, false)

			repo := &mock.ClusterRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
			}

			client := &adapterMock.ClusterClientPortMock{
				GetOSServiceLVMFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceLVM, error) {
					return queue.Pop(t, &tc.clientGetOSServiceLVM)
				},
				UpdateOSServiceFunc: func(ctx context.Context, server provisioning.Server, name string, config any) error {
					wantConfig, err := queue.Pop(t, &tc.clientUpdateOSService)
					require.Equal(t, "lvm", name, "only the lvm service is updated")
					require.Equal(t, wantConfig, config, "all other lvm settings are kept")
					return err
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
					return nil
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return queue.Pop(t, &tc.serverSvcGetAllWithFilter)
				},
			}

			clusterSvc := provisioningCluster.New(repo, nil, client, serverSvc, nil, nil, nil, nil)

			// Run test
			err := clusterSvc.UpdateLVMConfig(ctx, "one", tc.lvmConfigArg)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
			require.Empty(t, tc.serverSvcGetAllWithFilter, "all servers are fetched")
			require.Empty(t, tc.clientGetOSServiceLVM, "all lvm service configs are fetched")
			require.Empty(t, tc.clientUpdateOSService, "all lvm service updates are applied")
		})
	}
}

func TestClusterService_UpdateLVMConfig_revertAfterClientCancel(t *testing.T) {
	t.Parallel()

	// Setup
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	servers := provisioning.Servers{
		{Name: "one", Cluster: new("one"), Status: api.ServerStatusReady, StatusDetail: api.ServerStatusDetailNone, VersionData: api.ServerVersionData{InMaintenance: new(api.NotInMaintenance)}},
		{Name: "two", Cluster: new("one"), Status: api.ServerStatusReady, StatusDetail: api.ServerStatusDetailNone, VersionData: api.ServerVersionData{InMaintenance: new(api.NotInMaintenance)}},
	}

	enabledLVM := incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true}}
	skipDiscardsLVM := incusosapi.ServiceLVM{Config: incusosapi.ServiceLVMConfig{Enabled: true, SkipDiscards: true}}

	getOSServiceLVM := []queue.Item[incusosapi.ServiceLVM]{
		// Current config of server one and two.
		{Value: enabledLVM},
		{Value: enabledLVM},
		// Applied config of server one.
		{Value: skipDiscardsLVM},
		// Revert of server one reads the config again.
		{Value: skipDiscardsLVM},
	}

	// Each call checks its context. The client goes away during the update of server two.
	updateOSService := []func(ctx context.Context) error{
		func(ctx context.Context) error {
			require.NoError(t, ctx.Err(), "update of server one runs with an active context")
			return nil
		},
		func(ctx context.Context) error {
			cancel()
			return ctx.Err()
		},
		func(ctx context.Context) error {
			require.NoError(t, ctx.Err(), "revert of server one runs after the client went away")
			return nil
		},
	}

	repo := &mock.ClusterRepoMock{
		GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
			return &provisioning.Cluster{Name: "one", Status: api.ClusterStatusReady}, nil
		},
	}

	client := &adapterMock.ClusterClientPortMock{
		GetOSServiceLVMFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.ServiceLVM, error) {
			return queue.Pop(t, &getOSServiceLVM)
		},
		UpdateOSServiceFunc: func(ctx context.Context, server provisioning.Server, name string, config any) error {
			require.NotEmpty(t, updateOSService, "no unexpected update")
			call := updateOSService[0]
			updateOSService = updateOSService[1:]
			return call(ctx)
		},
	}

	serverSvc := &serviceMock.ServerServiceMock{
		PollServersFunc: func(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
			return nil
		},
		GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
			return servers, nil
		},
	}

	clusterSvc := provisioningCluster.New(repo, nil, client, serverSvc, nil, nil, nil, nil)

	// Run test
	err := clusterSvc.UpdateLVMConfig(ctx, "one", provisioning.ClusterBulkUpdateLVMConfig{SkipDiscards: new(true)})

	// Assert
	require.ErrorIs(t, err, context.Canceled, "the update of server two fails")
	require.NotErrorIs(t, err, domain.ErrTerminal, "the revert of server one is successful")
	require.Empty(t, getOSServiceLVM, "all lvm service configs are fetched")
	require.Empty(t, updateOSService, "the revert of server one runs")
}

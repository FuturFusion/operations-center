package cluster

import (
	"context"
	"crypto/x509"
	"fmt"
	"slices"
	"testing"
	"time"

	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	incusapi "github.com/lxc/incus/v7/shared/api"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	adapterMock "github.com/FuturFusion/operations-center/internal/provisioning/adapter/mock"
	serviceMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/util/ptr"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/queue"
	"github.com/FuturFusion/operations-center/internal/warning"
	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_determineManagementAddress(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		serverArg provisioning.Server

		want string
	}{
		{
			name: "from management role",
			serverArg: provisioning.Server{
				ConnectionURL: "https://10.10.10.10:8443",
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

			want: "192.168.0.100:8443",
		},
		{
			name: "without management role",
			serverArg: provisioning.Server{
				ConnectionURL: "https://10.10.10.10:8443",
				OSData: api.OSData{
					Network: incusosapi.SystemNetwork{
						State: incusosapi.SystemNetworkState{
							Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
								"eth0": {
									Addresses: []string{
										"192.168.0.100",
									},
									Roles: []string{}, // management role missing
								},
							},
						},
					},
				},
			},

			want: ":8443",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := determineManagementRoleAddress(tc.serverArg)

			require.Equal(t, tc.want, got)
		})
	}
}

func Test_determineClusterAddress(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		serverArg provisioning.Server

		assertErr require.ErrorAssertionFunc
		want      string
	}{
		{
			name: "from cluster role",
			serverArg: provisioning.Server{
				OSData: api.OSData{
					Network: incusosapi.SystemNetwork{
						State: incusosapi.SystemNetworkState{
							Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
								"eth0": {
									Addresses: []string{
										"192.168.0.100",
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

			assertErr: require.NoError,
			want:      "192.168.0.100:8443",
		},
		{
			name: "from management role fallback",
			serverArg: provisioning.Server{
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

			assertErr: require.NoError,
			want:      "192.168.0.100:8443",
		},
		{
			name: "without cluster and management role",
			serverArg: provisioning.Server{
				OSData: api.OSData{
					Network: incusosapi.SystemNetwork{
						State: incusosapi.SystemNetworkState{
							Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
								"eth0": {
									Addresses: []string{
										"192.168.0.100",
									},
									Roles: []string{}, // management role missing
								},
							},
						},
					},
				},
			},

			assertErr: require.Error,
			want:      "",
		},
		{
			name: "cluster role set on interface without ip",
			serverArg: provisioning.Server{
				OSData: api.OSData{
					Network: incusosapi.SystemNetwork{
						State: incusosapi.SystemNetworkState{
							Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
								"eth0": {
									Addresses: []string{}, // ip address missing
									Roles: []string{
										"cluster",
									},
								},
							},
						},
					},
				},
			},

			assertErr: require.Error,
			want:      "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := determineClusterRoleAddress(tc.serverArg)

			tc.assertErr(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func Test_memberDependentAddress(t *testing.T) {
	t.Parallel()

	serverWithInterfaces := func(name string, interfaces map[string]incusosapi.SystemNetworkInterfaceState) provisioning.Server {
		return provisioning.Server{
			Name: name,
			OSData: api.OSData{
				Network: incusosapi.SystemNetwork{
					State: incusosapi.SystemNetworkState{
						Interfaces: interfaces,
					},
				},
			},
		}
	}

	referenceServer := serverWithInterfaces("one", map[string]incusosapi.SystemNetworkInterfaceState{
		"eth0": {
			Addresses: []string{"10.0.0.1", "fd00::1"},
			Roles:     []string{"cluster"},
		},
		"eth1": {
			Addresses: []string{"10.1.0.1"},
			Roles:     []string{"storage"},
		},
	})

	targetServer := serverWithInterfaces("two", map[string]incusosapi.SystemNetworkInterfaceState{
		"eth0": {
			Addresses: []string{"10.0.0.2", "fd00::2"},
			Roles:     []string{"cluster"},
		},
		"eth1": {
			Addresses: []string{"10.1.0.2"},
			Roles:     []string{"storage"},
		},
	})

	tests := []struct {
		name                string
		referenceServerArg  provisioning.Server
		referenceAddressArg string
		targetServerArg     provisioning.Server

		want      string
		assertErr require.ErrorAssertionFunc
	}{
		{
			name:                "empty address is not member dependent",
			referenceServerArg:  referenceServer,
			referenceAddressArg: "",
			targetServerArg:     targetServer,

			want:      "",
			assertErr: require.NoError,
		},
		{
			name:                "IPv4 wildcard address is not member dependent",
			referenceServerArg:  referenceServer,
			referenceAddressArg: "0.0.0.0",
			targetServerArg:     targetServer,

			want:      "0.0.0.0",
			assertErr: require.NoError,
		},
		{
			name:                "IPv6 wildcard address is not member dependent",
			referenceServerArg:  referenceServer,
			referenceAddressArg: "::",
			targetServerArg:     targetServer,

			want:      "::",
			assertErr: require.NoError,
		},
		{
			name:                "hostname is not member dependent",
			referenceServerArg:  referenceServer,
			referenceAddressArg: "linstor.local",
			targetServerArg:     targetServer,

			want:      "linstor.local",
			assertErr: require.NoError,
		},
		{
			name:                "IPv4 address of the cluster role",
			referenceServerArg:  referenceServer,
			referenceAddressArg: "10.0.0.1",
			targetServerArg:     targetServer,

			want:      "10.0.0.2",
			assertErr: require.NoError,
		},
		{
			name:                "IPv6 address of the cluster role",
			referenceServerArg:  referenceServer,
			referenceAddressArg: "fd00::1",
			targetServerArg:     targetServer,

			want:      "fd00::2",
			assertErr: require.NoError,
		},
		{
			name:                "address of the storage role",
			referenceServerArg:  referenceServer,
			referenceAddressArg: "10.1.0.1",
			targetServerArg:     targetServer,

			want:      "10.1.0.2",
			assertErr: require.NoError,
		},
		{
			name:                "error - address not assigned to the reference server",
			referenceServerArg:  referenceServer,
			referenceAddressArg: "10.2.0.1",
			targetServerArg:     targetServer,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Failed to determine the role of the network interface of server "one" () with the address "10.2.0.1" assigned`)
			},
		},
		{
			name:                "error - target server without an address of the same IP family",
			referenceServerArg:  referenceServer,
			referenceAddressArg: "fd00::1",
			targetServerArg: serverWithInterfaces("two", map[string]incusosapi.SystemNetworkInterfaceState{
				"eth0": {
					Addresses: []string{"10.0.0.2"},
					Roles:     []string{"cluster"},
				},
			}),

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Server "two" () does not have an address of the same IP family as "fd00::1" on a network interface with any of the roles [cluster]`)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := memberDependentAddress(tc.referenceServerArg, tc.referenceAddressArg, tc.targetServerArg)

			tc.assertErr(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func Test_memberDependentOVNTunnelAddresses(t *testing.T) {
	t.Parallel()

	serverWithInterfaces := func(name string, interfaces map[string]incusosapi.SystemNetworkInterfaceState) provisioning.Server {
		return provisioning.Server{
			Name: name,
			OSData: api.OSData{
				Network: incusosapi.SystemNetwork{
					State: incusosapi.SystemNetworkState{
						Interfaces: interfaces,
					},
				},
			},
		}
	}

	serverOne := serverWithInterfaces("one", map[string]incusosapi.SystemNetworkInterfaceState{
		"eth0": {
			Addresses: []string{"10.0.0.1", "fd00::1"},
			Roles:     []string{"cluster"},
		},
		"eth1": {
			Addresses: []string{"10.1.0.1"},
			Roles:     []string{"storage"},
		},
	})

	serverTwo := serverWithInterfaces("two", map[string]incusosapi.SystemNetworkInterfaceState{
		"eth0": {
			Addresses: []string{"10.0.0.2", "fd00::2"},
			Roles:     []string{"cluster"},
		},
		"eth1": {
			Addresses: []string{"10.1.0.2"},
			Roles:     []string{"storage"},
		},
	})

	tests := []struct {
		name             string
		serversArg       []provisioning.Server
		tunnelAddressArg string

		want      map[string]string
		assertErr require.ErrorAssertionFunc
	}{
		{
			name:             "empty address is not member dependent",
			serversArg:       []provisioning.Server{serverOne, serverTwo},
			tunnelAddressArg: "",

			want:      map[string]string{"one": "", "two": ""},
			assertErr: require.NoError,
		},
		{
			name:             "wildcard address is not member dependent",
			serversArg:       []provisioning.Server{serverOne, serverTwo},
			tunnelAddressArg: "::",

			want:      map[string]string{"one": "::", "two": "::"},
			assertErr: require.NoError,
		},
		{
			name:             "IPv4 address of the cluster role",
			serversArg:       []provisioning.Server{serverOne, serverTwo},
			tunnelAddressArg: "10.0.0.1",

			want:      map[string]string{"one": "10.0.0.1", "two": "10.0.0.2"},
			assertErr: require.NoError,
		},
		{
			name:             "IPv6 address of the cluster role of the second server",
			serversArg:       []provisioning.Server{serverOne, serverTwo},
			tunnelAddressArg: "fd00::2",

			want:      map[string]string{"one": "fd00::1", "two": "fd00::2"},
			assertErr: require.NoError,
		},
		{
			name:             "address of the storage role",
			serversArg:       []provisioning.Server{serverOne, serverTwo},
			tunnelAddressArg: "10.1.0.1",

			want:      map[string]string{"one": "10.1.0.1", "two": "10.1.0.2"},
			assertErr: require.NoError,
		},
		{
			name:             "error - address not assigned to any server",
			serversArg:       []provisioning.Server{serverOne, serverTwo},
			tunnelAddressArg: "10.2.0.1",

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `the "tunnel_address" "10.2.0.1" is not assigned to a network interface with a role on any of the servers`)
			},
		},
		{
			name: "error - server without an address of the same IP family",
			serversArg: []provisioning.Server{
				serverOne,
				serverWithInterfaces("two", map[string]incusosapi.SystemNetworkInterfaceState{
					"eth0": {
						Addresses: []string{"10.0.0.2"},
						Roles:     []string{"cluster"},
					},
				}),
			},
			tunnelAddressArg: "fd00::1",

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Failed to derive the ovn tunnel address for server "two" ()`)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := memberDependentOVNTunnelAddresses(tc.serversArg, tc.tunnelAddressArg)

			tc.assertErr(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func Test_memberDependentLinstorListenAddresses(t *testing.T) {
	t.Parallel()

	serverWithInterfaces := func(name string, interfaces map[string]incusosapi.SystemNetworkInterfaceState) provisioning.Server {
		return provisioning.Server{
			Name: name,
			OSData: api.OSData{
				Network: incusosapi.SystemNetwork{
					State: incusosapi.SystemNetworkState{
						Interfaces: interfaces,
					},
				},
			},
		}
	}

	serverOne := serverWithInterfaces("one", map[string]incusosapi.SystemNetworkInterfaceState{
		"eth0": {
			Addresses: []string{"10.0.0.1", "fd00::1"},
			Roles:     []string{"cluster"},
		},
		"eth1": {
			Addresses: []string{"10.1.0.1"},
			Roles:     []string{"storage"},
		},
	})

	serverTwo := serverWithInterfaces("two", map[string]incusosapi.SystemNetworkInterfaceState{
		"eth0": {
			Addresses: []string{"10.0.0.2", "fd00::2"},
			Roles:     []string{"cluster"},
		},
		"eth1": {
			Addresses: []string{"10.1.0.2"},
			Roles:     []string{"storage"},
		},
	})

	tests := []struct {
		name             string
		serversArg       []provisioning.Server
		listenAddressArg string

		want      map[string]string
		assertErr require.ErrorAssertionFunc
	}{
		{
			name:             "empty address is not member dependent",
			serversArg:       []provisioning.Server{serverOne, serverTwo},
			listenAddressArg: "",

			want:      map[string]string{"one": "", "two": ""},
			assertErr: require.NoError,
		},
		{
			name:             "wildcard address is not member dependent",
			serversArg:       []provisioning.Server{serverOne, serverTwo},
			listenAddressArg: "[::]:3366",

			want:      map[string]string{"one": "[::]:3366", "two": "[::]:3366"},
			assertErr: require.NoError,
		},
		{
			name:             "IPv4 address of the cluster role",
			serversArg:       []provisioning.Server{serverOne, serverTwo},
			listenAddressArg: "10.0.0.1:3366",

			want:      map[string]string{"one": "10.0.0.1:3366", "two": "10.0.0.2:3366"},
			assertErr: require.NoError,
		},
		{
			name:             "IPv6 address of the cluster role of the second server",
			serversArg:       []provisioning.Server{serverOne, serverTwo},
			listenAddressArg: "[fd00::2]:3366",

			want:      map[string]string{"one": "[fd00::1]:3366", "two": "[fd00::2]:3366"},
			assertErr: require.NoError,
		},
		{
			name:             "address of the storage role",
			serversArg:       []provisioning.Server{serverOne, serverTwo},
			listenAddressArg: "10.1.0.1:3366",

			want:      map[string]string{"one": "10.1.0.1:3366", "two": "10.1.0.2:3366"},
			assertErr: require.NoError,
		},
		{
			name:             "error - address not assigned to any server",
			serversArg:       []provisioning.Server{serverOne, serverTwo},
			listenAddressArg: "10.2.0.1:3366",

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `the host of the "listen_address" "10.2.0.1:3366" is not assigned to a network interface with a role on any of the servers`)
			},
		},
		{
			name: "error - server without an address of the same IP family",
			serversArg: []provisioning.Server{
				serverOne,
				serverWithInterfaces("two", map[string]incusosapi.SystemNetworkInterfaceState{
					"eth0": {
						Addresses: []string{"10.0.0.2"},
						Roles:     []string{"cluster"},
					},
				}),
			},
			listenAddressArg: "[fd00::1]:3366",

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Failed to derive the linstor listen address for server "two" ()`)
			},
		},
		{
			name:             "error - listen address without port",
			serversArg:       []provisioning.Server{serverOne, serverTwo},
			listenAddressArg: "10.0.0.1",

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Invalid configuration for OS service "linstor", invalid "listen_address" "10.0.0.1"`)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := memberDependentLinstorListenAddresses(tc.serversArg, tc.listenAddressArg)

			tc.assertErr(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func Test_memberDependentListenAddress(t *testing.T) {
	t.Parallel()

	referenceServer := provisioning.Server{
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
	}

	targetServer := provisioning.Server{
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
	}

	tests := []struct {
		name                      string
		referenceListenAddressArg string

		want      string
		assertErr require.ErrorAssertionFunc
	}{
		{
			name:                      "empty listen address is not member dependent",
			referenceListenAddressArg: "",

			want:      "",
			assertErr: require.NoError,
		},
		{
			name:                      "wildcard listen address is not member dependent",
			referenceListenAddressArg: "[::]:3366",

			want:      "[::]:3366",
			assertErr: require.NoError,
		},
		{
			name:                      "member dependent listen address keeps the port",
			referenceListenAddressArg: "10.0.0.1:3366",

			want:      "10.0.0.2:3366",
			assertErr: require.NoError,
		},
		{
			name:                      "error - listen address without port",
			referenceListenAddressArg: "10.0.0.1",

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Invalid listen address "10.0.0.1" of server "one"`)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := memberDependentListenAddress(referenceServer, tc.referenceListenAddressArg, targetServer)

			tc.assertErr(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func Test_clusterUpdateState(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                          string
		clusterUpdateInProgressStatus api.ClusterUpdateInProgressStatus
		serverStates                  []api.ServerUpdateState
		newUpdateAvailable            bool
		evacuatedBefore               []string
		evacuatedByRun                []string
		pendingReboot                 []string

		want string
	}{
		{
			name: "error",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressError,
				Error:      "boom",
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateUpdatePending,
			},

			want: "boom",
		},
		{
			name: "inactive",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressInactive,
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateUpdatePending,
			},

			want: "",
		},

		// Update only, without reboot.
		{
			name: "apply update without reboot - all servers pending",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressApplyUpdate,
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateUpdatePending,
				api.ServerUpdateStateUpdatePending,
				api.ServerUpdateStateUpdatePending,
			},

			want: `[1/6] update pending server "serverA"`,
		},
		{
			name: "apply update without reboot - first server updating",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressApplyUpdate,
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateUpdating,
				api.ServerUpdateStateUpdatePending,
				api.ServerUpdateStateUpdatePending,
			},

			want: `[2/6] updating server "serverA"`,
		},
		{
			name: "apply update without reboot - first server updated, awaiting reboot",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressApplyUpdate,
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateEvacuationPending,
				api.ServerUpdateStateUpdatePending,
				api.ServerUpdateStateUpdatePending,
			},

			want: `[3/6] update pending server "serverB"`,
		},
		{
			name: "apply update without reboot - last server updating",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressApplyUpdate,
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateEvacuationPending,
				api.ServerUpdateStateEvacuationPending,
				api.ServerUpdateStateUpdating,
			},

			want: `[6/6] updating server "serverC"`,
		},
		{
			name: "apply update without reboot - all servers updated",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressApplyUpdate,
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateEvacuationPending,
				api.ServerUpdateStateEvacuationPending,
				api.ServerUpdateStateEvacuationPending,
			},

			want: "",
		},
		{
			name: "apply update without reboot - all servers up to date",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressApplyUpdate,
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateUpToDate,
				api.ServerUpdateStateUpToDate,
				api.ServerUpdateStateUpToDate,
			},

			want: "",
		},

		// With reboot.
		{
			name: "apply update with reboot - all servers pending",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateUpdatePending,
				api.ServerUpdateStateUpdatePending,
				api.ServerUpdateStateUpdatePending,
			},

			want: `[ 1/27] update pending server "serverA"`,
		},
		{
			name: "apply update with reboot - first server updating",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateUpdating,
				api.ServerUpdateStateUpdatePending,
				api.ServerUpdateStateUpdatePending,
			},

			want: `[ 2/27] updating server "serverA"`,
		},
		{
			name: "apply update with reboot - first server awaiting evacuation",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateEvacuationPending,
				api.ServerUpdateStateUpdatePending,
				api.ServerUpdateStateUpdatePending,
			},

			want: `[ 3/27] update pending server "serverB"`,
		},
		{
			name: "apply update with reboot - all servers updated",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateEvacuationPending,
				api.ServerUpdateStateEvacuationPending,
				api.ServerUpdateStateEvacuationPending,
			},

			want: `[ 7/27] evacuation pending server "serverA"`,
		},

		// Rolling restart.
		{
			name: "rolling restart - first server evacuating",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressRollingRestart,
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateEvacuating,
				api.ServerUpdateStateEvacuationPending,
				api.ServerUpdateStateEvacuationPending,
			},

			want: `[ 8/27] evacuating server "serverA"`,
		},
		{
			name: "rolling restart - last server post restore",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressRollingRestart,
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateUpToDate,
				api.ServerUpdateStateUpToDate,
				api.ServerUpdateStateInMaintenancePostRestore,
			},

			want: `[27/27] post restore server "serverC"`,
		},

		// Servers, which have been evacuated before the update was triggered, are kept
		// evacuated and therefore have no restore step ahead of them.
		{
			name: "apply update with reboot - server evacuated before is not restored",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
			},
			evacuatedBefore: []string{"serverA"},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateInMaintenanceRestorePending,
				api.ServerUpdateStateEvacuationPending,
				api.ServerUpdateStateEvacuationPending,
			},

			want: `[14/27] evacuation pending server "serverB"`,
		},
		{
			name: "rolling restart - server evacuated before is not restored",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressRollingRestart,
			},
			evacuatedBefore: []string{"serverA"},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateInMaintenanceRestorePending,
				api.ServerUpdateStateEvacuationPending,
				api.ServerUpdateStateEvacuationPending,
			},

			// Identical to the apply update phase above, the phase transition must not
			// change the reported progress.
			want: `[14/27] evacuation pending server "serverB"`,
		},
		{
			name: "rolling restart - all servers done, server evacuated before stays evacuated",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressRollingRestart,
			},
			evacuatedBefore: []string{"serverA"},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateInMaintenanceRestorePending,
				api.ServerUpdateStateUpToDate,
				api.ServerUpdateStateUpToDate,
			},

			want: "",
		},

		// States, which are not part of the rolling update, are counted as not started.
		{
			name: "rolling restart - undefined state counts as not started",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressRollingRestart,
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateUndefined,
				api.ServerUpdateStateUpToDate,
				api.ServerUpdateStateUpToDate,
			},

			want: `[19/27] undefined server "serverA"`,
		},
		{
			name: "rolling restart - rebooting outside of maintenance counts as not started",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressRollingRestart,
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateUpToDate,
				api.ServerUpdateStateUpToDate,
				api.ServerUpdateStateRebooting,
			},

			want: `[19/27] rebooting server "serverC"`,
		},
		{
			name: "apply update with reboot - server updating applications is reported as updating",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
			},
			serverStates: []api.ServerUpdateState{
				serverUpdateStateUpdatingApplication,
				api.ServerUpdateStateUpdatePending,
				api.ServerUpdateStateUpdatePending,
			},

			want: `[ 2/27] updating server "serverA"`,
		},

		// A newly published update must not interrupt an ongoing rolling restart.
		{
			name: "rolling restart - newly available update does not rewind the progress",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressRollingRestart,
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateInMaintenanceRebootPending,
				api.ServerUpdateStateEvacuationPending,
				api.ServerUpdateStateEvacuationPending,
			},
			newUpdateAvailable: true,

			want: `[ 9/27] in maintenance, reboot pending server "serverA"`,
		},
		{
			name: "rolling reboot - all servers pending",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressRollingReboot,
			},
			pendingReboot: []string{"serverA", "serverB", "serverC"},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateUpToDate,
				api.ServerUpdateStateUpToDate,
				api.ServerUpdateStateUpToDate,
			},

			want: `[ 1/21] evacuation pending server "serverA"`,
		},
		{
			name: "rolling reboot - first server evacuated, awaiting its reboot",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressRollingReboot,
			},
			pendingReboot: []string{"serverA", "serverB", "serverC"},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateInMaintenanceRestorePending,
				api.ServerUpdateStateUpToDate,
				api.ServerUpdateStateUpToDate,
			},

			want: `[ 3/21] in maintenance, reboot pending server "serverA"`,
		},
		{
			name: "rolling reboot - first server rebooted, awaiting its restore",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressRollingReboot,
			},
			pendingReboot: []string{"serverB", "serverC"},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateInMaintenanceRestorePending,
				api.ServerUpdateStateUpToDate,
				api.ServerUpdateStateUpToDate,
			},

			want: `[ 5/21] in maintenance, restore pending server "serverA"`,
		},
		{
			name: "rolling reboot - server off the pending list is up to date",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressRollingReboot,
			},
			pendingReboot: []string{"serverB", "serverC"},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateUpToDate,
				api.ServerUpdateStateUpToDate,
				api.ServerUpdateStateUpToDate,
			},

			want: `[ 8/21] evacuation pending server "serverB"`,
		},
		{
			name: "rolling reboot - all servers done",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressRollingReboot,
			},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateUpToDate,
				api.ServerUpdateStateUpToDate,
				api.ServerUpdateStateUpToDate,
			},

			want: "",
		},
		{
			name: "rolling reboot - newly available update does not rewind the progress",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressRollingReboot,
			},
			pendingReboot: []string{"serverA", "serverB", "serverC"},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateInMaintenanceRestorePending,
				api.ServerUpdateStateUpToDate,
				api.ServerUpdateStateUpToDate,
			},
			newUpdateAvailable: true,

			want: `[ 3/21] in maintenance, reboot pending server "serverA"`,
		},
		{
			name: "rolling restart - server left evacuated by an earlier run is reported first",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressRollingRestart,
			},
			evacuatedByRun: []string{"serverB"},
			pendingReboot:  []string{"serverA"},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateEvacuationPending,
				api.ServerUpdateStateInMaintenanceRestorePending,
				api.ServerUpdateStateUpToDate,
			},

			want: `[18/27] in maintenance, restore pending server "serverB"`,
		},
		{
			name: "apply update with reboot - first server updating, second server left evacuated by an earlier run",
			clusterUpdateInProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
			},
			evacuatedByRun: []string{"serverB"},
			serverStates: []api.ServerUpdateState{
				api.ServerUpdateStateUpdating,
				api.ServerUpdateStateUpdatePending,
				api.ServerUpdateStateUpdatePending,
			},

			want: `[ 2/27] updating server "serverA"`,
		},
	}

	serverNames := []string{"serverA", "serverB", "serverC"}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			servers := make(provisioning.Servers, 0, len(tc.serverStates))
			for i, state := range tc.serverStates {
				server := clusterUpdateStateTestServer(t, serverNames[i], state)
				if tc.newUpdateAvailable {
					server.VersionData.NeedsUpdate = new(true)
				}

				server.StatusInternal.Update = &provisioning.ServerUpdate{
					KeepEvacuated:  slices.Contains(tc.evacuatedBefore, server.Name),
					EvacuatedByRun: slices.Contains(tc.evacuatedByRun, server.Name),
					RebootPending:  slices.Contains(tc.pendingReboot, server.Name),
				}

				servers = append(servers, server)
			}

			got := clusterUpdateState(tc.clusterUpdateInProgressStatus, servers).String()

			require.Equal(t, tc.want, got)
		})
	}
}

func Test_clusterUpdateState_phaseTransitionKeepsProgress(t *testing.T) {
	t.Parallel()

	// The rolling update advances from the apply update phase to the rolling restart
	// phase once all servers are updated. Both phases have to report the same
	// progress for a given server state, otherwise the progress reported to the user
	// jumps at the moment the phase changes.
	serverNames := []string{"serverA", "serverB", "serverC"}

	// Only the restart states are relevant, the phase does not change before all
	// servers have passed the update states.
	for _, state := range clusterUpdateSteps[clusterUpdateUpdateSteps:] {
		t.Run(string(state), func(t *testing.T) {
			servers := make(provisioning.Servers, 0, len(serverNames))
			for _, name := range serverNames {
				servers = append(servers, clusterUpdateStateTestServer(t, name, state))
			}

			applyUpdate := clusterUpdateState(api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
			}, servers)

			rollingRestart := clusterUpdateState(api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressRollingRestart,
			}, servers)

			require.Equal(t, applyUpdate, rollingRestart)
		})
	}
}

func Test_clusterUpdateState_rollingRebootSkipsTheUpdateSteps(t *testing.T) {
	t.Parallel()

	serverNames := []string{"serverA", "serverB", "serverC"}

	// The update steps are skipped altogether, so only the restart states can occur
	// during a rolling reboot.
	for _, state := range clusterUpdateSteps[clusterUpdateUpdateSteps:] {
		t.Run(string(state), func(t *testing.T) {
			servers := make(provisioning.Servers, 0, len(serverNames))
			for _, name := range serverNames {
				servers = append(servers, clusterUpdateStateTestServer(t, name, state))
			}

			rollingRestart := clusterUpdateState(api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressRollingRestart,
			}, servers)

			rollingReboot := clusterUpdateState(api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressRollingReboot,
			}, servers)

			// The reboot reports the same server in the same state, but its scale is
			// shorter by the update steps of every server.
			skipped := clusterUpdateUpdateSteps * len(serverNames)

			require.Equal(t, rollingRestart.state, rollingReboot.state)
			require.Equal(t, rollingRestart.serverName, rollingReboot.serverName)
			require.Equal(t, rollingRestart.totalSteps-skipped, rollingReboot.totalSteps)
			require.Equal(t, rollingRestart.step-skipped, rollingReboot.step)
		})
	}
}

func Test_clusterUpdateState_doesNotReorderServers(t *testing.T) {
	t.Parallel()

	// clusterUpdateState is called with the servers of a cluster while the caller is
	// iterating over them, so it must not reorder the slice it is given.
	servers := provisioning.Servers{
		clusterUpdateStateTestServer(t, "serverC", api.ServerUpdateStateUpdatePending),
		clusterUpdateStateTestServer(t, "serverA", api.ServerUpdateStateUpdatePending),
		clusterUpdateStateTestServer(t, "serverB", api.ServerUpdateStateUpdatePending),
	}

	got := clusterUpdateState(api.ClusterUpdateInProgressStatus{
		InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
	}, servers).String()

	require.Equal(t, `[ 1/27] update pending server "serverA"`, got)
	require.Equal(t, []string{"serverC", "serverA", "serverB"}, []string{servers[0].Name, servers[1].Name, servers[2].Name})
}

// serverUpdateStateUpdatingApplication is a test only marker for a server, which is
// updating its applications. api.Server.UpdateState reports "updating" for it,
// same as for a server updating the OS.
const serverUpdateStateUpdatingApplication = api.ServerUpdateState("updating application")

func clusterUpdateStateTestServer(t *testing.T, name string, state api.ServerUpdateState) provisioning.Server {
	t.Helper()

	wantState := state

	server := provisioning.Server{
		Name:         name,
		Cluster:      new("clusterA"),
		Type:         api.ServerTypeIncus,
		Status:       api.ServerStatusReady,
		StatusDetail: api.ServerStatusDetailNone,
		VersionData: api.ServerVersionData{
			Applications: []api.ApplicationVersionData{
				{
					Name: "incus",
				},
			},
			NeedsUpdate:   new(false),
			NeedsReboot:   new(false),
			InMaintenance: new(api.NotInMaintenance),
		},
	}

	switch state {
	case api.ServerUpdateStateUpToDate:

	case api.ServerUpdateStateUpdatePending:
		server.VersionData.NeedsUpdate = new(true)

	case api.ServerUpdateStateUpdating:
		server.StatusDetail = api.ServerStatusDetailReadyUpdatingOS

	case api.ServerUpdateStateEvacuationPending:
		server.VersionData.NeedsReboot = new(true)

	case api.ServerUpdateStateEvacuating:
		server.VersionData.NeedsReboot = new(true)
		server.VersionData.InMaintenance = new(api.InMaintenanceEvacuating)

	case api.ServerUpdateStateInMaintenanceRebootPending:
		server.VersionData.NeedsReboot = new(true)
		server.VersionData.InMaintenance = new(api.InMaintenanceEvacuated)

	case api.ServerUpdateStateInMaintenanceRebooting:
		server.Status = api.ServerStatusOffline
		server.StatusDetail = api.ServerStatusDetailOfflineRebooting
		server.VersionData.InMaintenance = new(api.InMaintenanceEvacuated)

	case api.ServerUpdateStateInMaintenanceRestorePending:
		server.VersionData.InMaintenance = new(api.InMaintenanceEvacuated)

	case api.ServerUpdateStateInMaintenanceRestoring:
		server.VersionData.InMaintenance = new(api.InMaintenanceRestoring)

	case api.ServerUpdateStateInMaintenancePostRestore:
		server.StatusDetail = api.ServerStatusDetailReadyRestoring

	case api.ServerUpdateStateRebootPending:
		// A reboot is only pending outside of maintenance for servers, which are not
		// part of an Incus cluster.
		server.Cluster = nil
		server.VersionData.NeedsReboot = new(true)

	case api.ServerUpdateStateRebooting:
		server.Status = api.ServerStatusOffline
		server.StatusDetail = api.ServerStatusDetailOfflineRebooting

	case api.ServerUpdateStateUndefined:
		server.Status = api.ServerStatusUnknown

	case serverUpdateStateUpdatingApplication:
		server.StatusDetail = api.ServerStatusDetailReadyUpdatingApplication
		wantState = api.ServerUpdateStateUpdating

	default:
		t.Fatalf("unsupported server update state %q", state)
	}

	require.Equal(t, wantState, server.UpdateState())

	return server
}

func TestClusterService_getClusterUpdateStatus_progressOnlyMovesForward(t *testing.T) {
	t.Parallel()

	// The update state of a server is derived from data, which is refreshed
	// asynchronously from several sources, so a server can briefly fall back to an
	// earlier state.
	serverStates := []api.ServerUpdateState{
		api.ServerUpdateStateUpdating,
		api.ServerUpdateStateUpdatePending, // Falls back, the version data is not refreshed yet.
		api.ServerUpdateStateEvacuationPending,
	}

	serverSvcGetAllWithFilter := make([]queue.Item[provisioning.Servers], 0, len(serverStates))
	for _, state := range serverStates {
		serverSvcGetAllWithFilter = append(serverSvcGetAllWithFilter, queue.Item[provisioning.Servers]{
			Value: provisioning.Servers{
				clusterUpdateStateTestServer(t, "serverA", state),
				clusterUpdateStateTestServer(t, "serverB", api.ServerUpdateStateUpdatePending),
				clusterUpdateStateTestServer(t, "serverC", api.ServerUpdateStateUpdatePending),
			},
		})
	}

	serverSvc := &serviceMock.ServerServiceMock{
		GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
			return queue.Pop(t, &serverSvcGetAllWithFilter)
		},
	}

	clusterSvc := New(nil, nil, nil, serverSvc, nil, nil, nil, nil)

	ctx := context.Background()

	got := make([]string, 0, len(serverStates))
	for range serverStates {
		clusterUpdateStatus := api.ClusterUpdateStatus{
			InProgressStatus: api.ClusterUpdateInProgressStatus{
				InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
			},
		}

		err := clusterSvc.getClusterUpdateStatus(ctx, "clusterA", &clusterUpdateStatus)
		require.NoError(t, err)

		got = append(got, ptr.From(clusterUpdateStatus.InProgressStatus.StatusDescription))
	}

	require.Equal(t, []string{
		`[ 2/27] updating server "serverA"`,
		`[ 2/27] updating server "serverA"`, // Held back, the calculated progress would be 1/27.
		`[ 3/27] update pending server "serverB"`,
	}, got)

	// Once the update is done, the recorded progress is dropped, so the next rolling
	// update of this cluster starts reporting from the beginning again.
	serverSvcGetAllWithFilter = []queue.Item[provisioning.Servers]{
		{
			Value: provisioning.Servers{
				clusterUpdateStateTestServer(t, "serverA", api.ServerUpdateStateUpToDate),
			},
		},
		{
			Value: provisioning.Servers{
				clusterUpdateStateTestServer(t, "serverA", api.ServerUpdateStateUpdatePending),
				clusterUpdateStateTestServer(t, "serverB", api.ServerUpdateStateUpdatePending),
				clusterUpdateStateTestServer(t, "serverC", api.ServerUpdateStateUpdatePending),
			},
		},
	}

	inactive := api.ClusterUpdateStatus{}
	err := clusterSvc.getClusterUpdateStatus(ctx, "clusterA", &inactive)
	require.NoError(t, err)
	require.Nil(t, inactive.InProgressStatus.StatusDescription)

	relaunched := api.ClusterUpdateStatus{
		InProgressStatus: api.ClusterUpdateInProgressStatus{
			InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
		},
	}

	err = clusterSvc.getClusterUpdateStatus(ctx, "clusterA", &relaunched)
	require.NoError(t, err)
	require.Equal(t, `[ 1/27] update pending server "serverA"`, ptr.From(relaunched.InProgressStatus.StatusDescription))
}

func Test_rollingUpdateStates(t *testing.T) {
	t.Parallel()

	for state, definition := range rollingUpdateStates {
		t.Run(state.String(), func(t *testing.T) {
			switch definition.kind {
			case rollingUpdateStateKindTrigger, rollingUpdateStateKindWait:
				require.NotEmpty(t, definition.step, "a trigger and a wait name the step they issue or wait for")

			default:
				require.Empty(t, definition.step, "only a trigger and a wait have a step")
			}

			if definition.kind != rollingUpdateStateKindWait {
				require.False(t, definition.retrigger, "only a wait falls back to issuing its step again")
			}

			switch definition.kind {
			case rollingUpdateStateKindTrigger:
				require.Equal(t, definition.step.Retries(), definition.retries, "a trigger shows the attempts its step is granted")
				require.NotZero(t, definition.retries)
				require.Zero(t, definition.timeout, "a trigger is instantaneous, the wait of its step carries the timeout")
				require.Zero(t, definition.settleDelay)

			case rollingUpdateStateKindWait:
				require.Equal(t, definition.step.Timeout(), definition.timeout, "a wait shows the time its step is granted")
				require.NotZero(t, definition.timeout)
				require.Zero(t, definition.retries, "the attempts of a step are spent by its trigger")
				require.Zero(t, definition.settleDelay)

			case rollingUpdateStateKindSettle:
				require.NotZero(t, definition.settleDelay, "a settle without a delay moves the server on right away")
				require.Zero(t, definition.timeout)
				require.Zero(t, definition.retries)

			default:
				require.Zero(t, definition.retries)
				require.Zero(t, definition.timeout)
				require.Zero(t, definition.settleDelay)
			}
		})
	}

	// Neither state is driven by the machine.
	require.NotContains(t, rollingUpdateStates, api.ServerUpdateStateUndefined)
	require.NotContains(t, rollingUpdateStates, api.ServerUpdateStateUpdating)
}

func Test_rollingRestartPostRestoreDelay(t *testing.T) {
	t.Parallel()

	// A cluster, which configures no delay, is granted the one of the settle state
	// rather than none at all.
	require.Equal(t, time.Minute, rollingRestartPostRestoreDelay(provisioning.Cluster{}, time.Minute))

	cluster := provisioning.Cluster{}
	cluster.Config.RollingRestart.PostRestoreDelay = "20s"
	require.Equal(t, 20*time.Second, rollingRestartPostRestoreDelay(cluster, time.Minute))
}

func Test_memberConfigForServer(t *testing.T) {
	t.Parallel()

	memberConfig := []incusapi.ClusterMemberConfigKey{
		{Entity: "storage-pool", Name: "local", Key: "source", Value: "local/incus"},
		{Entity: "network", Name: "meshbr0", Key: "tunnel.mesh.interface", Value: "eth1"},
		{Entity: "network", Name: "meshbr0", Key: "tunnel.mesh.local", Value: "192.168.0.1"},
	}

	server := func(eth1Addresses ...string) provisioning.Server {
		return provisioning.Server{
			OSData: api.OSData{
				Network: incusosapi.SystemNetwork{
					State: incusosapi.SystemNetworkState{
						Interfaces: map[string]incusosapi.SystemNetworkInterfaceState{
							"eth0": {
								Addresses: []string{"10.0.0.2"},
								Roles:     []string{incusosapi.SystemNetworkInterfaceRoleCluster},
							},
							"eth1": {
								Addresses: eth1Addresses,
							},
						},
					},
				},
			},
		}
	}

	// The address is taken from the interface of the member config.
	got := memberConfigForServer(memberConfig, server("fd42::2", "192.168.0.2"))

	require.Equal(t, []incusapi.ClusterMemberConfigKey{
		{Entity: "storage-pool", Name: "local", Key: "source", Value: "local/incus"},
		{Entity: "network", Name: "meshbr0", Key: "tunnel.mesh.interface", Value: "eth1"},
		{Entity: "network", Name: "meshbr0", Key: "tunnel.mesh.local", Value: "192.168.0.2"},
	}, got)

	// The member config of the cluster is shared between the joining servers.
	require.Equal(t, "192.168.0.1", memberConfig[2].Value)

	// Without a usable address, the key is dropped.
	got = memberConfigForServer(memberConfig, server("fd42::2"))

	require.Equal(t, []incusapi.ClusterMemberConfigKey{
		{Entity: "storage-pool", Name: "local", Key: "source", Value: "local/incus"},
		{Entity: "network", Name: "meshbr0", Key: "tunnel.mesh.interface", Value: "eth1"},
	}, got)
}

func Test_rollingUpdateFailureText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error

		want string
	}{
		{
			name: "plain error",
			err:  boom.Error,

			want: "boom!",
		},
		{
			name: "domain error without hint",
			err:  domain.NewErrorf(domain.ErrTerminal, "", "Server %q failed", "one"),

			want: `Server "one" failed`,
		},
		{
			name: "wrapped domain error with hint",
			err: fmt.Errorf("Failed to trigger next action: %w",
				domain.NewErrorf(domain.ErrTerminal, "", "Server %q failed", "one").WithHintf("Check server %q.", "one").WithCause(boom.Error),
			),

			want: `Server "one" failed. Check server "one".`,
		},
		{
			name: "message ends with a period and a newline",
			err:  domain.NewErrorf(domain.ErrTerminal, "", "Server %q failed.\n", "one").WithHintf("Check server %q.", "one"),

			want: `Server "one" failed. Check server "one".`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := rollingUpdateFailureText(tc.err)

			// Assert
			require.Equal(t, tc.want, got)
		})
	}
}

func TestClusterService_waitBootstrapServerJoined(t *testing.T) {
	t.Parallel()

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	// The clock of Operations Center is behind the clock of the bootstrap
	// server, which created the cluster certificate.
	certificateNotYetValid := x509.CertificateInvalidError{Reason: x509.Expired}

	tests := []struct {
		name                string
		ctx                 context.Context
		timeout             time.Duration
		retryDelay          time.Duration
		getClusterNodeNames []queue.Item[[]string]

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:    "joined on first attempt",
			ctx:     context.Background(),
			timeout: time.Minute,
			getClusterNodeNames: []queue.Item[[]string]{
				{Value: []string{"one"}},
			},

			assertErr: require.NoError,
		},
		{
			name:    "joined once the cluster certificate is valid",
			ctx:     context.Background(),
			timeout: time.Minute,
			getClusterNodeNames: []queue.Item[[]string]{
				{Err: certificateNotYetValid},
				{Err: certificateNotYetValid},
				{Value: []string{"one"}},
			},

			assertErr: require.NoError,
		},
		{
			name:    "joined once the bootstrap server is a member",
			ctx:     context.Background(),
			timeout: time.Minute,
			getClusterNodeNames: []queue.Item[[]string]{
				{Value: []string{}},
				{Value: []string{"one"}},
			},

			assertErr: require.NoError,
		},
		{
			name:    "error - timeout exceeded",
			ctx:     context.Background(),
			timeout: 0,
			getClusterNodeNames: []queue.Item[[]string]{
				{Err: boom.Error},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:    "error - timeout exceeded without members",
			ctx:     context.Background(),
			timeout: 0,
			getClusterNodeNames: []queue.Item[[]string]{
				{Value: []string{}},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Bootstrap server is not a cluster member yet", a...)
			},
		},
		{
			name:       "error - context canceled",
			ctx:        canceledCtx,
			timeout:    time.Minute,
			retryDelay: time.Hour,
			getClusterNodeNames: []queue.Item[[]string]{
				{Err: certificateNotYetValid},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, context.Canceled, a...)
				require.ErrorIs(tt, err, certificateNotYetValid, a...)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			s := &clusterService{
				client: &adapterMock.ClusterClientPortMock{
					GetClusterNodeNamesFunc: func(ctx context.Context, endpoint provisioning.Endpoint) ([]string, error) {
						return queue.Pop(t, &tc.getClusterNodeNames)
					},
				},
				createClusterConnectionTestTimeout: tc.timeout,
				createClusterRetryTimeout:          tc.retryDelay,
			}

			// Run test
			err := s.waitBootstrapServerJoined(tc.ctx, provisioning.ClusterEndpoint{})

			// Assert
			tc.assertErr(t, err)
			require.Empty(t, tc.getClusterNodeNames, "expect all the responses of GetClusterNodeNames to be consumed")
		})
	}
}

func Test_clusterService_rollingUpdateSettle(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	restoreTimeout := provisioning.ServerUpdateStepRestore.Timeout()

	tests := []struct {
		name              string
		lastStatusUpdated time.Time
		serverUpdate      *provisioning.ServerUpdate
		storedUpdate      *provisioning.ServerUpdate
		getByNameErr      error
		postRestoreErr    error

		assertErr            require.ErrorAssertionFunc
		wantPostRestoreCalls int
		wantWarnings         []string
		wantRemoveStaleCalls int
	}{
		{
			name:              "no record, delay not passed",
			lastStatusUpdated: now.Add(-time.Minute),
			serverUpdate:      nil,
			storedUpdate:      nil,
			getByNameErr:      nil,
			postRestoreErr:    nil,

			assertErr:            require.NoError,
			wantPostRestoreCalls: 0,
			wantWarnings:         nil,
			wantRemoveStaleCalls: 0,
		},
		{
			name:              "no record, delay passed",
			lastStatusUpdated: now.Add(-time.Minute - time.Second),
			serverUpdate:      nil,
			storedUpdate:      nil,
			getByNameErr:      nil,
			postRestoreErr:    nil,

			assertErr:            require.NoError,
			wantPostRestoreCalls: 1,
			wantWarnings:         nil,
			wantRemoveStaleCalls: 0,
		},
		{
			name:              "outcome pending at the restore timeout",
			lastStatusUpdated: now.Add(-restoreTimeout),
			serverUpdate:      &provisioning.ServerUpdate{RestoreTriggeredAt: now.Add(-restoreTimeout)},
			storedUpdate:      &provisioning.ServerUpdate{RestoreTriggeredAt: now.Add(-restoreTimeout)},
			getByNameErr:      nil,
			postRestoreErr:    nil,

			assertErr:            require.NoError,
			wantPostRestoreCalls: 0,
			wantWarnings:         []string{`The result of the restore of server "one" is not known yet. The cluster operation waits for it until 2026-12-22T10:00:00Z.`},
			wantRemoveStaleCalls: 0,
		},
		{
			name:              "outcome pending, success recorded before the warning",
			lastStatusUpdated: now,
			serverUpdate:      &provisioning.ServerUpdate{RestoreTriggeredAt: now},
			storedUpdate:      &provisioning.ServerUpdate{RestoreSucceededAt: now},
			getByNameErr:      nil,
			postRestoreErr:    nil,

			assertErr:            require.NoError,
			wantPostRestoreCalls: 0,
			wantWarnings:         []string{`The result of the restore of server "one" is not known yet. The cluster operation waits for it until 2026-12-22T11:00:00Z.`},
			wantRemoveStaleCalls: 1,
		},
		{
			name:              "outcome pending, failure recorded before the warning",
			lastStatusUpdated: now,
			serverUpdate:      &provisioning.ServerUpdate{RestoreTriggeredAt: now},
			storedUpdate:      &provisioning.ServerUpdate{RestoreError: "boom!"},
			getByNameErr:      nil,
			postRestoreErr:    nil,

			assertErr:            require.NoError,
			wantPostRestoreCalls: 0,
			wantWarnings:         []string{`The result of the restore of server "one" is not known yet. The cluster operation waits for it until 2026-12-22T11:00:00Z.`},
			wantRemoveStaleCalls: 0,
		},
		{
			name:              "error - outcome pending, serverSvc.GetByName",
			lastStatusUpdated: now,
			serverUpdate:      &provisioning.ServerUpdate{RestoreTriggeredAt: now},
			storedUpdate:      nil,
			getByNameErr:      boom.Error,
			postRestoreErr:    nil,

			assertErr:            boom.ErrorIs,
			wantPostRestoreCalls: 0,
			wantWarnings:         []string{`The result of the restore of server "one" is not known yet. The cluster operation waits for it until 2026-12-22T11:00:00Z.`},
			wantRemoveStaleCalls: 0,
		},
		{
			name:              "no outcome within the restore timeout",
			lastStatusUpdated: now.Add(-restoreTimeout - time.Second),
			serverUpdate:      &provisioning.ServerUpdate{RestoreTriggeredAt: now.Add(-restoreTimeout - time.Second)},
			storedUpdate:      &provisioning.ServerUpdate{RestoreTriggeredAt: now.Add(-restoreTimeout - time.Second)},
			getByNameErr:      nil,
			postRestoreErr:    nil,

			assertErr:            require.NoError,
			wantPostRestoreCalls: 1,
			wantWarnings:         []string{`The result of the restore of server "one" is unknown. The cluster operation continues. Check that all instances are back on the server.`},
			wantRemoveStaleCalls: 0,
		},
		{
			name:              "error - no outcome within the restore timeout, run does not continue",
			lastStatusUpdated: now.Add(-restoreTimeout - time.Second),
			serverUpdate:      &provisioning.ServerUpdate{RestoreTriggeredAt: now.Add(-restoreTimeout - time.Second)},
			storedUpdate:      &provisioning.ServerUpdate{RestoreTriggeredAt: now.Add(-restoreTimeout - time.Second)},
			getByNameErr:      nil,
			postRestoreErr:    boom.Error,

			assertErr:            boom.ErrorIs,
			wantPostRestoreCalls: 1,
			wantWarnings:         nil,
			wantRemoveStaleCalls: 0,
		},
		{
			name:              "success, delay not passed",
			lastStatusUpdated: now.Add(-time.Hour),
			serverUpdate:      &provisioning.ServerUpdate{RestoreSucceededAt: now.Add(-time.Minute)},
			storedUpdate:      &provisioning.ServerUpdate{RestoreSucceededAt: now.Add(-time.Minute)},
			getByNameErr:      nil,
			postRestoreErr:    nil,

			assertErr:            require.NoError,
			wantPostRestoreCalls: 0,
			wantWarnings:         nil,
			wantRemoveStaleCalls: 0,
		},
		{
			name:              "success, delay passed",
			lastStatusUpdated: now.Add(-time.Hour),
			serverUpdate:      &provisioning.ServerUpdate{RestoreSucceededAt: now.Add(-time.Minute - time.Second)},
			storedUpdate:      &provisioning.ServerUpdate{RestoreSucceededAt: now.Add(-time.Minute - time.Second)},
			getByNameErr:      nil,
			postRestoreErr:    nil,

			assertErr:            require.NoError,
			wantPostRestoreCalls: 1,
			wantWarnings:         nil,
			wantRemoveStaleCalls: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			serverSvc := &serviceMock.ServerServiceMock{
				PostRestoreSystemDoneByNameFunc: func(ctx context.Context, name string) error {
					return tc.postRestoreErr
				},
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return &provisioning.Server{
						Name:           name,
						StatusInternal: provisioning.ServerStatusInternal{Update: tc.storedUpdate},
					}, tc.getByNameErr
				},
			}

			var gotWarnings []string
			warningSvc := &adapterMock.WarningServicePortMock{
				EmitFunc: func(ctx context.Context, w warning.Warning) {
					gotScope := api.WarningScope{Scope: w.Scope, EntityType: w.EntityType, Entity: w.Entity}
					require.Equal(t, provisioning.ServerLifecycleOperationWarningScope("one"), gotScope, "scope of the emitted warning")
					gotWarnings = append(gotWarnings, w.Messages...)
				},
				RemoveStaleFunc: func(ctx context.Context, scope api.WarningScope, newWarnings warning.Warnings) {
					require.Equal(t, provisioning.ServerLifecycleOperationWarningScope("one"), scope, "scope of the removed warnings")
				},
			}

			s := &clusterService{
				serverSvc: serverSvc,
				warning:   warningSvc,
				now:       func() time.Time { return now },
			}

			server := provisioning.Server{
				Name:              "one",
				LastStatusUpdated: tc.lastStatusUpdated,
				StatusInternal:    provisioning.ServerStatusInternal{Update: tc.serverUpdate},
			}

			// Run test
			err := s.rollingUpdateSettle(provisioning.Cluster{}, server)(t.Context())

			// Assert
			tc.assertErr(t, err)
			require.Len(t, serverSvc.PostRestoreSystemDoneByNameCalls(), tc.wantPostRestoreCalls, "calls to end the post restore delay")
			require.Equal(t, tc.wantWarnings, gotWarnings, "emitted warnings")
			require.Len(t, warningSvc.RemoveStaleCalls(), tc.wantRemoveStaleCalls, "a warning emitted after the restore has succeeded is removed again")
		})
	}
}

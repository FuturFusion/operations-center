package api_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"testing"

	"github.com/lxc/incus-os/incus-osd/api/images"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"

	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestServerVersionData_Value(t *testing.T) {
	t.Parallel()

	svd := api.ServerVersionData{
		OS: api.OSVersionData{
			Name:             "os",
			Version:          "123",
			VersionNext:      "234",
			AvailableVersion: new("345"),
			NeedsReboot:      true,
			NeedsUpdate:      new(true),
		},
		Applications: []api.ApplicationVersionData{
			{
				Name:             "app",
				Version:          "123",
				AvailableVersion: new("234"),
				NeedsUpdate:      new(true),
			},
		},
		UpdateChannel: "stable",
	}

	val, err := svd.Value()
	require.NoError(t, err)

	require.JSONEq(t, `{"applications":[{"in_maintenance":0,"name":"app","version":"123"}],"os":{"name":"os","version":"123","version_next":"234","needs_reboot":true},"update_channel":"stable"}`, string(val.([]byte)))

	var svdNew api.ServerVersionData
	err = svdNew.Scan(val.([]byte))
	require.NoError(t, err)

	require.Equal(t, api.ServerVersionData{
		OS: api.OSVersionData{
			Name:        "os",
			Version:     "123",
			VersionNext: "234",
			NeedsReboot: true,
		},
		Applications: []api.ApplicationVersionData{
			{
				Name:    "app",
				Version: "123",
			},
		},
		UpdateChannel: "stable",
	}, svdNew)
}

func TestServerVersionData_UpdateState(t *testing.T) {
	t.Parallel()

	tests := []struct {
		status        api.ServerStatus
		statusDetail  api.ServerStatusDetail
		cluster       string
		needsUpdate   bool
		needsReboot   bool
		inMaintenance api.InMaintenanceState
		isTypeIncus   bool

		wantServerUpdateState api.ServerUpdateState
	}{
		{
			status:        api.ServerStatusReady,
			statusDetail:  api.ServerStatusDetailNone,
			cluster:       "",
			needsUpdate:   false,
			needsReboot:   false,
			inMaintenance: api.NotInMaintenance,
			isTypeIncus:   false,

			wantServerUpdateState: api.ServerUpdateStateUpToDate,
		},
		{
			status:        api.ServerStatusOffline,
			statusDetail:  api.ServerStatusDetailOfflineShutdown,
			inMaintenance: api.NotInMaintenance,

			wantServerUpdateState: api.ServerUpdateStateUpToDate,
		},
		{
			status:        api.ServerStatusReady,
			statusDetail:  api.ServerStatusDetailNone,
			cluster:       "",
			needsUpdate:   true,
			needsReboot:   false,
			inMaintenance: api.NotInMaintenance,
			isTypeIncus:   false,

			wantServerUpdateState: api.ServerUpdateStateUpdatePending,
		},
		{
			status:        api.ServerStatusReady,
			statusDetail:  api.ServerStatusDetailReadyUpdatingOS,
			cluster:       "",
			needsUpdate:   false,
			needsReboot:   false,
			inMaintenance: api.NotInMaintenance,
			isTypeIncus:   false,

			wantServerUpdateState: api.ServerUpdateStateUpdating,
		},
		{
			status:        api.ServerStatusReady,
			statusDetail:  api.ServerStatusDetailNone,
			cluster:       "one",
			needsUpdate:   false,
			needsReboot:   true,
			inMaintenance: api.NotInMaintenance,
			isTypeIncus:   true,

			wantServerUpdateState: api.ServerUpdateStateEvacuationPending,
		},
		{
			status:        api.ServerStatusReady,
			statusDetail:  api.ServerStatusDetailNone,
			cluster:       "one",
			needsUpdate:   false,
			needsReboot:   true,
			inMaintenance: api.InMaintenanceEvacuating,
			isTypeIncus:   true,

			wantServerUpdateState: api.ServerUpdateStateEvacuating,
		},
		{
			status:        api.ServerStatusReady,
			statusDetail:  api.ServerStatusDetailNone,
			cluster:       "one",
			needsUpdate:   false,
			needsReboot:   true,
			inMaintenance: api.InMaintenanceEvacuated,
			isTypeIncus:   true,

			wantServerUpdateState: api.ServerUpdateStateInMaintenanceRebootPending,
		},
		{
			status:        api.ServerStatusOffline,
			statusDetail:  api.ServerStatusDetailOfflineRebooting,
			cluster:       "one",
			needsUpdate:   false,
			needsReboot:   true,
			inMaintenance: api.InMaintenanceEvacuated,
			isTypeIncus:   true,

			wantServerUpdateState: api.ServerUpdateStateInMaintenanceRebooting,
		},
		{
			status:        api.ServerStatusReady,
			statusDetail:  api.ServerStatusDetailNone,
			cluster:       "one",
			needsUpdate:   false,
			needsReboot:   false,
			inMaintenance: api.InMaintenanceEvacuated,
			isTypeIncus:   true,

			wantServerUpdateState: api.ServerUpdateStateInMaintenanceRestorePending,
		},
		{
			status:        api.ServerStatusReady,
			statusDetail:  api.ServerStatusDetailReadyRestoring,
			cluster:       "one",
			needsUpdate:   false,
			needsReboot:   false,
			inMaintenance: api.InMaintenanceRestoring,
			isTypeIncus:   true,

			wantServerUpdateState: api.ServerUpdateStateInMaintenanceRestoring,
		},
		{
			status:        api.ServerStatusReady,
			statusDetail:  api.ServerStatusDetailReadyRestoring,
			cluster:       "one",
			needsUpdate:   false,
			needsReboot:   false,
			inMaintenance: api.NotInMaintenance,
			isTypeIncus:   true,

			wantServerUpdateState: api.ServerUpdateStateInMaintenancePostRestore,
		},
		{
			status:        api.ServerStatusReady,
			statusDetail:  api.ServerStatusDetailReadyRestoring,
			cluster:       "one",
			needsUpdate:   false,
			needsReboot:   false,
			inMaintenance: api.InMaintenanceEvacuated,
			isTypeIncus:   true,

			wantServerUpdateState: api.ServerUpdateStateInMaintenanceRestoring,
		},
		{
			status:        api.ServerStatusReady,
			statusDetail:  api.ServerStatusDetailNone,
			cluster:       "",
			needsUpdate:   false,
			needsReboot:   true,
			inMaintenance: api.NotInMaintenance,
			isTypeIncus:   false,

			wantServerUpdateState: api.ServerUpdateStateRebootPending,
		},
		{
			status:        api.ServerStatusOffline,
			statusDetail:  api.ServerStatusDetailOfflineRebooting,
			cluster:       "",
			needsUpdate:   false,
			needsReboot:   false,
			inMaintenance: api.NotInMaintenance,
			isTypeIncus:   false,

			wantServerUpdateState: api.ServerUpdateStateRebooting,
		},

		// Update pending edge cases:
		{
			status:        api.ServerStatusReady,
			statusDetail:  api.ServerStatusDetailReadyUpdatingApplication,
			cluster:       "",
			needsUpdate:   false,
			needsReboot:   false,
			inMaintenance: api.NotInMaintenance,
			isTypeIncus:   false,

			wantServerUpdateState: api.ServerUpdateStateUpdating,
		},
		{
			status:        api.ServerStatusReady,
			statusDetail:  api.ServerStatusDetailNone,
			cluster:       "",
			needsUpdate:   true,
			needsReboot:   true,
			inMaintenance: api.NotInMaintenance,
			isTypeIncus:   false,

			wantServerUpdateState: api.ServerUpdateStateUpdatePending,
		},
		{
			status:        api.ServerStatusReady,
			statusDetail:  api.ServerStatusDetailNone,
			cluster:       "",
			needsUpdate:   true,
			needsReboot:   false,
			inMaintenance: api.InMaintenanceEvacuated,
			isTypeIncus:   false,

			wantServerUpdateState: api.ServerUpdateStateUpdatePending,
		},
		{
			status:        api.ServerStatusReady,
			statusDetail:  api.ServerStatusDetailNone,
			cluster:       "",
			needsUpdate:   true,
			needsReboot:   true,
			inMaintenance: api.InMaintenanceEvacuated,
			isTypeIncus:   false,

			wantServerUpdateState: api.ServerUpdateStateUpdatePending,
		},

		// Edge cases:
		{
			status: api.ServerStatusUnknown,

			wantServerUpdateState: api.ServerUpdateStateUndefined,
		},
		{
			status: api.ServerStatusPending,

			wantServerUpdateState: api.ServerUpdateStateUndefined,
		},
		{
			status:        api.ServerStatusReady,
			statusDetail:  api.ServerStatusDetailNone,
			cluster:       "",
			needsUpdate:   false,
			needsReboot:   true,
			inMaintenance: api.InMaintenanceEvacuated,
			isTypeIncus:   false,

			wantServerUpdateState: api.ServerUpdateStateUndefined,
		},
	}

	for _, tc := range tests {
		t.Run(fmt.Sprintf("status: %v, statusDetail: %v, cluster: %t, needsUpdate: %t, needsReboot: %t, inMaintenance: %v, isTypeIncus: %t", tc.status, tc.statusDetail, tc.cluster != "", tc.needsUpdate, tc.needsReboot, tc.inMaintenance, tc.isTypeIncus), func(t *testing.T) {
			t.Parallel()

			server := api.Server{
				Status:       tc.status,
				StatusDetail: tc.statusDetail,
				Cluster:      tc.cluster,
				VersionData: api.ServerVersionData{
					NeedsUpdate:   &tc.needsUpdate,
					NeedsReboot:   &tc.needsReboot,
					InMaintenance: &tc.inMaintenance,
				},
			}

			if tc.isTypeIncus {
				server.VersionData.Applications = append(server.VersionData.Applications, api.ApplicationVersionData{
					Name: "incus",
				})
			}

			got := server.UpdateState()

			require.Equal(t, tc.wantServerUpdateState, got)
		})
	}
}

func TestServerVersionData_RecommendedAction(t *testing.T) {
	t.Parallel()

	tests := []struct {
		status        api.ServerStatus
		statusDetail  api.ServerStatusDetail
		cluster       string
		needsUpdate   bool
		needsReboot   bool
		inMaintenance api.InMaintenanceState
		isTypeIncus   bool

		wantServerAction api.ServerAction
	}{
		{
			status:        api.ServerStatusReady,
			cluster:       "",
			needsUpdate:   false,
			needsReboot:   false,
			inMaintenance: api.NotInMaintenance,
			isTypeIncus:   false,

			wantServerAction: api.ServerActionNone,
		},
		{
			status:        api.ServerStatusReady,
			cluster:       "",
			needsUpdate:   true,
			needsReboot:   false,
			inMaintenance: api.NotInMaintenance,
			isTypeIncus:   false,

			wantServerAction: api.ServerActionUpdate,
		},
		{
			status:        api.ServerStatusReady,
			cluster:       "",
			needsUpdate:   false,
			needsReboot:   true,
			inMaintenance: api.NotInMaintenance,
			isTypeIncus:   false,

			wantServerAction: api.ServerActionReboot,
		},
		{
			status:        api.ServerStatusReady,
			cluster:       "one",
			needsUpdate:   false,
			needsReboot:   true,
			inMaintenance: api.NotInMaintenance,
			isTypeIncus:   true,

			wantServerAction: api.ServerActionEvacuate,
		},
		{
			status:        api.ServerStatusReady,
			cluster:       "",
			needsUpdate:   false,
			needsReboot:   true,
			inMaintenance: api.NotInMaintenance,
			isTypeIncus:   true,

			wantServerAction: api.ServerActionReboot,
		},
		{
			status:        api.ServerStatusReady,
			cluster:       "one",
			needsUpdate:   false,
			needsReboot:   true,
			inMaintenance: api.InMaintenanceEvacuated,
			isTypeIncus:   true,

			wantServerAction: api.ServerActionReboot,
		},
		{
			status:        api.ServerStatusReady,
			cluster:       "",
			needsUpdate:   false,
			needsReboot:   false,
			inMaintenance: api.InMaintenanceEvacuated,
			isTypeIncus:   false,

			wantServerAction: api.ServerActionRestore,
		},
		{
			status:        api.ServerStatusReady,
			cluster:       "",
			needsUpdate:   true,
			needsReboot:   true,
			inMaintenance: api.NotInMaintenance,
			isTypeIncus:   false,

			wantServerAction: api.ServerActionUpdate,
		},
		{
			status:        api.ServerStatusReady,
			cluster:       "",
			needsUpdate:   true,
			needsReboot:   false,
			inMaintenance: api.InMaintenanceEvacuated,
			isTypeIncus:   false,

			wantServerAction: api.ServerActionUpdate,
		},
		{
			status:        api.ServerStatusReady,
			cluster:       "",
			needsUpdate:   true,
			needsReboot:   true,
			inMaintenance: api.InMaintenanceEvacuated,
			isTypeIncus:   false,

			wantServerAction: api.ServerActionUpdate,
		},

		// Edge cases
		{
			status: api.ServerStatusUnknown,

			wantServerAction: api.ServerActionNone,
		},
		{
			status: api.ServerStatusPending,

			wantServerAction: api.ServerActionNone,
		},
		{
			status: api.ServerStatusOffline,

			wantServerAction: api.ServerActionNone,
		},
		{
			status:        api.ServerStatusReady,
			statusDetail:  api.ServerStatusDetailReadyUpdatingOS,
			cluster:       "",
			needsUpdate:   false,
			needsReboot:   false,
			inMaintenance: api.NotInMaintenance,
			isTypeIncus:   false,

			wantServerAction: api.ServerActionNone,
		},
		{
			status:        api.ServerStatusReady,
			cluster:       "",
			needsUpdate:   false,
			needsReboot:   true,
			inMaintenance: api.InMaintenanceEvacuating,
			isTypeIncus:   false,

			wantServerAction: api.ServerActionNone,
		},
	}

	for _, tc := range tests {
		t.Run(fmt.Sprintf("status: %v, statusDetail: %v, cluster: %t, needsUpdate: %t, needsReboot: %t, inMaintenance: %v, isTypeIncus: %t", tc.status, tc.statusDetail, tc.cluster != "", tc.needsUpdate, tc.needsReboot, tc.inMaintenance, tc.isTypeIncus), func(t *testing.T) {
			t.Parallel()

			server := api.Server{
				Status:       tc.status,
				StatusDetail: tc.statusDetail,
				Cluster:      tc.cluster,
				VersionData: api.ServerVersionData{
					NeedsUpdate:   &tc.needsUpdate,
					NeedsReboot:   &tc.needsReboot,
					InMaintenance: &tc.inMaintenance,
				},
			}

			if tc.isTypeIncus {
				server.VersionData.Applications = append(server.VersionData.Applications, api.ApplicationVersionData{
					Name: "incus",
				})
			}

			got := server.RecommendedAction()

			require.Equal(t, tc.wantServerAction, got)
		})
	}
}

func TestServerVersionData_Compute(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                    string
		serverVersionData       api.ServerVersionData
		latestAvailableVersions map[string]string

		wantServerVersionData api.ServerVersionData
	}{
		{
			name: "everything up to date",
			serverVersionData: api.ServerVersionData{
				OS: api.OSVersionData{
					Name:        "incusos",
					Version:     "202602230000",
					VersionNext: "",
				},
				Applications: []api.ApplicationVersionData{
					{
						Name:    "incus",
						Version: "202602230000",
					},
				},
			},
			latestAvailableVersions: map[string]string{
				"IncusOS": "202602230000",
				"incus":   "202602230000",
			},
			wantServerVersionData: api.ServerVersionData{
				OS: api.OSVersionData{
					Name:             "incusos",
					Version:          "202602230000",
					VersionNext:      "",
					NeedsReboot:      false,
					AvailableVersion: new("202602230000"),
					NeedsUpdate:      new(false),
				},
				Applications: []api.ApplicationVersionData{
					{
						Name:             "incus",
						Version:          "202602230000",
						AvailableVersion: new("202602230000"),
						InMaintenance:    api.NotInMaintenance,
						NeedsUpdate:      new(false),
					},
				},
				NeedsUpdate:   new(false),
				NeedsReboot:   new(false),
				InMaintenance: new(api.NotInMaintenance),
			},
		},
		{
			name: "os and app needs update",
			serverVersionData: api.ServerVersionData{
				OS: api.OSVersionData{
					Name:        "incusos",
					Version:     "202602230000",
					VersionNext: "",
				},
				Applications: []api.ApplicationVersionData{
					{
						Name:    "incus",
						Version: "202602230000",
					},
				},
			},
			latestAvailableVersions: map[string]string{
				"IncusOS": "202602230001",
				"incus":   "202602230001",
			},
			wantServerVersionData: api.ServerVersionData{
				OS: api.OSVersionData{
					Name:             "incusos",
					Version:          "202602230000",
					VersionNext:      "",
					NeedsReboot:      false,
					AvailableVersion: new("202602230001"),
					NeedsUpdate:      new(true),
				},
				Applications: []api.ApplicationVersionData{
					{
						Name:             "incus",
						Version:          "202602230000",
						AvailableVersion: new("202602230001"),
						InMaintenance:    api.NotInMaintenance,
						NeedsUpdate:      new(true),
					},
				},
				NeedsUpdate:   new(true),
				NeedsReboot:   new(false),
				InMaintenance: new(api.NotInMaintenance),
			},
		},
		{
			name: "os has current version as next",
			serverVersionData: api.ServerVersionData{
				OS: api.OSVersionData{
					Name:        "incusos",
					Version:     "202602230000",
					VersionNext: "202602230001",
					NeedsReboot: true,
				},
				Applications: []api.ApplicationVersionData{
					{
						Name:    "incus",
						Version: "202602230001",
					},
				},
			},
			latestAvailableVersions: map[string]string{
				"IncusOS": "202602230001",
				"incus":   "202602230001",
			},
			wantServerVersionData: api.ServerVersionData{
				OS: api.OSVersionData{
					Name:             "incusos",
					Version:          "202602230000",
					VersionNext:      "202602230001",
					NeedsReboot:      true,
					AvailableVersion: new("202602230001"),
					NeedsUpdate:      new(false),
				},
				Applications: []api.ApplicationVersionData{
					{
						Name:             "incus",
						Version:          "202602230001",
						AvailableVersion: new("202602230001"),
						InMaintenance:    api.NotInMaintenance,
						NeedsUpdate:      new(false),
					},
				},
				NeedsUpdate:   new(false),
				NeedsReboot:   new(true),
				InMaintenance: new(api.NotInMaintenance),
			},
		},
		{
			name: "app needs update",
			serverVersionData: api.ServerVersionData{
				OS: api.OSVersionData{
					Name:        "incusos",
					Version:     "202602230000",
					VersionNext: "",
				},
				Applications: []api.ApplicationVersionData{
					{
						Name:    "incus",
						Version: "202602230000",
					},
				},
			},
			latestAvailableVersions: map[string]string{
				"IncusOS": "202602230000",
				"incus":   "202602230001",
			},
			wantServerVersionData: api.ServerVersionData{
				OS: api.OSVersionData{
					Name:             "incusos",
					Version:          "202602230000",
					VersionNext:      "",
					NeedsReboot:      false,
					AvailableVersion: new("202602230000"),
					NeedsUpdate:      new(false),
				},
				Applications: []api.ApplicationVersionData{
					{
						Name:             "incus",
						Version:          "202602230000",
						AvailableVersion: new("202602230001"),
						InMaintenance:    api.NotInMaintenance,
						NeedsUpdate:      new(true),
					},
				},
				NeedsUpdate:   new(true),
				NeedsReboot:   new(false),
				InMaintenance: new(api.NotInMaintenance),
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := tc.serverVersionData
			got.Compute("IncusOS", tc.latestAvailableVersions)

			require.Equal(t, tc.wantServerVersionData, got)
		})
	}
}

func TestBMCData_ServerArchitecture(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		instructionSet string
		architecture   string

		want      images.UpdateFileArchitecture
		assertErr require.ErrorAssertionFunc
	}{
		{
			name:           "instruction set - x86-64",
			instructionSet: "x86-64",
			architecture:   "x86",

			want:      images.UpdateFileArchitecture64BitX86,
			assertErr: require.NoError,
		},
		{
			name:           "instruction set - ARM-A64",
			instructionSet: "ARM-A64",
			architecture:   "ARM",

			want:      images.UpdateFileArchitecture64BitARM,
			assertErr: require.NoError,
		},
		{
			name:           "instruction set - reported with padding and in another case",
			instructionSet: "  Arm-A64 ",

			want:      images.UpdateFileArchitecture64BitARM,
			assertErr: require.NoError,
		},
		{
			name:           "instruction set - 32 bit ARM is not provided by IncusOS",
			instructionSet: "ARM-A32",
			architecture:   "ARM",

			assertErr: errassert.OperationNotPermittedErrorContains(`processor instruction set "ARM-A32"`),
		},
		{
			name:           "instruction set - 32 bit x86 is not provided by IncusOS",
			instructionSet: "x86",
			architecture:   "x86",

			assertErr: errassert.OperationNotPermittedErrorContains(`processor instruction set "x86"`),
		},
		{
			name:           "instruction set - an architecture IncusOS does not provide images for",
			instructionSet: "PowerISA",
			architecture:   "Power",

			assertErr: errassert.OperationNotPermittedErrorContains(`processor instruction set "PowerISA"`),
		},
		{
			name:           "instruction set - OEM does not name an architecture",
			instructionSet: "OEM",

			assertErr: errassert.OperationNotPermittedErrorContains(`processor instruction set "OEM"`),
		},
		{
			name:         "architecture - x86 without an instruction set",
			architecture: "x86",

			want:      images.UpdateFileArchitecture64BitX86,
			assertErr: require.NoError,
		},
		{
			name:         "architecture - ARM without an instruction set",
			architecture: "ARM",

			want:      images.UpdateFileArchitecture64BitARM,
			assertErr: require.NoError,
		},
		{
			name:         "architecture - an architecture IncusOS does not provide images for",
			architecture: "MIPS",

			assertErr: errassert.OperationNotPermittedErrorContains(`processor architecture "MIPS"`),
		},
		{
			name: "error - the BMC reports nothing to go by",

			assertErr: errassert.OperationNotPermittedErrorContains("neither a processor architecture nor an instruction set"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			data := api.BMCData{
				ServerProcessorInstructionSet: tc.instructionSet,
				ServerProcessorArchitecture:   tc.architecture,
			}

			architecture, err := data.ServerArchitecture()
			tc.assertErr(t, err)

			require.Equal(t, tc.want, architecture)
		})
	}
}

func TestServerFilter_URLValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		filter api.ServerFilter

		want string
	}{
		{
			name:   "empty filter",
			filter: api.ServerFilter{},

			want: ``,
		},
		{
			name: "complete filter",
			filter: api.ServerFilter{
				Cluster:    new("cluster"),
				Status:     new(api.ServerStatusReady),
				Expression: new("true"),
			},

			want: `cluster=cluster&filter=true&status=ready`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			query := tc.filter.AppendToURLValues(url.Values{})
			filter, err := api.ServerFilterFromURLValues(query)

			require.NoError(t, err)
			require.Equal(t, tc.want, query.Encode(), "the filter is encoded as query parameters")
			require.Equal(t, tc.filter, filter, "parsing the query returns the original filter")
		})
	}
}

func TestServerFilterFromURLValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		query url.Values

		assertErr require.ErrorAssertionFunc
		want      api.ServerFilter
	}{
		{
			name:  "empty query",
			query: url.Values{},

			assertErr: require.NoError,
			want:      api.ServerFilter{},
		},
		{
			name: "empty values are ignored",
			query: url.Values{
				"cluster": []string{""},
				"status":  []string{""},
				"filter":  []string{""},
			},

			assertErr: require.NoError,
			want:      api.ServerFilter{},
		},
		{
			name: "error - invalid status",
			query: url.Values{
				"status": []string{"invalid"},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid value "invalid" for query parameter "status"`),
			want:      api.ServerFilter{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			filter, err := api.ServerFilterFromURLValues(tc.query)

			tc.assertErr(t, err)
			require.Equal(t, tc.want, filter)
		})
	}
}

func TestServerStatusDetail_UnmarshalText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		text string

		want      api.ServerStatusDetail
		assertErr require.ErrorAssertionFunc
	}{
		{
			name:      "valid status detail",
			text:      "deployment canceled",
			want:      api.ServerStatusDetailUnregisteredDeploymentCanceled,
			assertErr: require.NoError,
		},
		{
			name:      "British spelling of deployment canceled is accepted",
			text:      "deployment cancelled",
			want:      api.ServerStatusDetailUnregisteredDeploymentCanceled,
			assertErr: require.NoError,
		},
		{
			name:      "British spelling of canceling is accepted",
			text:      "cancelling",
			want:      api.ServerStatusDetailDeployingCanceling,
			assertErr: require.NoError,
		},
		{
			name:      "empty status detail",
			text:      "",
			want:      api.ServerStatusDetailNone,
			assertErr: require.NoError,
		},
		{
			name:      "invalid status detail",
			text:      "not-a-detail",
			want:      api.ServerStatusDetailNone,
			assertErr: require.Error,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var detail api.ServerStatusDetail

			err := detail.UnmarshalText([]byte(tc.text))

			tc.assertErr(t, err)
			require.Equal(t, tc.want, detail, "the status detail after unmarshaling")
		})
	}
}

func TestServerFull_Redacted(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		server api.ServerFull

		want api.ServerFull
	}{
		{
			name: "BMC password set",
			server: api.ServerFull{
				Server: api.Server{
					ServerPost: api.ServerPost{
						Name: "one",
						ServerPut: api.ServerPut{
							BMCConfig: api.BMCConfig{
								Endpoint: "https://bmc",
								Username: "admin",
								Password: "secret",
							},
						},
					},
				},
			},

			want: api.ServerFull{
				Server: api.Server{
					ServerPost: api.ServerPost{
						Name: "one",
						ServerPut: api.ServerPut{
							BMCConfig: api.BMCConfig{
								Endpoint: "https://bmc",
								Username: "admin",
								Password: api.Redacted,
							},
						},
					},
				},
			},
		},
		{
			name: "deployment",
			server: api.ServerFull{
				Server: api.Server{
					ServerPost: api.ServerPost{
						Name: "one",
					},
				},
				Deployment: &api.ServerDeploymentStatus{
					Request: api.ServerDeploymentPost{
						TokenUUID: "8f6c3d1a-2b4e-4c9a-9f7d-1a2b3c4d5e6f",
						Seed:      "seed",
					},
					MediaURL:           "https://oc/1.0/provisioning/tokens/8f6c3d1a-2b4e-4c9a-9f7d-1a2b3c4d5e6f/seeds/seed/file.iso",
					SecureBootMediaURL: "https://oc/1.0/provisioning/secure-boot-media/enroll.iso",
					LastError:          `POST /redfish/v1/Managers/1/VirtualMedia/1 {"Image":"https://oc/1.0/provisioning/tokens/8f6c3d1a-2b4e-4c9a-9f7d-1a2b3c4d5e6f/seeds/seed/file.iso"}: failed`,
					History: []api.ServerDeploymentStep{
						{State: "inserting-media", Error: "token 8f6c3d1a-2b4e-4c9a-9f7d-1a2b3c4d5e6f rejected"},
						{State: "started", Error: ""},
					},
				},
			},

			want: api.ServerFull{
				Server: api.Server{
					ServerPost: api.ServerPost{
						Name: "one",
					},
				},
				Deployment: &api.ServerDeploymentStatus{
					Request: api.ServerDeploymentPost{
						TokenUUID: api.Redacted,
						Seed:      "seed",
					},
					MediaURL:           api.Redacted,
					SecureBootMediaURL: "https://oc/1.0/provisioning/secure-boot-media/enroll.iso",
					LastError:          `POST /redfish/v1/Managers/1/VirtualMedia/1 {"Image":"[REDACTED]"}: failed`,
					History: []api.ServerDeploymentStep{
						{State: "inserting-media", Error: "token [REDACTED] rejected"},
						{State: "started", Error: ""},
					},
				},
			},
		},
		{
			name: "deployment without media URL",
			server: api.ServerFull{
				Server: api.Server{
					ServerPost: api.ServerPost{
						Name: "one",
					},
				},
				Deployment: &api.ServerDeploymentStatus{
					Request: api.ServerDeploymentPost{
						TokenUUID: "8f6c3d1a-2b4e-4c9a-9f7d-1a2b3c4d5e6f",
						Seed:      "seed",
					},
					LastError: "BMC unreachable",
					History: []api.ServerDeploymentStep{
						{State: "started", Error: "BMC unreachable"},
					},
				},
			},

			want: api.ServerFull{
				Server: api.Server{
					ServerPost: api.ServerPost{
						Name: "one",
					},
				},
				Deployment: &api.ServerDeploymentStatus{
					Request: api.ServerDeploymentPost{
						TokenUUID: api.Redacted,
						Seed:      "seed",
					},
					MediaURL:  "",
					LastError: "BMC unreachable",
					History: []api.ServerDeploymentStep{
						{State: "started", Error: "BMC unreachable"},
					},
				},
			},
		},
		{
			name: "virtual media",
			server: api.ServerFull{
				Server: api.Server{
					ServerPost: api.ServerPost{
						Name: "one",
					},
				},
				BMCData: api.BMCData{
					VirtualMedia: map[string]api.BMCVirtualMedia{
						"cd":  {Image: "https://oc/1.0/provisioning/tokens/8f6c3d1a-2b4e-4c9a-9f7d-1a2b3c4d5e6f/seeds/seed/file.iso", ImageName: "file.iso"},
						"usb": {},
					},
				},
			},

			want: api.ServerFull{
				Server: api.Server{
					ServerPost: api.ServerPost{
						Name: "one",
					},
				},
				BMCData: api.BMCData{
					VirtualMedia: map[string]api.BMCVirtualMedia{
						"cd":  {Image: api.Redacted, ImageName: "file.iso"},
						"usb": {},
					},
				},
			},
		},
		{
			name: "BMC password empty",
			server: api.ServerFull{
				Server: api.Server{
					ServerPost: api.ServerPost{
						Name: "one",
					},
				},
			},

			want: api.ServerFull{
				Server: api.Server{
					ServerPost: api.ServerPost{
						Name: "one",
					},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := tc.server.Redacted()

			// Assert
			require.Equal(t, tc.want, got, "Only the secrets are replaced")
		})
	}
}

func TestServerFull_Redacted_keepsOriginal(t *testing.T) {
	t.Parallel()

	// Setup
	newServer := func() api.ServerFull {
		return api.ServerFull{
			Server: api.Server{
				ServerPost: api.ServerPost{
					Name: "one",
				},
			},
			BMCData: api.BMCData{
				VirtualMedia: map[string]api.BMCVirtualMedia{
					"cd": {Image: "https://oc/1.0/provisioning/tokens/8f6c3d1a-2b4e-4c9a-9f7d-1a2b3c4d5e6f/seeds/seed/file.iso"},
				},
			},
			Deployment: &api.ServerDeploymentStatus{
				Request: api.ServerDeploymentPost{
					TokenUUID: "8f6c3d1a-2b4e-4c9a-9f7d-1a2b3c4d5e6f",
				},
				LastError: "token 8f6c3d1a-2b4e-4c9a-9f7d-1a2b3c4d5e6f rejected",
				History: []api.ServerDeploymentStep{
					{State: "started", Error: "token 8f6c3d1a-2b4e-4c9a-9f7d-1a2b3c4d5e6f rejected"},
				},
			},
		}
	}

	server := newServer()

	// Run test
	_ = server.Redacted()

	// Assert
	require.Equal(t, newServer(), server, "The original keeps its secrets")
}

func TestServerFull_keys(t *testing.T) {
	t.Parallel()

	// The keys of the server before the split into Server and ServerFull, plus
	// "deployment_state".
	wantKeys := []string{
		"bmc_config",
		"bmc_data",
		"certificate",
		"channel",
		"cluster",
		"connection_url",
		"deployment",
		"deployment_state",
		"description",
		"fingerprint",
		"hardware_data",
		"last_seen",
		"last_updated",
		"machine_id",
		"name",
		"os_data",
		"properties",
		"public_connection_url",
		"server_status",
		"server_status_detail",
		"server_type",
		"system_state_is_trusted",
		"system_uuid",
		"version_data",
	}

	server := api.ServerFull{
		Deployment: &api.ServerDeploymentStatus{},
	}

	tests := []struct {
		name      string
		marshal   func(any) ([]byte, error)
		unmarshal func([]byte, any) error
	}{
		{
			name:      "json",
			marshal:   json.Marshal,
			unmarshal: json.Unmarshal,
		},
		{
			name:      "yaml",
			marshal:   yaml.Marshal,
			unmarshal: yaml.Unmarshal,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			data, err := tc.marshal(server)
			require.NoError(t, err, "marshal the full server")

			got := map[string]any{}
			err = tc.unmarshal(data, &got)
			require.NoError(t, err, "unmarshal the marshaled full server into a map")

			require.Equal(t, wantKeys, slices.Sorted(maps.Keys(got)), "the full server keeps all keys of the former server type")
		})
	}
}

package provisioning_test

import (
	"database/sql/driver"
	"net/url"
	"testing"

	incusapi "github.com/lxc/incus/v7/shared/api"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestCluster_ValidateCreate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		cluster provisioning.Cluster

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "valid",
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
				ServerType:    api.ServerTypeIncus,
				Channel:       "stable",
			},

			assertErr: require.NoError,
		},
		{
			name: "error - name empty",
			cluster: provisioning.Cluster{
				Name:          "", // invalid
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
				ServerType:    api.ServerTypeIncus,
				Channel:       "stable",
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name: "error - name prohibited character",
			cluster: provisioning.Cluster{
				Name:          "foo/bar", // "/" is prohibited
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
				ServerType:    api.ServerTypeIncus,
				Channel:       "stable",
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name: "error - name is current directory",
			cluster: provisioning.Cluster{
				Name:          ".", // invalid
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
				ServerType:    api.ServerTypeIncus,
				Channel:       "stable",
			},

			assertErr: errassert.ValidationErrorContains(`Invalid cluster, name can not be "."`),
		},
		{
			name: "error - name is parent directory",
			cluster: provisioning.Cluster{
				Name:          "..", // invalid
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
				ServerType:    api.ServerTypeIncus,
				Channel:       "stable",
			},

			assertErr: errassert.ValidationErrorContains(`Invalid cluster, name can not be ".."`),
		},
		{
			name: "success - name with dots",
			cluster: provisioning.Cluster{
				Name:          "..cluster.example..", // dots are allowed, if the name is not "." or ".."
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
				ServerType:    api.ServerTypeIncus,
				Channel:       "stable",
			},

			assertErr: require.NoError,
		},
		{
			name: "error - server name list empty",
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   nil, // invalid
				ConnectionURL: "http://one/",
				ServerType:    api.ServerTypeIncus,
				Channel:       "stable",
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name: "error - connection URL invalid",
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: ":|\\", // invalid
				ServerType:    api.ServerTypeIncus,
				Channel:       "stable",
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name: "error - connection URL invalid",
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
				ServerType:    api.ServerTypeUnknown, // invalid
				Channel:       "stable",
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name: "error - channel empty",
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
				ServerType:    api.ServerTypeIncus,
				Channel:       "", // empty
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name: "error - invalid cluster config rolling restart post restore delay",
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
				ServerType:    api.ServerTypeIncus,
				Channel:       "stable",
				Config: api.ClusterConfig{
					RollingRestart: api.ClusterConfigRollingRestart{
						PostRestoreDelay: "invalid", // invalid duration
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name: "error - invalid cluster config rolling restart restore mode",
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
				ServerType:    api.ServerTypeIncus,
				Channel:       "stable",
				Config: api.ClusterConfig{
					RollingRestart: api.ClusterConfigRollingRestart{
						RestoreMode: "invalid", // invalid
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name: "error - application seed config marshal",
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
				ServerType:    api.ServerTypeIncus,
				Channel:       "stable",
				ApplicationSeedConfig: map[string]any{
					"foo": func() {}, // a func can not be marshalled to JSON.
				},
			},

			assertErr: require.Error,
		},
		{
			name: "error - application seed config unmarshal",
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
				ServerType:    api.ServerTypeIncus,
				Channel:       "stable",
				ApplicationSeedConfig: map[string]any{
					"networks": map[string]any{}, // networks are expected to be a slice.
				},
			},

			assertErr: require.Error,
		},
		{
			name: "error - application seed config invalid identifier",
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
				ServerType:    api.ServerTypeIncus,
				Channel:       "stable",
				ApplicationSeedConfig: map[string]any{
					"projects": []any{map[string]any{"name": `a"b`}},
				},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid project name "a\"b"`),
		},
		{
			name: "success - profile device with type",
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
				ServerType:    api.ServerTypeIncus,
				Channel:       "stable",
				ApplicationSeedConfig: map[string]any{
					"profiles": []any{map[string]any{
						"name":    "default",
						"devices": map[string]any{"root": map[string]any{"type": "disk", "path": "/", "pool": "local"}},
					}},
				},
			},

			assertErr: require.NoError,
		},
		{
			name: "error - profile device without type",
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
				ServerType:    api.ServerTypeIncus,
				Channel:       "stable",
				ApplicationSeedConfig: map[string]any{
					"profiles": []any{map[string]any{
						"name":    "default",
						"devices": map[string]any{"root": map[string]any{"path": "/", "pool": "local"}},
					}},
				},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid device "root" in profile "default", type can not be empty`),
		},
		{
			name: "error - profile devices with empty type, first device by name",
			cluster: provisioning.Cluster{
				Name:          "one",
				ServerNames:   []string{"server1", "server2"},
				ConnectionURL: "http://one/",
				ServerType:    api.ServerTypeIncus,
				Channel:       "stable",
				ApplicationSeedConfig: map[string]any{
					"profiles": []any{map[string]any{
						"name":    "default",
						"devices": map[string]any{"root": map[string]any{"type": ""}, "eth0": map[string]any{"type": ""}},
					}},
				},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid device "eth0" in profile "default", type can not be empty`),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := tc.cluster.ValidateCreate()

			tc.assertErr(t, err)
		})
	}
}

func TestCluster_IsUpdateInProgress(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		cluster provisioning.Cluster

		want bool
	}{
		{
			name: "in progress",
			cluster: provisioning.Cluster{
				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressApplyUpdateWithReboot,
					},
				},
			},

			want: true,
		},
		{
			name: "not in progress",
			cluster: provisioning.Cluster{
				UpdateStatus: api.ClusterUpdateStatus{
					InProgressStatus: api.ClusterUpdateInProgressStatus{
						InProgress: api.ClusterUpdateInProgressInactive,
					},
				},
			},

			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := tc.cluster.IsUpdateInProgress()

			require.Equal(t, tc.want, got)
		})
	}
}

func TestCluster_Filter(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		filter provisioning.ClusterFilter

		want        string
		wantIsEmpty bool
	}{
		{
			name:   "empty filter",
			filter: provisioning.ClusterFilter{},

			want:        ``,
			wantIsEmpty: true,
		},
		{
			name: "empty filter",
			filter: provisioning.ClusterFilter{
				Name: new("name"),
			},

			want:        ``,
			wantIsEmpty: false,
		},
		{
			name: "complete filter",
			filter: provisioning.ClusterFilter{
				Expression: new("true"),
			},

			want:        `filter=true`,
			wantIsEmpty: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, tc.want, tc.filter.String())
			require.Equal(t, tc.wantIsEmpty, tc.filter.IsEmpty())
		})
	}
}

func TestClusterFilter_StringMatchesAPI(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		filter api.ClusterFilter
	}{
		{
			name:   "empty filter",
			filter: api.ClusterFilter{},
		},
		{
			name:   "expression",
			filter: api.ClusterFilter{Expression: new(`name == "value"`)},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// The conversion fails to compile if the fields of the API filter change.
			// Then add the field to the mapping and to the test cases.
			fields := struct {
				Expression *string
			}(tc.filter)

			filter := provisioning.ClusterFilter{
				Expression: fields.Expression,
			}

			got := filter.String()

			require.Equal(t, tc.filter.AppendToURLValues(url.Values{}).Encode(), got, "the service filter uses the same query parameters as the API filter")
		})
	}
}

func TestClusterArtifactFiles_Value(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		files provisioning.ClusterArtifactFiles

		assertErr require.ErrorAssertionFunc
		wantValue driver.Value
	}{
		{
			name: "success",
			files: provisioning.ClusterArtifactFiles{
				{
					Name:     "one.txt",
					MimeType: "text/plain",
					Size:     10,
				},
				{
					Name:     "two.txt",
					MimeType: "text/plain",
					Size:     5,
				},
			},

			assertErr: require.NoError,
			wantValue: []byte(`[{"MimeType":"text/plain","Name":"one.txt","Size":10},{"MimeType":"text/plain","Name":"two.txt","Size":5}]`),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := tc.files.Value()

			tc.assertErr(t, err)
			require.Equal(t, tc.wantValue, got)
		})
	}
}

func TestClusterArtifactFiles_Scan(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		value any

		assertErr require.ErrorAssertionFunc
		want      provisioning.ClusterArtifactFiles
	}{
		{
			name: "success - []byte",

			value: []byte(`[{"MimeType":"text/plain","Name":"one.txt","Size":10},{"MimeType":"text/plain","Name":"two.txt","Size":5}]`),

			assertErr: require.NoError,
			want: provisioning.ClusterArtifactFiles{
				{
					Name:     "one.txt",
					MimeType: "text/plain",
					Size:     10,
				},
				{
					Name:     "two.txt",
					MimeType: "text/plain",
					Size:     5,
				},
			},
		},
		{
			name: "success - []byte zero length",

			value: []byte(``),

			assertErr: require.NoError,
			want:      provisioning.ClusterArtifactFiles{},
		},
		{
			name: "success - string",

			value: `[{"MimeType":"text/plain","Name":"one.txt","Size":10},{"MimeType":"text/plain","Name":"two.txt","Size":5}]`,

			assertErr: require.NoError,
			want: provisioning.ClusterArtifactFiles{
				{
					Name:     "one.txt",
					MimeType: "text/plain",
					Size:     10,
				},
				{
					Name:     "two.txt",
					MimeType: "text/plain",
					Size:     5,
				},
			},
		},
		{
			name: "success - string zero length",

			value: ``,

			assertErr: require.NoError,
			want:      provisioning.ClusterArtifactFiles{},
		},
		{
			name: "error - nil",

			assertErr: require.Error,
			want:      provisioning.ClusterArtifactFiles{},
		},
		{
			name: "error - unsupported type",

			value: 1, // not supported for TokenImageSeeds

			assertErr: require.Error,
			want:      provisioning.ClusterArtifactFiles{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			clusterArtifactFiles := provisioning.ClusterArtifactFiles{}

			err := clusterArtifactFiles.Scan(tc.value)

			tc.assertErr(t, err)
			require.Equal(t, tc.want, clusterArtifactFiles)
		})
	}
}

func TestValidatePreseedIdentifiers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		preseed incusapi.InitLocalPreseed

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success - all valid",
			preseed: incusapi.InitLocalPreseed{
				Projects:       []incusapi.ProjectsPost{{Name: "internal"}},
				Networks:       []incusapi.InitNetworksProjectPost{{NetworksPost: incusapi.NetworksPost{Name: "incusbr0"}, Project: "internal"}},
				StoragePools:   []incusapi.StoragePoolsPost{{Name: "local"}},
				StorageVolumes: []incusapi.InitStorageVolumesProjectPost{{StorageVolumesPost: incusapi.StorageVolumesPost{Name: "backups"}}},
				Profiles:       []incusapi.InitProfileProjectPost{{ProfilesPost: incusapi.ProfilesPost{Name: "default"}}},
				ClusterGroups:  []incusapi.ClusterGroupsPost{{Name: "_group-1", ClusterGroupPut: incusapi.ClusterGroupPut{Members: []string{"server-1"}}}},
				Certificates:   []incusapi.CertificatesPost{{CertificatePut: incusapi.CertificatePut{Name: "oc-trusted-abc"}}},
			},

			assertErr: require.NoError,
		},
		{
			name: "success - unicode letters",
			preseed: incusapi.InitLocalPreseed{
				Projects: []incusapi.ProjectsPost{{Name: "projekt_größe"}},
			},

			assertErr: require.NoError,
		},
		{
			name: "success - prefixed names start with digit",
			preseed: incusapi.InitLocalPreseed{
				Networks:       []incusapi.InitNetworksProjectPost{{NetworksPost: incusapi.NetworksPost{Name: "10gbe"}, Project: "internal"}},
				StorageVolumes: []incusapi.InitStorageVolumesProjectPost{{StorageVolumesPost: incusapi.StorageVolumesPost{Name: "1volume"}, Project: "internal"}},
				Profiles:       []incusapi.InitProfileProjectPost{{ProfilesPost: incusapi.ProfilesPost{Name: "10gbe"}, Project: "internal"}},
				ClusterGroups:  []incusapi.ClusterGroupsPost{{Name: "group", ClusterGroupPut: incusapi.ClusterGroupPut{Members: []string{"4c4c4544-0042-3510-8051-b4c04f4d3132"}}}},
			},

			assertErr: require.NoError,
		},
		{
			name: "error - profile name without project starts with digit",
			preseed: incusapi.InitLocalPreseed{
				Profiles: []incusapi.InitProfileProjectPost{{ProfilesPost: incusapi.ProfilesPost{Name: "10gbe"}}},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid profile name "10gbe"`),
		},
		{
			name: "error - profile name with project empty",
			preseed: incusapi.InitLocalPreseed{
				Profiles: []incusapi.InitProfileProjectPost{{ProfilesPost: incusapi.ProfilesPost{Name: ""}, Project: "internal"}},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid profile name ""`),
		},
		{
			name: "error - network name with project and quote",
			preseed: incusapi.InitLocalPreseed{
				Networks: []incusapi.InitNetworksProjectPost{{NetworksPost: incusapi.NetworksPost{Name: `a"b`}, Project: "internal"}},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid network name "a\"b"`),
		},
		{
			name: "error - cluster group member empty",
			preseed: incusapi.InitLocalPreseed{
				ClusterGroups: []incusapi.ClusterGroupsPost{{Name: "group", ClusterGroupPut: incusapi.ClusterGroupPut{Members: []string{""}}}},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid cluster group member name ""`),
		},
		{
			name: "success - cluster group member with dot",
			preseed: incusapi.InitLocalPreseed{
				ClusterGroups: []incusapi.ClusterGroupsPost{{Name: "group", ClusterGroupPut: incusapi.ClusterGroupPut{Members: []string{"node1.example.com"}}}},
			},

			assertErr: require.NoError,
		},
		{
			name: "error - project name with quote",
			preseed: incusapi.InitLocalPreseed{
				Projects: []incusapi.ProjectsPost{{Name: `a"b`}},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid project name "a\"b"`),
		},
		{
			name: "error - network name with dot",
			preseed: incusapi.InitLocalPreseed{
				Networks: []incusapi.InitNetworksProjectPost{{NetworksPost: incusapi.NetworksPost{Name: "a.b"}}},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid network name "a.b"`),
		},
		{
			name: "error - network project with space",
			preseed: incusapi.InitLocalPreseed{
				Networks: []incusapi.InitNetworksProjectPost{{NetworksPost: incusapi.NetworksPost{Name: "net"}, Project: "a b"}},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid network project name "a b"`),
		},
		{
			name: "error - storage pool name starts with digit",
			preseed: incusapi.InitLocalPreseed{
				StoragePools: []incusapi.StoragePoolsPost{{Name: "1pool"}},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid storage pool name "1pool"`),
		},
		{
			name: "error - storage volume name with newline",
			preseed: incusapi.InitLocalPreseed{
				StorageVolumes: []incusapi.InitStorageVolumesProjectPost{{StorageVolumesPost: incusapi.StorageVolumesPost{Name: "a\nb"}}},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid storage volume name "a\nb"`),
		},
		{
			name: "error - storage volume project with brace",
			preseed: incusapi.InitLocalPreseed{
				StorageVolumes: []incusapi.InitStorageVolumesProjectPost{{StorageVolumesPost: incusapi.StorageVolumesPost{Name: "volume"}, Project: "a{"}},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid storage volume project name "a{"`),
		},
		{
			name: "error - profile name with interpolation",
			preseed: incusapi.InitLocalPreseed{
				Profiles: []incusapi.InitProfileProjectPost{{ProfilesPost: incusapi.ProfilesPost{Name: "${x}"}}},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid profile name "${x}"`),
		},
		{
			name: "error - profile project with slash",
			preseed: incusapi.InitLocalPreseed{
				Profiles: []incusapi.InitProfileProjectPost{{ProfilesPost: incusapi.ProfilesPost{Name: "default"}, Project: "a/b"}},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid profile project name "a/b"`),
		},
		{
			name: "error - cluster group name empty",
			preseed: incusapi.InitLocalPreseed{
				ClusterGroups: []incusapi.ClusterGroupsPost{{Name: ""}},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid cluster group name ""`),
		},
		{
			name: "error - cluster group members with same label",
			preseed: incusapi.InitLocalPreseed{
				ClusterGroups: []incusapi.ClusterGroupsPost{{Name: "group", ClusterGroupPut: incusapi.ClusterGroupPut{Members: []string{"a.b", "a_b"}}}},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid cluster group member "a.b" in cluster group "group" and member "a_b" in cluster group "group"`),
		},
		{
			name: "error - cluster group member listed twice",
			preseed: incusapi.InitLocalPreseed{
				ClusterGroups: []incusapi.ClusterGroupsPost{{Name: "group", ClusterGroupPut: incusapi.ClusterGroupPut{Members: []string{"server1", "server1"}}}},
			},

			assertErr: errassert.ValidationErrorContains(`Member "server1" is listed more than once in cluster group "group"`),
		},
		{
			name: "error - cluster group members in different groups with same label after sanitize",
			preseed: incusapi.InitLocalPreseed{
				ClusterGroups: []incusapi.ClusterGroupsPost{
					{Name: "a", ClusterGroupPut: incusapi.ClusterGroupPut{Members: []string{"b.c"}}},
					{Name: "a_b", ClusterGroupPut: incusapi.ClusterGroupPut{Members: []string{"c"}}},
				},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid cluster group member "b.c" in cluster group "a" and member "c" in cluster group "a_b", they map to the same resource label "a_b_c"`),
		},
		{
			name: "error - cluster group members in different groups with same label",
			preseed: incusapi.InitLocalPreseed{
				ClusterGroups: []incusapi.ClusterGroupsPost{
					{Name: "a", ClusterGroupPut: incusapi.ClusterGroupPut{Members: []string{"b_c"}}},
					{Name: "a_b", ClusterGroupPut: incusapi.ClusterGroupPut{Members: []string{"c"}}},
				},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid cluster group member "b_c" in cluster group "a" and member "c" in cluster group "a_b", they map to the same resource label "a_b_c"`),
		},
		{
			name: "success - same member in different cluster groups",
			preseed: incusapi.InitLocalPreseed{
				ClusterGroups: []incusapi.ClusterGroupsPost{
					{Name: "a", ClusterGroupPut: incusapi.ClusterGroupPut{Members: []string{"server1"}}},
					{Name: "b", ClusterGroupPut: incusapi.ClusterGroupPut{Members: []string{"server1"}}},
				},
			},

			assertErr: require.NoError,
		},
		{
			name: "error - certificate name with colon",
			preseed: incusapi.InitLocalPreseed{
				Certificates: []incusapi.CertificatesPost{{CertificatePut: incusapi.CertificatePut{Name: "a:b"}}},
			},

			assertErr: errassert.ValidationErrorContains(`Invalid certificate name "a:b"`),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			err := provisioning.ValidatePreseedIdentifiers(tc.preseed)

			// Assert
			tc.assertErr(t, err)
		})
	}
}

func TestClusterGroupMemberLabel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		member string

		want string
	}{
		{
			name:   "valid identifier unchanged",
			member: "4c4c4544-0042_a",

			want: "group_4c4c4544-0042_a",
		},
		{
			name:   "host name",
			member: "node1.example.com",

			want: "group_node1_example_com",
		},
		{
			name:   "injection payload",
			member: `f("x") {}`,

			want: "group_f__x_____",
		},
		{
			name:   "non ASCII letter",
			member: "n\u00f6de",

			want: "group_n_de",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := provisioning.ClusterGroupMemberLabel("group", tc.member)

			// Assert
			require.Equal(t, tc.want, got, "member %q", tc.member)
		})
	}
}

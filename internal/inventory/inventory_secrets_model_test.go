package inventory_test

import (
	"testing"

	incusapi "github.com/lxc/incus/v7/shared/api"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/inventory"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestInstance_WithoutSecrets(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		instance func() incusapi.InstanceFull

		want incusapi.InstanceFull
	}{
		{
			name: "config, devices and snapshots",
			instance: func() incusapi.InstanceFull {
				return incusapi.InstanceFull{
					Instance: incusapi.Instance{
						Name: "c1",
						InstancePut: incusapi.InstancePut{
							Config:  incusapi.ConfigMap{"cloud-init.user-data": "#cloud-config", "limits.cpu": "2"},
							Devices: incusapi.DevicesMap{"eth0": {"type": "nic", "user.password": "secret"}},
						},
						ExpandedConfig:  incusapi.ConfigMap{"environment.TOKEN": "secret", "limits.cpu": "2"},
						ExpandedDevices: incusapi.DevicesMap{"root": {"type": "disk", "path": "/"}},
					},
					Snapshots: []incusapi.InstanceSnapshot{
						{
							Name:            "snap0",
							Config:          incusapi.ConfigMap{"systemd.credential.foo": "secret"},
							ExpandedConfig:  incusapi.ConfigMap{"user.api_key": "secret"},
							Devices:         incusapi.DevicesMap{"eth0": {"user.password": "secret"}},
							ExpandedDevices: incusapi.DevicesMap{"eth0": {"user.token": "secret"}},
						},
					},
				}
			},

			want: incusapi.InstanceFull{
				Instance: incusapi.Instance{
					Name: "c1",
					InstancePut: incusapi.InstancePut{
						Config:  incusapi.ConfigMap{"cloud-init.user-data": api.Redacted, "limits.cpu": "2"},
						Devices: incusapi.DevicesMap{"eth0": {"type": "nic", "user.password": api.Redacted}},
					},
					ExpandedConfig:  incusapi.ConfigMap{"environment.TOKEN": api.Redacted, "limits.cpu": "2"},
					ExpandedDevices: incusapi.DevicesMap{"root": {"type": "disk", "path": "/"}},
				},
				Snapshots: []incusapi.InstanceSnapshot{
					{
						Name:            "snap0",
						Config:          incusapi.ConfigMap{"systemd.credential.foo": api.Redacted},
						ExpandedConfig:  incusapi.ConfigMap{"user.api_key": api.Redacted},
						Devices:         incusapi.DevicesMap{"eth0": {"user.password": api.Redacted}},
						ExpandedDevices: incusapi.DevicesMap{"eth0": {"user.token": api.Redacted}},
					},
				},
			},
		},
		{
			name: "empty",
			instance: func() incusapi.InstanceFull {
				return incusapi.InstanceFull{}
			},

			want: incusapi.InstanceFull{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			instance := inventory.Instance{Name: "c1", Object: inventory.IncusInstanceFullWrapper{InstanceFull: tc.instance()}}

			// Run test
			got := instance.WithoutSecrets()

			// Assert
			require.Equal(t, "c1", got.Name, "The instance keeps its name")
			require.Equal(t, tc.want, got.Object.InstanceFull, "Only the secrets are replaced")
			require.Equal(t, tc.instance(), instance.Object.InstanceFull, "The original instance keeps its secrets")
		})
	}
}

func TestProfile_WithoutSecrets(t *testing.T) {
	t.Parallel()

	// Setup
	profile := inventory.Profile{
		Name: "default",
		Object: inventory.IncusProfileWrapper{Profile: incusapi.Profile{
			Name: "default",
			ProfilePut: incusapi.ProfilePut{
				Config:  incusapi.ConfigMap{"cloud-init.vendor-data": "#cloud-config", "limits.memory": "1GiB"},
				Devices: incusapi.DevicesMap{"eth0": {"type": "nic", "user.password": "secret"}},
			},
		}},
	}

	// Run test
	got := profile.WithoutSecrets()

	// Assert
	require.Equal(t, incusapi.Profile{
		Name: "default",
		ProfilePut: incusapi.ProfilePut{
			Config:  incusapi.ConfigMap{"cloud-init.vendor-data": api.Redacted, "limits.memory": "1GiB"},
			Devices: incusapi.DevicesMap{"eth0": {"type": "nic", "user.password": api.Redacted}},
		},
	}, got.Object.Profile, "Only the secrets are replaced")
	require.Equal(t, "#cloud-config", profile.Object.Config["cloud-init.vendor-data"], "The original keeps its secrets")
}

func TestInventoryAggregates_WithoutSecrets(t *testing.T) {
	t.Parallel()

	// Setup
	aggregates := inventory.InventoryAggregates{
		{
			Cluster: "one",
			Instances: inventory.Instances{
				{Name: "c1", Object: inventory.IncusInstanceFullWrapper{InstanceFull: incusapi.InstanceFull{Instance: incusapi.Instance{InstancePut: incusapi.InstancePut{
					Config: incusapi.ConfigMap{"user.password": "secret"},
				}}}}},
			},
			Profiles: inventory.Profiles{
				{Name: "default", Object: inventory.IncusProfileWrapper{Profile: incusapi.Profile{ProfilePut: incusapi.ProfilePut{
					Config: incusapi.ConfigMap{"user.password": "secret"},
				}}}},
			},
		},
		{
			Cluster: "two",
		},
	}

	// Run test
	got := aggregates.WithoutSecrets()

	// Assert
	require.Len(t, got, 2, "Every aggregate is kept")
	require.Equal(t, "one", got[0].Cluster, "The aggregate keeps its cluster")
	require.Equal(t, api.Redacted, got[0].Instances[0].Object.Config["user.password"], "The instance secret is replaced")
	require.Equal(t, api.Redacted, got[0].Profiles[0].Object.Config["user.password"], "The profile secret is replaced")
	require.Nil(t, got[1].Instances, "An aggregate without instances stays without instances")
	require.Equal(t, "secret", aggregates[0].Instances[0].Object.Config["user.password"], "The original keeps its secrets")
}

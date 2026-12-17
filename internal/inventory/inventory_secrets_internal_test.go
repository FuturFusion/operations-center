package inventory

import (
	"testing"

	incusapi "github.com/lxc/incus/v7/shared/api"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_withoutSecrets(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		run  func() any

		want any
	}{
		{
			name: "network BGP peer password",
			run: func() any {
				return networkWithoutSecrets(incusapi.Network{NetworkPut: incusapi.NetworkPut{Config: map[string]string{
					"bgp.peers.a.password": "secret",
					"ipv4.address":         "10.0.0.1/24",
				}}})
			},

			want: incusapi.Network{NetworkPut: incusapi.NetworkPut{Config: map[string]string{
				"bgp.peers.a.password": api.Redacted,
				"ipv4.address":         "10.0.0.1/24",
			}}},
		},
		{
			name: "network integration OVN client key",
			run: func() any {
				return networkIntegrationWithoutSecrets(incusapi.NetworkIntegration{NetworkIntegrationPut: incusapi.NetworkIntegrationPut{Config: map[string]string{
					"ovn.client_key":  "-----BEGIN EC PRIVATE KEY-----",
					"ovn.client_cert": "-----BEGIN CERTIFICATE-----",
				}}})
			},

			want: incusapi.NetworkIntegration{NetworkIntegrationPut: incusapi.NetworkIntegrationPut{Config: map[string]string{
				"ovn.client_key":  api.Redacted,
				"ovn.client_cert": "-----BEGIN CERTIFICATE-----",
			}}},
		},
		{
			name: "network zone TSIG key",
			run: func() any {
				return networkZoneWithoutSecrets(incusapi.NetworkZone{NetworkZonePut: incusapi.NetworkZonePut{Config: map[string]string{
					"peers.ns1.key":     "secret",
					"peers.ns1.address": "10.0.0.2",
				}}})
			},

			want: incusapi.NetworkZone{NetworkZonePut: incusapi.NetworkZonePut{Config: map[string]string{
				"peers.ns1.key":     api.Redacted,
				"peers.ns1.address": "10.0.0.2",
			}}},
		},
		{
			name: "storage pool driver credentials",
			run: func() any {
				return storagePoolWithoutSecrets(incusapi.StoragePool{StoragePoolPut: incusapi.StoragePoolPut{Config: map[string]string{
					"truenas.api_key":         "secret",
					"powerflex.user.password": "secret",
					"pure.api.token":          "secret",
					"size":                    "10GiB",
				}}})
			},

			want: incusapi.StoragePool{StoragePoolPut: incusapi.StoragePoolPut{Config: map[string]string{
				"truenas.api_key":         api.Redacted,
				"powerflex.user.password": api.Redacted,
				"pure.api.token":          api.Redacted,
				"size":                    "10GiB",
			}}},
		},
		{
			name: "storage bucket keys",
			run: func() any {
				return storageBucketWithoutSecrets(incusapi.StorageBucketFull{
					StorageBucket: incusapi.StorageBucket{StorageBucketPut: incusapi.StorageBucketPut{Config: map[string]string{
						"size": "1GiB",
					}}},
					Keys: []incusapi.StorageBucketKey{
						{Name: "admin", StorageBucketKeyPut: incusapi.StorageBucketKeyPut{Role: "admin", AccessKey: "access", SecretKey: "secret"}},
					},
				})
			},

			want: incusapi.StorageBucketFull{
				StorageBucket: incusapi.StorageBucket{StorageBucketPut: incusapi.StorageBucketPut{Config: map[string]string{
					"size": "1GiB",
				}}},
				Keys: []incusapi.StorageBucketKey{
					{Name: "admin", StorageBucketKeyPut: incusapi.StorageBucketKeyPut{Role: "admin", AccessKey: "access", SecretKey: api.Redacted}},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := tc.run()

			// Assert
			require.Equal(t, tc.want, got, "Only the secrets are replaced")
		})
	}
}

func Test_storageBucketWithoutSecrets_keepsOriginal(t *testing.T) {
	t.Parallel()

	// Setup
	bucket := incusapi.StorageBucketFull{
		Keys: []incusapi.StorageBucketKey{{StorageBucketKeyPut: incusapi.StorageBucketKeyPut{SecretKey: "secret"}}},
	}

	// Run test
	_ = storageBucketWithoutSecrets(bucket)

	// Assert
	require.Equal(t, "secret", bucket.Keys[0].SecretKey, "The original keeps its secrets")
}

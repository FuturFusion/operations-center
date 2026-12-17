package api_test

import (
	"testing"

	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/shared/api"
)

func osDataWithSecrets(secret string) api.OSData {
	return api.OSData{
		Network: incusosapi.SystemNetwork{
			Config: &incusosapi.SystemNetworkConfig{
				Interfaces: []incusosapi.SystemNetworkInterface{
					{Name: "eth0", Ethernet: &incusosapi.SystemNetworkEthernet{WakeOnLANPassword: secret}},
					{Name: "eth1"},
				},
				Bonds: []incusosapi.SystemNetworkBond{
					{Name: "bond0", Ethernet: &incusosapi.SystemNetworkEthernet{WakeOnLANPassword: secret}},
				},
				Wireguard: []incusosapi.SystemNetworkWireguard{
					{
						Name:       "wg0",
						PrivateKey: secret,
						Peers: []incusosapi.SystemNetworkWireguardPeer{
							{PublicKey: "public", PresharedKey: secret},
						},
					},
				},
				Proxy: &incusosapi.SystemNetworkProxy{
					Servers: map[string]incusosapi.SystemNetworkProxyServer{
						"proxy": {Host: "proxy.example.com", Username: "user", Password: secret},
					},
				},
			},
		},
		Security: incusosapi.SystemSecurity{
			Config: incusosapi.SystemSecurityConfig{
				EncryptionRecoveryKeys: []string{secret},
			},
			State: incusosapi.SystemSecurityState{
				EncryptionRecoveryKeysRetrieved: true,
				DriveRecoveryKeys:               map[string]string{"sda": secret},
				PoolRecoveryKeys:                map[string]string{"local": secret},
			},
		},
	}
}

func TestOSData_Redacted(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		osData api.OSData

		want api.OSData
	}{
		{
			name:   "secrets set",
			osData: osDataWithSecrets("secret"),

			want: osDataWithSecrets(api.Redacted),
		},
		{
			name:   "no network config",
			osData: api.OSData{},

			want: api.OSData{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := tc.osData.Redacted()

			// Assert
			require.Equal(t, tc.want, got, "Only the secrets are replaced")
		})
	}
}

func TestOSData_Redacted_keepsOriginal(t *testing.T) {
	t.Parallel()

	// Setup
	osData := osDataWithSecrets("secret")

	// Run test
	_ = osData.Redacted()

	// Assert
	require.Equal(t, osDataWithSecrets("secret"), osData, "The original keeps its secrets")
}

func TestValidateSystemNetworkNotRedacted(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		network api.ServerSystemNetwork

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:    "secrets set",
			network: osDataWithSecrets("secret").Network,

			assertErr: require.NoError,
		},
		{
			name:    "no network config",
			network: api.ServerSystemNetwork{},

			assertErr: require.NoError,
		},
		{
			name:    "every secret is the placeholder",
			network: osDataWithSecrets(api.Redacted).Network,

			assertErr: require.Error,
		},
		{
			name: "Wake-on-LAN password of an interface is the placeholder",
			network: networkWithSecretsExcept(func(config *incusosapi.SystemNetworkConfig) {
				config.Interfaces[0].Ethernet.WakeOnLANPassword = api.Redacted
			}),

			assertErr: require.Error,
		},
		{
			name: "Wake-on-LAN password of a bond is the placeholder",
			network: networkWithSecretsExcept(func(config *incusosapi.SystemNetworkConfig) {
				config.Bonds[0].Ethernet.WakeOnLANPassword = api.Redacted
			}),

			assertErr: require.Error,
		},
		{
			name: "WireGuard private key is the placeholder",
			network: networkWithSecretsExcept(func(config *incusosapi.SystemNetworkConfig) {
				config.Wireguard[0].PrivateKey = api.Redacted
			}),

			assertErr: require.Error,
		},
		{
			name: "WireGuard pre-shared key is the placeholder",
			network: networkWithSecretsExcept(func(config *incusosapi.SystemNetworkConfig) {
				config.Wireguard[0].Peers[0].PresharedKey = api.Redacted
			}),

			assertErr: require.Error,
		},
		{
			name: "proxy password is the placeholder",
			network: networkWithSecretsExcept(func(config *incusosapi.SystemNetworkConfig) {
				config.Proxy.Servers["proxy"] = incusosapi.SystemNetworkProxyServer{Host: "proxy.example.com", Username: "user", Password: api.Redacted}
			}),

			assertErr: require.Error,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			err := api.ValidateSystemNetworkNotRedacted(tc.network)

			// Assert
			tc.assertErr(t, err, "A configuration with the placeholder as a secret is rejected")
		})
	}
}

// networkWithSecretsExcept returns a network configuration with every secret
// set, changed by change.
func networkWithSecretsExcept(change func(config *incusosapi.SystemNetworkConfig)) api.ServerSystemNetwork {
	network := osDataWithSecrets("secret").Network
	change(network.Config)

	return network
}

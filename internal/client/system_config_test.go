package client_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	incustls "github.com/lxc/incus/v7/shared/tls"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/client"
	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/security/signature/signaturetest"
	"github.com/FuturFusion/operations-center/internal/util/testing/certs"
	"github.com/FuturFusion/operations-center/shared/api"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

func Test_GetSystemNetworkConfig(t *testing.T) {
	d := daemonSetup(t)

	networkConfig, _, err := d.socketClient.GetSystemNetworkConfig(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, networkConfig.OperationsCenterAddress)
	require.NotEmpty(t, networkConfig.RestServerAddress)

	_, _, err = d.unauthorizedHTTPClient.GetSystemNetworkConfig(t.Context())
	require.ErrorIs(t, err, domain.ErrNotAuthenticated)
}

// Test_UpdateSystemNetworkConfig only covers the rejected updates. Applying a
// new network configuration rebinds the listener of the running daemon.
func Test_UpdateSystemNetworkConfig(t *testing.T) {
	d := daemonSetup(t)

	currentConfig, _, err := d.socketClient.GetSystemNetworkConfig(t.Context())
	require.NoError(t, err)

	tests := []struct {
		name   string
		client client.OperationsCenterClient

		networkConfig system.NetworkPut

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:   "error - not authorized",
			client: d.unauthorizedHTTPClient,

			networkConfig: system.NetworkPut{NetworkLocalPut: currentConfig.NetworkLocalPut, NetworkGlobalPut: currentConfig.NetworkGlobalPut},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrNotAuthenticated)
			},
		},
		{
			name:   "error - validation, rest server address is not an address",
			client: d.socketClient,

			networkConfig: system.NetworkPut{
				NetworkLocalPut: system.NetworkLocalPut{
					RestServerAddress: "not-an-address",
				},
				NetworkGlobalPut: currentConfig.NetworkGlobalPut,
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `"not-an-address" is not a valid IP address`)
			},
		},
		{
			name:   "error - validation, rest server address without valid ip",
			client: d.socketClient,

			networkConfig: system.NetworkPut{
				NetworkLocalPut: system.NetworkLocalPut{
					RestServerAddress: "not-an-ip:8443",
				},
				NetworkGlobalPut: currentConfig.NetworkGlobalPut,
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `"not-an-ip" is not a valid IP address`)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.client.UpdateSystemNetworkConfig(t.Context(), tc.networkConfig, "")

			tc.assertErr(t, err)
		})
	}

	// The network configuration is unchanged.
	unchangedConfig, _, err := d.socketClient.GetSystemNetworkConfig(t.Context())
	require.NoError(t, err)
	require.Equal(t, currentConfig, unchangedConfig)
}

func Test_GetSystemSecurityConfig(t *testing.T) {
	d := daemonSetup(t)

	securityConfig, _, err := d.socketClient.GetSystemSecurityConfig(t.Context())
	require.NoError(t, err)
	require.Len(t, securityConfig.TrustedTLSClientCertFingerprints, 1)

	_, _, err = d.unauthorizedHTTPClient.GetSystemSecurityConfig(t.Context())
	require.ErrorIs(t, err, domain.ErrNotAuthenticated)
}

// Test_UpdateSystemSecurityConfig only covers the rejected updates. Applying a
// new security configuration would revoke the trust into the client
// certificate used by the tests.
func Test_UpdateSystemSecurityConfig(t *testing.T) {
	d := daemonSetup(t)

	currentConfig, _, err := d.socketClient.GetSystemSecurityConfig(t.Context())
	require.NoError(t, err)

	err = d.unauthorizedHTTPClient.UpdateSystemSecurityConfig(t.Context(), currentConfig.SecurityPut, "")
	require.ErrorIs(t, err, domain.ErrNotAuthenticated)

	securityConfig := currentConfig.SecurityPut
	securityConfig.TrustedTLSClientCertificates = []string{"not a PEM encoded certificate"}

	err = d.socketClient.UpdateSystemSecurityConfig(t.Context(), securityConfig, "")
	require.Error(t, err)

	// The security configuration is unchanged.
	unchangedConfig, _, err := d.socketClient.GetSystemSecurityConfig(t.Context())
	require.NoError(t, err)
	require.Equal(t, currentConfig, unchangedConfig)
}

func Test_GetSystemSettingsConfig(t *testing.T) {
	d := daemonSetup(t)

	settingsConfig, _, err := d.socketClient.GetSystemSettingsConfig(t.Context())
	require.NoError(t, err)
	require.Empty(t, settingsConfig.ServerRegistrationScriptlet)

	_, _, err = d.unauthorizedHTTPClient.GetSystemSettingsConfig(t.Context())
	require.ErrorIs(t, err, domain.ErrNotAuthenticated)
}

func Test_UpdateSystemSettingsConfig(t *testing.T) {
	d := daemonSetup(t)

	tests := []struct {
		name   string
		client client.OperationsCenterClient

		settingsConfig system.SettingsLocalPut

		assertErr  require.ErrorAssertionFunc
		assertFunc func(t *testing.T)
	}{
		{
			name:   "success",
			client: d.socketClient,

			settingsConfig: system.SettingsLocalPut{
				LogLevel: "DEBUG",
			},

			assertErr: require.NoError,
			assertFunc: func(t *testing.T) {
				t.Helper()

				settingsConfig, _, err := d.socketClient.GetSystemSettingsConfig(t.Context())
				require.NoError(t, err)
				require.Equal(t, "DEBUG", settingsConfig.LogLevel)
			},
		},
		{
			name:   "error - not authorized",
			client: d.unauthorizedHTTPClient,

			settingsConfig: system.SettingsLocalPut{
				LogLevel: "INFO",
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrNotAuthenticated)
			},
			assertFunc: noop,
		},
		{
			name:   "success - log levels per component",
			client: d.socketClient,

			settingsConfig: system.SettingsLocalPut{
				// A level less verbose than the default keeps the rest of the
				// test suite quiet.
				LogLevels: map[string]string{"provisioning": "ERROR"},
			},

			assertErr: require.NoError,
			assertFunc: func(t *testing.T) {
				t.Helper()

				settingsConfig, _, err := d.socketClient.GetSystemSettingsConfig(t.Context())
				require.NoError(t, err)
				require.Equal(t, map[string]string{"provisioning": "ERROR"}, settingsConfig.LogLevels)

				require.NoError(t, d.socketClient.UpdateSystemSettingsConfig(t.Context(), system.SettingsPut{}, ""))
			},
		},
		{
			name:   "error - validation, invalid log level",
			client: d.socketClient,

			settingsConfig: system.SettingsLocalPut{
				LogLevel: "not-a-log-level",
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Log level "not-a-log-level" is invalid`)
			},
			assertFunc: noop,
		},
		{
			name:   "error - validation, invalid component name",
			client: d.socketClient,

			settingsConfig: system.SettingsLocalPut{
				LogLevels: map[string]string{"Provisioning": "DEBUG"},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Component "Provisioning" is invalid`)
			},
			assertFunc: noop,
		},
		{
			name:   "error - validation, unknown component",
			client: d.socketClient,

			settingsConfig: system.SettingsLocalPut{
				LogLevels: map[string]string{"provisionning": "DEBUG"},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `unknown components "provisionning"`)
			},
			assertFunc: noop,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.client.UpdateSystemSettingsConfig(t.Context(), system.SettingsPut{SettingsLocalPut: tc.settingsConfig}, "")

			tc.assertErr(t, err)
			tc.assertFunc(t)
		})
	}
}

func Test_GetSystemUpdatesConfig(t *testing.T) {
	d := daemonSetup(t)

	updatesConfig, _, err := d.socketClient.GetSystemUpdatesConfig(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, updatesConfig.Source)
	require.Equal(t, defaultChannelName, updatesConfig.UpdatesDefaultChannel)
	require.Equal(t, defaultChannelName, updatesConfig.ServerDefaultChannel)

	_, _, err = d.unauthorizedHTTPClient.GetSystemUpdatesConfig(t.Context())
	require.ErrorIs(t, err, domain.ErrNotAuthenticated)
}

func Test_UpdateSystemUpdatesConfig(t *testing.T) {
	d := daemonSetup(t)

	// A change of the updates source configuration triggers a connection test.
	// Serve the index locally. The test must not depend on the upstream server.
	caCert, cert, key := signaturetest.GenerateCertChain(t)
	signedIndex := signaturetest.SignContent(t, cert, key, []byte(`{"format":"1.0","updates":[]}`))

	updatesSource := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/index.sjson" {
			http.NotFound(w, r)
			return
		}

		_, _ = w.Write(signedIndex)
	}))
	t.Cleanup(updatesSource.Close)

	currentConfig, _, err := d.socketClient.GetSystemUpdatesConfig(t.Context())
	require.NoError(t, err)

	baseConfig := currentConfig.UpdatesPut
	baseConfig.Source = updatesSource.URL
	baseConfig.SignatureVerificationRootCA = string(caCert)

	tests := []struct {
		name   string
		client client.OperationsCenterClient

		updatesConfig system.UpdatesPut

		assertErr  require.ErrorAssertionFunc
		assertFunc func(t *testing.T)
	}{
		{
			name:   "success",
			client: d.socketClient,

			updatesConfig: func() system.UpdatesPut {
				cfg := baseConfig
				cfg.FilterExpression = `"stable" in upstream_channels`
				cfg.ImageServerAuthenticationByQueryParam = true

				return cfg
			}(),

			assertErr: require.NoError,
			assertFunc: func(t *testing.T) {
				t.Helper()

				updatesConfig, _, err := d.socketClient.GetSystemUpdatesConfig(t.Context())
				require.NoError(t, err)
				require.Equal(t, updatesSource.URL, updatesConfig.Source)
				require.Equal(t, `"stable" in upstream_channels`, updatesConfig.FilterExpression)
				require.True(t, updatesConfig.ImageServerAuthenticationByQueryParam)
			},
		},
		{
			name:   "error - not authorized",
			client: d.unauthorizedHTTPClient,

			updatesConfig: baseConfig,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrNotAuthenticated)
			},
			assertFunc: noop,
		},
		{
			name:   "error - validation, unknown default channel",
			client: d.socketClient,

			updatesConfig: func() system.UpdatesPut {
				cfg := baseConfig
				cfg.UpdatesDefaultChannel = "unknown"

				return cfg
			}(),

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `"updates.updates_default_channel"`)
			},
			assertFunc: noop,
		},
		{
			name:   "error - validation, invalid filter expression",
			client: d.socketClient,

			updatesConfig: func() system.UpdatesPut {
				cfg := baseConfig
				cfg.FilterExpression = "this is not a valid expression"

				return cfg
			}(),

			assertErr:  require.Error,
			assertFunc: noop,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.client.UpdateSystemUpdatesConfig(t.Context(), tc.updatesConfig, "")

			tc.assertErr(t, err)
			tc.assertFunc(t)
		})
	}
}

func Test_GetSystemCertificate(t *testing.T) {
	d := daemonSetup(t)

	certificate, err := d.socketClient.GetSystemCertificate(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, certificate.Certificate)
	require.NotEmpty(t, certificate.Fingerprint)
	require.False(t, certificate.NotBefore.IsZero())
	require.False(t, certificate.NotAfter.IsZero())

	_, err = d.unauthorizedHTTPClient.GetSystemCertificate(t.Context())
	require.ErrorIs(t, err, domain.ErrNotAuthenticated)
}

// Test_SetSystemCertificate uses a dedicated daemon, because it replaces the
// server certificate, which invalidates the certificate pinned by the HTTPS
// clients.
func Test_SetSystemCertificate(t *testing.T) {
	d := daemonSetup(t)

	_, intermediatePEM, leafPEM, leafKeyPEM := certs.GenerateChain(t)

	err := d.unauthorizedHTTPClient.SetSystemCertificate(t.Context(), system.CertificatePost{
		Certificate: string(leafPEM),
		Key:         string(leafKeyPEM),
	})
	require.ErrorIs(t, err, domain.ErrNotAuthenticated)

	err = d.socketClient.SetSystemCertificate(t.Context(), system.CertificatePost{
		Certificate: "not a PEM encoded certificate",
		Key:         string(leafKeyPEM),
	})
	require.ErrorContains(t, err, "Failed to validate key pair")

	// The certificate chain has to be provided leaf first.
	err = d.socketClient.SetSystemCertificate(t.Context(), system.CertificatePost{
		Certificate: string(intermediatePEM) + string(leafPEM),
		Key:         string(leafKeyPEM),
	})
	require.Error(t, err)

	previousCertificate, err := d.socketClient.GetSystemCertificate(t.Context())
	require.NoError(t, err)

	err = d.socketClient.SetSystemCertificate(t.Context(), system.CertificatePost{
		Certificate: string(leafPEM) + string(intermediatePEM),
		Key:         string(leafKeyPEM),
	})
	require.NoError(t, err)

	newCertificate, err := d.socketClient.GetSystemCertificate(t.Context())
	require.NoError(t, err)
	require.NotEqual(t, previousCertificate.Fingerprint, newCertificate.Fingerprint)
	require.Equal(t, "CN=localhost,O=Linux Containers", newCertificate.Subject)
}

func Test_SystemClusterConfig(t *testing.T) {
	d := daemonSetup(t)

	_, _, err := d.unauthorizedHTTPClient.GetSystemClusterConfig(t.Context())
	require.ErrorIs(t, err, domain.ErrNotAuthenticated)

	clusterConfig, etag, err := d.socketClient.GetSystemClusterConfig(t.Context())
	require.NoError(t, err)
	require.Equal(t, 20, clusterConfig.OfflineThresholdSeconds)

	err = d.socketClient.UpdateSystemClusterConfig(t.Context(), system.ClusterPut{OfflineThresholdSeconds: 10}, etag)
	require.ErrorContains(t, err, `"cluster.offline_threshold_seconds" must be greater than 10`)

	err = d.socketClient.UpdateSystemClusterConfig(t.Context(), system.ClusterPut{OfflineThresholdSeconds: 30}, etag)
	require.NoError(t, err)

	clusterConfig, _, err = d.socketClient.GetSystemClusterConfig(t.Context())
	require.NoError(t, err)
	require.Equal(t, 30, clusterConfig.OfflineThresholdSeconds)

	// The ETag read before the change is stale.
	err = d.socketClient.UpdateSystemClusterConfig(t.Context(), system.ClusterPut{OfflineThresholdSeconds: 40}, etag)
	require.ErrorIs(t, err, domain.ErrPreconditionFailed)
}

// Test_RenewSystemCertificate does not cover an actual renewal, that requires a
// reachable ACME server.
func Test_RenewSystemCertificate(t *testing.T) {
	d := daemonSetup(t)

	err := d.unauthorizedHTTPClient.RenewSystemCertificate(t.Context())
	require.ErrorIs(t, err, domain.ErrNotAuthenticated)

	previousCertificate, err := d.socketClient.GetSystemCertificate(t.Context())
	require.NoError(t, err)

	// With ACME disabled, which is the default, the renewal is a no-op and the
	// server certificate is left untouched.
	err = d.socketClient.RenewSystemCertificate(t.Context())
	require.NoError(t, err)

	currentCertificate, err := d.socketClient.GetSystemCertificate(t.Context())
	require.NoError(t, err)
	require.Equal(t, previousCertificate.Fingerprint, currentCertificate.Fingerprint)
}

func Test_CleanSystemCache(t *testing.T) {
	d := daemonSetup(t)

	err := d.unauthorizedHTTPClient.CleanSystemCache(t.Context())
	require.ErrorIs(t, err, domain.ErrNotAuthenticated)

	err = d.socketClient.CleanSystemCache(t.Context())
	require.NoError(t, err)
}

func Test_SystemBackupRestore(t *testing.T) {
	d := daemonSetup(t)

	err := os.WriteFile(filepath.Join(d.varDir, config.ConfigFilename), nil, 0o600)
	require.NoError(t, err)

	err = incustls.FindOrGenCert(filepath.Join(d.varDir, config.ClientCertificateFilename), filepath.Join(d.varDir, config.ClientKeyFilename), true, false)
	require.NoError(t, err)

	_, err = d.unauthorizedHTTPClient.GetSystemBackup(t.Context(), system.BackupPost{})
	require.ErrorIs(t, err, domain.ErrNotAuthenticated)

	rc, err := d.socketClient.GetSystemBackup(t.Context(), system.BackupPost{})
	require.NoError(t, err)

	backup, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())

	err = d.unauthorizedHTTPClient.RestoreSystemBackup(t.Context(), bytes.NewReader(backup))
	require.ErrorIs(t, err, domain.ErrNotAuthenticated)

	err = d.socketClient.RestoreSystemBackup(t.Context(), bytes.NewBufferString("not a backup"))
	var serverErr *client.ServerError
	require.ErrorAs(t, err, &serverErr)
	require.Equal(t, api.ErrorReasonInvalidArgument, serverErr.Reason)

	err = d.socketClient.RestoreSystemBackup(t.Context(), bytes.NewReader(backup))
	require.NoError(t, err)
}

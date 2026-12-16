package config

import (
	"context"
	"log/slog"
	"testing"

	"github.com/maniartech/signals"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/environment/mock"
	"github.com/FuturFusion/operations-center/internal/lifecycle"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/metrics"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
	"github.com/FuturFusion/operations-center/internal/util/testing/testcert"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

func Test_notify_smoke(t *testing.T) {
	InitTest(t, &mock.EnvironmentMock{HasIncusOSStateDirFunc: func() bool { return false }, ClusteredFunc: func() bool { return false }}, nil)

	var (
		acmeEmits    int
		networkEmits []string
	)

	lifecycle.SecurityACMEUpdateSignal.AddListener(func(_ context.Context, _ system.SecurityACME) {
		acmeEmits++
	}, t.Name())
	defer lifecycle.SecurityACMEUpdateSignal.RemoveListener(t.Name())

	lifecycle.NetworkUpdateSignal.AddListener(func(_ context.Context, n system.NetworkLocal) {
		networkEmits = append(networkEmits, n.RestServerAddress)
	}, t.Name())
	defer lifecycle.NetworkUpdateSignal.RemoveListener(t.Name())

	// Partial ACME payload: challenge/address/ca_url are filled by normalize.
	put := system.SecurityPut{
		ACME: system.SecurityACME{
			Domain:   "example.com",
			Email:    "admin@example.com",
			AgreeTOS: true,
		},
		TrustedTLSClientCertFingerprints: []string{"fingerprint"},
	}

	require.NoError(t, UpdateSecurity(t.Context(), put))
	require.Equal(t, 1, acmeEmits)

	// Repeating the exact same request must not look like an ACME change.
	require.NoError(t, UpdateSecurity(t.Context(), put))
	require.Equal(t, 1, acmeEmits, "identical security PUT triggered an ACME renewal")

	require.NoError(t, UpdateLocalNetwork(t.Context(), system.NetworkLocalPut{
		RestServerAddress: "0.0.0.0",
	}))
	require.Equal(t, []string{"0.0.0.0:8443"}, networkEmits, "listeners got the un-normalized address")

	// Re-submitting the network config applies it again, so an operator can
	// recover a listener which failed to pick up the previous update.
	require.NoError(t, UpdateLocalNetwork(t.Context(), system.NetworkLocalPut{
		RestServerAddress: "0.0.0.0:8443",
	}))
	require.Len(t, networkEmits, 2)

	// An update of an unrelated section must leave the network alone.
	require.NoError(t, UpdateLocalSettings(t.Context(), system.SettingsLocalPut{
		LogLevel: "DEBUG",
	}))
	require.Len(t, networkEmits, 2, "an unrelated update disturbed the network config")
}

func Test_notify_componentLogLevels(t *testing.T) {
	InitTest(t, &mock.EnvironmentMock{HasIncusOSStateDirFunc: func() bool { return false }, ClusteredFunc: func() bool { return false }}, nil)

	logBuf := &log.SyncBuffer{}

	require.NoError(t, logger.InitLogger(logBuf, "", false, false, true))

	t.Cleanup(func() {
		require.NoError(t, logger.InitLogger(logBuf, "", false, false, true), "the log levels must not leak into other tests")
	})

	ctx := logger.ContextWithComponent(t.Context(), "provisioning.server_repo")

	slog.DebugContext(ctx, "before update")
	require.Empty(t, logBuf.String(), "the default log level WARN suppresses debug records")

	require.NoError(t, UpdateLocalSettings(t.Context(), system.SettingsLocalPut{
		LogLevels: map[string]string{"provisioning": "DEBUG"},
	}))

	slog.DebugContext(ctx, "after update")
	require.Contains(t, logBuf.String(), "after update", "the log level configured for a parent component was not applied")

	require.NoError(t, UpdateLocalSettings(t.Context(), system.SettingsLocalPut{}))

	logBuf.Reset()
	slog.DebugContext(ctx, "after reset")
	require.Empty(t, logBuf.String(), "removing the per component log level did not take effect")
}

func Test_notify_metricsComponents(t *testing.T) {
	tests := []struct {
		name     string
		setup    func(t *testing.T)
		settings system.SettingsLocalPut

		want bool
	}{
		{
			name: "enabled by parent component",
			setup: func(t *testing.T) {
				t.Helper()

				metrics.Apply(false, nil)
			},
			settings: system.SettingsLocalPut{
				MetricsEnabled:    true,
				MetricsComponents: []string{"test"},
			},

			want: true,
		},
		{
			name: "component not listed",
			setup: func(t *testing.T) {
				t.Helper()

				metrics.Apply(true, []string{"test"})
			},
			settings: system.SettingsLocalPut{
				MetricsEnabled:    true,
				MetricsComponents: []string{"other"},
			},

			want: false,
		},
		{
			name: "metrics disabled",
			setup: func(t *testing.T) {
				t.Helper()

				metrics.Apply(true, []string{"test"})
			},
			settings: system.SettingsLocalPut{
				MetricsEnabled:    false,
				MetricsComponents: []string{"test"},
			},

			want: false,
		},
		{
			name: "only enabled changes to true",
			setup: func(t *testing.T) {
				t.Helper()

				err := UpdateLocalSettings(t.Context(), system.SettingsLocalPut{
					MetricsEnabled:    false,
					MetricsComponents: []string{"test"},
				})
				require.NoError(t, err)
			},
			settings: system.SettingsLocalPut{
				MetricsEnabled:    true,
				MetricsComponents: []string{"test"},
			},

			want: true,
		},
		{
			name: "only enabled changes to false",
			setup: func(t *testing.T) {
				t.Helper()

				err := UpdateLocalSettings(t.Context(), system.SettingsLocalPut{
					MetricsEnabled:    true,
					MetricsComponents: []string{"test"},
				})
				require.NoError(t, err)
			},
			settings: system.SettingsLocalPut{
				MetricsEnabled:    false,
				MetricsComponents: []string{"test"},
			},

			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			InitTest(t, &mock.EnvironmentMock{HasIncusOSStateDirFunc: func() bool { return false }, ClusteredFunc: func() bool { return false }}, nil)

			component := metrics.RegisterComponent("test.notify_metrics_components")

			t.Cleanup(func() { metrics.Apply(false, nil) })

			tc.setup(t)
			require.NotEqual(t, tc.want, component.Enabled(), "the test starts in the opposite state")

			// Run test
			err := UpdateLocalSettings(t.Context(), tc.settings)

			// Assert
			require.NoError(t, err)
			require.Equal(t, tc.want, component.Enabled())
		})
	}
}

func Test_notify_securityUpdate(t *testing.T) {
	tests := []struct {
		name     string
		initial  system.SecurityPut
		security system.SecurityPut

		wantMetricsFingerprints []string
		wantMetricsCertificates []string
	}{
		{
			name:    "add metrics only certificate fingerprint",
			initial: system.SecurityPut{},
			security: system.SecurityPut{
				TrustedTLSMetricsClientCertFingerprints: []string{testFingerprint},
			},

			wantMetricsFingerprints: []string{testFingerprint},
			wantMetricsCertificates: []string{},
		},
		{
			name: "remove metrics only certificate fingerprint",
			initial: system.SecurityPut{
				TrustedTLSMetricsClientCertFingerprints: []string{testFingerprint},
			},
			security: system.SecurityPut{},

			wantMetricsFingerprints: []string{},
			wantMetricsCertificates: []string{},
		},
		{
			name:    "add metrics only certificate",
			initial: system.SecurityPut{},
			security: system.SecurityPut{
				TrustedTLSMetricsClientCertificates: []string{testcert.ClientCertificate},
			},

			wantMetricsFingerprints: []string{},
			wantMetricsCertificates: []string{testcert.ClientCertificate},
		},
		{
			name: "remove metrics only certificate",
			initial: system.SecurityPut{
				TrustedTLSMetricsClientCertificates: []string{testcert.ClientCertificate},
			},
			security: system.SecurityPut{},

			wantMetricsFingerprints: []string{},
			wantMetricsCertificates: []string{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			InitTest(t, &mock.EnvironmentMock{HasIncusOSStateDirFunc: func() bool { return false }}, nil)

			err := UpdateSecurity(t.Context(), tc.initial)
			require.NoError(t, err, "the initial security config must be accepted")

			var emits []system.Security

			lifecycle.SecurityUpdateSignal.AddListener(func(_ context.Context, security system.Security) {
				emits = append(emits, security)
			}, t.Name())
			t.Cleanup(func() { lifecycle.SecurityUpdateSignal.RemoveListener(t.Name()) })

			// Run test
			err = UpdateSecurity(t.Context(), tc.security)

			// Assert
			require.NoError(t, err, "the changed security config must be accepted")
			require.Len(t, emits, 1, "a change of the metrics only certificates must rebuild the authenticators")
			require.ElementsMatch(t, tc.wantMetricsFingerprints, emits[0].TrustedTLSMetricsClientCertFingerprints, "listeners get the committed fingerprints")
			require.ElementsMatch(t, tc.wantMetricsCertificates, emits[0].TrustedTLSMetricsClientCertificates, "listeners get the committed certificates")
		})
	}
}

func Test_notify_loadSharedACME(t *testing.T) {
	acme := system.SecurityACME{
		Domain:   "example.com",
		Email:    "admin@example.com",
		AgreeTOS: true,
	}

	tests := []struct {
		name string
		run  func(t *testing.T, stored SharedConfig) error

		wantACMEEmits     int
		wantSecurityEmits int
	}{
		{
			name: "load of a stored ACME config",
			run: func(t *testing.T, stored SharedConfig) error {
				t.Helper()

				return LoadShared(t.Context(), stored, changePersister{})
			},

			wantACMEEmits:     0,
			wantSecurityEmits: 1,
		},
		{
			name: "update of the ACME config after the load",
			run: func(t *testing.T, stored SharedConfig) error {
				t.Helper()

				err := LoadShared(t.Context(), ProvisionalShared(), changePersister{})
				require.NoError(t, err, "the provisional config must load")

				return UpdateSecurity(t.Context(), system.SecurityPut{
					ACME:                             acme,
					TrustedTLSClientCertFingerprints: stored.Security.TrustedTLSClientCertFingerprints,
				})
			},

			wantACMEEmits:     1,
			wantSecurityEmits: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			InitTest(t, &mock.EnvironmentMock{HasIncusOSStateDirFunc: func() bool { return false }, ClusteredFunc: func() bool { return false }}, nil)

			stored := ProvisionalShared()
			stored.Security.ACME = acme
			stored.Security.TrustedTLSClientCertFingerprints = []string{testFingerprint}

			var acmeEmits, securityEmits int

			lifecycle.SecurityACMEUpdateSignal.AddListener(func(_ context.Context, _ system.SecurityACME) {
				acmeEmits++
			}, t.Name())
			t.Cleanup(func() { lifecycle.SecurityACMEUpdateSignal.RemoveListener(t.Name()) })

			lifecycle.SecurityUpdateSignal.AddListener(func(_ context.Context, _ system.Security) {
				securityEmits++
			}, t.Name())
			t.Cleanup(func() { lifecycle.SecurityUpdateSignal.RemoveListener(t.Name()) })

			// Run test
			err := tc.run(t, stored)

			// Assert
			require.NoError(t, err)
			require.Equal(t, tc.wantACMEEmits, acmeEmits, "expect an ACME renewal only for an update of the ACME config")
			require.Equal(t, tc.wantSecurityEmits, securityEmits, "expect the security listeners to get the changed config")
		})
	}
}

// changePersister stores a change as given and has no other cluster members to publish it to.
type changePersister struct{}

func (changePersister) PersistSharedConfig(_ context.Context, change SharedChange) (SharedConfig, SharedConfig, error) {
	return change.cfg, SharedConfig{}, nil
}

func (changePersister) PublishSharedConfig(context.Context, SharedChange, SharedConfig) error {
	return nil
}

func Test_notifyShared_reapply(t *testing.T) {
	tests := []struct {
		name      string
		updated   section
		oldDomain string

		wantEmits map[string]int
		wantMsg   string
	}{
		{
			name:      "changed without differences",
			updated:   sectionChanged,
			oldDomain: "example.com",

			wantEmits: map[string]int{"network": 0, "security": 0, "proxies": 0, "acme": 0, "settings": 0, "updates": 0, "cluster": 0},
			wantMsg:   "a change without differences notifies no section",
		},
		{
			name:      "reapply without differences",
			updated:   sectionReapply,
			oldDomain: "example.com",

			wantEmits: map[string]int{"network": 1, "security": 1, "proxies": 1, "acme": 0, "settings": 1, "updates": 1, "cluster": 1},
			wantMsg:   "reapply notifies every section except an unchanged ACME config",
		},
		{
			name:      "reapply of a changed ACME config",
			updated:   sectionReapply,
			oldDomain: "old.example.com",

			wantEmits: map[string]int{"network": 1, "security": 1, "proxies": 1, "acme": 1, "settings": 1, "updates": 1, "cluster": 1},
			wantMsg:   "reapply notifies a changed ACME config, so the leader renews the certificate",
		},
		{
			name:      "changed ACME config",
			updated:   sectionChanged,
			oldDomain: "old.example.com",

			wantEmits: map[string]int{"network": 0, "security": 0, "proxies": 0, "acme": 1, "settings": 0, "updates": 0, "cluster": 0},
			wantMsg:   "a change notifies only the changed ACME config",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			emits := map[string]int{"network": 0, "security": 0, "proxies": 0, "acme": 0, "settings": 0, "updates": 0, "cluster": 0}
			count := func(name string) func() {
				return func() { emits[name]++ }
			}

			addListener(t, lifecycle.SharedNetworkUpdateSignal, count("network"))
			addListener(t, lifecycle.SecurityUpdateSignal, count("security"))
			addListener(t, lifecycle.SecurityTrustedHTTPSProxiesUpdateSignal, count("proxies"))
			addListener(t, lifecycle.SecurityACMEUpdateSignal, count("acme"))
			addListener(t, lifecycle.SharedSettingsUpdateSignal, count("settings"))
			addListener(t, lifecycle.UpdatesUpdateSignal, count("updates"))
			addListener(t, lifecycle.SharedClusterUpdateSignal, count("cluster"))

			oldCfg := ProvisionalShared()
			oldCfg.Security.ACME.Domain = tc.oldDomain

			newCfg := ProvisionalShared()
			newCfg.Security.ACME.Domain = "example.com"

			// Run test
			err := notifyShared(t.Context(), tc.updated, oldCfg, newCfg)

			// Assert
			require.NoError(t, err)
			require.Equal(t, tc.wantEmits, emits, tc.wantMsg)
		})
	}
}

// addListener counts the emits of signal for the duration of the test.
func addListener[T any](t *testing.T, signal *signals.SyncSignal[T], count func()) {
	t.Helper()

	signal.AddListener(func(context.Context, T) { count() }, t.Name())
	t.Cleanup(func() { signal.RemoveListener(t.Name()) })
}

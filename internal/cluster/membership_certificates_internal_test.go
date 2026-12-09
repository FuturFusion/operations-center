package cluster

import (
	"context"
	"crypto/tls"
	"testing"

	cowsqltls "github.com/cowsql/go-cowsql/cluster/tls"
	incustls "github.com/lxc/incus/v7/shared/tls"
	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	envMock "github.com/FuturFusion/operations-center/internal/environment/mock"
	systemAdapterMock "github.com/FuturFusion/operations-center/internal/system/adapter/mock"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/fsroot"
	"github.com/FuturFusion/operations-center/internal/warning"
	warningMock "github.com/FuturFusion/operations-center/internal/warning/mock"
	"github.com/FuturFusion/operations-center/shared/api"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

// Not parallel, since it changes the global configuration.
func TestMembership_prepareServerCertificate_acme(t *testing.T) {
	enabledACME := system.SecurityACME{
		Domain:    "oc.example.com",
		Email:     "admin@example.com",
		CAURL:     "http://127.0.0.1:1/directory",
		Challenge: system.ACMEChallengeHTTP,
		Address:   ":80",
		AgreeTOS:  true,
	}

	acmeCertPEM, acmeKeyPEM, err := incustls.GenerateMemCert(false, true)
	require.NoError(t, err)

	tests := []struct {
		name string
		acme system.SecurityACME

		acmeCertificate *system.CertificatePost
		acmeErr         error

		wantACMECalls  []system.SecurityACME
		assertWarnings func(t *testing.T, emitted []warning.Warning)
		assertPending  func(t *testing.T, pending cowsqltls.CertInfo)
	}{
		{
			name: "ACME not configured",
			acme: system.SecurityACME{},

			acmeCertificate: nil,
			acmeErr:         nil,

			wantACMECalls: nil,
			assertWarnings: func(t *testing.T, emitted []warning.Warning) {
				t.Helper()
				require.Empty(t, emitted, "no warning without ACME")
			},
			assertPending: func(t *testing.T, pending cowsqltls.CertInfo) {
				t.Helper()
				require.Nil(t, pending, "no pending cluster certificate without ACME")
			},
		},
		{
			name: "ACME request succeeds",
			acme: enabledACME,

			acmeCertificate: &system.CertificatePost{Certificate: string(acmeCertPEM), Key: string(acmeKeyPEM)},
			acmeErr:         nil,

			wantACMECalls: []system.SecurityACME{enabledACME},
			assertWarnings: func(t *testing.T, emitted []warning.Warning) {
				t.Helper()
				require.Empty(t, emitted, "no warning if the ACME request succeeds")
			},
			assertPending: func(t *testing.T, pending cowsqltls.CertInfo) {
				t.Helper()

				wantKeyPair, err := tls.X509KeyPair(acmeCertPEM, acmeKeyPEM)
				require.NoError(t, err)
				require.NotNil(t, pending, "the ACME certificate becomes the pending cluster certificate")
				require.Equal(t, wantKeyPair.Certificate, pending.KeyPair().Certificate, "the pending cluster certificate is the ACME certificate")
			},
		},
		{
			name: "ACME request fails",
			acme: enabledACME,

			acmeCertificate: nil,
			acmeErr:         boom.Error,

			wantACMECalls: []system.SecurityACME{enabledACME},
			assertWarnings: func(t *testing.T, emitted []warning.Warning) {
				t.Helper()
				require.Len(t, emitted, 1, "the self-signed fallback is reported as a warning")
				require.Equal(t, api.WarningTypeACMECertificateUpdateFailed, emitted[0].Type)
				scope := api.WarningScope{Scope: emitted[0].Scope, EntityType: emitted[0].EntityType, Entity: emitted[0].Entity}
				require.Equal(t, warning.ScopeACMECertificateUpdate, scope)
			},
			assertPending: func(t *testing.T, pending cowsqltls.CertInfo) {
				t.Helper()
				require.Nil(t, pending, "no pending cluster certificate if the ACME request fails")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			dir := t.TempDir()
			env := &envMock.EnvironmentMock{
				VarDirFunc:             func() string { return dir },
				CacheDirFunc:           func() string { return dir },
				HasIncusOSStateDirFunc: func() bool { return false },
				ClusteredFunc:          func() bool { return false },
			}

			config.InitTest(t, env, nil)

			security := config.GetSecurity().SecurityPut
			security.ACME = tc.acme
			require.NoError(t, config.UpdateSecurity(t.Context(), security))

			varRoot := fsroot.Open(t, dir)
			oldCert, err := FindOrGenCertInfo(varRoot, config.ServerCertificateFilename, config.ServerKeyFilename)
			require.NoError(t, err)

			acmePort := &systemAdapterMock.ACMEPortMock{
				RequestCertificateFunc: func(ctx context.Context, cfg system.SecurityACME) (*system.CertificatePost, error) {
					return tc.acmeCertificate, tc.acmeErr
				},
			}

			var emitted []warning.Warning
			m := &membership{
				acme:    acmePort,
				varRoot: varRoot,
				warnings: &warningMock.WarningServiceMock{
					EmitFunc: func(ctx context.Context, w warning.Warning) {
						emitted = append(emitted, w)
					},
				},
			}

			m.serverCert.Store(oldCert)

			certPEM, keyPEM, err := incustls.GenerateMemCert(false, true)
			require.NoError(t, err)

			// Run test
			revert, err := m.prepareServerCertificate(t.Context(), true, certPEM, keyPEM)

			// Assert
			require.NoError(t, err, "the server certificate is prepared")
			require.NotNil(t, revert, "a revert function is returned")
			require.NotEqual(t, oldCert.Fingerprint(), m.serverCert.Load().Fingerprint(), "the server certificate is replaced")

			var gotACMECalls []system.SecurityACME
			for _, call := range acmePort.RequestCertificateCalls() {
				gotACMECalls = append(gotACMECalls, call.Cfg)
			}

			require.Equal(t, tc.wantACMECalls, gotACMECalls, "the ACME port is called with the configured settings")
			tc.assertWarnings(t, emitted)
			tc.assertPending(t, m.takePendingClusterCertificate())
		})
	}
}

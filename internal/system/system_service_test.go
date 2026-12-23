package system_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	incustls "github.com/lxc/incus/v7/shared/tls"
	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	envMock "github.com/FuturFusion/operations-center/internal/environment/mock"
	"github.com/FuturFusion/operations-center/internal/lifecycle"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/system"
	adapterMock "github.com/FuturFusion/operations-center/internal/system/adapter/mock"
	"github.com/FuturFusion/operations-center/internal/system/mock"
	repoMock "github.com/FuturFusion/operations-center/internal/system/repo/mock"
	"github.com/FuturFusion/operations-center/internal/util/certificate"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/certs"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
	testingnet "github.com/FuturFusion/operations-center/internal/util/testing/net"
	"github.com/FuturFusion/operations-center/internal/util/testing/queue"
	"github.com/FuturFusion/operations-center/internal/util/testing/testcert"
	"github.com/FuturFusion/operations-center/shared/api"
	systemapi "github.com/FuturFusion/operations-center/shared/api/system"
)

func TestSystemService_GetCertificate(t *testing.T) {
	t.Parallel()

	certPEM, _, err := incustls.GenerateMemCert(false, false)
	require.NoError(t, err)

	certFingerprint, err := incustls.CertFingerprintStr(string(certPEM))
	require.NoError(t, err)

	cert, err := certificate.Decode(certPEM)
	require.NoError(t, err)

	tests := []struct {
		name                        string
		certificateFileIn           []byte
		repoGetServerCertificateErr error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:              "success",
			certificateFileIn: certPEM,

			assertErr: require.NoError,
		},
		{
			name:                        "error - certificateRepo.GetServerCertificate",
			repoGetServerCertificateErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:              "error - invalid certificate",
			certificateFileIn: []byte("invalid"),

			assertErr: require.Error,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			certificateRepo := &repoMock.CertificateRepoMock{
				GetServerCertificateFunc: func(ctx context.Context) ([]byte, error) {
					return tc.certificateFileIn, tc.repoGetServerCertificateErr
				},
			}

			systemSvc := system.NewSystemService(nil, nil, nil, certificateRepo, nil)

			// Execute test
			gotCertificate, err := systemSvc.GetCertificate(context.Background())

			// Assert results
			tc.assertErr(t, err)
			if err != nil {
				return
			}

			require.Equal(t, string(certPEM), gotCertificate.Certificate)
			require.Equal(t, certFingerprint, gotCertificate.Fingerprint)
			require.Equal(t, cert.Subject.String(), gotCertificate.Subject)
			require.Equal(t, cert.Issuer.String(), gotCertificate.Issuer)
			require.Equal(t, cert.NotAfter, gotCertificate.NotAfter)
		})
	}
}

func TestSystemService_UpdateCertificate(t *testing.T) {
	currentCertPEM, currentKeyPEM, err := incustls.GenerateMemCert(true, false)
	require.NoError(t, err)

	currentCertFingerprint, err := incustls.CertFingerprintStr(string(currentCertPEM))
	require.NoError(t, err)

	certPEM, keyPEM, err := incustls.GenerateMemCert(true, false)
	require.NoError(t, err)

	certFingerprint, err := incustls.CertFingerprintStr(string(certPEM))
	require.NoError(t, err)

	rootPEM, intermediatePEM, leafPEM, leafKeyPEM := certs.GenerateChain(t)

	leafFingerprint, err := incustls.CertFingerprintStr(string(leafPEM))
	require.NoError(t, err)

	chainPEM := string(leafPEM) + string(intermediatePEM)

	_, _, otherLeafPEM, _ := certs.GenerateChain(t)

	operationsCenterServer := provisioning.Server{
		Name: "operations-center",
		Type: api.ServerTypeOperationsCenter,
	}

	pinnedProviderConfig := func() provisioning.ServerSystemProvider {
		return incusosapi.SystemProvider{
			Config: incusosapi.SystemProviderConfig{
				Config: map[string]string{
					"server_certificate": "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----",
				},
			},
		}
	}

	tests := []struct {
		name                        string
		setupKeyPair                func(t *testing.T, keyPair *testKeyPair)
		repoGetServerKeyPairErr     error
		repoUpdateServerKeyPair     func(keyPair *testKeyPair, certificatePEM []byte, keyPEM []byte) error
		certPEM                     string
		keyPEM                      string
		serverGetAllWithFilter      provisioning.Servers
		serverGetAllWithFilterErr   error
		serverGetAll                provisioning.Servers
		serverGetAllErr             error
		serverGetSystemProvider     []queue.Item[provisioning.ServerSystemProvider]
		serverUpdateSystemProvider  []queue.Item[struct{}]
		serverRestartApplicationErr error
		clustered                   bool

		assertErr                       require.ErrorAssertionFunc
		assertLog                       log.MatcherFunc
		wantServerCertificateUpdateEmit []queue.Item[string]
		wantProviderCertificate         string
		wantCertificate                 string
		wantKey                         string
		wantRestarted                   []string
	}{
		{
			name: "success - no registered servers except for self-registered operations-center",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(certPEM),
			keyPEM:                  string(keyPEM),
			serverGetAllWithFilter:  provisioning.Servers{operationsCenterServer},
			serverGetAll:            provisioning.Servers{operationsCenterServer},

			assertErr: require.NoError,
			assertLog: log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{
				{
					Value: certFingerprint,
				},
			},
			wantCertificate: string(certPEM),
			wantKey:         string(keyPEM),
		},
		{
			name: "success - self-registered operations-center with openfga",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(certPEM),
			keyPEM:                  string(keyPEM),
			serverGetAllWithFilter: provisioning.Servers{
				{
					Name:        "operations-center",
					Type:        api.ServerTypeOperationsCenter,
					Certificate: new(string(currentCertPEM)),
					VersionData: api.ServerVersionData{
						Applications: []api.ApplicationVersionData{
							{
								Name: "openfga",
							},
						},
					},
				},
			},
			serverGetAll: provisioning.Servers{operationsCenterServer},

			assertErr: require.NoError,
			assertLog: log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{
				{
					Value: certFingerprint,
				},
			},
			wantCertificate: string(certPEM),
			wantKey:         string(keyPEM),
			wantRestarted:   []string{"operations-center"},
		},
		{
			name: "success - deployed Operations Center is not restarted",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(certPEM),
			keyPEM:                  string(keyPEM),
			serverGetAllWithFilter: provisioning.Servers{
				{
					Name:        "operations-center",
					Type:        api.ServerTypeOperationsCenter,
					Certificate: new(string(currentCertPEM)),
				},
				{
					Name:        "deployed",
					Type:        api.ServerTypeOperationsCenter,
					Certificate: new(string(otherLeafPEM)),
					VersionData: api.ServerVersionData{
						Applications: []api.ApplicationVersionData{{Name: "openfga"}},
					},
				},
			},
			serverGetAll: provisioning.Servers{operationsCenterServer},

			assertErr: require.NoError,
			assertLog: log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{
				{
					Value: certFingerprint,
				},
			},
			wantCertificate: string(certPEM),
			wantKey:         string(keyPEM),
			wantRestarted:   []string{},
		},
		{
			name: "success - clustered - only cluster members are restarted",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(certPEM),
			keyPEM:                  string(keyPEM),
			clustered:               true,
			serverGetAllWithFilter: provisioning.Servers{
				{
					Name:        "one",
					Type:        api.ServerTypeOperationsCenter,
					Certificate: new("member-one"),
					VersionData: api.ServerVersionData{
						Applications: []api.ApplicationVersionData{{Name: "openfga"}},
					},
				},
				{
					Name:        "deployed",
					Type:        api.ServerTypeOperationsCenter,
					Certificate: new(string(otherLeafPEM)),
					VersionData: api.ServerVersionData{
						Applications: []api.ApplicationVersionData{{Name: "openfga"}},
					},
				},
			},

			assertErr: require.NoError,
			assertLog: log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{
				{
					Value: certFingerprint,
				},
			},
			wantCertificate: string(currentCertPEM),
			wantKey:         string(currentKeyPEM),
			wantRestarted:   []string{"one"},
		},
		{
			name: "success - no registered servers - same certificate",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(currentCertPEM),
			keyPEM:                  string(currentKeyPEM),

			assertErr:                       require.NoError,
			assertLog:                       log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{},
			wantCertificate:                 string(currentCertPEM),
			wantKey:                         string(currentKeyPEM),
		},
		{
			name: "success - with registered servers",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(certPEM),
			keyPEM:                  string(keyPEM),
			serverGetAllWithFilter:  provisioning.Servers{operationsCenterServer},
			serverGetAll: provisioning.Servers{
				{
					Name: "one",
					Type: api.ServerTypeIncus,
				},
				operationsCenterServer,
			},
			serverGetSystemProvider: []queue.Item[provisioning.ServerSystemProvider]{
				{
					Value: pinnedProviderConfig(),
				},
			},
			serverUpdateSystemProvider: []queue.Item[struct{}]{
				{},
			},

			assertErr: require.NoError,
			assertLog: log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{
				{
					Value: certFingerprint,
				},
			},
			wantCertificate: string(certPEM),
			wantKey:         string(keyPEM),
		},
		{
			name: "success - with registered servers - provider config without config map",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(certPEM),
			keyPEM:                  string(keyPEM),
			serverGetAllWithFilter:  provisioning.Servers{operationsCenterServer},
			serverGetAll: provisioning.Servers{
				{
					Name: "one",
					Type: api.ServerTypeIncus,
				},
			},
			serverGetSystemProvider: []queue.Item[provisioning.ServerSystemProvider]{
				{},
			},
			serverUpdateSystemProvider: []queue.Item[struct{}]{
				{},
			},

			assertErr: require.NoError,
			assertLog: log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{
				{
					Value: certFingerprint,
				},
			},
			wantCertificate: string(certPEM),
			wantKey:         string(keyPEM),
		},
		{
			name: "success - with registered servers - unregistered server is skipped",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(certPEM),
			keyPEM:                  string(keyPEM),
			serverGetAllWithFilter:  provisioning.Servers{operationsCenterServer},
			serverGetAll: provisioning.Servers{
				{
					Name:   "one",
					Type:   api.ServerTypeIncus,
					Status: api.ServerStatusUnregistered,
				},
			},

			assertErr: require.NoError,
			assertLog: log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{
				{
					Value: certFingerprint,
				},
			},
			wantCertificate: string(certPEM),
			wantKey:         string(keyPEM),
		},
		{
			name: "success - same leaf certificate with added intermediate",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()

				keyPair.certificatePEM = leafPEM
				keyPair.keyPEM = leafKeyPEM
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 chainPEM,
			keyPEM:                  string(leafKeyPEM),
			serverGetAllWithFilter:  provisioning.Servers{operationsCenterServer},
			serverGetAll:            provisioning.Servers{operationsCenterServer},

			assertErr: require.NoError,
			assertLog: log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{
				{
					Value: leafFingerprint,
				},
			},
			wantCertificate: chainPEM,
			wantKey:         string(leafKeyPEM),
		},
		{
			name: "success - with registered servers - serverSvc.GetAll fails",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(certPEM),
			keyPEM:                  string(keyPEM),
			serverGetAllWithFilter:  provisioning.Servers{operationsCenterServer},
			serverGetAllErr:         boom.Error,

			assertErr: require.NoError,
			assertLog: log.Contains("Failed to get servers for server certificate update, retry on next poll"),
			wantServerCertificateUpdateEmit: []queue.Item[string]{
				{
					Value: certFingerprint,
				},
			},
			wantCertificate: string(certPEM),
			wantKey:         string(keyPEM),
		},
		{
			name: "success - with registered servers - serverSvc.GetSystemProvider fails",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(certPEM),
			keyPEM:                  string(keyPEM),
			serverGetAllWithFilter:  provisioning.Servers{operationsCenterServer},
			serverGetAll: provisioning.Servers{
				{
					Name: "one",
					Type: api.ServerTypeIncus,
				},
			},
			serverGetSystemProvider: []queue.Item[provisioning.ServerSystemProvider]{
				{
					Err: boom.Error,
				},
			},

			assertErr: require.NoError,
			assertLog: log.Contains("Failed to get system provider for server certificate update, retry on next poll"),
			wantServerCertificateUpdateEmit: []queue.Item[string]{
				{
					Value: certFingerprint,
				},
			},
			wantCertificate: string(certPEM),
			wantKey:         string(keyPEM),
		},
		{
			name: "success - with registered servers - one of two servers fails, other one updated",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(certPEM),
			keyPEM:                  string(keyPEM),
			serverGetAllWithFilter:  provisioning.Servers{operationsCenterServer},
			serverGetAll: provisioning.Servers{
				{
					Name: "one",
					Type: api.ServerTypeIncus,
				},
				{
					Name: "two",
					Type: api.ServerTypeIncus,
				},
			},
			serverGetSystemProvider: []queue.Item[provisioning.ServerSystemProvider]{
				{
					Value: pinnedProviderConfig(),
				},
				{
					Value: pinnedProviderConfig(),
				},
			},
			serverUpdateSystemProvider: []queue.Item[struct{}]{
				{
					Err: boom.Error,
				},
				{},
			},

			assertErr: require.NoError,
			assertLog: log.Match(`Failed to update server certificate in system provider, retry on next poll.*server=one`),
			wantServerCertificateUpdateEmit: []queue.Item[string]{
				{
					Value: certFingerprint,
				},
			},
			wantCertificate: string(certPEM),
			wantKey:         string(keyPEM),
		},
		{
			name: "error - invalid certificate chain",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(leafPEM) + string(otherLeafPEM),
			keyPEM:                  string(leafKeyPEM),

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var validationErr domain.ErrValidation
				require.ErrorAs(tt, err, &validationErr)
				require.ErrorContains(tt, err, "Invalid certificate chain")
			},
			assertLog:                       log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{},
			wantCertificate:                 string(currentCertPEM),
			wantKey:                         string(currentKeyPEM),
		},
		{
			name: "error - duplicated issuer certificates",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(leafPEM) + string(intermediatePEM) + string(rootPEM) + string(intermediatePEM) + string(rootPEM),
			keyPEM:                  string(leafKeyPEM),

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var validationErr domain.ErrValidation
				require.ErrorAs(tt, err, &validationErr)
				require.ErrorContains(tt, err, "Invalid certificate chain")
			},
			assertLog:                       log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{},
			wantCertificate:                 string(currentCertPEM),
			wantKey:                         string(currentKeyPEM),
		},
		{
			name: "error - invalid certificate",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 "invalid-cert",
			keyPEM:                  "invalid-key",

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Failed to validate key pair")
			},
			assertLog:                       log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{},
			wantCertificate:                 string(currentCertPEM),
			wantKey:                         string(currentKeyPEM),
		},
		{
			name: "error - invalid current certificate",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()

				keyPair.keyPEM = keyPEM
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(certPEM),
			keyPEM:                  string(keyPEM),

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Failed to validate current key pair")
			},
			assertLog:                       log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{},
			wantCertificate:                 string(currentCertPEM),
			wantKey:                         string(keyPEM),
		},
		{
			name: "error - certificateRepo.GetServerKeyPair",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoGetServerKeyPairErr: boom.Error,
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(certPEM),
			keyPEM:                  string(keyPEM),

			assertErr:                       boom.ErrorIs,
			assertLog:                       log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{},
			wantCertificate:                 string(currentCertPEM),
			wantKey:                         string(currentKeyPEM),
		},
		{
			name: "error - certificateRepo.UpdateServerKeyPair - nothing written",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: failFirstUpdate(func(keyPair *testKeyPair, certificatePEM []byte, keyPEM []byte) {}),
			certPEM:                 string(certPEM),
			keyPEM:                  string(keyPEM),

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Failed to persist the server key pair")
				boom.ErrorIs(tt, err, a...)
			},
			assertLog:                       log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{},
			wantCertificate:                 string(currentCertPEM),
			wantKey:                         string(currentKeyPEM),
		},
		{
			name: "error - certificateRepo.UpdateServerKeyPair - only certificate written - certificate is restored",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: failFirstUpdate(func(keyPair *testKeyPair, certificatePEM []byte, keyPEM []byte) {
				keyPair.certificatePEM = certificatePEM
			}),
			certPEM: string(certPEM),
			keyPEM:  string(keyPEM),

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Failed to persist the server key pair")
				boom.ErrorIs(tt, err, a...)
			},
			assertLog:                       log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{},
			wantCertificate:                 string(currentCertPEM),
			wantKey:                         string(currentKeyPEM),
		},
		{
			name: "error - serverSvc.GetAllWithFilter",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair:   storeKeyPair,
			certPEM:                   string(certPEM),
			keyPEM:                    string(keyPEM),
			serverGetAllWithFilterErr: boom.Error,

			assertErr:                       boom.ErrorIs,
			assertLog:                       log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{},
			wantCertificate:                 string(currentCertPEM),
			wantKey:                         string(currentKeyPEM),
		},
		{
			name: "error - serverSvc.RestartApplication - on another cluster member",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(certPEM),
			keyPEM:                  string(keyPEM),
			clustered:               true,
			serverGetAllWithFilter: provisioning.Servers{
				{Name: "one", Type: api.ServerTypeOperationsCenter, Certificate: new("member-one")},
				{
					Name:        "two",
					Type:        api.ServerTypeOperationsCenter,
					Certificate: new("member-two"),
					VersionData: api.ServerVersionData{
						Applications: []api.ApplicationVersionData{{Name: "openfga"}},
					},
				},
			},
			serverRestartApplicationErr: boom.Error,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, boom.Error)
				require.ErrorContains(tt, err, `Failed to restart OpenFGA application on "two"`)
			},
			assertLog:                       log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{},
			wantCertificate:                 string(currentCertPEM),
			wantKey:                         string(currentKeyPEM),
		},
		{
			name: "error - serverSvc.RestartApplication",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(certPEM),
			keyPEM:                  string(keyPEM),
			serverGetAllWithFilter: provisioning.Servers{
				{
					Name:        "operations-center",
					Type:        api.ServerTypeOperationsCenter,
					Certificate: new(string(currentCertPEM)),
					VersionData: api.ServerVersionData{
						Applications: []api.ApplicationVersionData{
							{
								Name: "openfga",
							},
						},
					},
				},
			},
			serverRestartApplicationErr: boom.Error,

			assertErr:                       boom.ErrorIs,
			assertLog:                       log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{},
			wantCertificate:                 string(currentCertPEM),
			wantKey:                         string(currentKeyPEM),
		},
		{
			name: "error - ServerCertificateUpdateSignal",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(certPEM),
			keyPEM:                  string(keyPEM),
			serverGetAllWithFilter:  provisioning.Servers{operationsCenterServer},

			assertErr: boom.ErrorIs,
			assertLog: log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{
				{
					Err:   boom.Error,
					Value: certFingerprint,
				},
				{
					Value: currentCertFingerprint,
				},
			},
			wantCertificate: string(currentCertPEM),
			wantKey:         string(currentKeyPEM),
		},
		{
			name: "error - ServerCertificateUpdateSignal - revert error",
			setupKeyPair: func(t *testing.T, keyPair *testKeyPair) {
				t.Helper()
			},
			repoUpdateServerKeyPair: storeKeyPair,
			certPEM:                 string(certPEM),
			keyPEM:                  string(keyPEM),
			serverGetAllWithFilter:  provisioning.Servers{operationsCenterServer},

			assertErr: boom.ErrorIs,
			assertLog: log.EmptyWithIgnorePattern(log.IgnorePatternDebugLines),
			wantServerCertificateUpdateEmit: []queue.Item[string]{
				{
					Err:   fmt.Errorf("error"),
					Value: certFingerprint,
				},
				{
					Err:   boom.Error,
					Value: currentCertFingerprint,
				},
			},
			wantCertificate: string(currentCertPEM),
			wantKey:         string(currentKeyPEM),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			logBuf := &bytes.Buffer{}
			err := logger.InitLogger(logBuf, "", false, true, true)
			require.NoError(t, err)

			env := &envMock.EnvironmentMock{
				ClusteredFunc: func() bool { return tc.clustered },
				HasIncusOSStateDirFunc: func() bool {
					return true
				},
			}

			keyPair := testKeyPair{
				certificatePEM: currentCertPEM,
				keyPEM:         currentKeyPEM,
			}

			tc.setupKeyPair(t, &keyPair)

			certificateRepo := &repoMock.CertificateRepoMock{
				GetServerKeyPairFunc: func(ctx context.Context) ([]byte, []byte, error) {
					return keyPair.certificatePEM, keyPair.keyPEM, tc.repoGetServerKeyPairErr
				},
				UpdateServerKeyPairFunc: func(ctx context.Context, certificatePEM []byte, keyPEM []byte) error {
					return tc.repoUpdateServerKeyPair(&keyPair, certificatePEM, keyPEM)
				},
			}

			wantProviderCertificate := tc.wantProviderCertificate
			if wantProviderCertificate == "" {
				wantProviderCertificate = tc.certPEM
			}

			listenerID := uuid.New()
			lifecycle.ServerCertificateUpdateSignal.AddListenerWithErr(func(ctx context.Context, cert tls.Certificate) error {
				wantCertificateFingerprint, err := queue.Pop(t, &tc.wantServerCertificateUpdateEmit)

				certFingerprint := incustls.CertFingerprint(cert.Leaf)
				require.Equal(t, wantCertificateFingerprint, certFingerprint)

				return err
			}, listenerID.String())
			t.Cleanup(func() {
				lifecycle.ServerCertificateUpdateSignal.RemoveListener(listenerID.String())
			})

			restarted := []string{}
			serverSvc := &mock.ProvisioningServerServiceMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Servers, error) {
					return tc.serverGetAll, tc.serverGetAllErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return tc.serverGetAllWithFilter, tc.serverGetAllWithFilterErr
				},
				GetSystemProviderFunc: func(ctx context.Context, name string) (provisioning.ServerSystemProvider, error) {
					return queue.Pop(t, &tc.serverGetSystemProvider)
				},
				UpdateSystemProviderFunc: func(ctx context.Context, name string, providerConfig provisioning.ServerSystemProvider) error {
					require.Equal(t, wantProviderCertificate, providerConfig.Config.Config["server_certificate"])
					_, err := queue.Pop(t, &tc.serverUpdateSystemProvider)
					return err
				},
				RestartApplicationFunc: func(ctx context.Context, name, applicationName string) error {
					restarted = append(restarted, name)
					return tc.serverRestartApplicationErr
				},
			}

			systemSvc := system.NewSystemService(env, serverSvc, nil, certificateRepo, nil,
				system.WithClusterCertificateUpdater(func(ctx context.Context, certificatePEM string, keyPEM string) error {
					return nil
				}),
				system.WithClusterMemberCertificates(func(certificatePEM string) bool {
					return certificatePEM == "member-one" || certificatePEM == "member-two"
				}),
			)

			// Run test
			err = systemSvc.UpdateCertificate(context.Background(), tc.certPEM, tc.keyPEM)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)

			require.Empty(t, tc.serverGetSystemProvider)
			require.Empty(t, tc.serverUpdateSystemProvider)
			require.Empty(t, tc.wantServerCertificateUpdateEmit)

			if tc.wantRestarted != nil {
				require.Equal(t, tc.wantRestarted, restarted)
			}

			require.Equal(t, tc.wantCertificate, string(keyPair.certificatePEM), "Stored server certificate")
			require.Equal(t, tc.wantKey, string(keyPair.keyPEM), "Stored server key")
		})
	}
}

// testKeyPair holds the server certificate and key stored by the certificate repo mock.
type testKeyPair struct {
	certificatePEM []byte
	keyPEM         []byte
}

// storeKeyPair stores the certificate and the key successfully.
func storeKeyPair(keyPair *testKeyPair, certificatePEM []byte, keyPEM []byte) error {
	keyPair.certificatePEM = certificatePEM
	keyPair.keyPEM = keyPEM

	return nil
}

// failFirstUpdate applies partialWrite in the first call and fails. All further
// calls store the key pair, for example the revert.
func failFirstUpdate(partialWrite func(keyPair *testKeyPair, certificatePEM []byte, keyPEM []byte)) func(keyPair *testKeyPair, certificatePEM []byte, keyPEM []byte) error {
	failed := false

	return func(keyPair *testKeyPair, certificatePEM []byte, keyPEM []byte) error {
		if failed {
			return storeKeyPair(keyPair, certificatePEM, keyPEM)
		}

		failed = true
		partialWrite(keyPair, certificatePEM, keyPEM)

		return boom.Error
	}
}

func TestSystemService_TriggerCertificateRenew(t *testing.T) {
	now := time.Now()

	// 10 of 90 days passed. The renewal is not due before 80% of the validity.
	notDueCertPEM, notDueKeyPEM := certs.GenerateForDomain(t, "oc.example.com", now.Add(-10*24*time.Hour), now.Add(80*24*time.Hour))
	// 82 of 90 days passed. The renewal is due.
	dueCertPEM, dueKeyPEM := certs.GenerateForDomain(t, "oc.example.com", now.Add(-82*24*time.Hour), now.Add(8*24*time.Hour))
	otherDomainCertPEM, otherDomainKeyPEM := certs.GenerateForDomain(t, "other.example.com", now.Add(-10*24*time.Hour), now.Add(80*24*time.Hour))

	newCertPEM, newKeyPEM, err := incustls.GenerateMemCert(true, false)
	require.NoError(t, err)

	acmeEnabled := systemapi.SecurityACME{
		AgreeTOS: true,
		CAURL:    "https://acme.example.com/directory",
		Domain:   "oc.example.com",
		Email:    "admin@example.com",
	}

	newCert := &systemapi.CertificatePost{
		Certificate: string(newCertPEM),
		Key:         string(newKeyPEM),
	}

	tests := []struct {
		name                        string
		acmeCfg                     systemapi.SecurityACME
		force                       bool
		currentCertPEM              string
		currentKeyPEM               string
		repoGetServerCertificateErr error
		acmeRequestCertificate      *systemapi.CertificatePost
		acmeRequestCertificateErr   error
		serverGetAllWithFilterErr   error

		assertErr       require.ErrorAssertionFunc
		wantChanged     bool
		wantACMERequest bool
	}{
		{
			name:           "success - ACME disabled",
			acmeCfg:        systemapi.SecurityACME{},
			force:          true,
			currentCertPEM: dueCertPEM,
			currentKeyPEM:  dueKeyPEM,

			assertErr:       require.NoError,
			wantChanged:     false,
			wantACMERequest: false,
		},
		{
			name:           "success - not due for renewal",
			acmeCfg:        acmeEnabled,
			force:          false,
			currentCertPEM: notDueCertPEM,
			currentKeyPEM:  notDueKeyPEM,

			assertErr:       require.NoError,
			wantChanged:     false,
			wantACMERequest: false,
		},
		{
			name:                   "success - not due for renewal, but forced",
			acmeCfg:                acmeEnabled,
			force:                  true,
			currentCertPEM:         notDueCertPEM,
			currentKeyPEM:          notDueKeyPEM,
			acmeRequestCertificate: newCert,

			assertErr:       require.NoError,
			wantChanged:     true,
			wantACMERequest: true,
		},
		{
			name:                   "success - due for renewal",
			acmeCfg:                acmeEnabled,
			force:                  false,
			currentCertPEM:         dueCertPEM,
			currentKeyPEM:          dueKeyPEM,
			acmeRequestCertificate: newCert,

			assertErr:       require.NoError,
			wantChanged:     true,
			wantACMERequest: true,
		},
		{
			name:                   "success - domain mismatch",
			acmeCfg:                acmeEnabled,
			force:                  false,
			currentCertPEM:         otherDomainCertPEM,
			currentKeyPEM:          otherDomainKeyPEM,
			acmeRequestCertificate: newCert,

			assertErr:       require.NoError,
			wantChanged:     true,
			wantACMERequest: true,
		},
		{
			name:                        "error - certificateRepo.GetServerCertificate",
			acmeCfg:                     acmeEnabled,
			force:                       false,
			currentCertPEM:              dueCertPEM,
			currentKeyPEM:               dueKeyPEM,
			repoGetServerCertificateErr: boom.Error,

			assertErr:       boom.ErrorIs,
			wantChanged:     false,
			wantACMERequest: false,
		},
		{
			name:           "error - invalid current certificate",
			acmeCfg:        acmeEnabled,
			force:          false,
			currentCertPEM: "invalid",
			currentKeyPEM:  dueKeyPEM,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Failed to parse certificate", a...)
			},
			wantChanged:     false,
			wantACMERequest: false,
		},
		{
			name:                      "error - acme.RequestCertificate",
			acmeCfg:                   acmeEnabled,
			force:                     false,
			currentCertPEM:            dueCertPEM,
			currentKeyPEM:             dueKeyPEM,
			acmeRequestCertificateErr: boom.Error,

			assertErr:       boom.ErrorIs,
			wantChanged:     false,
			wantACMERequest: true,
		},
		{
			name:                      "error - update certificate",
			acmeCfg:                   acmeEnabled,
			force:                     false,
			currentCertPEM:            dueCertPEM,
			currentKeyPEM:             dueKeyPEM,
			acmeRequestCertificate:    newCert,
			serverGetAllWithFilterErr: boom.Error,

			assertErr:       boom.ErrorIs,
			wantChanged:     false,
			wantACMERequest: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			env := &envMock.EnvironmentMock{
				ClusteredFunc: func() bool { return false },
				HasIncusOSStateDirFunc: func() bool {
					return true
				},
			}

			config.InitTest(t, env, nil)
			security := config.GetSecurity().SecurityPut
			security.ACME = tc.acmeCfg
			err := config.UpdateSecurity(t.Context(), security)
			require.NoError(t, err)

			keyPair := testKeyPair{
				certificatePEM: []byte(tc.currentCertPEM),
				keyPEM:         []byte(tc.currentKeyPEM),
			}

			certificateRepo := &repoMock.CertificateRepoMock{
				GetServerCertificateFunc: func(ctx context.Context) ([]byte, error) {
					return keyPair.certificatePEM, tc.repoGetServerCertificateErr
				},
				GetServerKeyPairFunc: func(ctx context.Context) ([]byte, []byte, error) {
					return keyPair.certificatePEM, keyPair.keyPEM, nil
				},
				UpdateServerKeyPairFunc: func(ctx context.Context, certificatePEM []byte, keyPEM []byte) error {
					return storeKeyPair(&keyPair, certificatePEM, keyPEM)
				},
			}

			serverSvc := &mock.ProvisioningServerServiceMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Servers, error) {
					return nil, nil
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return provisioning.Servers{
						{
							Name: "operations-center",
							Type: api.ServerTypeOperationsCenter,
						},
					}, tc.serverGetAllWithFilterErr
				},
			}

			acmePort := &adapterMock.ACMEPortMock{
				RequestCertificateFunc: func(ctx context.Context, cfg systemapi.SecurityACME) (*systemapi.CertificatePost, error) {
					return tc.acmeRequestCertificate, tc.acmeRequestCertificateErr
				},
			}

			systemSvc := system.NewSystemService(env, serverSvc, nil, certificateRepo, acmePort)

			// Run test
			changed, err := systemSvc.TriggerCertificateRenew(t.Context(), tc.force)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantChanged, changed)
			require.Equal(t, tc.wantACMERequest, len(acmePort.RequestCertificateCalls()) == 1, "ACME request expectation")
		})
	}
}

func TestSystemService_TriggerCertificateRenew_membersOffline(t *testing.T) {
	certPEM, _, err := incustls.GenerateMemCert(true, false)
	require.NoError(t, err)

	tmpDir := t.TempDir()
	env := &envMock.EnvironmentMock{
		ClusteredFunc:          func() bool { return false },
		VarDirFunc:             func() string { return tmpDir },
		CacheDirFunc:           func() string { return tmpDir },
		HasIncusOSStateDirFunc: func() bool { return false },
	}

	config.InitTest(t, env, nil)

	security := config.GetSecurity().SecurityPut
	security.ACME = systemapi.SecurityACME{
		Domain:    "operations-center.example.org",
		Email:     "admin@example.org",
		CAURL:     "https://acme-v02.api.letsencrypt.org/directory",
		AgreeTOS:  true,
		Challenge: systemapi.ACMEChallengeHTTP,
		Address:   ":80",
	}
	require.NoError(t, config.UpdateSecurity(t.Context(), security))

	certificateRepo := &repoMock.CertificateRepoMock{
		GetServerCertificateFunc: func(ctx context.Context) ([]byte, error) {
			return certPEM, nil
		},
	}

	acmePort := &adapterMock.ACMEPortMock{}
	systemSvc := system.NewSystemService(env, nil, nil, certificateRepo, acmePort,
		system.WithClusterMembersOnlineCheck(func(ctx context.Context) error {
			return boom.Error
		}),
	)

	changed, err := systemSvc.TriggerCertificateRenew(t.Context(), true)
	boom.ErrorIs(t, err)
	require.False(t, changed)
	require.Empty(t, acmePort.RequestCertificateCalls(), "ACME is not contacted while a cluster member is offline")
}

func TestSystemService_UpdateNetworkConfig(t *testing.T) {
	tests := []struct {
		name                       string
		networkConfig              systemapi.NetworkPut
		serverGetAll               provisioning.Servers
		serverGetAllErr            error
		serverGetSystemProvider    []queue.Item[provisioning.ServerSystemProvider]
		serverUpdateSystemProvider []queue.Item[struct{}]
		configSaveErr              error

		assertErr         require.ErrorAssertionFunc
		wantNetworkConfig systemapi.Network
	}{
		{
			name:          "success - empty",
			networkConfig: systemapi.NetworkPut{},

			assertErr:         require.NoError,
			wantNetworkConfig: systemapi.Network{},
		},
		{
			name: "success - OperationsCenterAddress change",
			networkConfig: systemapi.NetworkPut{
				NetworkLocalPut: systemapi.NetworkLocalPut{
					RestServerAddress: "192.168.1.200:8443",
				},
				NetworkGlobalPut: systemapi.NetworkGlobalPut{
					OperationsCenterAddress: "https://new:8443/",
				},
			},
			serverGetAll: provisioning.Servers{
				{
					Name: "one",
					Type: api.ServerTypeIncus,
				},
				{
					Name: "operations-center",
					Type: api.ServerTypeOperationsCenter,
				},
			},
			serverGetSystemProvider: []queue.Item[incusosapi.SystemProvider]{
				{
					Value: incusosapi.SystemProvider{
						Config: incusosapi.SystemProviderConfig{
							Config: map[string]string{
								"server_url": "https://one:8443/",
							},
						},
					},
				},
			},
			serverUpdateSystemProvider: []queue.Item[struct{}]{
				{},
			},

			assertErr: require.NoError,
			wantNetworkConfig: systemapi.Network{
				NetworkLocal: systemapi.NetworkLocal{
					NetworkLocalPut: systemapi.NetworkLocalPut{
						RestServerAddress: "192.168.1.200:8443",
					},
				},
				NetworkGlobal: systemapi.NetworkGlobal{
					NetworkGlobalPut: systemapi.NetworkGlobalPut{
						OperationsCenterAddress: "https://new:8443/",
					},
				},
			},
		},
		{
			name: "success - OperationsCenterAddress change - system provider config not initialized",
			networkConfig: systemapi.NetworkPut{
				NetworkLocalPut: systemapi.NetworkLocalPut{
					RestServerAddress: "192.168.1.200:8443",
				},
				NetworkGlobalPut: systemapi.NetworkGlobalPut{
					OperationsCenterAddress: "https://new:8443/",
				},
			},
			serverGetAll: provisioning.Servers{
				{
					Name: "one",
					Type: api.ServerTypeIncus,
				},
			},
			serverGetSystemProvider: []queue.Item[incusosapi.SystemProvider]{
				{
					Value: incusosapi.SystemProvider{},
				},
			},
			serverUpdateSystemProvider: []queue.Item[struct{}]{
				{},
			},

			assertErr: require.NoError,
			wantNetworkConfig: systemapi.Network{
				NetworkLocal: systemapi.NetworkLocal{
					NetworkLocalPut: systemapi.NetworkLocalPut{
						RestServerAddress: "192.168.1.200:8443",
					},
				},
				NetworkGlobal: systemapi.NetworkGlobal{
					NetworkGlobalPut: systemapi.NetworkGlobalPut{
						OperationsCenterAddress: "https://new:8443/",
					},
				},
			},
		},
		{
			name: "success - OperationsCenterAddress change - unregistered server skipped",
			networkConfig: systemapi.NetworkPut{
				NetworkLocalPut: systemapi.NetworkLocalPut{
					RestServerAddress: "192.168.1.200:8443",
				},
				NetworkGlobalPut: systemapi.NetworkGlobalPut{
					OperationsCenterAddress: "https://new:8443/",
				},
			},
			serverGetAll: provisioning.Servers{
				{
					Name: "one",
					Type: api.ServerTypeIncus,
				},
				{
					Name:   "two",
					Type:   api.ServerTypeIncus,
					Status: api.ServerStatusUnregistered,
				},
			},
			serverGetSystemProvider: []queue.Item[incusosapi.SystemProvider]{
				{
					Value: incusosapi.SystemProvider{
						Config: incusosapi.SystemProviderConfig{
							Config: map[string]string{
								"server_url": "https://one:8443/",
							},
						},
					},
				},
			},
			serverUpdateSystemProvider: []queue.Item[struct{}]{
				{},
			},

			assertErr: require.NoError,
			wantNetworkConfig: systemapi.Network{
				NetworkLocal: systemapi.NetworkLocal{
					NetworkLocalPut: systemapi.NetworkLocalPut{
						RestServerAddress: "192.168.1.200:8443",
					},
				},
				NetworkGlobal: systemapi.NetworkGlobal{
					NetworkGlobalPut: systemapi.NetworkGlobalPut{
						OperationsCenterAddress: "https://new:8443/",
					},
				},
			},
		},
		{
			name: "error - NetworkSetDefaults",
			networkConfig: systemapi.NetworkPut{
				NetworkLocalPut: systemapi.NetworkLocalPut{
					RestServerAddress: ":::", // invalid
				},
			},

			assertErr: require.Error,
		},
		{
			name: "error - validation",
			networkConfig: systemapi.NetworkPut{
				NetworkGlobalPut: systemapi.NetworkGlobalPut{
					OperationsCenterAddress: ":|\\", // invalid
				},
			},

			assertErr: require.Error,
		},
		{
			name:          "error - config.UpdateNetwork",
			networkConfig: systemapi.NetworkPut{},
			configSaveErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - OperationsCenterAddress change - repo.GetAll",
			networkConfig: systemapi.NetworkPut{
				NetworkLocalPut: systemapi.NetworkLocalPut{
					RestServerAddress: "192.168.1.200:8443",
				},
				NetworkGlobalPut: systemapi.NetworkGlobalPut{
					OperationsCenterAddress: "https://new:8443/",
				},
			},
			serverGetAllErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - OperationsCenterAddress change - server.GetSystemProvider",
			networkConfig: systemapi.NetworkPut{
				NetworkLocalPut: systemapi.NetworkLocalPut{
					RestServerAddress: "192.168.1.200:8443",
				},
				NetworkGlobalPut: systemapi.NetworkGlobalPut{
					OperationsCenterAddress: "https://new:8443/",
				},
			},
			serverGetAll: provisioning.Servers{
				{
					Name: "one",
					Type: api.ServerTypeIncus,
				},
			},
			serverGetSystemProvider: []queue.Item[provisioning.ServerSystemProvider]{
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - OperationsCenterAddress change - server.UpdateSystemProvider first",
			networkConfig: systemapi.NetworkPut{
				NetworkLocalPut: systemapi.NetworkLocalPut{
					RestServerAddress: "192.168.1.200:8443",
				},
				NetworkGlobalPut: systemapi.NetworkGlobalPut{
					OperationsCenterAddress: "https://new:8443/",
				},
			},
			serverGetAll: provisioning.Servers{
				{
					Name: "one",
					Type: api.ServerTypeIncus,
				},
			},
			serverGetSystemProvider: []queue.Item[incusosapi.SystemProvider]{
				{
					Value: incusosapi.SystemProvider{
						Config: incusosapi.SystemProviderConfig{
							Config: map[string]string{
								"server_url": "https://one:8443/",
							},
						},
					},
				},
			},
			serverUpdateSystemProvider: []queue.Item[struct{}]{
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - OperationsCenterAddress change - server.UpdateSystemProvider second - revert ok",
			networkConfig: systemapi.NetworkPut{
				NetworkLocalPut: systemapi.NetworkLocalPut{
					RestServerAddress: "192.168.1.200:8443",
				},
				NetworkGlobalPut: systemapi.NetworkGlobalPut{
					OperationsCenterAddress: "https://new:8443/",
				},
			},
			serverGetAll: provisioning.Servers{
				{
					Name: "one",
					Type: api.ServerTypeIncus,
				},
				{
					Name: "two",
					Type: api.ServerTypeIncus,
				},
			},
			serverGetSystemProvider: []queue.Item[incusosapi.SystemProvider]{
				{
					Value: incusosapi.SystemProvider{
						Config: incusosapi.SystemProviderConfig{
							Config: map[string]string{
								"server_url": "https://one:8443/",
							},
						},
					},
				},
				{
					Value: incusosapi.SystemProvider{
						Config: incusosapi.SystemProviderConfig{
							Config: map[string]string{
								"server_url": "https://one:8443/",
							},
						},
					},
				},
			},
			serverUpdateSystemProvider: []queue.Item[struct{}]{
				{},
				{
					Err: boom.Error,
				},
				{},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - OperationsCenterAddress change - server.UpdateSystemProvider second - revert error",
			networkConfig: systemapi.NetworkPut{
				NetworkLocalPut: systemapi.NetworkLocalPut{
					RestServerAddress: "192.168.1.200:8443",
				},
				NetworkGlobalPut: systemapi.NetworkGlobalPut{
					OperationsCenterAddress: "https://new:8443/",
				},
			},
			serverGetAll: provisioning.Servers{
				{
					Name: "one",
					Type: api.ServerTypeIncus,
				},
				{
					Name: "two",
					Type: api.ServerTypeIncus,
				},
			},
			serverGetSystemProvider: []queue.Item[incusosapi.SystemProvider]{
				{
					Value: incusosapi.SystemProvider{
						Config: incusosapi.SystemProviderConfig{
							Config: map[string]string{
								"server_url": "https://one:8443/",
							},
						},
					},
				},
				{
					Value: incusosapi.SystemProvider{
						Config: incusosapi.SystemProviderConfig{
							Config: map[string]string{
								"server_url": "https://one:8443/",
							},
						},
					},
				},
			},
			serverUpdateSystemProvider: []queue.Item[struct{}]{
				{},
				{
					Err: boom.Error,
				},
				{
					Err: boom.Error,
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				boom.ErrorIs(tt, err)
				require.ErrorContains(tt, err, `Failed to revert provider config of "one"`)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			env := &envMock.EnvironmentMock{
				ClusteredFunc: func() bool { return false },
				HasIncusOSStateDirFunc: func() bool {
					return false
				},
			}

			serverSvc := &mock.ProvisioningServerServiceMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Servers, error) {
					return tc.serverGetAll, tc.serverGetAllErr
				},
				GetSystemProviderFunc: func(ctx context.Context, name string) (provisioning.ServerSystemProvider, error) {
					return queue.Pop(t, &tc.serverGetSystemProvider)
				},
				UpdateSystemProviderFunc: func(ctx context.Context, name string, providerConfig provisioning.ServerSystemProvider) error {
					require.Equal(t, "https://new:8443/", providerConfig.Config.Config["server_url"])
					_, err := queue.Pop(t, &tc.serverUpdateSystemProvider)
					return err
				},
			}

			config.InitTest(t, env, tc.configSaveErr)
			// config.UpdateNetwork(t.Context(), tc.networkConfig)
			systemSvc := system.NewSystemService(nil, serverSvc, nil, nil, nil)

			// Run test
			err := systemSvc.UpdateNetworkConfig(t.Context(), tc.networkConfig)
			gotNetworkConfig := systemSvc.GetNetworkConfig(t.Context())

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantNetworkConfig, gotNetworkConfig)
			require.Empty(t, tc.serverGetSystemProvider)
			require.Empty(t, tc.serverUpdateSystemProvider)
		})
	}
}

func TestSystemService_GetNetworkConfig(t *testing.T) {
	tests := []struct {
		name string
	}{
		{
			name: "success",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			networkConfig := systemapi.Network{
				NetworkLocal: systemapi.NetworkLocal{
					NetworkLocalPut: systemapi.NetworkLocalPut{
						RestServerAddress: testingnet.LocalhostIP(t) + ":1234",
					},
				},
				NetworkGlobal: systemapi.NetworkGlobal{
					NetworkGlobalPut: systemapi.NetworkGlobalPut{
						OperationsCenterAddress: "https://someaddress:1234",
					},
				},
			}

			env := &envMock.EnvironmentMock{
				ClusteredFunc: func() bool { return false },
				HasIncusOSStateDirFunc: func() bool {
					return false
				},
			}

			config.InitTest(t, env, nil)
			err := config.UpdateLocalNetwork(t.Context(), networkConfig.NetworkLocalPut)
			require.NoError(t, err)

			err = config.UpdateNetwork(t.Context(), networkConfig.NetworkGlobalPut)
			require.NoError(t, err)

			systemSvc := system.NewSystemService(nil, nil, nil, nil, nil)

			// Run test
			gotNetworkConfig := systemSvc.GetNetworkConfig(t.Context())

			// Assert
			require.Equal(t, networkConfig, gotNetworkConfig)
		})
	}
}

func TestSystemService_UpdateSecurityConfig(t *testing.T) {
	tests := []struct {
		name           string
		securityConfig systemapi.Security

		assertErr          require.ErrorAssertionFunc
		wantSecurityConfig systemapi.Security
	}{
		{
			name: "success",
			securityConfig: systemapi.Security{
				SecurityPut: systemapi.SecurityPut{
					TrustedTLSClientCertFingerprints: []string{"foobar"},
				},
			},

			assertErr: require.NoError,
			wantSecurityConfig: systemapi.Security{
				SecurityPut: systemapi.SecurityPut{
					TrustedTLSClientCertFingerprints: []string{"foobar"},
				},
			},
		},
		{
			// The fingerprint derived from the certificate is not persisted, it is
			// only added to the trusted fingerprints in memory when the security
			// configuration is loaded.
			name: "success - trusted client certificate",
			securityConfig: systemapi.Security{
				SecurityPut: systemapi.SecurityPut{
					TrustedTLSClientCertificates: []string{testcert.ClientCertificate},
				},
			},

			assertErr: require.NoError,
			wantSecurityConfig: systemapi.Security{
				SecurityPut: systemapi.SecurityPut{
					TrustedTLSClientCertificates: []string{testcert.ClientCertificate},
				},
			},
		},
		{
			name: "success - trusted metrics client certificate",
			securityConfig: systemapi.Security{
				SecurityPut: systemapi.SecurityPut{
					TrustedTLSMetricsClientCertFingerprints: []string{testcert.SecondClientCertificateFingerprint},
					TrustedTLSMetricsClientCertificates:     []string{testcert.ClientCertificate},
				},
			},

			assertErr: require.NoError,
			wantSecurityConfig: systemapi.Security{
				SecurityPut: systemapi.SecurityPut{
					TrustedTLSMetricsClientCertFingerprints: []string{testcert.SecondClientCertificateFingerprint},
					TrustedTLSMetricsClientCertificates:     []string{testcert.ClientCertificate},
				},
			},
		},
		{
			name: "error - invalid trusted client certificate",
			securityConfig: systemapi.Security{
				SecurityPut: systemapi.SecurityPut{
					TrustedTLSClientCertificates: []string{"not a certificate"}, // invalid
				},
			},

			assertErr: require.Error,
			wantSecurityConfig: systemapi.Security{
				SecurityPut: systemapi.SecurityPut{
					TrustedTLSClientCertFingerprints:        []string{},
					TrustedTLSClientCertificates:            []string{},
					TrustedTLSMetricsClientCertFingerprints: []string{},
					TrustedTLSMetricsClientCertificates:     []string{},
					ACME: systemapi.SecurityACME{
						CAURL:               "https://acme-v02.api.letsencrypt.org/directory",
						Challenge:           "HTTP-01",
						Address:             ":80",
						ProviderEnvironment: []string{},
						ProviderResolvers:   []string{},
					},
				},
			},
		},
		{
			name: "error",
			securityConfig: systemapi.Security{
				SecurityPut: systemapi.SecurityPut{
					OIDC: systemapi.SecurityOIDC{
						Issuer: ":|\\", // invalid
					},
				},
			},

			assertErr: require.Error,
			wantSecurityConfig: systemapi.Security{
				SecurityPut: systemapi.SecurityPut{
					TrustedTLSClientCertFingerprints:        []string{},
					TrustedTLSClientCertificates:            []string{},
					TrustedTLSMetricsClientCertFingerprints: []string{},
					TrustedTLSMetricsClientCertificates:     []string{},
					ACME: systemapi.SecurityACME{
						CAURL:               "https://acme-v02.api.letsencrypt.org/directory",
						Challenge:           "HTTP-01",
						Address:             ":80",
						ProviderEnvironment: []string{},
						ProviderResolvers:   []string{},
					},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			env := &envMock.EnvironmentMock{
				ClusteredFunc: func() bool { return false },
				HasIncusOSStateDirFunc: func() bool {
					return false
				},
			}

			config.InitTest(t, env, nil)
			systemSvc := system.NewSystemService(nil, nil, nil, nil, nil)

			// Run test
			err := systemSvc.UpdateSecurityConfig(t.Context(), tc.securityConfig.SecurityPut)
			gotSecurityConfig := systemSvc.GetSecurityConfig(t.Context())

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantSecurityConfig, gotSecurityConfig)
		})
	}
}

func TestSystemService_UpdateSettingsConfig(t *testing.T) {
	tests := []struct {
		name           string
		securityConfig systemapi.SettingsPut

		assertErr          require.ErrorAssertionFunc
		wantSettingsConfig systemapi.Settings
	}{
		{
			name: "success",
			securityConfig: systemapi.SettingsPut{
				SettingsLocalPut: systemapi.SettingsLocalPut{
					LogLevel: "INFO",
				},
			},

			assertErr: require.NoError,
			wantSettingsConfig: systemapi.Settings{
				SettingsLocal: systemapi.SettingsLocal{
					SettingsLocalPut: systemapi.SettingsLocalPut{
						LogLevel: "INFO",
					},
				},
			},
		},
		{
			name: "error",
			securityConfig: systemapi.SettingsPut{
				SettingsLocalPut: systemapi.SettingsLocalPut{
					LogLevel: "invalid", // invalid log level
				},
			},

			assertErr: require.Error,
			wantSettingsConfig: systemapi.Settings{
				SettingsLocal: systemapi.SettingsLocal{
					SettingsLocalPut: systemapi.SettingsLocalPut{
						LogLevel:          "",
						MetricsEnabled:    true,
						MetricsComponents: []string{"runtime", "api", "daemon.task", "state"},
					},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			env := &envMock.EnvironmentMock{
				ClusteredFunc: func() bool { return false },
				HasIncusOSStateDirFunc: func() bool {
					return false
				},
			}

			config.InitTest(t, env, nil)
			systemSvc := system.NewSystemService(nil, nil, nil, nil, nil)

			// Run test
			err := systemSvc.UpdateSettingsConfig(t.Context(), tc.securityConfig)
			gotSettingsConfig := systemSvc.GetSettingsConfig(t.Context())

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantSettingsConfig, gotSettingsConfig)
		})
	}
}

type failingSharedPersister struct{}

func (failingSharedPersister) PersistSharedConfig(context.Context, config.SharedChange) (config.SharedConfig, config.SharedConfig, error) {
	return config.SharedConfig{}, config.SharedConfig{}, boom.Error
}

func (failingSharedPersister) PublishSharedConfig(context.Context, config.SharedChange, config.SharedConfig) error {
	return nil
}

func TestSystemService_UpdateSettingsConfig_sharedFails(t *testing.T) {
	env := &envMock.EnvironmentMock{
		ClusteredFunc:          func() bool { return false },
		HasIncusOSStateDirFunc: func() bool { return false },
	}

	config.InitTest(t, env, nil)
	err := config.LoadShared(t.Context(), config.ProvisionalShared(), failingSharedPersister{})
	require.NoError(t, err)

	systemSvc := system.NewSystemService(nil, nil, nil, nil, nil)
	before := systemSvc.GetSettingsConfig(t.Context())

	err = systemSvc.UpdateSettingsConfig(t.Context(), systemapi.SettingsPut{
		SettingsLocalPut:  systemapi.SettingsLocalPut{LogLevel: "INFO"},
		SettingsGlobalPut: systemapi.SettingsGlobalPut{ServerRegistrationScriptlet: "def server_registration(candidate): pass"},
	})
	boom.ErrorIs(t, err)

	// The local part is reverted as well.
	require.Equal(t, before, systemSvc.GetSettingsConfig(t.Context()))
}

func TestSystemService_UpdateUpdatesConfig(t *testing.T) {
	tests := []struct {
		name          string
		updatesConfig systemapi.Updates

		assertErr         require.ErrorAssertionFunc
		wantUpdatesConfig systemapi.Updates
	}{
		{
			name: "success",
			updatesConfig: systemapi.Updates{
				UpdatesPut: systemapi.UpdatesPut{
					Source: "https://somesource:443",
					SignatureVerificationRootCA: `-----BEGIN CERTIFICATE-----
MIIBxTCCAWugAwIBAgIUKFh7jSFs4OIymJR60kMDizaaUu0wCgYIKoZIzj0EAwMw
ODEbMBkGA1UEAwwSSW5jdXMgT1MgLSBSb290IEUxMRkwFwYDVQQKDBBMaW51eCBD
b250YWluZXJzMB4XDTI1MDYyNjA4MTA1NFoXDTQ1MDYyMTA4MTA1NFowODEbMBkG
A1UEAwwSSW5jdXMgT1MgLSBSb290IEUxMRkwFwYDVQQKDBBMaW51eCBDb250YWlu
ZXJzMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEkuL+o9TxVlcmn7rQjSQUPtVW
YhISgnMOWIMbg4sh0hWh5LJeH7mPA41I80TAR84O+rcnj/AtFG+O2dZgTK47UaNT
MFEwHQYDVR0OBBYEFERR7s37UYWIfjdauwuftLTUULcaMB8GA1UdIwQYMBaAFERR
7s37UYWIfjdauwuftLTUULcaMA8GA1UdEwEB/wQFMAMBAf8wCgYIKoZIzj0EAwMD
SAAwRQIhAId625vznH0/C9E/gLLRz5S95x3mZmqIHOQBFHRf2mLyAiB2kMK4Idcn
dzfuFuN/tMIqY355bBYk3m6/UAIK5Pum/Q==
-----END CERTIFICATE-----`,
					UpdatesDefaultChannel: "stable",
					ServerDefaultChannel:  "stable",
				},
			},

			assertErr: require.NoError,
			wantUpdatesConfig: systemapi.Updates{
				UpdatesPut: systemapi.UpdatesPut{
					Source: "https://somesource:443",
				},
			},
		},
		{
			name: "error",
			updatesConfig: systemapi.Updates{
				UpdatesPut: systemapi.UpdatesPut{
					Source: ":|\\", // invalid
				},
			},

			assertErr: require.Error,
			wantUpdatesConfig: systemapi.Updates{
				UpdatesPut: systemapi.UpdatesPut{
					// From default.yml
					Source: "https://images.linuxcontainers.org/os/",
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			env := &envMock.EnvironmentMock{
				ClusteredFunc: func() bool { return false },
				HasIncusOSStateDirFunc: func() bool {
					return false
				},
			}

			config.InitTest(t, env, nil)
			systemSvc := system.NewSystemService(nil, nil, nil, nil, nil)

			// Run test
			err := systemSvc.UpdateUpdatesConfig(t.Context(), tc.updatesConfig.UpdatesPut)
			gotUpdatesConfig := systemSvc.GetUpdatesConfig(t.Context())

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantUpdatesConfig.Source, gotUpdatesConfig.Source)
		})
	}
}

func TestSystemService_UpdateClusterConfig(t *testing.T) {
	tests := []struct {
		name          string
		clusterConfig systemapi.ClusterPut

		assertErr     require.ErrorAssertionFunc
		wantThreshold int
	}{
		{
			name:          "success",
			clusterConfig: systemapi.ClusterPut{OfflineThresholdSeconds: 30},

			assertErr:     require.NoError,
			wantThreshold: 30,
		},
		{
			name:          "error - threshold too low",
			clusterConfig: systemapi.ClusterPut{OfflineThresholdSeconds: 5},

			assertErr:     require.Error,
			wantThreshold: config.DefaultOfflineThresholdSeconds,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			env := &envMock.EnvironmentMock{
				ClusteredFunc:          func() bool { return false },
				HasIncusOSStateDirFunc: func() bool { return false },
			}

			config.InitTest(t, env, nil)
			systemSvc := system.NewSystemService(nil, nil, nil, nil, nil)

			// Run test
			err := systemSvc.UpdateClusterConfig(t.Context(), tc.clusterConfig)
			gotClusterConfig := systemSvc.GetClusterConfig(t.Context())

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantThreshold, gotClusterConfig.OfflineThresholdSeconds)
		})
	}
}

func TestSystemService_CleanCache(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                   string
		cacheRepoCleanupAllErr error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success",

			assertErr: require.NoError,
		},
		{
			name:                   "error - cacheRepo.CleanupAll",
			cacheRepoCleanupAllErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			cacheRepo := &repoMock.CacheRepoMock{
				CleanupAllFunc: func(ctx context.Context) error {
					return tc.cacheRepoCleanupAllErr
				},
			}

			systemSvc := system.NewSystemService(nil, nil, cacheRepo, nil, nil)

			// Run test
			err := systemSvc.CleanCache(t.Context())

			// Assert
			tc.assertErr(t, err)
		})
	}
}

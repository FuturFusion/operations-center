package middleware_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/middleware"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/mock"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestSlogDecorators_redactSecrets(t *testing.T) {
	t.Parallel()

	registrationToken := uuid.MustParse("b5e2c1a4-6f0d-4c39-9a53-0f1f6f3e7a11")

	mediaURL := "https://localhost/1.0/provisioning/tokens/" + registrationToken.String() + "/seeds/default"

	server := provisioning.Server{
		Name:              "server01",
		BMCConfig:         api.BMCConfig{Username: "admin", Password: "secret-bmc"},
		RegistrationToken: &registrationToken,
		BMCData:           api.BMCData{VirtualMedia: map[string]api.BMCVirtualMedia{"cd": {Image: mediaURL}}},
		StatusInternal: provisioning.ServerStatusInternal{
			Deployment: &provisioning.ServerDeployment{
				MediaURL:  mediaURL,
				LastError: "Failed to attach " + mediaURL,
			},
		},
		OSData: api.OSData{
			Security: incusosapi.SystemSecurity{
				State: incusosapi.SystemSecurityState{PoolRecoveryKeys: map[string]string{"local": "secret-pool"}},
			},
		},
	}

	// The log is truncated, so check the complete value of the server on its own.
	serverValue := logger.Redacted(server).LogValue().String()
	require.Contains(t, serverValue, "Failed to attach https://localhost/1.0/provisioning/tokens/[REDACTED]/seeds/default")
	require.NotContains(t, serverValue, registrationToken.String())
	require.NotContains(t, serverValue, "secret-")

	tests := []struct {
		name string
		call func(ctx context.Context) error

		wantLog   string
		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "FlasherPort - result",
			call: func(ctx context.Context) error {
				port := middleware.NewFlasherPortWithSlog(&mock.FlasherPortMock{
					GetProviderConfigFunc: func(_ context.Context, _ uuid.UUID) (*api.TokenProviderConfig, error) {
						return &api.TokenProviderConfig{
							SystemProviderConfig: incusosapi.SystemProviderConfig{
								Name:   "operations-center",
								Config: map[string]string{"server_token": "secret-token"},
							},
						}, nil
					},
				})

				_, err := port.GetProviderConfig(ctx, registrationToken)

				return err
			},

			wantLog:   "operations-center",
			assertErr: require.NoError,
		},
		{
			name: "FlasherPort - seed config",
			call: func(ctx context.Context) error {
				port := middleware.NewFlasherPortWithSlog(&mock.FlasherPortMock{
					SeedImageFingerprintIDFunc: func(_ context.Context, _ string, _ uuid.UUID, _ provisioning.TokenImageSeedConfigs) (string, error) {
						return "", nil
					},
				})

				seedConfig := provisioning.TokenImageSeedConfigs{}
				seedConfig.Security.Version = "seed-version"
				seedConfig.Security.EncryptionRecoveryKeys = []string{"secret-recovery"}

				_, err := port.SeedImageFingerprintID(ctx, "", registrationToken, seedConfig)

				return err
			},

			wantLog:   "seed-version",
			assertErr: require.NoError,
		},
		{
			name: "TokenClientPort",
			call: func(ctx context.Context) error {
				port := middleware.NewTokenClientPortWithSlog(&mock.TokenClientPortMock{
					GetSecurityConfigFunc: func(_ context.Context, _ provisioning.Server) (provisioning.ServerSystemSecurity, error) {
						return server.OSData.Security, nil
					},
				})

				_, err := port.GetSecurityConfig(ctx, server)

				return err
			},

			wantLog:   "server01",
			assertErr: require.NoError,
		},
		{
			name: "BMCServerClientPort - media URL",
			call: func(ctx context.Context) error {
				port := middleware.NewBMCServerClientPortWithSlog(&mock.BMCServerClientPortMock{
					AttachMediaFunc: func(_ context.Context, _ provisioning.Server, _ string, _ string, _ bool) (*provisioning.BMCTaskMonitor, error) {
						return nil, nil
					},
				})

				_, err := port.AttachMedia(ctx, provisioning.Server{Name: "server01"}, "cd", mediaURL, true)

				return err
			},

			wantLog:   "provisioning/tokens/[REDACTED]/seeds/default",
			assertErr: require.NoError,
		},
		{
			name: "BMCServerClientPort - media URL in error",
			call: func(ctx context.Context) error {
				port := middleware.NewBMCServerClientPortWithSlog(&mock.BMCServerClientPortMock{
					AttachMediaFunc: func(_ context.Context, _ provisioning.Server, _ string, _ string, _ bool) (*provisioning.BMCTaskMonitor, error) {
						return nil, fmt.Errorf("Rejected image %q: %w", mediaURL, boom.Error)
					},
				})

				_, err := port.AttachMedia(ctx, provisioning.Server{Name: "server01"}, "cd", mediaURL, true)

				return err
			},

			wantLog:   "Rejected image",
			assertErr: boom.ErrorIs,
		},
		{
			name: "ServerScriptletPort",
			call: func(ctx context.Context) error {
				port := middleware.NewServerScriptletPortWithSlog(&mock.ServerScriptletPortMock{
					ServerRegistrationRunFunc: func(_ context.Context, _ *provisioning.Server) error { return nil },
				})

				return port.ServerRegistrationRun(ctx, &server)
			},

			wantLog:   "server01",
			assertErr: require.NoError,
		},
		{
			name: "ClusterProvisioningPort",
			call: func(ctx context.Context) error {
				port := middleware.NewClusterProvisioningPortWithSlog(&mock.ClusterProvisioningPortMock{
					InitFunc: func(_ context.Context, _ string, _ provisioning.ClusterProvisioningConfig) (string, func() error, error) {
						return "", func() error { return nil }, nil
					},
				})

				_, _, err := port.Init(ctx, "cluster01", provisioning.ClusterProvisioningConfig{
					Cluster: provisioning.Cluster{
						ServicesConfig: map[string]any{"ovn": map[string]any{"tls_client_key": "secret-ovn"}},
					},
				})

				return err
			},

			wantLog:   "cluster01",
			assertErr: require.NoError,
		},
		{
			name: "ClusterProvisioningPort - servers",
			call: func(ctx context.Context) error {
				port := middleware.NewClusterProvisioningPortWithSlog(&mock.ClusterProvisioningPortMock{
					InitFunc: func(_ context.Context, _ string, _ provisioning.ClusterProvisioningConfig) (string, func() error, error) {
						return "", func() error { return nil }, nil
					},
				})

				_, _, err := port.Init(ctx, "cluster01", provisioning.ClusterProvisioningConfig{
					Servers: []provisioning.Server{server},
				})

				return err
			},

			wantLog:   "cluster01",
			assertErr: require.NoError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, true, true)

			// Run test
			err := tc.call(ctx)

			// Assert
			tc.assertErr(t, err)
			require.Contains(t, logBuf.String(), tc.wantLog, "the arguments and results are logged")
			require.Contains(t, logBuf.String(), "[REDACTED]")
			require.NotContains(t, logBuf.String(), "secret-")
			require.NotContains(t, logBuf.String(), registrationToken.String())
		})
	}
}

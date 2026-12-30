package server_test

import (
	"context"
	"crypto/tls"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	envMock "github.com/FuturFusion/operations-center/internal/environment/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	adapterMock "github.com/FuturFusion/operations-center/internal/provisioning/adapter/mock"
	svcMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	repoMock "github.com/FuturFusion/operations-center/internal/provisioning/repo/mock"
	provisioningServer "github.com/FuturFusion/operations-center/internal/provisioning/server"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/queue"
	"github.com/FuturFusion/operations-center/internal/util/testing/testcert"
	"github.com/FuturFusion/operations-center/internal/util/testing/uuidgen"
	"github.com/FuturFusion/operations-center/internal/warning"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestServerService_removesWarnings(t *testing.T) {
	// Not parallel, the factory reset reads the global daemon config.
	config.InitTest(t, &envMock.EnvironmentMock{}, nil)

	tests := []struct {
		name    string
		run     func(ctx context.Context, serverSvc provisioning.ServerService) error
		repoErr error

		assertErr   require.ErrorAssertionFunc
		wantRemoved []string
	}{
		{
			name: "rename",
			run: func(ctx context.Context, serverSvc provisioning.ServerService) error {
				return serverSvc.Rename(ctx, "one", "two")
			},
			repoErr: nil,

			assertErr:   require.NoError,
			wantRemoved: []string{"server/one"},
		},
		{
			name: "rename failed",
			run: func(ctx context.Context, serverSvc provisioning.ServerService) error {
				return serverSvc.Rename(ctx, "one", "two")
			},
			repoErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantRemoved: nil,
		},
		{
			name: "delete",
			run: func(ctx context.Context, serverSvc provisioning.ServerService) error {
				return serverSvc.DeleteByName(ctx, "one")
			},
			repoErr: nil,

			assertErr:   require.NoError,
			wantRemoved: []string{"server/one"},
		},
		{
			name: "delete failed",
			run: func(ctx context.Context, serverSvc provisioning.ServerService) error {
				return serverSvc.DeleteByName(ctx, "one")
			},
			repoErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantRemoved: nil,
		},
		{
			name: "factory reset",
			run: func(ctx context.Context, serverSvc provisioning.ServerService) error {
				return serverSvc.FactoryResetByName(ctx, "one", new(uuidgen.FromPattern(t, "1")), nil, true)
			},
			repoErr: nil,

			assertErr:   require.NoError,
			wantRemoved: []string{"server/one"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return &provisioning.Server{Name: name, Type: api.ServerTypeIncus}, nil
				},
				RenameFunc: func(ctx context.Context, oldName string, newName string) error {
					return tc.repoErr
				},
				DeleteByNameFunc: func(ctx context.Context, name string) error {
					return tc.repoErr
				},
			}

			tokenSvc := &svcMock.TokenServiceMock{
				GetTokenProviderConfigFunc: func(ctx context.Context, id uuid.UUID) (*api.TokenProviderConfig, error) {
					return &api.TokenProviderConfig{}, nil
				},
			}

			client := &adapterMock.ServerClientPortMock{
				PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
					return nil
				},
				SystemFactoryResetFunc: func(ctx context.Context, endpoint provisioning.Endpoint, allowTPMResetFailure bool, seeds provisioning.TokenImageSeedConfigs, providerConfig api.TokenProviderConfig) error {
					return nil
				},
			}

			var removed []string
			warningSvc := &adapterMock.WarningServicePortMock{
				RemoveByEntityFunc: func(ctx context.Context, entityType string, entities ...string) {
					for _, entity := range entities {
						removed = append(removed, entityType+"/"+entity)
					}
				},
			}

			serverSvc := provisioningServer.New(
				repo, client, nil, tokenSvc, nil, nil, nil, tls.Certificate{},
				provisioningServer.WithDeployableApplications(domain.DeployablePrimaryApplications()),
				provisioningServer.WithWarningEmitter(warningSvc),
			)

			// Run test
			err := tc.run(t.Context(), serverSvc)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantRemoved, removed)
		})
	}
}

func TestServerService_removesWarningsOfImplicitRename(t *testing.T) {
	// Not parallel, the self registration reads the global daemon config.
	config.InitTest(t, &envMock.EnvironmentMock{}, nil)

	pending := provisioning.Server{
		Name:          "one",
		Type:          api.ServerTypeIncus,
		ConnectionURL: "https://192.0.2.20:8443",
		Channel:       "stable",
		Status:        api.ServerStatusPending,
		StatusDetail:  api.ServerStatusDetailPendingRegistering,
	}

	tests := []struct {
		name      string
		run       func(ctx context.Context, serverSvc provisioning.ServerService) error
		renameErr error

		assertErr   require.ErrorAssertionFunc
		wantRenamed []string
		wantRemoved []string
	}{
		{
			name: "registration scriptlet",
			run: func(ctx context.Context, serverSvc provisioning.ServerService) error {
				return serverSvc.PollServer(ctx, pending, false)
			},
			renameErr: nil,

			assertErr:   require.NoError,
			wantRenamed: []string{"one -> scripted"},
			wantRemoved: []string{"server/one"},
		},
		{
			name: "registration scriptlet, rename failed",
			run: func(ctx context.Context, serverSvc provisioning.ServerService) error {
				return serverSvc.PollServer(ctx, pending, false)
			},
			renameErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantRenamed: []string{"one -> scripted"},
			wantRemoved: nil,
		},
		{
			name: "record of Operations Center",
			run: func(ctx context.Context, serverSvc provisioning.ServerService) error {
				return serverSvc.SelfRegisterOperationsCenter(ctx)
			},
			renameErr: nil,

			assertErr:   require.NoError,
			wantRenamed: []string{"operations-center -> oc01"},
			wantRemoved: []string{"server/operations-center"},
		},
		{
			name: "record of Operations Center, rename failed",
			run: func(ctx context.Context, serverSvc provisioning.ServerService) error {
				return serverSvc.SelfRegisterOperationsCenter(ctx)
			},
			renameErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantRenamed: []string{"operations-center -> oc01"},
			wantRemoved: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			var renamed []string
			repo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					server := pending
					return &server, nil
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return provisioning.Servers{{Name: api.ServerNameOperationsCenter, Type: api.ServerTypeOperationsCenter}}, nil
				},
				RenameFunc: func(ctx context.Context, oldName string, newName string) error {
					renamed = append(renamed, oldName+" -> "+newName)
					return tc.renameErr
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
					return nil
				},
			}

			client := &adapterMock.ServerClientPortMock{
				PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
					return nil
				},
				IsReadyFunc: func(ctx context.Context, server provisioning.Server) error {
					return nil
				},
			}

			scriptlet := &adapterMock.ServerScriptletPortMock{
				ServerRegistrationRunFunc: func(ctx context.Context, server *provisioning.Server) error {
					server.Name = "scripted"
					return nil
				},
			}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					return nil, nil
				},
			}

			var removed []string
			warningSvc := &adapterMock.WarningServicePortMock{
				RemoveByEntityFunc: func(ctx context.Context, entityType string, entities ...string) {
					for _, entity := range entities {
						removed = append(removed, entityType+"/"+entity)
					}
				},
				RemoveStaleFunc: func(ctx context.Context, scope api.WarningScope, newWarnings warning.Warnings) {},
			}

			serverSvc := provisioningServer.New(
				repo, client, scriptlet, nil, nil, nil, updateSvc, tls.Certificate{},
				provisioningServer.WithWarningEmitter(warningSvc),
				provisioningServer.WithOperationsCenterMember(func(ctx context.Context) (*provisioning.OperationsCenterMember, error) {
					return &provisioning.OperationsCenterMember{Name: "oc01", ConnectionURL: "https://192.0.2.11:8443", Certificate: testcert.ClientCertificate}, nil
				}),
			)

			// Run test
			err := tc.run(t.Context(), serverSvc)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantRenamed, renamed)
			require.Equal(t, tc.wantRemoved, removed)
		})
	}
}

func TestServerService_warningsOfGoneServer(t *testing.T) {
	t.Parallel()

	ready := provisioning.Server{
		Name:          "one",
		Type:          api.ServerTypeIncus,
		ConnectionURL: "https://192.0.2.20:8443",
		Channel:       "stable",
		Status:        api.ServerStatusReady,
		StatusDetail:  api.ServerStatusDetailNone,
	}

	// The poll changes the server, so every test case needs its own copy.
	found := func() queue.Item[*provisioning.Server] {
		server := ready
		return queue.Item[*provisioning.Server]{Value: &server}
	}

	gone := queue.Item[*provisioning.Server]{Err: domain.ErrNotFound}
	lookupFailed := queue.Item[*provisioning.Server]{Err: boom.Error}

	tests := []struct {
		name          string
		pingErr       error
		repoGetByName []queue.Item[*provisioning.Server]

		assertErr  require.ErrorAssertionFunc
		wantEvents []string
	}{
		{
			name:          "outside of a transaction, server is gone",
			pingErr:       nil,
			repoGetByName: []queue.Item[*provisioning.Server]{gone},

			assertErr:  boom.ErrorIs,
			wantEvents: []string{"remove stale poll_server", "emit poll_server", "remove server/one"},
		},
		{
			name:          "outside of a transaction, server exists",
			pingErr:       nil,
			repoGetByName: []queue.Item[*provisioning.Server]{found()},

			assertErr:  boom.ErrorIs,
			wantEvents: []string{"remove stale poll_server", "emit poll_server"},
		},
		{
			name:          "in a transaction, server is gone after the commit",
			pingErr:       domain.NewRetryableErr(boom.Error),
			repoGetByName: []queue.Item[*provisioning.Server]{found(), gone},

			assertErr:  require.NoError,
			wantEvents: []string{"emit poll_server", "update", "remove server/one"},
		},
		{
			name:          "in a transaction, server lookup failed after the commit",
			pingErr:       domain.NewRetryableErr(boom.Error),
			repoGetByName: []queue.Item[*provisioning.Server]{found(), lookupFailed},

			assertErr:  require.NoError,
			wantEvents: []string{"emit poll_server", "update"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var events []string
			repo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return queue.Pop(t, &tc.repoGetByName)
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
					events = append(events, "update")
					return nil
				},
			}

			client := &adapterMock.ServerClientPortMock{
				PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
					return tc.pingErr
				},
				IsReadyFunc: func(ctx context.Context, server provisioning.Server) error {
					return nil
				},
				GetResourcesFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (api.HardwareData, error) {
					return api.HardwareData{}, nil
				},
				GetOSDataFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (api.OSData, error) {
					return api.OSData{}, nil // No management address, which emits a warning.
				},
				GetVersionDataFunc: func(ctx context.Context, server provisioning.Server) (api.ServerVersionData, error) {
					return api.ServerVersionData{}, boom.Error // Ends the poll after the warning.
				},
			}

			warningSvc := &adapterMock.WarningServicePortMock{
				EmitFunc: func(ctx context.Context, w warning.Warning) {
					events = append(events, "emit "+w.Scope)
				},
				RemoveStaleFunc: func(ctx context.Context, scope api.WarningScope, newWarnings warning.Warnings) {
					events = append(events, "remove stale "+scope.Scope)
				},
				RemoveByEntityFunc: func(ctx context.Context, entityType string, entities ...string) {
					for _, entity := range entities {
						events = append(events, "remove "+entityType+"/"+entity)
					}
				},
			}

			serverSvc := provisioningServer.New(
				repo, client, nil, nil, nil, nil, nil, tls.Certificate{},
				provisioningServer.WithWarningEmitter(warningSvc),
			)

			// Run test
			err := serverSvc.PollServer(t.Context(), ready, true)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantEvents, events, "a warning of a server that is gone must not stay")
		})
	}
}

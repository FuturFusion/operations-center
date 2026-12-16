package system_test

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	envMock "github.com/FuturFusion/operations-center/internal/environment/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/system"
	"github.com/FuturFusion/operations-center/internal/system/mock"
	repoMock "github.com/FuturFusion/operations-center/internal/system/repo/mock"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestSystemService_Backup(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		clustered       bool
		wantCreateCalls int

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:            "success",
			wantCreateCalls: 1,

			assertErr: require.NoError,
		},
		{
			name:            "success - clustered",
			clustered:       true,
			wantCreateCalls: 1,

			assertErr: require.NoError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			env := &envMock.EnvironmentMock{
				ClusteredFunc: func() bool {
					return tc.clustered
				},
			}

			backupRepo := &repoMock.BackupRepoMock{
				CreateFunc: func(ctx context.Context, options system.BackupOptions, snapshotDatabase func(ctx context.Context, dir string) error, memberFiles system.MemberFilesRepo) (io.ReadCloser, error) {
					return io.NopCloser(strings.NewReader("archive")), nil
				},
			}

			systemSvc := system.NewSystemService(env, nil, nil, nil, nil, system.WithBackup(nil, nil, backupRepo, nil, nil))

			// Run test
			_, err := systemSvc.Backup(t.Context(), system.BackupOptions{})

			// Assert
			tc.assertErr(t, err)
			require.Len(t, backupRepo.CreateCalls(), tc.wantCreateCalls)
		})
	}
}

func TestSystemService_Restore(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		clustered          bool
		servers            provisioning.Servers
		validBackup        bool
		notStandalone      bool
		backupRepoExtract  error
		wantDiscardCalls   int
		wantStageCalls     int
		wantRestartRequest bool

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:               "success",
			validBackup:        true,
			wantStageCalls:     1,
			wantRestartRequest: true,

			assertErr: require.NoError,
		},
		{
			name:        "error - clustered",
			clustered:   true,
			validBackup: true,

			assertErr: errassert.OperationNotPermittedError,
		},
		{
			name: "error - server operation in progress",
			servers: provisioning.Servers{
				{
					Name:         "one",
					StatusDetail: api.ServerStatusDetailReadyUpdatingOS,
				},
			},

			assertErr: errassert.OperationNotPermittedError,
		},
		{
			name:              "error - backupRepo.Extract",
			backupRepoExtract: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:             "error - backup of a cluster is discarded",
			validBackup:      true,
			notStandalone:    true,
			wantDiscardCalls: 1,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrInvalidArgument, a...)
			},
		},
		{
			name:             "error - invalid backup is discarded",
			wantDiscardCalls: 1,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrInvalidArgument, a...)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			dir := t.TempDir()

			env := &envMock.EnvironmentMock{
				ClusteredFunc: func() bool {
					return tc.clustered
				},
			}

			serverSvc := &mock.ProvisioningServerServiceMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Servers, error) {
					return tc.servers, nil
				},
			}

			clusterSvc := &mock.ProvisioningClusterServiceMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Clusters, error) {
					return nil, nil
				},
			}

			databaseRepo := &repoMock.DatabaseRepoMock{
				SchemaVersionFunc: func(ctx context.Context, dir string) (int, int, error) {
					if !tc.validBackup {
						return 0, 1, nil
					}

					return 1, 1, nil
				},
				IsStandaloneFunc: func(ctx context.Context, dir string) (bool, error) {
					return !tc.notStandalone, nil
				},
			}

			backupRepo := &repoMock.BackupRepoMock{
				ExtractFunc: func(ctx context.Context, archive io.Reader) (string, error) {
					return dir, tc.backupRepoExtract
				},
				StageFunc: func(ctx context.Context) error {
					return nil
				},
				DiscardFunc: func(ctx context.Context) error {
					return nil
				},
			}

			restartRequested := false

			systemSvc := system.NewSystemService(env, serverSvc, nil, nil, nil, system.WithBackup(clusterSvc, databaseRepo, backupRepo, nil, func() {
				restartRequested = true
			}))

			// Run test
			err := systemSvc.Restore(t.Context(), strings.NewReader("archive"))

			// Assert
			tc.assertErr(t, err)
			require.Len(t, backupRepo.DiscardCalls(), tc.wantDiscardCalls)
			require.Len(t, backupRepo.StageCalls(), tc.wantStageCalls)
			require.Equal(t, tc.wantRestartRequest, restartRequested)
		})
	}
}

func TestSystemService_AbortRestoredOperations(t *testing.T) {
	t.Parallel()

	// Setup
	clusterSvc := &mock.ProvisioningClusterServiceMock{
		GetAllFunc: func(ctx context.Context) (provisioning.Clusters, error) {
			return provisioning.Clusters{
				{Name: "idle"},
				{Name: "updating", UpdateStatus: api.ClusterUpdateStatus{InProgressStatus: api.ClusterUpdateInProgressStatus{InProgress: api.ClusterUpdateInProgressApplyUpdate}}},
				{Name: "failed", UpdateStatus: api.ClusterUpdateStatus{InProgressStatus: api.ClusterUpdateInProgressStatus{InProgress: api.ClusterUpdateInProgressError}}},
			}, nil
		},
		AbortClusterOperationFunc: func(ctx context.Context, name string) error {
			return nil
		},
	}

	serverSvc := &mock.ProvisioningServerServiceMock{
		GetAllFunc: func(ctx context.Context) (provisioning.Servers, error) {
			return provisioning.Servers{
				{Name: "deployed"},
				{Name: "deploying", StatusInternal: provisioning.ServerStatusInternal{Deployment: &provisioning.ServerDeployment{State: api.ServerDeploymentStateCheckBIOS}}},
			}, nil
		},
		CancelDeploymentByNameFunc: func(ctx context.Context, name string, skipCleanup bool) error {
			return nil
		},
	}

	systemSvc := system.NewSystemService(nil, serverSvc, nil, nil, nil, system.WithBackup(clusterSvc, nil, nil, nil, nil))

	// Run test
	err := systemSvc.AbortRestoredOperations(t.Context())

	// Assert
	require.NoError(t, err)
	require.Len(t, clusterSvc.AbortClusterOperationCalls(), 1)
	require.Equal(t, "updating", clusterSvc.AbortClusterOperationCalls()[0].Name)
	require.Len(t, serverSvc.CancelDeploymentByNameCalls(), 1)
	require.Equal(t, "deploying", serverSvc.CancelDeploymentByNameCalls()[0].Name)
	require.True(t, serverSvc.CancelDeploymentByNameCalls()[0].SkipCleanup, "the server might have been deployed since the backup")
}

package update_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/expr-lang/expr"
	"github.com/google/uuid"
	"github.com/lxc/incus-os/incus-osd/api/images"
	"github.com/lxc/incus-os/incus-osd/manifests"
	incustls "github.com/lxc/incus/v7/shared/tls"
	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	envMock "github.com/FuturFusion/operations-center/internal/environment/mock"
	"github.com/FuturFusion/operations-center/internal/lifecycle"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	adapterMock "github.com/FuturFusion/operations-center/internal/provisioning/adapter/mock"
	serviceMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	repoMock "github.com/FuturFusion/operations-center/internal/provisioning/repo/mock"
	provisioningUpdate "github.com/FuturFusion/operations-center/internal/provisioning/update"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
	"github.com/FuturFusion/operations-center/internal/util/testing/queue"
	"github.com/FuturFusion/operations-center/internal/util/testing/retrytx"
	"github.com/FuturFusion/operations-center/internal/util/testing/uuidgen"
	"github.com/FuturFusion/operations-center/shared/api"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

func TestUpdateFileExprEnv_ExprCompileOptions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		filterExpression string

		assertErr require.ErrorAssertionFunc
		want      any
	}{
		{
			name:             "success - one architecture",
			filterExpression: `applies_to_architecture(architecture, "aarch64")`,

			assertErr: require.NoError,
			want:      true,
		},
		{
			name:             "success - multiple architectures",
			filterExpression: `applies_to_architecture(architecture, "aarch64", "x86_64", "i686")`,

			assertErr: require.NoError,
			want:      true,
		},
		{
			name:             "error - invalid number of arguments",
			filterExpression: `applies_to_architecture(architecture)`, // too few arguments

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `'applies_to_architecture' expects <architecture> <expected_architecture>..., with at least one <expected_architecture>, but got 1 argument(s)`)
			},
		},
		{
			name:             "error - first argument not string",
			filterExpression: `applies_to_architecture(0, "aarch64")`, // invalid: 0 is not a string

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `The first argument of 'applies_to_architecture' has to be a string, but is a int`)
			},
		},
		{
			name:             "error - second argument not string",
			filterExpression: `applies_to_architecture(architecture, 0)`, // invalid: 0 is not a string

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Argument 2 of 'applies_to_architecture' has to be a string, but is a int`)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fileFilterExpression, err := expr.Compile(
				tc.filterExpression,
				provisioningUpdate.UpdateFileExprEnvFrom(provisioning.UpdateFile{}).ExprCompileOptions()...,
			)
			require.NoError(t, err)

			result, err := expr.Run(fileFilterExpression, provisioningUpdate.UpdateFileExprEnvFrom(provisioning.UpdateFile{}))
			tc.assertErr(t, err)
			require.Equal(t, tc.want, result)
		})
	}
}

func TestUpdateService_CreateFromArchive(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		repoUpdateFilesCreateFromArchiveErr    error
		repoUpdateFilesCreateFromArchiveUpdate *provisioning.Update
		repoGetByUUIDErr                       error
		repoGetByUUIDFound                     bool
		repoUpsertErr                          error
		repoAssignChannelsErr                  error

		assertErr   require.ErrorAssertionFunc
		wantID      uuid.UUID
		wantDeleted bool
	}{
		{
			name: "success",

			repoUpdateFilesCreateFromArchiveUpdate: &provisioning.Update{
				UUID:     uuid.MustParse(`98e0ec84-eb21-4406-a7bf-727610d4d0c4`),
				Severity: images.UpdateSeverityLow,
			},

			assertErr: require.NoError,
			wantID:    uuid.MustParse(`98e0ec84-eb21-4406-a7bf-727610d4d0c4`),
		},
		{
			name: "error - CreateFromArchive",

			repoUpdateFilesCreateFromArchiveErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - Validate",

			repoUpdateFilesCreateFromArchiveUpdate: &provisioning.Update{
				UUID: uuid.MustParse(`98e0ec84-eb21-4406-a7bf-727610d4d0c4`),
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
			wantDeleted: true,
		},
		{
			name: "error - update exists already",

			repoUpdateFilesCreateFromArchiveUpdate: &provisioning.Update{
				UUID:     uuid.MustParse(`98e0ec84-eb21-4406-a7bf-727610d4d0c4`),
				Severity: images.UpdateSeverityLow,
			},
			repoGetByUUIDFound: true,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrConstraintViolation, a...)
			},
			wantDeleted: true,
		},
		{
			name: "error - repo.GetByUUID",

			repoUpdateFilesCreateFromArchiveUpdate: &provisioning.Update{
				UUID:     uuid.MustParse(`98e0ec84-eb21-4406-a7bf-727610d4d0c4`),
				Severity: images.UpdateSeverityLow,
			},
			repoGetByUUIDErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantDeleted: true,
		},
		{
			name: "error - repo.Upsert",

			repoUpdateFilesCreateFromArchiveUpdate: &provisioning.Update{
				UUID:     uuid.MustParse(`98e0ec84-eb21-4406-a7bf-727610d4d0c4`),
				Severity: images.UpdateSeverityLow,
			},
			repoUpsertErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantDeleted: true,
		},
		{
			name: "error - repo.AssignChannels",

			repoUpdateFilesCreateFromArchiveUpdate: &provisioning.Update{
				UUID:     uuid.MustParse(`98e0ec84-eb21-4406-a7bf-727610d4d0c4`),
				Severity: images.UpdateSeverityLow,
			},
			repoAssignChannelsErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantDeleted: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.UpdateRepoMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Update, error) {
					if tc.repoGetByUUIDFound {
						return &provisioning.Update{}, nil
					}

					if tc.repoGetByUUIDErr != nil {
						return nil, tc.repoGetByUUIDErr
					}

					return nil, domain.ErrNotFound
				},
				UpsertFunc: func(ctx context.Context, update provisioning.Update) error {
					return tc.repoUpsertErr
				},
				AssignChannelsFunc: func(ctx context.Context, id uuid.UUID, channelNames []string) error {
					return tc.repoAssignChannelsErr
				},
			}

			repoUpdateFiles := &repoMock.UpdateFilesRepoMock{
				CreateFromArchiveFunc: func(ctx context.Context, tarReader *tar.Reader) (*provisioning.Update, error) {
					return tc.repoUpdateFilesCreateFromArchiveUpdate, tc.repoUpdateFilesCreateFromArchiveErr
				},
				DeleteFunc: func(ctx context.Context, update provisioning.Update) error {
					return nil
				},
			}

			updateSvc := provisioningUpdate.New(repo, repoUpdateFiles, nil, nil)
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			id, err := updateSvc.CreateFromArchive(context.Background(), nil)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantID, id)
			require.Equal(t, tc.wantDeleted, len(repoUpdateFiles.DeleteCalls()) == 1, "the extracted files are deleted, if the update is not stored")
		})
	}
}

func TestUpdateService_Cleanup(t *testing.T) {
	var (
		idUnused        = uuid.MustParse("3b9d0f85-67b4-480e-b369-fef25e9d8ccc")
		idInUse         = uuid.MustParse("ce9b4489-cc2e-4726-9103-ea22d07a2110")
		idStaged        = uuid.MustParse("5d0c7e2f-8b1a-4c3d-9e6f-7a8b9c0d1e44")
		idApplication   = uuid.MustParse("7e2f9a4b-1c3d-4e5f-8a6b-9c0d1e2f3a55")
		idCustomChannel = uuid.MustParse("6a3e6f6e-3f4c-4b0e-9c55-0b8f8e3f6b11")
		idBothChannels  = uuid.MustParse("e4b8c2a1-7d1f-4a5e-8f3b-2c6d9e0a1b22")
		idNoChannel     = uuid.MustParse("9f1d2c3b-4a5e-4f6a-8b7c-0d1e2f3a4b33")
		idUploaded      = uuid.MustParse("8f7e6d5c-4b3a-4291-8a7b-6c5d4e3f2a88")
		idTriggeredOS   = uuid.MustParse("3c4d5e6f-7a8b-4c9d-8e1f-2a3b4c5d6e99")
		idTriggeredApp  = uuid.MustParse("4d5e6f7a-8b9c-4d0e-9f2a-3b4c5d6e7f00")
		idPending       = uuid.MustParse("1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c66")
		idExpired       = uuid.MustParse("2b3c4d5e-6f7a-4b8c-9d0e-1f2a3b4c5d77")
	)

	tests := []struct {
		name               string
		serverSvcGetAll    provisioning.Servers
		serverSvcGetAllErr error
		repoGetAll         provisioning.Updates
		repoGetAllErr      error
		repoDeleteByUUID   queue.Errs
		filesRepoDelete    queue.Errs

		assertErr             require.ErrorAssertionFunc
		wantDeletedUUIDs      []uuid.UUID
		wantDeletedFilesUUIDs []uuid.UUID
	}{
		{
			name: "success",
			serverSvcGetAll: provisioning.Servers{
				{
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version:     "202610272234",
							VersionNext: "202610300000",
						},
						Applications: []api.ApplicationVersionData{
							{
								Name:    "incus",
								Version: "202610290000",
							},
						},
					},
				},
			},
			repoGetAll: provisioning.Updates{
				{
					UUID:     idUnused,
					Version:  "202611010000",
					Channels: []string{"stable"},
				},
				{
					UUID:     idInUse,
					Version:  "202610272234",
					Channels: []string{"stable"},
				},
				{
					UUID:     idStaged,
					Version:  "202610300000",
					Channels: []string{"stable"},
				},
				{
					UUID:     idApplication,
					Version:  "202610290000",
					Channels: []string{"stable"},
				},
				{
					UUID:     idCustomChannel,
					Version:  "202610200000",
					Channels: []string{"prod"},
				},
				{
					UUID:     idBothChannels,
					Version:  "202610100000",
					Channels: []string{"stable", "prod"},
				},
				{
					UUID:     idNoChannel,
					Version:  "202610010000",
					Channels: []string{},
				},
			},
			repoDeleteByUUID: queue.Errs{nil, nil, nil, nil},
			filesRepoDelete:  queue.Errs{nil, nil, nil, nil},

			assertErr:             require.NoError,
			wantDeletedUUIDs:      []uuid.UUID{idUnused, idCustomChannel, idBothChannels, idNoChannel},
			wantDeletedFilesUUIDs: []uuid.UUID{idUnused, idCustomChannel, idBothChannels, idNoChannel},
		},
		{
			name:               "success - keep uploaded update",
			serverSvcGetAll:    provisioning.Servers{},
			serverSvcGetAllErr: nil,
			repoGetAll: provisioning.Updates{
				{
					UUID:     idUploaded,
					Origin:   "images.linuxcontainers.org (local)",
					Version:  "202611010000",
					Channels: []string{"stable"},
				},
				{
					UUID:     idUnused,
					Origin:   "images.linuxcontainers.org",
					Version:  "202611010000",
					Channels: []string{"stable"},
				},
			},
			repoGetAllErr:    nil,
			repoDeleteByUUID: queue.Errs{nil},
			filesRepoDelete:  queue.Errs{nil},

			assertErr:             require.NoError,
			wantDeletedUUIDs:      []uuid.UUID{idUnused},
			wantDeletedFilesUUIDs: []uuid.UUID{idUnused},
		},
		{
			name: "success - keep triggered updates",
			serverSvcGetAll: provisioning.Servers{
				{
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "202610272234",
						},
					},
					StatusInternal: provisioning.ServerStatusInternal{
						Update: &provisioning.ServerUpdate{
							Triggered: &provisioning.ServerTriggeredUpdate{
								OS: "202611020000",
								Applications: map[string]string{
									"incus": "202611030000",
								},
							},
						},
					},
				},
			},
			serverSvcGetAllErr: nil,
			repoGetAll: provisioning.Updates{
				{
					UUID:     idTriggeredOS,
					Version:  "202611020000",
					Channels: []string{"stable"},
				},
				{
					UUID:     idTriggeredApp,
					Version:  "202611030000",
					Channels: []string{"stable"},
				},
				{
					UUID:     idUnused,
					Version:  "202611010000",
					Channels: []string{"stable"},
				},
			},
			repoGetAllErr:    nil,
			repoDeleteByUUID: queue.Errs{nil},
			filesRepoDelete:  queue.Errs{nil},

			assertErr:             require.NoError,
			wantDeletedUUIDs:      []uuid.UUID{idUnused},
			wantDeletedFilesUUIDs: []uuid.UUID{idUnused},
		},
		{
			name:               "success - keep pending update during grace period",
			serverSvcGetAll:    provisioning.Servers{},
			serverSvcGetAllErr: nil,
			repoGetAll: provisioning.Updates{
				{
					UUID:        idPending,
					Version:     "202611010000",
					Status:      api.UpdateStatusPending,
					LastUpdated: time.Now(),
				},
				{
					UUID:        idExpired,
					Version:     "202610010000",
					Status:      api.UpdateStatusPending,
					LastUpdated: time.Now().Add(-25 * time.Hour),
				},
			},
			repoGetAllErr:    nil,
			repoDeleteByUUID: queue.Errs{nil},
			filesRepoDelete:  queue.Errs{nil},

			assertErr:             require.NoError,
			wantDeletedUUIDs:      []uuid.UUID{idExpired},
			wantDeletedFilesUUIDs: []uuid.UUID{idExpired},
		},
		{
			name:               "error - serverSvc.GetAll",
			serverSvcGetAll:    nil,
			serverSvcGetAllErr: boom.Error,
			repoGetAll:         nil,
			repoGetAllErr:      nil,
			repoDeleteByUUID:   nil,
			filesRepoDelete:    nil,

			assertErr:             boom.ErrorIs,
			wantDeletedUUIDs:      nil,
			wantDeletedFilesUUIDs: nil,
		},
		{
			name:               "error - repo.GetAll",
			serverSvcGetAll:    provisioning.Servers{},
			serverSvcGetAllErr: nil,
			repoGetAll:         nil,
			repoGetAllErr:      boom.Error,
			repoDeleteByUUID:   nil,
			filesRepoDelete:    nil,

			assertErr:             boom.ErrorIs,
			wantDeletedUUIDs:      nil,
			wantDeletedFilesUUIDs: nil,
		},
		{
			name:               "error - repo.DeleteByUUID",
			serverSvcGetAll:    provisioning.Servers{},
			serverSvcGetAllErr: nil,
			repoGetAll: provisioning.Updates{
				{
					UUID:     idUnused,
					Version:  "202611010000",
					Channels: []string{"stable"},
				},
			},
			repoGetAllErr:    nil,
			repoDeleteByUUID: queue.Errs{boom.Error},
			filesRepoDelete:  nil,

			assertErr:             boom.ErrorIs,
			wantDeletedUUIDs:      []uuid.UUID{idUnused},
			wantDeletedFilesUUIDs: nil,
		},
		{
			name:               "error - filesRepo.Delete",
			serverSvcGetAll:    provisioning.Servers{},
			serverSvcGetAllErr: nil,
			repoGetAll: provisioning.Updates{
				{
					UUID:     idUnused,
					Version:  "202611010000",
					Channels: []string{"stable"},
				},
				{
					UUID:     idNoChannel,
					Version:  "202610010000",
					Channels: []string{},
				},
			},
			repoGetAllErr:    nil,
			repoDeleteByUUID: queue.Errs{nil, nil},
			filesRepoDelete:  queue.Errs{boom.Error, nil},

			assertErr:             boom.ErrorIs,
			wantDeletedUUIDs:      []uuid.UUID{idUnused, idNoChannel},
			wantDeletedFilesUUIDs: []uuid.UUID{idUnused, idNoChannel},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{
				HasIncusOSStateDirFunc: func() bool {
					return false
				},
			}, nil)

			updatesCfg := config.GetUpdates().UpdatesPut
			updatesCfg.UpdatesDefaultChannel = "stable"
			err := config.UpdateUpdates(t.Context(), updatesCfg)
			require.NoError(t, err)

			repo := &repoMock.UpdateRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Updates, error) {
					return tc.repoGetAll, tc.repoGetAllErr
				},
				DeleteByUUIDFunc: func(ctx context.Context, id uuid.UUID) error {
					return tc.repoDeleteByUUID.PopOrNil(t)
				},
			}

			repoUpdateFiles := &repoMock.UpdateFilesRepoMock{
				DeleteFunc: func(ctx context.Context, update provisioning.Update) error {
					return tc.filesRepoDelete.PopOrNil(t)
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Servers, error) {
					return tc.serverSvcGetAll, tc.serverSvcGetAllErr
				},
			}

			updateSvc := provisioningUpdate.New(repo, repoUpdateFiles, nil, serverSvc, provisioningUpdate.WithPendingGracePeriod(24*time.Hour))
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			err = updateSvc.Cleanup(t.Context())

			// Assert
			tc.assertErr(t, err)
			require.Empty(t, tc.repoDeleteByUUID, "expect all repo.DeleteByUUID calls to be consumed")
			require.Empty(t, tc.filesRepoDelete, "expect all filesRepo.Delete calls to be consumed")

			var gotDeleted []uuid.UUID
			for _, call := range repo.DeleteByUUIDCalls() {
				gotDeleted = append(gotDeleted, call.ID)
			}

			require.Equal(t, tc.wantDeletedUUIDs, gotDeleted, "unexpected updates deleted from the repository")

			var gotDeletedFiles []uuid.UUID
			for _, call := range repoUpdateFiles.DeleteCalls() {
				gotDeletedFiles = append(gotDeletedFiles, call.Update.UUID)
			}

			require.Equal(t, tc.wantDeletedFilesUUIDs, gotDeletedFiles, "unexpected updates with deleted files")
		})
	}
}

// Not parallel, since it registers the transactor of all transactions.
func TestUpdateService_Cleanup_retry(t *testing.T) {
	// Setup
	config.InitTest(t, &envMock.EnvironmentMock{
		HasIncusOSStateDirFunc: func() bool {
			return false
		},
	}, nil)

	retrytx.Register(t)

	first := provisioning.Update{UUID: uuidgen.FromPattern(t, "1"), Version: "1"}
	second := provisioning.Update{UUID: uuidgen.FromPattern(t, "2"), Version: "2"}

	// The server runs the second update only after the first attempt.
	servers := []queue.Item[provisioning.Servers]{
		{Value: provisioning.Servers{}},
		{Value: provisioning.Servers{{VersionData: api.ServerVersionData{OS: api.OSVersionData{Version: "2"}}}}},
	}

	repoDeleteByUUID := queue.Errs{
		nil,
		errors.New("database is locked"),
		nil,
	}

	repo := &repoMock.UpdateRepoMock{
		GetAllFunc: func(ctx context.Context) (provisioning.Updates, error) {
			return provisioning.Updates{first, second}, nil
		},
		DeleteByUUIDFunc: func(ctx context.Context, id uuid.UUID) error {
			return repoDeleteByUUID.PopOrNil(t)
		},
	}

	repoUpdateFiles := &repoMock.UpdateFilesRepoMock{
		DeleteFunc: func(ctx context.Context, update provisioning.Update) error {
			return nil
		},
	}

	serverSvc := &serviceMock.ServerServiceMock{
		GetAllFunc: func(ctx context.Context) (provisioning.Servers, error) {
			return queue.Pop(t, &servers)
		},
	}

	updateSvc := provisioningUpdate.New(repo, repoUpdateFiles, nil, serverSvc)
	t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

	// Run test
	err := updateSvc.Cleanup(t.Context())

	// Assert
	require.NoError(t, err)
	require.Empty(t, servers, "expect the transaction to be retried once")
	require.Empty(t, repoDeleteByUUID, "expect all repo.DeleteByUUID calls to be consumed")
	require.Len(t, repoUpdateFiles.DeleteCalls(), 1, "expect only the files selected by the last attempt to be deleted once")
	require.Equal(t, first, repoUpdateFiles.DeleteCalls()[0].Update)
}

func TestUpdateService_Cleanup_fileTargets(t *testing.T) {
	local := provisioning.Update{UUID: uuidgen.FromPattern(t, "1"), Version: "1", MemberID: 1}
	remote := provisioning.Update{UUID: uuidgen.FromPattern(t, "2"), Version: "2", MemberID: 2}
	remoteProtected := provisioning.Update{UUID: uuidgen.FromPattern(t, "3"), Origin: "test (local)", Version: "3", MemberID: 2}

	tests := []struct {
		name             string
		localMemberIDErr error
		deleteFilesErr   error

		assertErr              require.ErrorAssertionFunc
		wantDeletedUUIDs       []uuid.UUID
		wantLocalDeletedUUIDs  []uuid.UUID
		wantRemoteDeletedUUIDs []uuid.UUID
	}{
		{
			name:             "success",
			localMemberIDErr: nil,
			deleteFilesErr:   nil,

			assertErr:              require.NoError,
			wantDeletedUUIDs:       []uuid.UUID{remote.UUID, local.UUID},
			wantLocalDeletedUUIDs:  []uuid.UUID{local.UUID},
			wantRemoteDeletedUUIDs: []uuid.UUID{remote.UUID},
		},
		{
			name:             "success - unreachable member",
			localMemberIDErr: nil,
			deleteFilesErr:   domain.ErrUnavailable,

			assertErr:              require.NoError,
			wantDeletedUUIDs:       []uuid.UUID{remote.UUID, local.UUID},
			wantLocalDeletedUUIDs:  []uuid.UUID{local.UUID},
			wantRemoteDeletedUUIDs: []uuid.UUID{remote.UUID},
		},
		{
			name:             "error - fileTargets.DeleteFiles",
			localMemberIDErr: nil,
			deleteFilesErr:   boom.Error,

			assertErr:              boom.ErrorIs,
			wantDeletedUUIDs:       []uuid.UUID{remote.UUID, local.UUID},
			wantLocalDeletedUUIDs:  []uuid.UUID{local.UUID},
			wantRemoteDeletedUUIDs: []uuid.UUID{remote.UUID},
		},
		{
			name:             "error - fileTargets.LocalMemberID",
			localMemberIDErr: boom.Error,
			deleteFilesErr:   nil,

			assertErr:              boom.ErrorIs,
			wantDeletedUUIDs:       nil,
			wantLocalDeletedUUIDs:  nil,
			wantRemoteDeletedUUIDs: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{
				HasIncusOSStateDirFunc: func() bool {
					return false
				},
			}, nil)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			var gotDeleted []uuid.UUID
			repo := &repoMock.UpdateRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Updates, error) {
					return provisioning.Updates{remote, local, remoteProtected}, nil
				},
				DeleteByUUIDFunc: func(ctx context.Context, id uuid.UUID) error {
					gotDeleted = append(gotDeleted, id)
					return nil
				},
			}

			var gotLocalDeleted []uuid.UUID
			repoUpdateFiles := &repoMock.UpdateFilesRepoMock{
				DeleteFunc: func(ctx context.Context, update provisioning.Update) error {
					gotLocalDeleted = append(gotLocalDeleted, update.UUID)
					return ctx.Err()
				},
			}

			var gotRemoteDeleted []uuid.UUID
			fileTargets := &adapterMock.UpdateFileTargetPortMock{
				LocalMemberIDFunc: func(ctx context.Context) (int64, error) {
					return 1, tc.localMemberIDErr
				},
				DeleteFilesFunc: func(ctx context.Context, update provisioning.Update) error {
					// The client closes the connection while the files are deleted.
					cancel()

					gotRemoteDeleted = append(gotRemoteDeleted, update.UUID)
					return errors.Join(tc.deleteFilesErr, ctx.Err())
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Servers, error) {
					return provisioning.Servers{}, nil
				},
			}

			updateSvc := provisioningUpdate.New(repo, repoUpdateFiles, nil, serverSvc, provisioningUpdate.WithFileTargets(fileTargets))
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			err := updateSvc.Cleanup(ctx)

			// Assert
			tc.assertErr(t, err)
			require.NotErrorIs(t, err, context.Canceled, "expect the files to be deleted with a detached context")
			require.Equal(t, tc.wantDeletedUUIDs, gotDeleted, "unexpected updates deleted from the repository")
			require.Equal(t, tc.wantLocalDeletedUUIDs, gotLocalDeleted, "unexpected updates with deleted files on this member")
			require.Equal(t, tc.wantRemoteDeletedUUIDs, gotRemoteDeleted, "unexpected updates with deleted files on other members")
		})
	}
}

func TestUpdateService_Refresh_versionsInUse(t *testing.T) {
	// Setup
	config.InitTest(t, &envMock.EnvironmentMock{
		HasIncusOSStateDirFunc: func() bool {
			return false
		},
	}, nil)

	updatesCfg := config.GetUpdates().UpdatesPut
	updatesCfg.Source = ""
	err := config.UpdateUpdates(t.Context(), updatesCfg)
	require.NoError(t, err)

	unused := provisioning.Update{UUID: uuidgen.FromPattern(t, "1"), Version: "1", Status: api.UpdateStatusReady}
	running := provisioning.Update{UUID: uuidgen.FromPattern(t, "2"), Version: "2", Status: api.UpdateStatusReady}
	staged := provisioning.Update{UUID: uuidgen.FromPattern(t, "3"), Version: "3", Status: api.UpdateStatusReady}
	application := provisioning.Update{UUID: uuidgen.FromPattern(t, "4"), Version: "4", Status: api.UpdateStatusReady}

	repo := &repoMock.UpdateRepoMock{
		GetAllFunc: func(ctx context.Context) (provisioning.Updates, error) {
			return provisioning.Updates{unused, running, staged, application}, nil
		},
		DeleteByUUIDFunc: func(ctx context.Context, id uuid.UUID) error {
			return nil
		},
		UpsertFunc: func(ctx context.Context, update provisioning.Update) error {
			return nil
		},
	}

	repoUpdateFiles := &repoMock.UpdateFilesRepoMock{
		DeleteFunc: func(ctx context.Context, update provisioning.Update) error {
			return nil
		},
		PruneFilesFunc: func(ctx context.Context, update provisioning.Update) error {
			return nil
		},
	}

	serverSvc := &serviceMock.ServerServiceMock{
		GetAllFunc: func(ctx context.Context) (provisioning.Servers, error) {
			return provisioning.Servers{
				{
					VersionData: api.ServerVersionData{
						OS:           api.OSVersionData{Version: "2", VersionNext: "3"},
						Applications: []api.ApplicationVersionData{{Name: "incus", Version: "4"}},
					},
				},
			}, nil
		},
	}

	updateSvc := provisioningUpdate.New(repo, repoUpdateFiles, nil, serverSvc, provisioningUpdate.WithLatestLimit(0))
	t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

	// Run test
	err = updateSvc.Refresh(t.Context())

	// Assert
	require.ErrorIs(t, err, provisioning.ErrUpdateSourceNotConfigured)
	require.Len(t, repo.DeleteByUUIDCalls(), 1, "expect all updates in use to be kept")
	require.Equal(t, unused.UUID, repo.DeleteByUUIDCalls()[0].ID, "expect only the unused update to be removed")
	require.Len(t, repoUpdateFiles.DeleteCalls(), 1, "expect the files of all updates in use to be kept")
	require.Equal(t, unused.UUID, repoUpdateFiles.DeleteCalls()[0].Update.UUID, "expect only the files of the unused update to be removed")
}

func TestUpdateService_Download(t *testing.T) {
	const downloadLocalMemberID int64 = 3

	updateID := uuidgen.FromPattern(t, "1")

	sourceUpdate := provisioning.Update{
		UUID:        updateID,
		Origin:      "linuxcontainers.org",
		Version:     "202610272234",
		URL:         "/202610272234",
		PublishedAt: time.Date(2026, 10, 27, 22, 34, 0, 0, time.UTC),
		Severity:    images.UpdateSeverityNone,
		Status:      api.UpdateStatusUnknown,
		Files: provisioning.UpdateFiles{
			{
				Filename:     "x86_64/IncusOS.efi.gz",
				Size:         5,
				Sha256:       "b5a2c96250612366ea272ffac6d9744aaf4b45aacd96aa7cfcb931ee3b558259", // echo -n "dummy" | sha256sum
				Component:    images.UpdateFileComponentOS,
				Architecture: images.UpdateFileArchitecture64BitX86,
			},
			{
				// Filtered by the file filter expression.
				Filename:     "aarch64/IncusOS.efi.gz",
				Size:         5,
				Component:    images.UpdateFileComponentOS,
				Architecture: images.UpdateFileArchitecture64BitARM,
			},
		},
	}

	errCleanup := errors.New("cleanup failed")

	invalidSeverityUpdate := sourceUpdate
	invalidSeverityUpdate.Severity = "invalid"

	const x86FileFilter = `applies_to_architecture(architecture, "x86_64")`

	notFound := queue.Item[*provisioning.Update]{Err: domain.ErrNotFound}
	pending := queue.Item[*provisioning.Update]{Value: &provisioning.Update{Status: api.UpdateStatusPending, MemberID: downloadLocalMemberID}}
	readyLocal := queue.Item[*provisioning.Update]{Value: &provisioning.Update{Status: api.UpdateStatusReady, MemberID: downloadLocalMemberID}}

	dummyFile := func() []queue.Item[io.ReadCloser] {
		return []queue.Item[io.ReadCloser]{
			{Value: io.NopCloser(bytes.NewBufferString(`dummy`))},
		}
	}

	tests := []struct {
		name     string
		source   string
		version  string
		channels []string

		fileFilterExpression  string
		localMemberIDErr      error
		sourceUpdate          provisioning.Update
		sourceGetByVersionErr error
		usageInformation      []queue.Item[domain.UsageInformation]
		repoGetByUUID         []queue.Item[*provisioning.Update]
		repoUpsert            queue.Errs
		repoAssignChannels    queue.Errs
		sourceGetFile         []queue.Item[io.ReadCloser]
		manifestExists        []queue.Item[bool]
		sourceGetManifest     []queue.Item[[]byte]
		filesRepoDelete       queue.Errs
		repoDeleteByUUID      queue.Errs

		assertErr            require.ErrorAssertionFunc
		wantUUID             uuid.UUID
		wantAssignedChannels [][]string
		wantUpsertedStatuses []api.UpdateStatus
		wantStoredFiles      []string
		wantRemovedFiles     int
		wantRemovedUpdates   int
	}{
		{
			name:     "success - default channel",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			usageInformation:  []queue.Item[domain.UsageInformation]{{Value: usageInfoGiB(50, 10)}},
			repoGetByUUID:     []queue.Item[*provisioning.Update]{notFound, pending, pending},
			repoUpsert:        queue.Errs{nil, nil},
			sourceGetFile:     dummyFile(),
			manifestExists:    []queue.Item[bool]{{Value: false}},
			sourceGetManifest: []queue.Item[[]byte]{{Value: []byte(`manifest`)}},

			assertErr:            require.NoError,
			wantUUID:             updateID,
			wantAssignedChannels: [][]string{{"stable"}, nil, {"stable"}},
			wantUpsertedStatuses: []api.UpdateStatus{api.UpdateStatusPending, api.UpdateStatusReady},
			wantStoredFiles:      []string{"x86_64/IncusOS.efi.gz", provisioning.UpdateManifestFilename},
			wantRemovedFiles:     0,
			wantRemovedUpdates:   0,
		},
		{
			name:     "success - given channels",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: []string{"legacy", "prod"},

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			usageInformation:  []queue.Item[domain.UsageInformation]{{Value: usageInfoGiB(50, 10)}},
			repoGetByUUID:     []queue.Item[*provisioning.Update]{notFound, pending, pending},
			repoUpsert:        queue.Errs{nil, nil},
			sourceGetFile:     dummyFile(),
			manifestExists:    []queue.Item[bool]{{Value: false}},
			sourceGetManifest: []queue.Item[[]byte]{{Value: []byte(`manifest`)}},

			assertErr:            require.NoError,
			wantUUID:             updateID,
			wantAssignedChannels: [][]string{{"legacy", "prod"}, nil, {"legacy", "prod"}},
			wantUpsertedStatuses: []api.UpdateStatus{api.UpdateStatusPending, api.UpdateStatusReady},
			wantStoredFiles:      []string{"x86_64/IncusOS.efi.gz", provisioning.UpdateManifestFilename},
			wantRemovedFiles:     0,
			wantRemovedUpdates:   0,
		},
		{
			name:     "error - invalid version",
			source:   "https://updates.example.com",
			version:  "../202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			assertErr:            errassert.ValidationError,
			wantUUID:             uuid.Nil,
			wantAssignedChannels: nil,
			wantUpsertedStatuses: nil,
			wantStoredFiles:      nil,
			wantRemovedFiles:     0,
			wantRemovedUpdates:   0,
		},
		{
			name:     "error - no update source configured",
			source:   "",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, provisioning.ErrUpdateSourceNotConfigured, a...)
			},
			wantUUID:             uuid.Nil,
			wantAssignedChannels: nil,
			wantUpsertedStatuses: nil,
			wantStoredFiles:      nil,
			wantRemovedFiles:     0,
			wantRemovedUpdates:   0,
		},
		{
			name:     "error - source.GetByVersion",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			sourceGetByVersionErr: boom.Error,

			assertErr:            boom.ErrorIs,
			wantUUID:             uuid.Nil,
			wantAssignedChannels: nil,
			wantUpsertedStatuses: nil,
			wantStoredFiles:      nil,
			wantRemovedFiles:     0,
			wantRemovedUpdates:   0,
		},
		{
			name:     "error - file filter expression",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: `fromBase64("~invalid") == ""`,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			assertErr:            errassert.Contains("illegal base64 data"),
			wantUUID:             uuid.Nil,
			wantAssignedChannels: nil,
			wantUpsertedStatuses: nil,
			wantStoredFiles:      nil,
			wantRemovedFiles:     0,
			wantRemovedUpdates:   0,
		},
		{
			name:     "error - localMemberID",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     boom.Error,
			sourceUpdate:         sourceUpdate,

			assertErr:            boom.ErrorIs,
			wantUUID:             uuid.Nil,
			wantAssignedChannels: nil,
			wantUpsertedStatuses: nil,
			wantStoredFiles:      nil,
			wantRemovedFiles:     0,
			wantRemovedUpdates:   0,
		},
		{
			name:     "error - Validate",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         invalidSeverityUpdate,

			assertErr:            errassert.ValidationErrorContains("validation of severity failed"),
			wantUUID:             uuid.Nil,
			wantAssignedChannels: nil,
			wantUpsertedStatuses: nil,
			wantStoredFiles:      nil,
			wantRemovedFiles:     0,
			wantRemovedUpdates:   0,
		},
		{
			name:     "error - filesRepo.UsageInformation",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			usageInformation: []queue.Item[domain.UsageInformation]{{Err: boom.Error}},

			assertErr:            boom.ErrorIs,
			wantUUID:             uuid.Nil,
			wantAssignedChannels: nil,
			wantUpsertedStatuses: nil,
			wantStoredFiles:      nil,
			wantRemovedFiles:     0,
			wantRemovedUpdates:   0,
		},
		{
			name:     "error - not enough space",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			usageInformation: []queue.Item[domain.UsageInformation]{{Value: usageInfoGiB(50, 0)}},

			assertErr:            errassert.DomainError(domain.ErrConstraintViolation, api.ErrorReasonInsufficientStorage),
			wantUUID:             uuid.Nil,
			wantAssignedChannels: nil,
			wantUpsertedStatuses: nil,
			wantStoredFiles:      nil,
			wantRemovedFiles:     0,
			wantRemovedUpdates:   0,
		},
		{
			name:     "error - update already present",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			usageInformation: []queue.Item[domain.UsageInformation]{{Value: usageInfoGiB(50, 10)}},
			repoGetByUUID:    []queue.Item[*provisioning.Update]{{Value: &provisioning.Update{}}},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				errassert.DomainError(domain.ErrConstraintViolation, "")(tt, err, a...)
				errassert.HintIs("Assign the present update to the channels instead.")(tt, err, a...)
			},
			wantUUID:             uuid.Nil,
			wantAssignedChannels: nil,
			wantUpsertedStatuses: nil,
			wantStoredFiles:      nil,
			wantRemovedFiles:     0,
			wantRemovedUpdates:   0,
		},
		{
			name:     "error - repo.GetByUUID",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			usageInformation: []queue.Item[domain.UsageInformation]{{Value: usageInfoGiB(50, 10)}},
			repoGetByUUID:    []queue.Item[*provisioning.Update]{{Err: boom.Error}},

			assertErr:            boom.ErrorIs,
			wantUUID:             uuid.Nil,
			wantAssignedChannels: nil,
			wantUpsertedStatuses: nil,
			wantStoredFiles:      nil,
			wantRemovedFiles:     0,
			wantRemovedUpdates:   0,
		},
		{
			name:     "error - repo.Upsert pending",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			usageInformation: []queue.Item[domain.UsageInformation]{{Value: usageInfoGiB(50, 10)}},
			repoGetByUUID:    []queue.Item[*provisioning.Update]{notFound},
			repoUpsert:       queue.Errs{boom.Error},

			assertErr:            boom.ErrorIs,
			wantUUID:             uuid.Nil,
			wantUpsertedStatuses: []api.UpdateStatus{api.UpdateStatusPending},
			wantAssignedChannels: nil,
			wantStoredFiles:      nil,
			wantRemovedFiles:     0,
			wantRemovedUpdates:   0,
		},
		{
			name:     "error - unknown channel",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: []string{"unknown"},

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			usageInformation:   []queue.Item[domain.UsageInformation]{{Value: usageInfoGiB(50, 10)}},
			repoGetByUUID:      []queue.Item[*provisioning.Update]{notFound},
			repoUpsert:         queue.Errs{nil},
			repoAssignChannels: queue.Errs{domain.ErrNotFound},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				errassert.DomainError(domain.ErrNotFound, "")(tt, err, a...)
				errassert.HintIs("Create the channel first or assign the update to an existing channel.")(tt, err, a...)
			},
			wantUUID:             uuid.Nil,
			wantAssignedChannels: [][]string{{"unknown"}},
			wantUpsertedStatuses: []api.UpdateStatus{api.UpdateStatusPending},
			wantStoredFiles:      nil,
			wantRemovedFiles:     0,
			wantRemovedUpdates:   0,
		},
		{
			name:     "error - repo.AssignChannels",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			usageInformation:   []queue.Item[domain.UsageInformation]{{Value: usageInfoGiB(50, 10)}},
			repoGetByUUID:      []queue.Item[*provisioning.Update]{notFound},
			repoUpsert:         queue.Errs{nil},
			repoAssignChannels: queue.Errs{boom.Error},

			assertErr:            boom.ErrorIs,
			wantUUID:             uuid.Nil,
			wantAssignedChannels: [][]string{{"stable"}},
			wantUpsertedStatuses: []api.UpdateStatus{api.UpdateStatusPending},
			wantStoredFiles:      nil,
			wantRemovedFiles:     0,
			wantRemovedUpdates:   0,
		},
		{
			name:     "error - repo.AssignChannels remove",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			usageInformation:   []queue.Item[domain.UsageInformation]{{Value: usageInfoGiB(50, 10)}},
			repoGetByUUID:      []queue.Item[*provisioning.Update]{notFound},
			repoUpsert:         queue.Errs{nil},
			repoAssignChannels: queue.Errs{nil, boom.Error},

			assertErr:            boom.ErrorIs,
			wantUUID:             uuid.Nil,
			wantAssignedChannels: [][]string{{"stable"}, nil},
			wantUpsertedStatuses: []api.UpdateStatus{api.UpdateStatusPending},
			wantStoredFiles:      nil,
			wantRemovedFiles:     0,
			wantRemovedUpdates:   0,
		},
		{
			name:     "error - download file",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			usageInformation: []queue.Item[domain.UsageInformation]{{Value: usageInfoGiB(50, 10)}},
			repoGetByUUID:    []queue.Item[*provisioning.Update]{notFound, pending, pending},
			repoUpsert:       queue.Errs{nil},
			sourceGetFile:    []queue.Item[io.ReadCloser]{{Err: boom.Error}},
			filesRepoDelete:  queue.Errs{errCleanup},
			repoDeleteByUUID: queue.Errs{errCleanup},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, boom.Error, a...)
				require.NotErrorIs(tt, err, errCleanup, a...)
			},
			wantUUID:             uuid.Nil,
			wantAssignedChannels: [][]string{{"stable"}, nil},
			wantUpsertedStatuses: []api.UpdateStatus{api.UpdateStatusPending},
			wantRemovedFiles:     1,
			wantRemovedUpdates:   1,
			wantStoredFiles:      nil,
		},
		{
			name:     "error - manifest",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			usageInformation:  []queue.Item[domain.UsageInformation]{{Value: usageInfoGiB(50, 10)}},
			repoGetByUUID:     []queue.Item[*provisioning.Update]{notFound, pending, pending},
			repoUpsert:        queue.Errs{nil},
			sourceGetFile:     dummyFile(),
			manifestExists:    []queue.Item[bool]{{Value: false}},
			sourceGetManifest: []queue.Item[[]byte]{{Err: boom.Error}},
			filesRepoDelete:   queue.Errs{nil},
			repoDeleteByUUID:  queue.Errs{nil},

			assertErr:            boom.ErrorIs,
			wantUUID:             uuid.Nil,
			wantAssignedChannels: [][]string{{"stable"}, nil},
			wantUpsertedStatuses: []api.UpdateStatus{api.UpdateStatusPending},
			wantStoredFiles:      []string{"x86_64/IncusOS.efi.gz"},
			wantRemovedFiles:     1,
			wantRemovedUpdates:   1,
		},
		{
			name:     "error - repo.Upsert ready",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			usageInformation:  []queue.Item[domain.UsageInformation]{{Value: usageInfoGiB(50, 10)}},
			repoGetByUUID:     []queue.Item[*provisioning.Update]{notFound, pending, pending, pending},
			repoUpsert:        queue.Errs{nil, boom.Error},
			sourceGetFile:     dummyFile(),
			manifestExists:    []queue.Item[bool]{{Value: false}},
			sourceGetManifest: []queue.Item[[]byte]{{Value: []byte(`manifest`)}},
			filesRepoDelete:   queue.Errs{nil},
			repoDeleteByUUID:  queue.Errs{nil},

			assertErr:            boom.ErrorIs,
			wantUUID:             uuid.Nil,
			wantAssignedChannels: [][]string{{"stable"}, nil},
			wantUpsertedStatuses: []api.UpdateStatus{api.UpdateStatusPending, api.UpdateStatusReady},
			wantStoredFiles:      []string{"x86_64/IncusOS.efi.gz", provisioning.UpdateManifestFilename},
			wantRemovedFiles:     1,
			wantRemovedUpdates:   1,
		},
		{
			name:     "error - repo.AssignChannels ready",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			usageInformation:   []queue.Item[domain.UsageInformation]{{Value: usageInfoGiB(50, 10)}},
			repoGetByUUID:      []queue.Item[*provisioning.Update]{notFound, pending, pending, pending},
			repoUpsert:         queue.Errs{nil, nil},
			repoAssignChannels: queue.Errs{nil, nil, boom.Error},
			sourceGetFile:      dummyFile(),
			manifestExists:     []queue.Item[bool]{{Value: false}},
			sourceGetManifest:  []queue.Item[[]byte]{{Value: []byte(`manifest`)}},
			filesRepoDelete:    queue.Errs{nil},
			repoDeleteByUUID:   queue.Errs{nil},

			assertErr:            boom.ErrorIs,
			wantUUID:             uuid.Nil,
			wantAssignedChannels: [][]string{{"stable"}, nil, {"stable"}},
			wantUpsertedStatuses: []api.UpdateStatus{api.UpdateStatusPending, api.UpdateStatusReady},
			wantStoredFiles:      []string{"x86_64/IncusOS.efi.gz", provisioning.UpdateManifestFilename},
			wantRemovedFiles:     1,
			wantRemovedUpdates:   1,
		},
		{
			name:     "error - update dropped before file download",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			usageInformation: []queue.Item[domain.UsageInformation]{{Value: usageInfoGiB(50, 10)}},
			repoGetByUUID:    []queue.Item[*provisioning.Update]{notFound, notFound, notFound},
			repoUpsert:       queue.Errs{nil},
			filesRepoDelete:  queue.Errs{nil},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				errassert.DomainError(domain.ErrConstraintViolation, "")(tt, err, a...)
				errassert.HintIs("Download the update again.")(tt, err, a...)
			},
			wantUUID:             uuid.Nil,
			wantAssignedChannels: [][]string{{"stable"}, nil},
			wantUpsertedStatuses: []api.UpdateStatus{api.UpdateStatusPending},
			wantStoredFiles:      nil,
			wantRemovedFiles:     1,
			wantRemovedUpdates:   0,
		},
		{
			name:     "error - update dropped before ready",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			usageInformation:  []queue.Item[domain.UsageInformation]{{Value: usageInfoGiB(50, 10)}},
			repoGetByUUID:     []queue.Item[*provisioning.Update]{notFound, pending, notFound, notFound},
			repoUpsert:        queue.Errs{nil},
			sourceGetFile:     dummyFile(),
			manifestExists:    []queue.Item[bool]{{Value: false}},
			sourceGetManifest: []queue.Item[[]byte]{{Value: []byte(`manifest`)}},
			filesRepoDelete:   queue.Errs{nil},

			assertErr:            errassert.DomainError(domain.ErrConstraintViolation, ""),
			wantUUID:             uuid.Nil,
			wantAssignedChannels: [][]string{{"stable"}, nil},
			wantUpsertedStatuses: []api.UpdateStatus{api.UpdateStatusPending},
			wantStoredFiles:      []string{"x86_64/IncusOS.efi.gz", provisioning.UpdateManifestFilename},
			wantRemovedFiles:     1,
			wantRemovedUpdates:   0,
		},
		{
			name:     "error - update stored again by this member",
			source:   "https://updates.example.com",
			version:  "202610272234",
			channels: nil,

			fileFilterExpression: x86FileFilter,
			localMemberIDErr:     nil,
			sourceUpdate:         sourceUpdate,

			usageInformation:  []queue.Item[domain.UsageInformation]{{Value: usageInfoGiB(50, 10)}},
			repoGetByUUID:     []queue.Item[*provisioning.Update]{notFound, pending, readyLocal, readyLocal},
			repoUpsert:        queue.Errs{nil},
			sourceGetFile:     dummyFile(),
			manifestExists:    []queue.Item[bool]{{Value: false}},
			sourceGetManifest: []queue.Item[[]byte]{{Value: []byte(`manifest`)}},

			assertErr:            errassert.DomainError(domain.ErrConstraintViolation, ""),
			wantUUID:             uuid.Nil,
			wantAssignedChannels: [][]string{{"stable"}, nil},
			wantUpsertedStatuses: []api.UpdateStatus{api.UpdateStatusPending},
			wantStoredFiles:      []string{"x86_64/IncusOS.efi.gz", provisioning.UpdateManifestFilename},
			wantRemovedFiles:     0,
			wantRemovedUpdates:   0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{
				HasIncusOSStateDirFunc: func() bool {
					return false
				},
			}, nil)

			certPEM, _, err := incustls.GenerateMemCert(true, false)
			require.NoError(t, err)

			err = config.UpdateUpdates(t.Context(), system.UpdatesPut{
				Source:                      tc.source,
				SignatureVerificationRootCA: string(certPEM),
				FileFilterExpression:        tc.fileFilterExpression,
				UpdatesDefaultChannel:       "stable",
				ServerDefaultChannel:        "stable",
			})
			require.NoError(t, err)

			var upsertedStatuses []api.UpdateStatus
			var assignedChannels [][]string

			repo := &repoMock.UpdateRepoMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Update, error) {
					return queue.Pop(t, &tc.repoGetByUUID)
				},
				UpsertFunc: func(ctx context.Context, update provisioning.Update) error {
					require.Equal(t, downloadLocalMemberID, update.MemberID, "expect the update to be stored by the local member")
					upsertedStatuses = append(upsertedStatuses, update.Status)
					return tc.repoUpsert.PopOrNil(t)
				},
				AssignChannelsFunc: func(ctx context.Context, id uuid.UUID, channelNames []string) error {
					assignedChannels = append(assignedChannels, channelNames)
					return tc.repoAssignChannels.PopOrNil(t)
				},
				DeleteByUUIDFunc: func(ctx context.Context, id uuid.UUID) error {
					return tc.repoDeleteByUUID.PopOrNil(t)
				},
			}

			var storedFiles []string

			repoUpdateFiles := &repoMock.UpdateFilesRepoMock{
				UsageInformationFunc: func(ctx context.Context) (domain.UsageInformation, error) {
					return queue.Pop(t, &tc.usageInformation)
				},
				ExistsFunc: func(ctx context.Context, update provisioning.Update, filename string) (bool, error) {
					return queue.Pop(t, &tc.manifestExists)
				},
				PutFunc: func(ctx context.Context, update provisioning.Update, filename string, content io.ReadCloser) (provisioning.CommitFunc, provisioning.CancelFunc, error) {
					_, err := io.ReadAll(content)
					require.NoError(t, err)

					storedFiles = append(storedFiles, filename)

					return func() error { return nil }, func() error { return nil }, nil
				},
				DeleteFunc: func(ctx context.Context, update provisioning.Update) error {
					return tc.filesRepoDelete.PopOrNil(t)
				},
			}

			source := &adapterMock.UpdateSourcePortMock{
				GetByVersionFunc: func(ctx context.Context, version string) (provisioning.Update, error) {
					require.Equal(t, tc.version, version, "expect the requested version to be passed to the update source")
					update := tc.sourceUpdate
					update.Files = slices.Clone(tc.sourceUpdate.Files)
					return update, tc.sourceGetByVersionErr
				},
				GetUpdateFileByFilenameUnverifiedFunc: func(ctx context.Context, update provisioning.Update, filename string) (io.ReadCloser, int, error) {
					rc, err := queue.Pop(t, &tc.sourceGetFile)
					return rc, 5, err
				},
				GetUpdateManifestFunc: func(ctx context.Context, update provisioning.Update) ([]byte, error) {
					return queue.Pop(t, &tc.sourceGetManifest)
				},
			}

			fileTargets := &adapterMock.UpdateFileTargetPortMock{
				LocalMemberIDFunc: func(ctx context.Context) (int64, error) {
					return downloadLocalMemberID, tc.localMemberIDErr
				},
			}

			updateSvc := provisioningUpdate.New(repo, repoUpdateFiles, source, nil, provisioningUpdate.WithFileTargets(fileTargets))
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			gotUUID, err := updateSvc.Download(t.Context(), tc.version, tc.channels)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantUUID, gotUUID, "unexpected update UUID")
			require.Equal(t, tc.wantAssignedChannels, assignedChannels, "unexpected channel assignments")
			require.Equal(t, tc.wantUpsertedStatuses, upsertedStatuses, "unexpected update states written to the repository")
			require.Equal(t, tc.wantStoredFiles, storedFiles, "unexpected files stored")
			require.Len(t, repoUpdateFiles.DeleteCalls(), tc.wantRemovedFiles, "unexpected removal of update files")
			require.Len(t, repo.DeleteByUUIDCalls(), tc.wantRemovedUpdates, "unexpected removal of update")
			require.Empty(t, tc.repoGetByUUID, "expect all update lookups to be consumed")
			require.Empty(t, tc.usageInformation, "expect all usage information calls to be consumed")
			require.Empty(t, tc.repoUpsert, "expect all upsert calls to be consumed")
			require.Empty(t, tc.repoAssignChannels, "expect all channel assignments to be consumed")
			require.Empty(t, tc.sourceGetFile, "expect all file downloads to be consumed")
			require.Empty(t, tc.manifestExists, "expect all manifest existence checks to be consumed")
			require.Empty(t, tc.sourceGetManifest, "expect all manifest fetches to be consumed")
		})
	}
}

func TestUpdateService_GetArchive(t *testing.T) {
	t.Parallel()

	updateID := uuidgen.FromPattern(t, "1")

	readyUpdate := provisioning.Update{
		UUID:        updateID,
		URL:         "/1",
		Status:      api.UpdateStatusReady,
		PublishedAt: time.Date(2026, 10, 27, 22, 34, 0, 0, time.UTC),
		Files: provisioning.UpdateFiles{
			{
				Filename: "x86_64/IncusOS.efi.gz",
			},
			{
				Filename: "x86_64/debug/debug.raw.gz",
			},
		},
	}

	type fileContent struct {
		r    io.Reader
		size int
	}

	tests := []struct {
		name          string
		repoGetByUUID *provisioning.Update
		repoGetErr    error
		filesExist    []queue.Item[bool]
		filesGet      []queue.Item[fileContent]

		assertErr        require.ErrorAssertionFunc
		wantSize         int
		assertArchiveErr require.ErrorAssertionFunc
		wantArchiveLen   int
		wantEntries      []string
		wantContents     map[string]string
		wantOpenedFiles  int
	}{
		{
			name:          "success",
			repoGetByUUID: &readyUpdate,
			repoGetErr:    nil,
			filesExist: []queue.Item[bool]{
				{Value: true},
				{Value: true},
				{Value: true},
			},
			filesGet: []queue.Item[fileContent]{
				{Value: fileContent{r: bytes.NewBufferString(`manifest`), size: 8}},
				{Value: fileContent{r: bytes.NewBufferString(`efi`), size: 3}},
				{Value: fileContent{r: bytes.NewBufferString(`debug`), size: 5}},
			},

			assertErr:        require.NoError,
			wantSize:         5120,
			assertArchiveErr: require.NoError,
			wantArchiveLen:   5120,
			wantEntries: []string{
				"update.sjson",
				"x86_64/",
				"x86_64/IncusOS.efi.gz",
				"x86_64/debug/",
				"x86_64/debug/debug.raw.gz",
			},
			wantContents: map[string]string{
				"update.sjson":              "manifest",
				"x86_64/IncusOS.efi.gz":     "efi",
				"x86_64/debug/debug.raw.gz": "debug",
			},
			wantOpenedFiles: 3,
		},
		{
			name: "success - long file name",
			repoGetByUUID: &provisioning.Update{
				UUID:        updateID,
				Status:      api.UpdateStatusReady,
				PublishedAt: time.Date(2026, 10, 27, 22, 34, 0, 0, time.UTC),
				Files: provisioning.UpdateFiles{
					{
						Filename: longArchiveFilename,
					},
				},
			},
			repoGetErr: nil,
			filesExist: []queue.Item[bool]{
				{Value: true},
				{Value: true},
			},
			filesGet: []queue.Item[fileContent]{
				{Value: fileContent{r: bytes.NewBufferString(`manifest`), size: 8}},
				{Value: fileContent{r: bytes.NewBufferString(`long`), size: 4}},
			},

			assertErr:        require.NoError,
			wantSize:         4608,
			assertArchiveErr: require.NoError,
			wantArchiveLen:   4608,
			wantEntries: []string{
				"update.sjson",
				"x86_64/",
				longArchiveFilename,
			},
			wantContents: map[string]string{
				"update.sjson":      "manifest",
				longArchiveFilename: "long",
			},
			wantOpenedFiles: 2,
		},
		{
			name:          "error - repo.GetByUUID",
			repoGetByUUID: nil,
			repoGetErr:    boom.Error,
			filesExist:    nil,
			filesGet:      nil,

			assertErr:        boom.ErrorIs,
			wantSize:         0,
			assertArchiveErr: require.NoError,
			wantArchiveLen:   0,
			wantEntries:      nil,
			wantContents:     nil,
			wantOpenedFiles:  0,
		},
		{
			name: "error - update not ready",
			repoGetByUUID: &provisioning.Update{
				UUID:   updateID,
				Status: api.UpdateStatusPending,
			},
			repoGetErr: nil,
			filesExist: nil,
			filesGet:   nil,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				errassert.DomainError(domain.ErrOperationNotPermitted, "")(tt, err, a...)
				errassert.HintIs("Wait for the download of the update to complete.")(tt, err, a...)
			},
			wantSize:         0,
			assertArchiveErr: require.NoError,
			wantArchiveLen:   0,
			wantEntries:      nil,
			wantContents:     nil,
			wantOpenedFiles:  0,
		},
		{
			name:          "error - filesRepo.Exists",
			repoGetByUUID: &readyUpdate,
			repoGetErr:    nil,
			filesExist: []queue.Item[bool]{
				{Err: boom.Error},
			},
			filesGet: nil,

			assertErr:        boom.ErrorIs,
			wantSize:         0,
			assertArchiveErr: require.NoError,
			wantArchiveLen:   0,
			wantEntries:      nil,
			wantContents:     nil,
			wantOpenedFiles:  0,
		},
		{
			name:          "error - manifest missing",
			repoGetByUUID: &readyUpdate,
			repoGetErr:    nil,
			filesExist: []queue.Item[bool]{
				{Value: false},
			},
			filesGet: nil,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				errassert.DomainError(domain.ErrNotFound, "")(tt, err, a...)
				errassert.UserMessageContains("has no signed manifest")(tt, err, a...)
				errassert.HintIs("A refresh fetches the manifest as long as the update source still provides it. Otherwise, export the update from another Operations Center that has the manifest.")(tt, err, a...)
			},
			wantSize:         0,
			assertArchiveErr: require.NoError,
			wantArchiveLen:   0,
			wantEntries:      nil,
			wantContents:     nil,
			wantOpenedFiles:  0,
		},
		{
			name: "error - manifest missing, update without source URL",
			repoGetByUUID: &provisioning.Update{
				UUID:   updateID,
				Status: api.UpdateStatusReady,
			},
			repoGetErr: nil,
			filesExist: []queue.Item[bool]{
				{Value: false},
			},
			filesGet: nil,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				errassert.DomainError(domain.ErrNotFound, "")(tt, err, a...)
				errassert.UserMessageContains("has no signed manifest")(tt, err, a...)
				errassert.HintIs("Import the update again from an archive that contains its signed manifest.")(tt, err, a...)
			},
			wantSize:         0,
			assertArchiveErr: require.NoError,
			wantArchiveLen:   0,
			wantEntries:      nil,
			wantContents:     nil,
			wantOpenedFiles:  0,
		},
		{
			name:          "error - update file missing",
			repoGetByUUID: &readyUpdate,
			repoGetErr:    nil,
			filesExist: []queue.Item[bool]{
				{Value: true},
				{Value: false},
			},
			filesGet: nil,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				errassert.DomainError(domain.ErrNotFound, "")(tt, err, a...)
				errassert.UserMessageContains(`File "x86_64/IncusOS.efi.gz"`)(tt, err, a...)
				errassert.HintIs("Refresh the updates to download the missing files.")(tt, err, a...)
			},
			wantSize:         0,
			assertArchiveErr: require.NoError,
			wantArchiveLen:   0,
			wantEntries:      nil,
			wantContents:     nil,
			wantOpenedFiles:  0,
		},
		{
			name:          "error - filesRepo.Get",
			repoGetByUUID: &readyUpdate,
			repoGetErr:    nil,
			filesExist: []queue.Item[bool]{
				{Value: true},
				{Value: true},
				{Value: true},
			},
			filesGet: []queue.Item[fileContent]{
				{Value: fileContent{r: bytes.NewBufferString(`manifest`), size: 8}},
				{Err: boom.Error},
			},

			assertErr:        boom.ErrorIs,
			wantSize:         0,
			assertArchiveErr: require.NoError,
			wantArchiveLen:   0,
			wantEntries:      nil,
			wantContents:     nil,
			wantOpenedFiles:  1,
		},
		{
			name:          "error - read file while writing the archive",
			repoGetByUUID: &readyUpdate,
			repoGetErr:    nil,
			filesExist: []queue.Item[bool]{
				{Value: true},
				{Value: true},
				{Value: true},
			},
			filesGet: []queue.Item[fileContent]{
				{Value: fileContent{r: iotest.ErrReader(boom.Error), size: 8}},
				{Value: fileContent{r: bytes.NewBufferString(`efi`), size: 3}},
				{Value: fileContent{r: bytes.NewBufferString(`debug`), size: 5}},
			},

			assertErr:        require.NoError,
			wantSize:         5120,
			assertArchiveErr: boom.ErrorIs,
			wantArchiveLen:   512,
			wantEntries: []string{
				"update.sjson",
			},
			wantContents:    map[string]string{},
			wantOpenedFiles: 3,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var openedFiles []*closeCountingReader

			repo := &repoMock.UpdateRepoMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Update, error) {
					return tc.repoGetByUUID, tc.repoGetErr
				},
			}

			repoUpdateFiles := &repoMock.UpdateFilesRepoMock{
				ExistsFunc: func(ctx context.Context, update provisioning.Update, filename string) (bool, error) {
					return queue.Pop(t, &tc.filesExist)
				},
				GetFunc: func(ctx context.Context, update provisioning.Update, filename string) (io.ReadCloser, int, error) {
					value, err := queue.Pop(t, &tc.filesGet)
					if err != nil {
						return nil, 0, err
					}

					file := &closeCountingReader{Reader: value.r}
					openedFiles = append(openedFiles, file)

					return file, value.size, nil
				},
			}

			updateSvc := provisioningUpdate.New(repo, repoUpdateFiles, nil, nil)
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			rc, size, err := updateSvc.GetArchive(t.Context(), updateID)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantSize, size, "unexpected archive size")

			archive, readErr := readAll(rc)
			gotEntries, gotContents, archiveErr := readArchive(archive)
			tc.assertArchiveErr(t, errors.Join(readErr, archiveErr))
			require.Len(t, archive, tc.wantArchiveLen, "unexpected number of archive bytes")
			require.Equal(t, tc.wantEntries, gotEntries, "unexpected archive entries")
			require.Equal(t, tc.wantContents, gotContents, "unexpected archive content")
			require.Empty(t, tc.filesExist, "expect all existence checks to be consumed")
			require.Empty(t, tc.filesGet, "expect all file reads to be consumed")
			require.Len(t, openedFiles, tc.wantOpenedFiles, "unexpected number of opened files")

			// The writer closes the files after the pipe is closed.
			require.Eventually(t, func() bool {
				for _, file := range openedFiles {
					if file.closed.Load() == 0 {
						return false
					}
				}

				return true
			}, time.Second, 10*time.Millisecond, "expect all opened files to be closed")

			for _, file := range openedFiles {
				require.Equal(t, int32(1), file.closed.Load(), "expect each opened file to be closed exactly once")
			}
		})
	}
}

// closeCountingReader counts the calls of Close.
type closeCountingReader struct {
	io.Reader

	closed atomic.Int32
}

func (r *closeCountingReader) Close() error {
	r.closed.Add(1)
	return nil
}

// longArchiveFilename needs an extended tar header, because it is longer
// than 100 characters.
var longArchiveFilename = "x86_64/" + strings.Repeat("a", 150) + ".raw.gz"

// readAll returns the data read before an error. It accepts a nil reader.
func readAll(rc io.ReadCloser) ([]byte, error) {
	if rc == nil {
		return nil, nil
	}

	defer rc.Close()

	return io.ReadAll(rc)
}

// readArchive returns the entry names and the content of the regular files.
func readArchive(archive []byte) ([]string, map[string]string, error) {
	if archive == nil {
		return nil, nil, nil
	}

	var entries []string
	contents := map[string]string{}

	tr := tar.NewReader(bytes.NewReader(archive))
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return entries, contents, nil
		}

		if err != nil {
			return entries, contents, err
		}

		entries = append(entries, hdr.Name)

		if hdr.Typeflag != tar.TypeReg {
			continue
		}

		body, err := io.ReadAll(tr)
		if err != nil {
			return entries, contents, err
		}

		contents[hdr.Name] = string(body)
	}
}

func TestUpdateService_CleanupAll(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                   string
		filesRepoCleanupAllErr error
		repoGetAll             provisioning.Updates
		repoGetAllErr          error
		repoDeleteByUUID       queue.Errs

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success",
			repoGetAll: provisioning.Updates{
				{
					UUID: uuid.MustParse("3b9d0f85-67b4-480e-b369-fef25e9d8ccc"),
				},
				{
					UUID: uuid.MustParse("ce9b4489-cc2e-4726-9103-ea22d07a2110"),
				},
			},

			assertErr: require.NoError,
		},
		{
			name:                   "error - filesRepo.CleanupAll",
			filesRepoCleanupAllErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:          "error - repo.GetAll",
			repoGetAllErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - repo.DeleteByID",
			repoGetAll: provisioning.Updates{
				{
					UUID: uuid.MustParse("3b9d0f85-67b4-480e-b369-fef25e9d8ccc"),
				},
				{
					UUID: uuid.MustParse("ce9b4489-cc2e-4726-9103-ea22d07a2110"),
				},
			},
			repoDeleteByUUID: queue.Errs{
				boom.Error,
			},

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.UpdateRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Updates, error) {
					return tc.repoGetAll, tc.repoGetAllErr
				},
				DeleteByUUIDFunc: func(ctx context.Context, id uuid.UUID) error {
					return tc.repoDeleteByUUID.PopOrNil(t)
				},
			}

			repoUpdateFiles := &repoMock.UpdateFilesRepoMock{
				CleanupAllFunc: func(ctx context.Context) error {
					return tc.filesRepoCleanupAllErr
				},
			}

			updateSvc := provisioningUpdate.New(repo, repoUpdateFiles, nil, nil)
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			err := updateSvc.CleanupAll(context.Background())

			// Assert
			tc.assertErr(t, err)
			require.Empty(t, tc.repoDeleteByUUID)
		})
	}
}

func TestUpdateService_Prune(t *testing.T) {
	t.Parallel()

	type fileDetail struct {
		rc   io.ReadCloser
		size int
	}

	tests := []struct {
		name             string
		repoGetAll       provisioning.Updates
		repoGetAllErr    error
		filesRepoGet     []queue.Item[fileDetail]
		filesRepoDelete  queue.Errs
		repoDeleteByUUID queue.Errs

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success",
			repoGetAll: provisioning.Updates{
				{
					UUID:   uuidgen.FromPattern(t, "1"),
					Status: api.UpdateStatusPending,
				},
				{ // This update is kept.
					UUID:   uuidgen.FromPattern(t, "2"),
					Status: api.UpdateStatusReady,
					Files: provisioning.UpdateFiles{
						{
							Filename: "somefile.txt",
							Size:     1,
						},
					},
				},
				{ // This update is incomplete.
					UUID:   uuidgen.FromPattern(t, "3"),
					Status: api.UpdateStatusReady,
					Files: provisioning.UpdateFiles{
						{
							Filename: "missing.txt",
							Size:     1,
						},
					},
				},
			},
			filesRepoGet: []queue.Item[fileDetail]{
				{ // Update 2, somefile.txt
					Value: fileDetail{
						rc:   io.NopCloser(bytes.NewBuffer([]byte(`2`))),
						size: 1,
					},
				},
				{ // Update 3, missing.txt
					Err: os.ErrNotExist,
				},
			},

			assertErr: require.NoError,
		},
		{
			name:          "error - repo.GetAll",
			repoGetAllErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - filesRepo.Delete",
			repoGetAll: provisioning.Updates{
				{
					UUID:   uuid.MustParse("3b9d0f85-67b4-480e-b369-fef25e9d8ccc"),
					Status: api.UpdateStatusPending,
				},
				{
					UUID:   uuid.MustParse("ce9b4489-cc2e-4726-9103-ea22d07a2110"),
					Status: api.UpdateStatusPending,
				},
			},
			filesRepoDelete: queue.Errs{
				boom.Error,
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - repo.DeleteByID",
			repoGetAll: provisioning.Updates{
				{
					UUID:   uuid.MustParse("3b9d0f85-67b4-480e-b369-fef25e9d8ccc"),
					Status: api.UpdateStatusPending,
				},
				{
					UUID:   uuid.MustParse("ce9b4489-cc2e-4726-9103-ea22d07a2110"),
					Status: api.UpdateStatusPending,
				},
			},
			repoDeleteByUUID: queue.Errs{
				boom.Error,
			},

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.UpdateRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Updates, error) {
					return tc.repoGetAll, tc.repoGetAllErr
				},
				DeleteByUUIDFunc: func(ctx context.Context, id uuid.UUID) error {
					return tc.repoDeleteByUUID.PopOrNil(t)
				},
			}

			repoUpdateFiles := &repoMock.UpdateFilesRepoMock{
				GetFunc: func(ctx context.Context, update provisioning.Update, filename string) (io.ReadCloser, int, error) {
					fileDetails, err := queue.Pop(t, &tc.filesRepoGet)
					return fileDetails.rc, fileDetails.size, err
				},
				DeleteFunc: func(ctx context.Context, update provisioning.Update) error {
					require.False(t, transaction.IsActive(ctx), "expect the files to be removed after the transaction")
					return tc.filesRepoDelete.PopOrNil(t)
				},
			}

			updateSvc := provisioningUpdate.New(repo, repoUpdateFiles, nil, nil)
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			err := updateSvc.Prune(context.Background())

			// Assert
			tc.assertErr(t, err)
			require.Empty(t, tc.repoDeleteByUUID)
		})
	}
}

// Not parallel, since it registers the transactor of all transactions.
func TestUpdateService_Prune_retry(t *testing.T) {
	// Setup
	retrytx.Register(t)

	pending := provisioning.Update{
		UUID:   uuidgen.FromPattern(t, "1"),
		Status: api.UpdateStatusPending,
	}

	ready := provisioning.Update{
		UUID:   uuidgen.FromPattern(t, "2"),
		Status: api.UpdateStatusReady,
	}

	repoDeleteByUUID := queue.Errs{
		errors.New("database is locked"),
		nil,
	}

	repo := &repoMock.UpdateRepoMock{
		GetAllFunc: func(ctx context.Context) (provisioning.Updates, error) {
			return provisioning.Updates{pending, ready}, nil
		},
		DeleteByUUIDFunc: func(ctx context.Context, id uuid.UUID) error {
			return repoDeleteByUUID.PopOrNil(t)
		},
	}

	repoUpdateFiles := &repoMock.UpdateFilesRepoMock{
		DeleteFunc: func(ctx context.Context, update provisioning.Update) error {
			return nil
		},
	}

	updateSvc := provisioningUpdate.New(repo, repoUpdateFiles, nil, nil)
	t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

	// Run test
	err := updateSvc.Prune(t.Context())

	// Assert
	require.NoError(t, err)
	require.Empty(t, repoDeleteByUUID, "expect the transaction to be retried once")
	require.Len(t, repoUpdateFiles.DeleteCalls(), 1, "expect the files of the pending update to be removed once")
	require.Equal(t, pending, repoUpdateFiles.DeleteCalls()[0].Update)
}

func TestUpdateService_Prune_fileTargets(t *testing.T) {
	t.Parallel()

	localReady := provisioning.Update{UUID: uuidgen.FromPattern(t, "1"), Status: api.UpdateStatusReady, MemberID: 1, Files: provisioning.UpdateFiles{{Filename: "file", Size: 1}}}
	remoteReady := provisioning.Update{UUID: uuidgen.FromPattern(t, "2"), Status: api.UpdateStatusReady, MemberID: 2}
	remoteIncomplete := provisioning.Update{UUID: uuidgen.FromPattern(t, "3"), Status: api.UpdateStatusReady, MemberID: 2}
	remotePending := provisioning.Update{UUID: uuidgen.FromPattern(t, "4"), Status: api.UpdateStatusPending, MemberID: 2}
	unreachableReady := provisioning.Update{UUID: uuidgen.FromPattern(t, "5"), Status: api.UpdateStatusReady, MemberID: 3}
	unreachablePending := provisioning.Update{UUID: uuidgen.FromPattern(t, "6"), Status: api.UpdateStatusPending, MemberID: 3}

	var deletedRows []uuid.UUID
	repo := &repoMock.UpdateRepoMock{
		GetAllFunc: func(ctx context.Context) (provisioning.Updates, error) {
			return provisioning.Updates{localReady, remoteReady, remoteIncomplete, remotePending, unreachableReady, unreachablePending}, nil
		},
		DeleteByUUIDFunc: func(ctx context.Context, id uuid.UUID) error {
			deletedRows = append(deletedRows, id)
			return nil
		},
	}

	repoUpdateFiles := &repoMock.UpdateFilesRepoMock{
		GetFunc: func(ctx context.Context, update provisioning.Update, filename string) (io.ReadCloser, int, error) {
			return io.NopCloser(bytes.NewBufferString("1")), 1, nil
		},
	}

	var remoteDeleted []uuid.UUID
	fileTargets := &adapterMock.UpdateFileTargetPortMock{
		LocalMemberIDFunc: func(ctx context.Context) (int64, error) {
			return 1, nil
		},
		CheckFilesFunc: func(ctx context.Context, memberID int64, updates provisioning.Updates) ([]uuid.UUID, error) {
			if memberID == 3 {
				return nil, domain.ErrUnavailable
			}

			require.ElementsMatch(t, provisioning.Updates{remoteReady, remoteIncomplete}, updates)

			return []uuid.UUID{remoteIncomplete.UUID}, nil
		},
		DeleteFilesFunc: func(ctx context.Context, update provisioning.Update) error {
			remoteDeleted = append(remoteDeleted, update.UUID)
			if update.MemberID == 3 {
				return domain.ErrUnavailable
			}

			return nil
		},
	}

	updateSvc := provisioningUpdate.New(repo, repoUpdateFiles, nil, nil, provisioningUpdate.WithFileTargets(fileTargets))
	t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

	err := updateSvc.Prune(t.Context())
	require.NoError(t, err, "expect an unavailable member not to fail the prune")

	require.ElementsMatch(t, []uuid.UUID{remoteIncomplete.UUID, remotePending.UUID, unreachablePending.UUID}, deletedRows, "expect the ready updates of the unreachable member to be kept and its pending updates to be removed")
	require.ElementsMatch(t, []uuid.UUID{remoteIncomplete.UUID, remotePending.UUID, unreachablePending.UUID}, remoteDeleted, "expect the files of the removed updates to be deleted, also on the unreachable member")
}

func TestUpdateService_GetAll(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		repoGetAllUpdates provisioning.Updates
		repoGetAllErr     error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:              "success",
			repoGetAllUpdates: provisioning.Updates{},

			assertErr: require.NoError,
		},
		{
			name:          "error - repo",
			repoGetAllErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.UpdateRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Updates, error) {
					return tc.repoGetAllUpdates, tc.repoGetAllErr
				},
			}

			updateSvc := provisioningUpdate.New(repo, nil, nil, nil)
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			updates, err := updateSvc.GetAll(context.Background())

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.repoGetAllUpdates, updates)
		})
	}
}

func TestUpdateService_GetAllWithFilter(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                                   string
		filter                                 provisioning.UpdateFilter
		repoGetAllXXX                          provisioning.Updates
		repoGetXXXErr                          error
		repoGetUpdatesByAssignedChannelName    provisioning.Updates
		repoGetUpdatesByAssignedChannelNameErr error

		assertErr require.ErrorAssertionFunc
		count     int
	}{
		{
			name: "success",
			filter: provisioning.UpdateFilter{
				Origin: new("one"),
			},
			repoGetAllXXX: provisioning.Updates{
				provisioning.Update{
					UUID: uuid.MustParse(`1b6b5509-a9a6-419f-855f-7a8618ce76ad`),
				},
				provisioning.Update{
					UUID: uuid.MustParse(`689396f9-cf05-4776-a567-38014d37f861`),
				},
			},

			assertErr: require.NoError,
			count:     2,
		},
		{
			name: "success - with upstream channel",
			filter: provisioning.UpdateFilter{
				Origin:          new("one"),
				UpstreamChannel: new("stable"),
			},
			repoGetAllXXX: provisioning.Updates{
				provisioning.Update{
					UUID:             uuid.MustParse(`1b6b5509-a9a6-419f-855f-7a8618ce76ad`),
					UpstreamChannels: []string{"stable", "daily"},
				},
				provisioning.Update{
					UUID:             uuid.MustParse(`689396f9-cf05-4776-a567-38014d37f861`),
					UpstreamChannels: []string{"daily"},
				},
			},

			assertErr: require.NoError,
			count:     1,
		},
		{
			name: "success - with channel",
			filter: provisioning.UpdateFilter{
				Origin:  new("one"),
				Channel: new("stable"),
			},
			repoGetAllXXX: provisioning.Updates{
				provisioning.Update{
					UUID:             uuid.MustParse(`1b6b5509-a9a6-419f-855f-7a8618ce76ad`),
					UpstreamChannels: []string{"stable", "daily"},
				},
				provisioning.Update{
					UUID:             uuid.MustParse(`689396f9-cf05-4776-a567-38014d37f861`),
					UpstreamChannels: []string{"daily"},
				},
			},

			assertErr: require.NoError,
			count:     2,
		},
		{
			name:          "error - repo",
			repoGetXXXErr: boom.Error,

			assertErr: boom.ErrorIs,
			count:     0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.UpdateRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Updates, error) {
					return tc.repoGetAllXXX, tc.repoGetXXXErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					return tc.repoGetAllXXX, tc.repoGetXXXErr
				},
				GetUpdatesByAssignedChannelNameFunc: func(ctx context.Context, name string, filter ...provisioning.UpdateFilter) (provisioning.Updates, error) {
					return tc.repoGetAllXXX, tc.repoGetXXXErr
				},
			}

			serverSvc := provisioningUpdate.New(repo, nil, nil, nil)
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			server, err := serverSvc.GetAllWithFilter(context.Background(), tc.filter)

			// Assert
			tc.assertErr(t, err)
			require.Len(t, server, tc.count)
		})
	}
}

func TestUpdateService_GetAllUUIDs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		repoGetAllUUIDs    []uuid.UUID
		repoGetAllUUIDsErr error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success",
			repoGetAllUUIDs: []uuid.UUID{
				uuid.MustParse(`8926daa1-3a48-4739-9a82-e32ebd22d343`),
				uuid.MustParse(`84156d67-0bcb-4b60-ac23-2c67f552fb8c`),
			},

			assertErr: require.NoError,
		},
		{
			name:               "error - repo",
			repoGetAllUUIDsErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.UpdateRepoMock{
				GetAllUUIDsFunc: func(ctx context.Context) ([]uuid.UUID, error) {
					return tc.repoGetAllUUIDs, tc.repoGetAllUUIDsErr
				},
			}

			updateSvc := provisioningUpdate.New(repo, nil, nil, nil)
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			updates, err := updateSvc.GetAllUUIDs(context.Background())

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.repoGetAllUUIDs, updates)
		})
	}
}

func TestUpdateService_GetAllUUIDsWithFilter(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                                   string
		filter                                 provisioning.UpdateFilter
		repoGetAllUUIDs                        []uuid.UUID
		repoGetAllUUIDsErr                     error
		repoGetAll                             provisioning.Updates
		repoGetAllErr                          error
		repoGetAllWithFilter                   provisioning.Updates
		repoGetUpdatesByAssignedChannelName    provisioning.Updates
		repoGetUpdatesByAssignedChannelNameErr error

		assertErr require.ErrorAssertionFunc
		wantUUIDs []uuid.UUID
	}{
		{
			name:   "success",
			filter: provisioning.UpdateFilter{},
			repoGetAllUUIDs: []uuid.UUID{
				uuid.MustParse(`8926daa1-3a48-4739-9a82-e32ebd22d343`),
				uuid.MustParse(`84156d67-0bcb-4b60-ac23-2c67f552fb8c`),
			},

			assertErr: require.NoError,
			wantUUIDs: []uuid.UUID{
				uuid.MustParse(`8926daa1-3a48-4739-9a82-e32ebd22d343`),
				uuid.MustParse(`84156d67-0bcb-4b60-ac23-2c67f552fb8c`),
			},
		},
		{
			name: "success - with upstream channel",
			filter: provisioning.UpdateFilter{
				UpstreamChannel: new("stable"),
			},
			repoGetAll: provisioning.Updates{
				{
					UUID:             uuid.MustParse(`8926daa1-3a48-4739-9a82-e32ebd22d343`),
					UpstreamChannels: []string{"stable", "daily"},
				},
				{
					UUID:             uuid.MustParse(`84156d67-0bcb-4b60-ac23-2c67f552fb8c`),
					UpstreamChannels: []string{"daily"},
				},
			},

			assertErr: require.NoError,
			wantUUIDs: []uuid.UUID{
				uuid.MustParse(`8926daa1-3a48-4739-9a82-e32ebd22d343`),
			},
		},
		{
			name: "success - with update channel",
			filter: provisioning.UpdateFilter{
				Channel: new("stable"),
			},
			repoGetUpdatesByAssignedChannelName: provisioning.Updates{
				{
					UUID: uuid.MustParse(`84156d67-0bcb-4b60-ac23-2c67f552fb8c`),
				},
			},

			assertErr: require.NoError,
			wantUUIDs: []uuid.UUID{
				uuid.MustParse(`84156d67-0bcb-4b60-ac23-2c67f552fb8c`),
			},
		},
		{
			name: "success - with origin",
			filter: provisioning.UpdateFilter{
				Origin: new("images.linuxcontainers.org"),
			},
			repoGetAllWithFilter: provisioning.Updates{
				{
					UUID: uuid.MustParse(`8926daa1-3a48-4739-9a82-e32ebd22d343`),
				},
			},

			assertErr: require.NoError,
			wantUUIDs: []uuid.UUID{
				uuid.MustParse(`8926daa1-3a48-4739-9a82-e32ebd22d343`),
			},
		},
		{
			name:               "error - repo",
			repoGetAllUUIDsErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - repo",
			filter: provisioning.UpdateFilter{
				UpstreamChannel: new("stable"),
			},
			repoGetAllErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - repo with update channel",
			filter: provisioning.UpdateFilter{
				Channel: new("stable"),
			},
			repoGetUpdatesByAssignedChannelNameErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.UpdateRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Updates, error) {
					return tc.repoGetAll, tc.repoGetAllErr
				},
				GetAllUUIDsFunc: func(ctx context.Context) ([]uuid.UUID, error) {
					return tc.repoGetAllUUIDs, tc.repoGetAllUUIDsErr
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					return tc.repoGetAllWithFilter, nil
				},
				GetUpdatesByAssignedChannelNameFunc: func(ctx context.Context, name string, filter ...provisioning.UpdateFilter) (provisioning.Updates, error) {
					return tc.repoGetUpdatesByAssignedChannelName, tc.repoGetUpdatesByAssignedChannelNameErr
				},
			}

			serverSvc := provisioningUpdate.New(repo, nil, nil, nil)
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			serverIDs, err := serverSvc.GetAllUUIDsWithFilter(context.Background(), tc.filter)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantUUIDs, serverIDs)
		})
	}
}

func TestUpdateService_GetUpdatesByAssignedChannelName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                                   string
		filter                                 provisioning.UpdateFilter
		repoGetUpdatesByAssignedChannelName    provisioning.Updates
		repoGetUpdatesByAssignedChannelNameErr error

		assertErr require.ErrorAssertionFunc
		count     int
	}{
		{
			name:   "success",
			filter: provisioning.UpdateFilter{},
			repoGetUpdatesByAssignedChannelName: []provisioning.Update{
				{
					ID: 1,
				},
				{
					ID: 2,
				},
			},

			assertErr: require.NoError,
			count:     2,
		},
		{
			name:                                   "error - repo.GetUpdatesByAssignedChannelName",
			repoGetUpdatesByAssignedChannelNameErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.UpdateRepoMock{
				GetUpdatesByAssignedChannelNameFunc: func(ctx context.Context, name string, filter ...provisioning.UpdateFilter) (provisioning.Updates, error) {
					return tc.repoGetUpdatesByAssignedChannelName, tc.repoGetUpdatesByAssignedChannelNameErr
				},
			}

			serverSvc := provisioningUpdate.New(repo, nil, nil, nil)
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			serverIDs, err := serverSvc.GetUpdatesByAssignedChannelName(context.Background(), "stable")

			// Assert
			tc.assertErr(t, err)
			require.Len(t, serverIDs, tc.count)
		})
	}
}

func TestUpdateService_GetByUUID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                string
		idArg               uuid.UUID
		repoGetByUUIDUpdate *provisioning.Update
		repoGetByUUIDErr    error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:                "success",
			idArg:               uuid.MustParse(`13595731-843c-441e-9cf3-6c2869624cc8`),
			repoGetByUUIDUpdate: &provisioning.Update{},

			assertErr: require.NoError,
		},
		{
			name:             "error - repo",
			idArg:            uuid.MustParse(`13595731-843c-441e-9cf3-6c2869624cc8`),
			repoGetByUUIDErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.UpdateRepoMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Update, error) {
					return tc.repoGetByUUIDUpdate, tc.repoGetByUUIDErr
				},
			}

			updateSvc := provisioningUpdate.New(repo, nil, nil, nil)
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			update, err := updateSvc.GetByUUID(context.Background(), tc.idArg)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.repoGetByUUIDUpdate, update)
		})
	}
}

func TestUpdateService_Update(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                  string
		updateArg             provisioning.Update
		repoAssignChannelsErr error
		repoUpsertErr         error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success",
			updateArg: provisioning.Update{
				Severity: images.UpdateSeverityLow,
				Status:   api.UpdateStatusReady,
			},

			assertErr: require.NoError,
		},
		{
			name: "error - validation - invalid severity",
			updateArg: provisioning.Update{
				Severity: images.UpdateSeverity("invalid"), // invalid
				Status:   api.UpdateStatusReady,
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name: "error - repo.AssignChannels",
			updateArg: provisioning.Update{
				Severity: images.UpdateSeverityLow,
				Status:   api.UpdateStatusReady,
			},
			repoAssignChannelsErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - repo.Upsert",
			updateArg: provisioning.Update{
				Severity: images.UpdateSeverityLow,
				Status:   api.UpdateStatusReady,
			},
			repoUpsertErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.UpdateRepoMock{
				AssignChannelsFunc: func(ctx context.Context, id uuid.UUID, channelNames []string) error {
					return tc.repoAssignChannelsErr
				},
				UpsertFunc: func(ctx context.Context, update provisioning.Update) error {
					return tc.repoUpsertErr
				},
			}

			updateSvc := provisioningUpdate.New(repo, nil, nil, nil)
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			err := updateSvc.Update(t.Context(), tc.updateArg)

			// Assert
			tc.assertErr(t, err)
		})
	}
}

func TestUpdateService_GetChangelog(t *testing.T) {
	t.Parallel()

	updateV1UUID := uuidgen.FromPattern(t, "1")
	updateV2UUID := uuidgen.FromPattern(t, "2")

	manifestAsGZReadCloser := func(t *testing.T, m any) io.ReadCloser {
		t.Helper()

		manifestJSON, err := json.Marshal(m)
		require.NoError(t, err)

		buf := bytes.NewBuffer(nil)

		writer := gzip.NewWriter(buf)
		_, err = writer.Write(manifestJSON)
		require.NoError(t, err)
		err = writer.Close()
		require.NoError(t, err)

		return io.NopCloser(buf)
	}

	tests := []struct {
		name               string
		currentIDArg       uuid.UUID
		priorIDArg         uuid.UUID
		architectureArg    images.UpdateFileArchitecture
		repoGetByUUID      []queue.Item[*provisioning.Update]
		repoUpdateFilesGet []queue.Item[io.ReadCloser]

		assertErr     require.ErrorAssertionFunc
		assertLog     log.MatcherFunc
		wantChangelog api.UpdateChangelog
	}{
		{
			name:            "success - same UUID",
			currentIDArg:    updateV1UUID,
			priorIDArg:      updateV1UUID,
			architectureArg: images.UpdateFileArchitecture64BitX86,

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name:            "success",
			currentIDArg:    updateV2UUID,
			priorIDArg:      updateV1UUID,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			repoGetByUUID: []queue.Item[*provisioning.Update]{
				// current
				{
					Value: &provisioning.Update{
						UUID:    updateV2UUID,
						Version: "2",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_2.manifest.json.gz",
							},
							{
								Type:     images.UpdateFileTypeImageRaw, // not image manifest
								Filename: "file_2.gz",
							},
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "file_2.manifest.json.gz", // skip filename without architecture
							},
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "aarch64/file_2.manifest.json.gz", // architecture missmatch
							},
						},
					},
				},
				// prior
				{
					Value: &provisioning.Update{
						UUID:    updateV1UUID,
						Version: "1",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_1.manifest.json.gz",
							},
						},
					},
				},
			},
			repoUpdateFilesGet: []queue.Item[io.ReadCloser]{
				// current
				{
					Value: manifestAsGZReadCloser(t, manifests.IncusOSManifest{
						Artifacts: []manifests.IncusOSArtifacts{
							{
								Name:    "foo",
								Version: "2",
							},
						},
					}),
				},
				// prior
				{
					Value: manifestAsGZReadCloser(t, manifests.IncusOSManifest{
						Artifacts: []manifests.IncusOSArtifacts{
							{
								Name:    "foo",
								Version: "1",
							},
						},
					}),
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
			wantChangelog: images.Changelog{
				CurrentVersion: "2",
				PriorVersion:   "1",
				Components: map[string]images.ChangelogEntries{
					"file": {
						Updated: []string{"foo version 1 to version 2"},
					},
				},
			},
		},
		{
			name:            "success - no prior",
			currentIDArg:    updateV2UUID,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			repoGetByUUID: []queue.Item[*provisioning.Update]{
				// current
				{
					Value: &provisioning.Update{
						UUID:    updateV2UUID,
						Version: "2",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_2.manifest.json.gz",
							},
						},
					},
				},
			},
			repoUpdateFilesGet: []queue.Item[io.ReadCloser]{
				// current
				{
					Value: manifestAsGZReadCloser(t, manifests.IncusOSManifest{
						Artifacts: []manifests.IncusOSArtifacts{
							{
								Name:    "foo",
								Version: "2",
							},
						},
					}),
				},
			},

			assertErr: require.NoError,
			assertLog: log.Empty,
			wantChangelog: images.Changelog{
				CurrentVersion: "2",
				Components: map[string]images.ChangelogEntries{
					"file": {
						Added: []string{"foo version 2"},
					},
				},
			},
		},

		{
			name:            "error - GetByUUID - current",
			currentIDArg:    updateV2UUID,
			priorIDArg:      updateV1UUID,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			repoGetByUUID: []queue.Item[*provisioning.Update]{
				// current
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:            "error - GetByUUID - prior",
			currentIDArg:    updateV2UUID,
			priorIDArg:      updateV1UUID,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			repoGetByUUID: []queue.Item[*provisioning.Update]{
				// current
				{
					Value: &provisioning.Update{},
				},
				// prior
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:            "error - current version not after prior version",
			currentIDArg:    updateV1UUID,
			priorIDArg:      updateV2UUID,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			repoGetByUUID: []queue.Item[*provisioning.Update]{
				// current
				{
					Value: &provisioning.Update{
						UUID:    updateV1UUID,
						Version: "1",
					},
				},
				// prior
				{
					Value: &provisioning.Update{
						UUID:    updateV2UUID,
						Version: "2",
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
				require.ErrorContains(t, err, `Version of current update "11111111-1111-1111-1111-111111111111" (1) is not after version of prior update "22222222-2222-2222-2222-222222222222" (2)`)
			},
			assertLog: log.Empty,
		},
		{
			name:            "error - repoUpdateFilesGet",
			currentIDArg:    updateV2UUID,
			priorIDArg:      updateV1UUID,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			repoGetByUUID: []queue.Item[*provisioning.Update]{
				// current
				{
					Value: &provisioning.Update{
						UUID:    updateV2UUID,
						Version: "2",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_2.manifest.json.gz",
							},
						},
					},
				},
				// prior
				{
					Value: &provisioning.Update{
						UUID:    updateV1UUID,
						Version: "1",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_1.manifest.json.gz",
							},
						},
					},
				},
			},
			repoUpdateFilesGet: []queue.Item[io.ReadCloser]{
				// current
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:            "error - read current manifest",
			currentIDArg:    updateV2UUID,
			priorIDArg:      updateV1UUID,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			repoGetByUUID: []queue.Item[*provisioning.Update]{
				// current
				{
					Value: &provisioning.Update{
						UUID:    updateV2UUID,
						Version: "2",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_2.manifest.json.gz",
							},
						},
					},
				},
				// prior
				{
					Value: &provisioning.Update{
						UUID:    updateV1UUID,
						Version: "1",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_1.manifest.json.gz",
							},
						},
					},
				},
			},
			repoUpdateFilesGet: []queue.Item[io.ReadCloser]{
				// current
				{
					Value: io.NopCloser(iotest.ErrReader(boom.Error)), // error reader
				},
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
		{
			name:            "error - unmarshal current manifest",
			currentIDArg:    updateV2UUID,
			priorIDArg:      updateV1UUID,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			repoGetByUUID: []queue.Item[*provisioning.Update]{
				// current
				{
					Value: &provisioning.Update{
						UUID:    updateV2UUID,
						Version: "2",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_2.manifest.json.gz",
							},
						},
					},
				},
				// prior
				{
					Value: &provisioning.Update{
						UUID:    updateV1UUID,
						Version: "1",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_1.manifest.json.gz",
							},
						},
					},
				},
			},
			repoUpdateFilesGet: []queue.Item[io.ReadCloser]{
				// current
				{
					Value: manifestAsGZReadCloser(t, []string{}), // fails to unmarshal to manifests.IncusOSManifest
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(t, err, "json: cannot unmarshal")
			},
			assertLog: log.Empty,
		},
		{
			name:            "prior - repoUpdateFilesGet",
			currentIDArg:    updateV2UUID,
			priorIDArg:      updateV1UUID,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			repoGetByUUID: []queue.Item[*provisioning.Update]{
				// current
				{
					Value: &provisioning.Update{
						UUID:    updateV2UUID,
						Version: "2",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_2.manifest.json.gz",
							},
						},
					},
				},
				// prior
				{
					Value: &provisioning.Update{
						UUID:    updateV1UUID,
						Version: "1",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_1.manifest.json.gz",
							},
						},
					},
				},
			},
			repoUpdateFilesGet: []queue.Item[io.ReadCloser]{
				// current
				{
					Value: manifestAsGZReadCloser(t, manifests.IncusOSManifest{
						Artifacts: []manifests.IncusOSArtifacts{
							{
								Name:    "foo",
								Version: "2",
							},
						},
					}),
				},
				// prior
				{
					Err: boom.Error,
				},
			},

			assertErr: require.NoError,
			assertLog: log.Contains(boom.Error.Error()),
			wantChangelog: images.Changelog{
				CurrentVersion: "2",
				PriorVersion:   "1",
				Components: map[string]images.ChangelogEntries{
					"file": {
						Added: []string{"foo version 2"},
					},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, false)

			repo := &repoMock.UpdateRepoMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Update, error) {
					return queue.Pop(t, &tc.repoGetByUUID)
				},
			}

			repoUpdateFiles := &repoMock.UpdateFilesRepoMock{
				GetFunc: func(ctx context.Context, update provisioning.Update, filename string) (io.ReadCloser, int, error) {
					rc, err := queue.Pop(t, &tc.repoUpdateFilesGet)
					return rc, 0, err
				},
			}

			updateSvc := provisioningUpdate.New(repo, repoUpdateFiles, nil, nil)
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			changelog, err := updateSvc.GetChangelog(ctx, tc.currentIDArg, tc.priorIDArg, tc.architectureArg)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
			require.Equal(t, tc.wantChangelog, changelog)

			require.Empty(t, tc.repoGetByUUID)
			require.Empty(t, tc.repoUpdateFilesGet)
		})
	}
}

func TestUpdateService_GetChangelogByChannel(t *testing.T) {
	t.Parallel()

	updateV1UUID := uuidgen.FromPattern(t, "1")
	updateV2UUID := uuidgen.FromPattern(t, "2")
	updateV2LocalUUID := uuidgen.FromPattern(t, "3")
	updateV2OtherUUID := uuidgen.FromPattern(t, "4")

	manifestAsGZReadCloser := func(t *testing.T, m any) io.ReadCloser {
		t.Helper()

		manifestJSON, err := json.Marshal(m)
		require.NoError(t, err)

		buf := bytes.NewBuffer(nil)

		writer := gzip.NewWriter(buf)
		_, err = writer.Write(manifestJSON)
		require.NoError(t, err)
		err = writer.Close()
		require.NoError(t, err)

		return io.NopCloser(buf)
	}

	tests := []struct {
		name               string
		currentIDArg       uuid.UUID
		channelNameArg     string
		upstreamArg        bool
		architectureArg    images.UpdateFileArchitecture
		repoGetAll         []queue.Item[provisioning.Updates]
		repoGetByUUID      []queue.Item[*provisioning.Update]
		repoUpdateFilesGet []queue.Item[io.ReadCloser]

		wantGetByUUIDIDs []uuid.UUID
		assertErr        require.ErrorAssertionFunc
		wantChangelog    api.UpdateChangelog
	}{
		{
			name:            "success - not upstream",
			currentIDArg:    updateV2UUID,
			channelNameArg:  "stable",
			upstreamArg:     false,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			repoGetAll: []queue.Item[provisioning.Updates]{
				{
					Value: provisioning.Updates{
						{
							UUID:     updateV2UUID,
							Version:  "2",
							Channels: []string{"stable"},
						},
						{
							UUID:     updateV1UUID,
							Version:  "1",
							Channels: []string{"stable"},
						},
					},
				},
			},
			repoGetByUUID: []queue.Item[*provisioning.Update]{
				// current
				{
					Value: &provisioning.Update{
						UUID:    updateV2UUID,
						Version: "2",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_2.manifest.json.gz",
							},
						},
					},
				},
				// prior
				{
					Value: &provisioning.Update{
						UUID:    updateV1UUID,
						Version: "1",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_1.manifest.json.gz",
							},
						},
					},
				},
			},
			repoUpdateFilesGet: []queue.Item[io.ReadCloser]{
				// current
				{
					Value: manifestAsGZReadCloser(t, manifests.IncusOSManifest{
						Artifacts: []manifests.IncusOSArtifacts{
							{
								Name:    "foo",
								Version: "2",
							},
						},
					}),
				},
				// prior
				{
					Value: manifestAsGZReadCloser(t, manifests.IncusOSManifest{
						Artifacts: []manifests.IncusOSArtifacts{
							{
								Name:    "foo",
								Version: "1",
							},
						},
					}),
				},
			},

			wantGetByUUIDIDs: []uuid.UUID{updateV2UUID, updateV1UUID},
			assertErr:        require.NoError,
			wantChangelog: images.Changelog{
				CurrentVersion: "2",
				PriorVersion:   "1",
				Channel:        "stable",
				Components: map[string]images.ChangelogEntries{
					"file": {
						Updated: []string{"foo version 1 to version 2"},
					},
				},
			},
		},
		{
			name:            "success - not upstream and no prior",
			currentIDArg:    updateV2UUID,
			channelNameArg:  "stable",
			upstreamArg:     false,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			repoGetAll: []queue.Item[provisioning.Updates]{
				{
					Value: provisioning.Updates{
						{
							UUID:     updateV2UUID,
							Version:  "2",
							Channels: []string{"stable"},
						},
						// prior missing
					},
				},
			},
			repoGetByUUID: []queue.Item[*provisioning.Update]{
				// current
				{
					Value: &provisioning.Update{
						UUID:    updateV2UUID,
						Version: "2",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_2.manifest.json.gz",
							},
						},
					},
				},
			},
			repoUpdateFilesGet: []queue.Item[io.ReadCloser]{
				// current
				{
					Value: manifestAsGZReadCloser(t, manifests.IncusOSManifest{
						Artifacts: []manifests.IncusOSArtifacts{
							{
								Name:    "foo",
								Version: "2",
							},
						},
					}),
				},
			},

			wantGetByUUIDIDs: []uuid.UUID{updateV2UUID},
			assertErr:        require.NoError,
			wantChangelog: images.Changelog{
				CurrentVersion: "2",
				Channel:        "stable",
				Components: map[string]images.ChangelogEntries{
					"file": {
						Added: []string{"foo version 2"},
					},
				},
			},
		},
		{
			name:            "success - upstream",
			currentIDArg:    updateV2UUID,
			channelNameArg:  "stable",
			upstreamArg:     true,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			repoGetAll: []queue.Item[provisioning.Updates]{
				{
					Value: provisioning.Updates{
						{
							UUID:             updateV2UUID,
							Version:          "2",
							UpstreamChannels: []string{"stable"},
						},
						{
							UUID:             updateV1UUID,
							Version:          "1",
							UpstreamChannels: []string{"stable"},
						},
					},
				},
			},
			repoGetByUUID: []queue.Item[*provisioning.Update]{
				// current
				{
					Value: &provisioning.Update{
						UUID:    updateV2UUID,
						Version: "2",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_2.manifest.json.gz",
							},
						},
					},
				},
				// prior
				{
					Value: &provisioning.Update{
						UUID:    updateV1UUID,
						Version: "1",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_1.manifest.json.gz",
							},
						},
					},
				},
			},
			repoUpdateFilesGet: []queue.Item[io.ReadCloser]{
				// current
				{
					Value: manifestAsGZReadCloser(t, manifests.IncusOSManifest{
						Artifacts: []manifests.IncusOSArtifacts{
							{
								Name:    "foo",
								Version: "2",
							},
						},
					}),
				},
				// prior
				{
					Value: manifestAsGZReadCloser(t, manifests.IncusOSManifest{
						Artifacts: []manifests.IncusOSArtifacts{
							{
								Name:    "foo",
								Version: "1",
							},
						},
					}),
				},
			},

			wantGetByUUIDIDs: []uuid.UUID{updateV2UUID, updateV1UUID},
			assertErr:        require.NoError,
			wantChangelog: images.Changelog{
				CurrentVersion: "2",
				PriorVersion:   "1",
				Channel:        "stable",
				Components: map[string]images.ChangelogEntries{
					"file": {
						Updated: []string{"foo version 1 to version 2"},
					},
				},
			},
		},
		{
			name:            "success - skip updates with same version",
			currentIDArg:    updateV2UUID,
			channelNameArg:  "stable",
			upstreamArg:     false,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			repoGetAll: []queue.Item[provisioning.Updates]{
				{
					Value: provisioning.Updates{
						{
							UUID:     updateV2LocalUUID,
							Version:  "2",
							Channels: []string{"stable"},
						},
						{
							UUID:     updateV2UUID,
							Version:  "2",
							Channels: []string{"stable"},
						},
						{
							UUID:     updateV2OtherUUID,
							Version:  "2",
							Channels: []string{"stable"},
						},
						{
							UUID:     updateV1UUID,
							Version:  "1",
							Channels: []string{"stable"},
						},
					},
				},
			},
			repoGetByUUID: []queue.Item[*provisioning.Update]{
				// current
				{
					Value: &provisioning.Update{
						UUID:    updateV2UUID,
						Version: "2",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_2.manifest.json.gz",
							},
						},
					},
				},
				// prior
				{
					Value: &provisioning.Update{
						UUID:    updateV1UUID,
						Version: "1",
						Files: provisioning.UpdateFiles{
							{
								Type:     images.UpdateFileTypeImageManifest,
								Filename: "x86_64/file_1.manifest.json.gz",
							},
						},
					},
				},
			},
			repoUpdateFilesGet: []queue.Item[io.ReadCloser]{
				// current
				{
					Value: manifestAsGZReadCloser(t, manifests.IncusOSManifest{
						Artifacts: []manifests.IncusOSArtifacts{
							{
								Name:    "foo",
								Version: "2",
							},
						},
					}),
				},
				// prior
				{
					Value: manifestAsGZReadCloser(t, manifests.IncusOSManifest{
						Artifacts: []manifests.IncusOSArtifacts{
							{
								Name:    "foo",
								Version: "1",
							},
						},
					}),
				},
			},

			wantGetByUUIDIDs: []uuid.UUID{updateV2UUID, updateV1UUID},
			assertErr:        require.NoError,
			wantChangelog: images.Changelog{
				CurrentVersion: "2",
				PriorVersion:   "1",
				Channel:        "stable",
				Components: map[string]images.ChangelogEntries{
					"file": {
						Updated: []string{"foo version 1 to version 2"},
					},
				},
			},
		},
		{
			name:            "error - GetAllWithFilter",
			currentIDArg:    updateV2UUID,
			channelNameArg:  "stable",
			upstreamArg:     false,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			repoGetAll: []queue.Item[provisioning.Updates]{
				{
					Err: boom.Error,
				},
			},

			wantGetByUUIDIDs: nil,
			assertErr:        boom.ErrorIs,
		},
		{
			name:            "error - currrent not found",
			currentIDArg:    updateV2UUID,
			channelNameArg:  "stable",
			upstreamArg:     false,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			repoGetAll: []queue.Item[provisioning.Updates]{
				{
					Value: provisioning.Updates{
						// updateV2UUID missing
						{
							UUID:     updateV1UUID,
							Version:  "1",
							Channels: []string{"stable"},
						},
					},
				},
			},

			wantGetByUUIDIDs: nil,
			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrNotFound)
			},
		},
		{
			name:            "error - Changelog",
			currentIDArg:    updateV2UUID,
			channelNameArg:  "stable",
			upstreamArg:     false,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			repoGetAll: []queue.Item[provisioning.Updates]{
				{
					Value: provisioning.Updates{
						{
							UUID:     updateV2UUID,
							Version:  "2",
							Channels: []string{"stable"},
						},
						{
							UUID:     updateV1UUID,
							Version:  "1",
							Channels: []string{"stable"},
						},
					},
				},
			},
			repoGetByUUID: []queue.Item[*provisioning.Update]{
				// current
				{
					Err: boom.Error,
				},
			},

			wantGetByUUIDIDs: []uuid.UUID{updateV2UUID},
			assertErr:        boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var gotGetByUUIDIDs []uuid.UUID
			repo := &repoMock.UpdateRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Updates, error) {
					return queue.Pop(t, &tc.repoGetAll)
				},
				GetUpdatesByAssignedChannelNameFunc: func(ctx context.Context, name string, filter ...provisioning.UpdateFilter) (provisioning.Updates, error) {
					return queue.Pop(t, &tc.repoGetAll)
				},
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Update, error) {
					gotGetByUUIDIDs = append(gotGetByUUIDIDs, id)
					return queue.Pop(t, &tc.repoGetByUUID)
				},
			}

			repoUpdateFiles := &repoMock.UpdateFilesRepoMock{
				GetFunc: func(ctx context.Context, update provisioning.Update, filename string) (io.ReadCloser, int, error) {
					rc, err := queue.Pop(t, &tc.repoUpdateFilesGet)
					return rc, 0, err
				},
			}

			updateSvc := provisioningUpdate.New(repo, repoUpdateFiles, nil, nil)
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			changelog, err := updateSvc.GetChangelogByChannel(t.Context(), tc.currentIDArg, tc.channelNameArg, tc.upstreamArg, tc.architectureArg)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantChangelog, changelog)
			require.Equal(t, tc.wantGetByUUIDIDs, gotGetByUUIDIDs, "expect the current and the prior update to be requested")

			require.Empty(t, tc.repoGetAll)
			require.Empty(t, tc.repoGetByUUID)
			require.Empty(t, tc.repoUpdateFilesGet)
		})
	}
}

func TestUpdateService_GetUpdateAllFiles(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                string
		idArg               uuid.UUID
		repoGetByUUIDUpdate *provisioning.Update
		repoGetByUUIDErr    error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:  "success",
			idArg: uuid.MustParse(`13595731-843c-441e-9cf3-6c2869624cc8`),
			repoGetByUUIDUpdate: &provisioning.Update{
				Files: provisioning.UpdateFiles{
					provisioning.UpdateFile{
						Filename: "dummy.txt",
						Size:     1,
					},
				},
			},

			assertErr: require.NoError,
		},
		{
			name:                "error - repo",
			idArg:               uuid.MustParse(`13595731-843c-441e-9cf3-6c2869624cc8`),
			repoGetByUUIDErr:    boom.Error,
			repoGetByUUIDUpdate: &provisioning.Update{},

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.UpdateRepoMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Update, error) {
					return tc.repoGetByUUIDUpdate, tc.repoGetByUUIDErr
				},
			}

			updateSvc := provisioningUpdate.New(repo, nil, nil, nil)
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			updateFiles, err := updateSvc.GetUpdateAllFiles(context.Background(), tc.idArg)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.repoGetByUUIDUpdate.Files, updateFiles)
		})
	}
}

func TestUpdateService_GetUpdateFileByFilename(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                         string
		idArg                        uuid.UUID
		repoGetByUUIDUpdate          *provisioning.Update
		repoGetByUUIDErr             error
		repoUpdateFilesGetReadCloser io.ReadCloser
		repoUpdateFilesGetSize       int
		repoUpdateFilesGetErr        error

		assertErr require.ErrorAssertionFunc
		wantBody  []byte
		wantSize  int
	}{
		{
			name:  "success",
			idArg: uuid.MustParse(`13595731-843c-441e-9cf3-6c2869624cc8`),
			repoGetByUUIDUpdate: &provisioning.Update{
				Origin: "mock",
				Files: provisioning.UpdateFiles{
					provisioning.UpdateFile{
						Filename: "foo.bar",
					},
				},
			},
			repoUpdateFilesGetReadCloser: io.NopCloser(bytes.NewBuffer([]byte("foobar"))),
			repoUpdateFilesGetSize:       6,

			assertErr: require.NoError,
			wantBody:  []byte("foobar"),
			wantSize:  6,
		},
		{
			name:             "error - repo",
			idArg:            uuid.MustParse(`13595731-843c-441e-9cf3-6c2869624cc8`),
			repoGetByUUIDErr: boom.Error,

			assertErr: boom.ErrorIs,
			wantBody:  []byte{},
		},
		{
			name:  "error - file not found",
			idArg: uuid.MustParse(`13595731-843c-441e-9cf3-6c2869624cc8`),
			repoGetByUUIDUpdate: &provisioning.Update{
				Files: provisioning.UpdateFiles{}, // foo.bar not included
			},

			assertErr: errassert.NotFoundErrorContains(`does not contain the file "foo.bar"`),
			wantBody:  []byte{},
		},
		{
			name:  "error - source",
			idArg: uuid.MustParse(`13595731-843c-441e-9cf3-6c2869624cc8`),
			repoGetByUUIDUpdate: &provisioning.Update{
				Origin: "mock",
				Files: provisioning.UpdateFiles{
					provisioning.UpdateFile{
						Filename: "foo.bar",
					},
				},
			},
			repoUpdateFilesGetReadCloser: io.NopCloser(bytes.NewBuffer([]byte{})),
			repoUpdateFilesGetErr:        boom.Error,

			assertErr: boom.ErrorIs,
			wantBody:  []byte{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.UpdateRepoMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Update, error) {
					return tc.repoGetByUUIDUpdate, tc.repoGetByUUIDErr
				},
			}

			repoUpdateFiles := &repoMock.UpdateFilesRepoMock{
				GetFunc: func(ctx context.Context, update provisioning.Update, filename string) (io.ReadCloser, int, error) {
					return tc.repoUpdateFilesGetReadCloser, tc.repoUpdateFilesGetSize, tc.repoUpdateFilesGetErr
				},
			}

			updateSvc := provisioningUpdate.New(repo, repoUpdateFiles, nil, nil)
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			rc, size, err := updateSvc.GetUpdateFileByFilename(context.Background(), tc.idArg, "foo.bar")

			// Assert
			tc.assertErr(t, err)
			if rc != nil {
				defer rc.Close()

				body, err := io.ReadAll(rc)

				require.NoError(t, err)
				require.Equal(t, tc.wantBody, body)
				require.Equal(t, tc.wantSize, size)
			}
		})
	}
}

func TestUpdateService_Refresh(t *testing.T) {
	updatePresentUUID := uuidgen.FromPattern(t, "01")
	updateNewUUID := uuidgen.FromPattern(t, "02")

	dateTime1 := time.Date(2025, 8, 21, 13, 4, 0, 0, time.UTC)
	dateTime2 := time.Date(2025, 8, 22, 13, 4, 0, 0, time.UTC)
	dateTime3 := time.Date(2025, 8, 23, 13, 4, 0, 0, time.UTC)

	tests := []struct {
		name                 string
		ctx                  context.Context
		source               string
		filterExpression     string
		fileFilterExpression string

		repoGetAllUpdates  provisioning.Updates
		repoGetAllErr      error
		repoUpsert         queue.Errs
		repoDeleteByUUID   queue.Errs
		repoAssignChannels queue.Errs

		repoUpdateFilesExist            []queue.Item[bool]
		repoUpdateFilesUsageInformation []queue.Item[domain.UsageInformation]
		repoUpdateFilesPut              []queue.Item[struct {
			commitErr error
			cancelErr error
		}]
		repoUpdateFilesDelete     queue.Errs
		repoUpdateFilesPruneFiles queue.Errs
		wantNoFilesDeleted        bool

		sourceGetLatestUpdates        provisioning.Updates
		sourceGetLatestErr            error
		sourceGetUpdateFileByFilename []queue.Item[struct {
			stream io.ReadCloser
			size   int
		}]

		repoUpdateFilesManifestExist []queue.Item[bool]
		repoUpdateFilesPutManifest   queue.Errs
		sourceGetUpdateManifest      []queue.Item[[]byte]

		serverSvcGetAll    provisioning.Servers
		serverSvcGetAllErr error

		assertErr require.ErrorAssertionFunc
	}{
		// Success cases
		{
			name:                 "success - no updates, no state in the DB",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: ``,

			assertErr: require.NoError,
		},
		{
			name:                 "success - one update, filtered",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `"stable" in upstream_channels`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					PublishedAt: dateTime2,
					UpstreamChannels: provisioning.UpdateUpstreamChannels{
						"daily",
					},
				},
			},

			assertErr: require.NoError,
		},
		{
			name:                 "success - one update, already present in DB",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					PublishedAt: dateTime2,
				},
			},
			repoGetAllUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					PublishedAt: dateTime1,
				},
			},

			assertErr: require.NoError,
		},
		{
			name: "success - enhanced example",
			// Update source presents two updates.
			// One update is filtered based on filter expression and therefore skipped.
			// The other update is not present. It consists of two files, from which
			// one is filtered because of file filter for architecture.
			// The file, which is downloaded has a valid sha256 checksum, one file is
			// filtered.
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `"stable" in upstream_channels`,
			fileFilterExpression: `applies_to_architecture(architecture, "x86_64")`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updateNewUUID,
					URL:         "/update",
					PublishedAt: dateTime2,
					Version:     "2",
					Status:      api.UpdateStatusUnknown,
					Severity:    images.UpdateSeverityNone,
					UpstreamChannels: provisioning.UpdateUpstreamChannels{
						"stable",
					},
					Files: provisioning.UpdateFiles{
						{
							Size: 5,

							// Generate hash: echo -n "dummy" | sha256sum
							Sha256: "b5a2c96250612366ea272ffac6d9744aaf4b45aacd96aa7cfcb931ee3b558259",

							Architecture: images.UpdateFileArchitecture64BitX86,
						},
						{
							// This file is filtered because of architecture.
							Size:         5,
							Architecture: images.UpdateFileArchitecture64BitARM,
						},
					},
				},
				{
					UUID:        updateNewUUID,
					URL:         "/update",
					PublishedAt: dateTime3,
					Version:     "3",
					Status:      api.UpdateStatusUnknown,
					Severity:    images.UpdateSeverityNone,
					UpstreamChannels: provisioning.UpdateUpstreamChannels{
						"daily", // This update is filtered based on filter expression
					},
					Files: provisioning.UpdateFiles{
						{
							Size: 5,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
				// 1st per update check
				{
					Value: usageInfoGiB(50, 10),
				},
			},

			sourceGetUpdateFileByFilename: []queue.Item[struct {
				stream io.ReadCloser
				size   int
			}]{
				{
					Value: struct {
						stream io.ReadCloser
						size   int
					}{
						stream: io.NopCloser(bytes.NewBufferString(`dummy`)),
						size:   5,
					},
				},
			},
			repoUpdateFilesPut: []queue.Item[struct {
				commitErr error
				cancelErr error
			}]{
				// Finally one file is stored.
				{},
			},
			serverSvcGetAll: provisioning.Servers{
				{
					Name: "server1",
					VersionData: api.ServerVersionData{
						OS: api.OSVersionData{
							Version: "1",
						},
					},
				},
			},

			repoUpdateFilesManifestExist: []queue.Item[bool]{
				{
					Value: false,
				},
			},
			sourceGetUpdateManifest: []queue.Item[[]byte]{
				{
					Value: []byte(`manifest`),
				},
			},
			repoUpdateFilesPutManifest: queue.Errs{nil},

			assertErr: require.NoError,
		},
		{
			name:                 "success - one update, which gets omitted, cleanup state in DB",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updateNewUUID,
					URL:         "/update",
					Status:      api.UpdateStatusUnknown,
					PublishedAt: dateTime3, // most recent update, but we always keep the most recent update from the DB and the test is configurued to only keep 1 update, so this gets omitted.
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{
				{
					UUID:        uuidgen.FromPattern(t, "03"),
					URL:         "/update",
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime1, // delete, since it is the older one.
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
				{
					UUID:        uuidgen.FromPattern(t, "04"),
					URL:         "/update",
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime3,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
				{
					UUID:        uuidgen.FromPattern(t, "05"),
					URL:         "/update",
					Status:      api.UpdateStatusPending,
					PublishedAt: dateTime3, // delete, since it is in pending for longer than grace period.
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
			},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
			},
			repoUpdateFilesExist: []queue.Item[bool]{
				// 04
				{
					Value: true,
				},
			},

			// 04 is no longer in the index, but the update source still provides
			// its manifest.
			repoUpdateFilesManifestExist: []queue.Item[bool]{
				{
					Value: false,
				},
			},
			sourceGetUpdateManifest: []queue.Item[[]byte]{
				{
					Value: []byte(`manifest`),
				},
			},
			repoUpdateFilesPutManifest: queue.Errs{nil},

			assertErr: require.NoError,
		},
		{
			name:                 "success - one update, which refreshes the current state from the db",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					URL:         "/update",
					Status:      api.UpdateStatusUnknown,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
							Filename:  "new_file",
							Size:      5,
							// Generate hash: echo -n "dummy" | sha256sum
							Sha256: "b5a2c96250612366ea272ffac6d9744aaf4b45aacd96aa7cfcb931ee3b558259",
						},
						{
							Component: images.UpdateFileComponentOS,
							Filename:  "present_file",
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					URL:         "/update",
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
							Filename:  "present_file",
						},
						{
							Component: images.UpdateFileComponentOS,
							Filename:  "obsolete_file",
						},
					},
				},
			},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
			},
			repoUpdateFilesExist: []queue.Item[bool]{
				// 01, new_file
				{
					Value: false,
				},
				// 01, present_file
				{
					Value: true,
				},
			},
			sourceGetUpdateFileByFilename: []queue.Item[struct {
				stream io.ReadCloser
				size   int
			}]{
				{
					Value: struct {
						stream io.ReadCloser
						size   int
					}{
						stream: io.NopCloser(bytes.NewBufferString(`dummy`)),
						size:   5,
					},
				},
			},
			repoUpdateFilesPut: []queue.Item[struct {
				commitErr error
				cancelErr error
			}]{
				// store new_file
				{},
			},

			repoUpdateFilesManifestExist: []queue.Item[bool]{
				{
					Value: true,
				},
			},

			assertErr: require.NoError,
		},

		// Error cases
		{
			name:   "error - source.GetLatest",
			ctx:    t.Context(),
			source: "https://updates.example.com",

			sourceGetLatestErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:             "error - filter expression run",
			ctx:              t.Context(),
			source:           "https://updates.example.com",
			filterExpression: `fromBase64("~invalid") == ""`, // invalid, returns runtime error during evauluation of the expression.

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					PublishedAt: dateTime2,
					UpstreamChannels: provisioning.UpdateUpstreamChannels{
						"daily",
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "illegal base64 data")
			},
		},
		{
			name:                 "error - file filter expression run - invalid",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `fromBase64("~invalid") == ""`, // invalid, returns runtime error during evauluation of the expression.

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					PublishedAt: dateTime2,
					Files: provisioning.UpdateFiles{
						{
							Architecture: "x86_64",
						},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "illegal base64 data")
			},
		},
		{
			name:                 "error - serverSvc.GetAll",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			serverSvcGetAllErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - repo.GetAll",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			repoGetAllErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - filesRepo.Delete",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			repoGetAllUpdates: provisioning.Updates{
				{
					UUID:        uuidgen.FromPattern(t, "01"),
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime2,
				},
				{
					UUID:        uuidgen.FromPattern(t, "02"),
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime3,
				},
			},
			repoUpdateFilesDelete: queue.Errs{
				boom.Error,
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - repo.DeleteByUUID",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			repoGetAllUpdates: provisioning.Updates{
				{
					UUID:        uuidgen.FromPattern(t, "01"),
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime2,
				},
				{
					UUID:        uuidgen.FromPattern(t, "02"),
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime3,
				},
			},
			repoDeleteByUUID: queue.Errs{
				boom.Error,
			},
			wantNoFilesDeleted: true,

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - toRefreshUpdates - filesRepo.PruneFiles",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,
			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					Status:      api.UpdateStatusUnknown,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
			},
			repoUpdateFilesPruneFiles: queue.Errs{
				boom.Error,
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - toRefreshUpdates - repo.Upsert",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,
			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					Status:      api.UpdateStatusUnknown,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
			},
			repoUpsert: queue.Errs{
				boom.Error,
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - toRefreshUpdates - filesRepo.Exist",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,
			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					Status:      api.UpdateStatusUnknown,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
			},
			repoUpdateFilesExist: []queue.Item[bool]{
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - toRefreshUpdates - filesRepo.UsageInformation",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,
			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					Status:      api.UpdateStatusUnknown,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
			},
			repoUpdateFilesExist: []queue.Item[bool]{
				{},
			},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - toRefreshUpdates - context canceled",
			ctx: func() context.Context {
				ctx, cancel := context.WithCancelCause(t.Context())
				cancel(boom.Error)
				return ctx
			}(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,
			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					Status:      api.UpdateStatusUnknown,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
			},
			repoUpdateFilesExist: []queue.Item[bool]{
				{},
			},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - toRefreshUpdates - downloadFile",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,
			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					Status:      api.UpdateStatusUnknown,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
			},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
			},
			repoUpdateFilesExist: []queue.Item[bool]{
				{},
			},
			sourceGetUpdateFileByFilename: []queue.Item[struct {
				stream io.ReadCloser
				size   int
			}]{
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - toDownloadUpdates - filesRepo.UsageInformation",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					PublishedAt: dateTime2,
					Status:      api.UpdateStatusUnknown,
					Severity:    images.UpdateSeverityNone,
					Files: provisioning.UpdateFiles{
						{
							Size: 5,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - toDownloadUpdates - filesRepo.UsageInformation - invalid total size",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					PublishedAt: dateTime2,
					Status:      api.UpdateStatusUnknown,
					Severity:    images.UpdateSeverityNone,
					Files: provisioning.UpdateFiles{
						{
							Size: 5,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(0, 0), // invalid total size
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Files repository reported an invalid total space: 0")
			},
		},
		{
			name:                 "error - toDownloadUpdates - not enough space available global",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					PublishedAt: dateTime2,
					Status:      api.UpdateStatusUnknown,
					Severity:    images.UpdateSeverityNone,
					Files: provisioning.UpdateFiles{
						{
							Size: 5,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 0), // no space available
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Not enough space available in the files repository")
			},
		},
		{
			name:                 "error - toDownloadUpdates - Validate",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					PublishedAt: dateTime2,
					Status:      api.UpdateStatusUnknown,
					Severity:    "invalid", // invalid
					Files: provisioning.UpdateFiles{
						{
							Size: 5,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name:                 "success - manifest is not stored, if the existence check fails",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					URL:         "/update",
					Status:      api.UpdateStatusUnknown,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
							Filename:  "present_file",
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					URL:         "/update",
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
							Filename:  "present_file",
						},
					},
				},
			},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
			},
			repoUpdateFilesExist: []queue.Item[bool]{
				// 01, present_file
				{
					Value: true,
				},
			},
			repoUpdateFilesPruneFiles: queue.Errs{nil},
			repoUpdateFilesManifestExist: []queue.Item[bool]{
				{
					Err: boom.Error,
				},
			},

			assertErr: require.NoError,
		},
		{
			name:                 "success - manifest is not stored, if the source fails",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					URL:         "/update",
					Status:      api.UpdateStatusUnknown,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
							Filename:  "present_file",
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					URL:         "/update",
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
							Filename:  "present_file",
						},
					},
				},
			},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
			},
			repoUpdateFilesExist: []queue.Item[bool]{
				// 01, present_file
				{
					Value: true,
				},
			},
			repoUpdateFilesPruneFiles: queue.Errs{nil},
			repoUpdateFilesManifestExist: []queue.Item[bool]{
				{
					Value: false,
				},
			},
			sourceGetUpdateManifest: []queue.Item[[]byte]{
				{
					Err: boom.Error,
				},
			},

			assertErr: require.NoError,
		},
		{
			name:                 "success - manifest is not fetched for an update without source URL",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					Status:      api.UpdateStatusUnknown,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
							Filename:  "present_file",
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
							Filename:  "present_file",
						},
					},
				},
			},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
			},
			repoUpdateFilesExist: []queue.Item[bool]{
				// 01, present_file
				{
					Value: true,
				},
			},
			repoUpdateFilesPruneFiles: queue.Errs{nil},

			assertErr: require.NoError,
		},
		{
			name:                 "success - manifest is not stored, if the write fails",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					URL:         "/update",
					Status:      api.UpdateStatusUnknown,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
							Filename:  "present_file",
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					URL:         "/update",
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime1,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
							Filename:  "present_file",
						},
					},
				},
			},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
			},
			repoUpdateFilesExist: []queue.Item[bool]{
				// 01, present_file
				{
					Value: true,
				},
			},
			repoUpdateFilesPruneFiles: queue.Errs{nil},
			repoUpdateFilesManifestExist: []queue.Item[bool]{
				{
					Value: false,
				},
			},
			sourceGetUpdateManifest: []queue.Item[[]byte]{
				{
					Value: []byte(`manifest`),
				},
			},
			repoUpdateFilesPutManifest: queue.Errs{boom.Error},

			assertErr: require.NoError,
		},
		{
			name:                 "error - toDownloadUpdates - repo.Upsert pending",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					PublishedAt: dateTime2,
					Status:      api.UpdateStatusUnknown,
					Severity:    images.UpdateSeverityNone,
					Files: provisioning.UpdateFiles{
						{
							Size: 5,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
			},
			repoUpsert: queue.Errs{
				// pending
				boom.Error,
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - toDownloadUpdates - not enough space available before download",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					PublishedAt: dateTime2,
					Status:      api.UpdateStatusUnknown,
					Severity:    images.UpdateSeverityNone,
					Files: provisioning.UpdateFiles{
						{
							Size: 5,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
				// 1st per update check
				{
					Value: usageInfoGiB(50, 0), // All space consumed
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Not enough space available in the files repository")
			},
		},
		{
			name: "error - toDownloadUpdates - context canceled",
			ctx: func() context.Context {
				ctx, cancel := context.WithCancelCause(t.Context())
				cancel(boom.Error)
				return ctx
			}(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					PublishedAt: dateTime2,
					Status:      api.UpdateStatusUnknown,
					Severity:    images.UpdateSeverityNone,
					Files: provisioning.UpdateFiles{
						{
							Size: 5,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
				// 1st per update check
				{
					Value: usageInfoGiB(50, 10),
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - toDownloadUpdates - source.GetUpdateFileByFilename",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					PublishedAt: dateTime2,
					Status:      api.UpdateStatusUnknown,
					Severity:    images.UpdateSeverityNone,
					Files: provisioning.UpdateFiles{
						{
							Size: 5,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
				// 1st per update check
				{
					Value: usageInfoGiB(50, 10),
				},
			},
			sourceGetUpdateFileByFilename: []queue.Item[struct {
				stream io.ReadCloser
				size   int
			}]{
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - toDownloadUpdates - filesRepo.Put",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					PublishedAt: dateTime2,
					Status:      api.UpdateStatusUnknown,
					Severity:    images.UpdateSeverityNone,
					Files: provisioning.UpdateFiles{
						{
							Size: 5,

							// Generate hash: echo -n "dummy" | sha256sum
							Sha256: "b5a2c96250612366ea272ffac6d9744aaf4b45aacd96aa7cfcb931ee3b558259",
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
				// 1st per update check
				{
					Value: usageInfoGiB(50, 10),
				},
			},
			sourceGetUpdateFileByFilename: []queue.Item[struct {
				stream io.ReadCloser
				size   int
			}]{
				{
					Value: struct {
						stream io.ReadCloser
						size   int
					}{
						stream: io.NopCloser(bytes.NewBufferString(`dummy`)),
						size:   5,
					},
				},
			},
			repoUpdateFilesPut: []queue.Item[struct {
				commitErr error
				cancelErr error
			}]{
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - toDownloadUpdates - filesRepo.Put - invalid sha256",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					PublishedAt: dateTime2,
					Status:      api.UpdateStatusUnknown,
					Severity:    images.UpdateSeverityNone,
					Files: provisioning.UpdateFiles{
						{
							Size: 5,

							Sha256: "invalid", // invalid hash
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
				// 1st per update check
				{
					Value: usageInfoGiB(50, 10),
				},
			},
			sourceGetUpdateFileByFilename: []queue.Item[struct {
				stream io.ReadCloser
				size   int
			}]{
				{
					Value: struct {
						stream io.ReadCloser
						size   int
					}{
						stream: io.NopCloser(bytes.NewBufferString(`dummy`)),
						size:   5,
					},
				},
			},
			repoUpdateFilesPut: []queue.Item[struct {
				commitErr error
				cancelErr error
			}]{
				{},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "does not match the checksum the manifest declares for it")
			},
		},
		{
			name:                 "error - toDownloadUpdates - filesRepo.Put - commit",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					PublishedAt: dateTime2,
					Status:      api.UpdateStatusUnknown,
					Severity:    images.UpdateSeverityNone,
					Files: provisioning.UpdateFiles{
						{
							Size: 5,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
				// 1st per update check
				{
					Value: usageInfoGiB(50, 10),
				},
			},
			sourceGetUpdateFileByFilename: []queue.Item[struct {
				stream io.ReadCloser
				size   int
			}]{
				{
					Value: struct {
						stream io.ReadCloser
						size   int
					}{
						stream: io.NopCloser(bytes.NewBufferString(`dummy`)),
						size:   5,
					},
				},
			},
			repoUpdateFilesPut: []queue.Item[struct {
				commitErr error
				cancelErr error
			}]{
				{
					Value: struct {
						commitErr error
						cancelErr error
					}{
						commitErr: boom.Error,
					},
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - toDownloadUpdates - filesRepo.Put - cancel",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					PublishedAt: dateTime2,
					Status:      api.UpdateStatusUnknown,
					Severity:    images.UpdateSeverityNone,
					Files: provisioning.UpdateFiles{
						{
							Size: 5,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
				// 1st per update check
				{
					Value: usageInfoGiB(50, 10),
				},
			},
			sourceGetUpdateFileByFilename: []queue.Item[struct {
				stream io.ReadCloser
				size   int
			}]{
				{
					Value: struct {
						stream io.ReadCloser
						size   int
					}{
						stream: io.NopCloser(bytes.NewBufferString(`dummy`)),
						size:   5,
					},
				},
			},
			repoUpdateFilesPut: []queue.Item[struct {
				commitErr error
				cancelErr error
			}]{
				{
					Value: struct {
						commitErr error
						cancelErr error
					}{
						cancelErr: boom.Error,
					},
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - toDownloadUpdates - repo.Upsert",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					URL:         "/update",
					PublishedAt: dateTime2,
					Status:      api.UpdateStatusUnknown,
					Severity:    images.UpdateSeverityNone,
					Files: provisioning.UpdateFiles{
						{
							Size: 5,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
				// 1st per update check
				{
					Value: usageInfoGiB(50, 10),
				},
			},
			repoUpsert: queue.Errs{
				// pending
				nil,
				// ready
				boom.Error,
			},
			sourceGetUpdateFileByFilename: []queue.Item[struct {
				stream io.ReadCloser
				size   int
			}]{
				{
					Value: struct {
						stream io.ReadCloser
						size   int
					}{
						stream: io.NopCloser(bytes.NewBufferString(`dummy`)),
						size:   5,
					},
				},
			},
			repoUpdateFilesPut: []queue.Item[struct {
				commitErr error
				cancelErr error
			}]{
				{},
			},

			repoUpdateFilesManifestExist: []queue.Item[bool]{
				{
					Value: true,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - toDownloadUpdates - repo.AssignChannels",
			ctx:                  t.Context(),
			source:               "https://updates.example.com",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			sourceGetLatestUpdates: provisioning.Updates{
				{
					UUID:        updatePresentUUID,
					URL:         "/update",
					PublishedAt: dateTime2,
					Status:      api.UpdateStatusUnknown,
					Severity:    images.UpdateSeverityNone,
					Files: provisioning.UpdateFiles{
						{
							Size: 5,
						},
					},
				},
			},
			repoGetAllUpdates: provisioning.Updates{},
			repoUpdateFilesUsageInformation: []queue.Item[domain.UsageInformation]{
				// global check
				{
					Value: usageInfoGiB(50, 10),
				},
				// 1st per update check
				{
					Value: usageInfoGiB(50, 10),
				},
			},
			repoAssignChannels: queue.Errs{
				boom.Error,
			},
			sourceGetUpdateFileByFilename: []queue.Item[struct {
				stream io.ReadCloser
				size   int
			}]{
				{
					Value: struct {
						stream io.ReadCloser
						size   int
					}{
						stream: io.NopCloser(bytes.NewBufferString(`dummy`)),
						size:   5,
					},
				},
			},
			repoUpdateFilesPut: []queue.Item[struct {
				commitErr error
				cancelErr error
			}]{
				{},
			},

			repoUpdateFilesManifestExist: []queue.Item[bool]{
				{
					Value: true,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:                 "error - no update source - cleanup state in DB",
			ctx:                  t.Context(),
			source:               "",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			repoGetAllUpdates: provisioning.Updates{
				{
					UUID:        uuidgen.FromPattern(t, "03"),
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime1, // delete, since it is the older one.
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
				{
					UUID:        uuidgen.FromPattern(t, "04"),
					Status:      api.UpdateStatusReady,
					PublishedAt: dateTime3,
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
				{
					UUID:        uuidgen.FromPattern(t, "05"),
					Status:      api.UpdateStatusPending,
					PublishedAt: dateTime3, // delete, since it is in pending for longer than grace period.
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
			},
			// 03 and 05 are deleted.
			repoUpdateFilesDelete: queue.Errs{nil, nil},
			repoDeleteByUUID:      queue.Errs{nil, nil},
			// 04 is refreshed.
			repoUpdateFilesPruneFiles: queue.Errs{nil},
			repoUpsert:                queue.Errs{nil},
			// Fails the test, if the source is queried.
			sourceGetLatestErr: boom.Error,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, provisioning.ErrUpdateSourceNotConfigured, a...)
			},
		},
		{
			name:                 "error - no update source - repo.DeleteByUUID",
			ctx:                  t.Context(),
			source:               "",
			filterExpression:     `true`,
			fileFilterExpression: `true`,

			repoGetAllUpdates: provisioning.Updates{
				{
					UUID:        uuidgen.FromPattern(t, "05"),
					Status:      api.UpdateStatusPending,
					PublishedAt: dateTime3, // delete, since it is in pending for longer than grace period.
					Channels:    []string{"stable"},
					Files: provisioning.UpdateFiles{
						{
							Component: images.UpdateFileComponentOS,
						},
					},
				},
			},
			// The files are only deleted once the records are gone.
			repoDeleteByUUID: queue.Errs{boom.Error},
			// Fails the test, if the source is queried.
			sourceGetLatestErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{
				HasIncusOSStateDirFunc: func() bool {
					return false
				},
			}, nil)

			// The download reads back the update it stored as pending.
			upserted := map[uuid.UUID]provisioning.Update{}
			repo := &repoMock.UpdateRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Updates, error) {
					return tc.repoGetAllUpdates, tc.repoGetAllErr
				},
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Update, error) {
					update, ok := upserted[id]
					if !ok {
						return nil, domain.ErrNotFound
					}

					return &update, nil
				},
				UpsertFunc: func(ctx context.Context, update provisioning.Update) error {
					err := tc.repoUpsert.PopOrNil(t)
					if err == nil {
						upserted[update.UUID] = update
					}

					return err
				},
				DeleteByUUIDFunc: func(ctx context.Context, id uuid.UUID) error {
					return tc.repoDeleteByUUID.PopOrNil(t)
				},
				AssignChannelsFunc: func(ctx context.Context, id uuid.UUID, channelNames []string) error {
					return tc.repoAssignChannels.PopOrNil(t)
				},
			}

			repoUpdateFiles := &repoMock.UpdateFilesRepoMock{
				ExistsFunc: func(ctx context.Context, update provisioning.Update, filename string) (bool, error) {
					if filename == provisioning.UpdateManifestFilename {
						return queue.Pop(t, &tc.repoUpdateFilesManifestExist)
					}

					return queue.Pop(t, &tc.repoUpdateFilesExist)
				},
				PutFunc: func(ctx context.Context, update provisioning.Update, filename string, content io.ReadCloser) (provisioning.CommitFunc, provisioning.CancelFunc, error) {
					_, err := io.ReadAll(content)
					require.NoError(t, err)

					if filename == provisioning.UpdateManifestFilename {
						err := tc.repoUpdateFilesPutManifest.PopOrNil(t)
						return func() error { return nil }, func() error { return nil }, err
					}

					value, err := queue.Pop(t, &tc.repoUpdateFilesPut)

					commitFunc := func() error { return value.commitErr }

					cancelFunc := func() error { return value.cancelErr }

					return commitFunc, cancelFunc, err
				},
				DeleteFunc: func(ctx context.Context, update provisioning.Update) error {
					if tc.wantNoFilesDeleted {
						t.Error("The files of an update are deleted, although the deletion of its record failed")
					}

					return tc.repoUpdateFilesDelete.PopOrNil(t)
				},
				PruneFilesFunc: func(ctx context.Context, update provisioning.Update) error {
					return tc.repoUpdateFilesPruneFiles.PopOrNil(t)
				},
				UsageInformationFunc: func(ctx context.Context) (domain.UsageInformation, error) {
					return queue.Pop(t, &tc.repoUpdateFilesUsageInformation)
				},
			}

			source := &adapterMock.UpdateSourcePortMock{
				GetLatestFunc: func(ctx context.Context, limit int) (provisioning.Updates, error) {
					return tc.sourceGetLatestUpdates, tc.sourceGetLatestErr
				},
				GetUpdateFileByFilenameUnverifiedFunc: func(ctx context.Context, update provisioning.Update, filename string) (io.ReadCloser, int, error) {
					value, err := queue.Pop(t, &tc.sourceGetUpdateFileByFilename)
					return value.stream, value.size, err
				},
				GetUpdateManifestFunc: func(ctx context.Context, update provisioning.Update) ([]byte, error) {
					return queue.Pop(t, &tc.sourceGetUpdateManifest)
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Servers, error) {
					return tc.serverSvcGetAll, tc.serverSvcGetAllErr
				},
			}

			certPEM, _, err := incustls.GenerateMemCert(true, false)
			require.NoError(t, err)

			err = config.UpdateUpdates(t.Context(), system.UpdatesPut{
				Source:                      tc.source,
				SignatureVerificationRootCA: string(certPEM),
				FilterExpression:            tc.filterExpression,
				FileFilterExpression:        tc.fileFilterExpression,
				UpdatesDefaultChannel:       "stable",
				ServerDefaultChannel:        "stable",
			})
			require.NoError(t, err)

			updateSvc := provisioningUpdate.New(
				repo,
				repoUpdateFiles,
				source,
				nil,
				provisioningUpdate.WithLatestLimit(1),
				provisioningUpdate.WithPendingGracePeriod(24*time.Hour),
			)
			updateSvc.SetServerService(serverSvc)
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			err = updateSvc.Refresh(tc.ctx)

			// Assert
			tc.assertErr(t, err)

			// Ensure queues are completely drained.
			require.Empty(t, tc.repoUpsert)
			require.Empty(t, tc.repoDeleteByUUID)
			require.Empty(t, tc.repoUpdateFilesExist)
			require.Empty(t, tc.repoUpdateFilesUsageInformation)
			require.Empty(t, tc.repoUpdateFilesPut)
			require.Empty(t, tc.repoUpdateFilesDelete)
			require.Empty(t, tc.repoUpdateFilesPruneFiles)
			require.Empty(t, tc.repoUpdateFilesManifestExist, "expect all manifest existence checks to be consumed")
			require.Empty(t, tc.repoUpdateFilesPutManifest, "expect all manifest writes to be consumed")
			require.Empty(t, tc.sourceGetUpdateManifest, "expect all manifest fetches to be consumed")
			require.Empty(t, tc.sourceGetUpdateFileByFilename)
		})
	}
}

func TestUpdateService_Refresh_droppedDownload(t *testing.T) {
	updateUUID := uuidgen.FromPattern(t, "01")

	type row struct {
		status   api.UpdateStatus
		memberID int64
	}

	// drop simulates moving the files of this member, which deletes the pending update.
	drop := func(rows map[uuid.UUID]provisioning.Update) {
		delete(rows, updateUUID)
	}

	tests := []struct {
		name string
		// onCommit runs when the file filename is stored. It changes the rows like another member does.
		onCommit                 func(rows map[uuid.UUID]provisioning.Update, filename string) error
		repoGetByUUIDErr         error
		repoUpdateFilesDeleteErr error

		assertErr       require.ErrorAssertionFunc
		wantStored      []string
		wantRows        map[uuid.UUID]row
		wantAssigned    []uuid.UUID
		wantFileDeletes []uuid.UUID
	}{
		{
			name: "a pending update becomes ready",
			onCommit: func(rows map[uuid.UUID]provisioning.Update, filename string) error {
				return nil
			},
			repoGetByUUIDErr:         nil,
			repoUpdateFilesDeleteErr: nil,

			assertErr:       require.NoError,
			wantStored:      []string{"a", "b"},
			wantRows:        map[uuid.UUID]row{updateUUID: {status: api.UpdateStatusReady, memberID: 1}},
			wantAssigned:    []uuid.UUID{updateUUID},
			wantFileDeletes: nil,
		},
		{
			name: "an update dropped between two files stops the download",
			onCommit: func(rows map[uuid.UUID]provisioning.Update, filename string) error {
				if filename == "a" {
					drop(rows)
				}

				return nil
			},
			repoGetByUUIDErr:         nil,
			repoUpdateFilesDeleteErr: nil,

			assertErr:       require.NoError,
			wantStored:      []string{"a"},
			wantRows:        map[uuid.UUID]row{},
			wantAssigned:    nil,
			wantFileDeletes: []uuid.UUID{updateUUID},
		},
		{
			name: "an update dropped during the download ignores the failed file",
			onCommit: func(rows map[uuid.UUID]provisioning.Update, filename string) error {
				drop(rows)
				return boom.Error
			},
			repoGetByUUIDErr:         nil,
			repoUpdateFilesDeleteErr: nil,

			assertErr:       require.NoError,
			wantStored:      []string{"a"},
			wantRows:        map[uuid.UUID]row{},
			wantAssigned:    nil,
			wantFileDeletes: []uuid.UUID{updateUUID},
		},
		{
			name: "an update dropped after the last file is not recreated",
			onCommit: func(rows map[uuid.UUID]provisioning.Update, filename string) error {
				if filename == "b" {
					drop(rows)
				}

				return nil
			},
			repoGetByUUIDErr:         nil,
			repoUpdateFilesDeleteErr: nil,

			assertErr:       require.NoError,
			wantStored:      []string{"a", "b"},
			wantRows:        map[uuid.UUID]row{},
			wantAssigned:    nil,
			wantFileDeletes: []uuid.UUID{updateUUID},
		},
		{
			name: "an update downloaded by another member meanwhile keeps its new member",
			onCommit: func(rows map[uuid.UUID]provisioning.Update, filename string) error {
				if filename == "b" {
					update := rows[updateUUID]
					update.MemberID = 2
					rows[updateUUID] = update
				}

				return nil
			},
			repoGetByUUIDErr:         nil,
			repoUpdateFilesDeleteErr: nil,

			assertErr:       require.NoError,
			wantStored:      []string{"a", "b"},
			wantRows:        map[uuid.UUID]row{updateUUID: {status: api.UpdateStatusPending, memberID: 2}},
			wantAssigned:    nil,
			wantFileDeletes: []uuid.UUID{updateUUID},
		},
		{
			name: "an update stored as ready on this member meanwhile keeps its files",
			onCommit: func(rows map[uuid.UUID]provisioning.Update, filename string) error {
				if filename == "b" {
					update := rows[updateUUID]
					update.Status = api.UpdateStatusReady
					rows[updateUUID] = update
				}

				return nil
			},
			repoGetByUUIDErr:         nil,
			repoUpdateFilesDeleteErr: nil,

			assertErr:       require.NoError,
			wantStored:      []string{"a", "b"},
			wantRows:        map[uuid.UUID]row{updateUUID: {status: api.UpdateStatusReady, memberID: 1}},
			wantAssigned:    nil,
			wantFileDeletes: nil,
		},
		{
			name: "a failed download of a pending update fails the refresh",
			onCommit: func(rows map[uuid.UUID]provisioning.Update, filename string) error {
				return boom.Error
			},
			repoGetByUUIDErr:         nil,
			repoUpdateFilesDeleteErr: nil,

			assertErr:       boom.ErrorIs,
			wantStored:      []string{"a"},
			wantRows:        map[uuid.UUID]row{updateUUID: {status: api.UpdateStatusPending, memberID: 1}},
			wantAssigned:    nil,
			wantFileDeletes: nil,
		},
		{
			name: "a failed deletion of the files of a dropped update fails the refresh",
			onCommit: func(rows map[uuid.UUID]provisioning.Update, filename string) error {
				drop(rows)
				return nil
			},
			repoGetByUUIDErr:         nil,
			repoUpdateFilesDeleteErr: boom.Error,

			assertErr:       boom.ErrorIs,
			wantStored:      []string{"a"},
			wantRows:        map[uuid.UUID]row{},
			wantAssigned:    nil,
			wantFileDeletes: []uuid.UUID{updateUUID},
		},
		{
			name: "a failed read of the update fails the refresh",
			onCommit: func(rows map[uuid.UUID]provisioning.Update, filename string) error {
				return nil
			},
			repoGetByUUIDErr:         boom.Error,
			repoUpdateFilesDeleteErr: nil,

			assertErr:       boom.ErrorIs,
			wantStored:      nil,
			wantRows:        map[uuid.UUID]row{updateUUID: {status: api.UpdateStatusPending, memberID: 1}},
			wantAssigned:    nil,
			wantFileDeletes: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{
				HasIncusOSStateDirFunc: func() bool {
					return false
				},
			}, nil)

			rows := map[uuid.UUID]provisioning.Update{}
			var assigned []uuid.UUID
			repo := &repoMock.UpdateRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Updates, error) {
					return nil, nil
				},
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Update, error) {
					update, ok := rows[id]
					if !ok {
						return nil, domain.ErrNotFound
					}

					return &update, tc.repoGetByUUIDErr
				},
				UpsertFunc: func(ctx context.Context, update provisioning.Update) error {
					rows[update.UUID] = update
					return nil
				},
				AssignChannelsFunc: func(ctx context.Context, id uuid.UUID, channelNames []string) error {
					assigned = append(assigned, id)
					return nil
				},
			}

			var stored []string
			var fileDeletes []uuid.UUID
			repoUpdateFiles := &repoMock.UpdateFilesRepoMock{
				PutFunc: func(ctx context.Context, update provisioning.Update, filename string, content io.ReadCloser) (provisioning.CommitFunc, provisioning.CancelFunc, error) {
					_, err := io.ReadAll(content)
					require.NoError(t, err)

					stored = append(stored, filename)

					commit := func() error { return tc.onCommit(rows, filename) }
					cancel := func() error { return nil }

					return commit, cancel, nil
				},
				DeleteFunc: func(ctx context.Context, update provisioning.Update) error {
					fileDeletes = append(fileDeletes, update.UUID)
					return tc.repoUpdateFilesDeleteErr
				},
				UsageInformationFunc: func(ctx context.Context) (domain.UsageInformation, error) {
					return usageInfoGiB(50, 10), nil
				},
			}

			source := &adapterMock.UpdateSourcePortMock{
				GetLatestFunc: func(ctx context.Context, limit int) (provisioning.Updates, error) {
					return provisioning.Updates{
						{
							UUID:     updateUUID,
							Version:  "1",
							Status:   api.UpdateStatusUnknown,
							Severity: images.UpdateSeverityNone,
							Files: provisioning.UpdateFiles{
								{Filename: "a", Size: 5},
								{Filename: "b", Size: 5},
							},
						},
					}, nil
				},
				GetUpdateFileByFilenameUnverifiedFunc: func(ctx context.Context, update provisioning.Update, filename string) (io.ReadCloser, int, error) {
					return io.NopCloser(bytes.NewBufferString(`dummy`)), 5, nil
				},
			}

			serverSvc := &serviceMock.ServerServiceMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Servers, error) {
					return nil, nil
				},
			}

			fileTargets := &adapterMock.UpdateFileTargetPortMock{
				LocalMemberIDFunc: func(ctx context.Context) (int64, error) {
					return 1, nil
				},
			}

			certPEM, _, err := incustls.GenerateMemCert(true, false)
			require.NoError(t, err)

			err = config.UpdateUpdates(t.Context(), system.UpdatesPut{
				Source:                      "https://updates.example.com",
				SignatureVerificationRootCA: string(certPEM),
				FilterExpression:            `true`,
				FileFilterExpression:        `true`,
				UpdatesDefaultChannel:       "stable",
				ServerDefaultChannel:        "stable",
			})
			require.NoError(t, err)

			updateSvc := provisioningUpdate.New(repo, repoUpdateFiles, source, serverSvc, provisioningUpdate.WithFileTargets(fileTargets))
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			// Run test
			err = updateSvc.Refresh(t.Context())

			// Assert
			tc.assertErr(t, err, "the error of the refresh")

			gotRows := map[uuid.UUID]row{}
			for id, update := range rows {
				gotRows[id] = row{status: update.Status, memberID: update.MemberID}
			}

			require.Equal(t, tc.wantStored, stored, "the files stored by the download")
			require.Equal(t, tc.wantRows, gotRows, "the status and the member of the updates in the repository")
			require.Equal(t, tc.wantAssigned, assigned, "the updates assigned to channels")
			require.Equal(t, tc.wantFileDeletes, fileDeletes, "the updates whose local files are deleted")
		})
	}
}

func TestUpdateService_RefreshLocalFiles(t *testing.T) {
	updateUUID := uuidgen.FromPattern(t, "01")

	tests := []struct {
		name        string
		source      string
		updateURL   string
		updateFiles provisioning.UpdateFiles

		repoUpdateFilesExist         []queue.Item[bool]
		sourceGetFile                []queue.Item[io.ReadCloser]
		repoUpdateFilesManifestExist []queue.Item[bool]
		sourceGetUpdateManifest      []queue.Item[[]byte]
		repoUpdateFilesPutManifest   queue.Errs

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name:        "success - manifest is stored",
			source:      "https://updates.example.com",
			updateURL:   "/1",
			updateFiles: nil,

			repoUpdateFilesExist: nil,
			sourceGetFile:        nil,
			repoUpdateFilesManifestExist: []queue.Item[bool]{
				{
					Value: false,
				},
			},
			sourceGetUpdateManifest: []queue.Item[[]byte]{
				{
					Value: []byte(`manifest`),
				},
			},
			repoUpdateFilesPutManifest: queue.Errs{nil},

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name:        "success - manifest is already present",
			source:      "https://updates.example.com",
			updateURL:   "/1",
			updateFiles: nil,

			repoUpdateFilesExist: nil,
			sourceGetFile:        nil,
			repoUpdateFilesManifestExist: []queue.Item[bool]{
				{
					Value: true,
				},
			},
			sourceGetUpdateManifest:    nil,
			repoUpdateFilesPutManifest: nil,

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name:        "success - manifest fetch fails",
			source:      "https://updates.example.com",
			updateURL:   "/1",
			updateFiles: nil,

			repoUpdateFilesExist: nil,
			sourceGetFile:        nil,
			repoUpdateFilesManifestExist: []queue.Item[bool]{
				{
					Value: false,
				},
			},
			sourceGetUpdateManifest: []queue.Item[[]byte]{
				{
					Err: boom.Error,
				},
			},
			repoUpdateFilesPutManifest: nil,

			assertErr: require.NoError,
			assertLog: log.Contains("Failed to store manifest of update"),
		},
		{
			name:        "success - update source does not provide the manifest",
			source:      "https://updates.example.com",
			updateURL:   "/1",
			updateFiles: nil,

			repoUpdateFilesExist: nil,
			sourceGetFile:        nil,
			repoUpdateFilesManifestExist: []queue.Item[bool]{
				{
					Value: false,
				},
			},
			sourceGetUpdateManifest: []queue.Item[[]byte]{
				{
					Err: domain.NewErrorf(domain.ErrNotFound, "", "Update source does not provide manifest of update %q", "1"),
				},
			},
			repoUpdateFilesPutManifest: nil,

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name:        "success - update without source URL",
			source:      "https://updates.example.com",
			updateURL:   "",
			updateFiles: nil,

			repoUpdateFilesExist:         nil,
			sourceGetFile:                nil,
			repoUpdateFilesManifestExist: nil,
			sourceGetUpdateManifest:      nil,
			repoUpdateFilesPutManifest:   nil,

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name:        "success - no update source configured",
			source:      "",
			updateURL:   "/1",
			updateFiles: nil,

			repoUpdateFilesExist:         nil,
			sourceGetFile:                nil,
			repoUpdateFilesManifestExist: nil,
			sourceGetUpdateManifest:      nil,
			repoUpdateFilesPutManifest:   nil,

			assertErr: require.NoError,
			assertLog: log.Empty,
		},
		{
			name:      "error - download missing file",
			source:    "https://updates.example.com",
			updateURL: "/1",
			updateFiles: provisioning.UpdateFiles{
				{
					Filename: "x86_64/IncusOS.efi.gz",
					Size:     5,
				},
			},

			repoUpdateFilesExist: []queue.Item[bool]{
				{
					Value: false,
				},
			},
			sourceGetFile: []queue.Item[io.ReadCloser]{
				{
					Err: boom.Error,
				},
			},
			repoUpdateFilesManifestExist: nil,
			sourceGetUpdateManifest:      nil,
			repoUpdateFilesPutManifest:   nil,

			assertErr: boom.ErrorIs,
			assertLog: log.Empty,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{
				HasIncusOSStateDirFunc: func() bool {
					return false
				},
			}, nil)

			certPEM, _, err := incustls.GenerateMemCert(true, false)
			require.NoError(t, err)

			err = config.UpdateUpdates(t.Context(), system.UpdatesPut{
				Source:                      tc.source,
				SignatureVerificationRootCA: string(certPEM),
				FilterExpression:            `true`,
				FileFilterExpression:        `true`,
				UpdatesDefaultChannel:       "stable",
				ServerDefaultChannel:        "stable",
			})
			require.NoError(t, err)

			repo := &repoMock.UpdateRepoMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Update, error) {
					return &provisioning.Update{
						UUID:    updateUUID,
						Version: "1",
						URL:     tc.updateURL,
						Files:   tc.updateFiles,
					}, nil
				},
			}

			repoUpdateFiles := &repoMock.UpdateFilesRepoMock{
				ExistsFunc: func(ctx context.Context, update provisioning.Update, filename string) (bool, error) {
					if filename == provisioning.UpdateManifestFilename {
						return queue.Pop(t, &tc.repoUpdateFilesManifestExist)
					}

					return queue.Pop(t, &tc.repoUpdateFilesExist)
				},
				PutFunc: func(ctx context.Context, update provisioning.Update, filename string, content io.ReadCloser) (provisioning.CommitFunc, provisioning.CancelFunc, error) {
					require.Equal(t, provisioning.UpdateManifestFilename, filename, "expect only the manifest to be written")
					_, err := io.ReadAll(content)
					require.NoError(t, err)

					err = tc.repoUpdateFilesPutManifest.PopOrNil(t)
					return func() error { return nil }, func() error { return nil }, err
				},
				PruneFilesFunc: func(ctx context.Context, update provisioning.Update) error {
					return nil
				},
				UsageInformationFunc: func(ctx context.Context) (domain.UsageInformation, error) {
					return usageInfoGiB(50, 10), nil
				},
			}

			source := &adapterMock.UpdateSourcePortMock{
				GetUpdateFileByFilenameUnverifiedFunc: func(ctx context.Context, update provisioning.Update, filename string) (io.ReadCloser, int, error) {
					stream, err := queue.Pop(t, &tc.sourceGetFile)
					return stream, 0, err
				},
				GetUpdateManifestFunc: func(ctx context.Context, update provisioning.Update) ([]byte, error) {
					return queue.Pop(t, &tc.sourceGetUpdateManifest)
				},
			}

			updateSvc := provisioningUpdate.New(repo, repoUpdateFiles, source, nil)
			t.Cleanup(lifecycle.UpdatesValidateSignal.Reset)

			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, false)

			// Run test
			err = updateSvc.RefreshLocalFiles(ctx, updateUUID)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
			require.Empty(t, tc.repoUpdateFilesExist, "expect all file existence checks to be consumed")
			require.Empty(t, tc.sourceGetFile, "expect all file downloads to be consumed")
			require.Empty(t, tc.repoUpdateFilesManifestExist, "expect all manifest existence checks to be consumed")
			require.Empty(t, tc.sourceGetUpdateManifest, "expect all manifest fetches to be consumed")
			require.Empty(t, tc.repoUpdateFilesPutManifest, "expect all manifest writes to be consumed")
		})
	}
}

func usageInfoGiB(totalSpaceGiB int, availableSpaceGiB int) domain.UsageInformation {
	const GiB = 1024 * 1024 * 1024
	return domain.UsageInformation{
		TotalSpaceBytes:     uint64(totalSpaceGiB) * GiB,
		AvailableSpaceBytes: uint64(availableSpaceGiB) * GiB,
		UsedSpaceBytes:      uint64(totalSpaceGiB-availableSpaceGiB) * GiB,
	}
}

func TestUpdateService_RefreshLocalFilesRunning(t *testing.T) {
	t.Parallel()

	id := uuid.MustParse(`98e0ec84-eb21-4406-a7bf-727610d4d0c4`)
	started := make(chan struct{})
	release := make(chan struct{})

	repo := &repoMock.UpdateRepoMock{
		GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Update, error) {
			close(started)
			<-release

			return nil, boom.Error
		},
	}

	updateSvc := provisioningUpdate.New(repo, nil, nil, nil)

	first := make(chan error, 1)
	go func() {
		first <- updateSvc.RefreshLocalFiles(t.Context(), id)
	}()

	<-started

	err := updateSvc.RefreshLocalFiles(t.Context(), id)
	require.ErrorIs(t, err, provisioning.ErrRefreshRunning, "A second refresh of the same update reports the running one")

	close(release)
	require.ErrorIs(t, <-first, boom.Error, "The running refresh reports its own result")
}

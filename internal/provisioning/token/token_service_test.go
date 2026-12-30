package token_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lxc/incus-os/incus-osd/api/images"
	incusapi "github.com/lxc/incus/v7/shared/api"
	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	envMock "github.com/FuturFusion/operations-center/internal/environment/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	adapterMock "github.com/FuturFusion/operations-center/internal/provisioning/adapter/mock"
	svcMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/mock"
	provisioningToken "github.com/FuturFusion/operations-center/internal/provisioning/token"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/internal/util/testing/queue"
	"github.com/FuturFusion/operations-center/internal/util/testing/retrytx"
	"github.com/FuturFusion/operations-center/internal/util/testing/testcert"
	"github.com/FuturFusion/operations-center/internal/util/testing/uuidgen"
	"github.com/FuturFusion/operations-center/shared/api"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

var (
	uuidA = uuid.MustParse(`b32d0079-c48b-4957-b1cb-bef54125c861`)
	uuidB = uuid.MustParse(`464d229b-3069-4a82-bc59-b215a7c6ed1b`)
)

func TestTokenService_Create(t *testing.T) {
	tests := []struct {
		name            string
		token           provisioning.Token
		randomUUIDValue uuid.UUID
		randomUUIDErr   error
		repoCreateErr   error

		assertErr   require.ErrorAssertionFunc
		wantChannel string
	}{
		{
			name: "success",
			token: provisioning.Token{
				UsesRemaining: 1,
				ExpireAt:      time.Now().Add(1 * time.Minute),
				Channel:       "testing",
			},
			randomUUIDValue: uuidA,

			assertErr:   require.NoError,
			wantChannel: "testing",
		},
		{
			name: "success - default channel",
			token: provisioning.Token{
				UsesRemaining: 1,
				ExpireAt:      time.Now().Add(1 * time.Minute),
				Channel:       "", // no channel provided
			},
			randomUUIDValue: uuidA,

			assertErr:   require.NoError,
			wantChannel: "stable",
		},
		{
			name: "error - random uuid",
			token: provisioning.Token{
				UsesRemaining: 1,
				ExpireAt:      time.Now().Add(1 * time.Minute),
			},
			randomUUIDErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - validation",
			token: provisioning.Token{
				UsesRemaining: -1, // invalid
				ExpireAt:      time.Now().Add(1 * time.Minute),
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name: "error - repo.Create",
			token: provisioning.Token{
				UsesRemaining: 1,
				ExpireAt:      time.Now().Add(1 * time.Minute),
			},
			randomUUIDValue: uuidA,
			repoCreateErr:   boom.Error,

			assertErr:   boom.ErrorIs,
			wantChannel: "stable",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{}, nil)

			repo := &mock.TokenRepoMock{
				CreateFunc: func(ctx context.Context, in provisioning.Token) (int64, error) {
					require.Equal(t, tc.wantChannel, in.Channel)
					return 1, tc.repoCreateErr
				},
			}

			tokenSvc := provisioningToken.New(
				repo, nil, nil, nil, nil,
				provisioningToken.WithRandomUUID(func() (uuid.UUID, error) { return tc.randomUUIDValue, tc.randomUUIDErr }),
			)

			// Run test
			_, err := tokenSvc.Create(context.Background(), tc.token)

			// Assert
			tc.assertErr(t, err)
		})
	}
}

func TestTokenService_GetAll(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		repoGetAllTokens provisioning.Tokens
		repoGetAllErr    error

		assertErr require.ErrorAssertionFunc
		count     int
	}{
		{
			name: "success",
			repoGetAllTokens: provisioning.Tokens{
				provisioning.Token{
					UUID:          uuidA,
					UsesRemaining: 1,
					ExpireAt:      time.Now().Add(1 * time.Minute),
					Description:   "A",
				},
				provisioning.Token{
					UUID:          uuidB,
					UsesRemaining: 10,
					ExpireAt:      time.Now().Add(1 * time.Minute),
					Description:   "B",
				},
			},

			assertErr: require.NoError,
			count:     2,
		},
		{
			name:          "error - repo",
			repoGetAllErr: boom.Error,

			assertErr: boom.ErrorIs,
			count:     0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &mock.TokenRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Tokens, error) {
					return tc.repoGetAllTokens, tc.repoGetAllErr
				},
			}

			tokenSvc := provisioningToken.New(repo, nil, nil, nil, nil)

			// Run test
			tokens, err := tokenSvc.GetAll(context.Background())

			// Assert
			tc.assertErr(t, err)
			require.Len(t, tokens, tc.count)
		})
	}
}

func TestTokenService_GetAllUUIDs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		repoGetAllUUIDs    []uuid.UUID
		repoGetAllUUIDsErr error

		assertErr require.ErrorAssertionFunc
		count     int
	}{
		{
			name: "success",
			repoGetAllUUIDs: []uuid.UUID{
				uuid.MustParse("b32d0079-c48b-4957-b1cb-bef54125c861"),
				uuid.MustParse("464d229b-3069-4a82-bc59-b215a7c6ed1b"),
			},

			assertErr: require.NoError,
			count:     2,
		},
		{
			name:               "error - repo",
			repoGetAllUUIDsErr: boom.Error,

			assertErr: boom.ErrorIs,
			count:     0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &mock.TokenRepoMock{
				GetAllUUIDsFunc: func(ctx context.Context) ([]uuid.UUID, error) {
					return tc.repoGetAllUUIDs, tc.repoGetAllUUIDsErr
				},
			}

			tokenSvc := provisioningToken.New(repo, nil, nil, nil, nil)

			// Run test
			tokenIDs, err := tokenSvc.GetAllUUIDs(context.Background())

			// Assert
			tc.assertErr(t, err)
			require.Len(t, tokenIDs, tc.count)
		})
	}
}

func TestTokenService_GetByID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		idArg              uuid.UUID
		repoGetByUUIDToken *provisioning.Token
		repoGetByUUIDErr   error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:  "success",
			idArg: uuidA,
			repoGetByUUIDToken: &provisioning.Token{
				UUID:          uuidA,
				UsesRemaining: 1,
				ExpireAt:      time.Now().Add(1 * time.Minute),
				Description:   "A",
			},

			assertErr: require.NoError,
		},
		{
			name:             "error - repo",
			idArg:            uuidA,
			repoGetByUUIDErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &mock.TokenRepoMock{
				GetByUUIDFunc: func(ctx context.Context, uuid uuid.UUID) (*provisioning.Token, error) {
					return tc.repoGetByUUIDToken, tc.repoGetByUUIDErr
				},
			}

			tokenSvc := provisioningToken.New(repo, nil, nil, nil, nil)

			// Run test
			token, err := tokenSvc.GetByUUID(context.Background(), tc.idArg)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.repoGetByUUIDToken, token)
		})
	}
}

func TestTokenService_Update(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		token         provisioning.Token
		repoUpdateErr error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success",
			token: provisioning.Token{
				UUID:          uuidA,
				UsesRemaining: 1,
				ExpireAt:      time.Now().Add(1 * time.Minute),
				Description:   "A",
				Channel:       "stable",
			},

			assertErr: require.NoError,
		},
		{
			name: "error - invalid value for uses remaining",
			token: provisioning.Token{
				UUID:          uuidA,
				UsesRemaining: -1,
				ExpireAt:      time.Now().Add(1 * time.Minute),
				Description:   "A",
				Channel:       "stable",
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name: "error - repo",
			token: provisioning.Token{
				UUID:          uuidA,
				UsesRemaining: 1,
				ExpireAt:      time.Now().Add(1 * time.Minute),
				Description:   "A",
				Channel:       "stable",
			},
			repoUpdateErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &mock.TokenRepoMock{
				UpdateFunc: func(ctx context.Context, in provisioning.Token) error {
					return tc.repoUpdateErr
				},
			}

			tokenSvc := provisioningToken.New(repo, nil, nil, nil, nil)

			// Run test
			err := tokenSvc.Update(context.Background(), tc.token)

			// Assert
			tc.assertErr(t, err)
		})
	}
}

func TestTokenService_DeleteByUUID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                         string
		idArg                        uuid.UUID
		repoGetTokenSeedAllNames     []string
		repoGetTokenSeedAllNamesErr  error
		repoDeleteByUUIDErr          error
		flasherRemoveSeededImagesErr error

		assertErr                 require.ErrorAssertionFunc
		wantRepoDeleteCalls       int
		wantRemovedRecordPrefixes []string
		wantRemovedCachePrefixes  []string
	}{
		{
			name:                     "success",
			idArg:                    uuidA,
			repoGetTokenSeedAllNames: []string{"one", "two"},

			assertErr:                 require.NoError,
			wantRepoDeleteCalls:       1,
			wantRemovedRecordPrefixes: []string{provisioning.SeedImageCachePrefix(uuidA, "one"), provisioning.SeedImageCachePrefix(uuidA, "two")},
			wantRemovedCachePrefixes:  []string{provisioning.SeedImageCachePrefix(uuidA, "one"), provisioning.SeedImageCachePrefix(uuidA, "two")},
		},
		{
			name:                     "success - no token seeds",
			idArg:                    uuidA,
			repoGetTokenSeedAllNames: []string{},

			assertErr:                 require.NoError,
			wantRepoDeleteCalls:       1,
			wantRemovedRecordPrefixes: nil,
			wantRemovedCachePrefixes:  nil,
		},
		{
			name:                        "error - repo.GetTokenSeedAllNames",
			idArg:                       uuidA,
			repoGetTokenSeedAllNamesErr: boom.Error,

			assertErr:                 boom.ErrorIs,
			wantRepoDeleteCalls:       0,
			wantRemovedRecordPrefixes: nil,
			wantRemovedCachePrefixes:  nil,
		},
		{
			name:                     "error - repo.DeleteByUUID",
			idArg:                    uuidA,
			repoGetTokenSeedAllNames: []string{"one"},
			repoDeleteByUUIDErr:      boom.Error,

			assertErr:                 boom.ErrorIs,
			wantRepoDeleteCalls:       1,
			wantRemovedRecordPrefixes: nil,
			wantRemovedCachePrefixes:  nil,
		},
		{
			name:                         "error - flasher.RemoveSeededImages",
			idArg:                        uuidA,
			repoGetTokenSeedAllNames:     []string{"one"},
			flasherRemoveSeededImagesErr: boom.Error,

			assertErr:                 boom.ErrorIs,
			wantRepoDeleteCalls:       1,
			wantRemovedRecordPrefixes: []string{provisioning.SeedImageCachePrefix(uuidA, "one")},
			wantRemovedCachePrefixes:  []string{provisioning.SeedImageCachePrefix(uuidA, "one")},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &mock.TokenRepoMock{
				GetTokenSeedAllNamesFunc: func(ctx context.Context, id uuid.UUID) ([]string, error) {
					return tc.repoGetTokenSeedAllNames, tc.repoGetTokenSeedAllNamesErr
				},
				DeleteByUUIDFunc: func(ctx context.Context, id uuid.UUID) error {
					return tc.repoDeleteByUUIDErr
				},
			}

			var removedRecordPrefixes, removedCachePrefixes []string

			flasher := &adapterMock.FlasherPortMock{
				RemoveSeededImageRecordsFunc: func(ctx context.Context, cachePrefix string) error {
					removedRecordPrefixes = append(removedRecordPrefixes, cachePrefix)

					return nil
				},
				RemoveSeededImagesFunc: func(ctx context.Context, cachePrefix string) error {
					removedCachePrefixes = append(removedCachePrefixes, cachePrefix)

					return tc.flasherRemoveSeededImagesErr
				},
			}

			tokenSvc := provisioningToken.New(repo, nil, nil, flasher, nil)

			// Run test
			err := tokenSvc.DeleteByUUID(context.Background(), tc.idArg)

			// Assert
			tc.assertErr(t, err)
			require.Len(t, repo.DeleteByUUIDCalls(), tc.wantRepoDeleteCalls, "The token is deleted after its token seeds are known.")
			require.Equal(t, tc.wantRemovedRecordPrefixes, removedRecordPrefixes, "The records of the images of every token seed are removed with the token.")
			require.Equal(t, tc.wantRemovedCachePrefixes, removedCachePrefixes, "The cached images of every token seed are removed after the token is deleted.")
		})
	}
}

func TestTokenService_Consume(t *testing.T) {
	t.Parallel()

	token := uuid.MustParse(`755d4021-c5c7-47f7-a0f7-4732ffd99dc4`)

	tests := []struct {
		name     string
		tokenArg uuid.UUID

		repoGetByUUIDToken  *provisioning.Token
		repoGetByUUIDErr    error
		repoUpdateErr       error
		repoDeleteByUUIDErr error

		assertErr                require.ErrorAssertionFunc
		wantUsesRemaing          int
		wantChannel              string
		wantRemovedCachePrefixes []string
	}{
		{
			name:     "success",
			tokenArg: token,

			repoGetByUUIDToken: &provisioning.Token{
				ID:            1,
				UUID:          token,
				UsesRemaining: 10,
				ExpireAt:      time.Now().Add(1 * time.Minute),
				Channel:       "testing",
			},

			assertErr:                require.NoError,
			wantUsesRemaing:          9,
			wantChannel:              "testing",
			wantRemovedCachePrefixes: nil,
		},
		{
			name:     "success - auto remove",
			tokenArg: token,

			repoGetByUUIDToken: &provisioning.Token{
				ID:            1,
				UUID:          token,
				UsesRemaining: 1,
				ExpireAt:      time.Now().Add(1 * time.Minute),
				Channel:       "testing",
				AutoRemove:    true,
			},

			assertErr:                require.NoError,
			wantChannel:              "testing",
			wantRemovedCachePrefixes: []string{provisioning.SeedImageCachePrefix(token, "seed")},
		},
		{
			name:     "error - GetByUUID",
			tokenArg: token,

			repoGetByUUIDErr: boom.Error,

			assertErr:                boom.ErrorIs,
			wantRemovedCachePrefixes: nil,
		},
		{
			name:     "error - GetByUUID - NotFound",
			tokenArg: token,

			repoGetByUUIDErr: domain.ErrNotFound,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(t, err, domain.ErrNotAuthorized)
			},
			wantRemovedCachePrefixes: nil,
		},
		{
			name:     "error - token exhausted",
			tokenArg: token,

			repoGetByUUIDToken: &provisioning.Token{
				ID:            1,
				UUID:          token,
				UsesRemaining: 0, // no uses remaining
				ExpireAt:      time.Now().Add(1 * time.Minute),
				Channel:       "stable",
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, "no uses remaining")
			},
			wantRemovedCachePrefixes: nil,
		},
		{
			name:     "error - token exhausted",
			tokenArg: token,

			repoGetByUUIDToken: &provisioning.Token{
				ID:            1,
				UUID:          token,
				UsesRemaining: 10,
				ExpireAt:      time.Now().Add(-1 * time.Minute), // Token expired
				Channel:       "stable",
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, "expired at")
			},
			wantRemovedCachePrefixes: nil,
		},
		{
			name:     "error - repo.Update",
			tokenArg: token,

			repoGetByUUIDToken: &provisioning.Token{
				ID:            1,
				UUID:          token,
				UsesRemaining: 10,
				ExpireAt:      time.Now().Add(1 * time.Minute),
				Channel:       "stable",
			},
			repoUpdateErr: boom.Error,

			assertErr:                boom.ErrorIs,
			wantUsesRemaing:          9,
			wantRemovedCachePrefixes: nil,
		},
		{
			name:     "error - repo.DeleteByUUID",
			tokenArg: token,

			repoGetByUUIDToken: &provisioning.Token{
				ID:            1,
				UUID:          token,
				UsesRemaining: 1,
				ExpireAt:      time.Now().Add(1 * time.Minute),
				Channel:       "stable",
				AutoRemove:    true,
			},
			repoDeleteByUUIDErr: boom.Error,

			assertErr:                boom.ErrorIs,
			wantRemovedCachePrefixes: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &mock.TokenRepoMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Token, error) {
					return tc.repoGetByUUIDToken, tc.repoGetByUUIDErr
				},
				UpdateFunc: func(ctx context.Context, token provisioning.Token) error {
					require.Equal(t, tc.tokenArg, token.UUID)
					require.Equal(t, tc.wantUsesRemaing, token.UsesRemaining)
					return tc.repoUpdateErr
				},
				DeleteByUUIDFunc: func(ctx context.Context, id uuid.UUID) error {
					return tc.repoDeleteByUUIDErr
				},
				GetTokenSeedAllNamesFunc: func(ctx context.Context, id uuid.UUID) ([]string, error) {
					return []string{"seed"}, nil
				},
			}

			var removedCachePrefixes []string

			flasher := &adapterMock.FlasherPortMock{
				RemoveSeededImageRecordsFunc: func(ctx context.Context, cachePrefix string) error {
					return nil
				},
				RemoveSeededImagesFunc: func(ctx context.Context, cachePrefix string) error {
					removedCachePrefixes = append(removedCachePrefixes, cachePrefix)

					return nil
				},
			}

			tokenSvc := provisioningToken.New(repo, nil, nil, flasher, nil)

			// Run test
			channel, err := tokenSvc.Consume(context.Background(), tc.tokenArg)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantChannel, channel)
			require.Equal(t, tc.wantRemovedCachePrefixes, removedCachePrefixes, "The images of the token seeds are removed, if the last use removes the token.")
		})
	}
}

func TestTokenService_PreparePreSeededImage(t *testing.T) {
	t.Parallel()

	type image struct {
		imageUUID    uuid.UUID
		tokenID      uuid.UUID
		imageType    api.ImageType
		architecture images.UpdateFileArchitecture
		channel      string
		seedConfig   provisioning.TokenImageSeedConfigs
		createdAt    time.Time
	}

	tests := []struct {
		name             string
		tokenArg         uuid.UUID
		imageTypeArg     api.ImageType
		architectureArg  images.UpdateFileArchitecture
		seedConfigArg    provisioning.TokenImageSeedConfigs
		repoGetByUUID    *provisioning.Token
		repoGetByUUIDErr error
		existingImages   []image

		assertErr      require.ErrorAssertionFunc
		wantImageCount int
	}{
		{
			name:            "success",
			tokenArg:        uuidA,
			imageTypeArg:    api.ImageTypeISO,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			seedConfigArg:   provisioning.TokenImageSeedConfigs{},
			repoGetByUUID: &provisioning.Token{
				Channel: "testing",
			},

			assertErr:      require.NoError,
			wantImageCount: 1,
		},
		{
			name:            "success - with expired images",
			tokenArg:        uuidA,
			imageTypeArg:    api.ImageTypeISO,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			seedConfigArg:   provisioning.TokenImageSeedConfigs{},
			repoGetByUUID: &provisioning.Token{
				Channel: "testing",
			},
			existingImages: []image{
				{
					imageUUID:    uuidgen.FromPattern(t, "1"),
					tokenID:      uuidgen.FromPattern(t, "2"),
					imageType:    api.ImageTypeISO,
					architecture: images.UpdateFileArchitecture64BitX86,
					seedConfig:   provisioning.TokenImageSeedConfigs{},
					createdAt:    time.Now().Add(-6 * time.Minute), // images expire after 5 minutes.
				},
			},

			assertErr:      require.NoError,
			wantImageCount: 1,
		},

		{
			name:            "error - invalid image type",
			imageTypeArg:    api.ImageType(`invalid`), // invalid
			architectureArg: images.UpdateFileArchitecture64BitX86,
			seedConfigArg:   provisioning.TokenImageSeedConfigs{},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name:            "error - invalid architecture",
			imageTypeArg:    api.ImageTypeISO,
			architectureArg: images.UpdateFileArchitecture("invalid"), // invalid
			seedConfigArg:   provisioning.TokenImageSeedConfigs{},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name:            "error - invalid architecture - empty",
			imageTypeArg:    api.ImageTypeISO,
			architectureArg: images.UpdateFileArchitectureUndefined, // invalid
			seedConfigArg:   provisioning.TokenImageSeedConfigs{},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name:            "error - application not deployable on HypervisorOS",
			tokenArg:        uuidA,
			imageTypeArg:    api.ImageTypeISO,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			seedConfigArg: provisioning.TokenImageSeedConfigs{
				Applications: api.SeedApplications{
					Version:      "1",
					Applications: []api.SeedApplication{{Name: "incus"}},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrInvalidArgument, a...)
			},
		},
		{
			name:             "error - repo.GetByUUID",
			tokenArg:         uuidA,
			imageTypeArg:     api.ImageTypeISO,
			architectureArg:  images.UpdateFileArchitecture64BitX86,
			seedConfigArg:    provisioning.TokenImageSeedConfigs{},
			repoGetByUUIDErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &mock.TokenRepoMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Token, error) {
					return tc.repoGetByUUID, tc.repoGetByUUIDErr
				},
			}

			tokenSvc := provisioningToken.New(repo, nil, nil, nil, nil, provisioningToken.WithDeployableApplications(domain.DeployablePrimaryApplicationsHypervisorOS()))
			for _, image := range tc.existingImages {
				tokenSvc.AddImage(image.imageUUID, image.tokenID, image.imageType, image.architecture, image.channel, image.seedConfig, image.createdAt)
			}

			// Run test
			_, err := tokenSvc.PreparePreSeededImage(context.Background(), tc.tokenArg, tc.imageTypeArg, tc.architectureArg, tc.seedConfigArg)

			// Assert
			tc.assertErr(t, err)
			require.Len(t, tokenSvc.GetImages(), tc.wantImageCount)
		})
	}
}

func TestTokenService_GetPreSeededImage(t *testing.T) {
	type image struct {
		imageUUID    uuid.UUID
		tokenID      uuid.UUID
		imageType    api.ImageType
		architecture images.UpdateFileArchitecture
		channel      string
		seedConfig   provisioning.TokenImageSeedConfigs
		createdAt    time.Time
	}

	imageUUID := uuidgen.FromPattern(t, "1")
	updateUUID := uuidgen.FromPattern(t, "10")

	tmpDir := t.TempDir()
	isoGzFilename := filepath.Join(tmpDir, "some.iso.gz")

	f, err := os.Create(isoGzFilename)
	defer func() { _ = f.Close() }()

	require.NoError(t, err)

	_, err = io.WriteString(f, `Foobar`)
	require.NoError(t, err)

	tests := []struct {
		name                                           string
		tokenIDArg                                     uuid.UUID
		imageUUIDArg                                   uuid.UUID
		existingImages                                 []image
		repoGetByUUIDErr                               error
		updateSvcGetAllWithFilterUpdates               provisioning.Updates
		updateSvcGetAllWithFilterErr                   error
		updateSvcGetUpdateAllFilesUpdateFiles          provisioning.UpdateFiles
		updateSvcGetUpdateAllFilesErr                  error
		updateSvcGetFileByFilenameReadCloser           io.ReadCloser
		updateSvcGetFileByFilenameErr                  error
		flasherAdapterGenerateCompressedSeededImageErr error
		trustedClientCertificates                      []string

		assertErr                require.ErrorAssertionFunc
		wantFilename             string
		wantApplicationsSeed     api.SeedApplications
		wantIncusSeed            api.SeedIncus
		wantOperationsCenterSeed api.SeedOperationsCenter
		wantMigrationManagerSeed api.SeedMigrationManager
		wantImageCount           int
	}{
		{
			name:         "success - remove expired entry",
			tokenIDArg:   uuidgen.FromPattern(t, "2"),
			imageUUIDArg: imageUUID,
			existingImages: []image{
				{
					imageUUID:    imageUUID,
					tokenID:      uuidgen.FromPattern(t, "2"),
					imageType:    api.ImageTypeISO,
					architecture: images.UpdateFileArchitecture64BitX86,
					channel:      "stable",
					seedConfig:   provisioning.TokenImageSeedConfigs{},
					createdAt:    time.Now(),
				},
				{
					imageUUID:    uuidgen.FromPattern(t, "3"),
					tokenID:      uuidgen.FromPattern(t, "2"),
					imageType:    api.ImageTypeISO,
					architecture: images.UpdateFileArchitecture64BitX86,
					channel:      "stable",
					seedConfig:   provisioning.TokenImageSeedConfigs{},
					createdAt:    time.Now().Add(-6 * time.Minute), // images expire after 5 minutes.
				},
			},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			updateSvcGetUpdateAllFilesUpdateFiles: provisioning.UpdateFiles{
				{
					Filename:     isoGzFilename,
					Type:         images.UpdateFileTypeImageISO,
					Architecture: images.UpdateFileArchitecture64BitX86,
				},
			},
			updateSvcGetFileByFilenameReadCloser: func() io.ReadCloser {
				f, err := os.Open(isoGzFilename)
				require.NoError(t, err)

				return f
			}(),

			assertErr:    require.NoError,
			wantFilename: "pre-seed-22222222-2222-2222-2222-222222222222.iso",
			wantApplicationsSeed: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "incus",
					},
				},
			},
			wantIncusSeed: api.SeedIncus{
				Version:       "1",
				ApplyDefaults: false,
			},
			wantImageCount: 0,
		},
		{
			name:         "success - with seeds",
			tokenIDArg:   uuidgen.FromPattern(t, "2"),
			imageUUIDArg: imageUUID,
			existingImages: []image{
				{
					imageUUID:    imageUUID,
					tokenID:      uuidgen.FromPattern(t, "2"),
					imageType:    api.ImageTypeISO,
					architecture: images.UpdateFileArchitecture64BitX86,
					channel:      "stable",
					seedConfig: provisioning.TokenImageSeedConfigs{
						Applications: api.SeedApplications{
							Version: "1",
							Applications: []api.SeedApplication{
								{
									Name: "operations-center", // TODO: should this be better incus?
								},
							},
						},
					},
					createdAt: time.Now(),
				},
				{
					imageUUID:    uuidgen.FromPattern(t, "3"),
					tokenID:      uuidgen.FromPattern(t, "2"),
					imageType:    api.ImageTypeISO,
					architecture: images.UpdateFileArchitecture64BitX86,
					channel:      "stable",
					seedConfig:   provisioning.TokenImageSeedConfigs{},
					createdAt:    time.Now(), // not expired, should stay untouched.
				},
			},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			updateSvcGetUpdateAllFilesUpdateFiles: provisioning.UpdateFiles{
				{
					Filename:     isoGzFilename,
					Type:         images.UpdateFileTypeImageISO,
					Architecture: images.UpdateFileArchitecture64BitX86,
				},
			},
			updateSvcGetFileByFilenameReadCloser: func() io.ReadCloser {
				f, err := os.Open(isoGzFilename)
				require.NoError(t, err)

				return f
			}(),

			assertErr:    require.NoError,
			wantFilename: "pre-seed-22222222-2222-2222-2222-222222222222.iso",
			wantApplicationsSeed: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "operations-center",
					},
				},
			},
			wantIncusSeed: api.SeedIncus{
				Version:       "1",
				ApplyDefaults: false,
			},
			wantImageCount: 1,
		},
		{
			name:         "success - applications seed with applications and without version keeps applications",
			tokenIDArg:   uuidgen.FromPattern(t, "2"),
			imageUUIDArg: imageUUID,
			existingImages: []image{
				{
					imageUUID:    imageUUID,
					tokenID:      uuidgen.FromPattern(t, "2"),
					imageType:    api.ImageTypeISO,
					architecture: images.UpdateFileArchitecture64BitX86,
					channel:      "stable",
					seedConfig: provisioning.TokenImageSeedConfigs{
						Applications: api.SeedApplications{
							Version: "",
							Applications: []api.SeedApplication{
								{
									Name: "incus-lts-7.0",
								},
								{
									Name: "debug",
								},
							},
						},
					},
					createdAt: time.Now(),
				},
			},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			updateSvcGetUpdateAllFilesUpdateFiles: provisioning.UpdateFiles{
				{
					Filename:     isoGzFilename,
					Type:         images.UpdateFileTypeImageISO,
					Architecture: images.UpdateFileArchitecture64BitX86,
				},
			},
			updateSvcGetFileByFilenameReadCloser: func() io.ReadCloser {
				f, err := os.Open(isoGzFilename)
				require.NoError(t, err)

				return f
			}(),

			assertErr:    require.NoError,
			wantFilename: "pre-seed-22222222-2222-2222-2222-222222222222.iso",
			wantApplicationsSeed: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "incus-lts-7.0",
					},
					{
						Name: "debug",
					},
				},
			},
			wantIncusSeed: api.SeedIncus{
				Version:       "1",
				ApplyDefaults: false,
			},
			wantImageCount: 0,
		},
		{
			name:         "success - trusted client certificates are added",
			tokenIDArg:   uuidgen.FromPattern(t, "2"),
			imageUUIDArg: imageUUID,
			existingImages: []image{
				{
					imageUUID:    imageUUID,
					tokenID:      uuidgen.FromPattern(t, "2"),
					imageType:    api.ImageTypeISO,
					architecture: images.UpdateFileArchitecture64BitX86,
					channel:      "stable",
					seedConfig:   provisioning.TokenImageSeedConfigs{},
					createdAt:    time.Now(),
				},
			},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			updateSvcGetUpdateAllFilesUpdateFiles: provisioning.UpdateFiles{
				{
					Filename:     isoGzFilename,
					Type:         images.UpdateFileTypeImageISO,
					Architecture: images.UpdateFileArchitecture64BitX86,
				},
			},
			updateSvcGetFileByFilenameReadCloser: func() io.ReadCloser {
				f, err := os.Open(isoGzFilename)
				require.NoError(t, err)

				return f
			}(),
			trustedClientCertificates: []string{testcert.ClientCertificate},

			assertErr:    require.NoError,
			wantFilename: "pre-seed-22222222-2222-2222-2222-222222222222.iso",
			wantApplicationsSeed: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "incus",
					},
				},
			},
			wantIncusSeed: api.SeedIncus{
				Version:       "1",
				ApplyDefaults: false,
				Preseed: &incusapi.InitPreseed{
					InitLocalPreseed: incusapi.InitLocalPreseed{
						Certificates: []incusapi.CertificatesPost{
							{
								CertificatePut: incusapi.CertificatePut{
									Name:        "oc-trusted-" + testcert.ClientCertificateFingerprint[:12],
									Description: "Client trusted by Operations Center",
									Type:        "client",
									Projects:    []string{},
									Certificate: testcert.ClientCertificate,
								},
							},
						},
					},
				},
			},
			wantOperationsCenterSeed: api.SeedOperationsCenter{
				TrustedClientCertificates: []string{testcert.ClientCertificate},
			},
			wantMigrationManagerSeed: api.SeedMigrationManager{
				TrustedClientCertificates: []string{testcert.ClientCertificate},
			},
			wantImageCount: 0,
		},
		{
			name:         "success - user provided operations center and migration manager certificates take precedence over trusted client certificates",
			tokenIDArg:   uuidgen.FromPattern(t, "2"),
			imageUUIDArg: imageUUID,
			existingImages: []image{
				{
					imageUUID:    imageUUID,
					tokenID:      uuidgen.FromPattern(t, "2"),
					imageType:    api.ImageTypeISO,
					architecture: images.UpdateFileArchitecture64BitX86,
					channel:      "stable",
					seedConfig: provisioning.TokenImageSeedConfigs{
						Incus: api.SeedIncus{
							Preseed: &incusapi.InitPreseed{
								InitLocalPreseed: incusapi.InitLocalPreseed{
									Certificates: []incusapi.CertificatesPost{
										{
											CertificatePut: incusapi.CertificatePut{
												Name:        "admin",
												Type:        "client",
												Certificate: "foobar",
											},
										},
									},
								},
							},
						},
						OperationsCenter: api.SeedOperationsCenter{
							TrustedClientCertificates: []string{"operations center certificate"},
						},
						MigrationManager: api.SeedMigrationManager{
							TrustedClientCertificates: []string{"migration manager certificate"},
						},
					},
					createdAt: time.Now(),
				},
			},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			updateSvcGetUpdateAllFilesUpdateFiles: provisioning.UpdateFiles{
				{
					Filename:     isoGzFilename,
					Type:         images.UpdateFileTypeImageISO,
					Architecture: images.UpdateFileArchitecture64BitX86,
				},
			},
			updateSvcGetFileByFilenameReadCloser: func() io.ReadCloser {
				f, err := os.Open(isoGzFilename)
				require.NoError(t, err)

				return f
			}(),
			trustedClientCertificates: []string{testcert.ClientCertificate},

			assertErr:    require.NoError,
			wantFilename: "pre-seed-22222222-2222-2222-2222-222222222222.iso",
			wantApplicationsSeed: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "incus",
					},
				},
			},
			// The Incus preseed is exclusively managed by Operations Center,
			// therefore the user provided certificates are replaced.
			wantIncusSeed: api.SeedIncus{
				Version:       "1",
				ApplyDefaults: false,
				Preseed: &incusapi.InitPreseed{
					InitLocalPreseed: incusapi.InitLocalPreseed{
						Certificates: []incusapi.CertificatesPost{
							{
								CertificatePut: incusapi.CertificatePut{
									Name:        "oc-trusted-" + testcert.ClientCertificateFingerprint[:12],
									Description: "Client trusted by Operations Center",
									Type:        "client",
									Projects:    []string{},
									Certificate: testcert.ClientCertificate,
								},
							},
						},
					},
				},
			},
			wantOperationsCenterSeed: api.SeedOperationsCenter{
				TrustedClientCertificates: []string{"operations center certificate"},
			},
			wantMigrationManagerSeed: api.SeedMigrationManager{
				TrustedClientCertificates: []string{"migration manager certificate"},
			},
			wantImageCount: 0,
		},

		{
			name:         "error - image UUID not found",
			imageUUIDArg: uuidgen.FromPattern(t, "9"), // wrong image UUID
			existingImages: []image{
				{
					imageUUID:    imageUUID,
					tokenID:      uuidgen.FromPattern(t, "2"),
					imageType:    api.ImageTypeISO,
					architecture: images.UpdateFileArchitecture64BitX86,
					channel:      "stable",
					seedConfig:   provisioning.TokenImageSeedConfigs{},
					createdAt:    time.Now(),
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(t, err, domain.ErrNotFound)
			},
			wantImageCount: 1,
		},
		{
			name:         "error - image UUID not found",
			tokenIDArg:   uuidgen.FromPattern(t, "9"), // wrong token UUID
			imageUUIDArg: imageUUID,
			existingImages: []image{
				{
					imageUUID:    imageUUID,
					tokenID:      uuidgen.FromPattern(t, "2"),
					imageType:    api.ImageTypeISO,
					architecture: images.UpdateFileArchitecture64BitX86,
					channel:      "stable",
					seedConfig:   provisioning.TokenImageSeedConfigs{},
					createdAt:    time.Now(),
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(t, err, domain.ErrConstraintViolation)
			},
			wantImageCount: 1,
		},
		{
			name:         "error - repo.GetByUUID",
			tokenIDArg:   uuidgen.FromPattern(t, "2"),
			imageUUIDArg: imageUUID,
			existingImages: []image{
				{
					imageUUID:    imageUUID,
					tokenID:      uuidgen.FromPattern(t, "2"),
					imageType:    api.ImageTypeISO,
					architecture: images.UpdateFileArchitecture64BitX86,
					channel:      "stable",
					seedConfig:   provisioning.TokenImageSeedConfigs{},
					createdAt:    time.Now(),
				},
			},
			repoGetByUUIDErr: boom.Error,

			assertErr:      boom.ErrorIs,
			wantImageCount: 1,
		},
		{
			name:         "error - updateSvc.GetAll",
			tokenIDArg:   uuidgen.FromPattern(t, "2"),
			imageUUIDArg: imageUUID,
			existingImages: []image{
				{
					imageUUID:    imageUUID,
					tokenID:      uuidgen.FromPattern(t, "2"),
					imageType:    api.ImageTypeISO,
					architecture: images.UpdateFileArchitecture64BitX86,
					channel:      "stable",
					seedConfig:   provisioning.TokenImageSeedConfigs{},
					createdAt:    time.Now(),
				},
			},
			updateSvcGetAllWithFilterErr: boom.Error,

			assertErr:      boom.ErrorIs,
			wantImageCount: 1,
		},
		{
			name:         "error - updateSvc.GetAll - no updates",
			tokenIDArg:   uuidgen.FromPattern(t, "2"),
			imageUUIDArg: imageUUID,
			existingImages: []image{
				{
					imageUUID:    imageUUID,
					tokenID:      uuidgen.FromPattern(t, "2"),
					imageType:    api.ImageTypeISO,
					architecture: images.UpdateFileArchitecture64BitX86,
					channel:      "stable",
					seedConfig:   provisioning.TokenImageSeedConfigs{},
					createdAt:    time.Now(),
				},
			},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrNotFound)
				require.ErrorContains(tt, err, `Channel "stable" contains no update which is ready`)
			},
			wantImageCount: 1,
		},
		{
			name:         "error - updateSvc.GetUpdateAllFiles",
			tokenIDArg:   uuidgen.FromPattern(t, "2"),
			imageUUIDArg: imageUUID,
			existingImages: []image{
				{
					imageUUID:    imageUUID,
					tokenID:      uuidgen.FromPattern(t, "2"),
					imageType:    api.ImageTypeISO,
					architecture: images.UpdateFileArchitecture64BitX86,
					channel:      "stable",
					seedConfig:   provisioning.TokenImageSeedConfigs{},
					createdAt:    time.Now(),
				},
			},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			updateSvcGetUpdateAllFilesErr: boom.Error,

			assertErr:      boom.ErrorIs,
			wantImageCount: 1,
		},
		{
			name:         "error - updateSvc.GetUpdateAllFiles - no files",
			tokenIDArg:   uuidgen.FromPattern(t, "2"),
			imageUUIDArg: imageUUID,
			existingImages: []image{
				{
					imageUUID:    imageUUID,
					tokenID:      uuidgen.FromPattern(t, "2"),
					imageType:    api.ImageTypeISO,
					architecture: images.UpdateFileArchitecture64BitX86,
					channel:      "stable",
					seedConfig:   provisioning.TokenImageSeedConfigs{},
					createdAt:    time.Now(),
				},
			},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			updateSvcGetUpdateAllFilesUpdateFiles: provisioning.UpdateFiles{},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrNotFound)
				require.ErrorContains(tt, err, `Update "10101010-1010-1010-1010-101010101010" provides no image of type "iso" for architecture "x86_64"`)
			},
			wantImageCount: 1,
		},
		{
			name:         "error - updateSvc.GetUpdateByFilename",
			tokenIDArg:   uuidgen.FromPattern(t, "2"),
			imageUUIDArg: imageUUID,
			existingImages: []image{
				{
					imageUUID:    imageUUID,
					tokenID:      uuidgen.FromPattern(t, "2"),
					imageType:    api.ImageTypeISO,
					architecture: images.UpdateFileArchitecture64BitX86,
					channel:      "stable",
					seedConfig:   provisioning.TokenImageSeedConfigs{},
					createdAt:    time.Now(),
				},
			},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			updateSvcGetUpdateAllFilesUpdateFiles: provisioning.UpdateFiles{
				{
					Filename:     isoGzFilename,
					Type:         images.UpdateFileTypeImageISO,
					Architecture: images.UpdateFileArchitecture64BitX86,
				},
			},
			updateSvcGetFileByFilenameErr: boom.Error,

			assertErr:      boom.ErrorIs,
			wantImageCount: 1,
		},
		{
			name:         "error - flasher.GenerateCompressedSeededImage",
			tokenIDArg:   uuidgen.FromPattern(t, "2"),
			imageUUIDArg: imageUUID,
			existingImages: []image{
				{
					imageUUID:    imageUUID,
					tokenID:      uuidgen.FromPattern(t, "2"),
					imageType:    api.ImageTypeISO,
					architecture: images.UpdateFileArchitecture64BitX86,
					channel:      "stable",
					seedConfig:   provisioning.TokenImageSeedConfigs{},
					createdAt:    time.Now(),
				},
			},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			updateSvcGetUpdateAllFilesUpdateFiles: provisioning.UpdateFiles{
				{
					Filename:     isoGzFilename,
					Type:         images.UpdateFileTypeImageISO,
					Architecture: images.UpdateFileArchitecture64BitX86,
				},
			},
			updateSvcGetFileByFilenameReadCloser: func() io.ReadCloser {
				f, err := os.Open(isoGzFilename)
				require.NoError(t, err)

				return f
			}(),
			flasherAdapterGenerateCompressedSeededImageErr: boom.Error,

			assertErr: boom.ErrorIs,
			wantApplicationsSeed: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "incus",
					},
				},
			},
			wantIncusSeed: api.SeedIncus{
				Version:       "1",
				ApplyDefaults: false,
			},
			wantImageCount: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{
				HasIncusOSStateDirFunc: func() bool { return false },
			}, nil)

			if tc.trustedClientCertificates != nil {
				err := config.UpdateSecurity(t.Context(), system.SecurityPut{
					TrustedTLSClientCertificates: tc.trustedClientCertificates,
				})
				require.NoError(t, err)
			}

			repo := &mock.TokenRepoMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Token, error) {
					return &provisioning.Token{Channel: "token-channel"}, tc.repoGetByUUIDErr
				},
			}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					return tc.updateSvcGetAllWithFilterUpdates, tc.updateSvcGetAllWithFilterErr
				},
				GetUpdateAllFilesFunc: func(ctx context.Context, id uuid.UUID) (provisioning.UpdateFiles, error) {
					return tc.updateSvcGetUpdateAllFilesUpdateFiles, tc.updateSvcGetUpdateAllFilesErr
				},
				GetUpdateFileByFilenameFunc: func(ctx context.Context, id uuid.UUID, filename string) (io.ReadCloser, int, error) {
					return tc.updateSvcGetFileByFilenameReadCloser, -1, tc.updateSvcGetFileByFilenameErr
				},
			}

			channelSvc := &svcMock.ChannelServiceMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Channel, error) {
					return nil, nil
				},
			}

			flasherAdapter := &adapterMock.FlasherPortMock{
				GenerateCompressedSeededImageFunc: func(ctx context.Context, id uuid.UUID, seedConfig provisioning.TokenImageSeedConfigs, rc io.ReadCloser) (io.ReadCloser, error) {
					require.Equal(t, tc.wantApplicationsSeed, seedConfig.Applications)
					require.Equal(t, tc.wantIncusSeed, seedConfig.Incus)
					require.Equal(t, tc.wantOperationsCenterSeed, seedConfig.OperationsCenter)
					require.Equal(t, tc.wantMigrationManagerSeed, seedConfig.MigrationManager)
					return rc, tc.flasherAdapterGenerateCompressedSeededImageErr
				},
			}

			client := &adapterMock.TokenClientPortMock{
				GetSecurityConfigFunc: func(ctx context.Context, server provisioning.Server) (provisioning.ServerSystemSecurity, error) {
					return provisioning.ServerSystemSecurity{}, nil
				},
			}

			tokenSvc := provisioningToken.New(repo, updateSvc, channelSvc, flasherAdapter, client, provisioningToken.WithDeployableApplications(domain.DeployablePrimaryApplications()))
			for _, image := range tc.existingImages {
				tokenSvc.AddImage(image.imageUUID, image.tokenID, image.imageType, image.architecture, image.channel, image.seedConfig, image.createdAt)
			}

			// Run test
			rc, filename, err := tokenSvc.GetPreSeededImage(context.Background(), tc.tokenIDArg, tc.imageUUIDArg)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantFilename, filename)
			require.Len(t, tokenSvc.GetImages(), tc.wantImageCount)

			if rc != nil {
				defer rc.Close()

				body, err := io.ReadAll(rc)
				require.NoError(t, err)
				require.Equal(t, `Foobar`, string(body))
			}
		})
	}
}

func TestTokenService_GetTokenProviderConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                        string
		flasherGetProviderConfig    *api.TokenProviderConfig
		flasherGetProviderConfigErr error

		assertErr require.ErrorAssertionFunc
		want      *api.TokenProviderConfig
	}{
		{
			name: "success",
			flasherGetProviderConfig: &api.TokenProviderConfig{
				Version: "1",
			},

			assertErr: require.NoError,
			want: &api.TokenProviderConfig{
				Version: "1",
			},
		},
		{
			name: "error - flasher.GetProviderConfig",
			flasherGetProviderConfig: &api.TokenProviderConfig{
				Version: "1",
			},
			flasherGetProviderConfigErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			flasher := &adapterMock.FlasherPortMock{
				GetProviderConfigFunc: func(ctx context.Context, id uuid.UUID) (*api.TokenProviderConfig, error) {
					return tc.flasherGetProviderConfig, tc.flasherGetProviderConfigErr
				},
			}

			tokenSvc := provisioningToken.New(nil, nil, nil, flasher, nil)

			// Run test
			got, err := tokenSvc.GetTokenProviderConfig(t.Context(), uuidgen.FromPattern(t, "1"))

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestTokenService_CreateTokenSeed(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                   string
		tokenSeed              provisioning.TokenSeed
		randomUUIDErr          error
		repoCreateTokenSeedErr error

		assertErr         require.ErrorAssertionFunc
		wantRepoCalls     int
		wantImageRevision string
	}{
		{
			name: "success",
			tokenSeed: provisioning.TokenSeed{
				Name:          "config",
				ImageRevision: "from the client",
			},

			assertErr:         require.NoError,
			wantRepoCalls:     1,
			wantImageRevision: uuidB.String(),
		},
		{
			name: "error - empty name",
			tokenSeed: provisioning.TokenSeed{
				Name: "", // invalid
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr)
			},
			wantRepoCalls:     0,
			wantImageRevision: "",
		},
		{
			name: "error - application not deployable on HypervisorOS",
			tokenSeed: provisioning.TokenSeed{
				Name: "config",
				Seeds: provisioning.TokenImageSeedConfigs{
					Applications: api.SeedApplications{
						Version:      "1",
						Applications: []api.SeedApplication{{Name: "incus"}},
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrInvalidArgument, a...)
			},
			wantRepoCalls:     0,
			wantImageRevision: "",
		},
		{
			name: "error - random UUID",
			tokenSeed: provisioning.TokenSeed{
				Name: "config",
			},
			randomUUIDErr: boom.Error,

			assertErr:         boom.ErrorIs,
			wantRepoCalls:     0,
			wantImageRevision: "",
		},
		{
			name: "error - repo.Create",
			tokenSeed: provisioning.TokenSeed{
				Name: "config",
			},
			repoCreateTokenSeedErr: boom.Error,

			assertErr:         boom.ErrorIs,
			wantRepoCalls:     1,
			wantImageRevision: uuidB.String(),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var imageRevision string

			repo := &mock.TokenRepoMock{
				CreateTokenSeedFunc: func(ctx context.Context, seedConfig provisioning.TokenSeed) (int64, error) {
					imageRevision = seedConfig.ImageRevision

					return 1, tc.repoCreateTokenSeedErr
				},
			}

			tokenSvc := provisioningToken.New(repo, nil, nil, nil, nil, provisioningToken.WithRandomUUID(func() (uuid.UUID, error) {
				return uuidB, tc.randomUUIDErr
			}), provisioningToken.WithDeployableApplications(domain.DeployablePrimaryApplicationsHypervisorOS()))

			// Run test
			_, err := tokenSvc.CreateTokenSeed(t.Context(), tc.tokenSeed)

			// Assert
			tc.assertErr(t, err)
			require.Len(t, repo.CreateTokenSeedCalls(), tc.wantRepoCalls)
			require.Equal(t, tc.wantImageRevision, imageRevision, "A new token seed always gets a new image revision, so it never reaches the images of a deleted token seed with the same name.")
		})
	}
}

func TestTokenService_GetTokenSeedsAll(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                      string
		repoGetTokenSeedAllTokens provisioning.TokenSeeds
		repoGetTokenSeedAllErr    error

		assertErr require.ErrorAssertionFunc
		count     int
	}{
		{
			name: "success",
			repoGetTokenSeedAllTokens: provisioning.TokenSeeds{
				provisioning.TokenSeed{
					ID:    1,
					Token: uuidgen.FromPattern(t, "1"),
					Name:  "1",
				},
				provisioning.TokenSeed{
					ID:    2,
					Token: uuidgen.FromPattern(t, "1"),
					Name:  "2",
				},
			},

			assertErr: require.NoError,
			count:     2,
		},
		{
			name:                   "error - repo",
			repoGetTokenSeedAllErr: boom.Error,

			assertErr: boom.ErrorIs,
			count:     0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &mock.TokenRepoMock{
				GetTokenSeedAllFunc: func(ctx context.Context, id uuid.UUID) (provisioning.TokenSeeds, error) {
					return tc.repoGetTokenSeedAllTokens, tc.repoGetTokenSeedAllErr
				},
			}

			tokenSvc := provisioningToken.New(repo, nil, nil, nil, nil)

			// Run test
			tokens, err := tokenSvc.GetTokenSeedAll(context.Background(), uuidgen.FromPattern(t, "1"))

			// Assert
			tc.assertErr(t, err)
			require.Len(t, tokens, tc.count)
		})
	}
}

func TestTokenService_GetTokenSeedAllNames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                        string
		idArg                       uuid.UUID
		repoGetTokenSeedAllNames    []string
		repoGetTokenSeedAllNamesErr error

		assertErr require.ErrorAssertionFunc
		count     int
	}{
		{
			name:  "success",
			idArg: uuidgen.FromPattern(t, "1"),
			repoGetTokenSeedAllNames: []string{
				"config 1",
				"config 2",
			},

			assertErr: require.NoError,
			count:     2,
		},
		{
			name:                        "error - repo",
			idArg:                       uuidgen.FromPattern(t, "1"),
			repoGetTokenSeedAllNamesErr: boom.Error,

			assertErr: boom.ErrorIs,
			count:     0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &mock.TokenRepoMock{
				GetTokenSeedAllNamesFunc: func(ctx context.Context, id uuid.UUID) ([]string, error) {
					return tc.repoGetTokenSeedAllNames, tc.repoGetTokenSeedAllNamesErr
				},
			}

			tokenSvc := provisioningToken.New(repo, nil, nil, nil, nil)

			// Run test
			tokenIDs, err := tokenSvc.GetTokenSeedAllNames(context.Background(), tc.idArg)

			// Assert
			tc.assertErr(t, err)
			require.Len(t, tokenIDs, tc.count)
		})
	}
}

func TestTokenService_GetTokenSeedByName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                      string
		idArg                     uuid.UUID
		nameArg                   string
		repoGetTokenSeedByName    *provisioning.TokenSeed
		repoGetTokenSeedByNameErr error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:    "success",
			idArg:   uuidgen.FromPattern(t, "1"),
			nameArg: "config",
			repoGetTokenSeedByName: &provisioning.TokenSeed{
				ID:    1,
				Token: uuidgen.FromPattern(t, "1"),
				Name:  "config",
			},

			assertErr: require.NoError,
		},
		{
			name:                      "error",
			idArg:                     uuidgen.FromPattern(t, "1"),
			nameArg:                   "config",
			repoGetTokenSeedByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &mock.TokenRepoMock{
				GetTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) (*provisioning.TokenSeed, error) {
					return tc.repoGetTokenSeedByName, tc.repoGetTokenSeedByNameErr
				},
			}

			tokenSvc := provisioningToken.New(repo, nil, nil, nil, nil)

			// Run test
			tokenSeed, err := tokenSvc.GetTokenSeedByName(t.Context(), tc.idArg, tc.nameArg)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.repoGetTokenSeedByName, tokenSeed)
		})
	}
}

func TestTokenService_UpdateTokenSeed(t *testing.T) {
	t.Parallel()

	currentTokenSeed := provisioning.TokenSeed{
		ID:            1,
		Token:         uuidA,
		Name:          "one",
		Description:   "description",
		Public:        true,
		ImageRevision: "rev-current",
	}

	tests := []struct {
		name                         string
		token                        provisioning.TokenSeed
		force                        bool
		repoGetTokenSeedByNameErr    error
		serverSvcGetAllNames         []string
		serverSvcGetAllNamesErr      error
		repoUpdateTokenSeedErr       error
		flasherRemoveSeededImagesErr error
		wantServerSvcGetAllNamesCall int
		wantRemovedCachePrefixes     []string
		wantImageRevision            string

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success - description changed",
			token: provisioning.TokenSeed{
				ID:          1,
				Token:       uuidA,
				Name:        "one",
				Description: "new description",
				Public:      true,
			},
			serverSvcGetAllNames: []string{"server"},
			wantImageRevision:    "rev-current",

			assertErr: require.NoError,
		},
		{
			name: "success - seeds changed without active deployment",
			token: provisioning.TokenSeed{
				ID:          1,
				Token:       uuidA,
				Name:        "one",
				Description: "description",
				Public:      true,
				Seeds: provisioning.TokenImageSeedConfigs{
					Install: api.SeedInstall{
						ForceReboot: true,
					},
				},
			},
			wantServerSvcGetAllNamesCall: 1,
			wantImageRevision:            "rev-current",

			assertErr: require.NoError,
		},
		{
			name: "success - public changed with active deployment and force",
			token: provisioning.TokenSeed{
				ID:          1,
				Token:       uuidA,
				Name:        "one",
				Description: "description",
				Public:      false,
			},
			force:                    true,
			serverSvcGetAllNames:     []string{"server"},
			wantRemovedCachePrefixes: []string{provisioning.SeedImageCachePrefix(uuidA, "one")},
			wantImageRevision:        uuidB.String(),

			assertErr: require.NoError,
		},
		{
			name: "error - empty name",
			token: provisioning.TokenSeed{
				ID:    1,
				Token: uuidA,
				Name:  "", // invalid
			},
			wantImageRevision: "",

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr)
			},
		},
		{
			name: "error - application not deployable on HypervisorOS",
			token: provisioning.TokenSeed{
				ID:    1,
				Token: uuidA,
				Name:  "one",
				Seeds: provisioning.TokenImageSeedConfigs{
					Applications: api.SeedApplications{
						Version:      "1",
						Applications: []api.SeedApplication{{Name: "incus"}},
					},
				},
			},
			wantImageRevision: "",

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrInvalidArgument, a...)
			},
		},
		{
			name: "error - repo.GetTokenSeedByName",
			token: provisioning.TokenSeed{
				ID:    1,
				Token: uuidA,
				Name:  "one",
			},
			repoGetTokenSeedByNameErr: boom.Error,
			wantImageRevision:         "",

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - public changed with active deployment",
			token: provisioning.TokenSeed{
				ID:          1,
				Token:       uuidA,
				Name:        "one",
				Description: "description",
				Public:      false,
			},
			serverSvcGetAllNames:         []string{"server"},
			wantServerSvcGetAllNamesCall: 1,
			wantImageRevision:            "",

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
			},
		},
		{
			name: "error - seeds changed with active deployment",
			token: provisioning.TokenSeed{
				ID:          1,
				Token:       uuidA,
				Name:        "one",
				Description: "description",
				Public:      true,
				Seeds: provisioning.TokenImageSeedConfigs{
					Install: api.SeedInstall{
						ForceReboot: true,
					},
				},
			},
			serverSvcGetAllNames:         []string{"server"},
			wantServerSvcGetAllNamesCall: 1,
			wantImageRevision:            "",

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
			},
		},
		{
			name: "error - serverSvc.GetAllNamesWithActiveDeploymentByTokenSeed",
			token: provisioning.TokenSeed{
				ID:          1,
				Token:       uuidA,
				Name:        "one",
				Description: "description",
				Public:      false,
			},
			serverSvcGetAllNamesErr:      boom.Error,
			wantServerSvcGetAllNamesCall: 1,
			wantImageRevision:            "",

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - repo.UpdateTokenSeed",
			token: provisioning.TokenSeed{
				ID:          1,
				Token:       uuidA,
				Name:        "one",
				Description: "new description",
				Public:      true,
			},
			repoUpdateTokenSeedErr: boom.Error,
			wantImageRevision:      "rev-current",

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - flasher.RemoveSeededImages",
			token: provisioning.TokenSeed{
				ID:          1,
				Token:       uuidA,
				Name:        "one",
				Description: "description",
				Public:      false,
			},
			flasherRemoveSeededImagesErr: boom.Error,
			wantServerSvcGetAllNamesCall: 1,
			wantRemovedCachePrefixes:     []string{provisioning.SeedImageCachePrefix(uuidA, "one")},
			wantImageRevision:            uuidB.String(),

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var imageRevision string

			repo := &mock.TokenRepoMock{
				GetTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) (*provisioning.TokenSeed, error) {
					return &currentTokenSeed, tc.repoGetTokenSeedByNameErr
				},
				UpdateTokenSeedFunc: func(ctx context.Context, tokenSeedConfig provisioning.TokenSeed) error {
					imageRevision = tokenSeedConfig.ImageRevision

					return tc.repoUpdateTokenSeedErr
				},
			}

			serverSvc := &svcMock.ServerServiceMock{
				GetAllNamesWithActiveDeploymentByTokenSeedFunc: func(ctx context.Context, tokenUUID uuid.UUID, seed string) ([]string, error) {
					return tc.serverSvcGetAllNames, tc.serverSvcGetAllNamesErr
				},
			}

			var removedCachePrefixes []string

			flasher := &adapterMock.FlasherPortMock{
				RemoveSeededImageRecordsFunc: func(ctx context.Context, cachePrefix string) error {
					return nil
				},
				RemoveSeededImagesFunc: func(ctx context.Context, cachePrefix string) error {
					removedCachePrefixes = append(removedCachePrefixes, cachePrefix)

					return tc.flasherRemoveSeededImagesErr
				},
			}

			tokenSvc := provisioningToken.New(repo, nil, nil, flasher, nil, provisioningToken.WithRandomUUID(func() (uuid.UUID, error) {
				return uuidB, nil
			}), provisioningToken.WithDeployableApplications(domain.DeployablePrimaryApplicationsHypervisorOS()))
			tokenSvc.SetServerService(serverSvc)

			// Run test
			err := tokenSvc.UpdateTokenSeed(context.Background(), tc.token, tc.force)

			// Assert
			tc.assertErr(t, err)
			require.Len(t, serverSvc.GetAllNamesWithActiveDeploymentByTokenSeedCalls(), tc.wantServerSvcGetAllNamesCall, "The active deployments are only checked, if the image changes and force is not set.")
			require.Equal(t, tc.wantRemovedCachePrefixes, removedCachePrefixes, "The cached images are only removed, if the token seed is not public anymore.")
			require.Equal(t, tc.wantImageRevision, imageRevision, "The image revision is kept, unless the token seed is not public anymore.")
		})
	}
}

func TestTokenService_RenameTokenSeed(t *testing.T) {
	validationErr := func(tt require.TestingT, err error, a ...any) {
		var verr domain.ErrValidation
		require.ErrorAs(tt, err, &verr, a...)
	}

	tests := []struct {
		name                         string
		oldNameArg                   string
		newNameArg                   string
		force                        bool
		serverSvcGetAllNames         []string
		serverSvcGetAllNamesErr      error
		repoRenameTokenSeedErr       error
		flasherRemoveSeededImagesErr error
		wantRepoRenameCalls          int
		wantRemovedCachePrefixes     []string

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:                     "success",
			oldNameArg:               "one",
			newNameArg:               "one-new",
			wantRepoRenameCalls:      1,
			wantRemovedCachePrefixes: []string{provisioning.SeedImageCachePrefix(uuidA, "one")},

			assertErr: require.NoError,
		},
		{
			name:                     "success - active deployment with force",
			oldNameArg:               "one",
			newNameArg:               "one-new",
			force:                    true,
			serverSvcGetAllNames:     []string{"server"},
			wantRepoRenameCalls:      1,
			wantRemovedCachePrefixes: []string{provisioning.SeedImageCachePrefix(uuidA, "one")},

			assertErr: require.NoError,
		},
		{
			name:       "error - old name empty",
			oldNameArg: "", // invalid
			newNameArg: "one-new",

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
			},
		},
		{
			name:       "error - new name empty",
			oldNameArg: "one",
			newNameArg: "", // invalid

			assertErr: validationErr,
		},
		{
			name:       "error - new name with prohibited character",
			oldNameArg: "one",
			newNameArg: "one new", // invalid

			assertErr: validationErr,
		},
		{
			name:       "error - old and new name equal",
			oldNameArg: "one",
			newNameArg: "one", // invalid

			assertErr: validationErr,
		},
		{
			name:                 "error - active deployment",
			oldNameArg:           "one",
			newNameArg:           "one-new",
			serverSvcGetAllNames: []string{"server"},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
			},
		},
		{
			name:                    "error - serverSvc.GetAllNamesWithActiveDeploymentByTokenSeed",
			oldNameArg:              "one",
			newNameArg:              "one-new",
			serverSvcGetAllNamesErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:                   "error - repo.RenameTokenSeed",
			oldNameArg:             "one",
			newNameArg:             "one-new",
			repoRenameTokenSeedErr: boom.Error,
			wantRepoRenameCalls:    1,

			assertErr: boom.ErrorIs,
		},
		{
			name:                         "error - flasher.RemoveSeededImages",
			oldNameArg:                   "one",
			newNameArg:                   "one-new",
			flasherRemoveSeededImagesErr: boom.Error,
			wantRepoRenameCalls:          1,
			wantRemovedCachePrefixes:     []string{provisioning.SeedImageCachePrefix(uuidA, "one")},

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &mock.TokenRepoMock{
				RenameTokenSeedFunc: func(ctx context.Context, id uuid.UUID, oldName string, newName string, imageRevision string) error {
					return tc.repoRenameTokenSeedErr
				},
			}

			serverSvc := &svcMock.ServerServiceMock{
				GetAllNamesWithActiveDeploymentByTokenSeedFunc: func(ctx context.Context, tokenUUID uuid.UUID, seed string) ([]string, error) {
					return tc.serverSvcGetAllNames, tc.serverSvcGetAllNamesErr
				},
			}

			var removedCachePrefixes []string

			flasher := &adapterMock.FlasherPortMock{
				RemoveSeededImageRecordsFunc: func(ctx context.Context, cachePrefix string) error {
					return nil
				},
				RemoveSeededImagesFunc: func(ctx context.Context, cachePrefix string) error {
					removedCachePrefixes = append(removedCachePrefixes, cachePrefix)

					return tc.flasherRemoveSeededImagesErr
				},
			}

			tokenSvc := provisioningToken.New(repo, nil, nil, flasher, nil, provisioningToken.WithRandomUUID(func() (uuid.UUID, error) {
				return uuidB, nil
			}))
			tokenSvc.SetServerService(serverSvc)

			// Run test
			err := tokenSvc.RenameTokenSeed(context.Background(), uuidA, tc.oldNameArg, tc.newNameArg, tc.force)

			// Assert
			tc.assertErr(t, err)
			require.Len(t, repo.RenameTokenSeedCalls(), tc.wantRepoRenameCalls, "The token seed is only renamed, if no active deployment uses it or force is set.")
			for _, call := range repo.RenameTokenSeedCalls() {
				require.Equal(t, uuidB.String(), call.ImageRevision, "A renamed token seed gets a new image revision, so renaming it back does not reach its old images.")
			}

			require.Equal(t, tc.wantRemovedCachePrefixes, removedCachePrefixes, "The cached images of the old name are only removed, if the token seed has been renamed.")
		})
	}
}

func TestTokenService_DeleteTokenSeedByUUID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                         string
		idArg                        uuid.UUID
		nameArg                      string
		force                        bool
		serverSvcGetAllNames         []string
		serverSvcGetAllNamesErr      error
		repoDeleteTokenSeedByNameErr error
		flasherRemoveSeededImagesErr error
		wantRepoDeleteCalls          int
		wantRemovedCachePrefixes     []string

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:                     "success",
			idArg:                    uuidA,
			nameArg:                  "1",
			wantRepoDeleteCalls:      1,
			wantRemovedCachePrefixes: []string{provisioning.SeedImageCachePrefix(uuidA, "1")},

			assertErr: require.NoError,
		},
		{
			name:                     "success - active deployment with force",
			idArg:                    uuidA,
			nameArg:                  "1",
			force:                    true,
			serverSvcGetAllNames:     []string{"server"},
			wantRepoDeleteCalls:      1,
			wantRemovedCachePrefixes: []string{provisioning.SeedImageCachePrefix(uuidA, "1")},

			assertErr: require.NoError,
		},
		{
			name:                 "error - active deployment",
			idArg:                uuidA,
			nameArg:              "1",
			serverSvcGetAllNames: []string{"server"},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
			},
		},
		{
			name:                    "error - serverSvc.GetAllNamesWithActiveDeploymentByTokenSeed",
			idArg:                   uuidA,
			nameArg:                 "1",
			serverSvcGetAllNamesErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:                         "error - repo",
			idArg:                        uuidA,
			nameArg:                      "1",
			repoDeleteTokenSeedByNameErr: boom.Error,
			wantRepoDeleteCalls:          1,

			assertErr: boom.ErrorIs,
		},
		{
			name:                         "error - flasher.RemoveSeededImages",
			idArg:                        uuidA,
			nameArg:                      "1",
			flasherRemoveSeededImagesErr: boom.Error,
			wantRepoDeleteCalls:          1,
			wantRemovedCachePrefixes:     []string{provisioning.SeedImageCachePrefix(uuidA, "1")},

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &mock.TokenRepoMock{
				DeleteTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) error {
					return tc.repoDeleteTokenSeedByNameErr
				},
			}

			serverSvc := &svcMock.ServerServiceMock{
				GetAllNamesWithActiveDeploymentByTokenSeedFunc: func(ctx context.Context, tokenUUID uuid.UUID, seed string) ([]string, error) {
					return tc.serverSvcGetAllNames, tc.serverSvcGetAllNamesErr
				},
			}

			var removedCachePrefixes []string

			flasher := &adapterMock.FlasherPortMock{
				RemoveSeededImageRecordsFunc: func(ctx context.Context, cachePrefix string) error {
					return nil
				},
				RemoveSeededImagesFunc: func(ctx context.Context, cachePrefix string) error {
					removedCachePrefixes = append(removedCachePrefixes, cachePrefix)

					return tc.flasherRemoveSeededImagesErr
				},
			}

			tokenSvc := provisioningToken.New(repo, nil, nil, flasher, nil)
			tokenSvc.SetServerService(serverSvc)

			// Run test
			err := tokenSvc.DeleteTokenSeedByName(context.Background(), tc.idArg, tc.nameArg, tc.force)

			// Assert
			tc.assertErr(t, err)
			require.Len(t, repo.DeleteTokenSeedByNameCalls(), tc.wantRepoDeleteCalls, "The token seed is only deleted, if no active deployment uses it or force is set.")
			require.Equal(t, tc.wantRemovedCachePrefixes, removedCachePrefixes, "The cached images are only removed, if the token seed has been deleted.")
		})
	}
}

func TestTokenService_GetCompressedTokenImageFromTokenSeed(t *testing.T) {
	updateUUID := uuid.MustParse(`00219aa8-ae44-4306-927e-728a2f780836`)

	tmpDir := t.TempDir()
	isoGzFilename := filepath.Join(tmpDir, "some.iso.gz")

	f, err := os.Create(isoGzFilename)
	defer func() { _ = f.Close() }()

	require.NoError(t, err)

	_, err = io.WriteString(f, `Foobar`)
	require.NoError(t, err)

	tests := []struct {
		name                                           string
		imageTypeArg                                   api.ImageType
		architectureArg                                images.UpdateFileArchitecture
		channelArg                                     string
		repoGetByUUIDErr                               error
		repoGetTokenSeedByName                         *provisioning.TokenSeed
		repoGetTokenSeedByNameErr                      error
		updateSvcGetAllWithFilterUpdates               provisioning.Updates
		updateSvcGetAllWithFilterErr                   error
		updateSvcGetUpdateAllFilesUpdateFiles          provisioning.UpdateFiles
		updateSvcGetUpdateAllFilesErr                  error
		updateSvcGetFileByFilenameReadCloser           io.ReadCloser
		updateSvcGetFileByFilenameErr                  error
		channelSvcGetByNameErr                         error
		flasherAdapterGenerateCompressedSeededImageErr error
		clientGetSecurityConfigErr                     error

		assertErr      require.ErrorAssertionFunc
		wantChannel    string
		wantIncusSeed  api.SeedIncus
		wantUpdateSeed api.SeedUpdate
	}{
		{
			name:                   "success",
			imageTypeArg:           api.ImageTypeISO,
			architectureArg:        images.UpdateFileArchitecture64BitX86,
			repoGetTokenSeedByName: &provisioning.TokenSeed{},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			updateSvcGetUpdateAllFilesUpdateFiles: provisioning.UpdateFiles{
				{
					Filename:     isoGzFilename,
					Type:         images.UpdateFileTypeImageISO,
					Architecture: images.UpdateFileArchitecture64BitX86,
				},
			},
			updateSvcGetFileByFilenameReadCloser: func() io.ReadCloser {
				f, err := os.Open(isoGzFilename)
				require.NoError(t, err)

				return f
			}(),

			assertErr:   require.NoError,
			wantChannel: "token-channel",
		},
		{
			name:                   "success - with channel",
			imageTypeArg:           api.ImageTypeISO,
			architectureArg:        images.UpdateFileArchitecture64BitX86,
			channelArg:             "testing",
			repoGetTokenSeedByName: &provisioning.TokenSeed{},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			updateSvcGetUpdateAllFilesUpdateFiles: provisioning.UpdateFiles{
				{
					Filename:     isoGzFilename,
					Type:         images.UpdateFileTypeImageISO,
					Architecture: images.UpdateFileArchitecture64BitX86,
				},
			},
			updateSvcGetFileByFilenameReadCloser: func() io.ReadCloser {
				f, err := os.Open(isoGzFilename)
				require.NoError(t, err)

				return f
			}(),

			assertErr:   require.NoError,
			wantChannel: "testing",
		},
		{
			name:            "success - persisted incus and update seeds are ignored",
			imageTypeArg:    api.ImageTypeISO,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			repoGetTokenSeedByName: &provisioning.TokenSeed{
				Seeds: provisioning.TokenImageSeedConfigs{
					Incus: api.SeedIncus{
						Version:       "1",
						ApplyDefaults: true,
					},
					Update: api.SeedUpdate{
						Version: "1",
						SystemUpdateConfig: api.SeedUpdateConfig{
							AutoReboot:     true,
							Channel:        "production",
							CheckFrequency: "daily",
						},
					},
				},
			},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			updateSvcGetUpdateAllFilesUpdateFiles: provisioning.UpdateFiles{
				{
					Filename:     isoGzFilename,
					Type:         images.UpdateFileTypeImageISO,
					Architecture: images.UpdateFileArchitecture64BitX86,
				},
			},
			updateSvcGetFileByFilenameReadCloser: func() io.ReadCloser {
				f, err := os.Open(isoGzFilename)
				require.NoError(t, err)

				return f
			}(),

			assertErr:   require.NoError,
			wantChannel: "token-channel",
			wantIncusSeed: api.SeedIncus{
				Version:       "1",
				ApplyDefaults: false,
			},
			wantUpdateSeed: api.SeedUpdate{
				Version: "1",
				SystemUpdateConfig: api.SeedUpdateConfig{
					AutoReboot:     false,
					Channel:        "token-channel",
					CheckFrequency: "never",
				},
			},
		},

		{
			name:            "error - invalid image type",
			imageTypeArg:    api.ImageType(`invalid`), // invalid
			architectureArg: images.UpdateFileArchitecture64BitX86,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name:            "error - invalid architecture",
			imageTypeArg:    api.ImageTypeISO,
			architectureArg: images.UpdateFileArchitecture("invalid"), // invalid

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name:            "error - invalid architecture - empty",
			imageTypeArg:    api.ImageTypeISO,
			architectureArg: images.UpdateFileArchitectureUndefined, // invalid

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name:             "error - repo.GetByUUID",
			imageTypeArg:     api.ImageTypeISO,
			architectureArg:  images.UpdateFileArchitecture64BitX86,
			repoGetByUUIDErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:                      "error - repo.GetTokenSeedByName",
			imageTypeArg:              api.ImageTypeISO,
			architectureArg:           images.UpdateFileArchitecture64BitX86,
			repoGetTokenSeedByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:                         "error - updateSvc.GetAllWithFilter",
			imageTypeArg:                 api.ImageTypeISO,
			architectureArg:              images.UpdateFileArchitecture64BitX86,
			repoGetTokenSeedByName:       &provisioning.TokenSeed{},
			updateSvcGetAllWithFilterErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantChannel: "token-channel",
		},
		{
			name:                             "error - updateSvc.GetAllWithFilter - no updates",
			imageTypeArg:                     api.ImageTypeISO,
			architectureArg:                  images.UpdateFileArchitecture64BitX86,
			repoGetTokenSeedByName:           &provisioning.TokenSeed{},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrNotFound)
				require.ErrorContains(tt, err, `Channel "token-channel" contains no update which is ready`)
			},
			wantChannel: "token-channel",
		},
		{
			name:                   "error - updateSvc.GetUpdateAllFiles",
			imageTypeArg:           api.ImageTypeISO,
			architectureArg:        images.UpdateFileArchitecture64BitX86,
			repoGetTokenSeedByName: &provisioning.TokenSeed{},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			updateSvcGetUpdateAllFilesErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantChannel: "token-channel",
		},
		{
			name:                   "error - updateSvc.GetUpdateAllFiles - no files",
			imageTypeArg:           api.ImageTypeISO,
			architectureArg:        images.UpdateFileArchitecture64BitX86,
			repoGetTokenSeedByName: &provisioning.TokenSeed{},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			updateSvcGetUpdateAllFilesUpdateFiles: provisioning.UpdateFiles{},

			assertErr:   errassert.NotFoundErrorContains(`Update "00219aa8-ae44-4306-927e-728a2f780836" provides no image of type "iso" for architecture "x86_64"`),
			wantChannel: "token-channel",
		},
		{
			name:                   "error - client.GetSecurityConfig",
			imageTypeArg:           api.ImageTypeISO,
			architectureArg:        images.UpdateFileArchitecture64BitX86,
			repoGetTokenSeedByName: &provisioning.TokenSeed{},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			clientGetSecurityConfigErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantChannel: "token-channel",
		},
		{
			name:                   "error - updateSvc.GetUpdateByFilename",
			imageTypeArg:           api.ImageTypeISO,
			architectureArg:        images.UpdateFileArchitecture64BitX86,
			repoGetTokenSeedByName: &provisioning.TokenSeed{},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			updateSvcGetUpdateAllFilesUpdateFiles: provisioning.UpdateFiles{
				{
					Filename:     isoGzFilename,
					Type:         images.UpdateFileTypeImageISO,
					Architecture: images.UpdateFileArchitecture64BitX86,
				},
			},
			updateSvcGetFileByFilenameErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantChannel: "token-channel",
		},
		{
			name:                   "error - update channel not found",
			imageTypeArg:           api.ImageTypeISO,
			architectureArg:        images.UpdateFileArchitecture64BitX86,
			repoGetTokenSeedByName: &provisioning.TokenSeed{},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			updateSvcGetUpdateAllFilesUpdateFiles: provisioning.UpdateFiles{
				{
					Filename:     isoGzFilename,
					Type:         images.UpdateFileTypeImageISO,
					Architecture: images.UpdateFileArchitecture64BitX86,
				},
			},
			updateSvcGetFileByFilenameReadCloser: func() io.ReadCloser {
				f, err := os.Open(isoGzFilename)
				require.NoError(t, err)

				return f
			}(),
			channelSvcGetByNameErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantChannel: "token-channel",
		},
		{
			name:                   "error - flasher.GenerateCompressedSeededImage",
			imageTypeArg:           api.ImageTypeISO,
			architectureArg:        images.UpdateFileArchitecture64BitX86,
			repoGetTokenSeedByName: &provisioning.TokenSeed{},
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{
				{
					UUID: updateUUID,
				},
			},
			updateSvcGetUpdateAllFilesUpdateFiles: provisioning.UpdateFiles{
				{
					Filename:     isoGzFilename,
					Type:         images.UpdateFileTypeImageISO,
					Architecture: images.UpdateFileArchitecture64BitX86,
				},
			},
			updateSvcGetFileByFilenameReadCloser: func() io.ReadCloser {
				f, err := os.Open(isoGzFilename)
				require.NoError(t, err)

				return f
			}(),
			flasherAdapterGenerateCompressedSeededImageErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantChannel: "token-channel",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{}, nil)

			repo := &mock.TokenRepoMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Token, error) {
					require.Equal(t, uuidgen.FromPattern(t, "1"), id)
					return &provisioning.Token{Channel: "token-channel"}, tc.repoGetByUUIDErr
				},
				GetTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) (*provisioning.TokenSeed, error) {
					return tc.repoGetTokenSeedByName, tc.repoGetTokenSeedByNameErr
				},
			}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					require.Equal(t, tc.wantChannel, *filter.Channel)
					return tc.updateSvcGetAllWithFilterUpdates, tc.updateSvcGetAllWithFilterErr
				},
				GetUpdateAllFilesFunc: func(ctx context.Context, id uuid.UUID) (provisioning.UpdateFiles, error) {
					return tc.updateSvcGetUpdateAllFilesUpdateFiles, tc.updateSvcGetUpdateAllFilesErr
				},
				GetUpdateFileByFilenameFunc: func(ctx context.Context, id uuid.UUID, filename string) (io.ReadCloser, int, error) {
					return tc.updateSvcGetFileByFilenameReadCloser, -1, tc.updateSvcGetFileByFilenameErr
				},
			}

			channelSvc := &svcMock.ChannelServiceMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Channel, error) {
					return nil, tc.channelSvcGetByNameErr
				},
			}

			flasherAdapter := &adapterMock.FlasherPortMock{
				GenerateCompressedSeededImageFunc: func(ctx context.Context, id uuid.UUID, seedConfig provisioning.TokenImageSeedConfigs, rc io.ReadCloser) (io.ReadCloser, error) {
					if tc.wantIncusSeed.Version != "" {
						require.Equal(t, tc.wantIncusSeed, seedConfig.Incus)
						require.Equal(t, tc.wantUpdateSeed, seedConfig.Update)
					}

					return rc, tc.flasherAdapterGenerateCompressedSeededImageErr
				},
			}

			client := &adapterMock.TokenClientPortMock{
				GetSecurityConfigFunc: func(ctx context.Context, server provisioning.Server) (provisioning.ServerSystemSecurity, error) {
					return provisioning.ServerSystemSecurity{}, tc.clientGetSecurityConfigErr
				},
			}

			tokenSvc := provisioningToken.New(repo, updateSvc, channelSvc, flasherAdapter, client)

			// Run test
			rc, err := tokenSvc.GetCompressedTokenImageFromTokenSeed(context.Background(), uuidgen.FromPattern(t, "1"), "config", tc.imageTypeArg, tc.architectureArg, tc.channelArg)

			// Assert
			tc.assertErr(t, err)
			if rc != nil {
				defer rc.Close()

				body, err := io.ReadAll(rc)
				require.NoError(t, err)
				require.Equal(t, `Foobar`, string(body))
			}
		})
	}
}

func TestTokenService_GetCompressedTokenImageFromTokenSeed_applications(t *testing.T) {
	tests := []struct {
		name                   string
		deployableApplications []string
		seedApplications       []api.SeedApplication

		assertErr                 require.ErrorAssertionFunc
		wantGenerateImageCalls    int
		wantGeneratedApplications []api.SeedApplication
	}{
		{
			name:                   "success - default application on HypervisorOS",
			deployableApplications: domain.DeployablePrimaryApplicationsHypervisorOS(),
			seedApplications:       nil,

			assertErr:                 require.NoError,
			wantGenerateImageCalls:    1,
			wantGeneratedApplications: []api.SeedApplication{{Name: "incus-lts-7.0"}},
		},
		{
			name:                   "success - default application if not on HypervisorOS",
			deployableApplications: domain.DeployablePrimaryApplications(),
			seedApplications:       nil,

			assertErr:                 require.NoError,
			wantGenerateImageCalls:    1,
			wantGeneratedApplications: []api.SeedApplication{{Name: "incus"}},
		},
		{
			name:                   "success - incus if not on HypervisorOS",
			deployableApplications: domain.DeployablePrimaryApplications(),
			seedApplications:       []api.SeedApplication{{Name: "incus"}, {Name: "debug"}},

			assertErr:                 require.NoError,
			wantGenerateImageCalls:    1,
			wantGeneratedApplications: []api.SeedApplication{{Name: "incus"}, {Name: "debug"}},
		},
		{
			name:                   "error - stored token seed with incus on HypervisorOS",
			deployableApplications: domain.DeployablePrimaryApplicationsHypervisorOS(),
			seedApplications:       []api.SeedApplication{{Name: "incus"}},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrInvalidArgument, a...)
				require.ErrorContains(tt, err, `Application "incus" can not be deployed by this Operations Center`, a...)
			},
			wantGenerateImageCalls:    0,
			wantGeneratedApplications: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{}, nil)

			repo := &mock.TokenRepoMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Token, error) {
					return &provisioning.Token{}, nil
				},
				GetTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) (*provisioning.TokenSeed, error) {
					return &provisioning.TokenSeed{
						Seeds: provisioning.TokenImageSeedConfigs{
							Applications: api.SeedApplications{
								Version:      "1",
								Applications: tc.seedApplications,
							},
						},
					}, nil
				},
			}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					return provisioning.Updates{{UUID: uuidgen.FromPattern(t, "2")}}, nil
				},
				GetUpdateAllFilesFunc: func(ctx context.Context, id uuid.UUID) (provisioning.UpdateFiles, error) {
					return provisioning.UpdateFiles{
						{
							Filename:     "image.iso.gz",
							Type:         images.UpdateFileTypeImageISO,
							Architecture: images.UpdateFileArchitecture64BitX86,
						},
					}, nil
				},
				GetUpdateFileByFilenameFunc: func(ctx context.Context, id uuid.UUID, filename string) (io.ReadCloser, int, error) {
					return io.NopCloser(strings.NewReader("image")), -1, nil
				},
			}

			channelSvc := &svcMock.ChannelServiceMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Channel, error) {
					return &provisioning.Channel{}, nil
				},
			}

			flasherAdapter := &adapterMock.FlasherPortMock{
				GenerateCompressedSeededImageFunc: func(ctx context.Context, id uuid.UUID, seedConfig provisioning.TokenImageSeedConfigs, rc io.ReadCloser) (io.ReadCloser, error) {
					return rc, nil
				},
			}

			client := &adapterMock.TokenClientPortMock{
				GetSecurityConfigFunc: func(ctx context.Context, server provisioning.Server) (provisioning.ServerSystemSecurity, error) {
					return provisioning.ServerSystemSecurity{}, nil
				},
			}

			tokenSvc := provisioningToken.New(repo, updateSvc, channelSvc, flasherAdapter, client, provisioningToken.WithDeployableApplications(tc.deployableApplications))

			// Run test
			rc, err := tokenSvc.GetCompressedTokenImageFromTokenSeed(t.Context(), uuidgen.FromPattern(t, "1"), "config", api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, "")

			// Assert
			tc.assertErr(t, err)
			if rc != nil {
				require.NoError(t, rc.Close())
			}

			calls := flasherAdapter.GenerateCompressedSeededImageCalls()
			require.Len(t, calls, tc.wantGenerateImageCalls, "GenerateCompressedSeededImage call count")
			for _, call := range calls {
				require.Equal(t, tc.wantGeneratedApplications, call.SeedConfig.Applications.Applications, "applications in the generated image")
			}
		})
	}
}

func TestTokenService_deployableApplications(t *testing.T) {
	seedsWithIncus := provisioning.TokenImageSeedConfigs{
		Applications: api.SeedApplications{
			Version:      "1",
			Applications: []api.SeedApplication{{Name: "incus"}},
		},
	}

	tests := []struct {
		name                   string
		deployableApplications []string
		run                    func(ctx context.Context, tokenSvc provisioning.TokenService) error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:                   "success - create token seed with incus if not on HypervisorOS",
			deployableApplications: domain.DeployablePrimaryApplications(),
			run: func(ctx context.Context, tokenSvc provisioning.TokenService) error {
				_, err := tokenSvc.CreateTokenSeed(ctx, provisioning.TokenSeed{Token: uuidgen.FromPattern(t, "1"), Name: "seed", Seeds: seedsWithIncus})
				return err
			},

			assertErr: require.NoError,
		},
		{
			name:                   "success - update token seed with incus if not on HypervisorOS",
			deployableApplications: domain.DeployablePrimaryApplications(),
			run: func(ctx context.Context, tokenSvc provisioning.TokenService) error {
				return tokenSvc.UpdateTokenSeed(ctx, provisioning.TokenSeed{Token: uuidgen.FromPattern(t, "1"), Name: "seed", Seeds: seedsWithIncus}, false)
			},

			assertErr: require.NoError,
		},
		{
			name:                   "success - prepare image with incus if not on HypervisorOS",
			deployableApplications: domain.DeployablePrimaryApplications(),
			run: func(ctx context.Context, tokenSvc provisioning.TokenService) error {
				_, err := tokenSvc.PreparePreSeededImage(ctx, uuidgen.FromPattern(t, "1"), api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, seedsWithIncus)
				return err
			},

			assertErr: require.NoError,
		},
		{
			name:                   "error - update token seed with incus on HypervisorOS",
			deployableApplications: domain.DeployablePrimaryApplicationsHypervisorOS(),
			run: func(ctx context.Context, tokenSvc provisioning.TokenService) error {
				return tokenSvc.UpdateTokenSeed(ctx, provisioning.TokenSeed{Token: uuidgen.FromPattern(t, "1"), Name: "seed", Description: "changed", Seeds: seedsWithIncus}, false)
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrInvalidArgument, a...)
				require.ErrorContains(tt, err, `Application "incus" can not be deployed by this Operations Center`, a...)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &mock.TokenRepoMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Token, error) {
					return &provisioning.Token{UUID: id}, nil
				},
				CreateTokenSeedFunc: func(ctx context.Context, seedConfig provisioning.TokenSeed) (int64, error) {
					return 1, nil
				},
				GetTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) (*provisioning.TokenSeed, error) {
					return &provisioning.TokenSeed{Token: id, Name: name, Seeds: seedsWithIncus}, nil
				},
				UpdateTokenSeedFunc: func(ctx context.Context, tokenSeedConfig provisioning.TokenSeed) error {
					return nil
				},
			}

			serverSvc := &svcMock.ServerServiceMock{
				GetAllNamesWithActiveDeploymentByTokenSeedFunc: func(ctx context.Context, tokenUUID uuid.UUID, seed string) ([]string, error) {
					return nil, nil
				},
			}

			flasher := &adapterMock.FlasherPortMock{
				RemoveSeededImageRecordsFunc: func(ctx context.Context, cachePrefix string) error {
					return nil
				},
				RemoveSeededImagesFunc: func(ctx context.Context, cachePrefix string) error {
					return nil
				},
			}

			tokenSvc := provisioningToken.New(repo, nil, nil, flasher, nil, provisioningToken.WithDeployableApplications(tc.deployableApplications))
			tokenSvc.SetServerService(serverSvc)

			// Run test
			err := tc.run(t.Context(), tokenSvc)

			// Assert
			tc.assertErr(t, err)
		})
	}
}

func TestTokenService_GetSeekableTokenImageFromTokenSeed(t *testing.T) {
	t.Parallel()

	const isoGzFilename = "IncusOS_1.iso.gz"

	tokenUUID := uuidgen.FromPattern(t, "1")
	updateUUID := uuidgen.FromPattern(t, "3")

	seedLastUpdated := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	modTime := time.Date(2026, 8, 2, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name            string
		imageTypeArg    api.ImageType
		architectureArg images.UpdateFileArchitecture
		channelArg      string

		repoGetByUUIDErr                      error
		repoGetTokenSeedByNameErr             error
		updateSvcGetAllWithFilterUpdates      provisioning.Updates
		updateSvcGetAllWithFilterErr          error
		updateSvcGetUpdateAllFilesUpdateFiles provisioning.UpdateFiles
		updateSvcGetUpdateAllFilesErr         error
		updateSvcGetUpdateFileByFilenameErr   error
		clientGetSecurityConfigErr            error
		channelSvcGetByNameErr                error
		flasherErr                            error

		assertErr   require.ErrorAssertionFunc
		wantChannel string
	}{
		{
			name:            "success",
			imageTypeArg:    api.ImageTypeISO,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			channelArg:      "stable",

			assertErr:   require.NoError,
			wantChannel: "stable",
		},
		{
			name:            "success - channel of the token",
			imageTypeArg:    api.ImageTypeISO,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			channelArg:      "",

			assertErr:   require.NoError,
			wantChannel: "token-channel",
		},
		{
			name:            "error - invalid image type",
			imageTypeArg:    api.ImageType("exe"),
			architectureArg: images.UpdateFileArchitecture64BitX86,
			channelArg:      "stable",

			assertErr:   errassert.ValidationError,
			wantChannel: "stable",
		},
		{
			name:            "error - invalid architecture",
			imageTypeArg:    api.ImageTypeISO,
			architectureArg: images.UpdateFileArchitecture("mips"),
			channelArg:      "stable",

			assertErr:   errassert.ValidationError,
			wantChannel: "stable",
		},
		{
			name:            "error - invalid architecture - empty",
			imageTypeArg:    api.ImageTypeISO,
			architectureArg: images.UpdateFileArchitectureUndefined,
			channelArg:      "stable",

			assertErr:   errassert.ValidationError,
			wantChannel: "stable",
		},
		{
			name:             "error - repo.GetByUUID",
			imageTypeArg:     api.ImageTypeISO,
			architectureArg:  images.UpdateFileArchitecture64BitX86,
			channelArg:       "stable",
			repoGetByUUIDErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantChannel: "stable",
		},
		{
			name:                      "error - repo.GetTokenSeedByName",
			imageTypeArg:              api.ImageTypeISO,
			architectureArg:           images.UpdateFileArchitecture64BitX86,
			channelArg:                "stable",
			repoGetTokenSeedByNameErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantChannel: "stable",
		},
		{
			name:                         "error - updateSvc.GetAllWithFilter",
			imageTypeArg:                 api.ImageTypeISO,
			architectureArg:              images.UpdateFileArchitecture64BitX86,
			channelArg:                   "stable",
			updateSvcGetAllWithFilterErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantChannel: "stable",
		},
		{
			name:                             "error - updateSvc.GetAllWithFilter - no updates",
			imageTypeArg:                     api.ImageTypeISO,
			architectureArg:                  images.UpdateFileArchitecture64BitX86,
			channelArg:                       "stable",
			updateSvcGetAllWithFilterUpdates: provisioning.Updates{},

			assertErr:   errassert.NotFoundErrorContains(`Channel "stable" contains no update which is ready`),
			wantChannel: "stable",
		},
		{
			name:                          "error - updateSvc.GetUpdateAllFiles",
			imageTypeArg:                  api.ImageTypeISO,
			architectureArg:               images.UpdateFileArchitecture64BitX86,
			channelArg:                    "stable",
			updateSvcGetUpdateAllFilesErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantChannel: "stable",
		},
		{
			name:                                  "error - updateSvc.GetUpdateAllFiles - no matching file",
			imageTypeArg:                          api.ImageTypeISO,
			architectureArg:                       images.UpdateFileArchitecture64BitX86,
			channelArg:                            "stable",
			updateSvcGetUpdateAllFilesUpdateFiles: provisioning.UpdateFiles{},

			assertErr:   errassert.NotFoundErrorContains(`provides no image of type "iso" for architecture "x86_64"`),
			wantChannel: "stable",
		},
		{
			name:                       "error - client.GetSecurityConfig",
			imageTypeArg:               api.ImageTypeISO,
			architectureArg:            images.UpdateFileArchitecture64BitX86,
			channelArg:                 "stable",
			clientGetSecurityConfigErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantChannel: "stable",
		},
		{
			name:                   "error - channelSvc.GetByName",
			imageTypeArg:           api.ImageTypeISO,
			architectureArg:        images.UpdateFileArchitecture64BitX86,
			channelArg:             "stable",
			channelSvcGetByNameErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantChannel: "stable",
		},
		{
			name:                                "error - updateSvc.GetUpdateFileByFilename",
			imageTypeArg:                        api.ImageTypeISO,
			architectureArg:                     images.UpdateFileArchitecture64BitX86,
			channelArg:                          "stable",
			updateSvcGetUpdateFileByFilenameErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantChannel: "stable",
		},
		{
			name:            "error - flasher.GenerateSeekableSeededImage",
			imageTypeArg:    api.ImageTypeISO,
			architectureArg: images.UpdateFileArchitecture64BitX86,
			channelArg:      "stable",
			flasherErr:      boom.Error,

			assertErr:   boom.ErrorIs,
			wantChannel: "stable",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			repo := &mock.TokenRepoMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Token, error) {
					require.Equal(t, tokenUUID, id)

					return &provisioning.Token{Channel: "token-channel"}, tc.repoGetByUUIDErr
				},
				GetTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) (*provisioning.TokenSeed, error) {
					return &provisioning.TokenSeed{LastUpdated: seedLastUpdated, ImageRevision: "rev-1"}, tc.repoGetTokenSeedByNameErr
				},
			}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					require.Equal(t, tc.wantChannel, *filter.Channel)

					if tc.updateSvcGetAllWithFilterUpdates != nil {
						return tc.updateSvcGetAllWithFilterUpdates, nil
					}

					return provisioning.Updates{{UUID: updateUUID}}, tc.updateSvcGetAllWithFilterErr
				},
				GetUpdateAllFilesFunc: func(ctx context.Context, id uuid.UUID) (provisioning.UpdateFiles, error) {
					if tc.updateSvcGetUpdateAllFilesUpdateFiles != nil {
						return tc.updateSvcGetUpdateAllFilesUpdateFiles, nil
					}

					return provisioning.UpdateFiles{
						{
							Filename:     isoGzFilename,
							Type:         images.UpdateFileTypeImageISO,
							Architecture: images.UpdateFileArchitecture64BitX86,
						},
					}, tc.updateSvcGetUpdateAllFilesErr
				},
				GetUpdateFileByFilenameFunc: func(ctx context.Context, id uuid.UUID, filename string) (io.ReadCloser, int, error) {
					if tc.updateSvcGetUpdateFileByFilenameErr != nil {
						return nil, 0, tc.updateSvcGetUpdateFileByFilenameErr
					}

					return io.NopCloser(strings.NewReader(strings.Repeat("x", 1024))), 1024, nil
				},
			}

			channelSvc := &svcMock.ChannelServiceMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Channel, error) {
					return &provisioning.Channel{Name: name}, tc.channelSvcGetByNameErr
				},
			}

			var (
				gotCacheID     string
				gotGeneration  uint64
				gotFingerprint string
			)

			flasherAdapter := &adapterMock.FlasherPortMock{
				SeedImageCacheGenerationFunc: func(ctx context.Context, cachePrefix string) uint64 {
					require.Empty(t, repo.GetTokenSeedByNameCalls(), "The generation is read before the token seed.")

					return 7
				},
				GenerateSeededImageFunc: func(ctx context.Context, cacheID string, generation uint64, fingerprint string, id uuid.UUID, seedConfig provisioning.TokenImageSeedConfigs, public bool, source provisioning.SeedImageSource) (io.ReadSeekCloser, provisioning.SeedImageInfo, error) {
					gotCacheID = cacheID
					gotGeneration = generation
					gotFingerprint = fingerprint

					rc, err := source(ctx)
					if err != nil {
						return nil, provisioning.SeedImageInfo{}, err
					}

					_ = rc.Close()

					if tc.flasherErr != nil {
						return nil, provisioning.SeedImageInfo{}, tc.flasherErr
					}

					return &closeTrackingReadSeeker{ReadSeeker: strings.NewReader(strings.Repeat("x", 1024)), closed: new(bool)}, provisioning.SeedImageInfo{Size: 1024, ModTime: modTime}, nil
				},
			}

			client := &adapterMock.TokenClientPortMock{
				GetSecurityConfigFunc: func(ctx context.Context, server provisioning.Server) (provisioning.ServerSystemSecurity, error) {
					return provisioning.ServerSystemSecurity{}, tc.clientGetSecurityConfigErr
				},
			}

			tokenSvc := provisioningToken.New(repo, updateSvc, channelSvc, flasherAdapter, client)

			image, err := tokenSvc.GetSeekableTokenImageFromTokenSeed(context.Background(), tokenUUID, "config", tc.imageTypeArg, tc.architectureArg, tc.channelArg)

			tc.assertErr(t, err)

			if err != nil {
				require.Nil(t, image)

				return
			}

			require.NotNil(t, image)

			defer func() { _ = image.Content.Close() }()

			require.Equal(t, int64(1024), image.Size)
			require.Equal(t, modTime, image.ModTime)
			require.Equal(t, "pre-seed-config.iso", image.Filename)

			require.Equal(t, provisioning.SeedImageCacheID(tokenUUID, "config", "rev-1", tc.imageTypeArg, tc.architectureArg, tc.channelArg), gotCacheID, "The cache ID contains the image revision of the token seed.")
			require.Equal(t, uint64(7), gotGeneration)
			require.Contains(t, gotFingerprint, updateUUID.String())
			require.Contains(t, gotFingerprint, isoGzFilename)
		})
	}
}

type closeTrackingReadSeeker struct {
	io.ReadSeeker

	closed *bool
}

func (c closeTrackingReadSeeker) Close() error {
	*c.closed = true
	return nil
}

// Not parallel, since it registers the transactor of all transactions.
func TestTokenService_imageRevisionRetry(t *testing.T) {
	tests := []struct {
		name string
		run  func(ctx context.Context, tokenSvc provisioning.TokenService) error

		wantImageRevisions []string
	}{
		{
			name: "UpdateTokenSeed",
			run: func(ctx context.Context, tokenSvc provisioning.TokenService) error {
				return tokenSvc.UpdateTokenSeed(ctx, provisioning.TokenSeed{Token: uuidA, Name: "one", Public: false}, true)
			},

			wantImageRevisions: []string{uuidB.String(), uuidB.String()},
		},
		{
			name: "RenameTokenSeed",
			run: func(ctx context.Context, tokenSvc provisioning.TokenService) error {
				return tokenSvc.RenameTokenSeed(ctx, uuidA, "one", "two", true)
			},

			wantImageRevisions: []string{uuidB.String(), uuidB.String()},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			retrytx.Register(t)

			randomUUIDs := []queue.Item[uuid.UUID]{
				{Value: uuidB},
				{Value: uuidA},
			}

			var imageRevisions []string

			writeErrs := []queue.Item[struct{}]{
				{Err: errors.New("database is locked")},
				{},
			}

			repo := &mock.TokenRepoMock{
				GetTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) (*provisioning.TokenSeed, error) {
					return &provisioning.TokenSeed{Token: uuidA, Name: "one", Public: true, ImageRevision: "rev-current"}, nil
				},
				UpdateTokenSeedFunc: func(ctx context.Context, tokenSeed provisioning.TokenSeed) error {
					imageRevisions = append(imageRevisions, tokenSeed.ImageRevision)

					return queue.PopErr(t, &writeErrs)
				},
				RenameTokenSeedFunc: func(ctx context.Context, id uuid.UUID, oldName string, newName string, imageRevision string) error {
					imageRevisions = append(imageRevisions, imageRevision)

					return queue.PopErr(t, &writeErrs)
				},
			}

			flasher := &adapterMock.FlasherPortMock{
				RemoveSeededImageRecordsFunc: func(ctx context.Context, cachePrefix string) error {
					return nil
				},
				RemoveSeededImagesFunc: func(ctx context.Context, cachePrefix string) error {
					return nil
				},
			}

			tokenSvc := provisioningToken.New(repo, nil, nil, flasher, nil, provisioningToken.WithRandomUUID(func() (uuid.UUID, error) {
				return queue.Pop(t, &randomUUIDs)
			}))

			// Run test
			err := tc.run(t.Context(), tokenSvc)

			// Assert
			require.NoError(t, err)
			require.Equal(t, tc.wantImageRevisions, imageRevisions, "every attempt of the transaction writes the same image revision")
		})
	}
}

func TestTokenService_PrepareTokenSeedImage(t *testing.T) {
	t.Parallel()

	const isoGzFilename = "IncusOS_1.iso.gz"

	tokenUUID := uuidgen.FromPattern(t, "1")
	updateUUID := uuidgen.FromPattern(t, "3")

	type preparedCall struct {
		cacheID     string
		generation  uint64
		fingerprint string
		id          uuid.UUID
		seedConfig  provisioning.TokenImageSeedConfigs
		public      bool
	}

	type openedFile struct {
		updateUUID uuid.UUID
		filename   string
	}

	seeds := provisioning.TokenImageSeedConfigs{
		Applications: api.SeedApplications{Version: "1", Applications: []api.SeedApplication{{Name: "migration-manager"}}},
		Install:      api.SeedInstall{Version: "1", ForceInstall: true},
	}

	resolvedSeeds := seeds
	resolvedSeeds.Incus.Version = "1"
	resolvedSeeds.Security.Version = "1"
	resolvedSeeds.Update.Version = "1"
	resolvedSeeds.Update.Channel = "stable"
	resolvedSeeds.Update.CheckFrequency = "never"

	successCall := preparedCall{
		cacheID:     provisioning.SeedImageCacheID(tokenUUID, "config", "rev-1", api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, "stable"),
		generation:  7,
		fingerprint: updateUUID.String() + "\x00" + isoGzFilename,
		id:          tokenUUID,
		seedConfig:  resolvedSeeds,
		public:      true,
	}

	tokenChannelCall := successCall
	tokenChannelCall.cacheID = provisioning.SeedImageCacheID(tokenUUID, "config", "rev-1", api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, "")
	tokenChannelCall.seedConfig.Update.Channel = "token-channel"

	successFile := openedFile{
		updateUUID: updateUUID,
		filename:   isoGzFilename,
	}

	tests := []struct {
		name         string
		imageTypeArg api.ImageType
		channelArg   string

		repoGetTokenSeedByNamePublic        bool
		repoGetTokenSeedByNameErr           error
		updateSvcGetAllWithFilterErr        error
		updateSvcGetUpdateFileByFilenameErr error
		flasherFingerprintID                string
		flasherErr                          error

		assertErr         require.ErrorAssertionFunc
		wantFingerprintID string
		wantPreparedCalls []preparedCall
		wantOpenedFiles   []openedFile
	}{
		{
			name:                         "success",
			imageTypeArg:                 api.ImageTypeISO,
			channelArg:                   "stable",
			repoGetTokenSeedByNamePublic: true,
			flasherFingerprintID:         "abcdef012345",

			assertErr:         require.NoError,
			wantFingerprintID: "abcdef012345",
			wantPreparedCalls: []preparedCall{successCall},
			wantOpenedFiles:   []openedFile{successFile},
		},
		{
			name:                         "error - invalid image type",
			imageTypeArg:                 api.ImageType("exe"),
			channelArg:                   "stable",
			repoGetTokenSeedByNamePublic: true,

			assertErr:         errassert.ValidationError,
			wantFingerprintID: "",
			wantPreparedCalls: []preparedCall{},
			wantOpenedFiles:   []openedFile{},
		},
		{
			name:                         "error - token seed is not public",
			imageTypeArg:                 api.ImageTypeISO,
			channelArg:                   "stable",
			repoGetTokenSeedByNamePublic: false,

			assertErr:         errassert.OperationNotPermittedError,
			wantFingerprintID: "",
			wantPreparedCalls: []preparedCall{},
			wantOpenedFiles:   []openedFile{},
		},
		{
			name:                         "error - repo.GetTokenSeedByName",
			imageTypeArg:                 api.ImageTypeISO,
			channelArg:                   "stable",
			repoGetTokenSeedByNamePublic: true,
			repoGetTokenSeedByNameErr:    boom.Error,

			assertErr:         boom.ErrorIs,
			wantFingerprintID: "",
			wantPreparedCalls: []preparedCall{},
			wantOpenedFiles:   []openedFile{},
		},
		{
			name:                         "error - updateSvc.GetAllWithFilter",
			imageTypeArg:                 api.ImageTypeISO,
			channelArg:                   "stable",
			repoGetTokenSeedByNamePublic: true,
			updateSvcGetAllWithFilterErr: boom.Error,

			assertErr:         boom.ErrorIs,
			wantFingerprintID: "",
			wantPreparedCalls: []preparedCall{},
			wantOpenedFiles:   []openedFile{},
		},
		{
			name:                         "error - repo.GetTokenSeedByName - temporary",
			imageTypeArg:                 api.ImageTypeISO,
			channelArg:                   "stable",
			repoGetTokenSeedByNamePublic: true,
			repoGetTokenSeedByNameErr:    errors.New("no available cowsql leader server found"),

			assertErr:         errassert.RetryableError,
			wantFingerprintID: "",
			wantPreparedCalls: []preparedCall{},
			wantOpenedFiles:   []openedFile{},
		},
		{
			name:                         "error - updateSvc.GetAllWithFilter - temporary",
			imageTypeArg:                 api.ImageTypeISO,
			channelArg:                   "stable",
			repoGetTokenSeedByNamePublic: true,
			updateSvcGetAllWithFilterErr: errors.New("no available cowsql leader server found"),

			assertErr:         errassert.RetryableError,
			wantFingerprintID: "",
			wantPreparedCalls: []preparedCall{},
			wantOpenedFiles:   []openedFile{},
		},
		{
			name:                                "error - updateSvc.GetUpdateFileByFilename",
			imageTypeArg:                        api.ImageTypeISO,
			channelArg:                          "stable",
			repoGetTokenSeedByNamePublic:        true,
			updateSvcGetUpdateFileByFilenameErr: boom.Error,

			assertErr:         boom.ErrorIs,
			wantFingerprintID: "",
			wantPreparedCalls: []preparedCall{successCall},
			wantOpenedFiles:   []openedFile{successFile},
		},
		{
			name:                         "success - channel of the token",
			imageTypeArg:                 api.ImageTypeISO,
			channelArg:                   "",
			repoGetTokenSeedByNamePublic: true,
			flasherFingerprintID:         "fingerprint-1",

			assertErr:         require.NoError,
			wantFingerprintID: "fingerprint-1",
			wantPreparedCalls: []preparedCall{tokenChannelCall},
			wantOpenedFiles:   []openedFile{successFile},
		},
		{
			name:                         "error - flasher.PrepareSeededImage",
			imageTypeArg:                 api.ImageTypeISO,
			channelArg:                   "stable",
			repoGetTokenSeedByNamePublic: true,
			flasherErr:                   boom.Error,

			assertErr:         boom.ErrorIs,
			wantFingerprintID: "",
			wantPreparedCalls: []preparedCall{successCall},
			wantOpenedFiles:   []openedFile{successFile},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			generationCtx, cancel := context.WithCancel(context.Background())
			defer cancel()

			repo := &mock.TokenRepoMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Token, error) {
					require.Equal(t, tokenUUID, id)
					return &provisioning.Token{Channel: "token-channel"}, nil
				},
				GetTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) (*provisioning.TokenSeed, error) {
					return &provisioning.TokenSeed{Name: name, Seeds: seeds, Public: tc.repoGetTokenSeedByNamePublic, ImageRevision: "rev-1"}, tc.repoGetTokenSeedByNameErr
				},
			}

			openedFiles := []openedFile{}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					return provisioning.Updates{{UUID: updateUUID}}, tc.updateSvcGetAllWithFilterErr
				},
				GetUpdateAllFilesFunc: func(ctx context.Context, id uuid.UUID) (provisioning.UpdateFiles, error) {
					return provisioning.UpdateFiles{
						{
							Filename:     isoGzFilename,
							Type:         images.UpdateFileTypeImageISO,
							Architecture: images.UpdateFileArchitecture64BitX86,
						},
					}, nil
				},
				GetUpdateFileByFilenameFunc: func(ctx context.Context, id uuid.UUID, filename string) (io.ReadCloser, int, error) {
					require.Equal(t, generationCtx, ctx, "expect the update file to be opened with the context of the generation")

					openedFiles = append(openedFiles, openedFile{updateUUID: id, filename: filename})

					return io.NopCloser(strings.NewReader("image")), 5, tc.updateSvcGetUpdateFileByFilenameErr
				},
			}

			channelSvc := &svcMock.ChannelServiceMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Channel, error) {
					return &provisioning.Channel{Name: name}, nil
				},
			}

			preparedCalls := []preparedCall{}

			flasherAdapter := &adapterMock.FlasherPortMock{
				SeedImageCacheGenerationFunc: func(ctx context.Context, cachePrefix string) uint64 {
					require.Empty(t, repo.GetTokenSeedByNameCalls(), "The generation is read before the token seed.")

					return 7
				},
				PrepareSeededImageFunc: func(ctx context.Context, cacheID string, generation uint64, fingerprint string, id uuid.UUID, seedConfig provisioning.TokenImageSeedConfigs, public bool, source provisioning.SeedImageSource) (string, error) {
					require.Empty(t, updateSvc.GetUpdateFileByFilenameCalls(), "expect only the flasher to open the update file")

					preparedCalls = append(preparedCalls, preparedCall{
						cacheID:     cacheID,
						generation:  generation,
						fingerprint: fingerprint,
						id:          id,
						seedConfig:  seedConfig,
						public:      public,
					})

					rc, err := source(generationCtx)
					if err != nil {
						return "", err
					}

					return tc.flasherFingerprintID, errors.Join(tc.flasherErr, rc.Close())
				},
			}

			client := &adapterMock.TokenClientPortMock{
				GetSecurityConfigFunc: func(ctx context.Context, server provisioning.Server) (provisioning.ServerSystemSecurity, error) {
					return provisioning.ServerSystemSecurity{}, nil
				},
			}

			tokenSvc := provisioningToken.New(repo, updateSvc, channelSvc, flasherAdapter, client)

			// Run test
			fingerprintID, err := tokenSvc.PrepareTokenSeedImage(t.Context(), tokenUUID, "config", tc.imageTypeArg, images.UpdateFileArchitecture64BitX86, tc.channelArg)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantFingerprintID, fingerprintID, "expect the ID returned by the flasher")
			require.Equal(t, tc.wantPreparedCalls, preparedCalls, "expect the flasher to prepare the image of the token seed")
			require.Equal(t, tc.wantOpenedFiles, openedFiles, "expect the image to be generated from the file of the update")
		})
	}
}

func TestTokenService_GetPreparedTokenSeedImage(t *testing.T) {
	t.Parallel()

	const (
		isoGzFilename = "IncusOS_1.iso.gz"
		fingerprintID = "abcdef012345"
		imageRevision = "rev-1"
	)

	tokenUUID := uuidgen.FromPattern(t, "1")
	updateUUID := uuidgen.FromPattern(t, "3")

	notFound := domain.NewErrorf(domain.ErrNotFound, "", "No seed image is available")
	unavailable := domain.NewErrorf(domain.ErrUnavailable, "", "The generation has been interrupted")

	temporary := errors.New("no available cowsql leader server found")

	boomNotNotFound := func(tt require.TestingT, err error, a ...any) {
		boom.ErrorIs(tt, err, a...)
		require.NotErrorIs(tt, err, domain.ErrNotFound, a...)
	}

	retryableNotNotFound := func(tt require.TestingT, err error, a ...any) {
		errassert.RetryableError(tt, err, a...)
		require.NotErrorIs(tt, err, domain.ErrNotFound, a...)
	}

	sameNotFound := func(tt require.TestingT, err error, a ...any) {
		errassert.NotFoundError(tt, err, a...)
		require.Equal(tt, `No seed image "`+fingerprintID+`" is available`, domain.UserMessage(err), a...)
	}

	type regeneratedCall struct {
		cacheID     string
		generation  uint64
		fingerprint string
		id          uuid.UUID
		public      bool
	}

	type openedFile struct {
		updateUUID uuid.UUID
		filename   string
	}

	successCall := regeneratedCall{
		cacheID:     provisioning.SeedImageCacheID(tokenUUID, "config", imageRevision, api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, "stable"),
		generation:  7,
		fingerprint: updateUUID.String() + "\x00" + isoGzFilename,
		id:          tokenUUID,
		public:      true,
	}

	tokenChannelCall := successCall
	tokenChannelCall.cacheID = provisioning.SeedImageCacheID(tokenUUID, "config", imageRevision, api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, "")

	successFile := openedFile{
		updateUUID: updateUUID,
		filename:   isoGzFilename,
	}

	tests := []struct {
		name string

		channel                    string
		public                     bool
		imageRevision              string
		getTokenSeedErr            error
		openErr                    error
		getAllWithFilterErr        error
		currentID                  string
		currentIDErr               error
		getUpdateFileByFilenameErr error
		regenerateErr              error

		assertErr       require.ErrorAssertionFunc
		wantChannel     string
		wantRegenerated []regeneratedCall
		wantOpenedFiles []openedFile
	}{
		{
			name: "success - stored image",

			channel:                    "stable",
			public:                     true,
			imageRevision:              imageRevision,
			getTokenSeedErr:            nil,
			openErr:                    nil,
			getAllWithFilterErr:        nil,
			currentID:                  fingerprintID,
			currentIDErr:               nil,
			getUpdateFileByFilenameErr: nil,
			regenerateErr:              nil,

			assertErr:       require.NoError,
			wantChannel:     "stable",
			wantRegenerated: []regeneratedCall{},
			wantOpenedFiles: []openedFile{},
		},
		{
			name: "success - lost image is generated again",

			channel:                    "stable",
			public:                     true,
			imageRevision:              imageRevision,
			getTokenSeedErr:            nil,
			openErr:                    notFound,
			getAllWithFilterErr:        nil,
			currentID:                  fingerprintID,
			currentIDErr:               nil,
			getUpdateFileByFilenameErr: nil,
			regenerateErr:              nil,

			assertErr:       require.NoError,
			wantChannel:     "stable",
			wantRegenerated: []regeneratedCall{successCall},
			wantOpenedFiles: []openedFile{successFile},
		},
		{
			name: "success - lost image is generated again with the channel of the token",

			channel:                    "",
			public:                     true,
			imageRevision:              imageRevision,
			getTokenSeedErr:            nil,
			openErr:                    notFound,
			getAllWithFilterErr:        nil,
			currentID:                  fingerprintID,
			currentIDErr:               nil,
			getUpdateFileByFilenameErr: nil,
			regenerateErr:              nil,

			assertErr:       require.NoError,
			wantChannel:     "token-channel",
			wantRegenerated: []regeneratedCall{tokenChannelCall},
			wantOpenedFiles: []openedFile{successFile},
		},
		{
			name: "error - unavailable image is not generated again",

			channel:                    "stable",
			public:                     true,
			imageRevision:              imageRevision,
			getTokenSeedErr:            nil,
			openErr:                    unavailable,
			getAllWithFilterErr:        nil,
			currentID:                  fingerprintID,
			currentIDErr:               nil,
			getUpdateFileByFilenameErr: nil,
			regenerateErr:              nil,

			assertErr:       errassert.DomainError(domain.ErrUnavailable, ""),
			wantChannel:     "stable",
			wantRegenerated: []regeneratedCall{},
			wantOpenedFiles: []openedFile{},
		},
		{
			name: "error - unknown ID does not generate an image",

			channel:                    "stable",
			public:                     true,
			imageRevision:              imageRevision,
			getTokenSeedErr:            nil,
			openErr:                    notFound,
			getAllWithFilterErr:        nil,
			currentID:                  "543210fedcba",
			currentIDErr:               nil,
			getUpdateFileByFilenameErr: nil,
			regenerateErr:              nil,

			assertErr:       errassert.NotFoundError,
			wantChannel:     "stable",
			wantRegenerated: []regeneratedCall{},
			wantOpenedFiles: []openedFile{},
		},
		{
			name: "error - lost image of a private token seed is not generated",

			channel:                    "stable",
			public:                     false,
			imageRevision:              imageRevision,
			getTokenSeedErr:            nil,
			openErr:                    notFound,
			getAllWithFilterErr:        nil,
			currentID:                  fingerprintID,
			currentIDErr:               nil,
			getUpdateFileByFilenameErr: nil,
			regenerateErr:              nil,

			assertErr:       sameNotFound,
			wantChannel:     "stable",
			wantRegenerated: []regeneratedCall{},
			wantOpenedFiles: []openedFile{},
		},
		{
			name: "error - token seed changed after the access check",

			channel:                    "stable",
			public:                     true,
			imageRevision:              "rev-2",
			getTokenSeedErr:            nil,
			openErr:                    notFound,
			getAllWithFilterErr:        nil,
			currentID:                  fingerprintID,
			currentIDErr:               nil,
			getUpdateFileByFilenameErr: nil,
			regenerateErr:              nil,

			assertErr:       sameNotFound,
			wantChannel:     "stable",
			wantRegenerated: []regeneratedCall{},
			wantOpenedFiles: []openedFile{},
		},
		{
			name: "error - updateSvc.GetAllWithFilter",

			channel:                    "stable",
			public:                     true,
			imageRevision:              imageRevision,
			getTokenSeedErr:            nil,
			openErr:                    notFound,
			getAllWithFilterErr:        boom.Error,
			currentID:                  fingerprintID,
			currentIDErr:               nil,
			getUpdateFileByFilenameErr: nil,
			regenerateErr:              nil,

			assertErr:       boomNotNotFound,
			wantChannel:     "stable",
			wantRegenerated: []regeneratedCall{},
			wantOpenedFiles: []openedFile{},
		},
		{
			name: "error - flasher.SeedImageFingerprintID",

			channel:                    "stable",
			public:                     true,
			imageRevision:              imageRevision,
			getTokenSeedErr:            nil,
			openErr:                    notFound,
			getAllWithFilterErr:        nil,
			currentID:                  "",
			currentIDErr:               boom.Error,
			getUpdateFileByFilenameErr: nil,
			regenerateErr:              nil,

			assertErr:       boomNotNotFound,
			wantChannel:     "stable",
			wantRegenerated: []regeneratedCall{},
			wantOpenedFiles: []openedFile{},
		},
		{
			name: "error - missing token seed",

			channel:                    "stable",
			public:                     true,
			imageRevision:              imageRevision,
			getTokenSeedErr:            domain.ErrNotFound,
			openErr:                    notFound,
			getAllWithFilterErr:        nil,
			currentID:                  fingerprintID,
			currentIDErr:               nil,
			getUpdateFileByFilenameErr: nil,
			regenerateErr:              nil,

			assertErr:       sameNotFound,
			wantChannel:     "stable",
			wantRegenerated: []regeneratedCall{},
			wantOpenedFiles: []openedFile{},
		},
		{
			name: "error - repo.GetTokenSeedByName",

			channel:                    "stable",
			public:                     true,
			imageRevision:              imageRevision,
			getTokenSeedErr:            boom.Error,
			openErr:                    notFound,
			getAllWithFilterErr:        nil,
			currentID:                  fingerprintID,
			currentIDErr:               nil,
			getUpdateFileByFilenameErr: nil,
			regenerateErr:              nil,

			assertErr:       boomNotNotFound,
			wantChannel:     "stable",
			wantRegenerated: []regeneratedCall{},
			wantOpenedFiles: []openedFile{},
		},
		{
			name: "error - repo.GetTokenSeedByName - temporary",

			channel:                    "stable",
			public:                     true,
			imageRevision:              imageRevision,
			getTokenSeedErr:            temporary,
			openErr:                    notFound,
			getAllWithFilterErr:        nil,
			currentID:                  fingerprintID,
			currentIDErr:               nil,
			getUpdateFileByFilenameErr: nil,
			regenerateErr:              nil,

			assertErr:       retryableNotNotFound,
			wantChannel:     "stable",
			wantRegenerated: []regeneratedCall{},
			wantOpenedFiles: []openedFile{},
		},
		{
			name: "error - updateSvc.GetAllWithFilter - temporary",

			channel:                    "stable",
			public:                     true,
			imageRevision:              imageRevision,
			getTokenSeedErr:            nil,
			openErr:                    notFound,
			getAllWithFilterErr:        temporary,
			currentID:                  fingerprintID,
			currentIDErr:               nil,
			getUpdateFileByFilenameErr: nil,
			regenerateErr:              nil,

			assertErr:       retryableNotNotFound,
			wantChannel:     "stable",
			wantRegenerated: []regeneratedCall{},
			wantOpenedFiles: []openedFile{},
		},
		{
			name: "error - flasher.SeedImageFingerprintID - temporary",

			channel:                    "stable",
			public:                     true,
			imageRevision:              imageRevision,
			getTokenSeedErr:            nil,
			openErr:                    notFound,
			getAllWithFilterErr:        nil,
			currentID:                  "",
			currentIDErr:               temporary,
			getUpdateFileByFilenameErr: nil,
			regenerateErr:              nil,

			assertErr:       retryableNotNotFound,
			wantChannel:     "stable",
			wantRegenerated: []regeneratedCall{},
			wantOpenedFiles: []openedFile{},
		},
		{
			name: "error - updateSvc.GetUpdateFileByFilename",

			channel:                    "stable",
			public:                     true,
			imageRevision:              imageRevision,
			getTokenSeedErr:            nil,
			openErr:                    notFound,
			getAllWithFilterErr:        nil,
			currentID:                  fingerprintID,
			currentIDErr:               nil,
			getUpdateFileByFilenameErr: boom.Error,
			regenerateErr:              nil,

			assertErr:       boom.ErrorIs,
			wantChannel:     "stable",
			wantRegenerated: []regeneratedCall{successCall},
			wantOpenedFiles: []openedFile{successFile},
		},
		{
			name: "error - flasher.RegenerateSeededImage",

			channel:                    "stable",
			public:                     true,
			imageRevision:              imageRevision,
			getTokenSeedErr:            nil,
			openErr:                    notFound,
			getAllWithFilterErr:        nil,
			currentID:                  fingerprintID,
			currentIDErr:               nil,
			getUpdateFileByFilenameErr: nil,
			regenerateErr:              boom.Error,

			assertErr:       boom.ErrorIs,
			wantChannel:     "stable",
			wantRegenerated: []regeneratedCall{successCall},
			wantOpenedFiles: []openedFile{successFile},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			generationCtx, cancel := context.WithCancel(context.Background())
			defer cancel()

			repo := &mock.TokenRepoMock{
				GetByUUIDFunc: func(ctx context.Context, id uuid.UUID) (*provisioning.Token, error) {
					require.Equal(t, tokenUUID, id)

					return &provisioning.Token{Channel: "token-channel"}, nil
				},
				GetTokenSeedImageAccessFunc: func(ctx context.Context, id uuid.UUID, name string) (provisioning.TokenSeedImageAccess, error) {
					return provisioning.TokenSeedImageAccess{Public: true, ImageRevision: imageRevision}, nil
				},
				GetTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) (*provisioning.TokenSeed, error) {
					return &provisioning.TokenSeed{Name: name, Public: tc.public, ImageRevision: tc.imageRevision}, tc.getTokenSeedErr
				},
			}

			openedFiles := []openedFile{}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					require.Equal(t, tc.wantChannel, *filter.Channel)

					return provisioning.Updates{{UUID: updateUUID}}, tc.getAllWithFilterErr
				},
				GetUpdateAllFilesFunc: func(ctx context.Context, id uuid.UUID) (provisioning.UpdateFiles, error) {
					return provisioning.UpdateFiles{
						{
							Filename:     isoGzFilename,
							Type:         images.UpdateFileTypeImageISO,
							Architecture: images.UpdateFileArchitecture64BitX86,
						},
					}, nil
				},
				GetUpdateFileByFilenameFunc: func(ctx context.Context, id uuid.UUID, filename string) (io.ReadCloser, int, error) {
					require.Equal(t, generationCtx, ctx, "expect the update file to be opened with the context of the generation")

					openedFiles = append(openedFiles, openedFile{updateUUID: id, filename: filename})

					return io.NopCloser(strings.NewReader("image")), 5, tc.getUpdateFileByFilenameErr
				},
			}

			regenerated := []regeneratedCall{}

			flasherAdapter := &adapterMock.FlasherPortMock{
				OpenSeededImageFunc: func(ctx context.Context, cacheID string, fingerprintID string) (io.ReadSeekCloser, provisioning.SeedImageInfo, error) {
					return nil, provisioning.SeedImageInfo{}, tc.openErr
				},
				SeedImageCacheGenerationFunc: func(ctx context.Context, cachePrefix string) uint64 {
					require.Empty(t, repo.GetTokenSeedByNameCalls(), "expect the generation to be read before the token seed")

					return 7
				},
				SeedImageFingerprintIDFunc: func(ctx context.Context, fingerprint string, id uuid.UUID, seedConfig provisioning.TokenImageSeedConfigs) (string, error) {
					return tc.currentID, tc.currentIDErr
				},
				RegenerateSeededImageFunc: func(ctx context.Context, cacheID string, generation uint64, fingerprint string, id uuid.UUID, seedConfig provisioning.TokenImageSeedConfigs, public bool, source provisioning.SeedImageSource) (io.ReadSeekCloser, provisioning.SeedImageInfo, error) {
					regenerated = append(regenerated, regeneratedCall{
						cacheID:     cacheID,
						generation:  generation,
						fingerprint: fingerprint,
						id:          id,
						public:      public,
					})

					rc, err := source(generationCtx)
					if err != nil {
						return nil, provisioning.SeedImageInfo{}, err
					}

					return nil, provisioning.SeedImageInfo{}, errors.Join(tc.regenerateErr, rc.Close())
				},
			}

			client := &adapterMock.TokenClientPortMock{
				GetSecurityConfigFunc: func(ctx context.Context, server provisioning.Server) (provisioning.ServerSystemSecurity, error) {
					return provisioning.ServerSystemSecurity{}, nil
				},
			}

			channelSvc := &svcMock.ChannelServiceMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Channel, error) {
					return &provisioning.Channel{Name: name}, nil
				},
			}

			tokenSvc := provisioningToken.New(repo, updateSvc, channelSvc, flasherAdapter, client)

			// Run test
			_, err := tokenSvc.GetPreparedTokenSeedImage(t.Context(), tokenUUID, "config", api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, tc.channel, fingerprintID)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantRegenerated, regenerated, "expect only the requested image to be generated again")
			require.Equal(t, tc.wantOpenedFiles, openedFiles, "expect the file of the update to be opened only for the generation")
		})
	}
}

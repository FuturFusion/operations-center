package provisioning

import (
	"context"
	"io"

	"github.com/google/uuid"
	"github.com/lxc/incus-os/incus-osd/api/images"

	"github.com/FuturFusion/operations-center/shared/api"
)

type TokenService interface {
	SetServerService(serverSvc ServerService)

	Create(ctx context.Context, token Token) (Token, error)
	GetAll(ctx context.Context) (Tokens, error)
	GetAllUUIDs(ctx context.Context) (tokenIDs []uuid.UUID, _ error)
	GetByUUID(ctx context.Context, tokenID uuid.UUID) (*Token, error)
	Update(ctx context.Context, token Token) error
	DeleteByUUID(ctx context.Context, tokenID uuid.UUID) error
	Consume(ctx context.Context, tokenID uuid.UUID) (channel string, _ error)
	PreparePreSeededImage(ctx context.Context, tokenID uuid.UUID, imageType api.ImageType, architecture images.UpdateFileArchitecture, seedConfig TokenImageSeedConfigs) (uuid.UUID, error)
	GetPreSeededImage(ctx context.Context, tokenID uuid.UUID, imageUUID uuid.UUID) (_ io.ReadCloser, filename string, _ error)
	GetTokenProviderConfig(ctx context.Context, tokenID uuid.UUID) (*api.TokenProviderConfig, error)
	CreateTokenSeed(ctx context.Context, tokenSeedConfig TokenSeed) (TokenSeed, error)
	GetTokenSeedAll(ctx context.Context, tokenID uuid.UUID) (TokenSeeds, error)
	GetTokenSeedAllNames(ctx context.Context, tokenID uuid.UUID) ([]string, error)
	GetTokenSeedByName(ctx context.Context, tokenID uuid.UUID, name string) (*TokenSeed, error)
	UpdateTokenSeed(ctx context.Context, tokenSeed TokenSeed, force bool) error
	RenameTokenSeed(ctx context.Context, tokenID uuid.UUID, oldName string, newName string, force bool) error
	DeleteTokenSeedByName(ctx context.Context, tokenID uuid.UUID, name string, force bool) error
	GetCompressedTokenImageFromTokenSeed(ctx context.Context, tokenID uuid.UUID, name string, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string) (io.ReadCloser, error)
	GetSeekableTokenImageFromTokenSeed(ctx context.Context, tokenID uuid.UUID, name string, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string) (*TokenImage, error)
	PrepareTokenSeedImage(ctx context.Context, tokenID uuid.UUID, name string, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string) (fingerprintID string, _ error)
	GetPreparedTokenSeedImage(ctx context.Context, tokenID uuid.UUID, name string, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string, fingerprintID string) (*TokenImage, error)
	PreparedTokenSeedImageHolder(ctx context.Context, tokenID uuid.UUID, name string, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string, fingerprintID string) (memberID int64, available bool, _ error)
}

type TokenRepo interface {
	Create(ctx context.Context, token Token) (int64, error)
	GetAll(ctx context.Context) (Tokens, error)
	GetAllUUIDs(ctx context.Context) (tokenIDs []uuid.UUID, _ error)
	GetByUUID(ctx context.Context, tokenID uuid.UUID) (*Token, error)
	Update(ctx context.Context, token Token) error
	DeleteByUUID(ctx context.Context, tokenID uuid.UUID) error
	CreateTokenSeed(ctx context.Context, seedConfig TokenSeed) (int64, error)
	GetTokenSeedAll(ctx context.Context, tokenID uuid.UUID) (TokenSeeds, error)
	GetTokenSeedAllNames(ctx context.Context, tokenID uuid.UUID) ([]string, error)
	GetTokenSeedByName(ctx context.Context, tokenID uuid.UUID, name string) (*TokenSeed, error)
	UpdateTokenSeed(ctx context.Context, tokenSeedConfig TokenSeed) error
	RenameTokenSeed(ctx context.Context, tokenID uuid.UUID, oldName string, newName string, imageRevision string) error
	GetTokenSeedImageAccess(ctx context.Context, tokenID uuid.UUID, name string) (TokenSeedImageAccess, error)
	DeleteTokenSeedByName(ctx context.Context, tokenID uuid.UUID, name string) error
}

type TokenClientPort interface {
	GetSecurityConfig(ctx context.Context, server Server) (ServerSystemSecurity, error)
}

type FlasherPort interface {
	GetProviderConfig(ctx context.Context, tokenID uuid.UUID) (*api.TokenProviderConfig, error)
	GenerateCompressedSeededImage(ctx context.Context, tokenID uuid.UUID, seedConfig TokenImageSeedConfigs, rc io.ReadCloser) (io.ReadCloser, error)
	SeedImageFingerprintID(ctx context.Context, fingerprint string, tokenID uuid.UUID, seedConfig TokenImageSeedConfigs) (string, error)
	SeedImageCacheGeneration(ctx context.Context, cachePrefix string) uint64
	GenerateSeededImage(ctx context.Context, cacheID string, generation uint64, fingerprint string, tokenID uuid.UUID, seedConfig TokenImageSeedConfigs, public bool, source SeedImageSource) (_ io.ReadSeekCloser, _ SeedImageInfo, _ error)
	PrepareSeededImage(ctx context.Context, cacheID string, generation uint64, fingerprint string, tokenID uuid.UUID, seedConfig TokenImageSeedConfigs, public bool, source SeedImageSource) (fingerprintID string, _ error)
	RegenerateSeededImage(ctx context.Context, cacheID string, generation uint64, fingerprint string, tokenID uuid.UUID, seedConfig TokenImageSeedConfigs, public bool, source SeedImageSource) (_ io.ReadSeekCloser, _ SeedImageInfo, _ error)
	OpenSeededImage(ctx context.Context, cacheID string, fingerprintID string) (_ io.ReadSeekCloser, _ SeedImageInfo, _ error)
	SeededImageHolder(ctx context.Context, cacheID string, fingerprintID string) (memberID int64, available bool, _ error)
	RemoveSeededImages(ctx context.Context, cachePrefix string) error
	RemoveSeededImageRecords(ctx context.Context, cachePrefix string) error
}

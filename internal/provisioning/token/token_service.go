package token

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/lxc/incus-os/incus-osd/api/images"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/shared/api"
)

type tokenService struct {
	repo       provisioning.TokenRepo
	serverSvc  provisioning.ServerService
	updateSvc  provisioning.UpdateService
	channelSvc provisioning.ChannelService
	flasher    provisioning.FlasherPort
	client     provisioning.TokenClientPort

	randomUUID func() (uuid.UUID, error)

	deployableApplications []string

	imagesMu sync.Mutex
	images   map[uuid.UUID]imageRecord
}

var _ provisioning.TokenService = &tokenService{}

type Option func(s *tokenService)

// WithDeployableApplications sets the primary applications that the token
// service accepts for images and token seeds. The first one is the default.
func WithDeployableApplications(applications []string) Option {
	return func(s *tokenService) {
		s.deployableApplications = applications
	}
}

func New(repo provisioning.TokenRepo, updateSvc provisioning.UpdateService, channelSvc provisioning.ChannelService, flasher provisioning.FlasherPort, client provisioning.TokenClientPort, opts ...Option) *tokenService {
	tokenSvc := &tokenService{
		repo:       repo,
		updateSvc:  updateSvc,
		channelSvc: channelSvc,
		flasher:    flasher,
		client:     client,
		randomUUID: uuid.NewRandom,
		imagesMu:   sync.Mutex{},
		images:     map[uuid.UUID]imageRecord{},

		deployableApplications: domain.DeployablePrimaryApplications(),
	}

	for _, opt := range opts {
		opt(tokenSvc)
	}

	return tokenSvc
}

func (s *tokenService) SetServerService(serverSvc provisioning.ServerService) {
	s.serverSvc = serverSvc
}

func (s *tokenService) Create(ctx context.Context, newToken provisioning.Token) (provisioning.Token, error) {
	var err error
	newToken.UUID, err = s.randomUUID()
	if err != nil {
		return provisioning.Token{}, fmt.Errorf("Failed to generate UUID for new token: %w", err)
	}

	if newToken.Channel == "" {
		newToken.Channel = config.GetUpdates().ServerDefaultChannel
	}

	err = newToken.Validate()
	if err != nil {
		return provisioning.Token{}, fmt.Errorf("Validation failed for new token: %w", err)
	}

	newToken.ID, err = s.repo.Create(ctx, newToken)
	if err != nil {
		return provisioning.Token{}, fmt.Errorf("Failed to create token: %w", err)
	}

	return newToken, nil
}

func (s *tokenService) GetAll(ctx context.Context) (provisioning.Tokens, error) {
	return s.repo.GetAll(ctx)
}

func (s *tokenService) GetAllUUIDs(ctx context.Context) ([]uuid.UUID, error) {
	return s.repo.GetAllUUIDs(ctx)
}

func (s *tokenService) GetByUUID(ctx context.Context, id uuid.UUID) (*provisioning.Token, error) {
	return s.repo.GetByUUID(ctx, id)
}

func (s *tokenService) Update(ctx context.Context, newToken provisioning.Token) error {
	err := newToken.Validate()
	if err != nil {
		return fmt.Errorf("Validation failed for token update: %w", err)
	}

	return s.repo.Update(ctx, newToken)
}

func (s *tokenService) DeleteByUUID(ctx context.Context, id uuid.UUID) error {
	return transaction.Do(ctx, func(ctx context.Context) error {
		return s.deleteToken(ctx, id)
	})
}

// deleteToken deletes the token together with its token seeds and removes
// the images of the token seeds. It must run in a transaction.
func (s *tokenService) deleteToken(ctx context.Context, id uuid.UUID) error {
	// The token seeds are gone after the token is deleted.
	names, err := s.repo.GetTokenSeedAllNames(ctx, id)
	if err != nil {
		return fmt.Errorf("Failed to get the token seeds of token %q: %w", id.String(), err)
	}

	err = s.repo.DeleteByUUID(ctx, id)
	if err != nil {
		return err
	}

	for _, name := range names {
		err = s.removeSeededImagesAfterCommit(ctx, id, name)
		if err != nil {
			return err
		}
	}

	return nil
}

func (s *tokenService) Consume(ctx context.Context, id uuid.UUID) (channel string, _ error) {
	err := transaction.Do(ctx, func(ctx context.Context) error {
		token, err := s.repo.GetByUUID(ctx, id)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				// The cause is not attached, it is a domain.ErrNotFound itself,
				// which would reclassify the error as not found.
				return domain.NewErrorf(domain.ErrNotAuthorized, "", "The token is not valid").
					WithHintf("Request a new token.")
			}

			return fmt.Errorf("Consume token: %w", err)
		}

		if token.UsesRemaining < 1 {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "The token has no uses remaining").
				WithHintf("Request a new token.").
				WithDetail("token", id.String())
		}

		if time.Now().After(token.ExpireAt) {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "The token expired at %s", token.ExpireAt.Format(time.RFC3339)).
				WithHintf("Request a new token.").
				WithDetail("token", id.String()).
				WithDetail("expire_at", token.ExpireAt.Format(time.RFC3339))
		}

		token.UsesRemaining--

		if token.AutoRemove && token.UsesRemaining == 0 {
			err = s.deleteToken(ctx, id)
		} else {
			err = s.repo.Update(ctx, *token)
		}

		if err != nil {
			return fmt.Errorf("Update token %s: %w", id.String(), err)
		}

		channel = token.Channel

		return nil
	})
	if err != nil {
		return "", err
	}

	return channel, nil
}

type imageRecord struct {
	TokenID      uuid.UUID
	ImageType    api.ImageType
	Architecture images.UpdateFileArchitecture
	Channel      string
	SeedConfig   provisioning.TokenImageSeedConfigs
	CreatedAt    time.Time
}

func (s *tokenService) PreparePreSeededImage(ctx context.Context, id uuid.UUID, imageType api.ImageType, architecture images.UpdateFileArchitecture, seedConfig provisioning.TokenImageSeedConfigs) (uuid.UUID, error) {
	s.imagesMu.Lock()
	defer s.imagesMu.Unlock()

	// Remove image records older than 5 minutes.
	for imageUUID, image := range s.images {
		if time.Since(image.CreatedAt) > 5*time.Minute {
			delete(s.images, imageUUID)
		}
	}

	err := validateSeedImageRequest(imageType, architecture)
	if err != nil {
		return uuid.Nil, err
	}

	err = seedConfig.ValidateApplications(s.deployableApplications)
	if err != nil {
		return uuid.Nil, err
	}

	token, err := s.repo.GetByUUID(ctx, id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("Unable to get token %s: %w", id.String(), err)
	}

	imageUUID := uuid.New()

	s.images[imageUUID] = imageRecord{
		TokenID:      id,
		ImageType:    imageType,
		Architecture: architecture,
		Channel:      token.Channel,
		SeedConfig:   seedConfig,
		CreatedAt:    time.Now(),
	}

	return imageUUID, nil
}

func (s *tokenService) GetPreSeededImage(ctx context.Context, id uuid.UUID, imageUUID uuid.UUID) (_ io.ReadCloser, filename string, _ error) {
	s.imagesMu.Lock()
	// Remove image records older than 5 minutes.
	for imageUUID, image := range s.images {
		if time.Since(image.CreatedAt) > 5*time.Minute {
			delete(s.images, imageUUID)
		}
	}

	image, ok := s.images[imageUUID]
	s.imagesMu.Unlock()
	if !ok {
		return nil, "", domain.NewErrorf(domain.ErrNotFound, "", "Image configuration %q not found", imageUUID.String()).
			WithHintf("The image configuration expires five minutes after it was created, request the image again.").
			WithDetail("image", imageUUID.String())
	}

	if image.TokenID != id {
		return nil, "", domain.NewErrorf(domain.ErrConstraintViolation, "", "Image configuration %q does not belong to token %q", imageUUID.String(), id.String()).
			WithDetail("image", imageUUID.String()).
			WithDetail("token", id.String())
	}

	_, err := s.repo.GetByUUID(ctx, image.TokenID)
	if err != nil {
		return nil, "", fmt.Errorf("Unable to get token %s: %w", image.TokenID.String(), err)
	}

	rc, err := s.getPreSeedImage(ctx, image.TokenID, image.ImageType, image.Architecture, image.Channel, image.SeedConfig)
	if err != nil {
		return nil, "", fmt.Errorf("Failed to get pre seed image stream: %w", err)
	}

	s.imagesMu.Lock()
	delete(s.images, imageUUID)
	s.imagesMu.Unlock()

	return rc, fmt.Sprintf("pre-seed-%s%s", image.TokenID.String(), image.ImageType.FileExt()), nil
}

func (s *tokenService) GetTokenProviderConfig(ctx context.Context, id uuid.UUID) (*api.TokenProviderConfig, error) {
	seedProvider, err := s.flasher.GetProviderConfig(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("Failed to get provider config for token %q: %w", id.String(), err)
	}

	return seedProvider, nil
}

func (s *tokenService) CreateTokenSeed(ctx context.Context, tokenSeed provisioning.TokenSeed) (provisioning.TokenSeed, error) {
	err := tokenSeed.Validate()
	if err != nil {
		return provisioning.TokenSeed{}, fmt.Errorf("Validate token seed: %w", err)
	}

	err = tokenSeed.Seeds.ValidateApplications(s.deployableApplications)
	if err != nil {
		return provisioning.TokenSeed{}, err
	}

	// A token seed with the name of a deleted one must not reach its images.
	tokenSeed.ImageRevision, err = s.newImageRevision()
	if err != nil {
		return provisioning.TokenSeed{}, err
	}

	tokenSeed.ID, err = s.repo.CreateTokenSeed(ctx, tokenSeed)
	if err != nil {
		return provisioning.TokenSeed{}, fmt.Errorf("Failed to create token seed %q for token %q: %w", tokenSeed.Name, tokenSeed.Token, err)
	}

	return tokenSeed, nil
}

func (s *tokenService) GetTokenSeedAll(ctx context.Context, id uuid.UUID) (provisioning.TokenSeeds, error) {
	tokenSeeds, err := s.repo.GetTokenSeedAll(ctx, id)
	if err != nil {
		return nil, err
	}

	return tokenSeeds, nil
}

func (s *tokenService) GetTokenSeedAllNames(ctx context.Context, id uuid.UUID) ([]string, error) {
	return s.repo.GetTokenSeedAllNames(ctx, id)
}

func (s *tokenService) GetTokenSeedByName(ctx context.Context, id uuid.UUID, name string) (*provisioning.TokenSeed, error) {
	tokenSeedConfig, err := s.repo.GetTokenSeedByName(ctx, id, name)
	if err != nil {
		return nil, err
	}

	return tokenSeedConfig, nil
}

func (s *tokenService) UpdateTokenSeed(ctx context.Context, tokenSeed provisioning.TokenSeed, force bool) error {
	err := tokenSeed.Validate()
	if err != nil {
		return fmt.Errorf("Validate token seed: %w", err)
	}

	err = tokenSeed.Seeds.ValidateApplications(s.deployableApplications)
	if err != nil {
		return err
	}

	// Each retry of the transaction uses the same revision.
	revokedImageRevision, err := s.newImageRevision()
	if err != nil {
		return err
	}

	return transaction.Do(ctx, func(ctx context.Context) error {
		currentTokenSeed, err := s.repo.GetTokenSeedByName(ctx, tokenSeed.Token, tokenSeed.Name)
		if err != nil {
			return fmt.Errorf("Failed to get token seed %q for token %q: %w", tokenSeed.Name, tokenSeed.Token.String(), err)
		}

		imageChanged, err := tokenSeedImageChanged(*currentTokenSeed, tokenSeed)
		if err != nil {
			return err
		}

		// A change of the description does not affect the image.
		if imageChanged {
			err = s.checkNoActiveDeployment(ctx, tokenSeed.Token, tokenSeed.Name, force)
			if err != nil {
				return err
			}
		}

		// The images of a public token seed are served without authorization.
		revoked := currentTokenSeed.Public && !tokenSeed.Public

		tokenSeed.ImageRevision = currentTokenSeed.ImageRevision
		if revoked {
			tokenSeed.ImageRevision = revokedImageRevision
		}

		err = s.repo.UpdateTokenSeed(ctx, tokenSeed)
		if err != nil {
			return err
		}

		if revoked {
			return s.removeSeededImagesAfterCommit(ctx, tokenSeed.Token, tokenSeed.Name)
		}

		return nil
	})
}

func (s *tokenService) RenameTokenSeed(ctx context.Context, id uuid.UUID, oldName string, newName string, force bool) error {
	if oldName == "" {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Token seed name cannot be empty")
	}

	if oldName == newName {
		return domain.NewValidationErrf("Old and new token seed name are equal")
	}

	err := provisioning.TokenSeed{Name: newName}.Validate()
	if err != nil {
		return fmt.Errorf("Validate token seed: %w", err)
	}

	// Renamed back, the token seed must not reach its old images.
	imageRevision, err := s.newImageRevision()
	if err != nil {
		return err
	}

	return transaction.Do(ctx, func(ctx context.Context) error {
		// The name is part of the URL of the image.
		err := s.checkNoActiveDeployment(ctx, id, oldName, force)
		if err != nil {
			return err
		}

		err = s.repo.RenameTokenSeed(ctx, id, oldName, newName, imageRevision)
		if err != nil {
			return fmt.Errorf("Failed to rename token seed %q for token %q: %w", oldName, id.String(), err)
		}

		return s.removeSeededImagesAfterCommit(ctx, id, oldName)
	})
}

func (s *tokenService) DeleteTokenSeedByName(ctx context.Context, id uuid.UUID, name string, force bool) error {
	return transaction.Do(ctx, func(ctx context.Context) error {
		err := s.checkNoActiveDeployment(ctx, id, name, force)
		if err != nil {
			return err
		}

		err = s.repo.DeleteTokenSeedByName(ctx, id, name)
		if err != nil {
			return err
		}

		return s.removeSeededImagesAfterCommit(ctx, id, name)
	})
}

// newImageRevision returns a new random image revision for a token seed.
func (s *tokenService) newImageRevision() (string, error) {
	revision, err := s.randomUUID()
	if err != nil {
		return "", fmt.Errorf("Failed to generate image revision: %w", err)
	}

	return revision.String(), nil
}

// removeSeededImagesAfterCommit removes the records of the images of a token
// seed with its change and the cached images as soon as the change is committed.
func (s *tokenService) removeSeededImagesAfterCommit(ctx context.Context, id uuid.UUID, name string) error {
	err := s.flasher.RemoveSeededImageRecords(ctx, provisioning.SeedImageCachePrefix(id, name))
	if err != nil {
		return fmt.Errorf("Failed to remove the records of the images of token seed %q: %w", name, err)
	}

	return transaction.AfterCommit(ctx, func(ctx context.Context) error {
		// The removal must not stop, if the request ends.
		err := s.flasher.RemoveSeededImages(logger.DetachedContext(ctx), provisioning.SeedImageCachePrefix(id, name))
		if err != nil {
			return fmt.Errorf("Failed to remove cached images of token seed %q: %w", name, err)
		}

		return nil
	})
}

// tokenSeedImageChanged reports whether the update changes the image or the
// way the image is served.
func tokenSeedImageChanged(current provisioning.TokenSeed, updated provisioning.TokenSeed) (bool, error) {
	if current.Public != updated.Public {
		return true, nil
	}

	currentSeeds, err := json.Marshal(current.Seeds)
	if err != nil {
		return false, fmt.Errorf("Failed to encode seeds of token seed %q: %w", current.Name, err)
	}

	updatedSeeds, err := json.Marshal(updated.Seeds)
	if err != nil {
		return false, fmt.Errorf("Failed to encode seeds of token seed %q: %w", updated.Name, err)
	}

	return !bytes.Equal(currentSeeds, updatedSeeds), nil
}

// checkNoActiveDeployment returns an error if a server deployment, which is
// not finished, uses the token seed. With force, the check is skipped.
func (s *tokenService) checkNoActiveDeployment(ctx context.Context, id uuid.UUID, name string, force bool) error {
	if force {
		return nil
	}

	serverNames, err := s.serverSvc.GetAllNamesWithActiveDeploymentByTokenSeed(ctx, id, name)
	if err != nil {
		return fmt.Errorf("Failed to get servers with an active deployment for token seed %q: %w", name, err)
	}

	if len(serverNames) > 0 {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Token seed %q is in use by the active deployment of servers: %s", name, strings.Join(serverNames, ", ")).
			WithHintf("Wait for the deployments to finish, cancel them or use the force option.").
			WithDetail("token_seed", name).
			WithDetail("servers", strings.Join(serverNames, ", "))
	}

	return nil
}

// GetCompressedTokenImageFromTokenSeed returns the pre-seeded image for a
// token seed as a forward-only stream, to be handed out as a compressed file.
func (s *tokenService) GetCompressedTokenImageFromTokenSeed(ctx context.Context, id uuid.UUID, name string, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string) (io.ReadCloser, error) {
	err := validateSeedImageRequest(imageType, architecture)
	if err != nil {
		return nil, err
	}

	_, err = s.repo.GetByUUID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("Failed to get token %q: %w", id.String(), err)
	}

	tokenSeed, err := s.repo.GetTokenSeedByName(ctx, id, name)
	if err != nil {
		return nil, fmt.Errorf("Failed to get token seed %q for token %q: %w", name, id.String(), err)
	}

	return s.getPreSeedImage(ctx, id, imageType, architecture, channel, tokenSeed.Seeds)
}

// GetSeekableTokenImageFromTokenSeed returns the pre-seeded image for a token
// seed as a seekable stream, so that arbitrary byte ranges of it can be served.
//
// It resolves and, if need be, generates the current image, so it answers a
// request naming a token seed. A request naming a prepared image is answered by
// GetPreparedTokenSeedImage instead. It checks the access in the database on
// every request. It loads the full token seed only if it must generate the
// image again.
func (s *tokenService) GetSeekableTokenImageFromTokenSeed(ctx context.Context, id uuid.UUID, name string, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string) (*provisioning.TokenImage, error) {
	generation := s.flasher.SeedImageCacheGeneration(ctx, provisioning.SeedImageCachePrefix(id, name))

	tokenSeed, err := s.tokenSeedForImage(ctx, id, name, imageType, architecture)
	if err != nil {
		return nil, err
	}

	content, info, err := s.generateSeedImage(ctx, generation, id, name, *tokenSeed, imageType, architecture, channel)
	if err != nil {
		return nil, err
	}

	return &provisioning.TokenImage{
		Content:       content,
		SeedImageInfo: info,
		Filename:      seedImageFilename(name, imageType),
	}, nil
}

// PrepareTokenSeedImage returns the ID of the image for a public token seed. It
// starts the generation in the background, unless the image is stored or already
// being prepared.
//
// A request with this ID waits for the generation. This allows a BMC to request
// the image before the generation completes.
func (s *tokenService) PrepareTokenSeedImage(ctx context.Context, id uuid.UUID, name string, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string) (string, error) {
	generation := s.flasher.SeedImageCacheGeneration(ctx, provisioning.SeedImageCachePrefix(id, name))

	tokenSeed, err := s.publicTokenSeedForImage(ctx, id, name, imageType, architecture)
	if err != nil {
		return "", domain.RetryableIfTemporary(ctx, err)
	}

	source, err := s.resolveSeedImage(ctx, id, imageType, architecture, channel, tokenSeed.Seeds)
	if err != nil {
		return "", domain.RetryableIfTemporary(ctx, err)
	}

	cacheID := provisioning.SeedImageCacheID(id, name, tokenSeed.ImageRevision, imageType, architecture, channel)

	return s.flasher.PrepareSeededImage(ctx, cacheID, generation, source.fingerprint, id, source.seeds, tokenSeed.Public, s.seedImageSource(source.updateUUID, source.filename))
}

// GetPreparedTokenSeedImage returns the pre-seeded image addressed by
// fingerprintID as a seekable stream.
func (s *tokenService) GetPreparedTokenSeedImage(ctx context.Context, id uuid.UUID, name string, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string, fingerprintID string) (*provisioning.TokenImage, error) {
	err := validateSeedImageRequest(imageType, architecture)
	if err != nil {
		return nil, err
	}

	imageRevision, err := s.seedImageAccess(ctx, id, name, fingerprintID)
	if err != nil {
		return nil, err
	}

	cacheID := provisioning.SeedImageCacheID(id, name, imageRevision, imageType, architecture, channel)

	content, info, err := s.flasher.OpenSeededImage(ctx, cacheID, fingerprintID)
	if errors.Is(err, domain.ErrNotFound) {
		content, info, err = s.regeneratePreparedTokenSeedImage(ctx, id, name, imageRevision, imageType, architecture, channel, fingerprintID)
	}

	if err != nil {
		return nil, err
	}

	return &provisioning.TokenImage{
		Content:       content,
		SeedImageInfo: info,
		Filename:      seedImageFilename(name, imageType),
	}, nil
}

// PreparedTokenSeedImageHolder returns the cluster member storing the pre-seeded image addressed by fingerprintID.
// available is false if no member can serve it, in which case it is generated again.
func (s *tokenService) PreparedTokenSeedImageHolder(ctx context.Context, id uuid.UUID, name string, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string, fingerprintID string) (int64, bool, error) {
	err := validateSeedImageRequest(imageType, architecture)
	if err != nil {
		return 0, false, err
	}

	imageRevision, err := s.seedImageAccess(ctx, id, name, fingerprintID)
	if err != nil {
		return 0, false, err
	}

	return s.flasher.SeededImageHolder(ctx, provisioning.SeedImageCacheID(id, name, imageRevision, imageType, architecture, channel), fingerprintID)
}

// seedImageAccess returns the image revision of a token seed, whose images
// may be served without authorization.
//
// A file or a record of an image does not grant access. An old leader can
// still have both after the token seed became private. So every request
// checks the database.
func (s *tokenService) seedImageAccess(ctx context.Context, id uuid.UUID, name string, fingerprintID string) (imageRevision string, _ error) {
	access, err := s.repo.GetTokenSeedImageAccess(ctx, id, name)
	if errors.Is(err, domain.ErrNotFound) {
		// A missing token seed must not be told apart from an unknown image.
		return "", errSeedImageNotFound(fingerprintID)
	}

	if err != nil {
		return "", fmt.Errorf("Failed to check the access to seed image %q: %w", fingerprintID, err)
	}

	if !access.Public {
		return "", errSeedImageNotFound(fingerprintID)
	}

	return access.ImageRevision, nil
}

func errSeedImageNotFound(fingerprintID string) *domain.Error {
	return domain.NewErrorf(domain.ErrNotFound, "", "No seed image %q is available", fingerprintID).
		WithDetail("fingerprint", fingerprintID)
}

// regeneratePreparedTokenSeedImage generates a prepared image again, which no
// cluster member stores anymore. The generation is deterministic, so the image
// is identical to the lost one, unless the token seed or the update changed.
func (s *tokenService) regeneratePreparedTokenSeedImage(ctx context.Context, id uuid.UUID, name string, imageRevision string, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string, fingerprintID string) (io.ReadSeekCloser, provisioning.SeedImageInfo, error) {
	notFound := errSeedImageNotFound(fingerprintID)

	generation := s.flasher.SeedImageCacheGeneration(ctx, provisioning.SeedImageCachePrefix(id, name))

	tokenSeed, err := s.publicTokenSeedForImage(ctx, id, name, imageType, architecture)

	// The endpoint is public, so a response must not tell a missing token seed
	// and a private one apart.
	if errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrOperationNotPermitted) {
		return nil, provisioning.SeedImageInfo{}, notFound.WithCause(err)
	}

	if err != nil {
		return nil, provisioning.SeedImageInfo{}, domain.RetryableIfTemporary(ctx, err)
	}

	// The token seed changed after the access check.
	if tokenSeed.ImageRevision != imageRevision {
		return nil, provisioning.SeedImageInfo{}, notFound
	}

	source, err := s.resolveSeedImage(ctx, id, imageType, architecture, channel, tokenSeed.Seeds)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, provisioning.SeedImageInfo{}, notFound.WithCause(err)
	}

	if err != nil {
		return nil, provisioning.SeedImageInfo{}, domain.RetryableIfTemporary(ctx, err)
	}

	// Check the ID before the generation, so a request with an unknown ID stays
	// cheap.
	currentID, err := s.flasher.SeedImageFingerprintID(ctx, source.fingerprint, id, source.seeds)
	if err != nil {
		return nil, provisioning.SeedImageInfo{}, domain.RetryableIfTemporary(ctx, err)
	}

	if currentID != fingerprintID {
		return nil, provisioning.SeedImageInfo{}, notFound
	}

	cacheID := provisioning.SeedImageCacheID(id, name, imageRevision, imageType, architecture, channel)

	return s.flasher.RegenerateSeededImage(ctx, cacheID, generation, source.fingerprint, id, source.seeds, tokenSeed.Public, s.seedImageSource(source.updateUUID, source.filename))
}

func validateSeedImageRequest(imageType api.ImageType, architecture images.UpdateFileArchitecture) error {
	if !imageType.IsValid() {
		return domain.NewValidationErrf("Invalid image type")
	}

	// The undefined architecture is part of images.UpdateFileArchitectures, but no update contains an image for it.
	_, ok := images.UpdateFileArchitectures[architecture]
	if !ok || architecture == images.UpdateFileArchitectureUndefined {
		return domain.NewValidationErrf("Invalid architecture")
	}

	return nil
}

func seedImageFilename(name string, imageType api.ImageType) string {
	return fmt.Sprintf("pre-seed-%s%s", name, imageType.FileExt())
}

// tokenSeedForImage returns the token seed a pre-seeded image is asked for,
// after checking the image is one which can be built at all.
func (s *tokenService) tokenSeedForImage(ctx context.Context, id uuid.UUID, name string, imageType api.ImageType, architecture images.UpdateFileArchitecture) (*provisioning.TokenSeed, error) {
	err := validateSeedImageRequest(imageType, architecture)
	if err != nil {
		return nil, err
	}

	_, err = s.repo.GetByUUID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("Failed to get token %q: %w", id.String(), err)
	}

	tokenSeed, err := s.repo.GetTokenSeedByName(ctx, id, name)
	if err != nil {
		return nil, fmt.Errorf("Failed to get token seed %q for token %q: %w", name, id.String(), err)
	}

	return tokenSeed, nil
}

// publicTokenSeedForImage returns the token seed only if its pre-seeded image
// may be fetched without authorization.
func (s *tokenService) publicTokenSeedForImage(ctx context.Context, id uuid.UUID, name string, imageType api.ImageType, architecture images.UpdateFileArchitecture) (*provisioning.TokenSeed, error) {
	tokenSeed, err := s.tokenSeedForImage(ctx, id, name, imageType, architecture)
	if err != nil {
		return nil, err
	}

	if !tokenSeed.Public {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Token seed %q is not public, so its pre-seeded image is not served under an address of its own", name).
			WithHintf("Mark the token seed as public to serve its image without authorization.").
			WithDetail("token_seed", name)
	}

	return tokenSeed, nil
}

// seedImageSource is what the pre-seeded image for a token seed is generated
// from.
type seedImageSource struct {
	// fingerprint identifies the inputs of the image.
	fingerprint string

	// updateUUID and filename name the file of the update the image is built from.
	updateUUID uuid.UUID
	filename   string

	// seeds is the seed configuration going into the image.
	seeds provisioning.TokenImageSeedConfigs
}

// resolveSeedImage resolves what the pre-seeded image for a token seed is
// generated from.
func (s *tokenService) resolveSeedImage(ctx context.Context, id uuid.UUID, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string, seeds provisioning.TokenImageSeedConfigs) (seedImageSource, error) {
	updateUUID, filename, seeds, err := s.resolvePreSeedImage(ctx, id, imageType, architecture, channel, seeds)
	if err != nil {
		return seedImageSource{}, err
	}

	return seedImageSource{
		fingerprint: strings.Join([]string{updateUUID.String(), filename}, "\x00"),
		updateUUID:  updateUUID,
		filename:    filename,
		seeds:       seeds,
	}, nil
}

// generateSeedImage resolves and generates the pre-seeded image for a token
// seed, unless it is stored already, and returns it.
//
// An image for a token seed, which is not public, is kept where a request
// naming it cannot reach it.
func (s *tokenService) generateSeedImage(ctx context.Context, generation uint64, id uuid.UUID, name string, tokenSeed provisioning.TokenSeed, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string) (_ io.ReadSeekCloser, _ provisioning.SeedImageInfo, _ error) {
	source, err := s.resolveSeedImage(ctx, id, imageType, architecture, channel, tokenSeed.Seeds)
	if err != nil {
		return nil, provisioning.SeedImageInfo{}, err
	}

	return s.generateSeedImageFromSource(ctx, generation, id, name, tokenSeed, imageType, architecture, channel, source)
}

// generateSeedImageFromSource generates the pre-seeded image for a token seed
// from source, unless it is stored already, and returns it.
func (s *tokenService) generateSeedImageFromSource(ctx context.Context, generation uint64, id uuid.UUID, name string, tokenSeed provisioning.TokenSeed, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string, source seedImageSource) (_ io.ReadSeekCloser, _ provisioning.SeedImageInfo, _ error) {
	cacheID := provisioning.SeedImageCacheID(id, name, tokenSeed.ImageRevision, imageType, architecture, channel)

	return s.flasher.GenerateSeededImage(ctx, cacheID, generation, source.fingerprint, id, source.seeds, tokenSeed.Public, s.seedImageSource(source.updateUUID, source.filename))
}

// seedImageSource returns the file of the update as the source of an image. The
// file might be streamed from another cluster member.
func (s *tokenService) seedImageSource(updateUUID uuid.UUID, filename string) provisioning.SeedImageSource {
	return func(ctx context.Context) (io.ReadCloser, error) {
		filereader, _, err := s.updateSvc.GetUpdateFileByFilename(ctx, updateUUID, filename)
		if err != nil {
			return nil, fmt.Errorf("Failed to get file %q from latest update %q: %w", filename, updateUUID.String(), err)
		}

		return filereader, nil
	}
}

func (s *tokenService) getPreSeedImage(ctx context.Context, id uuid.UUID, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string, seeds provisioning.TokenImageSeedConfigs) (_ io.ReadCloser, err error) {
	updateUUID, filename, seeds, err := s.resolvePreSeedImage(ctx, id, imageType, architecture, channel, seeds)
	if err != nil {
		return nil, err
	}

	filereader, _, err := s.updateSvc.GetUpdateFileByFilename(ctx, updateUUID, filename)
	if err != nil {
		return nil, fmt.Errorf("Failed to get file %q form latest update %q: %w", filename, updateUUID.String(), err)
	}

	rc, err := s.flasher.GenerateCompressedSeededImage(ctx, id, seeds, filereader)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("Failed to generate seeded image: %w", err), filereader.Close())
	}

	return rc, nil
}

func (s *tokenService) resolvePreSeedImage(ctx context.Context, id uuid.UUID, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string, seeds provisioning.TokenImageSeedConfigs) (updateUUID uuid.UUID, filename string, _ provisioning.TokenImageSeedConfigs, err error) {
	seeds.ApplyApplicationsDefault(s.deployableApplications[0])

	// A stored token seed might predate the check of the applications.
	err = seeds.ValidateApplications(s.deployableApplications)
	if err != nil {
		return uuid.Nil, "", seeds, err
	}

	if channel == "" {
		token, err := s.repo.GetByUUID(ctx, id)
		if err != nil {
			return uuid.Nil, "", seeds, fmt.Errorf("Failed to get token %q: %w", id.String(), err)
		}

		channel = token.Channel
	}

	updates, err := s.updateSvc.GetAllWithFilter(ctx, provisioning.UpdateFilter{
		Status:  new(api.UpdateStatusReady),
		Channel: new(channel),
	})
	if err != nil {
		return uuid.Nil, "", seeds, fmt.Errorf("Failed to get updates: %w", err)
	}

	if len(updates) == 0 {
		return uuid.Nil, "", seeds, domain.NewErrorf(domain.ErrNotFound, "", "Channel %q contains no update which is ready", channel).
			WithHintf("Wait for an update of the channel to become ready or assign a ready update to the channel.").
			WithDetail("channel", channel)
	}

	// Update service does return the updates ordered by version in descending order.
	latestUpdate := updates[0]

	updateFiles, err := s.updateSvc.GetUpdateAllFiles(ctx, latestUpdate.UUID)
	if err != nil {
		return uuid.Nil, "", seeds, fmt.Errorf("Failed to get files for update %q: %w", latestUpdate.UUID.String(), err)
	}

	securityConfig, err := s.client.GetSecurityConfig(ctx, provisioning.ServerSelf)
	if err != nil {
		return uuid.Nil, "", seeds, fmt.Errorf("Failed to get operations-center's security config: %w", err)
	}

	for _, file := range updateFiles {
		if file.Type == imageType.UpdateFileType() && file.Architecture == architecture {
			filename = file.Filename
			break
		}
	}

	if filename == "" {
		return uuid.Nil, "", seeds, domain.NewErrorf(domain.ErrNotFound, "", "Update %q provides no image of type %q for architecture %q", latestUpdate.UUID.String(), imageType, architecture).
			WithDetail("update", latestUpdate.UUID.String()).
			WithDetail("image_type", string(imageType)).
			WithDetail("architecture", string(architecture))
	}

	seeds.Incus = api.SeedIncus{
		Version:       "1",
		ApplyDefaults: false,
	}

	seeds.Security.Version = "1"
	seeds.Security.CustomCACerts = securityConfig.Config.CustomCACerts

	err = seeds.ApplyTrustedClientCertificates(config.GetSecurity().TrustedTLSClientCertificates)
	if err != nil {
		return uuid.Nil, "", seeds, err
	}

	_, err = s.channelSvc.GetByName(ctx, channel)
	if err != nil {
		return uuid.Nil, "", seeds, fmt.Errorf("Failed to validate update channel %q: %w", channel, err)
	}

	seeds.Update = api.SeedUpdate{
		Version: "1",
		SystemUpdateConfig: api.SeedUpdateConfig{
			AutoReboot:     false,
			Channel:        channel,
			CheckFrequency: "never",
		},
	}

	return latestUpdate.UUID, filename, seeds, nil
}

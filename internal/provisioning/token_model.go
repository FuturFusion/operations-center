package provisioning

import (
	"context"
	"crypto/sha256"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus-os/incus-osd/api/images"
	incusapi "github.com/lxc/incus/v7/shared/api"

	"github.com/FuturFusion/operations-center/internal/domain"
	securitytls "github.com/FuturFusion/operations-center/internal/security/tls"
	"github.com/FuturFusion/operations-center/shared/api"
)

var ExpireAtInfinity = time.Date(9999, 12, 31, 23, 59, 59, 999999999, time.UTC)

const UsesRemainingInfinity = math.MaxInt

type Token struct {
	ID            int64
	UUID          uuid.UUID `db:"primary=yes" json:"token_uuid"`
	UsesRemaining int
	ExpireAt      time.Time
	Description   string
	Channel       string `db:"join=channels.name"`
	AutoRemove    bool
}

func (t Token) Validate() error {
	if t.UsesRemaining < 0 {
		return domain.NewValidationErrf(`Value for "uses remaining" can not be negative`)
	}

	if t.ExpireAt.Before(time.Now()) {
		return domain.NewValidationErrf(`Value for "expire at" can not be in the past`)
	}

	if t.Channel == "" {
		return domain.NewValidationErrf(`Channel can not be empty`)
	}

	return nil
}

// TokenStatus tells whether a token can still be used.
type TokenStatus string

const (
	TokenStatusValid   TokenStatus = "valid"
	TokenStatusUsedUp  TokenStatus = "used_up"
	TokenStatusExpired TokenStatus = "expired"
)

// TokenStatuses are the known token statuses.
var TokenStatuses = []TokenStatus{TokenStatusValid, TokenStatusUsedUp, TokenStatusExpired}

// Status returns the status of the token at now. A token that is used up and
// expired is expired.
func (t Token) Status(now time.Time) TokenStatus {
	if now.After(t.ExpireAt) {
		return TokenStatusExpired
	}

	if t.UsesRemaining < 1 {
		return TokenStatusUsedUp
	}

	return TokenStatusValid
}

type Tokens []Token

type TokenImageSeedConfigs struct {
	Applications     api.SeedApplications     `json:"applications"`
	Incus            api.SeedIncus            `json:"incus"`
	Install          api.SeedInstall          `json:"install"`
	MigrationManager api.SeedMigrationManager `json:"migration_manager"`
	Network          api.SeedNetwork          `json:"network"`
	OperationsCenter api.SeedOperationsCenter `json:"operations_center"`
	Security         api.SeedSecurity         `json:"security"`
	Update           api.SeedUpdate           `json:"update"`
}

// incusOSUpdateSeed is seed.Update with omitempty on skip_startup_check.
// Older IncusOS versions reject seeds with unknown fields.
// TODO: Remove once incus-osd api.SystemUpdateConfig has omitempty on skip_startup_check.
type incusOSUpdateSeed struct {
	AutoReboot         bool                                       `json:"auto_reboot"                   yaml:"auto_reboot"`
	Channel            string                                     `json:"channel"                       yaml:"channel"`
	CheckFrequency     string                                     `json:"check_frequency"               yaml:"check_frequency"`
	MaintenanceWindows []incusosapi.SystemUpdateMaintenanceWindow `json:"maintenance_windows,omitempty" yaml:"maintenance_windows,omitempty"`
	SkipStartupCheck   bool                                       `json:"skip_startup_check,omitempty"  yaml:"skip_startup_check,omitempty"`
	Version            string                                     `json:"version"                       yaml:"version"`
}

// IncusOSUpdateSeed returns the update seed without skip_startup_check if it
// is false, so older IncusOS versions accept it.
func (t TokenImageSeedConfigs) IncusOSUpdateSeed() incusOSUpdateSeed {
	return incusOSUpdateSeed{
		AutoReboot:         t.Update.AutoReboot,
		Channel:            t.Update.Channel,
		CheckFrequency:     t.Update.CheckFrequency,
		MaintenanceWindows: t.Update.MaintenanceWindows,
		SkipStartupCheck:   t.Update.SkipStartupCheck,
		Version:            t.Update.Version,
	}
}

// ApplyApplicationsDefault fills an empty application list with the given
// default application and an empty version with "1".
func (t *TokenImageSeedConfigs) ApplyApplicationsDefault(defaultApplication string) {
	if len(t.Applications.Applications) == 0 {
		t.Applications.Applications = []api.SeedApplication{
			{
				Name: defaultApplication,
			},
		}
	}

	if t.Applications.Version == "" {
		t.Applications.Version = "1"
	}
}

// ValidateApplications returns an error, if a primary application is not one
// of the deployable applications.
func (t TokenImageSeedConfigs) ValidateApplications(deployable []string) error {
	for _, application := range t.Applications.Applications {
		if !domain.IsPrimaryApplication(application.Name) || slices.Contains(deployable, application.Name) {
			continue
		}

		return domain.NewErrorf(domain.ErrInvalidArgument, "", "Application %q can not be deployed by this Operations Center", application.Name).
			WithHintf("Use one of the applications %s.", strings.Join(deployable, ", ")).
			WithDetail("application", application.Name)
	}

	return nil
}

// ApplyTrustedClientCertificates passes the given X509 PEM encoded client
// certificates trusted by Operations Center on to the deployed system, so
// whoever has access to Operations Center also has access to what Operations
// Center deploys.
//
// The Operations Center and Migration Manager seeds are only populated if the
// user did not provide their own set of trusted client certificates for them.
// The Incus preseed is exclusively managed by Operations Center.
func (t *TokenImageSeedConfigs) ApplyTrustedClientCertificates(certificatesPEM []string) error {
	if len(certificatesPEM) == 0 {
		return nil
	}

	if t.Incus.Preseed == nil {
		t.Incus.Preseed = &incusapi.InitPreseed{}
	}

	if len(t.Incus.Preseed.Certificates) == 0 {
		certificates, err := securitytls.TrustedClientCertificates(certificatesPEM)
		if err != nil {
			return fmt.Errorf("Failed to derive Incus certificates from the trusted client certificates: %w", err)
		}

		t.Incus.Preseed.Certificates = certificates
	}

	if len(t.OperationsCenter.TrustedClientCertificates) == 0 {
		t.OperationsCenter.TrustedClientCertificates = certificatesPEM
	}

	if len(t.MigrationManager.TrustedClientCertificates) == 0 {
		t.MigrationManager.TrustedClientCertificates = certificatesPEM
	}

	return nil
}

// Value implements the sql driver.Valuer interface.
func (t TokenImageSeedConfigs) Value() (driver.Value, error) {
	return json.Marshal(t)
}

// Scan implements the sql.Scanner interface.
func (t *TokenImageSeedConfigs) Scan(value any) error {
	if value == nil {
		return fmt.Errorf("null is not a valid token seeds")
	}

	switch v := value.(type) {
	case string:
		if len(v) == 0 {
			*t = TokenImageSeedConfigs{}
			return nil
		}

		return json.Unmarshal([]byte(v), t)

	case []byte:
		if len(v) == 0 {
			*t = TokenImageSeedConfigs{}
			return nil
		}

		return json.Unmarshal(v, t)

	default:
		return fmt.Errorf("type %T is not supported for token seeds", value)
	}
}

// The name is part of the URL and of the file name of the image.
var tokenSeedNameRegexp = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

type TokenSeed struct {
	ID          int64
	Token       uuid.UUID `db:"primary=yes&join=tokens.uuid"`
	Name        string    `db:"primary=yes"`
	Description string
	Public      bool
	Seeds       TokenImageSeedConfigs
	LastUpdated time.Time `db:"update_timestamp"`

	// ImageRevision is part of the cache ID of the images of the token seed.
	// A new value makes all stored images of the token seed unreachable.
	ImageRevision string
}

func (t TokenSeed) Validate() error {
	if t.Name == "" {
		return domain.NewValidationErrf("Invalid token seed, name can not be empty")
	}

	if !tokenSeedNameRegexp.MatchString(t.Name) {
		return domain.NewValidationErrf("Invalid token seed, name must start with a letter or a digit, must only contain letters, digits, %q, %q and %q and must not be longer than 63 characters", ".", "_", "-")
	}

	return nil
}

type TokenSeeds []TokenSeed

// TokenSeedImageAccess tells whether the images of a token seed may be served
// without authorization, and which image revision they must have.
type TokenSeedImageAccess struct {
	Public        bool
	ImageRevision string
}

// SeedImageInfo describes a generated seed image, as far as serving it and
// following the progress of a reader require.
type SeedImageInfo struct {
	Size    int64
	ModTime time.Time
}

// SeedImageStoredByMemberError reports that another online cluster member stores
// a seed image. Only the recorded copy is served, so the request is forwarded to
// that member.
type SeedImageStoredByMemberError struct {
	MemberID int64
}

func (e SeedImageStoredByMemberError) Error() string {
	return fmt.Sprintf("The seed image is stored by cluster member %d", e.MemberID)
}

// SeedImageSource opens the update file a seed image is generated from. Each
// call returns a new reader from the start of the file. A call can happen after
// the function that received the source returns.
//
// The caller must keep ctx active while it reads and must close the reader.
// Canceling ctx ends remote reads. It might not interrupt a local read.
type SeedImageSource func(ctx context.Context) (io.ReadCloser, error)

type TokenImage struct {
	// Content is the image itself. It is the caller's responsibility to close it.
	SeedImageInfo
	Content  io.ReadSeekCloser
	Filename string
}

const (
	seedImageIDLength = 12

	// SeedImageCachePrefixLength is the length of the part of a cache ID, which
	// is shared by all pre-seeded images of one token seed.
	SeedImageCachePrefixLength = seedImageIDLength

	SeedImageCacheIDLength = 2 * seedImageIDLength
)

// SeedImageCachePrefix returns the prefix of the cache IDs of all pre-seeded
// images of a token seed.
func SeedImageCachePrefix(id uuid.UUID, name string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		id.String(),
		name,
	}, "\x00")))

	return base64.RawURLEncoding.EncodeToString(sum[:])[:seedImageIDLength]
}

// SeedImageCacheID returns the cache ID for a pre-seeded image.
//
// It starts with the SeedImageCachePrefix of the token seed. This allows to
// find all images of a token seed. The rest contains imageRevision, so a new
// revision makes all stored images of the token seed unreachable.
func SeedImageCacheID(id uuid.UUID, name string, imageRevision string, imageType api.ImageType, architecture images.UpdateFileArchitecture, channel string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		imageRevision,
		imageType.String(),
		architecture.String(),
		channel,
	}, "\x00")))

	return SeedImageCachePrefix(id, name) + base64.RawURLEncoding.EncodeToString(sum[:])[:seedImageIDLength]
}

// NewSeedImageDeploymentID returns an ID, that tells one deployment reading a
// generated image apart from every other reader of the very same image. It is
// taken once per deployment, so a re-issued attachment addresses the media by
// the very same URL.
func NewSeedImageDeploymentID() string {
	sum := sha256.Sum256([]byte(uuid.New().String()))

	return base64.RawURLEncoding.EncodeToString(sum[:])[:seedImageIDLength]
}

// SeedImageFingerprintID returns the ID of a pre-seeded image generated from
// the given fingerprint.
//
// Together with the cache ID it addresses one generated image. It is the final
// path segment of the URL a prepared image is served under.
func SeedImageFingerprintID(fingerprint string) string {
	sum := sha256.Sum256([]byte(fingerprint))

	return base64.RawURLEncoding.EncodeToString(sum[:])[:seedImageIDLength]
}

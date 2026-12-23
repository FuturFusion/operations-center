package api

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus-os/incus-osd/api/images"
)

// Token defines a registration token for use during registration.
//
// swagger:model
type Token struct {
	TokenPut `yaml:",inline"`

	// UUID of the token. The UUID is the token.
	// Example: b32d0079-c48b-4957-b1cb-bef54125c861
	UUID uuid.UUID `json:"uuid" yaml:"uuid"`
}

// TokenPut defines the configurable properties of Token.
//
// swagger:model
type TokenPut struct {
	// Number of registrations that the token still allows.
	// Example: 10
	UsesRemaining int `json:"uses_remaining" yaml:"uses_remaining"`

	// The time at which the token expires in RFC3339 format with seconds precision.
	// Example: "2025-02-04T07:25:47Z"
	ExpireAt time.Time `json:"expire_at" yaml:"expire_at"`

	// Description of the provisioning token.
	// Example: "Test Environment"
	Description string `json:"description" yaml:"description"`

	// Update channel for the images of the token. Operations Center also
	// assigns it to the servers that register with the token. If it is empty
	// when the token is created, Operations Center uses the server default
	// channel (`updates.server_default_channel`).
	// Example: "stable"
	Channel string `json:"channel" yaml:"channel"`
}

type ImageType string

const (
	ImageTypeISO ImageType = "iso"
	ImageTypeRaw ImageType = "raw"
)

var imageTypes = map[ImageType]struct {
	fileExt        string
	updateFileType images.UpdateFileType
}{
	ImageTypeISO: {
		fileExt:        ".iso",
		updateFileType: images.UpdateFileTypeImageISO,
	},
	ImageTypeRaw: {
		fileExt:        ".raw",
		updateFileType: images.UpdateFileTypeImageRaw,
	},
}

func (i ImageType) String() string {
	return string(i)
}

func (i ImageType) IsValid() bool {
	_, ok := imageTypes[i]
	return ok
}

// MarshalText implements the encoding.TextMarshaler interface.
func (i ImageType) MarshalText() ([]byte, error) {
	return []byte(i), nil
}

// UnmarshalText implements the encoding.TextUnmarshaler interface.
func (i *ImageType) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		return fmt.Errorf("image type is empty")
	}

	_, ok := imageTypes[ImageType(text)]
	if !ok {
		return fmt.Errorf("%q is not a valid image type", string(text))
	}

	*i = ImageType(text)

	return nil
}

func (i ImageType) FileExt() string {
	return imageTypes[i].fileExt
}

// ImageTypeForFileExt returns the image type a file extension addresses, e.g.
// ".iso". The extension is matched case insensitively.
func ImageTypeForFileExt(fileExt string) (ImageType, bool) {
	for imageType, properties := range imageTypes {
		if strings.EqualFold(properties.fileExt, fileExt) {
			return imageType, true
		}
	}

	return "", false
}

func (i ImageType) UpdateFileType() images.UpdateFileType {
	return imageTypes[i].updateFileType
}

// TokenSeedImagePathSegments returns the path segments addressing the
// pre-seeded image of a token seed, relative to the token seed, e.g.
// "architecture/x86_64/channel/stable/type/iso/file.iso".
//
// The channel is omitted if empty, which lets the server fall back to the
// configured default update channel. The trailing filename segment is not
// inspected by the server, it only exists so the URL ends in a recognized
// media extension, for the sake of BMC firmware that validates the format of
// the virtual media Image URI.
func TokenSeedImagePathSegments(imageType ImageType, architecture images.UpdateFileArchitecture, channel string) []string {
	return tokenSeedImagePathSegments(imageType, architecture, channel, "", "file")
}

// TokenSeedPreparedImagePathSegments returns the path segments addressing one
// prepared pre-seeded image of a token seed, e.g.
// "architecture/x86_64/channel/stable/type/iso/a1B2c3D4e5F6.iso". The image
// might still be generated.
//
// A non empty deploymentID adds a "deployment/<id>" pair, e.g.
// "architecture/x86_64/deployment/f6E5d4C3b2A1/type/iso/a1B2c3D4e5F6.iso". It
// does not address anything, the very same image is served with and without it.
// It only lets the server tell the deployment reading the image apart from every
// other reader of the same bytes.
func TokenSeedPreparedImagePathSegments(imageType ImageType, architecture images.UpdateFileArchitecture, channel string, deploymentID string, fingerprintID string) []string {
	return tokenSeedImagePathSegments(imageType, architecture, channel, deploymentID, fingerprintID)
}

func tokenSeedImagePathSegments(imageType ImageType, architecture images.UpdateFileArchitecture, channel string, deploymentID string, filename string) []string {
	segments := []string{
		"architecture", architecture.String(),
	}

	if channel != "" {
		segments = append(segments, "channel", PathSegmentEscape(channel))
	}

	if deploymentID != "" {
		segments = append(segments, "deployment", url.PathEscape(deploymentID))
	}

	segments = append(
		segments,
		"type", imageType.String(),
		filename+imageType.FileExt(),
	)

	return segments
}

// TokenImagePost defines the configuration to generate a pre-seeded ISO or raw
// image for a given Token.
//
// Operations Center passes the configuration for applications.yaml,
// install.yaml, migration-manager.yaml, network.yaml and operations-center.yaml
// to the image without changes. It only checks that the configuration is valid
// YAML and that it contains only fields of the respective seed. It rejects
// unknown fields.
//
// Operations Center manages the incus.yaml and update.yaml seeds itself. It
// rejects them in the provided configuration.
//
// swagger:model
type TokenImagePost struct {
	// Type of the image to generate.
	// Enum: iso,raw
	// Example: iso
	Type ImageType `json:"type" yaml:"type"`

	// CPU architecture to generate the image for, `x86_64` or `aarch64`. Required.
	// Example: x86_64
	Architecture images.UpdateFileArchitecture `json:"architecture" yaml:"architecture"`

	// Seed configuration for the image.
	Seeds TokenSeedConfigs `json:"seeds" yaml:"seeds"`
}

// TokenProviderConfig defines the provider configuration for a given token.
//
// It is the content of the provider.yaml seed in the images of the token. The
// field `name` is always `operations-center`. The field `config` contains the
// keys `server_url` (the address of Operations Center), `server_token` (the
// UUID of the token) and, if set, `server_certificate` (the certificate of
// Operations Center).
//
// swagger:model
type TokenProviderConfig struct {
	api.SystemProviderConfig `yaml:",inline"`

	// Version of the provider seed format.
	// Example: 1
	Version string `json:"version" yaml:"version"`
}

// TokenSeedManagedSeedHints returns a hint for each seed, which Operations
// Center manages itself and which is therefore rejected in a seed
// configuration. The key is the field name of the seed.
func TokenSeedManagedSeedHints() map[string]string {
	return map[string]string{
		"incus":  "The incus seed is managed by Operations Center. Configure Incus with the application configuration of a cluster. A single server is a cluster with one server.",
		"update": "The update seed is managed by Operations Center. Set the update channel on the token.",
	}
}

// TokenSeedConfigs defines the seeds that Operations Center writes to a
// pre-seeded image. Each field becomes one seed file in the image. The
// incus.yaml and update.yaml seeds are not accepted, because Operations Center
// manages them itself.
type TokenSeedConfigs struct {
	// Applications seed (applications.yaml) of the pre-seeded image.
	Applications SeedApplications `json:"applications" yaml:"applications"`

	// Install seed (install.yaml) of the pre-seeded image.
	Install SeedInstall `json:"install" yaml:"install"`

	// Migration Manager seed (migration-manager.yaml) of the pre-seeded image.
	MigrationManager SeedMigrationManager `json:"migration_manager" yaml:"migration_manager"`

	// Network seed (network.yaml) of the pre-seeded image.
	Network SeedNetwork `json:"network" yaml:"network"`

	// Operations Center seed (operations-center.yaml) of the pre-seeded image.
	OperationsCenter SeedOperationsCenter `json:"operations_center" yaml:"operations_center"`
}

// TokenSeedPost defines a named token seed configuration, for which a
// pre-seeded ISO or raw image can be fetched later.
//
// Operations Center passes the configuration for applications.yaml,
// install.yaml, migration-manager.yaml, network.yaml and operations-center.yaml
// to the image without changes. It only checks that the configuration is valid
// YAML and that it contains only fields of the respective seed. It rejects
// unknown fields.
//
// Operations Center manages the incus.yaml and update.yaml seeds itself. It
// rejects them in the provided configuration.
//
// swagger:model
type TokenSeedPost struct {
	// Name of the token seed.
	// Example: MyConfig
	Name string `json:"name" yaml:"name"`

	TokenSeedPut `yaml:",inline"`
}

// TokenSeedPut defines the updatable part of a named token seed
// configuration, for which a pre-seeded ISO or raw image can be fetched later.
//
// Operations Center passes the configuration for applications.yaml,
// install.yaml, migration-manager.yaml, network.yaml and operations-center.yaml
// to the image without changes. It only checks that the configuration is valid
// YAML and that it contains only fields of the respective seed. It rejects
// unknown fields.
//
// Operations Center manages the incus.yaml and update.yaml seeds itself. It
// rejects them in the provided configuration.
//
// swagger:model
type TokenSeedPut struct {
	// Description of the token seed.
	// Example: Configuration for lab servers.
	Description string `json:"description" yaml:"description"`

	// If true, clients can get the images of this token seed without
	// authentication. If false, authentication is required.
	// Example: true
	Public bool `json:"public" yaml:"public"`

	// Seed configuration for the images of the token seed.
	Seeds TokenSeedConfigs `json:"seeds" yaml:"seeds"`
}

// TokenSeed defines a named token seed configuration, for which a
// pre-seeded ISO or raw image can be fetched later.
//
// Operations Center passes the configuration for applications.yaml,
// install.yaml, migration-manager.yaml, network.yaml and operations-center.yaml
// to the image without changes. It only checks that the configuration is valid
// YAML and that it contains only fields of the respective seed. It rejects
// unknown fields.
//
// Operations Center manages the incus.yaml and update.yaml seeds itself. It
// rejects them in the provided configuration.
//
// swagger:model
type TokenSeed struct {
	TokenSeedPost `yaml:",inline"`

	// UUID of the token.
	// Example: b32d0079-c48b-4957-b1cb-bef54125c861
	Token uuid.UUID `json:"token_uuid" yaml:"token_uuid"`

	// Time of the last update of this information in RFC3339 format.
	// Example: 2024-11-12T16:15:00Z
	LastUpdated time.Time `json:"last_updated" yaml:"last_updated"`
}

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

	// UUID of the token, which serves as the the token.
	// Example: b32d0079-c48b-4957-b1cb-bef54125c861
	UUID uuid.UUID `json:"uuid" yaml:"uuid"`
}

// TokenPut defines the configurable properties of Token.
//
// swagger:model
type TokenPut struct {
	// Value indicating, how many times the token might be used for registration.
	// Example: 10
	UsesRemaining int `json:"uses_remaining" yaml:"uses_remaining"`

	// The time at which the token expires in RFC3339 format with seconds precision.
	// Example: "2025-02-04T07:25:47Z"
	ExpireAt time.Time `json:"expire_at" yaml:"expire_at"`

	// Description of this token.
	// Example: "Test Environment"
	Description string `json:"description" yaml:"description"`

	// Channel, used to seed images as well as which gets assigned to servers
	// using this token during provisioning.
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
// Operations Center just passes through the provided configuration for
// applications.yaml, install.yaml and network.yaml as is without any validation
// of the provided configuration besides of ensuring it to be valid yaml and to
// only contain fields, which are part of the respective seed definition.
// Unknown fields are rejected instead of being silently ignored.
//
// The incus.yaml and update.yaml seeds are managed by Operations Center itself
// and are therefore not accepted as part of the provided configuration.
//
// swagger:model
type TokenImagePost struct {
	// Type contains the type of image to be generated.
	// Possible values for status are: iso, raw
	// Example: iso
	Type ImageType `json:"type" yaml:"type"`

	// Architecture contains the CPU architecture the image should be generated
	// for.
	Architecture images.UpdateFileArchitecture `json:"architecture" yaml:"architecture"`

	// Seeds represents the seed configuration for e.g. applications.yaml,
	// install.yaml and network.yaml.
	Seeds TokenSeedConfigs `json:"seeds" yaml:"seeds"`
}

// TokenProviderConfig defines the provider configuration for a given token.
//
// swagger:model
type TokenProviderConfig struct {
	api.SystemProviderConfig `yaml:",inline"`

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

type TokenSeedConfigs struct {
	// Applications represents the applications configuration (applications.yaml) to be included in the pre-seeded image.
	Applications SeedApplications `json:"applications" yaml:"applications"`

	// Install represents the install configuration (install.yaml) to be included in the pre-seeded image.
	Install SeedInstall `json:"install" yaml:"install"`

	// MigrationManager represents the seed configuration for migration manager (migration-manager.yaml) to be included in the pre-seeded image.
	MigrationManager SeedMigrationManager `json:"migration_manager" yaml:"migration_manager"`

	// Network represents the network configuration (network.yaml) to be included in the pre-seeded image.
	Network SeedNetwork `json:"network" yaml:"network"`

	// OperationsCenter represents the seed configuration for operations center (operations-center.yaml) to be included in the pre-seeded image.
	OperationsCenter SeedOperationsCenter `json:"operations_center" yaml:"operations_center"`
}

// TokenSeedPost defines a named token seed configuration, for which a
// pre-seeded ISO or raw image can be fetched later.
//
// Operations Center just passes through the provided configuration for
// application.yaml, install.yaml and network.yaml as is without any validation
// of the provided configuration besides of ensuring it to be valid yaml and to
// only contain fields, which are part of the respective seed definition.
// Unknown fields are rejected instead of being silently ignored.
//
// The incus.yaml and update.yaml seeds are managed by Operations Center itself
// and are therefore not accepted as part of the provided configuration.
//
// swagger:model
type TokenSeedPost struct {
	// Name contains the name of the token seed configuration.
	// Example: MyConfig
	Name string `json:"name" yaml:"name"`

	TokenSeedPut `yaml:",inline"`
}

// TokenSeedPut defines the updateable part of a named token seed
// configuration, for which a pre-seeded ISO or raw image can be fetched later.
//
// Operations Center just passes through the provided configuration for
// application.yaml, install.yaml and network.yaml as is without any validation
// of the provided configuration besides of ensuring it to be valid yaml and to
// only contain fields, which are part of the respective seed definition.
// Unknown fields are rejected instead of being silently ignored.
//
// The incus.yaml and update.yaml seeds are managed by Operations Center itself
// and are therefore not accepted as part of the provided configuration.
//
// swagger:model
type TokenSeedPut struct {
	// Description contains the description of the token seed configuration.
	// Example: Configuration for lab servers.
	Description string `json:"description" yaml:"description"`

	// Public defines, if images generated based on the given token seed
	// configuration can be retrieved without authentication. If public is set to
	// `true`, no authentication is necessary, otherwise authentication is
	// required.
	// Example: true
	Public bool `json:"public" yaml:"public"`

	// Seeds represents the seed configuration for e.g. application.yaml,
	// install.yaml and network.yaml.
	Seeds TokenSeedConfigs `json:"seeds" yaml:"seeds"`
}

// TokenSeed defines a named token seed configuration, for which a
// pre-seeded ISO or raw image can be fetched later.
//
// Operations Center just passes through the provided configuration for
// application.yaml, install.yaml and network.yaml as is without any validation
// of the provided configuration besides of ensuring it to be valid yaml and to
// only contain fields, which are part of the respective seed definition.
// Unknown fields are rejected instead of being silently ignored.
//
// The incus.yaml and update.yaml seeds are managed by Operations Center itself
// and are therefore not accepted as part of the provided configuration.
//
// swagger:model
type TokenSeed struct {
	TokenSeedPost `yaml:",inline"`

	// UUID of the token.
	// Example: b32d0079-c48b-4957-b1cb-bef54125c861
	Token uuid.UUID `json:"token_uuid" yaml:"token_uuid"`

	// LastUpdated is the time, when this information has been updated for the last time in RFC3339 format.
	// Example: 2024-11-12T16:15:00Z
	LastUpdated time.Time `json:"last_updated" yaml:"last_updated"`
}

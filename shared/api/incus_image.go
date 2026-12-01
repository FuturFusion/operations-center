package api

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/FuturFusion/operations-center/internal/domain"
)

// IncusImagePut represents the fields available for update for an Incus image.
//
// swagger:model
type IncusImagePut struct {
	// Aliases of the Incus image.
	Aliases IncusImageAlias `json:"aliases" yaml:"aliases"`

	// Description of the Incus image.
	Description string `json:"description" yaml:"description"`
}

// IncusImagePost represents the fields available when creating an Incus image version.
//
// swagger:model
type IncusImagePost struct {
	// Operating system of the Incus image.
	// Example: almalinux
	OperatingSystem string `json:"os" yaml:"os"`

	// Release of the operating system of the Incus image.
	// Example: 10
	Release string `json:"release" yaml:"release"`

	// Architecture the Incus image is built for.
	// Example: amd64
	Architecture string `json:"arch" yaml:"arch"`

	// Variant of the Incus image.
	// Example: default
	Variant string `json:"variant" yaml:"variant"`

	// Version of the Incus image.
	// Example: 20260616
	Version string `json:"version" yaml:"version"`
}

var incusImageArchitectures = []string{"amd64", "arm64", "armhf", "loong64", "riscv64"}

// ValidateIncusImageArchitecture checks that Incus images support the
// architecture.
func ValidateIncusImageArchitecture(architecture string) error {
	if !slices.Contains(incusImageArchitectures, architecture) {
		return domain.NewValidationErrf("Invalid incus image, architecture is not supported")
	}

	return nil
}

// ValidateIncusImageVersion checks the version matches the expected version
// format in simplestreams.
// https://github.com/lxc/incus/blob/1d64af1e40ced8716280bd4fcf044dce4ca6d5cf/shared/simplestreams/products.go#L87-L95
func ValidateIncusImageVersion(version string) error {
	const versionLayout = "20060102"

	if len(version) < 8 {
		return domain.NewValidationErrf(`Invalid version, version is required to be a 8 digits long date in the format "yyyymmdd"`)
	}

	_, err := time.Parse(versionLayout, version[0:8])
	if err != nil {
		return domain.NewValidationErrf(`Invalid version, version is required to be a 8 digits long date in the format "yyyymmdd": %v`, err)
	}

	return nil
}

// IncusImage defines an Incus image.
//
// swagger:model
type IncusImage struct {
	// Loosly based on simplestreams.Product from
	// https://github.com/lxc/incus/blob/40dd4f151d52c06b178482aa2518abfb9df3e6fb/shared/simplestreams/products.go#L25-L40

	IncusImagePut `yaml:",inline"`

	// Source is the name of the image source of the Incus image. Manually
	// uploaded images have the source `local`.
	// Example: local
	Source string `json:"source" yaml:"source"`

	// Name of the Incus image in the format `os:release:architecture:variant`
	// in lower case. The name is unique per source.
	// Example: almalinux:10:amd64:cloud
	Name string `json:"name" yaml:"name"`

	// Operating system of the Incus image.
	// Example: almalinux
	OperatingSystem string `json:"os" yaml:"os"`

	// Release of the operating system of the Incus image.
	// Example: 10
	Release string `json:"release" yaml:"release"`

	// Architecture the Incus image is built for.
	// Example: amd64
	Architecture string `json:"arch" yaml:"arch"`

	// Variant of the Incus image.
	// Example: default
	Variant string `json:"variant" yaml:"variant,omitempty"`

	// Versions of the Incus image.
	Versions map[string]IncusImageVersion `json:"versions" yaml:"versions"`

	// Time of the last update of this information in RFC3339 format.
	// Example: 2024-11-12T16:15:00Z
	LastUpdated time.Time `json:"last_updated" yaml:"last_updated"`
}

type IncusImageAlias []string

func (i *IncusImageAlias) UnmarshalJSON(data []byte) error {
	var aliasList []string
	err := json.Unmarshal(data, &aliasList)
	if err == nil {
		*i = NormalizeIncusImageAliases(aliasList)
		return nil
	}

	var aliasCSV string
	err = json.Unmarshal(data, &aliasCSV)
	if err == nil {
		if aliasCSV == "" {
			*i = nil
			return nil
		}

		*i = NormalizeIncusImageAliases([]string{aliasCSV})
		return nil
	}

	return fmt.Errorf("IncusImageAlias: expected string or []string")
}

// NormalizeIncusImageAliases splits the aliases at commas, like Incus does. It
// trims spaces and removes empty aliases.
func NormalizeIncusImageAliases(aliases []string) []string {
	if aliases == nil {
		return nil
	}

	normalized := make([]string, 0, len(aliases))
	for _, entry := range aliases {
		for alias := range strings.SplitSeq(entry, ",") {
			alias = strings.TrimSpace(alias)
			if alias != "" {
				normalized = append(normalized, alias)
			}
		}
	}

	return normalized
}

// IncusImageVersion defines one version of an Incus image.
type IncusImageVersion struct {
	// Files of the Incus image version. The key is the name of the item.
	Items map[string]IncusImageVersionItem `json:"items" yaml:"items"`
}

// IncusImageVersionItem defines one file of an Incus image version.
type IncusImageVersionItem struct {
	// Combined SHA256 hash of the metadata of the Incus image version
	// (`incus.tar.xz`) and the `disk.qcow2` image.
	CombinedSha256DiskKvmImg string `json:"combined_disk-kvm-img_sha256,omitempty" yaml:"combined_disk-kvm-img_sha256"`

	// Combined SHA256 hash of the metadata of the Incus image version
	// (`incus.tar.xz`) and the `root.tar.xz` image.
	CombinedSha256RootXz string `json:"combined_rootxz_sha256,omitempty" yaml:"combined_rootxz_sha256"`

	// Combined SHA256 hash of the metadata of the Incus image version
	// (`incus.tar.xz`) and the `root.squashfs` image.
	CombinedSha256SquashFs string `json:"combined_squashfs_sha256,omitempty" yaml:"combined_squashfs_sha256"`

	// File type, derived from the content of the file. Supported file types
	// are `incus.tar.xz`, `root.tar.xz`, `squashfs` and `disk-kvm.img`.
	FileType string `json:"ftype" yaml:"ftype"`

	// Path, relative to the repositories root folder, where the particular
	// file artifact is stored.
	Path string `json:"path" yaml:"path"`

	// SHA256 hash of the file.
	HashSha256 string `json:"sha256,omitempty" yaml:"sha256"`

	// Size of the file in bytes.
	Size int64 `json:"size" yaml:"size"`
}

type IncusImageVersions map[string]IncusImageVersion

// Value implements the sql driver.Valuer interface.
func (i IncusImageVersions) Value() (driver.Value, error) {
	return json.Marshal(i)
}

// Scan implements the sql.Scanner interface.
func (i *IncusImageVersions) Scan(value any) error {
	if value == nil {
		return fmt.Errorf("null is not a valid incus image versions")
	}

	switch v := value.(type) {
	case string:
		if len(v) == 0 {
			*i = IncusImageVersions{}
			return nil
		}

		return json.Unmarshal([]byte(v), i)

	case []byte:
		if len(v) == 0 {
			*i = IncusImageVersions{}
			return nil
		}

		return json.Unmarshal(v, i)

	default:
		return fmt.Errorf("type %T is not supported for incus image versions", value)
	}
}

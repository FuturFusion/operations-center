package image

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/util/pathutil"
	"github.com/FuturFusion/operations-center/shared/api"
)

type IncusImage struct {
	ID          int64    `json:"-"`
	Source      string   `json:"source" db:"primary=yes&join=incus_image_sources.name"`
	Name        string   `json:"name" db:"primary=yes"`
	Aliases     []string `json:"aliases" db:"marshal=json"`
	Description string   `json:"description"`

	OperatingSystem string `json:"os"`
	Release         string `json:"release"`
	Architecture    string `json:"arch"`
	Variant         string `json:"variant"`

	Versions api.IncusImageVersions `json:"versions"`

	// MemberID is the ID of the file target, the cluster member storing the files of all versions.
	// Only the mover changes it, so an update racing with a move can't point back to the old member.
	MemberID int64 `json:"-" db:"omit=update"`

	LastUpdated time.Time `json:"-" expr:"last_updated" db:"update_timestamp"`
}

func (i IncusImage) Validate() error {
	err := validateIncusImageKey(i.Source, i.Name)
	if err != nil {
		return err
	}

	if i.OperatingSystem == "" {
		return domain.NewValidationErrf("Invalid incus image, operating system can not be empty")
	}

	if i.Release == "" {
		return domain.NewValidationErrf("Invalid incus image, release can not be empty")
	}

	err = api.ValidateIncusImageArchitecture(i.Architecture)
	if err != nil {
		return err
	}

	if i.Variant == "" {
		return domain.NewValidationErrf("Invalid incus image, variant can not be empty")
	}

	err = validateFilePathElements(i.OperatingSystem, i.Release, i.Variant)
	if err != nil {
		return err
	}

	if i.Name != incusImageName(i.OperatingSystem, i.Release, i.Architecture, i.Variant) {
		return domain.NewValidationErrf(`Invalid incus image, name needs to match "os:release:architecture:variant" in lower case`)
	}

	set := make(map[string]bool, len(i.Aliases))
	for _, alias := range i.Aliases {
		// Simplestreams separates the aliases with commas.
		if strings.Contains(alias, ",") {
			return domain.NewValidationErrf(`Invalid aliases, %q contains a comma`, alias)
		}

		if set[alias] {
			return domain.NewValidationErrf(`Invalid aliases, %q is contained multiple times`, alias)
		}

		set[alias] = true
	}

	return nil
}

func validateIncusImageKey(source string, name string) error {
	// ValidateIncusImageSourceName rejects "local", because it is reserved.
	if source != api.IncusImageSourceLocal {
		err := ValidateIncusImageSourceName(source)
		if err != nil {
			return err
		}
	}

	return ValidateIncusImageName(name)
}

func ValidateIncusImageName(name string) error {
	nameParts := strings.Split(name, ":")
	if len(nameParts) != 4 {
		return domain.NewValidationErrf(`Invalid incus image name, expect name in the format "os:release:architecture:variant"`)
	}

	if nameParts[0] == "" {
		return domain.NewValidationErrf("Invalid incus image, operating system can not be empty")
	}

	if nameParts[1] == "" {
		return domain.NewValidationErrf("Invalid incus image, release can not be empty")
	}

	err := api.ValidateIncusImageArchitecture(nameParts[2])
	if err != nil {
		return err
	}

	if nameParts[3] == "" {
		return domain.NewValidationErrf("Invalid incus image, variant can not be empty")
	}

	return nil
}

func fixArchitectureMapping(architecture string) string {
	switch architecture {
	case "x86_64":
		return "amd64"

	case "aarch64":
		return "arm64"

	case "loongarch64":
		return "loong64"

	default:
		return architecture
	}
}

// ValidateIncusImageFilename checks that filename is a single, non-empty file
// name. The name is used to store the file. So it must not contain path
// separators and it must not be "." or "..".
func ValidateIncusImageFilename(filename string) error {
	if !pathutil.IsPathElement(filename) {
		return domain.NewValidationErrf("Invalid incus image, %q is not a valid file name", filename)
	}

	return nil
}

func validateFilePathElements(elements ...string) error {
	for _, element := range elements {
		err := ValidateIncusImageFilename(element)
		if err != nil {
			return err
		}
	}

	return nil
}

// FilePath includes the source, so images of different sources never share files.
func (i IncusImage) FilePath() string {
	return filepath.Join(
		i.Source,
		strings.ToLower(i.OperatingSystem),
		strings.ToLower(i.Release),
		strings.ToLower(i.Architecture),
		strings.ToLower(i.Variant),
	)
}

type IncusImageFilter struct {
	ID              *int
	Name            *string
	OperatingSystem *string
	Release         *string
	Architecture    *string
	Variant         *string
	Source          *string
}

type ExprIncusImageVersionFile struct {
	Name            string `json:"name"              yaml:"name"              expr:"name"`
	OperatingSystem string `json:"operating_system"  yaml:"operating_system"  expr:"operating_system"`
	Release         string `json:"release"           yaml:"release"           expr:"release"`
	Architecture    string `json:"architecture"      yaml:"architecture"      expr:"architecture"`
	Variant         string `json:"variant"           yaml:"variant"           expr:"variant"`
	Version         string `json:"version"           yaml:"version"           expr:"version"`
	Filename        string `json:"filename"          yaml:"filename"          expr:"filename"`
	FileType        string `json:"file_type"         yaml:"file_type"         expr:"file_type"`
	Size            int64  `json:"size"              yaml:"size"              expr:"size"`
}

type IncusImages []IncusImage

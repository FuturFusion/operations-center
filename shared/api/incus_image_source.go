package api

import "time"

// ImageSourcePut represents the fields available for update for an image source.
//
// swagger:model
type ImageSourcePut struct {
	// URL of the image source.
	// Example: https://images.linuxcontainers.org
	URL string `json:"url" yaml:"url"`

	// Filter expression that selects the files to copy from the image source.
	// Operations Center only copies the files for which the filter returns
	// true. The filter is required. To copy all images, use `true`.
	// Example: architecture == "amd64"
	FilterExpression string `json:"filter_expression" yaml:"filter_expression"`
}

// ImageSourcePost represents the fields available for a new image source.
type ImageSourcePost struct {
	ImageSourcePut `yaml:",inline"`

	// Name of the image source.
	// Example: linuxcontainers.org
	Name string `json:"name" yaml:"name"`
}

// The model name is set explicitly, because the type name collides with
// ImageSource from github.com/lxc/incus/v7/shared/api. Without it, go-swagger
// derives both names from the package paths, which makes them change whenever
// an unrelated colliding type is added.

// ImageSource defines an image source like images.linuxcontainers.org.
//
// swagger:model IncusImageSource
type ImageSource struct {
	ImageSourcePost `yaml:",inline"`

	// Time of the last update of this information in RFC3339 format.
	// Example: 2024-11-12T16:15:00Z
	LastUpdated time.Time `json:"last_updated" yaml:"last_updated"`
}

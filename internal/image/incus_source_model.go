package image

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/shared/api"
)

type IncusImageSource struct {
	ID               int64  `json:"-"`
	Name             string `json:"name" db:"primary=yes"`
	URL              string `json:"url"`
	FilterExpression string `json:"filter_expression"`

	LastUpdated time.Time `json:"-" expr:"last_updated" db:"update_timestamp"`
}

func (s IncusImageSource) Validate(ctx context.Context, incusImageSource IncusImageSourcePort) error {
	if s.Name == "" {
		return domain.NewValidationErrf("Invalid source, name can not be empty")
	}

	_, err := url.Parse(s.URL)
	if err != nil {
		return domain.NewValidationErrf("Invalid URL: %v", err)
	}

	if strings.Contains(s.URL, api.Redacted) {
		return domain.NewValidationErrf("Invalid URL, it can not contain %q, which replaces a hidden value", api.Redacted)
	}

	if s.FilterExpression == "" {
		return domain.NewValidationErrf(`Empty filter expression is not permitted`)
	}

	err = incusImageSource.ValidateFilterExpression(ctx, s.FilterExpression)
	if err != nil {
		return domain.NewValidationErrf("Invalid source, failed to validate filter expression: %v", err)
	}

	return nil
}

type IncusImageSourceFilter struct {
	ID   *int
	Name *string
}

type IncusImageSources []IncusImageSource

// WithoutSecrets returns a copy with the credentials in the URL replaced.
func (s IncusImageSource) WithoutSecrets() any {
	return s.withoutSecrets()
}

func (s IncusImageSource) withoutSecrets() IncusImageSource {
	s.URL = api.ImageSourcePut{URL: s.URL}.Redacted().URL

	return s
}

// WithoutSecrets returns a copy with the credentials in the URL of each source replaced.
func (s IncusImageSources) WithoutSecrets() any {
	result := make(IncusImageSources, 0, len(s))
	for _, source := range s {
		result = append(result, source.withoutSecrets())
	}

	return result
}

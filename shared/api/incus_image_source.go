package api

import (
	"net/url"
	"strings"
	"time"
)

// ImageSourcePut represents the fields available for update for an image source.
//
// swagger:model
type ImageSourcePut struct {
	// URL of the image source.
	// For a caller that can not change servers, the response contains
	// `[REDACTED]` instead of the user name, the password, the query values and
	// the fragment of the URL.
	// Example: https://images.linuxcontainers.org
	URL string `json:"url" yaml:"url"`

	// FilterExression applied when fetching images from the image source.
	// Only images matching the filter expression are fetched.
	// Example: Architecture == "amd64"
	FilterExpression string `json:"filter_expression" yaml:"filter_expression"`
}

// Redacted returns a copy of s with the user info, the query values and the
// fragment of the URL replaced by [Redacted].
func (s ImageSourcePut) Redacted() ImageSourcePut {
	s.URL = redactURL(s.URL)

	return s
}

// redactURL replaces the user info, the query values and the fragment of rawURL
// by [Redacted]. A query key without a value is replaced as a whole. The result
// is meant to be shown, not to be fetched.
func redactURL(rawURL string) string {
	u, err := url.Parse(rawURL)

	// The parts of an opaque URL or of a URL without host are not reliable, so
	// it is hidden as a whole.
	if err != nil || u.Opaque != "" || u.Host == "" {
		return redactString(rawURL)
	}

	if u.User == nil && u.RawQuery == "" && u.Fragment == "" {
		return rawURL
	}

	var result strings.Builder

	result.WriteString(u.Scheme + "://")

	// A token can be given as user name as well.
	if u.User != nil {
		result.WriteString(Redacted + "@")
	}

	result.WriteString(u.Host + u.EscapedPath())

	if u.RawQuery != "" {
		result.WriteString("?" + redactQuery(u.RawQuery))
	}

	if u.Fragment != "" {
		result.WriteString("#" + Redacted)
	}

	return result.String()
}

func redactQuery(rawQuery string) string {
	pairs := strings.Split(rawQuery, "&")
	for i, pair := range pairs {
		key, _, hasValue := strings.Cut(pair, "=")
		if hasValue {
			pairs[i] = key + "=" + Redacted
			continue
		}

		pairs[i] = redactString(pair)
	}

	return strings.Join(pairs, "&")
}

type ImageSourcePost struct {
	ImageSourcePut `yaml:",inline"`

	// Name of the image source.
	// Example: linuxcontainers.org
	Name string `json:"name" yaml:"name"`
}

// ImageSource defines an image source like images.linuxcontainers.org.
//
// The model name is set explicitly, because the type name collides with
// ImageSource from github.com/lxc/incus/v7/shared/api. Without it, go-swagger
// derives both names from the package paths, which makes them change whenever
// an unrelated colliding type is added.
//
// swagger:model IncusImageSource
type ImageSource struct {
	ImageSourcePost `yaml:",inline"`

	// LastUpdated is the time, when this information has been updated for the last time in RFC3339 format.
	// Example: 2024-11-12T16:15:00Z
	LastUpdated time.Time `json:"last_updated" yaml:"last_updated"`
}

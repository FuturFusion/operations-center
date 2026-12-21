package api

import (
	"net/url"
	"strings"
)

// PathSegmentEscape escapes s to be used as a single segment of a URL path.
// Unlike url.PathEscape, it also escapes "." and "..", which path cleaning
// removes otherwise.
func PathSegmentEscape(s string) string {
	if s == "." || s == ".." {
		return strings.Repeat("%2E", len(s))
	}

	return url.PathEscape(s)
}

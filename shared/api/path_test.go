package api_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/shared/api"
)

func TestPathSegmentEscape(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		segment string

		want string
	}{
		{name: "plain", segment: "stable", want: "stable"},
		{name: "empty", segment: "", want: ""},
		{name: "dot", segment: ".", want: "%2E"},
		{name: "dot dot", segment: "..", want: "%2E%2E"},
		{name: "three dots", segment: "...", want: "..."},
		{name: "dots around name", segment: ".a.", want: ".a."},
		{name: "special characters", segment: "a/b ?#%", want: "a%2Fb%20%3F%23%25"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := api.PathSegmentEscape(tc.segment)

			require.Equal(t, tc.want, got, "escaped segment of %q", tc.segment)
		})
	}
}

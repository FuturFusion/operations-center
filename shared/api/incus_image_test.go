package api_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestValidateIncusImageArchitecture(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		architecture string

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:         "success - amd64",
			architecture: "amd64",

			assertErr: require.NoError,
		},
		{
			name:         "success - arm64",
			architecture: "arm64",

			assertErr: require.NoError,
		},
		{
			name:         "success - armhf",
			architecture: "armhf",

			assertErr: require.NoError,
		},
		{
			name:         "success - loong64",
			architecture: "loong64",

			assertErr: require.NoError,
		},
		{
			name:         "success - riscv64",
			architecture: "riscv64",

			assertErr: require.NoError,
		},
		{
			name:         "error - invalid",
			architecture: "invalid",

			assertErr: errassert.ValidationErrorContains("Invalid incus image, architecture is not supported"),
		},
		{
			name:         "error - empty",
			architecture: "",

			assertErr: errassert.ValidationErrorContains("Invalid incus image, architecture is not supported"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := api.ValidateIncusImageArchitecture(tc.architecture)

			tc.assertErr(t, err)
		})
	}
}

func TestValidateIncusImageVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		version string

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:    "success",
			version: "20260617",

			assertErr: require.NoError,
		},
		{
			name:    "success - with suffix",
			version: "20260617_1430",

			assertErr: require.NoError,
		},
		{
			name:    "error - too short",
			version: "0",

			assertErr: errassert.ValidationErrorContains(`Invalid version, version is required to be a 8 digits long date in the format "yyyymmdd"`),
		},
		{
			name:    "error - not a date",
			version: "invalidversion",

			assertErr: errassert.ValidationErrorContains(`Invalid version, version is required to be a 8 digits long date in the format "yyyymmdd"`),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := api.ValidateIncusImageVersion(tc.version)

			tc.assertErr(t, err)
		})
	}
}

func TestImageSourcePut_Redacted(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		url  string

		want string
	}{
		{
			name: "no credentials",
			url:  "https://images.linuxcontainers.org/path%2Fescaped",

			want: "https://images.linuxcontainers.org/path%2Fescaped",
		},
		{
			name: "user name only",
			url:  "https://user@images.example.com/path",

			want: "https://[REDACTED]@images.example.com/path",
		},
		{
			name: "user and password",
			url:  "https://user:secret@images.example.com/path",

			want: "https://[REDACTED]@images.example.com/path",
		},
		{
			name: "password without user",
			url:  "https://:secret@images.example.com",

			want: "https://[REDACTED]@images.example.com",
		},
		{
			name: "query values",
			url:  "https://images.example.com/path?token=secret&a=b",

			want: "https://images.example.com/path?token=[REDACTED]&a=[REDACTED]",
		},
		{
			name: "query key without value",
			url:  "https://images.example.com/path?secret&a=b",

			want: "https://images.example.com/path?[REDACTED]&a=[REDACTED]",
		},
		{
			name: "password, query and fragment",
			url:  "https://user:secret@images.example.com:8443/a%2Fb?token=secret#secret",

			want: "https://[REDACTED]@images.example.com:8443/a%2Fb?token=[REDACTED]#[REDACTED]",
		},
		{
			name: "opaque URL",
			url:  "https:user:secret@images.example.com",

			want: api.Redacted,
		},
		{
			name: "no host",
			url:  "user:secret@images.example.com",

			want: api.Redacted,
		},
		{
			name: "invalid URL",
			url:  ":|\\secret",

			want: api.Redacted,
		},
		{
			name: "empty",
			url:  "",

			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			source := api.ImageSourcePut{
				URL:              tc.url,
				FilterExpression: "true",
			}

			// Run test
			got := source.Redacted()

			// Assert
			require.Equal(t, api.ImageSourcePut{URL: tc.want, FilterExpression: "true"}, got, "Only the user info, the query values and the fragment of the URL are replaced")
		})
	}
}

func TestIncusImageAlias_UnmarshalJSON(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		data string

		assertErr   require.ErrorAssertionFunc
		wantAliases api.IncusImageAlias
	}{
		{
			name: "success - array",
			data: `["one", "two"]`,

			assertErr:   require.NoError,
			wantAliases: api.IncusImageAlias{"one", "two"},
		},
		{
			name: "success - array with commas, spaces and empty aliases",
			data: `["x,debian/13", " two ", "", ","]`,

			assertErr:   require.NoError,
			wantAliases: api.IncusImageAlias{"x", "debian/13", "two"},
		},
		{
			name: "success - string with commas, spaces and empty aliases",
			data: `"one, two,,"`,

			assertErr:   require.NoError,
			wantAliases: api.IncusImageAlias{"one", "two"},
		},
		{
			name: "success - empty array",
			data: `[]`,

			assertErr:   require.NoError,
			wantAliases: api.IncusImageAlias{},
		},
		{
			name: "success - empty string",
			data: `""`,

			assertErr:   require.NoError,
			wantAliases: nil,
		},
		{
			name: "success - null",
			data: `null`,

			assertErr:   require.NoError,
			wantAliases: nil,
		},
		{
			name: "error - number",
			data: `1`,

			assertErr:   require.Error,
			wantAliases: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			var aliases api.IncusImageAlias
			err := json.Unmarshal([]byte(tc.data), &aliases)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantAliases, aliases)
		})
	}
}

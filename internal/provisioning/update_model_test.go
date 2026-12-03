package provisioning_test

import (
	"database/sql/driver"
	"net/url"
	"sort"
	"testing"

	"github.com/lxc/incus-os/incus-osd/api/images"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestUpdate_Validate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		server provisioning.Update

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "valid",
			server: provisioning.Update{
				Severity: images.UpdateSeverityLow,
				Status:   api.UpdateStatusReady,
			},

			assertErr: require.NoError,
		},
		{
			name: "error - severity empty",
			server: provisioning.Update{
				Severity: "", // empty
				Status:   api.UpdateStatusReady,
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name: "error - severity invalid",
			server: provisioning.Update{
				Severity: "invalid", // invalid
				Status:   api.UpdateStatusReady,
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name: "error - status empty",
			server: provisioning.Update{
				Severity: images.UpdateSeverityLow,
				Status:   "", // empty
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name: "error - status invalid",
			server: provisioning.Update{
				Severity: images.UpdateSeverityLow,
				Status:   "invalid", // invalid
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := tc.server.Validate()

			tc.assertErr(t, err)
		})
	}
}

func TestUpdate_Components(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
	}{
		{
			name: "success",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			update := provisioning.Update{
				Files: provisioning.UpdateFiles{
					{
						Component:    images.UpdateFileComponentIncus,
						Architecture: images.UpdateFileArchitecture64BitX86,
					},
					{
						Component:    images.UpdateFileComponentIncus,
						Architecture: images.UpdateFileArchitecture64BitARM,
					},
					{
						Component:    images.UpdateFileComponentOS,
						Architecture: images.UpdateFileArchitecture64BitX86,
					},
					{
						Component:    images.UpdateFileComponentOS,
						Architecture: images.UpdateFileArchitecture64BitARM,
					},
				},
			}

			got := update.Components()

			want := []images.UpdateFileComponent{
				images.UpdateFileComponentOS,
				images.UpdateFileComponentIncus,
			}

			require.ElementsMatch(t, want, got)
		})
	}
}

func TestUpdate_Applications(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
	}{
		{
			name: "success",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			update := provisioning.Update{
				Files: provisioning.UpdateFiles{
					{
						Filename: "x86_64/IncusOS_202605310326.img.gz",
					},
					{
						Filename: "x86_64/incus.raw.gz",
					},
					{
						Filename: "x86_64/incus.manifest.json.gz",
					},
					{
						Filename: "aarch64/incus.raw.gz",
					},
					{
						Filename: "x86_64/incus-lts-7.0.raw.gz",
					},
					{
						Filename: "x86_64/debug.raw.gz",
					},
				},
			}

			got := update.Applications()

			want := []string{
				"IncusOS",
				"incus",
				"incus-lts-7.0",
				"debug",
			}

			require.ElementsMatch(t, want, got)
		})
	}
}

func TestUpdate_Filter(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		filter provisioning.UpdateFilter

		want string
	}{
		{
			name:   "empty filter",
			filter: provisioning.UpdateFilter{},

			want: ``,
		},
		{
			name: "complete filter",
			filter: provisioning.UpdateFilter{
				Channel:         new("update-channel"),
				UpstreamChannel: new("channel"),
				Origin:          new("origin"),
				Status:          new(api.UpdateStatusReady),
			},

			want: `channel=channel&origin=origin&status=ready&update_channel=update-channel`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, tc.want, tc.filter.String())
		})
	}
}

func TestUpdateFilter_StringMatchesAPI(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		filter api.UpdateFilter
	}{
		{
			name:   "empty filter",
			filter: api.UpdateFilter{},
		},
		{
			name:   "upstream channel",
			filter: api.UpdateFilter{UpstreamChannel: new("stable")},
		},
		{
			name:   "channel",
			filter: api.UpdateFilter{Channel: new("testing")},
		},
		{
			name:   "origin",
			filter: api.UpdateFilter{Origin: new("origin")},
		},
		{
			name:   "status",
			filter: api.UpdateFilter{Status: new(api.UpdateStatusReady)},
		},
		{
			name: "complete filter",
			filter: api.UpdateFilter{
				UpstreamChannel: new("stable"),
				Channel:         new("testing"),
				Origin:          new("origin"),
				Status:          new(api.UpdateStatusReady),
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// The conversion fails to compile if the fields of the API filter change.
			// Then add the field to the mapping and to the test cases.
			fields := struct {
				UpstreamChannel *string
				Channel         *string
				Origin          *string
				Status          *api.UpdateStatus
			}(tc.filter)

			filter := provisioning.UpdateFilter{
				UpstreamChannel: fields.UpstreamChannel,
				Channel:         fields.Channel,
				Origin:          fields.Origin,
				Status:          fields.Status,
			}

			got := filter.String()

			require.Equal(t, tc.filter.AppendToURLValues(url.Values{}).Encode(), got, "the service filter uses the same query parameters as the API filter")
		})
	}
}

func TestUpdatesSort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   provisioning.Updates

		want provisioning.Updates
	}{
		{
			name: "pre-sorted",
			in: provisioning.Updates{
				provisioning.Update{
					ID:      3,
					Version: "3",
				},
				provisioning.Update{
					ID:      2,
					Version: "2",
				},
				provisioning.Update{
					ID:      1,
					Version: "1",
				},
			},
			want: provisioning.Updates{
				provisioning.Update{
					ID:      3,
					Version: "3",
				},
				provisioning.Update{
					ID:      2,
					Version: "2",
				},
				provisioning.Update{
					ID:      1,
					Version: "1",
				},
			},
		},
		{
			name: "sort",
			in: provisioning.Updates{
				provisioning.Update{
					ID:      2,
					Version: "2",
				},
				provisioning.Update{
					ID:      1,
					Version: "1",
				},
				provisioning.Update{
					ID:      3,
					Version: "3",
				},
			},
			want: provisioning.Updates{
				provisioning.Update{
					ID:      3,
					Version: "3",
				},
				provisioning.Update{
					ID:      2,
					Version: "2",
				},
				provisioning.Update{
					ID:      1,
					Version: "1",
				},
			},
		},
		{
			name: "sort dns serial",
			in: provisioning.Updates{
				provisioning.Update{
					ID:      2,
					Version: "202503010000",
				},
				provisioning.Update{
					ID:      1,
					Version: "202501010000",
				},
				provisioning.Update{
					ID:      3,
					Version: "202506010000",
				},
			},
			want: provisioning.Updates{
				provisioning.Update{
					ID:      3,
					Version: "202506010000",
				},
				provisioning.Update{
					ID:      2,
					Version: "202503010000",
				},
				provisioning.Update{
					ID:      1,
					Version: "202501010000",
				},
			},
		},
		{
			name: "not numeric version",
			in: provisioning.Updates{
				provisioning.Update{
					ID:      2,
					Version: "not numberic",
				},
				provisioning.Update{
					ID:      1,
					Version: "not numberic",
				},
				provisioning.Update{
					ID:      3,
					Version: "3",
				},
			},
			want: provisioning.Updates{
				provisioning.Update{
					ID:      3,
					Version: "3",
				},
				provisioning.Update{
					ID:      2,
					Version: "not numberic",
				},
				provisioning.Update{
					ID:      1,
					Version: "not numberic",
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sort.Stable(tc.in)

			require.Equal(t, tc.want, tc.in)
		})
	}
}

func TestUpdateFiles_UnmarshalJSON(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		input []byte

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success - empty",

			input: []byte(`[]`),

			assertErr: require.NoError,
		},
		{
			name: "success",

			input: []byte(`[{"filename": "dummy.txt"}]`),

			assertErr: require.NoError,
		},
		{
			name: "error - invalid json",

			input: []byte(`"not an array"`),

			assertErr: require.Error,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			updateFiles := provisioning.UpdateFiles{}

			err := updateFiles.UnmarshalJSON(tc.input)

			tc.assertErr(t, err)
		})
	}
}

func TestUpdateFiles_Value(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		updateFiles provisioning.UpdateFiles

		assertErr require.ErrorAssertionFunc
		wantValue driver.Value
	}{
		{
			name: "success",

			updateFiles: provisioning.UpdateFiles{
				{
					Filename:  "dummy.txt",
					Size:      5,
					Component: images.UpdateFileComponentDebug,
				},
			},

			assertErr: require.NoError,
			wantValue: []byte(`[{"filename":"dummy.txt","size":5,"sha256":"","component":"debug","type":"","architecture":""}]`),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := tc.updateFiles.Value()

			tc.assertErr(t, err)
			require.Equal(t, tc.wantValue, got)
		})
	}
}

func TestUpdateFiles_Scan(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		value any

		assertErr require.ErrorAssertionFunc
		want      provisioning.UpdateFiles
	}{
		{
			name: "success - []byte",

			value: []byte(`[{"filename":"dummy.txt","size":5}]`),

			assertErr: require.NoError,
			want: provisioning.UpdateFiles{
				{
					Filename: "dummy.txt",
					Size:     5,
				},
			},
		},
		{
			name: "success - string",

			value: `[{"filename":"dummy.txt","size":5}]`,

			assertErr: require.NoError,
			want: provisioning.UpdateFiles{
				{
					Filename: "dummy.txt",
					Size:     5,
				},
			},
		},
		{
			name: "error - nil",

			assertErr: require.Error,
			want:      provisioning.UpdateFiles{},
		},
		{
			name: "error - unsupported type",

			value: 1, // not supported for UpdateFiles

			assertErr: require.Error,
			want:      provisioning.UpdateFiles{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			updateFiles := provisioning.UpdateFiles{}

			err := updateFiles.Scan(tc.value)

			tc.assertErr(t, err)
			require.Equal(t, tc.want, updateFiles)
		})
	}
}

func TestUpdateUpstreamChannels_Value(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		updateFiles provisioning.UpdateUpstreamChannels

		assertErr require.ErrorAssertionFunc
		wantValue driver.Value
	}{
		{
			name: "success",

			updateFiles: provisioning.UpdateUpstreamChannels{"stable", "daily"},

			assertErr: require.NoError,
			wantValue: `stable,daily`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := tc.updateFiles.Value()

			tc.assertErr(t, err)
			require.Equal(t, tc.wantValue, got)
		})
	}
}

func TestUpdateUpstreamChannels_Scan(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		value any

		assertErr require.ErrorAssertionFunc
		want      provisioning.UpdateUpstreamChannels
	}{
		{
			name: "success - []byte",

			value: []byte(`stable,daily`),

			assertErr: require.NoError,
			want:      provisioning.UpdateUpstreamChannels{"stable", "daily"},
		},
		{
			name: "success - string",

			value: `stable,daily`,

			assertErr: require.NoError,
			want:      provisioning.UpdateUpstreamChannels{"stable", "daily"},
		},
		{
			name: "error - nil",

			assertErr: require.Error,
			want:      provisioning.UpdateUpstreamChannels{},
		},
		{
			name: "error - unsupported type",

			value: 1, // not supported for UpdateFiles

			assertErr: require.Error,
			want:      provisioning.UpdateUpstreamChannels{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			updateUpstreamChannels := provisioning.UpdateUpstreamChannels{}

			err := updateUpstreamChannels.Scan(tc.value)

			tc.assertErr(t, err)
			require.Equal(t, tc.want, updateUpstreamChannels)
		})
	}
}

func TestUpdate_IsUploaded(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		origin string

		want bool
	}{
		{
			name:   "uploaded",
			origin: "images.linuxcontainers.org (local)",

			want: true,
		},
		{
			name:   "from update source",
			origin: "images.linuxcontainers.org",

			want: false,
		},
		{
			name:   "marker not at the end",
			origin: "images (local) mirror",

			want: false,
		},
		{
			name:   "empty origin",
			origin: "",

			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			update := provisioning.Update{Origin: tc.origin}

			// Run test
			got := update.IsUploaded()

			// Assert
			require.Equal(t, tc.want, got, "unexpected result for origin %q", tc.origin)
		})
	}
}

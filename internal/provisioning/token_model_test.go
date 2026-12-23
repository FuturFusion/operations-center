package provisioning_test

import (
	"database/sql/driver"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus-os/incus-osd/api/images"
	"github.com/lxc/incus-os/incus-osd/api/seed"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestToken_Validate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		token provisioning.Token

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "valid",
			token: provisioning.Token{
				UsesRemaining: 1,
				ExpireAt:      time.Now().Add(1 * time.Minute),
				Channel:       "stable",
			},

			assertErr: require.NoError,
		},
		{
			name: "error - remaining uses",
			token: provisioning.Token{
				UsesRemaining: -1,
				ExpireAt:      time.Now().Add(1 * time.Minute),
				Channel:       "stable",
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name: "error - expire at",
			token: provisioning.Token{
				UsesRemaining: 1,
				ExpireAt:      time.Now().Add(-1 * time.Minute),
				Channel:       "stable",
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
		{
			name: "error - channel",
			token: provisioning.Token{
				UsesRemaining: 1,
				ExpireAt:      time.Now().Add(1 * time.Minute),
				Channel:       "",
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

			err := tc.token.Validate()

			tc.assertErr(t, err)
		})
	}
}

func TestToken_Status(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name  string
		token provisioning.Token

		want provisioning.TokenStatus
	}{
		{
			name:  "valid",
			token: provisioning.Token{UsesRemaining: 1, ExpireAt: now.Add(time.Second)},

			want: provisioning.TokenStatusValid,
		},
		{
			name:  "valid - at the expiry time",
			token: provisioning.Token{UsesRemaining: 1, ExpireAt: now},

			want: provisioning.TokenStatusValid,
		},
		{
			name:  "used up",
			token: provisioning.Token{UsesRemaining: 0, ExpireAt: now.Add(time.Second)},

			want: provisioning.TokenStatusUsedUp,
		},
		{
			name:  "expired",
			token: provisioning.Token{UsesRemaining: 1, ExpireAt: now.Add(-time.Second)},

			want: provisioning.TokenStatusExpired,
		},
		{
			name:  "expired - used up and expired",
			token: provisioning.Token{UsesRemaining: 0, ExpireAt: now.Add(-time.Second)},

			want: provisioning.TokenStatusExpired,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := tc.token.Status(now)

			// Assert
			require.Equal(t, tc.want, got)
		})
	}
}

func TestTokenImageSeedConfigs_Value(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		tokenImageSeedConfigs provisioning.TokenImageSeedConfigs

		assertErr require.ErrorAssertionFunc
		wantValue driver.Value
	}{
		{
			name: "success",

			tokenImageSeedConfigs: provisioning.TokenImageSeedConfigs{
				Applications: api.SeedApplications{
					Version: "1",
				},
				Incus: api.SeedIncus{
					Version: "1",
				},
				Install: api.SeedInstall{
					Version: "1",
				},
				MigrationManager: api.SeedMigrationManager{
					Version: "1",
				},
				Network: api.SeedNetwork{
					Version: "1",
				},
				OperationsCenter: api.SeedOperationsCenter{
					Version: "1",
				},
				Security: api.SeedSecurity{
					Version: "1",
				},
				Update: api.SeedUpdate{
					Version: "1",
				},
			},

			assertErr: require.NoError,
			wantValue: []byte(`{"applications":{"version":"1","applications":null},"incus":{"version":"1","apply_defaults":false,"preseed":null},"install":{"version":"1","force_install":false,"force_reboot":false,"target":null},"migration_manager":{"version":"1","apply_defaults":false,"preseed":null},"network":{"ignore_service_checks":false,"version":"1"},"operations_center":{"version":"1","apply_defaults":false,"preseed":null},"security":{"encryption_recovery_keys":null,"version":"1"},"update":{"auto_reboot":false,"channel":"","check_frequency":"","skip_startup_check":false,"version":"1"}}`),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := tc.tokenImageSeedConfigs.Value()

			tc.assertErr(t, err)
			require.Equal(t, tc.wantValue, got)
		})
	}
}

func TestTokenImageSeeds_Scan(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		value any

		assertErr require.ErrorAssertionFunc
		want      provisioning.TokenImageSeedConfigs
	}{
		{
			name: "success - []byte",

			value: []byte(`{"applications":{"version":"1"},"network":{"version":"1"},"install":{"version":"1"}}`),

			assertErr: require.NoError,
			want: provisioning.TokenImageSeedConfigs{
				Applications: api.SeedApplications{
					Version: "1",
				},
				Network: api.SeedNetwork{
					Version: "1",
				},
				Install: api.SeedInstall{
					Version: "1",
				},
			},
		},
		{
			name: "success - []byte zero length",

			value: []byte(``),

			assertErr: require.NoError,
			want:      provisioning.TokenImageSeedConfigs{},
		},
		{
			name: "success - string",

			value: `{"applications":{"version":"1"},"network":{"version":"1"},"install":{"version":"1"}}`,

			assertErr: require.NoError,
			want: provisioning.TokenImageSeedConfigs{
				Applications: api.SeedApplications{
					Version: "1",
				},
				Network: api.SeedNetwork{
					Version: "1",
				},
				Install: api.SeedInstall{
					Version: "1",
				},
			},
		},
		{
			name: "success - string zero length",

			value: ``,

			assertErr: require.NoError,
			want:      provisioning.TokenImageSeedConfigs{},
		},
		{
			name: "error - nil",

			assertErr: require.Error,
			want:      provisioning.TokenImageSeedConfigs{},
		},
		{
			name: "error - unsupported type",

			value: 1, // not supported for TokenImageSeeds

			assertErr: require.Error,
			want:      provisioning.TokenImageSeedConfigs{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tokenImageSeeds := provisioning.TokenImageSeedConfigs{}

			err := tokenImageSeeds.Scan(tc.value)

			tc.assertErr(t, err)
			require.Equal(t, tc.want, tokenImageSeeds)
		})
	}
}

func TestTokenSeed_Validate(t *testing.T) {
	t.Parallel()

	validationErr := func(tt require.TestingT, err error, a ...any) {
		var verr domain.ErrValidation
		require.ErrorAs(tt, err, &verr, a...)
	}

	tests := []struct {
		name      string
		tokenSeed provisioning.TokenSeed

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "valid - letters",
			tokenSeed: provisioning.TokenSeed{
				Name: "name",
			},

			assertErr: require.NoError,
		},
		{
			name: "valid - single character",
			tokenSeed: provisioning.TokenSeed{
				Name: "a",
			},

			assertErr: require.NoError,
		},
		{
			name: "valid - all allowed character classes",
			tokenSeed: provisioning.TokenSeed{
				Name: "0aZ._-9",
			},

			assertErr: require.NoError,
		},
		{
			name: "valid - maximum length",
			tokenSeed: provisioning.TokenSeed{
				Name: strings.Repeat("a", 63),
			},

			assertErr: require.NoError,
		},
		{
			name: "error - name empty",
			tokenSeed: provisioning.TokenSeed{
				Name: "",
			},

			assertErr: validationErr,
		},
		{
			name: "error - name too long",
			tokenSeed: provisioning.TokenSeed{
				Name: strings.Repeat("a", 64),
			},

			assertErr: validationErr,
		},
		{
			name: "error - name with leading dot",
			tokenSeed: provisioning.TokenSeed{
				Name: ".name",
			},

			assertErr: validationErr,
		},
		{
			name: "error - name with leading dash",
			tokenSeed: provisioning.TokenSeed{
				Name: "-name",
			},

			assertErr: validationErr,
		},
		{
			name: "error - name with space",
			tokenSeed: provisioning.TokenSeed{
				Name: "my name",
			},

			assertErr: validationErr,
		},
		{
			name: "error - name with slash",
			tokenSeed: provisioning.TokenSeed{
				Name: "my/name",
			},

			assertErr: validationErr,
		},
		{
			name: "error - name with percent",
			tokenSeed: provisioning.TokenSeed{
				Name: "my%20name",
			},

			assertErr: validationErr,
		},
		{
			name: "error - name with question mark",
			tokenSeed: provisioning.TokenSeed{
				Name: "name?",
			},

			assertErr: validationErr,
		},
		{
			name: "error - name with non ASCII letter",
			tokenSeed: provisioning.TokenSeed{
				Name: "näme",
			},

			assertErr: validationErr,
		},
		{
			name: "error - name with trailing newline",
			tokenSeed: provisioning.TokenSeed{
				Name: "name\n",
			},

			assertErr: validationErr,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := tc.tokenSeed.Validate()

			tc.assertErr(t, err)
		})
	}
}

func TestSeedImageCacheID(t *testing.T) {
	t.Parallel()

	tokenUUID := uuid.MustParse("f4f8bbb2-1f0a-4c4e-9d5f-2b4a6c8e0d13")

	id := provisioning.SeedImageCacheID(tokenUUID, "default", "rev-1", api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, "stable")

	t.Run("is stable for the same inputs", func(t *testing.T) {
		require.Equal(t, id, provisioning.SeedImageCacheID(tokenUUID, "default", "rev-1", api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, "stable"))
	})

	t.Run("is usable as a URL path segment and as a filename", func(t *testing.T) {
		require.Len(t, id, provisioning.SeedImageCacheIDLength)
		require.Regexp(t, `^[A-Za-z0-9_-]+$`, id)
	})

	t.Run("starts with the cache prefix of the token seed", func(t *testing.T) {
		prefix := provisioning.SeedImageCachePrefix(tokenUUID, "default")

		require.Len(t, prefix, provisioning.SeedImageCachePrefixLength)
		require.True(t, strings.HasPrefix(id, prefix))
		require.True(t, strings.HasPrefix(provisioning.SeedImageCacheID(tokenUUID, "default", "rev-1", api.ImageTypeRaw, images.UpdateFileArchitecture64BitARM, "daily"), prefix), "All images of a token seed share the prefix.")
		require.True(t, strings.HasPrefix(provisioning.SeedImageCacheID(tokenUUID, "default", "rev-2", api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, "stable"), prefix), "A new image revision keeps the prefix, so the removal by prefix still finds the old images.")
		require.False(t, strings.HasPrefix(provisioning.SeedImageCacheID(tokenUUID, "other", "rev-1", api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, "stable"), prefix), "Another token seed has another prefix.")
	})

	t.Run("differs for every input it is derived from", func(t *testing.T) {
		otherUUID := uuid.MustParse("a1b2c3d4-1f0a-4c4e-9d5f-2b4a6c8e0d13")

		tests := []struct {
			name string
			id   string
		}{
			{
				name: "token",
				id:   provisioning.SeedImageCacheID(otherUUID, "default", "rev-1", api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, "stable"),
			},
			{
				name: "seed",
				id:   provisioning.SeedImageCacheID(tokenUUID, "other", "rev-1", api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, "stable"),
			},
			{
				name: "image revision",
				id:   provisioning.SeedImageCacheID(tokenUUID, "default", "rev-2", api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, "stable"),
			},
			{
				name: "empty image revision",
				id:   provisioning.SeedImageCacheID(tokenUUID, "default", "", api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, "stable"),
			},
			{
				name: "type",
				id:   provisioning.SeedImageCacheID(tokenUUID, "default", "rev-1", api.ImageTypeRaw, images.UpdateFileArchitecture64BitX86, "stable"),
			},
			{
				name: "architecture",
				id:   provisioning.SeedImageCacheID(tokenUUID, "default", "rev-1", api.ImageTypeISO, images.UpdateFileArchitecture64BitARM, "stable"),
			},
			{
				name: "channel",
				id:   provisioning.SeedImageCacheID(tokenUUID, "default", "rev-1", api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, "daily"),
			},
			{
				name: "default channel",
				id:   provisioning.SeedImageCacheID(tokenUUID, "default", "rev-1", api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, ""),
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				require.NotEqual(t, id, tc.id)
			})
		}
	})

	t.Run("does not collide, if a separator appears in a value", func(t *testing.T) {
		require.NotEqual(t,
			provisioning.SeedImageCacheID(tokenUUID, "a", "rev-1", api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, "b"),
			provisioning.SeedImageCacheID(tokenUUID, "a\x00b", "rev-1", api.ImageTypeISO, images.UpdateFileArchitecture64BitX86, ""),
		)
	})
}

func TestTokenImageSeedConfigs_ApplyApplicationsDefault(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		applications api.SeedApplications

		wantApplications api.SeedApplications
	}{
		{
			name: "no applications and empty version",
			applications: api.SeedApplications{
				Version: "",
			},

			wantApplications: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "incus-lts-7.0",
					},
				},
			},
		},
		{
			name: "no applications and version 1",
			applications: api.SeedApplications{
				Version:      "1",
				Applications: []api.SeedApplication{},
			},

			wantApplications: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "incus-lts-7.0",
					},
				},
			},
		},
		{
			name: "applications and empty version",
			applications: api.SeedApplications{
				Version: "",
				Applications: []api.SeedApplication{
					{
						Name: "incus-lts-7.0",
					},
					{
						Name: "debug",
					},
				},
			},

			wantApplications: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "incus-lts-7.0",
					},
					{
						Name: "debug",
					},
				},
			},
		},
		{
			name: "applications and version 1",
			applications: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "migration-manager",
					},
				},
			},

			wantApplications: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "migration-manager",
					},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			seeds := provisioning.TokenImageSeedConfigs{
				Applications: tc.applications,
			}

			// Run test
			seeds.ApplyApplicationsDefault("incus-lts-7.0")

			// Assert
			require.Equal(t, tc.wantApplications, seeds.Applications, "applications seed after applying the default")
		})
	}
}

func TestTokenImageSeedConfigs_IncusOSUpdateSeed(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		update api.SeedUpdate

		wantYAML string
		wantJSON string
	}{
		{
			name: "optional fields not set",
			update: api.SeedUpdate{
				Version: "1",
				SystemUpdateConfig: api.SeedUpdateConfig{
					AutoReboot:     false,
					Channel:        "stable",
					CheckFrequency: "never",
				},
			},

			wantYAML: `auto_reboot: false
channel: stable
check_frequency: never
version: "1"
`,
			wantJSON: `{"auto_reboot":false,"channel":"stable","check_frequency":"never","version":"1"}`,
		},
		{
			name: "all fields set",
			update: api.SeedUpdate{
				Version: "1",
				SystemUpdateConfig: api.SeedUpdateConfig{
					AutoReboot:     true,
					Channel:        "testing",
					CheckFrequency: "1h",
					MaintenanceWindows: []incusosapi.SystemUpdateMaintenanceWindow{
						{
							StartHour: 6,
							EndHour:   16,
						},
					},
					SkipStartupCheck: true,
				},
			},

			wantYAML: `auto_reboot: true
channel: testing
check_frequency: 1h
maintenance_windows:
    - start_hour: 6
      start_minute: 0
      end_hour: 16
      end_minute: 0
skip_startup_check: true
version: "1"
`,
			wantJSON: `{"auto_reboot":true,"channel":"testing","check_frequency":"1h","maintenance_windows":[{"start_hour":6,"start_minute":0,"end_hour":16,"end_minute":0}],"skip_startup_check":true,"version":"1"}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			seeds := provisioning.TokenImageSeedConfigs{
				Update: tc.update,
			}

			updateSeed := seeds.IncusOSUpdateSeed()

			yamlBody, err := yaml.Marshal(updateSeed)
			require.NoError(t, err)
			jsonBody, err := json.Marshal(updateSeed)
			require.NoError(t, err)

			loader, err := yaml.NewLoader(strings.NewReader(string(yamlBody)), yaml.WithKnownFields())
			require.NoError(t, err)

			var gotUpdate seed.Update
			err = loader.Load(&gotUpdate)
			require.NoError(t, err)

			require.YAMLEq(t, tc.wantYAML, string(yamlBody))
			require.JSONEq(t, tc.wantJSON, string(jsonBody))
			require.Equal(t, tc.update, gotUpdate, "IncusOS must read back the same update seed")
		})
	}
}

func TestTokenImageSeedConfigs_ValidateApplications(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		applications []api.SeedApplication

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:         "no applications",
			applications: []api.SeedApplication{},

			assertErr: require.NoError,
		},
		{
			name: "deployable primary application and non-primary application",
			applications: []api.SeedApplication{
				{Name: "incus-lts-7.0"},
				{Name: "debug"},
			},

			assertErr: require.NoError,
		},
		{
			name: "error - primary application not deployable",
			applications: []api.SeedApplication{
				{Name: "debug"},
				{Name: "incus"},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrInvalidArgument, a...)
				require.ErrorContains(tt, err, `Application "incus" can not be deployed`, a...)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			seeds := provisioning.TokenImageSeedConfigs{
				Applications: api.SeedApplications{
					Version:      "1",
					Applications: tc.applications,
				},
			}

			// Run test
			err := seeds.ValidateApplications([]string{"incus-lts-7.0", "migration-manager"})

			// Assert
			tc.assertErr(t, err, "applications %v", tc.applications)
		})
	}
}

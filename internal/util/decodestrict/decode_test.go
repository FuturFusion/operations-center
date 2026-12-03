package decodestrict_test

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/util/decodestrict"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/shared/api"
)

var (
	hintIncus  = api.TokenSeedManagedSeedHints()["incus"]
	hintUpdate = api.TokenSeedManagedSeedHints()["update"]
)

func notAcceptedError(wantMessage string, wantHint string) require.ErrorAssertionFunc {
	return func(tt require.TestingT, err error, a ...any) {
		require.ErrorIs(tt, err, domain.ErrInvalidArgument, a...)
		require.Equal(tt, wantMessage, domain.UserMessage(err), a...)
		errassert.HintIs(wantHint)(tt, err, a...)
	}
}

func TestJSON(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string

		assertErr          require.ErrorAssertionFunc
		wantErrContain     string
		wantInterfaceCount int
		wantNetworkVersion string
	}{
		{
			name: "success - flat network seed",
			body: `{
  "type": "iso",
  "architecture": "x86_64",
  "seeds": {
    "network": {
      "version": "1",
      "interfaces": [
        {
          "name": "enp5s0",
          "addresses": ["dhcp4", "slaac"]
        }
      ]
    }
  }
}`,

			assertErr:          require.NoError,
			wantInterfaceCount: 1,
			wantNetworkVersion: "1",
		},
		{
			name: "success - empty network seed",
			body: `{"type": "iso", "architecture": "x86_64", "seeds": {"network": {}}}`,

			assertErr: require.NoError,
		},
		{
			name: "error - incus seed is not accepted",
			body: `{
  "seeds": {
    "incus": {
      "version": "1"
    }
  }
}`,

			assertErr:      notAcceptedError(`Field "incus" is not accepted`, hintIncus),
			wantErrContain: `unknown field "incus"`,
		},
		{
			name: "error - update seed is not accepted",
			body: `{
  "seeds": {
    "update": {
      "version": "1"
    }
  }
}`,

			assertErr:      notAcceptedError(`Field "update" is not accepted`, hintUpdate),
			wantErrContain: `unknown field "update"`,
		},
		{
			name: "error - network seed nested in config block",
			body: `{
  "seeds": {
    "network": {
      "config": {
        "interfaces": [
          {
            "name": "enp5s0"
          }
        ]
      }
    }
  }
}`,

			assertErr:      require.Error,
			wantErrContain: `unknown field "config"`,
		},
		{
			name: "error - unknown top level field",
			body: `{"type": "iso", "unknown": "value"}`,

			assertErr:      require.Error,
			wantErrContain: `unknown field "unknown"`,
		},
		{
			name: "error - empty body",
			body: ``,

			assertErr:      require.Error,
			wantErrContain: io.EOF.Error(),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var tokenImagePost api.TokenImagePost

			err := decodestrict.JSON(strings.NewReader(tc.body), &tokenImagePost, decodestrict.WithUnknownFieldHints(api.TokenSeedManagedSeedHints()))

			tc.assertErr(t, err)
			if tc.wantErrContain != "" {
				require.ErrorContains(t, err, tc.wantErrContain)
				return
			}

			require.Equal(t, tc.wantNetworkVersion, tokenImagePost.Seeds.Network.Version)
			require.Len(t, tokenImagePost.Seeds.Network.Interfaces, tc.wantInterfaceCount)
		})
	}
}

func TestYAML_tokenSeedConfigs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string

		assertErr          require.ErrorAssertionFunc
		wantErrContain     string
		wantInterfaceCount int
	}{
		{
			name: "success - seeds document as used by the CLI",
			body: `---
applications:
  version: "1"
  applications:
    - name: incus
network:
  version: "1"
  interfaces:
    - name: enp5s0
      hwaddr: enp5s0
      required_for_online: both
      addresses:
        - dhcp4
        - slaac
`,

			assertErr:          require.NoError,
			wantInterfaceCount: 1,
		},
		{
			name: "error - incus seed is not accepted",
			body: `---
incus:
  version: "1"
`,

			assertErr:      notAcceptedError(`Field "incus" is not accepted`, hintIncus),
			wantErrContain: "field incus not found in type api.TokenSeedConfigs",
		},
		{
			name: "error - update seed is not accepted",
			body: `---
update:
  version: "1"
`,

			assertErr:      notAcceptedError(`Field "update" is not accepted`, hintUpdate),
			wantErrContain: "field update not found in type api.TokenSeedConfigs",
		},
		{
			name: "error - incus and update seeds are not accepted",
			body: `---
incus:
  version: "1"
update:
  version: "1"
`,

			assertErr:      notAcceptedError(`Fields "incus", "update" are not accepted`, hintIncus+" "+hintUpdate),
			wantErrContain: "field update not found in type api.TokenSeedConfigs",
		},
		{
			name: "error - update and incus seeds are not accepted",
			body: `---
update:
  version: "1"
incus:
  version: "1"
`,

			assertErr:      notAcceptedError(`Fields "update", "incus" are not accepted`, hintUpdate+" "+hintIncus),
			wantErrContain: "field incus not found in type api.TokenSeedConfigs",
		},
		{
			name: "success - empty document",
			body: ``,

			assertErr: require.NoError,
		},
		{
			name: "error - network seed nested in config block",
			body: `---
network:
  config:
    interfaces:
      - name: enp5s0
`,

			assertErr:      require.Error,
			wantErrContain: "field config not found in type",
		},
		{
			name: "error - unknown top level field",
			body: `---
unknown: value
`,

			assertErr:      require.Error,
			wantErrContain: "field unknown not found in type",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var seeds api.TokenSeedConfigs

			err := decodestrict.YAML([]byte(tc.body), &seeds, decodestrict.WithUnknownFieldHints(api.TokenSeedManagedSeedHints()))

			tc.assertErr(t, err)
			if tc.wantErrContain != "" {
				require.ErrorContains(t, err, tc.wantErrContain)
				return
			}

			require.Len(t, seeds.Network.Interfaces, tc.wantInterfaceCount)
		})
	}
}

func TestYAML_tokenSeedPut(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string

		assertErr          require.ErrorAssertionFunc
		wantErrContain     string
		wantDescription    string
		wantInterfaceCount int
	}{
		{
			name: "success",
			body: `---
description: some description
public: false
seeds:
  network:
    version: "1"
    interfaces:
      - name: enp5s0
`,

			assertErr:          require.NoError,
			wantDescription:    "some description",
			wantInterfaceCount: 1,
		},
		{
			name: "error - seeds document provided instead of token seed put",
			body: `---
applications:
  version: "1"
  applications:
    - name: incus
network:
  version: "1"
`,

			assertErr:      require.Error,
			wantErrContain: "field applications not found in type",
		},
		{
			name: "error - incus seed is not accepted",
			body: `---
description: some description
public: false
seeds:
  incus:
    version: "1"
`,

			assertErr:      notAcceptedError(`Field "incus" is not accepted`, hintIncus),
			wantErrContain: "field incus not found in type api.TokenSeedConfigs",
		},
		{
			name: "error - update seed is not accepted",
			body: `---
description: some description
public: false
seeds:
  update:
    version: "1"
`,

			assertErr:      notAcceptedError(`Field "update" is not accepted`, hintUpdate),
			wantErrContain: "field update not found in type api.TokenSeedConfigs",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var tokenSeedPut api.TokenSeedPut

			err := decodestrict.YAML([]byte(tc.body), &tokenSeedPut, decodestrict.WithUnknownFieldHints(api.TokenSeedManagedSeedHints()))

			tc.assertErr(t, err)
			if tc.wantErrContain != "" {
				require.ErrorContains(t, err, tc.wantErrContain)
				return
			}

			require.Equal(t, tc.wantDescription, tokenSeedPut.Description)
			require.Len(t, tokenSeedPut.Seeds.Network.Interfaces, tc.wantInterfaceCount)
		})
	}
}

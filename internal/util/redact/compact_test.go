package redact_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/util/redact"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
)

type failingMarshaler struct{}

func (failingMarshaler) MarshalJSON() ([]byte, error) {
	return nil, boom.Error
}

func TestCompactJSON(t *testing.T) {
	t.Parallel()

	type peer struct {
		PublicKey  string `json:"public_key"`
		PrivateKey string `json:"private_key"`
		Port       uint64 `json:"port"`
	}

	type config struct {
		Name       string            `json:"name"`
		Keys       []string          `json:"encryption_recovery_keys"`
		Retrieved  bool              `json:"encryption_recovery_keys_retrieved"`
		Peers      []peer            `json:"peers"`
		Config     map[string]string `json:"config"`
		Empty      map[string]string `json:"empty"`
		Credential *string           `json:"auth_key"`
	}

	tests := []struct {
		name  string
		value any

		want      string
		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "keeps the field order and replaces nested secrets",
			value: config{
				Name:      "<one>",
				Keys:      []string{"secret"},
				Retrieved: true,
				Peers: []peer{
					{PublicKey: "pub", PrivateKey: "secret", Port: 18446744073709551615},
					{PublicKey: "", PrivateKey: "", Port: 0},
				},
				Config:     map[string]string{"user.ssh": "-----BEGIN PRIVATE KEY-----"},
				Empty:      map[string]string{},
				Credential: nil,
			},

			want: `{"name":"<one>","encryption_recovery_keys":"[REDACTED]","encryption_recovery_keys_retrieved":true,` +
				`"peers":[{"public_key":"pub","private_key":"[REDACTED]","port":18446744073709551615},{"public_key":"","private_key":"","port":0}],` +
				`"config":{"user.ssh":"[REDACTED]"},"empty":{},"auth_key":null}`,
			assertErr: require.NoError,
		},
		{
			name:  "nil",
			value: nil,

			want:      "null",
			assertErr: require.NoError,
		},
		{
			name:  "error - marshal",
			value: failingMarshaler{},

			want:      "",
			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got, err := redact.CompactJSON(tc.value)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.want, string(got))
		})
	}
}

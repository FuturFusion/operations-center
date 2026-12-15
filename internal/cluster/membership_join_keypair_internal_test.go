package cluster

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/util/testing/fsroot"
)

func TestMembership_joinKeypair(t *testing.T) {
	storeFor := func(secret string) func(t *testing.T, m *membership) []byte {
		return func(t *testing.T, m *membership) []byte {
			t.Helper()

			certPEM, _, err := m.joinKeypair(t.Context(), secret)
			require.NoError(t, err)

			return certPEM
		}
	}

	tests := []struct {
		name       string
		setup      func(t *testing.T, m *membership) []byte
		wantReused bool
	}{
		{
			name:       "without a stored keypair",
			setup:      func(t *testing.T, m *membership) []byte { t.Helper(); return nil },
			wantReused: false,
		},
		{
			name:       "with the stored keypair of the same token",
			setup:      storeFor("secret"),
			wantReused: true,
		},
		{
			name:       "with the stored keypair of another token",
			setup:      storeFor("other"),
			wantReused: false,
		},
		{
			name: "with an invalid stored keypair",
			setup: func(t *testing.T, m *membership) []byte {
				t.Helper()
				require.NoError(t, m.varRoot.WriteFile(joinKeypairFilename, []byte("invalid"), 0o600))
				return nil
			},
			wantReused: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			m := &membership{varRoot: fsroot.Open(t, t.TempDir())}
			storedCertPEM := tc.setup(t, m)

			// Run test
			certPEM, keyPEM, err := m.joinKeypair(t.Context(), "secret")

			// Assert
			require.NoError(t, err)
			require.Equal(t, tc.wantReused, bytes.Equal(storedCertPEM, certPEM), "the stored keypair is reused for the same token only")

			_, err = tls.X509KeyPair(certPEM, keyPEM)
			require.NoError(t, err, "the keypair is valid")

			content, err := m.varRoot.ReadFile(joinKeypairFilename)
			require.NoError(t, err)

			var stored storedJoinKeypair
			require.NoError(t, json.Unmarshal(content, &stored))

			sum := sha256.Sum256([]byte("secret"))
			require.Equal(t, storedJoinKeypair{TokenHash: hex.EncodeToString(sum[:]), Certificate: string(certPEM), Key: string(keyPEM)}, stored, "the keypair is stored for the token")
		})
	}
}

func TestMembership_removeJoinKeypair(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, m *membership)
	}{
		{
			name: "with a stored keypair",
			setup: func(t *testing.T, m *membership) {
				t.Helper()
				_, _, err := m.joinKeypair(t.Context(), "secret")
				require.NoError(t, err)
			},
		},
		{
			name:  "without a stored keypair",
			setup: func(t *testing.T, m *membership) { t.Helper() },
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			m := &membership{varRoot: fsroot.Open(t, t.TempDir())}
			tc.setup(t, m)

			// Run test
			m.removeJoinKeypair(t.Context())

			// Assert
			_, err := m.varRoot.Stat(joinKeypairFilename)
			require.ErrorIs(t, err, fs.ErrNotExist, "no keypair is stored")
		})
	}
}

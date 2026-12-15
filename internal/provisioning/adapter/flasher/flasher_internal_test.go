package flasher

import (
	"archive/tar"
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"testing"

	"github.com/lxc/incus-os/incus-osd/api/seed"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/util/testing/certs"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestIsCertChainTrusted(t *testing.T) {
	t.Parallel()

	rootPEM, intermediatePEM, leafPEM, leafKeyPEM := certs.GenerateChain(t)

	chain, err := tls.X509KeyPair(append(append([]byte{}, leafPEM...), intermediatePEM...), leafKeyPEM)
	require.NoError(t, err)

	leafOnly, err := tls.X509KeyPair(leafPEM, leafKeyPEM)
	require.NoError(t, err)

	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(rootPEM))

	brokenChain := chain
	brokenChain.Certificate = [][]byte{chain.Certificate[0], []byte("not a certificate")}

	tests := []struct {
		name string
		cert tls.Certificate
		pool *x509.CertPool

		want bool
	}{
		{
			name: "trusted - leaf with intermediate",
			cert: chain,
			pool: roots,

			want: true,
		},
		{
			name: "not trusted - intermediate missing",
			cert: leafOnly,
			pool: roots,

			want: false,
		},
		{
			name: "not trusted - root CA unknown",
			cert: chain,
			pool: x509.NewCertPool(),

			want: false,
		},
		{
			name: "not trusted - intermediate can not be parsed",
			cert: brokenChain,
			pool: roots,

			want: false,
		},
		{
			name: "not trusted - no certificate",
			cert: tls.Certificate{},
			pool: roots,

			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, tc.want, isCertChainTrusted(tc.cert, tc.pool))
		})
	}
}

func TestCreateSeedTarball_update(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		update api.SeedUpdate

		wantUpdateYAML string
	}{
		{
			name: "skip startup check not set",
			update: api.SeedUpdate{
				Version: "1",
				SystemUpdateConfig: api.SeedUpdateConfig{
					Channel:        "stable",
					CheckFrequency: "never",
				},
			},

			wantUpdateYAML: `auto_reboot: false
channel: stable
check_frequency: never
version: "1"
`,
		},
		{
			name: "skip startup check set",
			update: api.SeedUpdate{
				Version: "1",
				SystemUpdateConfig: api.SeedUpdateConfig{
					Channel:          "stable",
					CheckFrequency:   "never",
					SkipStartupCheck: true,
				},
			},

			wantUpdateYAML: `auto_reboot: false
channel: stable
check_frequency: never
skip_startup_check: true
version: "1"
`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			seedConfig := provisioning.TokenImageSeedConfigs{
				Update: tc.update,
			}

			tarball, err := createSeedTarball(seedConfig, &seed.Provider{})
			require.NoError(t, err)

			files := readTarFiles(t, tarball)
			require.YAMLEq(t, tc.wantUpdateYAML, files["update.yaml"], "update.yaml must not contain skip_startup_check if it is false")
		})
	}
}

func readTarFiles(t *testing.T, tarball []byte) map[string]string {
	t.Helper()

	files := map[string]string{}
	tr := tar.NewReader(bytes.NewReader(tarball))
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return files
		}

		require.NoError(t, err)

		body, err := io.ReadAll(tr)
		require.NoError(t, err)

		files[hdr.Name] = string(body)
	}
}

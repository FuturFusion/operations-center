package acme_test

import (
	"crypto/x509"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/security/acme"
	"github.com/FuturFusion/operations-center/internal/util/file"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

func TestUpdateCertificate(t *testing.T) {
	t.Parallel()

	enabledCfg := system.SecurityACME{
		Domain:   "oc.example.com",
		Email:    "admin@example.com",
		CAURL:    "https://ca.example.com/directory",
		AgreeTOS: true,
	}

	invalidCAURLCfg := enabledCfg
	invalidCAURLCfg.CAURL = "not a url"

	currentCertificate := &x509.Certificate{
		DNSNames:  []string{"oc.example.com"},
		NotBefore: time.Now().Add(-time.Hour),
		NotAfter:  time.Now().Add(90 * 24 * time.Hour),
	}

	tests := []struct {
		name    string
		cfg     system.SecurityACME
		current *x509.Certificate
		force   bool
		openErr error

		assertErr  require.ErrorAssertionFunc
		wantOpened int
	}{
		{
			name:    "ACME disabled",
			cfg:     system.SecurityACME{},
			current: nil,
			force:   false,
			openErr: nil,

			assertErr:  require.NoError,
			wantOpened: 0,
		},
		{
			name:    "certificate not due for renewal",
			cfg:     enabledCfg,
			current: currentCertificate,
			force:   false,
			openErr: nil,

			assertErr:  require.NoError,
			wantOpened: 0,
		},
		{
			name:    "error - invalid CA URL, forced renewal",
			cfg:     invalidCAURLCfg,
			current: currentCertificate,
			force:   true,
			openErr: nil,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Failed to parse CA URL", a...)
			},
			wantOpened: 0,
		},
		{
			name:    "error - invalid CA URL, no current certificate",
			cfg:     invalidCAURLCfg,
			current: nil,
			force:   false,
			openErr: nil,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Failed to parse CA URL", a...)
			},
			wantOpened: 0,
		},
		{
			name:    "error - open ACME account directory",
			cfg:     enabledCfg,
			current: nil,
			force:   false,
			openErr: boom.Error,

			assertErr:  boom.ErrorIs,
			wantOpened: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			opened := 0
			openRoot := func() (*os.Root, error) {
				opened++
				return nil, tc.openErr
			}

			// Run test
			got, err := acme.UpdateCertificate(t.Context(), openRoot, tc.cfg, tc.current, tc.force)

			// Assert
			tc.assertErr(t, err)
			require.Nil(t, got, "no certificate is requested in these cases")
			require.Equal(t, tc.wantOpened, opened, "the ACME account directory is only opened to request a certificate")
		})
	}
}

// Not parallel, since it changes the PATH environment variable.
func TestUpdateCertificate_directoryRecreated(t *testing.T) {
	// Setup
	const fakeLego = `#!/bin/sh
while [ $# -gt 0 ]; do
	if [ "$1" = "--path" ]; then
		dir="$2"
	fi
	shift
done

[ -n "$dir" ] || exit 0

mkdir -p "$dir/certificates" || exit 1
printf certificate > "$dir/certificates/oc.example.com.crt"
printf issuer > "$dir/certificates/oc.example.com.issuer.crt"
printf key > "$dir/certificates/oc.example.com.key"
`

	binDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "lego"), []byte(fakeLego), 0o700))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	acmeDir := filepath.Join(t.TempDir(), "acme")

	var roots []*os.Root
	openRoot := func() (*os.Root, error) {
		root, err := file.MkdirAllOpenRoot(acmeDir, 0o700)
		roots = append(roots, root)
		return root, err
	}

	cfg := system.SecurityACME{
		Domain:   "oc.example.com",
		Email:    "admin@example.com",
		CAURL:    "https://ca.example.com/directory",
		AgreeTOS: true,
	}

	// Run test
	first, firstErr := acme.UpdateCertificate(t.Context(), openRoot, cfg, nil, true)
	removeErr := os.RemoveAll(acmeDir)
	second, secondErr := acme.UpdateCertificate(t.Context(), openRoot, cfg, nil, true)

	// Assert
	require.NoError(t, firstErr)
	require.NoError(t, removeErr)
	require.NoError(t, secondErr)
	require.Equal(t, "key", first.Key)
	require.Equal(t, "key", second.Key)
	require.DirExists(t, acmeDir)
	require.NoDirExists(t, filepath.Join(acmeDir, "certificates"), "the private key must not stay on disk")

	require.Len(t, roots, 2, "each request opens the directory")
	for _, root := range roots {
		_, err := root.Stat(".")
		require.ErrorIs(t, err, os.ErrClosed, "each request closes the directory")
	}
}

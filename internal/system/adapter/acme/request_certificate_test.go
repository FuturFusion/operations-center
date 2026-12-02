package acme_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/system/adapter/acme"
	"github.com/FuturFusion/operations-center/internal/util/file"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

// Not parallel, since it changes the PATH environment variable.
func TestRequestCertificate(t *testing.T) {
	const failingLego = `#!/bin/sh
exit 42
`

	binDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "lego"), []byte(failingLego), 0o700))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	assertLegoFailed := func(tt require.TestingT, err error, a ...any) {
		var exitErr *exec.ExitError
		require.ErrorAs(tt, err, &exitErr, a...)
		require.Equal(tt, 42, exitErr.ExitCode(), a...)
	}

	legoCfg := system.SecurityACME{
		Domain:    "oc.example.com",
		Email:     "admin@example.com",
		CAURL:     "https://127.0.0.1:1/directory",
		Challenge: system.ACMEChallengeHTTP,
		Address:   "127.0.0.1:0",
		AgreeTOS:  true,
	}

	tests := []struct {
		name string
		cfg  system.SecurityACME

		setupCache func(t *testing.T, cacheDir string)

		assertErr require.ErrorAssertionFunc

		assertAcmeDir func(t *testing.T, acmeDir string)
	}{
		{
			name: "error - invalid CA URL",
			cfg: system.SecurityACME{
				Domain:   "oc.example.com",
				Email:    "admin@example.com",
				CAURL:    "not a url",
				AgreeTOS: true,
			},

			setupCache: func(t *testing.T, cacheDir string) {
				t.Helper()
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Failed to parse CA URL", a...)
			},

			assertAcmeDir: func(t *testing.T, acmeDir string) {
				t.Helper()
				require.NoDirExists(t, acmeDir, "acme directory is only created when needed")
			},
		},
		{
			name: "error - acme is not a directory",
			cfg:  legoCfg,

			setupCache: func(t *testing.T, cacheDir string) {
				t.Helper()
				require.NoError(t, os.WriteFile(filepath.Join(cacheDir, "acme"), nil, 0o600))
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Failed to open ACME account directory", a...)
			},

			assertAcmeDir: func(t *testing.T, acmeDir string) {
				t.Helper()

				info, err := os.Stat(acmeDir)
				require.NoError(t, err)
				require.False(t, info.IsDir(), "existing file must not be replaced")
			},
		},
		{
			name: "error - lego fails",
			cfg:  legoCfg,

			setupCache: func(t *testing.T, cacheDir string) {
				t.Helper()
			},

			assertErr: assertLegoFailed,

			assertAcmeDir: func(t *testing.T, acmeDir string) {
				t.Helper()

				info, err := os.Stat(acmeDir)
				require.NoError(t, err)
				require.True(t, info.IsDir(), "acme directory is created")
				require.Equal(t, os.FileMode(0o700), info.Mode().Perm(), "acme directory must be private")
			},
		},
		{
			name: "error - lego fails, stale accounts are removed",
			cfg:  legoCfg,

			setupCache: func(t *testing.T, cacheDir string) {
				t.Helper()
				require.NoError(t, os.MkdirAll(filepath.Join(cacheDir, "acme", "accounts", "other-ca.example.com", "admin@example.com"), 0o700))
				require.NoError(t, os.MkdirAll(filepath.Join(cacheDir, "acme", "accounts", "127.0.0.1", "other@example.com"), 0o700))
				require.NoError(t, os.MkdirAll(filepath.Join(cacheDir, "acme", "certificates"), 0o700))
			},

			assertErr: assertLegoFailed,

			assertAcmeDir: func(t *testing.T, acmeDir string) {
				t.Helper()
				require.NoDirExists(t, filepath.Join(acmeDir, "accounts", "other-ca.example.com"), "account of other CA is removed")
				require.NoDirExists(t, filepath.Join(acmeDir, "accounts", "127.0.0.1", "other@example.com"), "account of other email is removed")
				require.NoDirExists(t, filepath.Join(acmeDir, "certificates"), "certificates are removed")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			cacheDir := t.TempDir()
			tc.setupCache(t, cacheDir)

			openRoot := func() (*os.Root, error) {
				return file.MkdirAllOpenRoot(filepath.Join(cacheDir, "acme"), 0o700)
			}

			// Run test
			got, err := acme.New(openRoot).RequestCertificate(t.Context(), tc.cfg)

			// Assert
			tc.assertErr(t, err)
			require.Nil(t, got, "no certificate is returned in these cases")
			tc.assertAcmeDir(t, filepath.Join(cacheDir, "acme"))
		})
	}
}

// Not parallel, since it changes the PATH environment variable.
func TestRequestCertificate_directoryRecreated(t *testing.T) {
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

	adapter := acme.New(openRoot)

	// Run test
	first, firstErr := adapter.RequestCertificate(t.Context(), cfg)
	removeErr := os.RemoveAll(acmeDir)
	second, secondErr := adapter.RequestCertificate(t.Context(), cfg)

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

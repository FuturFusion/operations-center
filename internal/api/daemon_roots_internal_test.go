package api

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/environment/mock"
	securitytls "github.com/FuturFusion/operations-center/internal/security/tls"
	"github.com/FuturFusion/operations-center/internal/util/testing/fsroot"
)

func TestDaemon_openRoots(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		varDir   string
		cacheDir string

		assertErr require.ErrorAssertionFunc
		wantDirs  []string
	}{
		{
			name:     "success - missing directories are created",
			varDir:   "var",
			cacheDir: "cache/operations-center",

			assertErr: require.NoError,
			wantDirs:  []string{"var", "cache/operations-center"},
		},
		{
			name:     "success - var and cache directory are the same",
			varDir:   "var",
			cacheDir: "var",

			assertErr: require.NoError,
			wantDirs:  []string{"var"},
		},
		{
			name:     "error - var directory path component is a file",
			varDir:   "file/var",
			cacheDir: "cache",

			assertErr: require.Error,
			wantDirs:  []string{},
		},
		{
			name:     "error - cache directory path component is a file",
			varDir:   "var",
			cacheDir: "file/cache",

			assertErr: require.Error,
			wantDirs:  []string{"var"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			tmpDir := t.TempDir()
			err := os.WriteFile(filepath.Join(tmpDir, "file"), nil, 0o600)
			require.NoError(t, err)

			d := &Daemon{
				env: &mock.EnvironmentMock{
					VarDirFunc: func() string {
						return filepath.Join(tmpDir, tc.varDir)
					},
					CacheDirFunc: func() string {
						return filepath.Join(tmpDir, tc.cacheDir)
					},
				},
			}

			// Run test
			err = d.openRoots()

			// Assert
			tc.assertErr(t, err)
			for _, dir := range tc.wantDirs {
				require.DirExists(t, filepath.Join(tmpDir, dir))
			}

			require.NoError(t, d.closeRoots(), "roots must close without error, even if opening failed")
		})
	}
}

func TestDaemon_loadClientCertificate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		setup func(t *testing.T, dir string)

		wantCertificate string
		wantKey         string
	}{
		{
			name: "success",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				err := os.WriteFile(filepath.Join(dir, "client.crt"), []byte("certificate"), 0o600)
				require.NoError(t, err)
				err = os.WriteFile(filepath.Join(dir, "client.key"), []byte("key"), 0o600)
				require.NoError(t, err)
			},

			wantCertificate: "certificate",
			wantKey:         "key",
		},
		{
			name: "files missing",
			setup: func(t *testing.T, dir string) {
				t.Helper()
			},

			wantCertificate: "",
			wantKey:         "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			tmpDir := t.TempDir()
			tc.setup(t, tmpDir)

			d := &Daemon{
				varRoot:       fsroot.Open(t, tmpDir),
				clientKeypair: securitytls.NewClientKeypairHolder("", ""),
			}

			// Run test
			d.loadClientCertificate(t.Context())

			// Assert
			require.Equal(t, tc.wantCertificate, d.clientKeypair.Get().Certificate)
			require.Equal(t, tc.wantKey, d.clientKeypair.Get().Key)
		})
	}
}

func TestDaemon_openSubRoot(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		subRoot string

		assertErr    require.ErrorAssertionFunc
		wantSubRoots int
	}{
		{
			name:    "success",
			subRoot: "updates",

			assertErr:    require.NoError,
			wantSubRoots: 1,
		},
		{
			name:    "error - path escapes the parent root",
			subRoot: "../updates",

			assertErr:    require.Error,
			wantSubRoots: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			tmpDir := t.TempDir()
			d := &Daemon{
				env: &mock.EnvironmentMock{
					VarDirFunc: func() string {
						return filepath.Join(tmpDir, "var")
					},
					CacheDirFunc: func() string {
						return filepath.Join(tmpDir, "cache")
					},
				},
			}

			err := d.openRoots()
			require.NoError(t, err)

			// Run test
			_, err = d.openSubRoot(d.varRoot, tc.subRoot)

			// Assert
			tc.assertErr(t, err)
			require.Len(t, d.subRoots, tc.wantSubRoots, "only opened sub roots are closed by closeRoots")
			require.NoError(t, d.closeRoots())
			require.NoDirExists(t, filepath.Join(tmpDir, "updates"), "nothing must be created outside of the var directory")
		})
	}
}

func TestDaemon_openACMERoot(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		setup func(t *testing.T, cacheDir string)

		assertErr  require.ErrorAssertionFunc
		assertAcme func(t *testing.T, root *os.Root, acmePath string)
	}{
		{
			name: "success - acme directory is created",
			setup: func(t *testing.T, cacheDir string) {
				t.Helper()
			},

			assertErr: require.NoError,
			assertAcme: func(t *testing.T, root *os.Root, acmePath string) {
				t.Helper()

				require.Equal(t, acmePath, root.Name())
				require.NoError(t, root.Close())

				info, err := os.Stat(acmePath)
				require.NoError(t, err)
				require.Equal(t, os.FileMode(0o700), info.Mode().Perm(), "acme directory must only be accessible by the owner")
			},
		},
		{
			name: "success - acme is a symlink to a directory outside of the cache directory",
			setup: func(t *testing.T, cacheDir string) {
				t.Helper()

				require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(cacheDir, "acme")))
			},

			assertErr: require.NoError,
			assertAcme: func(t *testing.T, root *os.Root, acmePath string) {
				t.Helper()

				require.NoError(t, root.WriteFile("account", nil, 0o600))
				require.NoError(t, root.Close())
				require.FileExists(t, filepath.Join(acmePath, "account"), "root must refer to the target of the symlink")
			},
		},
		{
			name: "error - acme is not a directory",
			setup: func(t *testing.T, cacheDir string) {
				t.Helper()

				require.NoError(t, os.WriteFile(filepath.Join(cacheDir, "acme"), nil, 0o600))
			},

			assertErr: require.Error,
			assertAcme: func(t *testing.T, root *os.Root, acmePath string) {
				t.Helper()

				require.Nil(t, root)
				require.FileExists(t, acmePath, "existing file must not be replaced")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			tmpDir := t.TempDir()
			cacheDir := filepath.Join(tmpDir, "cache")
			require.NoError(t, os.Mkdir(cacheDir, 0o700))
			tc.setup(t, cacheDir)

			d := &Daemon{
				env: &mock.EnvironmentMock{
					VarDirFunc: func() string {
						return filepath.Join(tmpDir, "var")
					},
					CacheDirFunc: func() string {
						return cacheDir
					},
				},
			}

			t.Cleanup(func() { require.NoError(t, d.closeRoots()) })
			require.NoError(t, d.openRoots(), "startup must not depend on the acme directory")

			// Run test
			root, err := d.openACMERoot()

			// Assert
			tc.assertErr(t, err)
			tc.assertAcme(t, root, filepath.Join(cacheDir, "acme"))
		})
	}
}

package patches

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/util/testing/fsroot"
)

func Test_patchRemoveVarLibOperationCenterTerraformDirs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		setup func(t *testing.T, dir string)

		wantEntries []string
	}{
		{
			name: "success - directories exist",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				for _, name := range []string{"servercerts", "terraform/cluster-configs/cluster", "updates"} {
					err := os.MkdirAll(filepath.Join(dir, name), 0o700)
					require.NoError(t, err)
				}

				err := os.WriteFile(filepath.Join(dir, "servercerts", "cluster.crt"), nil, 0o600)
				require.NoError(t, err)
			},

			wantEntries: []string{"updates"},
		},
		{
			name: "success - directories do not exist",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				err := os.Mkdir(filepath.Join(dir, "updates"), 0o700)
				require.NoError(t, err)
			},

			wantEntries: []string{"updates"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			tmpDir := t.TempDir()
			tc.setup(t, tmpDir)

			// Run test
			err := patchRemoveVarLibOperationCenterTerraformDirs(t.Context(), "test", fsroot.Open(t, tmpDir), nil)

			// Assert
			require.NoError(t, err)

			entries, err := os.ReadDir(tmpDir)
			require.NoError(t, err)
			gotEntries := make([]string, 0, len(entries))
			for _, entry := range entries {
				gotEntries = append(gotEntries, entry.Name())
			}

			require.Equal(t, tc.wantEntries, gotEntries, "only the servercerts and terraform directories are removed from the var directory")
		})
	}
}

func Test_patchRemoveVarCacheOperationsCenterACMEDir(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		setup func(t *testing.T, cacheDir string, outsideDir string)

		wantEntries []string
	}{
		{
			name: "success - directory exists",
			setup: func(t *testing.T, cacheDir string, outsideDir string) {
				t.Helper()
				for _, name := range []string{"acme/accounts/ca.example.com/admin@example.com", "images"} {
					err := os.MkdirAll(filepath.Join(cacheDir, name), 0o700)
					require.NoError(t, err)
				}

				err := os.WriteFile(filepath.Join(cacheDir, "acme/accounts/ca.example.com/admin@example.com/account.json"), nil, 0o600)
				require.NoError(t, err)
			},

			wantEntries: []string{"images"},
		},
		{
			name: "success - directory does not exist",
			setup: func(t *testing.T, cacheDir string, outsideDir string) {
				t.Helper()
				err := os.Mkdir(filepath.Join(cacheDir, "images"), 0o700)
				require.NoError(t, err)
			},

			wantEntries: []string{"images"},
		},
		{
			name: "success - symlink to a directory outside of the cache directory",
			setup: func(t *testing.T, cacheDir string, outsideDir string) {
				t.Helper()
				err := os.Symlink(outsideDir, filepath.Join(cacheDir, "acme"))
				require.NoError(t, err)
			},

			wantEntries: []string{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			cacheDir := t.TempDir()
			outsideDir := t.TempDir()
			outsideFile := filepath.Join(outsideDir, "outside")
			require.NoError(t, os.WriteFile(outsideFile, nil, 0o600))
			tc.setup(t, cacheDir, outsideDir)

			// Run test
			err := patchRemoveVarCacheOperationsCenterACMEDir(t.Context(), "test", nil, fsroot.Open(t, cacheDir))

			// Assert
			require.NoError(t, err)

			entries, err := os.ReadDir(cacheDir)
			require.NoError(t, err)
			gotEntries := make([]string, 0, len(entries))
			for _, entry := range entries {
				gotEntries = append(gotEntries, entry.Name())
			}

			require.Equal(t, tc.wantEntries, gotEntries, "only the acme directory is removed from the cache directory")
			require.FileExists(t, outsideFile, "files outside of the cache directory must not be removed")
		})
	}
}

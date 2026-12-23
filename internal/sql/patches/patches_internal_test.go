package patches

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	dbdriver "github.com/FuturFusion/operations-center/internal/sql/sqlite"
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
			err := patchRemoveVarLibOperationCenterTerraformDirs(t.Context(), "test", nil, fsroot.Open(t, tmpDir), nil)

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
			err := patchRemoveVarCacheOperationsCenterACMEDir(t.Context(), "test", nil, nil, fsroot.Open(t, cacheDir))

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

func Test_patchRemoveRollingUpdateWarningsWithProgressScope(t *testing.T) {
	t.Parallel()

	const (
		nextActionFailed = "Cluster update next action failed"
		progressScope    = `[ 5/12] evacuating server "one"`
	)

	tests := []struct {
		name       string
		warnType   string
		scope      string
		entityType string

		wantCount int
	}{
		{
			name:       "progress scope is removed",
			warnType:   nextActionFailed,
			scope:      progressScope,
			entityType: "cluster",

			wantCount: 0,
		},
		{
			name:       "empty progress scope is removed",
			warnType:   nextActionFailed,
			scope:      "",
			entityType: "cluster",

			wantCount: 0,
		},
		{
			name:       "poll_servers is kept",
			warnType:   nextActionFailed,
			scope:      "poll_servers",
			entityType: "cluster",

			wantCount: 1,
		},
		{
			name:       "rolling_update is kept",
			warnType:   nextActionFailed,
			scope:      "rolling_update",
			entityType: "cluster",

			wantCount: 1,
		},
		{
			name:       "other type is kept",
			warnType:   "Inventory resync failed",
			scope:      "inventory_resync",
			entityType: "cluster",

			wantCount: 1,
		},
		{
			name:       "other entity type is kept",
			warnType:   nextActionFailed,
			scope:      progressScope,
			entityType: "server",

			wantCount: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			db, err := dbdriver.Open(t.TempDir())
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })

			_, err = db.ExecContext(t.Context(), `CREATE TABLE warnings (type TEXT NOT NULL, scope TEXT NOT NULL, entity_type TEXT NOT NULL)`)
			require.NoError(t, err)
			_, err = db.ExecContext(t.Context(), `INSERT INTO warnings (type, scope, entity_type) VALUES (?, ?, ?)`, tc.warnType, tc.scope, tc.entityType)
			require.NoError(t, err)

			// Run test
			err = patchRemoveRollingUpdateWarningsWithProgressScope(t.Context(), "test", db, nil, nil)

			// Assert
			require.NoError(t, err)

			var count int
			err = db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM warnings`).Scan(&count)
			require.NoError(t, err)
			require.Equal(t, tc.wantCount, count, "only warnings with the progress as scope are removed")
		})
	}
}

func TestApply_removesRollingUpdateWarningsWithProgressScope(t *testing.T) {
	// Not parallel, other tests replace the list of patches.

	// Setup
	db := openPatchesDB(t)
	localDB := openPatchesDB(t)

	_, err := db.ExecContext(t.Context(), `CREATE TABLE warnings (type TEXT NOT NULL, scope TEXT NOT NULL, entity_type TEXT NOT NULL)`)
	require.NoError(t, err)
	_, err = db.ExecContext(t.Context(), `INSERT INTO warnings (type, scope, entity_type) VALUES ("Cluster update next action failed", "[ 5/12] evacuating", "cluster")`)
	require.NoError(t, err)

	// The other cluster patches need the daemon config.
	require.NoError(t, MarkApplied(t.Context(), db, "rename_channels_to_upstream_channels"))

	// Run test
	err = Apply(t.Context(), db, localDB, fsroot.Open(t, t.TempDir()), fsroot.Open(t, t.TempDir()), PreSecurityInfrastructure)

	// Assert
	require.NoError(t, err)

	var count int
	err = db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM warnings`).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 0, count, "the patch is part of the list of patches")
}

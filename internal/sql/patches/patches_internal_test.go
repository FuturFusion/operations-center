package patches

import (
	"context"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/image"
	dbdriver "github.com/FuturFusion/operations-center/internal/sql/sqlite"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/testing/fsroot"
	"github.com/FuturFusion/operations-center/shared/api"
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
			err := patchRemoveVarLibOperationCenterTerraformDirs(t.Context(), "test", nil, 1, fsroot.Open(t, tmpDir), nil)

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
			err := patchRemoveVarCacheOperationsCenterACMEDir(t.Context(), "test", nil, 1, nil, fsroot.Open(t, cacheDir))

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

func Test_patchIncusImagesPerSourceDirectory(t *testing.T) {
	t.Parallel()

	oldImageDir := filepath.Join("alpine", "3.22", "amd64", "default")

	tests := []struct {
		name  string
		setup func(t *testing.T, ctx context.Context, db dbdriver.DBTX, dir string)

		wantFiles    []string
		wantVersions map[string][]string
	}{
		{
			name: "success - move from the old layout, files without version stay in the old tree, other entries stay",
			setup: func(t *testing.T, ctx context.Context, db dbdriver.DBTX, dir string) {
				t.Helper()
				for _, version := range []string{"v1", "v2", "v3"} {
					writeTestFile(t, filepath.Join(dir, "images", oldImageDir, version, "rootfs"))
				}

				writeTestFile(t, filepath.Join(dir, "images", "debian", "13", "amd64", "default", "v8", "rootfs"))
				writeTestFile(t, filepath.Join(dir, "images", "lost+found", "file"))
				writeTestFile(t, filepath.Join(dir, "images", "notes.txt"))
			},

			wantFiles: []string{
				"images/.v1/debian/13/amd64/default/v8/rootfs",
				"images/alpine/alpine/3.22/amd64/default/v3/rootfs",
				"images/local/alpine/3.22/amd64/default/v1/rootfs",
				"images/local/alpine/3.22/amd64/default/v2/rootfs",
				"images/lost+found/file",
				"images/notes.txt",
			},
			wantVersions: map[string][]string{
				"local/alpine:3.22:amd64:default":  {"v1", "v2"},
				"alpine/alpine:3.22:amd64:default": {"v3"},
				"local/debian:13:amd64:default":    nil,
			},
		},
		{
			name: "success - rerun after a partial move",
			setup: func(t *testing.T, ctx context.Context, db dbdriver.DBTX, dir string) {
				t.Helper()
				writeTestFile(t, filepath.Join(dir, "images", "local", oldImageDir, "v1", "rootfs"))
				for _, version := range []string{"v2", "v3"} {
					writeTestFile(t, filepath.Join(dir, "images", ".v1", oldImageDir, version, "rootfs"))
				}
			},

			wantFiles: []string{
				"images/alpine/alpine/3.22/amd64/default/v3/rootfs",
				"images/local/alpine/3.22/amd64/default/v1/rootfs",
				"images/local/alpine/3.22/amd64/default/v2/rootfs",
			},
			wantVersions: map[string][]string{
				"local/alpine:3.22:amd64:default":  {"v1", "v2"},
				"alpine/alpine:3.22:amd64:default": {"v3"},
				"local/debian:13:amd64:default":    nil,
			},
		},
		{
			name: "success - rerun after a partial move of the old tree",
			setup: func(t *testing.T, ctx context.Context, db dbdriver.DBTX, dir string) {
				t.Helper()
				for _, version := range []string{"v1", "v2", "v3"} {
					writeTestFile(t, filepath.Join(dir, "images", ".v1.partial", oldImageDir, version, "rootfs"))
				}

				writeTestFile(t, filepath.Join(dir, "images", "debian", "13", "amd64", "default", "v9", "rootfs"))
			},

			wantFiles: []string{
				"images/alpine/alpine/3.22/amd64/default/v3/rootfs",
				"images/local/alpine/3.22/amd64/default/v1/rootfs",
				"images/local/alpine/3.22/amd64/default/v2/rootfs",
				"images/local/debian/13/amd64/default/v9/rootfs",
			},
			wantVersions: map[string][]string{
				"local/alpine:3.22:amd64:default":  {"v1", "v2"},
				"alpine/alpine:3.22:amd64:default": {"v3"},
				"local/debian:13:amd64:default":    {"v9"},
			},
		},
		{
			name: "success - invalid paths stored by an earlier version",
			setup: func(t *testing.T, ctx context.Context, db dbdriver.DBTX, dir string) {
				t.Helper()
				for _, version := range []string{"v1", "v2", "v3"} {
					writeTestFile(t, filepath.Join(dir, "images", oldImageDir, version, "rootfs"))
				}

				writeTestFile(t, filepath.Join(dir, "images", "alpine", "edge", "amd64", "default", "v1", "rootfs"))
				writeTestFile(t, filepath.Join(dir, "secret"))

				createTestIncusImage(t, ctx, db, image.IncusImage{
					Source: api.IncusImageSourceLocal, Name: "alpine:edge:amd64:default", OperatingSystem: "alpine", Release: "edge", Architecture: "amd64", Variant: "default",
					Versions: testIncusImageVersions("v1", "../../../../../secret"), MemberID: 1,
				})

				createTestIncusImage(t, ctx, db, image.IncusImage{
					Source: "alpine", Name: "..:..:amd64:default", OperatingSystem: "..", Release: "..", Architecture: "amd64", Variant: "default",
					Versions: testIncusImageVersions("v4"), MemberID: 1,
				})
			},

			wantFiles: []string{
				"images/alpine/alpine/3.22/amd64/default/v3/rootfs",
				"images/local/alpine/3.22/amd64/default/v1/rootfs",
				"images/local/alpine/3.22/amd64/default/v2/rootfs",
				"images/local/alpine/edge/amd64/default/v1/rootfs",
				"secret",
			},
			wantVersions: map[string][]string{
				"local/alpine:3.22:amd64:default":  {"v1", "v2"},
				"local/alpine:edge:amd64:default":  {"v1"},
				"alpine/alpine:3.22:amd64:default": {"v3"},
				"alpine/..:..:amd64:default":       nil,
				"local/debian:13:amd64:default":    nil,
			},
		},
		{
			name: "success - images of other members are kept unchanged",
			setup: func(t *testing.T, ctx context.Context, db dbdriver.DBTX, dir string) {
				t.Helper()
				for _, version := range []string{"v1", "v2", "v3"} {
					writeTestFile(t, filepath.Join(dir, "images", oldImageDir, version, "rootfs"))
				}

				writeTestFile(t, filepath.Join(dir, "images", "debian", "13", "amd64", "default", "v9", "rootfs"))

				createTestIncusImage(t, ctx, db, image.IncusImage{
					Source: "alpine", Name: "alpine:edge:amd64:default", OperatingSystem: "alpine", Release: "edge", Architecture: "amd64", Variant: "default",
					Versions: testIncusImageVersions("v5"), MemberID: 2,
				})
			},

			wantFiles: []string{
				"images/alpine/alpine/3.22/amd64/default/v3/rootfs",
				"images/local/alpine/3.22/amd64/default/v1/rootfs",
				"images/local/alpine/3.22/amd64/default/v2/rootfs",
				"images/local/debian/13/amd64/default/v9/rootfs",
			},
			wantVersions: map[string][]string{
				"local/alpine:3.22:amd64:default":  {"v1", "v2"},
				"alpine/alpine:3.22:amd64:default": {"v3"},
				"alpine/alpine:edge:amd64:default": {"v5"},
				"local/debian:13:amd64:default":    {"v9"},
			},
		},
		{
			name: "success - no images directory",
			setup: func(t *testing.T, ctx context.Context, db dbdriver.DBTX, dir string) {
				t.Helper()
			},

			wantFiles: []string{},
			wantVersions: map[string][]string{
				"local/alpine:3.22:amd64:default":  {"v1", "v2"},
				"alpine/alpine:3.22:amd64:default": {"v2", "v3"},
				"local/debian:13:amd64:default":    {"v9"},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			tmpDir := t.TempDir()
			ctx, db := setupIncusImagesDB(t)
			tc.setup(t, ctx, db, tmpDir)

			// Run test
			err := patchIncusImagesPerSourceDirectory(ctx, "test", db, 1, fsroot.Open(t, tmpDir), nil)

			// Assert
			require.NoError(t, err)
			require.Equal(t, tc.wantFiles, listTestFiles(t, tmpDir), "the files are in the directory of their source")
			require.Equal(t, tc.wantVersions, getTestIncusImageVersions(t, ctx, db), "versions without files are removed from the image")
		})
	}
}

func Test_patchApply_incusImagesPerSourceDirectory(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		setup func(t *testing.T, localDB dbdriver.DBTX)

		assertErr   require.ErrorAssertionFunc
		wantApplied []string
	}{
		{
			name:  "success",
			setup: func(t *testing.T, localDB dbdriver.DBTX) { t.Helper() },

			assertErr:   require.NoError,
			wantApplied: []string{"test"},
		},
		{
			name: "error - patch is not recorded",
			setup: func(t *testing.T, localDB dbdriver.DBTX) {
				t.Helper()
				_, err := localDB.ExecContext(t.Context(), `CREATE TRIGGER fail BEFORE INSERT ON patches BEGIN SELECT RAISE(ABORT, 'boom'); END`)
				require.NoError(t, err)
			},

			assertErr:   require.Error,
			wantApplied: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			tmpDir := t.TempDir()
			for _, version := range []string{"v1", "v2", "v3"} {
				writeTestFile(t, filepath.Join(tmpDir, "images", "alpine", "3.22", "amd64", "default", version, "rootfs"))
			}

			ctx, db := setupIncusImagesDB(t)
			localDB := openPatchesDB(t)
			tc.setup(t, localDB)

			varRoot := fsroot.Open(t, tmpDir)
			p := patch{name: "test", stage: PreSecurityInfrastructure, scope: scopeMember, run: patchIncusImagesPerSourceDirectory}

			// Run test
			err := p.apply(ctx, db, localDB, 1, varRoot, nil)

			// Assert
			tc.assertErr(t, err)

			gotApplied, err := getAppliedPatches(ctx, localDB)
			require.NoError(t, err)
			require.Equal(t, tc.wantApplied, gotApplied, "the patch is recorded in the local database")

			gotApplied, err = getAppliedPatches(ctx, db)
			require.NoError(t, err)
			require.Empty(t, gotApplied, "the patch is not recorded in the global database")

			// The patch runs again, if it was not recorded.
			err = patchIncusImagesPerSourceDirectory(ctx, "test", db, 1, varRoot, nil)
			require.NoError(t, err)

			require.Equal(t, []string{
				"images/alpine/alpine/3.22/amd64/default/v3/rootfs",
				"images/local/alpine/3.22/amd64/default/v1/rootfs",
				"images/local/alpine/3.22/amd64/default/v2/rootfs",
			}, listTestFiles(t, tmpDir), "the second run keeps the files, even if the source has the same name as the operating system")
			require.Equal(t, map[string][]string{
				"local/alpine:3.22:amd64:default":  {"v1", "v2"},
				"alpine/alpine:3.22:amd64:default": {"v3"},
				"local/debian:13:amd64:default":    nil,
			}, getTestIncusImageVersions(t, ctx, db), "versions without files are removed")
		})
	}
}

func listTestFiles(t *testing.T, dir string) []string {
	t.Helper()

	files := []string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}

		rel, err := filepath.Rel(dir, path)
		files = append(files, filepath.ToSlash(rel))
		return err
	})
	require.NoError(t, err)

	return files
}

func getTestIncusImageVersions(t *testing.T, ctx context.Context, db dbdriver.DBTX) map[string][]string {
	t.Helper()

	rows, err := db.QueryContext(ctx, `
SELECT incus_image_sources.name, incus_images.name, incus_images.versions
  FROM incus_images
  JOIN incus_image_sources ON incus_images.incus_image_source_id = incus_image_sources.id`)
	require.NoError(t, err)

	defer func() { _ = rows.Close() }()

	versions := map[string][]string{}
	for rows.Next() {
		var source, name string
		var imgVersions api.IncusImageVersions
		err = rows.Scan(&source, &name, &imgVersions)
		require.NoError(t, err)

		versions[source+"/"+name] = slices.Sorted(maps.Keys(imgVersions))
	}

	require.NoError(t, rows.Err())

	return versions
}

// setupIncusImagesDB creates the tables used by the patch. The package can not
// use dbschema, because dbschema imports it.
func setupIncusImagesDB(t *testing.T) (context.Context, dbdriver.DBTX) {
	t.Helper()

	ctx := context.Background()

	db, err := dbdriver.Open(t.TempDir())
	require.NoError(t, err)

	t.Cleanup(func() {
		require.NoError(t, db.Close())
	})

	_, err = db.ExecContext(ctx, `
CREATE TABLE patches (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  name VARCHAR(255) NOT NULL,
  applied_at DATETIME NOT NULL,
  UNIQUE (name)
);

CREATE TABLE incus_image_sources (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  name TEXT NOT NULL,
  UNIQUE (name)
);

CREATE TABLE incus_images (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  name TEXT NOT NULL,
  operating_system TEXT NOT NULL,
  release TEXT NOT NULL,
  architecture TEXT NOT NULL,
  variant TEXT NOT NULL,
  versions TEXT NOT NULL,
  incus_image_source_id INTEGER NOT NULL,
  member_id INTEGER NOT NULL,
  UNIQUE (incus_image_source_id, name),
  FOREIGN KEY (incus_image_source_id) REFERENCES incus_image_sources(id)
);

INSERT INTO incus_image_sources (name) VALUES ('local'), ('alpine');
`)
	require.NoError(t, err)

	dbWithTransaction := transaction.Enable(db)

	images := []image.IncusImage{
		{Source: "alpine", Name: "alpine:3.22:amd64:default", OperatingSystem: "alpine", Release: "3.22", Architecture: "amd64", Variant: "default", Versions: testIncusImageVersions("v2", "v3"), MemberID: 1},
		{Source: api.IncusImageSourceLocal, Name: "alpine:3.22:amd64:default", OperatingSystem: "Alpine", Release: "3.22", Architecture: "amd64", Variant: "default", Versions: testIncusImageVersions("v1", "v2"), MemberID: 1},
		{Source: api.IncusImageSourceLocal, Name: "debian:13:amd64:default", OperatingSystem: "debian", Release: "13", Architecture: "amd64", Variant: "default", Versions: testIncusImageVersions("v9"), MemberID: 1},
	}

	for _, img := range images {
		createTestIncusImage(t, ctx, dbWithTransaction, img)
	}

	return ctx, dbWithTransaction
}

func createTestIncusImage(t *testing.T, ctx context.Context, db dbdriver.DBTX, img image.IncusImage) {
	t.Helper()

	_, err := db.ExecContext(ctx, `
INSERT INTO incus_images (name, operating_system, release, architecture, variant, versions, member_id, incus_image_source_id)
  VALUES (?, ?, ?, ?, ?, ?, ?, (SELECT id FROM incus_image_sources WHERE name = ?))`,
		img.Name, img.OperatingSystem, img.Release, img.Architecture, img.Variant, img.Versions, img.MemberID, img.Source)
	require.NoError(t, err, "create incus image %s/%s", img.Source, img.Name)
}

func writeTestFile(t *testing.T, path string) {
	t.Helper()

	err := os.MkdirAll(filepath.Dir(path), 0o700)
	require.NoError(t, err)

	err = os.WriteFile(path, nil, 0o600)
	require.NoError(t, err)
}

func testIncusImageVersions(identifiers ...string) api.IncusImageVersions {
	versions := api.IncusImageVersions{}
	for _, identifier := range identifiers {
		versions[identifier] = api.IncusImageVersion{
			Items: map[string]api.IncusImageVersionItem{
				"rootfs": {},
			},
		}
	}

	return versions
}

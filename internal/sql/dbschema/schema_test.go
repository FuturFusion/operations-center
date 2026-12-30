package dbschema_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/sql/cowsql/cowsqltest"
	"github.com/FuturFusion/operations-center/internal/sql/dbschema"
	"github.com/FuturFusion/operations-center/internal/sql/sqlite"
)

func TestSchemaEnsure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		prepare func(*sql.DB) error

		wantInitialVersion int
	}{
		{
			name:    "ensure from fresh",
			prepare: func(_ *sql.DB) error { return nil },

			wantInitialVersion: 0,
		},
		{
			name: "update v1 to latest",
			prepare: func(db *sql.DB) error {
				return dbschema.SetupVersion(db, 1)
			},

			wantInitialVersion: 1,
		},
		{
			name: "update latest to latest",
			prepare: func(db *sql.DB) error {
				return dbschema.SetupVersion(db, dbschema.MaxVersion())
			},

			wantInitialVersion: dbschema.MaxVersion(),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tmpDir := databaseDir(t)
			db, err := sqlite.Open(tmpDir)
			require.NoError(t, err)

			err = tc.prepare(db.DB)
			require.NoError(t, err)

			require.Equal(t, tc.wantInitialVersion, schemaVersion(t, db.DB))

			ok, version, err := dbschema.EnsureGlobal(t.Context(), db.DB, "", tmpDir)
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, dbschema.MaxVersion(), version)
			require.Equal(t, dbschema.MaxVersion(), schemaVersion(t, db.DB))
		})
	}
}

// schemaVersion returns the schema version of db, 0 without a schema.
func schemaVersion(t *testing.T, db *sql.DB) int {
	t.Helper()

	var version sql.NullInt64
	err := db.QueryRowContext(t.Context(), `SELECT MAX(version) FROM schema`).Scan(&version)
	if err != nil {
		return 0
	}

	return int(version.Int64)
}

func TestSchemaEnsure_canceledAmericanSpelling(t *testing.T) {
	t.Parallel()

	tmpDir := databaseDir(t)
	db, err := sqlite.Open(tmpDir)
	require.NoError(t, err)

	err = dbschema.SetupVersion(db.DB, 46)
	require.NoError(t, err)

	_, err = db.Exec(`
INSERT INTO servers (id, name, type, connection_url, status, hardware_data, os_data, last_updated, channel_id, status_detail, status_internal) VALUES
  (1, 'one',   'incus', 'https://one/',   'unregistered', '{}', '{}', '2025-03-12 10:57:43+00:00', 1, 'deployment cancelled', '{"deployment":{"state":"cancelled"}}'),
  (2, 'two',   'incus', 'https://two/',   'deploying',    '{}', '{}', '2025-03-12 10:57:43+00:00', 1, 'cancelling',           '{"deployment":{"state":"wait-cancel"}}'),
  (3, 'three', 'incus', 'https://three/', 'ready',        '{}', '{}', '2025-03-12 10:57:43+00:00', 1, '',                     '{}');
`)
	require.NoError(t, err)

	_, _, err = dbschema.EnsureGlobal(t.Context(), db.DB, "", tmpDir)
	require.NoError(t, err)

	rows, err := db.Query(`SELECT status_detail, status_internal FROM servers ORDER BY id`)
	require.NoError(t, err)

	defer func() { _ = rows.Close() }()

	var got [][2]string
	for rows.Next() {
		var detail, internal string
		err = rows.Scan(&detail, &internal)
		require.NoError(t, err)

		got = append(got, [2]string{detail, internal})
	}

	require.NoError(t, rows.Err())
	require.Equal(t, [][2]string{
		{"deployment canceled", `{"deployment":{"state":"canceled"}}`},
		{"canceling", `{"deployment":{"state":"wait-cancel"}}`},
		{"", "{}"},
	}, got, "the British spelling of the canceled values is rewritten to the American spelling")
}

func TestSchemaEnsure_normalizeServerIdentifiers(t *testing.T) {
	t.Parallel()

	tmpDir := databaseDir(t)
	db, err := sqlite.Open(tmpDir)
	require.NoError(t, err)

	err = dbschema.SetupVersion(db.DB, 41)
	require.NoError(t, err)

	_, err = db.Exec(`
INSERT INTO servers (id, name, type, connection_url, status, hardware_data, os_data, last_updated, channel_id, system_uuid, machine_id) VALUES
  (1, 'one',   'incus', 'https://one/',   'ready', '{}', '{}', '2025-03-12 10:57:43+00:00', 1, 'E9DE436E-B94E-4AEF-8563-883AEC84096E', 'E9DE436EB94E4AEF8563883AEC84096E'),
  (2, 'two',   'incus', 'https://two/',   'ready', '{}', '{}', '2025-03-12 10:57:43+00:00', 1, 'e9de436e-b94e-4aef-8563-883aec84096e', 'e9de436eb94e4aef8563883aec84096e'),
  (3, 'three', 'incus', 'https://three/', 'ready', '{}', '{}', '2025-03-12 10:57:43+00:00', 1, NULL, NULL);
`)
	require.NoError(t, err)

	_, _, err = dbschema.EnsureGlobal(t.Context(), db.DB, "", tmpDir)
	require.NoError(t, err)

	rows, err := db.Query(`SELECT id, system_uuid, machine_id FROM servers ORDER BY id`)
	require.NoError(t, err)

	defer func() { _ = rows.Close() }()

	type identifiers struct {
		systemUUID *string
		machineID  *string
	}

	got := map[int]identifiers{}
	for rows.Next() {
		var id int
		var ids identifiers
		require.NoError(t, rows.Scan(&id, &ids.systemUUID, &ids.machineID))
		got[id] = ids
	}

	require.NoError(t, rows.Err())

	lowerSystemUUID := "e9de436e-b94e-4aef-8563-883aec84096e"
	lowerMachineID := "e9de436eb94e4aef8563883aec84096e"

	require.Equal(t, identifiers{systemUUID: &lowerSystemUUID, machineID: &lowerMachineID}, got[1], "the oldest row of a case insensitive duplicate group keeps its identifiers, lower cased")
	require.Equal(t, identifiers{}, got[2], "the identifiers of the duplicate row are cleared, so the server can be matched again on its next registration")
	require.Equal(t, identifiers{}, got[3], "rows without identifiers are left untouched")
}

func TestSchemaEnsure_clusterUUID(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	db, err := sqlite.Open(tmpDir)
	require.NoError(t, err)

	err = dbschema.SetupVersion(db.DB, 43)
	require.NoError(t, err)

	_, err = db.Exec(`
INSERT INTO clusters (id, name, connection_url, status, last_updated, channel_id) VALUES
  (1, 'one', 'https://one/', 'ready', '2025-03-12 10:57:43+00:00', 1),
  (2, 'two', 'https://two/', 'ready', '2025-03-12 10:57:43+00:00', 1);
`)
	require.NoError(t, err)

	_, err = dbschema.EnsureLocal(context.Background(), db.DB, tmpDir, dbschema.Updates(), dbschema.FreshSchema())
	require.NoError(t, err)

	var one, two string
	err = db.QueryRow(`SELECT (SELECT uuid FROM clusters WHERE id = 1), (SELECT uuid FROM clusters WHERE id = 2)`).Scan(&one, &two)
	require.NoError(t, err)

	require.NoError(t, uuid.Validate(one))
	require.NoError(t, uuid.Validate(two))
	require.NotEqual(t, one, two, "each existing cluster gets its own UUID")
}

func TestSchemaEnsure_resourcesViewUUID(t *testing.T) {
	t.Parallel()

	tmpDir := databaseDir(t)
	db, err := sqlite.Open(tmpDir)
	require.NoError(t, err)

	err = dbschema.SetupVersion(db.DB, 42)
	require.NoError(t, err)

	_, err = db.Exec(`SELECT uuid FROM resources`)
	require.Error(t, err, "the resources view has no uuid column before v43")

	_, _, err = dbschema.EnsureGlobal(t.Context(), db.DB, "", tmpDir)
	require.NoError(t, err)

	_, err = db.Exec(`SELECT uuid FROM resources`)
	require.NoError(t, err, "the resources view has the uuid column from v43 onwards")
}

func TestSchemaEnsure_updatesMemberID(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	db, err := sqlite.Open(tmpDir)
	require.NoError(t, err)

	err = dbschema.SetupVersion(db.DB, 43)
	require.NoError(t, err)

	_, err = db.Exec(`
INSERT INTO updates (uuid, origin, version, published_at, severity, upstream_channels, files) VALUES
  ('b32d0079-c48b-4957-b1cb-bef54125c861', 'origin', '1', '2025-03-12 10:57:43+00:00', 'none', '', '');
`)
	require.NoError(t, err)

	_, err = dbschema.EnsureLocal(context.Background(), db.DB, tmpDir, dbschema.Updates(), dbschema.FreshSchema())
	require.NoError(t, err)

	var memberID int64
	err = db.QueryRow(`SELECT member_id FROM updates`).Scan(&memberID)
	require.NoError(t, err)
	require.Equal(t, int64(1), memberID, "existing updates are stored by the standalone member")
}

func TestSchemaEnsure_incusImagesMemberID(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	db, err := sqlite.Open(tmpDir)
	require.NoError(t, err)

	err = dbschema.SetupVersion(db.DB, 43)
	require.NoError(t, err)

	_, err = db.Exec(`
INSERT INTO incus_images (name, description, operating_system, release, architecture, variant, versions, last_updated) VALUES
  ('debian:13:amd64:default', '', 'debian', '13', 'amd64', 'default', '{}', '2025-03-12 10:57:43+00:00');
`)
	require.NoError(t, err)

	_, err = dbschema.EnsureLocal(context.Background(), db.DB, tmpDir, dbschema.Updates(), dbschema.FreshSchema())
	require.NoError(t, err)

	var memberID int64
	err = db.QueryRow(`SELECT member_id FROM incus_images`).Scan(&memberID)
	require.NoError(t, err)
	require.Equal(t, int64(1), memberID, "existing images are stored by the standalone member")
}

func TestSchemaEnsure_tokenSeedsImageRevision(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	db, err := sqlite.Open(tmpDir)
	require.NoError(t, err)

	err = dbschema.SetupVersion(db.DB, 45)
	require.NoError(t, err)

	_, err = db.Exec(`
INSERT INTO tokens (id, uuid, uses_remaining, expire_at, description, channel_id) VALUES
  (1, 'b32d0079-c48b-4957-b1cb-bef54125c861', 1, '2099-01-01 00:00:00+00:00', '', 1);
INSERT INTO tokens_seeds (id, token_id, name, description, public, seeds, last_updated) VALUES
  (1, 1, 'one', '', 1, '{}', '2025-03-12 10:57:43+00:00'),
  (2, 1, 'two', '', 0, '{}', '2025-03-12 10:57:43+00:00');
`)
	require.NoError(t, err)

	_, err = dbschema.EnsureLocal(context.Background(), db.DB, tmpDir, dbschema.Updates(), dbschema.FreshSchema())
	require.NoError(t, err)

	var one, two string
	err = db.QueryRow(`SELECT (SELECT image_revision FROM tokens_seeds WHERE id = 1), (SELECT image_revision FROM tokens_seeds WHERE id = 2)`).Scan(&one, &two)
	require.NoError(t, err)

	require.NoError(t, uuid.Validate(one), "an existing token seed gets a random image revision, so no image stored before the update matches")
	require.NoError(t, uuid.Validate(two), "an existing token seed gets a random image revision, so no image stored before the update matches")
	require.NotEqual(t, one, two, "each existing token seed gets its own image revision")
}

func TestSchemaEnsure_networkAddressSetsInResourcesView(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	db, err := sqlite.Open(tmpDir)
	require.NoError(t, err)

	err = dbschema.SetupVersion(db.DB, 47)
	require.NoError(t, err)

	_, err = db.Exec(`
INSERT INTO clusters (id, uuid, name, connection_url, status, last_updated, channel_id) VALUES
  (1, 'b32d0079-c48b-4957-b1cb-bef54125c861', 'one', '', 'ready', '2025-03-12 10:57:43+00:00', 1);
INSERT INTO network_address_sets (uuid, cluster_id, project_name, name, object, last_updated) VALUES
  ('0d2a1b0c-54f3-4f0d-9c1e-1f2a3b4c5d6e', 1, 'default', 'set', '{}', '2025-03-12 10:57:43+00:00');
`)
	require.NoError(t, err)

	const countStmt = `SELECT count(*) FROM resources WHERE kind = 'network_address_set'`

	var count int
	err = db.QueryRow(countStmt).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 0, count, "the resources view has no network address sets before v48")

	_, err = dbschema.EnsureLocal(context.Background(), db.DB, tmpDir, dbschema.Updates(), dbschema.FreshSchema())
	require.NoError(t, err)

	err = db.QueryRow(countStmt).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 1, count, "the resources view has the network address sets from v48 onwards")
}

func TestSchemaEnsure_networkChildrenProjectInResourcesView(t *testing.T) {
	t.Parallel()

	tests := []struct {
		kind  string
		table string
	}{
		{
			kind:  "network_forward",
			table: "network_forwards",
		},
		{
			kind:  "network_load_balancer",
			table: "network_load_balancers",
		},
		{
			kind:  "network_peer",
			table: "network_peers",
		},
	}

	for _, tc := range tests {
		t.Run(tc.kind, func(t *testing.T) {
			t.Parallel()

			// Setup
			tmpDir := t.TempDir()
			db, err := sqlite.Open(tmpDir)
			require.NoError(t, err)

			err = dbschema.SetupVersion(db.DB, 48)
			require.NoError(t, err)

			_, err = db.Exec(`
INSERT INTO clusters (id, uuid, name, connection_url, status, last_updated, channel_id) VALUES
  (1, 'b32d0079-c48b-4957-b1cb-bef54125c861', 'one', '', 'ready', '2025-03-12 10:57:43+00:00', 1),
  (2, 'b32d0079-c48b-4957-b1cb-bef54125c862', 'two', '', 'ready', '2025-03-12 10:57:43+00:00', 1);
INSERT INTO networks (uuid, cluster_id, project_name, name, object, last_updated) VALUES
  ('0d2a1b0c-54f3-4f0d-9c1e-1f2a3b4c5d61', 1, 'default', 'ovn0', '{}', '2025-03-12 10:57:43+00:00'),
  ('0d2a1b0c-54f3-4f0d-9c1e-1f2a3b4c5d62', 2, 'tenant', 'ovn0', '{}', '2025-03-12 10:57:43+00:00');
INSERT INTO ` + tc.table + ` (uuid, cluster_id, project_name, network_name, name, object, last_updated) VALUES
  ('0d2a1b0c-54f3-4f0d-9c1e-1f2a3b4c5d63', 1, 'default', 'ovn0', 'child', '{}', '2025-03-12 10:57:43+00:00');
`)
			require.NoError(t, err)

			const projectsStmt = `SELECT group_concat(project_name) FROM (SELECT project_name FROM resources WHERE kind = ? ORDER BY project_name)`

			var projects string
			err = db.QueryRow(projectsStmt, tc.kind).Scan(&projects)
			require.NoError(t, err)
			require.Equal(t, "default,tenant", projects, "before v49, the view also returns the projects of networks with the same name")

			// Run test
			_, err = dbschema.EnsureLocal(t.Context(), db.DB, tmpDir, dbschema.Updates(), dbschema.FreshSchema())

			// Assert
			require.NoError(t, err)

			err = db.QueryRow(projectsStmt, tc.kind).Scan(&projects)
			require.NoError(t, err)
			require.Equal(t, "default", projects, "from v49 onwards, the view returns only the own project")
		})
	}
}

func TestSchemaEnsure_resourcesViewMatchesFreshSchema(t *testing.T) {
	t.Parallel()

	// Setup
	const viewStmt = `SELECT sql FROM sqlite_master WHERE type = 'view' AND name = 'resources'`

	freshDir := t.TempDir()
	freshDB, err := sqlite.Open(freshDir)
	require.NoError(t, err)

	updatedDir := t.TempDir()
	updatedDB, err := sqlite.Open(updatedDir)
	require.NoError(t, err)

	err = dbschema.SetupVersion(updatedDB.DB, 1)
	require.NoError(t, err)

	// Run test
	_, err = dbschema.EnsureLocal(t.Context(), freshDB.DB, freshDir, dbschema.Updates(), dbschema.FreshSchema())
	require.NoError(t, err)

	_, err = dbschema.EnsureLocal(t.Context(), updatedDB.DB, updatedDir, dbschema.Updates(), dbschema.FreshSchema())
	require.NoError(t, err)

	// Assert
	var fresh, updated string
	err = freshDB.QueryRow(viewStmt).Scan(&fresh)
	require.NoError(t, err)

	err = updatedDB.QueryRow(viewStmt).Scan(&updated)
	require.NoError(t, err)

	require.Equal(t, strings.Fields(fresh), strings.Fields(updated), "the updates and the fresh schema create the same resources view")
}

func TestSchemaEnsure_patchFile(t *testing.T) {
	t.Parallel()

	tmpDir := databaseDir(t)
	db, err := sqlite.Open(tmpDir)
	require.NoError(t, err)

	_, _, err = dbschema.EnsureGlobal(t.Context(), db.DB, "", tmpDir)
	require.NoError(t, err)

	patchFile := filepath.Join(tmpDir, "patch.global.sql")

	// A failing patch is kept, so it is applied again on the next start.
	err = os.WriteFile(patchFile, []byte("INSERT INTO channels (name, description) VALUES ('patched', '');\nINSERT INTO missing VALUES (1);\n"), 0o600)
	require.NoError(t, err)

	_, _, err = dbschema.EnsureGlobal(t.Context(), db.DB, "", tmpDir)
	require.Error(t, err)
	require.FileExists(t, patchFile)

	// A committed patch is removed.
	err = os.WriteFile(patchFile, []byte("INSERT INTO channels (name, description) VALUES ('patched', '');\n"), 0o600)
	require.NoError(t, err)

	_, _, err = dbschema.EnsureGlobal(t.Context(), db.DB, "", tmpDir)
	require.NoError(t, err)
	require.NoFileExists(t, patchFile)

	var count int
	err = db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM channels WHERE name = 'patched'`).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

func TestEnsureGlobal_migrateFromStandalone(t *testing.T) {
	t.Parallel()

	// More rows than fit in one transaction of the import, and more than cowsql handles in a single Exec.
	const rows = 2*dbschema.CopyRowsPerTx + 1

	backends := []struct {
		name string
		open func(t *testing.T, dir string) *sql.DB
	}{
		{
			name: "sqlite",
			open: func(t *testing.T, dir string) *sql.DB {
				t.Helper()

				db, err := sqlite.Open(dir)
				require.NoError(t, err)
				t.Cleanup(func() { _ = db.Close() })

				return db.DB
			},
		},
		{
			name: "cowsql",
			open: cowsqltest.OpenEmpty,
		},
	}

	tests := []struct {
		name    string
		prepare func(t *testing.T, db *sql.DB)
	}{
		{
			name:    "empty global database",
			prepare: func(t *testing.T, db *sql.DB) { t.Helper() },
		},
		{
			name: "interrupted import",
			prepare: func(t *testing.T, db *sql.DB) {
				t.Helper()

				_, err := db.ExecContext(t.Context(), `
CREATE TABLE updates (id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL, uuid TEXT NOT NULL, UNIQUE (uuid));
INSERT INTO updates (uuid) VALUES ('uuid-1'), ('uuid-2');
`)
				require.NoError(t, err)
			},
		},
	}

	for _, backend := range backends {
		for _, tc := range tests {
			t.Run(backend.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				// Setup
				varDir := t.TempDir()

				standalone, err := sqlite.Open(varDir)
				require.NoError(t, err)

				// The schema version of Operations Center v0.10.1, before the clustering.
				err = dbschema.SetupVersion(standalone.DB, 43)
				require.NoError(t, err)

				// The deleted last row keeps the AUTOINCREMENT counter above the highest id.
				_, err = standalone.ExecContext(t.Context(), `
WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM seq WHERE i < ?)
INSERT INTO updates (uuid, origin, version, published_at, severity, upstream_channels, files)
  SELECT 'uuid-' || i, 'origin', i, '2025-03-12 10:57:43+00:00', 'none', '', '' FROM seq;
DELETE FROM updates WHERE id = ?;
`, rows, rows)
				require.NoError(t, err)

				var wantSeq int
				err = standalone.QueryRowContext(t.Context(), `SELECT seq FROM sqlite_sequence WHERE name = 'updates'`).Scan(&wantSeq)
				require.NoError(t, err)
				require.NoError(t, standalone.Close())

				// The global database of each start is new, in a database directory of the var dir.
				dir := filepath.Join(varDir, "database")
				require.NoError(t, os.Mkdir(dir, 0o700))

				db := backend.open(t, dir)
				tc.prepare(t, db)

				// Run test
				_, _, err = dbschema.EnsureGlobal(t.Context(), db, "", dir)
				require.NoError(t, err)

				// Assert
				var member string
				err = db.QueryRowContext(t.Context(), `SELECT name || '@' || address FROM cluster_members WHERE id = 1`).Scan(&member)
				require.NoError(t, err)
				require.Equal(t, "none@0.0.0.0", member, "expect the standalone member to exist from the start")

				var violations int
				err = db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&violations)
				require.NoError(t, err)
				require.Zero(t, violations, "expect the migrated rows to reference the standalone member")

				var count, uuids int
				err = db.QueryRowContext(t.Context(), `SELECT COUNT(*), COUNT(DISTINCT uuid) FROM updates`).Scan(&count, &uuids)
				require.NoError(t, err)
				require.Equal(t, rows-1, count, "expect all rows to be imported")
				require.Equal(t, rows-1, uuids, "expect no duplicated rows")

				var seq int
				err = db.QueryRowContext(t.Context(), `SELECT seq FROM sqlite_sequence WHERE name = 'updates'`).Scan(&seq)
				require.NoError(t, err)
				require.Equal(t, wantSeq, seq, "expect the AUTOINCREMENT counter of the standalone database")

				require.NoFileExists(t, filepath.Join(varDir, "local.db"), "expect the standalone database to be renamed")
				require.FileExists(t, filepath.Join(varDir, "local.db.migrated"), "expect the standalone database to be kept")

				// The global database of a member removed from the cluster starts empty.
				removedDir := filepath.Join(varDir, "database-removed")
				require.NoError(t, os.Mkdir(removedDir, 0o700))

				removedDB := backend.open(t, removedDir)

				_, _, err = dbschema.EnsureGlobal(t.Context(), removedDB, "10.0.0.1:8443", removedDir)
				require.NoError(t, err)

				err = removedDB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM updates`).Scan(&count)
				require.NoError(t, err)
				require.Zero(t, count, "expect the renamed standalone database not to be imported again")
			})
		}
	}
}

func TestEnsureGlobal_removedFirstMember(t *testing.T) {
	t.Parallel()

	dir := databaseDir(t)
	db, err := sqlite.Open(dir)
	require.NoError(t, err)

	_, _, err = dbschema.EnsureGlobal(t.Context(), db.DB, "", dir)
	require.NoError(t, err)

	// The first member bootstraps the cluster, a second one joins and the first one is removed.
	_, err = db.ExecContext(t.Context(), `
UPDATE cluster_members SET name = 'm1', address = '10.0.0.1:8443' WHERE id = 1;
INSERT INTO cluster_members (name, address, schema, description)
  SELECT 'm2', '10.0.0.2:8443', schema, '' FROM cluster_members WHERE id = 1;
DELETE FROM cluster_members WHERE id = 1;
`)
	require.NoError(t, err)

	_, _, err = dbschema.EnsureGlobal(t.Context(), db.DB, "10.0.0.2:8443", dir)
	require.NoError(t, err)

	var names string
	err = db.QueryRowContext(t.Context(), `SELECT group_concat(name) FROM cluster_members`).Scan(&names)
	require.NoError(t, err)
	require.Equal(t, "m2", names)
}

// databaseDir returns a new database directory inside a var dir without a database of an older release.
func databaseDir(t *testing.T) string {
	t.Helper()

	dir := filepath.Join(t.TempDir(), "database")
	require.NoError(t, os.Mkdir(dir, 0o700))

	return dir
}

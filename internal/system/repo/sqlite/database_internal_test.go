package sqlite

import (
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/sql/cowsql/cowsqltest"
	dbdriver "github.com/FuturFusion/operations-center/internal/sql/sqlite"
	"github.com/FuturFusion/operations-center/internal/system"
)

func TestInventoryTables(t *testing.T) {
	t.Parallel()

	content, err := os.ReadFile("../../../../generate-inventory.yaml")
	require.NoError(t, err)

	matches := regexp.MustCompile(`(?m)^([a-z_]+):`).FindAllStringSubmatch(string(content), -1)
	tables := make([]string, 0, len(matches))
	for _, match := range matches {
		tables = append(tables, match[1]+"s")
	}

	require.ElementsMatch(t, tables, inventoryTables)
}

func TestDatabase_SnapshotAndSchemaVersion(t *testing.T) {
	t.Parallel()

	db, dump, err := cowsqltest.OpenWithDump(t)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
	})

	_, err = db.ExecContext(t.Context(), `INSERT INTO incus_images (member_id, incus_image_source_id, name, description, operating_system, release, architecture, variant, versions, last_updated) VALUES (1, (SELECT id FROM incus_image_sources WHERE name = 'local'), 'os:release:amd64:variant', '', 'os', 'release', 'amd64', 'variant', '{}', CURRENT_TIMESTAMP)`)
	require.NoError(t, err)

	repo := NewDatabase(dump)

	// The images are only part of a snapshot with images.
	for _, withImages := range []bool{true, false} {
		dir := t.TempDir()

		err = repo.Snapshot(t.Context(), dir, system.BackupOptions{Images: withImages})
		require.NoError(t, err)

		snapshot, err := dbdriver.Open(dir)
		require.NoError(t, err)

		var count int

		err = snapshot.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM incus_images`).Scan(&count)
		require.NoError(t, err)
		require.NoError(t, snapshot.Close())
		require.Equal(t, withImages, count == 1)
	}

	snapshotDir := t.TempDir()

	err = repo.Snapshot(t.Context(), snapshotDir, system.BackupOptions{})
	require.NoError(t, err)

	current, latest, err := repo.SchemaVersion(t.Context(), snapshotDir)
	require.NoError(t, err)
	require.Positive(t, current)
	require.Equal(t, latest, current)

	standalone, err := repo.IsStandalone(t.Context(), snapshotDir)
	require.NoError(t, err)
	require.True(t, standalone)

	// A directory without database reports schema version 0.
	current, _, err = repo.SchemaVersion(t.Context(), t.TempDir())
	require.NoError(t, err)
	require.Zero(t, current)
}

func TestDatabase_SnapshotOfClusterIsStandalone(t *testing.T) {
	t.Parallel()

	db, dump, err := cowsqltest.OpenWithDump(t)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
	})

	var sharedConfigs int

	err = db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM config WHERE node_id IS NULL`).Scan(&sharedConfigs)
	require.NoError(t, err)

	for _, stmt := range []string{
		`UPDATE cluster_members SET name = 'm1', address = '192.0.2.1:8443' WHERE id = 1`,
		`INSERT INTO cluster_members (id, name, address, schema, description) VALUES (2, 'm2', '192.0.2.2:8443', 1, ''), (3, 'm3', '192.0.2.3:8443', 1, '')`,
		`INSERT INTO config (node_id, data) VALUES (2, '{}')`,
		`INSERT INTO cluster_join_tokens (server_name, secret, cluster_fingerprint, cluster_addresses, expiration_date) VALUES ('m4', 'secret', 'fp', '[]', CURRENT_TIMESTAMP)`,
		`INSERT INTO incus_images (member_id, name, description, operating_system, release, architecture, variant, versions, last_updated) VALUES (3, 'os:release:amd64:variant', '', 'os', 'release', 'amd64', 'variant', '{}', CURRENT_TIMESTAMP)`,
		`INSERT INTO servers (name, type, connection_url, certificate, status, hardware_data, os_data, last_updated, channel_id) SELECT name, type, 'https://' || name, 'cert ' || name, 'ready', '{}', '{}', CURRENT_TIMESTAMP, (SELECT MIN(id) FROM channels) FROM (SELECT 'm1' AS name, 'operations-center' AS type UNION ALL SELECT 'm2', 'operations-center' UNION ALL SELECT 'incus01', 'incus')`,
	} {
		_, err = db.ExecContext(t.Context(), stmt)
		require.NoError(t, err, stmt)
	}

	repo := NewDatabase(dump)
	dir := t.TempDir()

	err = repo.Snapshot(t.Context(), dir, system.BackupOptions{Images: true})
	require.NoError(t, err)

	standalone, err := repo.IsStandalone(t.Context(), dir)
	require.NoError(t, err)
	require.True(t, standalone, "Expect the snapshot of a cluster to be the one of a standalone server")

	snapshot, err := dbdriver.Open(dir)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = snapshot.Close()
	})

	counts := map[string]int{
		`SELECT COUNT(*) FROM incus_images WHERE member_id = 1`:         1,
		`SELECT COUNT(*) FROM cluster_join_tokens`:                      0,
		`SELECT COUNT(*) FROM config WHERE node_id IS NOT NULL`:         0,
		`SELECT COUNT(*) FROM config WHERE node_id IS NULL`:             sharedConfigs,
		`SELECT COUNT(*) FROM servers WHERE type = 'operations-center'`: 0,
		`SELECT COUNT(*) FROM servers WHERE type = 'incus'`:             1,
	}

	for query, want := range counts {
		var count int

		err = snapshot.QueryRowContext(t.Context(), query).Scan(&count)
		require.NoError(t, err, query)
		require.Equal(t, want, count, query)
	}
}

package sqlite_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/image"
	"github.com/FuturFusion/operations-center/internal/image/repo/sqlite"
	"github.com/FuturFusion/operations-center/internal/sql/cowsql/cowsqltest"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
)

func TestStatistics_Get(t *testing.T) {
	t.Parallel()

	// Setup
	db, err := cowsqltest.Open(t)
	require.NoError(t, err)

	t.Cleanup(func() {
		require.NoError(t, db.Close())
	})

	for _, stmt := range []string{
		`INSERT INTO cluster_members (id, name, description, address, schema) VALUES (100, 'm', '', 'm:8443', 1)`,
		`INSERT INTO incus_image_sources (id, name, url, filter_expression, last_updated) VALUES (1, 'used', 'https://used', 'true', '2026-01-01'), (2, 'unused', 'https://unused', 'true', '2026-01-01')`,
		`INSERT INTO incus_images (name, description, operating_system, release, architecture, variant, versions, last_updated, incus_image_source_id, member_id) VALUES
			('a', '', 'a', '1', 'amd64', 'default', '{}', '2026-01-01', 1, 100),
			('b', '', 'b', '1', 'amd64', 'default', '{}', '2026-01-01', 1, 100),
			('c', '', 'c', '1', 'amd64', 'default', '{}', '2026-01-01', NULL, 100)`,
	} {
		_, err = db.ExecContext(t.Context(), stmt)
		require.NoError(t, err, stmt)
	}

	// Run test
	got, err := sqlite.NewStatistics(transaction.Enable(db)).Get(t.Context())

	// Assert
	require.NoError(t, err)
	require.Equal(t, image.Statistics{
		Images:  map[string]int{"used": 2, "": 1},
		Sources: 2,
	}, got)
}

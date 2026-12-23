package sqlite_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/inventory"
	inventorySqlite "github.com/FuturFusion/operations-center/internal/inventory/repo/sqlite"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/sqlite/entities"
	"github.com/FuturFusion/operations-center/internal/sql/cowsql/cowsqltest"
	"github.com/FuturFusion/operations-center/internal/sql/dbschema/seed"
	"github.com/FuturFusion/operations-center/internal/sql/sqlite/query"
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

	tx := transaction.Enable(db)
	stmts, err := entities.PrepareStmts(tx.(transaction.Preparer), false)
	require.NoError(t, err)

	ctx := entities.WithPreparedStmts(t.Context(), stmts)

	require.NoError(t, seed.DB(ctx, db.DB, seed.Config{}))

	// Every table with an object of a cluster is an inventory resource. A new
	// inventory table without statistics fails the test.
	var tables []string
	err = query.Scan(ctx, db.DB, `
SELECT sqlite_master.name FROM sqlite_master
  WHERE type = 'table'
  AND EXISTS (SELECT 1 FROM pragma_table_info(sqlite_master.name) WHERE name = 'object')
  AND EXISTS (SELECT 1 FROM pragma_table_info(sqlite_master.name) WHERE name = 'cluster_id')`, func(scan func(dest ...any) error) error {
		var table string

		err := scan(&table)
		tables = append(tables, table)

		return err
	})
	require.NoError(t, err)
	require.NotEmpty(t, tables)

	want := inventory.Statistics{}
	for _, table := range tables {
		err = query.Scan(ctx, db.DB, fmt.Sprintf(`SELECT clusters.name, COUNT(*) FROM %[1]s JOIN clusters ON clusters.id = %[1]s.cluster_id GROUP BY clusters.name`, table), func(scan func(dest ...any) error) error {
			// The resource type is the singular of the table name.
			key := inventory.StatisticsKey{Type: table[:len(table)-1]}
			var count int

			err := scan(&key.Cluster, &count)
			want[key] = count

			return err
		})
		require.NoError(t, err)
	}

	require.Len(t, want, 2*len(tables), "the seed creates resources of all types in both clusters")

	// Run test
	got, err := inventorySqlite.NewStatistics(tx).Get(ctx)

	// Assert
	require.NoError(t, err)
	require.Equal(t, want, got)
}

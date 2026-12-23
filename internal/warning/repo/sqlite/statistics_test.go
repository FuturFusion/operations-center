package sqlite_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/sql/cowsql/cowsqltest"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/warning"
	"github.com/FuturFusion/operations-center/internal/warning/repo/sqlite"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestStatistics_Get(t *testing.T) {
	t.Parallel()

	// Setup
	db, err := cowsqltest.Open(t)
	require.NoError(t, err)

	t.Cleanup(func() {
		require.NoError(t, db.Close())
	})

	_, err = db.ExecContext(t.Context(), `INSERT INTO warnings (uuid, type, scope, entity_type, entity, status, messages, count, first_occurrence, last_occurrence, last_updated) VALUES
		('a', 'Server unreachable', 's', 'server', 'one', 'new', '[]', 7, '2026-01-01', '2026-01-01', '2026-01-01'),
		('b', 'Server unreachable', 's', 'server', 'two', 'new', '[]', 1, '2026-01-01', '2026-01-01', '2026-01-01'),
		('c', 'Server unreachable', 's', 'server', 'three', 'acknowledged', '[]', 1, '2026-01-01', '2026-01-01', '2026-01-01'),
		('d', 'Certificate invalid', 's', 'server', 'one', 'new', '[]', 1, '2026-01-01', '2026-01-01', '2026-01-01')`)
	require.NoError(t, err)

	// Run test
	got, err := sqlite.NewStatistics(transaction.Enable(db)).Get(t.Context())

	// Assert
	require.NoError(t, err)
	require.Equal(t, warning.Statistics{
		{Type: api.WarningTypeUnreachable, Status: api.WarningStatusNew}:          2,
		{Type: api.WarningTypeUnreachable, Status: api.WarningStatusAcknowledged}: 1,
		{Type: api.WarningTypeCertificateInvalid, Status: api.WarningStatusNew}:   1,
	}, got)
}

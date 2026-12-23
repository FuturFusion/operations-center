package sqlite

import (
	"context"
	"fmt"

	"github.com/FuturFusion/operations-center/internal/sql/sqlite"
	"github.com/FuturFusion/operations-center/internal/sql/sqlite/query"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/warning"
)

type statistics struct {
	db sqlite.DBTX
}

var _ warning.StatisticsRepo = &statistics{}

func NewStatistics(db sqlite.DBTX) *statistics {
	return &statistics{
		db: db,
	}
}

func (s statistics) Get(ctx context.Context) (warning.Statistics, error) {
	return transaction.DoAndReturn(ctx, func(ctx context.Context) (warning.Statistics, error) {
		stats := warning.Statistics{}

		err := query.Scan(ctx, transaction.GetDBTX(ctx, s.db), `SELECT type, status, COUNT(*) FROM warnings GROUP BY type, status`, func(scan func(dest ...any) error) error {
			var key warning.StatisticsKey
			var count int

			err := scan(&key.Type, &key.Status, &count)
			stats[key] = count

			return err
		})
		if err != nil {
			return nil, fmt.Errorf("Failed to count warnings: %w", sqlite.MapErr(err))
		}

		return stats, nil
	})
}

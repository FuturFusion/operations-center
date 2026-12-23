package sqlite

import (
	"context"
	"fmt"

	"github.com/FuturFusion/operations-center/internal/image"
	"github.com/FuturFusion/operations-center/internal/sql/sqlite"
	"github.com/FuturFusion/operations-center/internal/sql/sqlite/query"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
)

type statistics struct {
	db sqlite.DBTX
}

var _ image.StatisticsRepo = &statistics{}

func NewStatistics(db sqlite.DBTX) *statistics {
	return &statistics{
		db: db,
	}
}

func (s statistics) Get(ctx context.Context) (image.Statistics, error) {
	return transaction.DoAndReturn(ctx, func(ctx context.Context) (image.Statistics, error) {
		stats := image.Statistics{
			Images: map[string]int{},
		}

		err := query.Scan(ctx, transaction.GetDBTX(ctx, s.db), `
SELECT COALESCE(incus_image_sources.name, '') AS source, COUNT(*)
  FROM incus_images
  LEFT JOIN incus_image_sources ON incus_image_sources.id = incus_images.incus_image_source_id
  GROUP BY source`, func(scan func(dest ...any) error) error {
			var source string
			var count int

			err := scan(&source, &count)
			stats.Images[source] = count

			return err
		})
		if err != nil {
			return image.Statistics{}, fmt.Errorf("Failed to count images: %w", sqlite.MapErr(err))
		}

		err = transaction.GetDBTX(ctx, s.db).QueryRowContext(ctx, `SELECT COUNT(*) FROM incus_image_sources`).Scan(&stats.Sources)
		if err != nil {
			return image.Statistics{}, fmt.Errorf("Failed to count image sources: %w", sqlite.MapErr(err))
		}

		return stats, nil
	})
}

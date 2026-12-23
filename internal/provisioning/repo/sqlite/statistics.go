package sqlite

import (
	"context"
	"fmt"
	"time"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/sql/sqlite"
	"github.com/FuturFusion/operations-center/internal/sql/sqlite/query"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/shared/api"
)

type statistics struct {
	db sqlite.DBTX
}

var _ provisioning.StatisticsRepo = &statistics{}

func NewStatistics(db sqlite.DBTX) *statistics {
	return &statistics{
		db: db,
	}
}

func (s statistics) Get(ctx context.Context, now time.Time) (provisioning.Statistics, error) {
	return transaction.DoAndReturn(ctx, func(ctx context.Context) (provisioning.Statistics, error) {
		stats := provisioning.Statistics{
			Servers:           map[provisioning.ServerStatisticsKey]int{},
			Clusters:          map[api.ClusterStatus]int{},
			ClusterOperations: map[api.ClusterUpdateInProgress]int{},
			Tokens:            map[provisioning.TokenStatus]int{},
			Updates:           map[api.UpdateStatus]int{},
			ChannelUpdates:    map[provisioning.ChannelUpdateStatisticsKey]int{},
		}

		// Select only the needed columns. The hardware data, the update files and
		// similar columns are large.
		queries := []struct {
			name string
			stmt string
			row  query.Dest
		}{
			{
				name: "servers",
				stmt: `SELECT type, status, COUNT(*) FROM servers GROUP BY type, status`,
				row: func(scan func(dest ...any) error) error {
					var key provisioning.ServerStatisticsKey
					var count int

					err := scan(&key.Type, &key.Status, &count)
					if err != nil {
						return err
					}

					// An empty type is scanned as unknown, so several rows can have the same key.
					stats.Servers[key] += count

					return nil
				},
			},
			{
				name: "servers needing a reboot",
				stmt: `SELECT COUNT(*) FROM servers WHERE json_extract(NULLIF(version_data, ''), '$.os.needs_reboot')`,
				row:  scanInto(&stats.ServersNeedingReboot),
			},
			{
				name: "clusters",
				stmt: `SELECT status, COUNT(*) FROM clusters GROUP BY status`,
				row:  scanCount(stats.Clusters),
			},
			{
				name: "cluster operations",
				stmt: `
SELECT json_extract(NULLIF(update_status, ''), '$.in_progress_status.in_progress') AS operation, COUNT(*)
  FROM clusters
  WHERE operation <> ''
  GROUP BY operation`,
				row: scanCount(stats.ClusterOperations),
			},
			{
				name: "tokens",
				stmt: `SELECT uses_remaining, expire_at FROM tokens`,
				row: func(scan func(dest ...any) error) error {
					var token provisioning.Token

					err := scan(&token.UsesRemaining, &token.ExpireAt)
					if err != nil {
						return err
					}

					stats.Tokens[token.Status(now)]++

					return nil
				},
			},
			{
				name: "updates",
				stmt: `SELECT status, COUNT(*) FROM updates GROUP BY status`,
				row:  scanCount(stats.Updates),
			},
			{
				name: "channel updates",
				stmt: `
SELECT channels.name, updates.status, COUNT(*)
  FROM channels_updates
  JOIN channels ON channels.id = channels_updates.channel_id
  JOIN updates ON updates.id = channels_updates.update_id
  GROUP BY channels.name, updates.status`,
				row: func(scan func(dest ...any) error) error {
					var key provisioning.ChannelUpdateStatisticsKey
					var count int

					err := scan(&key.Channel, &key.Status, &count)
					if err != nil {
						return err
					}

					// An empty status is scanned as unknown, so several rows can have the same key.
					stats.ChannelUpdates[key] += count

					return nil
				},
			},
			{
				name: "channels",
				stmt: `SELECT COUNT(*) FROM channels`,
				row:  scanInto(&stats.Channels),
			},
			{
				name: "token seeds",
				stmt: `SELECT COUNT(*) FROM tokens_seeds`,
				row:  scanInto(&stats.TokenSeeds),
			},
			{
				name: "cluster templates",
				stmt: `SELECT COUNT(*) FROM cluster_templates`,
				row:  scanInto(&stats.ClusterTemplates),
			},
			{
				name: "cluster artifacts",
				stmt: `SELECT COUNT(*) FROM cluster_artifacts`,
				row:  scanInto(&stats.ClusterArtifacts),
			},
		}

		for _, q := range queries {
			err := query.Scan(ctx, transaction.GetDBTX(ctx, s.db), q.stmt, q.row)
			if err != nil {
				return provisioning.Statistics{}, fmt.Errorf("Failed to count %s: %w", q.name, sqlite.MapErr(err))
			}
		}

		return stats, nil
	})
}

// scanInto stores the count of a query with a single row in count.
func scanInto(count *int) query.Dest {
	return func(scan func(dest ...any) error) error {
		return scan(count)
	}
}

// scanCount adds up the counts, because several stored values can be scanned as the same key.
func scanCount[K ~string](counts map[K]int) query.Dest {
	return func(scan func(dest ...any) error) error {
		var key K
		var count int

		err := scan(&key, &count)
		if err != nil {
			return err
		}

		counts[key] += count

		return nil
	}
}

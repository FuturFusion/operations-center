package sqlite

import (
	"context"
	"fmt"
	"strings"

	"github.com/FuturFusion/operations-center/internal/inventory"
	"github.com/FuturFusion/operations-center/internal/sql/sqlite"
	"github.com/FuturFusion/operations-center/internal/sql/sqlite/query"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
)

// resourceTables maps the resource types to their tables.
var resourceTables = []struct {
	resourceType string
	table        string
}{
	{resourceType: "image", table: "images"},
	{resourceType: "instance", table: "instances"},
	{resourceType: "network", table: "networks"},
	{resourceType: "network_acl", table: "network_acls"},
	{resourceType: "network_address_set", table: "network_address_sets"},
	{resourceType: "network_forward", table: "network_forwards"},
	{resourceType: "network_integration", table: "network_integrations"},
	{resourceType: "network_load_balancer", table: "network_load_balancers"},
	{resourceType: "network_peer", table: "network_peers"},
	{resourceType: "network_zone", table: "network_zones"},
	{resourceType: "profile", table: "profiles"},
	{resourceType: "project", table: "projects"},
	{resourceType: "storage_bucket", table: "storage_buckets"},
	{resourceType: "storage_pool", table: "storage_pools"},
	{resourceType: "storage_volume", table: "storage_volumes"},
}

type statistics struct {
	db sqlite.DBTX
}

var _ inventory.StatisticsRepo = &statistics{}

func NewStatistics(db sqlite.DBTX) *statistics {
	return &statistics{
		db: db,
	}
}

func (s statistics) Get(ctx context.Context) (inventory.Statistics, error) {
	// Do not use the view resources. It reads and compares the complete objects.
	counts := make([]string, 0, len(resourceTables))
	for _, r := range resourceTables {
		counts = append(counts, fmt.Sprintf(`SELECT '%s' AS type, cluster_id, COUNT(*) AS count FROM %s GROUP BY cluster_id`, r.resourceType, r.table))
	}

	stmt := `
SELECT clusters.name, counts.type, counts.count
  FROM (` + strings.Join(counts, " UNION ALL ") + `) AS counts
  JOIN clusters ON clusters.id = counts.cluster_id`

	return transaction.DoAndReturn(ctx, func(ctx context.Context) (inventory.Statistics, error) {
		stats := inventory.Statistics{}

		err := query.Scan(ctx, transaction.GetDBTX(ctx, s.db), stmt, func(scan func(dest ...any) error) error {
			var key inventory.StatisticsKey
			var count int

			err := scan(&key.Cluster, &key.Type, &count)
			stats[key] = count

			return err
		})
		if err != nil {
			return nil, fmt.Errorf("Failed to count inventory objects: %w", sqlite.MapErr(err))
		}

		return stats, nil
	})
}

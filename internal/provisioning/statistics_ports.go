package provisioning

import (
	"context"
	"time"
)

// StatisticsService counts the provisioning entities.
type StatisticsService interface {
	// Get returns the statistics. Groups with a fixed set of keys, for example
	// the servers by type and status, contain all keys.
	Get(ctx context.Context) (Statistics, error)
}

// StatisticsRepo counts the stored provisioning entities.
type StatisticsRepo interface {
	// Get returns the statistics at now. Groups without entities are missing.
	Get(ctx context.Context, now time.Time) (Statistics, error)
}

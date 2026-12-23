package inventory

import (
	"context"
)

// StatisticsService counts the inventory objects.
type StatisticsService interface {
	Get(ctx context.Context) (Statistics, error)
}

// StatisticsRepo counts the stored inventory objects.
type StatisticsRepo interface {
	Get(ctx context.Context) (Statistics, error)
}

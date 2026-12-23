package warning

import (
	"context"
)

// StatisticsService counts the warnings.
type StatisticsService interface {
	Get(ctx context.Context) (Statistics, error)
}

// StatisticsRepo counts the stored warnings.
type StatisticsRepo interface {
	Get(ctx context.Context) (Statistics, error)
}

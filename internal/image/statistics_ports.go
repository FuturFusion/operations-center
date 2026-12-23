package image

import (
	"context"
)

// StatisticsService counts the Incus images and image sources.
type StatisticsService interface {
	Get(ctx context.Context) (Statistics, error)
}

// StatisticsRepo counts the stored Incus images and image sources.
type StatisticsRepo interface {
	Get(ctx context.Context) (Statistics, error)
}

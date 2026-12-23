package image

import (
	"context"
)

type IncusImageSourceService interface {
	Create(ctx context.Context, source IncusImageSource) (IncusImageSource, error)
	GetAll(ctx context.Context) (IncusImageSources, error)
	GetAllNames(ctx context.Context) ([]string, error)
	GetByName(ctx context.Context, name string) (*IncusImageSource, error)
	Update(ctx context.Context, source IncusImageSource) error
	DeleteByName(ctx context.Context, name string) error
	// RefreshAll refreshes all sources. It skips a source with a running refresh
	// and returns the names of the skipped sources. If sources fail, err joins one
	// error for each of them. If ctx is done, RefreshAll stops and err also joins
	// the context error. If loading the sources fails, err is not a joined error.
	RefreshAll(ctx context.Context) (skippedSources []string, err error)
	RefreshByName(ctx context.Context, name string) error
}

type IncusImageSourceRepo interface {
	Create(ctx context.Context, source IncusImageSource) (int64, error)
	GetAll(ctx context.Context) (IncusImageSources, error)
	GetAllNames(ctx context.Context) ([]string, error)
	GetByName(ctx context.Context, name string) (*IncusImageSource, error)
	Update(ctx context.Context, source IncusImageSource) error
	DeleteByName(ctx context.Context, name string) error
}

type IncusImageSourcePort interface {
	ValidateFilterExpression(ctx context.Context, filterExpression string) error
	// RefreshFromSource refreshes the images of source.
	// It returns ErrRefreshRunning if a refresh of source is already running.
	RefreshFromSource(ctx context.Context, source IncusImageSource) error
	DeleteBySource(ctx context.Context, sourceName string) error
}

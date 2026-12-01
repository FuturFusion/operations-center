package image

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/shared/api"
)

type incusSourceService struct {
	repo             IncusImageSourceRepo
	incusImageSource IncusImageSourcePort
}

var _ IncusImageSourceService = &incusSourceService{}

func NewIncusSource(repo IncusImageSourceRepo, incusImageSource IncusImageSourcePort) *incusSourceService {
	sourceSvc := &incusSourceService{
		repo:             repo,
		incusImageSource: incusImageSource,
	}

	return sourceSvc
}

func (s *incusSourceService) Create(ctx context.Context, newSource IncusImageSource) (IncusImageSource, error) {
	err := newSource.Validate(ctx, s.incusImageSource)
	if err != nil {
		return IncusImageSource{}, fmt.Errorf("Validation failed for new image source: %w", err)
	}

	newSource.ID, err = s.repo.Create(ctx, newSource)
	if err != nil {
		return IncusImageSource{}, fmt.Errorf("Failed to create image source: %w", err)
	}

	return newSource, nil
}

func (s *incusSourceService) GetAll(ctx context.Context) (IncusImageSources, error) {
	sources, err := s.repo.GetAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("Failed to get image sources: %w", err)
	}

	return sources, nil
}

func (s *incusSourceService) GetAllNames(ctx context.Context) ([]string, error) {
	names, err := s.repo.GetAllNames(ctx)
	if err != nil {
		return nil, fmt.Errorf("Failed to get image source names: %w", err)
	}

	return names, nil
}

func (s *incusSourceService) GetByName(ctx context.Context, name string) (*IncusImageSource, error) {
	if name == "" {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Image source name cannot be empty")
	}

	source, err := s.repo.GetByName(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("Failed to get image source %q: %w", name, err)
	}

	return source, nil
}

func (s *incusSourceService) Update(ctx context.Context, newSource IncusImageSource) error {
	if newSource.Name == api.IncusImageSourceLocal {
		return errLocalSourceReadOnly()
	}

	err := newSource.Validate(ctx, s.incusImageSource)
	if err != nil {
		return fmt.Errorf("Validation failed for image source: %w", err)
	}

	return s.repo.Update(ctx, newSource)
}

func (s *incusSourceService) DeleteByName(ctx context.Context, name string) error {
	if name == "" {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Image source name cannot be empty")
	}

	if name == api.IncusImageSourceLocal {
		return errLocalSourceReadOnly()
	}

	err := transaction.Do(ctx, func(ctx context.Context) error {
		err := s.incusImageSource.DeleteBySource(ctx, name)
		if err != nil {
			return err
		}

		err = s.repo.DeleteByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to delete image source %q: %w", name, err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	return nil
}

func (s *incusSourceService) RefreshByName(ctx context.Context, name string) error {
	if name == api.IncusImageSourceLocal {
		return errLocalSourceReadOnly()
	}

	source, err := s.repo.GetByName(ctx, name)
	if err != nil {
		return fmt.Errorf("Sync sources failed to sources: %w", err)
	}

	err = s.incusImageSource.RefreshFromSource(ctx, *source)
	if err != nil {
		return fmt.Errorf("Sync source %q failed: %w", source.Name, err)
	}

	return nil
}

func (s *incusSourceService) RefreshAll(ctx context.Context) ([]string, error) {
	sources, err := s.repo.GetAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("Sync sources failed to sources: %w", err)
	}

	var skippedSources []string
	// A failing source must not block the refresh of the other sources.
	var errs []error
	for _, source := range sources {
		if source.Name == api.IncusImageSourceLocal {
			continue
		}

		err = s.incusImageSource.RefreshFromSource(ctx, source)
		if errors.Is(err, ErrRefreshRunning) {
			slog.InfoContext(ctx, "Skipping the image source with a running refresh", slog.String("source", source.Name))
			skippedSources = append(skippedSources, source.Name)
			continue
		}

		if err != nil {
			errs = append(errs, fmt.Errorf("Sync source %q failed: %w", source.Name, err))
		}
	}

	return skippedSources, errors.Join(errs...)
}

func errLocalSourceReadOnly() error {
	return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Image source %q holds the manually uploaded images and can not be changed", api.IncusImageSourceLocal)
}

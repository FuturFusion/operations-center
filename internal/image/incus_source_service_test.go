package image_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/image"
	"github.com/FuturFusion/operations-center/internal/image/mock"
	repoMock "github.com/FuturFusion/operations-center/internal/image/repo/mock"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
)

func TestSourceService_Create(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                   string
		source                 image.IncusImageSource
		repoCreateTokenSeedErr error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success",
			source: image.IncusImageSource{
				Name:             "one",
				URL:              "https://images.linuxcontainers.org",
				FilterExpression: "true",
			},

			assertErr: require.NoError,
		},
		{
			name: "error - empty name",
			source: image.IncusImageSource{
				Name:             "", // invalid
				URL:              "https://images.linuxcontainers.org",
				FilterExpression: "true",
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr)
			},
		},
		{
			name: "error - repo.Create",
			source: image.IncusImageSource{
				Name:             "one",
				URL:              "https://images.linuxcontainers.org",
				FilterExpression: "true",
			},
			repoCreateTokenSeedErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.IncusImageSourceRepoMock{
				CreateFunc: func(ctx context.Context, source image.IncusImageSource) (int64, error) {
					return 1, tc.repoCreateTokenSeedErr
				},
			}

			incusImageSourcer := &mock.ImageIncusServiceMock{
				ValidateFilterExpressionFunc: func(ctx context.Context, filterExpression string) error {
					return nil
				},
			}

			tokenSvc := image.NewIncusSource(repo, incusImageSourcer)

			// Run test
			_, err := tokenSvc.Create(t.Context(), tc.source)

			// Assert
			tc.assertErr(t, err)
		})
	}
}

func TestSourceService_GetAll(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		repoGetAll    image.IncusImageSources
		repoGetAllErr error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:       "success",
			repoGetAll: image.IncusImageSources{},

			assertErr: require.NoError,
		},
		{
			name:          "error - repo",
			repoGetAllErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.IncusImageSourceRepoMock{
				GetAllFunc: func(ctx context.Context) (image.IncusImageSources, error) {
					return tc.repoGetAll, tc.repoGetAllErr
				},
			}

			imageSvc := image.NewIncusSource(repo, nil)

			// Run test
			images, err := imageSvc.GetAll(t.Context())

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.repoGetAll, images)
		})
	}
}

func TestSourceService_GetAllNames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		repoGetAllNames    []string
		repoGetAllNamesErr error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success",
			repoGetAllNames: []string{
				"one",
				"two",
			},

			assertErr: require.NoError,
		},
		{
			name:               "error - repo",
			repoGetAllNamesErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.IncusImageSourceRepoMock{
				GetAllNamesFunc: func(ctx context.Context) ([]string, error) {
					return tc.repoGetAllNames, tc.repoGetAllNamesErr
				},
			}

			imageSvc := image.NewIncusSource(repo, nil)

			// Run test
			images, err := imageSvc.GetAllNames(t.Context())

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.repoGetAllNames, images)
		})
	}
}

func TestSourceService_GetByName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		nameArg          string
		repoGetByName    *image.IncusImageSource
		repoGetByNameErr error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:          "success",
			nameArg:       "one",
			repoGetByName: &image.IncusImageSource{},

			assertErr: require.NoError,
		},
		{
			name:    "error - empty name",
			nameArg: "", // empty

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Image source name cannot be empty`)
			},
		},
		{
			name:             "error - repo",
			nameArg:          "one",
			repoGetByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.IncusImageSourceRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*image.IncusImageSource, error) {
					return tc.repoGetByName, tc.repoGetByNameErr
				},
			}

			imageSvc := image.NewIncusSource(repo, nil)

			// Run test
			img, err := imageSvc.GetByName(t.Context(), tc.nameArg)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.repoGetByName, img)
		})
	}
}

func TestSourceService_Update(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		incusImage    image.IncusImageSource
		repoUpdateErr error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success",
			incusImage: image.IncusImageSource{
				Name:             "one",
				URL:              "https://images.linuxcontainers.org",
				FilterExpression: "true",
			},

			assertErr: require.NoError,
		},
		{
			name: "error - validation",
			incusImage: image.IncusImageSource{
				Name: "", // empty name
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr)
			},
		},
		{
			name: "error - repo.Update",
			incusImage: image.IncusImageSource{
				Name:             "one",
				URL:              "https://images.linuxcontainers.org",
				FilterExpression: "true",
			},
			repoUpdateErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.IncusImageSourceRepoMock{
				UpdateFunc: func(ctx context.Context, source image.IncusImageSource) error {
					return tc.repoUpdateErr
				},
			}

			incusImageSourcer := &mock.ImageIncusServiceMock{
				ValidateFilterExpressionFunc: func(ctx context.Context, filterExpression string) error {
					return nil
				},
			}

			imageSvc := image.NewIncusSource(repo, incusImageSourcer)

			// Run test
			err := imageSvc.Update(t.Context(), tc.incusImage)

			// Assert
			tc.assertErr(t, err)
		})
	}
}

func TestSourceService_DeleteByName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                          string
		argName                       string
		imageSourcerDeleteBySourceErr error
		repoDeleteByNameErr           error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:    "success",
			argName: "one",

			assertErr: require.NoError,
		},
		{
			name:    "error - invalid name",
			argName: "", // empty name

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted)
				require.ErrorContains(tt, err, `Image source name cannot be empty`)
			},
		},
		{
			name:                          "error - imageSourcer.DeleteBySource",
			argName:                       "one",
			imageSourcerDeleteBySourceErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name:                "error - repo.DeleteByName",
			argName:             "one",
			repoDeleteByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.IncusImageSourceRepoMock{
				DeleteByNameFunc: func(ctx context.Context, name string) error {
					return tc.repoDeleteByNameErr
				},
			}

			incusImageSourcer := &mock.ImageIncusServiceMock{
				DeleteBySourceFunc: func(ctx context.Context, sourceName string) error {
					return tc.imageSourcerDeleteBySourceErr
				},
			}

			imageSvc := image.NewIncusSource(repo, incusImageSourcer)

			// Run test
			err := imageSvc.DeleteByName(t.Context(), tc.argName)

			// Assert
			tc.assertErr(t, err)
		})
	}
}

func TestSourceService_RefreshByName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                             string
		repoGetByName                    image.IncusImageSource
		repoGetByNameErr                 error
		imageSourcerRefreshFromSourceErr error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success",
			repoGetByName: image.IncusImageSource{
				Name: "one",
			},

			assertErr: require.NoError,
		},
		{
			name:             "error - repo.GetByName",
			repoGetByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - imageSourcer.RefreshFromSource",
			repoGetByName: image.IncusImageSource{
				Name: "one",
			},
			imageSourcerRefreshFromSourceErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.IncusImageSourceRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*image.IncusImageSource, error) {
					return &tc.repoGetByName, tc.repoGetByNameErr
				},
			}

			incusImageSourcer := &mock.ImageIncusServiceMock{
				RefreshFromSourceFunc: func(ctx context.Context, source image.IncusImageSource) error {
					return tc.imageSourcerRefreshFromSourceErr
				},
			}

			imageSvc := image.NewIncusSource(repo, incusImageSourcer)

			// Run test
			err := imageSvc.RefreshByName(t.Context(), "one")

			// Assert
			tc.assertErr(t, err)
		})
	}
}

func TestSourceService_RefreshAll(t *testing.T) {
	t.Parallel()

	refreshErrs := func(errByName map[string]error) func(context.CancelFunc, string) error {
		return func(_ context.CancelFunc, source string) error {
			return errByName[source]
		}
	}

	joinsMessages := func(tt require.TestingT, err error, want []string, a ...any) {
		var joinedErr interface{ Unwrap() []error }
		require.ErrorAs(tt, err, &joinedErr, a...)

		messages := make([]string, 0, len(want))
		for _, sourceErr := range joinedErr.Unwrap() {
			messages = append(messages, domain.UserMessage(sourceErr))
		}

		require.Equal(tt, want, messages, a...)
	}

	tests := []struct {
		name              string
		repoGetAll        image.IncusImageSources
		repoGetAllErr     error
		refreshFromSource func(cancel context.CancelFunc, source string) error

		assertErr     require.ErrorAssertionFunc
		wantRefreshed []string
		wantSkipped   []string
	}{
		{
			name: "success",
			repoGetAll: image.IncusImageSources{
				{
					Name: "one",
				},
			},
			refreshFromSource: refreshErrs(nil),

			assertErr:     require.NoError,
			wantRefreshed: []string{"one"},
			wantSkipped:   nil,
		},
		{
			name: "success - skip sources with a running refresh",
			repoGetAll: image.IncusImageSources{
				{
					Name: "one",
				},
				{
					Name: "two",
				},
				{
					Name: "three",
				},
			},
			refreshFromSource: refreshErrs(map[string]error{
				"one":   fmt.Errorf("wrapped: %w", image.ErrRefreshRunning),
				"three": fmt.Errorf("wrapped: %w", image.ErrRefreshRunning),
			}),

			assertErr:     require.NoError,
			wantRefreshed: []string{"one", "two", "three"},
			wantSkipped:   []string{"one", "three"},
		},
		{
			name:              "error - repo.GetAll",
			repoGetAllErr:     boom.Error,
			refreshFromSource: refreshErrs(nil),

			assertErr:     boom.ErrorIs,
			wantRefreshed: nil,
			wantSkipped:   nil,
		},
		{
			name: "error - context done after a skipped and a failed source",
			repoGetAll: image.IncusImageSources{
				{
					Name: "one",
				},
				{
					Name: "two",
				},
				{
					Name: "three",
				},
			},
			refreshFromSource: func(cancel context.CancelFunc, source string) error {
				return map[string]func() error{
					"one": func() error {
						return image.ErrRefreshRunning
					},
					"two": func() error {
						cancel()
						return boom.Error
					},
				}[source]()
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				boom.ErrorIs(tt, err, a...)
				require.ErrorIs(tt, err, context.Canceled, a...)
				joinsMessages(tt, err, []string{`Image source "two": boom!`, "context canceled"}, a...)
			},
			wantRefreshed: []string{"one", "two"},
			wantSkipped:   []string{"one"},
		},
		{
			name: "error - several sources failed, the remaining sources are refreshed",
			repoGetAll: image.IncusImageSources{
				{
					Name: "one",
				},
				{
					Name: "two",
				},
				{
					Name: "three",
				},
			},
			refreshFromSource: refreshErrs(map[string]error{
				"one":   boom.Error,
				"three": domain.NewErrorf(domain.ErrUnavailable, "", "Source is offline"),
			}),

			assertErr: func(tt require.TestingT, err error, a ...any) {
				boom.ErrorIs(tt, err, a...)
				require.ErrorIs(tt, err, domain.ErrUnavailable, a...)
				joinsMessages(tt, err, []string{`Image source "one": boom!`, `Image source "three": Source is offline`}, a...)
			},
			wantRefreshed: []string{"one", "two", "three"},
			wantSkipped:   nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			repo := &repoMock.IncusImageSourceRepoMock{
				GetAllFunc: func(ctx context.Context) (image.IncusImageSources, error) {
					return tc.repoGetAll, tc.repoGetAllErr
				},
			}

			var refreshed []string
			incusImageSourcer := &mock.ImageIncusServiceMock{
				RefreshFromSourceFunc: func(ctx context.Context, source image.IncusImageSource) error {
					refreshed = append(refreshed, source.Name)
					return tc.refreshFromSource(cancel, source.Name)
				},
			}

			imageSvc := image.NewIncusSource(repo, incusImageSourcer)

			// Run test
			skipped, err := imageSvc.RefreshAll(ctx)

			// Assert
			tc.assertErr(t, err, "RefreshAll reports every failed source")
			require.Equal(t, tc.wantRefreshed, refreshed, "RefreshAll refreshes the expected sources")
			require.Equal(t, tc.wantSkipped, skipped, "RefreshAll reports the sources with a running refresh")
		})
	}
}

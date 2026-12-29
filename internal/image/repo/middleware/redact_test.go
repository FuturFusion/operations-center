package middleware_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/image"
	"github.com/FuturFusion/operations-center/internal/image/repo/middleware"
	"github.com/FuturFusion/operations-center/internal/image/repo/mock"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
)

func TestIncusImageSourceRepoWithSlog_redactsURL(t *testing.T) {
	t.Parallel()

	source := image.IncusImageSource{Name: "source01", URL: "https://user:hunter2@images.example.com/path?auth=hunter2"}

	repo := middleware.NewIncusImageSourceRepoWithSlog(&mock.IncusImageSourceRepoMock{
		CreateFunc:    func(_ context.Context, _ image.IncusImageSource) (int64, error) { return 1, nil },
		GetAllFunc:    func(_ context.Context) (image.IncusImageSources, error) { return image.IncusImageSources{source}, nil },
		GetByNameFunc: func(_ context.Context, _ string) (*image.IncusImageSource, error) { return &source, nil },
	})

	tests := []struct {
		name string
		call func(ctx context.Context) error

		wantLog string
	}{
		{
			name: "Create",
			call: func(ctx context.Context) error {
				_, err := repo.Create(ctx, source)
				return err
			},

			wantLog: "https://[REDACTED]@images.example.com/path?auth=[REDACTED]",
		},
		{
			name: "GetAll",
			call: func(ctx context.Context) error {
				_, err := repo.GetAll(ctx)
				return err
			},

			wantLog: "https://[REDACTED]@images.example.com/path?auth=[REDACTED]",
		},
		{
			name: "GetByName",
			call: func(ctx context.Context) error {
				_, err := repo.GetByName(ctx, "source01")
				return err
			},

			wantLog: "https://[REDACTED]@images.example.com/path?auth=[REDACTED]",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, true, true)

			// Run test
			err := tc.call(ctx)

			// Assert
			require.NoError(t, err)
			require.Contains(t, logBuf.String(), tc.wantLog, "the arguments and results are logged")
			require.Contains(t, logBuf.String(), "[REDACTED]")
			require.NotContains(t, logBuf.String(), "hunter2")
		})
	}
}

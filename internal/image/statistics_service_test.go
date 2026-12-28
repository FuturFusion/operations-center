package image_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/image"
	repoMock "github.com/FuturFusion/operations-center/internal/image/repo/mock"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
)

func TestStatisticsService_Get(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		repoGet    image.Statistics
		repoGetErr error

		assertErr require.ErrorAssertionFunc
		want      image.Statistics
	}{
		{
			name:       "success",
			repoGet:    image.Statistics{Images: map[string]int{"source": 2}, Sources: 1},
			repoGetErr: nil,

			assertErr: require.NoError,
			want:      image.Statistics{Images: map[string]int{"source": 2}, Sources: 1},
		},
		{
			name:       "error - repo",
			repoGet:    image.Statistics{},
			repoGetErr: boom.Error,

			assertErr: boom.ErrorIs,
			want:      image.Statistics{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.StatisticsRepoMock{
				GetFunc: func(_ context.Context) (image.Statistics, error) {
					return tc.repoGet, tc.repoGetErr
				},
			}

			statisticsSvc := image.NewStatisticsService(repo)

			// Run test
			got, err := statisticsSvc.Get(t.Context())

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

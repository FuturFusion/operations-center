package inventory_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/inventory"
	repoMock "github.com/FuturFusion/operations-center/internal/inventory/repo/mock"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
)

func TestStatisticsService_Get(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		repoGet    inventory.Statistics
		repoGetErr error

		assertErr require.ErrorAssertionFunc
		want      inventory.Statistics
	}{
		{
			name:       "success",
			repoGet:    inventory.Statistics{{Cluster: "one", Type: "instance"}: 3},
			repoGetErr: nil,

			assertErr: require.NoError,
			want:      inventory.Statistics{{Cluster: "one", Type: "instance"}: 3},
		},
		{
			name:       "error - repo",
			repoGet:    nil,
			repoGetErr: boom.Error,

			assertErr: boom.ErrorIs,
			want:      nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.StatisticsRepoMock{
				GetFunc: func(_ context.Context) (inventory.Statistics, error) {
					return tc.repoGet, tc.repoGetErr
				},
			}

			statisticsSvc := inventory.NewStatisticsService(repo)

			// Run test
			got, err := statisticsSvc.Get(t.Context())

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

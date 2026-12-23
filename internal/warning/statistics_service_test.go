package warning_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/warning"
	repoMock "github.com/FuturFusion/operations-center/internal/warning/repo/mock"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestStatisticsService_Get(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		repoGet    warning.Statistics
		repoGetErr error

		assertErr require.ErrorAssertionFunc
		want      warning.Statistics
	}{
		{
			name:       "success",
			repoGet:    warning.Statistics{{Type: api.WarningTypeUnreachable, Status: api.WarningStatusNew}: 2},
			repoGetErr: nil,

			assertErr: require.NoError,
			want:      warning.Statistics{{Type: api.WarningTypeUnreachable, Status: api.WarningStatusNew}: 2},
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
				GetFunc: func(_ context.Context) (warning.Statistics, error) {
					return tc.repoGet, tc.repoGetErr
				},
			}

			statisticsSvc := warning.NewStatisticsService(repo)

			// Run test
			got, err := statisticsSvc.Get(t.Context())

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

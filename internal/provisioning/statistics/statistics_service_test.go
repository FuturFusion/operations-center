package statistics_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	repoMock "github.com/FuturFusion/operations-center/internal/provisioning/repo/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning/statistics"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestStatisticsService_Get(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	readyIncus := provisioning.ServerStatisticsKey{Type: api.ServerTypeIncus, Status: api.ServerStatusReady}
	stableReady := provisioning.ChannelUpdateStatisticsKey{Channel: "stable", Status: api.UpdateStatusReady}

	wantServers := map[provisioning.ServerStatisticsKey]int{}
	for serverType := range api.ServerTypes {
		for status := range api.ServerStatuses {
			wantServers[provisioning.ServerStatisticsKey{Type: serverType, Status: status}] = 0
		}
	}

	wantServers[readyIncus] = 3

	tests := []struct {
		name       string
		repoGet    provisioning.Statistics
		repoGetErr error

		assertErr require.ErrorAssertionFunc
		want      provisioning.Statistics
	}{
		{
			name: "success - stored counts are kept and missing groups are zero",
			repoGet: provisioning.Statistics{
				Servers:              map[provisioning.ServerStatisticsKey]int{readyIncus: 3},
				ServersNeedingReboot: 6,
				Clusters:             map[api.ClusterStatus]int{api.ClusterStatusReady: 2},
				ClusterOperations:    map[api.ClusterUpdateInProgress]int{api.ClusterUpdateInProgressError: 1, "new operation": 11},
				Tokens:               map[provisioning.TokenStatus]int{provisioning.TokenStatusExpired: 4},
				Updates:              map[api.UpdateStatus]int{api.UpdateStatusReady: 5},
				ChannelUpdates:       map[provisioning.ChannelUpdateStatisticsKey]int{stableReady: 5},
				Channels:             7,
				TokenSeeds:           8,
				ClusterTemplates:     9,
				ClusterArtifacts:     10,
			},
			repoGetErr: nil,

			assertErr: require.NoError,
			want: provisioning.Statistics{
				Servers:              wantServers,
				ServersNeedingReboot: 6,
				Clusters: map[api.ClusterStatus]int{
					api.ClusterStatusUnknown: 0,
					api.ClusterStatusPending: 0,
					api.ClusterStatusReady:   2,
				},
				ClusterOperations: map[api.ClusterUpdateInProgress]int{
					api.ClusterUpdateInProgressApplyUpdate:           0,
					api.ClusterUpdateInProgressApplyUpdateWithReboot: 0,
					api.ClusterUpdateInProgressRollingRestart:        0,
					api.ClusterUpdateInProgressRollingReboot:         0,
					api.ClusterUpdateInProgressError:                 1,
					"new operation":                                  11,
				},
				Tokens: map[provisioning.TokenStatus]int{
					provisioning.TokenStatusValid:   0,
					provisioning.TokenStatusUsedUp:  0,
					provisioning.TokenStatusExpired: 4,
				},
				Updates:          map[api.UpdateStatus]int{api.UpdateStatusReady: 5},
				ChannelUpdates:   map[provisioning.ChannelUpdateStatisticsKey]int{stableReady: 5},
				Channels:         7,
				TokenSeeds:       8,
				ClusterTemplates: 9,
				ClusterArtifacts: 10,
			},
		},
		{
			name:       "error - repo",
			repoGet:    provisioning.Statistics{},
			repoGetErr: boom.Error,

			assertErr: boom.ErrorIs,
			want:      provisioning.Statistics{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.StatisticsRepoMock{
				GetFunc: func(_ context.Context, _ time.Time) (provisioning.Statistics, error) {
					return tc.repoGet, tc.repoGetErr
				},
			}

			statisticsSvc := statistics.New(repo, statistics.WithNow(func() time.Time { return now }))

			// Run test
			got, err := statisticsSvc.Get(t.Context())

			// Assert
			tc.assertErr(t, err)
			require.Len(t, repo.GetCalls(), 1)
			require.Equal(t, now, repo.GetCalls()[0].Now, "the repo classifies the tokens at the time of the service")
			require.Equal(t, tc.want, got)
		})
	}
}

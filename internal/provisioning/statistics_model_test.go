package provisioning_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestStatistics_MarshalJSON(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		statistics provisioning.Statistics

		want string
	}{
		{
			name: "counts",
			statistics: provisioning.Statistics{
				Servers:              map[provisioning.ServerStatisticsKey]int{{Type: api.ServerTypeIncus, Status: api.ServerStatusReady}: 1},
				ServersNeedingReboot: 2,
				Clusters:             map[api.ClusterStatus]int{api.ClusterStatusReady: 3},
				ClusterOperations:    map[api.ClusterUpdateInProgress]int{},
				Tokens:               map[provisioning.TokenStatus]int{provisioning.TokenStatusValid: 4},
				Updates:              map[api.UpdateStatus]int{api.UpdateStatusReady: 5},
				ChannelUpdates:       map[provisioning.ChannelUpdateStatisticsKey]int{{Channel: "stable", Status: api.UpdateStatusReady}: 6},
				Channels:             7,
				TokenSeeds:           8,
				ClusterTemplates:     9,
				ClusterArtifacts:     10,
			},

			want: `{
				"Servers": {"incus/ready": 1},
				"ServersNeedingReboot": 2,
				"Clusters": {"ready": 3},
				"ClusterOperations": {},
				"Tokens": {"valid": 4},
				"Updates": {"ready": 5},
				"ChannelUpdates": {"stable/ready": 6},
				"Channels": 7,
				"TokenSeeds": 8,
				"ClusterTemplates": 9,
				"ClusterArtifacts": 10
			}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got, err := json.Marshal(tc.statistics)

			// Assert
			require.NoError(t, err, "the keys have a text representation")
			require.JSONEq(t, tc.want, string(got), "the keys join their fields")
		})
	}
}

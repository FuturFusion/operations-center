package inventory_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/inventory"
)

func TestStatistics_MarshalJSON(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		statistics inventory.Statistics

		want string
	}{
		{
			name:       "empty",
			statistics: inventory.Statistics{},

			want: `{}`,
		},
		{
			name:       "counts",
			statistics: inventory.Statistics{{Cluster: "one", Type: "network_acl"}: 2, {Cluster: "two", Type: "image"}: 1},

			want: `{"one/network_acl":2,"two/image":1}`,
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

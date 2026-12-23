package warning_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/warning"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestStatistics_MarshalJSON(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		statistics warning.Statistics

		want string
	}{
		{
			name:       "empty",
			statistics: warning.Statistics{},

			want: `{}`,
		},
		{
			name:       "counts",
			statistics: warning.Statistics{{Type: api.WarningType("type"), Status: api.WarningStatus("new")}: 2},

			want: `{"type/new":2}`,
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

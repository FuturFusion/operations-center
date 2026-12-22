package metrics_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/util/metrics"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
)

func TestRetryableLabel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error

		want string
	}{
		{
			name: "plain error",
			err:  boom.Error,

			want: "false",
		},
		{
			name: "retryable error",
			err:  domain.NewRetryableErr(boom.Error),

			want: "true",
		},
		{
			name: "wrapped retryable error",
			err:  fmt.Errorf("outer: %w", domain.NewRetryableErr(boom.Error)),

			want: "true",
		},
		{
			name: "joined retryable errors",
			err:  errors.Join(domain.NewRetryableErr(boom.Error), domain.NewRetryableErr(boom.Error)),

			want: "true",
		},
		{
			name: "joined retryable and hard error",
			err:  errors.Join(domain.NewRetryableErr(boom.Error), boom.Error),

			want: "false",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := metrics.RetryableLabel(tc.err)

			// Assert
			require.Equal(t, tc.want, got)
		})
	}
}

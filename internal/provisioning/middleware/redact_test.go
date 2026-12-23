package middleware_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning/middleware"
	"github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestServicesWithSlog_redactSecrets(t *testing.T) {
	t.Parallel()

	const secret = "b5e2c1a4-6f0d-4c39-9a53-0f1f6f3e7a11"

	tests := []struct {
		name string
		call func(ctx context.Context) error

		wantLog string
	}{
		{
			name: "ClusterTemplateService - template variables",
			call: func(ctx context.Context) error {
				service := middleware.NewClusterTemplateServiceWithSlog(&mock.ClusterTemplateServiceMock{
					ApplyFunc: func(_ context.Context, _ string, _ api.ConfigMap) (map[string]any, map[string]any, error) {
						return nil, nil, nil
					},
				})

				_, _, err := service.Apply(ctx, "template01", api.ConfigMap{"LVM_PASS": secret})

				return err
			},

			wantLog: "LVM_PASS",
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
			require.NotContains(t, logBuf.String(), secret)
		})
	}
}

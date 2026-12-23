package middleware_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/middleware"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/mock"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestTokenRepoWithSlog_redactsToken(t *testing.T) {
	t.Parallel()

	tokenID := uuid.MustParse("b5e2c1a4-6f0d-4c39-9a53-0f1f6f3e7a11")
	token := provisioning.Token{UUID: tokenID, Description: "my token"}

	repo := middleware.NewTokenRepoWithSlog(&mock.TokenRepoMock{
		CreateFunc:      func(_ context.Context, _ provisioning.Token) (int64, error) { return 1, nil },
		GetAllFunc:      func(_ context.Context) (provisioning.Tokens, error) { return provisioning.Tokens{token}, nil },
		GetAllUUIDsFunc: func(_ context.Context) ([]uuid.UUID, error) { return []uuid.UUID{tokenID}, nil },
		GetByUUIDFunc:   func(_ context.Context, _ uuid.UUID) (*provisioning.Token, error) { return &token, nil },
	})

	tests := []struct {
		name string
		call func(ctx context.Context) error

		wantLog string
	}{
		{
			name: "Create",
			call: func(ctx context.Context) error {
				_, err := repo.Create(ctx, token)
				return err
			},

			wantLog: "my token",
		},
		{
			name: "GetAll",
			call: func(ctx context.Context) error {
				_, err := repo.GetAll(ctx)
				return err
			},

			wantLog: "my token",
		},
		{
			name: "GetAllUUIDs",
			call: func(ctx context.Context) error {
				_, err := repo.GetAllUUIDs(ctx)
				return err
			},

			wantLog: "tokenIDs=[REDACTED]",
		},
		{
			name: "GetByUUID",
			call: func(ctx context.Context) error {
				_, err := repo.GetByUUID(ctx, tokenID)
				return err
			},

			wantLog: "tokenID=[REDACTED]",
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
			require.NotContains(t, logBuf.String(), tokenID.String())
		})
	}
}

func TestClusterTemplateRepoWithSlog_redactsTemplates(t *testing.T) {
	t.Parallel()

	clusterTemplate := provisioning.ClusterTemplate{
		Name:                      "template01",
		ServiceConfigTemplate:     "ceph:\n  password: hunter2",
		ApplicationConfigTemplate: "oidc.client.secret: hunter2",
		Variables:                 api.ClusterTemplateVariables{"PW": {Description: "my variable", DefaultValue: "hunter2"}},
	}

	repo := middleware.NewClusterTemplateRepoWithSlog(&mock.ClusterTemplateRepoMock{
		CreateFunc: func(_ context.Context, _ provisioning.ClusterTemplate) (int64, error) { return 1, nil },
		GetAllFunc: func(_ context.Context) (provisioning.ClusterTemplates, error) {
			return provisioning.ClusterTemplates{clusterTemplate}, nil
		},
		GetByNameFunc: func(_ context.Context, _ string) (*provisioning.ClusterTemplate, error) { return &clusterTemplate, nil },
	})

	tests := []struct {
		name string
		call func(ctx context.Context) error

		wantLog string
	}{
		{
			name: "Create",
			call: func(ctx context.Context) error {
				_, err := repo.Create(ctx, clusterTemplate)
				return err
			},

			wantLog: "my variable",
		},
		{
			name: "GetAll",
			call: func(ctx context.Context) error {
				_, err := repo.GetAll(ctx)
				return err
			},

			wantLog: "my variable",
		},
		{
			name: "GetByName",
			call: func(ctx context.Context) error {
				_, err := repo.GetByName(ctx, "template01")
				return err
			},

			wantLog: "my variable",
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

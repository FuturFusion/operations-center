package chain_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/internal/security/authz/chain"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
	"github.com/FuturFusion/operations-center/shared/api"
)

type authorizerFunc func() error

func (f authorizerFunc) CheckPermission(_ context.Context, _ *authz.RequestDetails, _ authz.Object, _ authz.Entitlement) error {
	return f()
}

func TestChain_CheckPermission(t *testing.T) {
	t.Parallel()

	grant := func(calls *int) authz.Authorizer {
		return authorizerFunc(func() error {
			*calls++
			return nil
		})
	}

	reject := func(calls *int) authz.Authorizer {
		return authorizerFunc(func() error {
			*calls++
			return errors.New("rejected")
		})
	}

	deny := func(calls *int) authz.Authorizer {
		return authorizerFunc(func() error {
			*calls++
			return authz.Deny(errors.New("denied"))
		})
	}

	tests := []struct {
		name        string
		authorizers []func(calls *int) authz.Authorizer

		assertErr require.ErrorAssertionFunc
		wantCalls []int
	}{
		{
			name: "no authorizer",

			assertErr: forbidden,
			wantCalls: []int{},
		},
		{
			name:        "first authorizer grants",
			authorizers: []func(calls *int) authz.Authorizer{grant, grant},

			assertErr: require.NoError,
			wantCalls: []int{1, 0},
		},
		{
			name:        "second authorizer grants after a rejection",
			authorizers: []func(calls *int) authz.Authorizer{reject, grant},

			assertErr: require.NoError,
			wantCalls: []int{1, 1},
		},
		{
			name:        "all authorizers reject",
			authorizers: []func(calls *int) authz.Authorizer{reject, reject},

			assertErr: forbidden,
			wantCalls: []int{1, 1},
		},
		{
			name:        "final denial stops the chain",
			authorizers: []func(calls *int) authz.Authorizer{deny, grant},

			assertErr: forbidden,
			wantCalls: []int{1, 0},
		},
		{
			name:        "final denial after a rejection",
			authorizers: []func(calls *int) authz.Authorizer{reject, deny, grant},

			assertErr: forbidden,
			wantCalls: []int{1, 1, 0},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			calls := make([]int, len(tc.authorizers))
			authorizers := make([]authz.Authorizer, 0, len(tc.authorizers))
			for i, newAuthorizer := range tc.authorizers {
				authorizers = append(authorizers, newAuthorizer(&calls[i]))
			}

			c := chain.New(authorizers...)

			// Run test
			err := c.CheckPermission(t.Context(), &authz.RequestDetails{}, authz.ObjectServer(), authz.EntitlementCanView)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantCalls, calls, "expect the authorizers to be asked in order until one grants or denies finally")
		})
	}
}

func TestChain_CheckPermission_logLevel(t *testing.T) {
	t.Parallel()

	forbiddenErr := api.StatusErrorf(http.StatusForbidden, "rejected")

	tests := []struct {
		name          string
		withCtx       func(ctx context.Context) context.Context
		authorizerErr error

		assertLog func(t *testing.T, logOutput string)
	}{
		{
			name:          "regular check",
			withCtx:       func(ctx context.Context) context.Context { return ctx },
			authorizerErr: forbiddenErr,

			assertLog: func(t *testing.T, logOutput string) {
				t.Helper()

				require.Contains(t, logOutput, "chain authorizer failed", "The denial is logged as a warning")
			},
		},
		{
			name:          "probe",
			withCtx:       authz.WithProbe,
			authorizerErr: forbiddenErr,

			assertLog: func(t *testing.T, logOutput string) {
				t.Helper()

				require.Empty(t, logOutput, "The denial of a probe is not logged at the default level")
			},
		},
		{
			name:          "probe with failing authorizer",
			withCtx:       authz.WithProbe,
			authorizerErr: errors.New("OpenFGA unavailable"),

			assertLog: func(t *testing.T, logOutput string) {
				t.Helper()

				require.Contains(t, logOutput, "OpenFGA unavailable", "A failing authorizer is logged as a warning for a probe as well")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := tc.withCtx(logger.ContextWithTestLogger(t, logBuf, false, false))

			c := chain.New(authorizerFunc(func() error { return tc.authorizerErr }))

			// Run test
			err := c.CheckPermission(ctx, &authz.RequestDetails{}, authz.ObjectServer(), authz.EntitlementCanEdit)

			// Assert
			forbidden(t, err)
			tc.assertLog(t, logBuf.String())
		})
	}
}

func forbidden(t require.TestingT, err error, _ ...any) {
	require.True(t, api.StatusErrorCheck(err, http.StatusForbidden), "expect a forbidden error, got: %v", err)
}

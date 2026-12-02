package server

import (
	"context"
	"crypto/tls"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
)

func TestServerService_lockDeploymentRun(t *testing.T) {
	t.Parallel()

	// The lock can be released more than once.
	releaseTwice := func(unlock func()) {
		unlock()
		unlock()
	}

	noRelease := func(func()) {}

	tests := []struct {
		name string
		// releaseAfter is the time after which the holder releases the lock.
		releaseAfter time.Duration
		// cancelAfter is the time after which the request is canceled.
		cancelAfter time.Duration

		assertErr   require.ErrorAssertionFunc
		wantCause   error
		wantElapsed time.Duration
		// release releases the lock if the request got it.
		release func(unlock func())
	}{
		{
			name:         "success - lock is free",
			releaseAfter: 0,
			cancelAfter:  time.Hour,

			assertErr:   require.NoError,
			wantCause:   nil,
			wantElapsed: 0,
			release:     releaseTwice,
		},
		{
			name:         "success - lock is released in time",
			releaseAfter: config.ServerDeploymentLockRetryInterval / 2,
			cancelAfter:  time.Hour,

			assertErr:   require.NoError,
			wantCause:   nil,
			wantElapsed: config.ServerDeploymentLockRetryInterval,
			release:     releaseTwice,
		},
		{
			name:         "error - lock is not released in time",
			releaseAfter: time.Hour,
			cancelAfter:  time.Hour,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrUnavailable, a...)
			},
			wantCause:   context.DeadlineExceeded,
			wantElapsed: config.ServerDeploymentLockTimeout,
			release:     noRelease,
		},
		{
			name:         "error - request is canceled",
			releaseAfter: time.Hour,
			cancelAfter:  time.Second + time.Millisecond,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrUnavailable, a...)
			},
			wantCause:   context.Canceled,
			wantElapsed: time.Second + time.Millisecond,
			release:     noRelease,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				// Setup
				svc := New(nil, nil, nil, nil, nil, nil, nil, tls.Certificate{})

				held, err := svc.lockDeploymentRun(t.Context(), "one")
				require.NoError(t, err)

				time.AfterFunc(tc.releaseAfter, held)
				synctest.Wait()

				ctx, cancel := context.WithCancel(t.Context())
				time.AfterFunc(tc.cancelAfter, cancel)

				start := time.Now()

				// Run test
				unlock, err := svc.lockDeploymentRun(ctx, "one")

				// Assert
				tc.assertErr(t, err)
				require.ErrorIs(t, err, tc.wantCause)
				require.Equal(t, tc.wantElapsed, time.Since(start), "the request does not wait longer than needed")
				tc.release(unlock)
				held()
				require.Empty(t, svc.deploymentControlLoopRuns, "a failed request leaves no run behind")
			})
		})
	}
}

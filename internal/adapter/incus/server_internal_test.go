package incus

import (
	"context"
	"io"
	"net"
	"net/url"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	incusapi "github.com/lxc/incus/v7/shared/api"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
)

type operationStub struct {
	incus.Operation

	statusCode incusapi.StatusCode
	wait       func(ctx context.Context) error
}

func (o operationStub) Get() incusapi.Operation {
	return incusapi.Operation{StatusCode: o.statusCode}
}

func (o operationStub) WaitContext(ctx context.Context) error {
	return o.wait(ctx)
}

func Test_classifyLostResponseErr(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "no error",
			err:  nil,

			assertErr: require.NoError,
		},
		{
			name: "connection lost after the request",
			err:  &url.Error{Op: "Post", URL: "https://server", Err: io.EOF},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, io.EOF, a...)
				require.ErrorIs(tt, err, provisioning.ErrOperationOutcomeUnknown, a...)
			},
		},
		{
			name: "connection refused",
			err:  &url.Error{Op: "Post", URL: "https://server", Err: &net.OpError{Op: "dial", Err: boom.Error}},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				boom.ErrorIs(tt, err, a...)
				require.NotErrorIs(tt, err, provisioning.ErrOperationOutcomeUnknown, a...)
			},
		},
		{
			name: "error reported by the server",
			err:  boom.Error,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				boom.ErrorIs(tt, err, a...)
				require.NotErrorIs(tt, err, provisioning.ErrOperationOutcomeUnknown, a...)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			err := classifyLostResponseErr(tc.err)

			// Assert
			tc.assertErr(t, err, "only a request, that can have reached the server, has an unknown outcome")
		})
	}
}

func Test_waitOperation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		operation operationStub
		timeout   time.Duration

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success",
			operation: operationStub{
				statusCode: incusapi.Success,
				wait:       func(ctx context.Context) error { return nil },
			},
			timeout: time.Minute,

			assertErr: require.NoError,
		},
		{
			name: "operation failed",
			operation: operationStub{
				statusCode: incusapi.Failure,
				wait:       func(ctx context.Context) error { return boom.Error },
			},
			timeout: time.Minute,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				boom.ErrorIs(tt, err, a...)
				require.NotErrorIs(tt, err, provisioning.ErrOperationOutcomeUnknown, a...)
			},
		},
		{
			name: "connection lost",
			operation: operationStub{
				statusCode: incusapi.Running,
				wait:       func(ctx context.Context) error { return boom.Error },
			},
			timeout: time.Minute,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				boom.ErrorIs(tt, err, a...)
				require.ErrorIs(tt, err, provisioning.ErrOperationOutcomeUnknown, a...)
			},
		},
		{
			name: "timeout",
			operation: operationStub{
				statusCode: incusapi.Running,
				wait: func(ctx context.Context) error {
					<-ctx.Done()
					return ctx.Err()
				},
			},
			timeout: time.Millisecond,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, context.DeadlineExceeded, a...)
				require.ErrorIs(tt, err, provisioning.ErrOperationOutcomeUnknown, a...)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			err := waitOperation(t.Context(), tc.operation, tc.timeout)

			// Assert
			tc.assertErr(t, err, "only a final state reported by Incus is an outcome")
		})
	}
}

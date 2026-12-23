package domain_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
)

func TestValidationErr_Error(t *testing.T) {
	t.Parallel()

	err := domain.NewValidationErrf("boom!")

	require.Equal(t, "boom!", err.Error())
}

func TestRetryableErrf(t *testing.T) {
	t.Parallel()

	err := fmt.Errorf("Outer wrap: %w", domain.NewRetryableErr(boom.Error))

	var retryableErr domain.ErrRetryable
	require.ErrorAs(t, err, &retryableErr)
}

func TestIsRetryableError(t *testing.T) {
	t.Parallel()

	nilRetryableErr := domain.NewRetryableErr(nil)
	require.False(t, domain.IsRetryableError(nilRetryableErr))

	err := boom.Error
	require.False(t, domain.IsRetryableError(err))

	retryableErr := domain.NewRetryableErr(err)
	require.True(t, domain.IsRetryableError(retryableErr))

	unwrappedRetryableErr, ok := retryableErr.(domain.ErrRetryable)
	require.True(t, ok)
	innerBoomErr := unwrappedRetryableErr.Unwrap()
	boom.ErrorIs(t, innerBoomErr)
}

func TestRetryableWrapper(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		inErr error

		want bool
	}{
		{
			name:  "nil",
			inErr: nil,

			want: false,
		},
		{
			name:  "any error",
			inErr: errors.New("any error"),

			want: false,
		},
		{
			name:  "syscall.ECONNREFUSED",
			inErr: syscall.ECONNREFUSED,

			want: true,
		},
		{
			name:  "wrapped syscall.ECONNRESET",
			inErr: &net.OpError{Op: "read", Err: syscall.ECONNRESET},

			want: true,
		},
		{
			name:  "io.EOF",
			inErr: io.EOF,

			want: true,
		},
		{
			name:  "wrapped io.EOF",
			inErr: fmt.Errorf("wrapper: %w", io.EOF),

			want: true,
		},
		{
			name:  "io.ErrUnexpectedEOF",
			inErr: io.ErrUnexpectedEOF,

			want: true,
		},
		{
			name:  "context.DeadlineExceeded",
			inErr: context.DeadlineExceeded,

			want: true,
		},
		{
			name:  "context.Canceled",
			inErr: context.Canceled,

			want: true,
		},
		{
			name:  "no available cowsql leader server found",
			inErr: fmt.Errorf("any error: %w", errors.New("no available cowsql leader server found")),

			want: true,
		},
		{
			name:  "context deadline exceeded",
			inErr: fmt.Errorf("any error: %w", errors.New("context deadline exceeded")),

			want: true,
		},
		{
			name:  "Unable to connect to: 127.0.0.1 (context cancelled)",
			inErr: fmt.Errorf("any error: %w", errors.New("Unable to connect to: 127.0.0.1 (context cancelled)")),

			want: true,
		},
		{
			name:  "Unable to connect to: 127.0.0.1 (connection refused)",
			inErr: fmt.Errorf("any error: %w", errors.New("Unable to connect to: 127.0.0.1 (connection refused)")),

			want: true,
		},
		{
			name:  "instance migration rejected by a starting Incus daemon",
			inErr: fmt.Errorf(`any error: %w`, errors.New(`Failed to migrate instance "amazonlinux-2" in project "default": websocket: bad handshake Daemon is starting up Daemon is starting up`)),

			want: true,
		},
		{
			name:  "IncusOS not reachable through the Incus proxy",
			inErr: fmt.Errorf("any error: %w", errors.New("Failed to fetch https://127.0.0.1:8443/os/1.0/system/security: 502 Bad Gateway")),

			want: true,
		},
		{
			name:  "Incus proxy returns another status",
			inErr: fmt.Errorf("any error: %w", errors.New("Failed to fetch https://127.0.0.1:8443/os/1.0/system/security: 500 Internal Server Error")),

			want: false,
		},
		{
			name:  "502 of another origin",
			inErr: errors.New("Unexpected response: 502 Bad Gateway"),

			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := domain.RetryableWrapper()(tc.inErr)

			require.Equal(t, tc.want, domain.IsRetryableError(err))
		})
	}
}

func TestRetryableIfTemporary(t *testing.T) {
	t.Parallel()

	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name string
		ctx  context.Context
		err  error

		want bool
	}{
		{
			name: "nil",
			ctx:  canceled,
			err:  nil,

			want: false,
		},
		{
			name: "permanent error",
			ctx:  context.Background(),
			err:  boom.Error,

			want: false,
		},
		{
			name: "context ended",
			ctx:  canceled,
			err:  boom.Error,

			want: true,
		},
		{
			name: "unavailable",
			ctx:  context.Background(),
			err:  fmt.Errorf("wrapper: %w", domain.ErrUnavailable),

			want: true,
		},
		{
			name: "temporary error",
			ctx:  context.Background(),
			err:  io.ErrUnexpectedEOF,

			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			err := domain.RetryableIfTemporary(tc.ctx, tc.err)

			// Assert
			require.ErrorIs(t, err, tc.err)
			require.Equal(t, tc.want, domain.IsRetryableError(err))
		})
	}
}

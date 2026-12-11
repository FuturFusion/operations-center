package provisioning

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/client"
)

// TestWaitForDeployment is not parallel, since it changes the poll interval and
// the timeouts.
func TestWaitForDeployment(t *testing.T) {
	pollInterval := deployStatusPollInterval
	retryTimeout := deployStatusRetryTimeout
	requestTimeout := deployStatusRequestTimeout
	deployStatusPollInterval = time.Millisecond
	t.Cleanup(func() {
		deployStatusPollInterval = pollInterval
		deployStatusRetryTimeout = retryTimeout
		deployStatusRequestTimeout = requestTimeout
	})

	abortConnection := func(_ http.ResponseWriter, _ *http.Request, _ int32) {
		panic(http.ErrAbortHandler)
	}

	completed := func(w http.ResponseWriter, _ *http.Request, _ int32) {
		_, _ = w.Write([]byte(`{"type":"sync","status":"Success","status_code":200,"metadata":{"deployment":{"state":"completed"}}}`))
	}

	plainStderr := func(stderr *bytes.Buffer, _ context.CancelFunc) io.Writer {
		return stderr
	}

	tests := []struct {
		name           string
		respond        func(w http.ResponseWriter, r *http.Request, request int32)
		retryTimeout   time.Duration
		requestTimeout time.Duration
		newStderr      func(stderr *bytes.Buffer, cancel context.CancelFunc) io.Writer

		assertErr      require.ErrorAssertionFunc
		assertRequests func(t *testing.T, requests int32)
		assertStderr   func(t *testing.T, stderr string)
	}{
		{
			name: "connection error is retried",
			respond: func(w http.ResponseWriter, r *http.Request, request int32) {
				if request == 1 {
					abortConnection(w, r, request)
				}

				completed(w, r, request)
			},
			retryTimeout:   time.Minute,
			requestTimeout: time.Minute,
			newStderr:      plainStderr,

			assertErr: require.NoError,
			assertRequests: func(t *testing.T, requests int32) {
				t.Helper()

				require.Equal(t, int32(2), requests, "the failed request is retried once")
			},
			assertStderr: func(t *testing.T, stderr string) {
				t.Helper()

				require.Contains(t, stderr, "retrying", "the retry is reported")
			},
		},
		{
			name: "hanging request is retried",
			respond: func(w http.ResponseWriter, r *http.Request, request int32) {
				if request == 1 {
					<-r.Context().Done()
					return
				}

				completed(w, r, request)
			},
			retryTimeout:   time.Minute,
			requestTimeout: 20 * time.Millisecond,
			newStderr:      plainStderr,

			assertErr: require.NoError,
			assertRequests: func(t *testing.T, requests int32) {
				t.Helper()

				require.Equal(t, int32(2), requests, "the hanging request is retried once")
			},
			assertStderr: func(t *testing.T, stderr string) {
				t.Helper()

				require.Contains(t, stderr, "retrying", "the retry is reported")
			},
		},
		{
			name: "API error is not retried",
			respond: func(w http.ResponseWriter, _ *http.Request, _ int32) {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"type":"error","error_code":503,"error":"unavailable"}`))
			},
			retryTimeout:   time.Minute,
			requestTimeout: time.Minute,
			newStderr:      plainStderr,

			assertErr: require.Error,
			assertRequests: func(t *testing.T, requests int32) {
				t.Helper()

				require.Equal(t, int32(1), requests, "the API error is not retried")
			},
			assertStderr: func(t *testing.T, stderr string) {
				t.Helper()

				require.NotContains(t, stderr, "retrying", "no retry is reported")
			},
		},
		{
			name:           "connection error is given up after the retry timeout",
			respond:        abortConnection,
			retryTimeout:   20 * time.Millisecond,
			requestTimeout: time.Minute,
			newStderr:      plainStderr,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, io.EOF, a...)
			},
			assertRequests: func(t *testing.T, requests int32) {
				t.Helper()

				require.Greater(t, requests, int32(1), "the failed request is retried until the timeout")
			},
			assertStderr: func(t *testing.T, stderr string) {
				t.Helper()

				require.Contains(t, stderr, "retrying", "the retry is reported")
			},
		},
		{
			name:           "cancel during a retry",
			respond:        abortConnection,
			retryTimeout:   time.Minute,
			requestTimeout: time.Minute,
			newStderr: func(stderr *bytes.Buffer, cancel context.CancelFunc) io.Writer {
				return cancelOnWrite{w: stderr, cancel: cancel}
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, context.Canceled, a...)
			},
			assertRequests: func(t *testing.T, requests int32) {
				t.Helper()

				require.Equal(t, int32(1), requests, "no request is sent after the cancel")
			},
			assertStderr: func(t *testing.T, stderr string) {
				t.Helper()

				require.Contains(t, stderr, "retrying", "the retry is reported")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			deployStatusRetryTimeout = tc.retryTimeout
			deployStatusRequestTimeout = tc.requestTimeout

			var requests atomic.Int32

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tc.respond(w, r, requests.Add(1))
			}))
			t.Cleanup(server.Close)

			ocClient, err := client.New(server.URL)
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)

			status := cmdServerDeployStatus{ocClient: &ocClient}
			cmd := status.Command()
			cmd.SetArgs([]string{"one", "--wait", "--format", "json"})

			var stdout, stderr bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetErr(tc.newStderr(&stderr, cancel))

			// Run test
			err = cmd.ExecuteContext(ctx)

			// Assert
			tc.assertErr(t, err)
			tc.assertRequests(t, requests.Load())
			tc.assertStderr(t, stderr.String())
			require.NotContains(t, stdout.String(), "retrying", "the notice does not end up in the formatted output")
		})
	}
}

// cancelOnWrite cancels the context, as soon as the command writes to it.
type cancelOnWrite struct {
	w      io.Writer
	cancel context.CancelFunc
}

func (c cancelOnWrite) Write(p []byte) (int, error) {
	c.cancel()

	return c.w.Write(p)
}

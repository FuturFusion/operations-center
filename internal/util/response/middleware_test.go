package response_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/response"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
)

func TestWith_abortsStartedResponse(t *testing.T) {
	t.Parallel()

	// The content is large enough, for the response to be on the wire before the failure.
	content := io.MultiReader(strings.NewReader(strings.Repeat("x", 1<<20)), iotest.ErrReader(errors.New("boom")))

	server := httptest.NewServer(response.With(func(r *http.Request) response.Response {
		return response.ReadCloserResponse(r, io.NopCloser(content), false, "file", -1, nil)
	}))
	defer server.Close()

	resp, err := http.Get(server.URL)
	require.NoError(t, err)

	defer resp.Body.Close()

	require.Equal(t, http.StatusOK, resp.StatusCode)

	// The client must not take the truncated content for a complete response.
	_, err = io.ReadAll(resp.Body)
	require.Error(t, err)
}

func TestWith_clientClosedRequest(t *testing.T) {
	t.Parallel()

	canceledContext := func() context.Context {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		return ctx
	}

	expiredContext := func() context.Context {
		ctx, cancel := context.WithDeadline(context.Background(), time.Time{})
		cancel()

		return ctx
	}

	handlerError := func(err error) response.HandlerFunc {
		return func(r *http.Request) response.Response {
			return response.SmartError(err)
		}
	}

	tests := []struct {
		name    string
		context func() context.Context
		handler response.HandlerFunc

		wantStatusCode int
	}{
		{
			name:    "client canceled - wrapped error",
			context: canceledContext,
			handler: handlerError(fmt.Errorf("query: %w", context.Canceled)),

			wantStatusCode: response.StatusClientClosedRequest,
		},
		{
			name:    "client canceled - retryable error",
			context: canceledContext,
			handler: handlerError(domain.NewRetryableErr(context.Canceled)),

			wantStatusCode: response.StatusClientClosedRequest,
		},
		{
			name:    "client canceled - render error",
			context: canceledContext,
			handler: func(r *http.Request) response.Response {
				return response.ManualResponse(func(w http.ResponseWriter) error {
					return context.Canceled
				})
			},

			wantStatusCode: response.StatusClientClosedRequest,
		},
		{
			name:    "client canceled - unrelated server error",
			context: canceledContext,
			handler: handlerError(errors.New("boom")),

			wantStatusCode: http.StatusInternalServerError,
		},
		{
			name:    "client canceled - client error",
			context: canceledContext,
			handler: func(r *http.Request) response.Response {
				return response.BadRequest(context.Canceled)
			},

			wantStatusCode: http.StatusBadRequest,
		},
		{
			name:    "client canceled - success",
			context: canceledContext,
			handler: func(r *http.Request) response.Response {
				return response.EmptySyncResponse
			},

			wantStatusCode: http.StatusOK,
		},
		{
			name:    "internal operation canceled",
			context: context.Background,
			handler: handlerError(context.Canceled),

			wantStatusCode: http.StatusInternalServerError,
		},
		{
			name:    "deadline exceeded",
			context: expiredContext,
			handler: handlerError(context.DeadlineExceeded),

			wantStatusCode: http.StatusInternalServerError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(tc.context(), http.MethodGet, "/", http.NoBody)

			// Run test
			response.With(tc.handler)(rec, req)

			// Assert
			require.Equal(t, tc.wantStatusCode, rec.Code, "status code of the response")
		})
	}
}

func TestWith_redactsRequestURI(t *testing.T) {
	t.Parallel()

	const token = "b5e2c1a4-6f0d-4c39-9a53-0f1f6f3e7a11"

	tests := []struct {
		name string
		uri  string

		wantLog string
	}{
		{
			name: "token in query",
			uri:  "/1.0/provisioning/servers?token=" + token,

			wantLog: "/1.0/provisioning/servers?token=[REDACTED]",
		},
		{
			name: "token in path",
			uri:  "/1.0/provisioning/tokens/" + token + "/seeds/default",

			wantLog: "/1.0/provisioning/tokens/[REDACTED]/seeds/default",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, true, true)

			handler := response.With(func(*http.Request) response.Response {
				return response.SmartError(errors.New("boom"))
			})

			// Run test
			handler(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodGet, tc.uri, http.NoBody))

			// Assert
			require.Contains(t, logBuf.String(), tc.wantLog)
			require.NotContains(t, logBuf.String(), token)
		})
	}
}

func TestWith_redactsTokenInError(t *testing.T) {
	t.Parallel()

	const token = "b5e2c1a4-6f0d-4c39-9a53-0f1f6f3e7a11"

	tests := []struct {
		name string
		err  error

		wantLog string
	}{
		{
			name: "wrapped error",
			err:  fmt.Errorf("Failed to get token seed %q for token %q: %w", "typo", token, domain.ErrNotFound),

			wantLog: "Failed to get token seed",
		},
		{
			name: "domain error with detail",
			err:  domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Token %q has no uses remaining", token).WithDetail("token", token),

			wantLog: "has no uses remaining",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, false)
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", http.NoBody)

			// Run test
			response.With(func(_ *http.Request) response.Response { return response.SmartError(tc.err) })(httptest.NewRecorder(), req)

			// Assert
			require.Contains(t, logBuf.String(), tc.wantLog)
			require.Contains(t, logBuf.String(), "[REDACTED]")
			require.NotContains(t, logBuf.String(), token)
		})
	}
}

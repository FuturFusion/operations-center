package redfish

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func newTestRetryTransport(t *testing.T, next http.RoundTripper) (*retryTransport, *[]time.Duration) {
	t.Helper()

	transport := newRetryTransport(next, 0)

	var waits []time.Duration

	transport.sleep = func(ctx context.Context, d time.Duration) error {
		err := ctx.Err()
		if err != nil {
			return err
		}

		waits = append(waits, d)

		return nil
	}

	return transport, &waits
}

func retryTestServer(t *testing.T, header http.Header, statuses ...int) (*httptest.Server, *atomic.Int64) {
	t.Helper()

	var requests atomic.Int64

	svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := int(requests.Add(1)) - 1

		status := statuses[min(got, len(statuses)-1)]

		for name, values := range header {
			for _, value := range values {
				w.Header().Add(name, value)
			}
		}

		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":{"code":"Base.1.12.GeneralError"}}`))
	}))

	t.Cleanup(svr.Close)

	return svr, &requests
}

func TestRetryTransport_RoundTrip(t *testing.T) {
	t.Parallel()

	retryAfterNow := time.Date(2026, 9, 3, 21, 4, 30, 0, time.UTC)

	tests := []struct {
		name     string
		method   string
		body     string
		header   http.Header
		statuses []int

		// timeLeft is the time until the deadline, as the transport sees it.
		timeLeft time.Duration

		// now is the time the transport sees. A fixed time gives an exact wait
		// for a Retry-After date, which has a precision of one second.
		now time.Time

		wantRequests int
		wantStatus   int
		wantWaits    []time.Duration
	}{
		{
			name:     "a read, the BMC turns down transiently, is asked again",
			method:   http.MethodGet,
			statuses: []int{http.StatusServiceUnavailable, http.StatusServiceUnavailable, http.StatusOK},

			wantRequests: 3,
			wantStatus:   http.StatusOK,
			wantWaits:    []time.Duration{1 * time.Second, 2 * time.Second},
		},
		{
			name:     "a BMC, that keeps turning the read down, is asked no more than the attempts allow",
			method:   http.MethodGet,
			statuses: []int{http.StatusServiceUnavailable},

			wantRequests: 4,
			// The answer of the BMC is handed out as it is, so the caller sees
			// what it actually said rather than an error of our own.
			wantStatus: http.StatusServiceUnavailable,
			wantWaits:  []time.Duration{1 * time.Second, 2 * time.Second, 4 * time.Second},
		},
		{
			name:     "a BMC asking to slow down is not asked again sooner than that",
			method:   http.MethodGet,
			header:   http.Header{"Retry-After": []string{"3"}},
			statuses: []int{http.StatusTooManyRequests, http.StatusOK},

			wantRequests: 2,
			wantStatus:   http.StatusOK,
			wantWaits:    []time.Duration{3 * time.Second},
		},
		{
			name:     "a BMC asking for longer than the cap is not followed to the letter",
			method:   http.MethodGet,
			header:   http.Header{"Retry-After": []string{"30"}},
			statuses: []int{http.StatusServiceUnavailable, http.StatusOK},

			wantRequests: 2,
			wantStatus:   http.StatusOK,
			wantWaits:    []time.Duration{5 * time.Second},
		},
		{
			name:     "a BMC asking through a date is understood as well",
			method:   http.MethodGet,
			header:   http.Header{"Retry-After": []string{retryAfterNow.Add(4 * time.Second).Format(http.TimeFormat)}},
			statuses: []int{http.StatusServiceUnavailable, http.StatusOK},
			now:      retryAfterNow,

			wantRequests: 2,
			wantStatus:   http.StatusOK,
			wantWaits:    []time.Duration{4 * time.Second},
		},
		{
			name:     "a delete, the BMC turns down transiently, is asked again",
			method:   http.MethodDelete,
			statuses: []int{http.StatusServiceUnavailable, http.StatusOK},

			wantRequests: 2,
			wantStatus:   http.StatusOK,
			wantWaits:    []time.Duration{1 * time.Second},
		},
		{
			name:     "a write is never replayed",
			method:   http.MethodPost,
			body:     `{"Image":"https://oc.example.com/one.iso"}`,
			statuses: []int{http.StatusServiceUnavailable, http.StatusOK},

			wantRequests: 1,
			wantStatus:   http.StatusServiceUnavailable,
		},
		{
			name:     "a read, the BMC failed at, is not asked again",
			method:   http.MethodGet,
			statuses: []int{http.StatusInternalServerError, http.StatusOK},

			wantRequests: 1,
			wantStatus:   http.StatusInternalServerError,
		},
		{
			name:     "a read, the BMC turned down, is not asked again",
			method:   http.MethodGet,
			statuses: []int{http.StatusNotFound, http.StatusOK},

			wantRequests: 1,
			wantStatus:   http.StatusNotFound,
		},
		{
			name:     "the answer of the BMC is preferred over running into the deadline",
			method:   http.MethodGet,
			statuses: []int{http.StatusServiceUnavailable},
			timeLeft: 50 * time.Millisecond,

			wantRequests: 1,
			wantStatus:   http.StatusServiceUnavailable,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svr, requests := retryTestServer(t, tc.header, tc.statuses...)

			transport, waits := newTestRetryTransport(t, http.DefaultTransport)

			if !tc.now.IsZero() {
				transport.now = func() time.Time { return tc.now }
			}

			ctx := t.Context()

			if tc.timeLeft > 0 {
				// The real deadline is far away, so a slow request does not exceed it.
				deadline := time.Now().Add(time.Minute)

				var cancel context.CancelFunc

				ctx, cancel = context.WithDeadline(ctx, deadline)
				defer cancel()

				transport.now = func() time.Time { return deadline.Add(-tc.timeLeft) }
			}

			var body io.Reader
			if tc.body != "" {
				body = strings.NewReader(tc.body)
			}

			req, err := http.NewRequestWithContext(ctx, tc.method, svr.URL, body)
			require.NoError(t, err)

			resp, err := transport.RoundTrip(req)
			require.NoError(t, err)

			defer func() { _ = resp.Body.Close() }()

			require.Equal(t, tc.wantStatus, resp.StatusCode)
			require.Equal(t, int64(tc.wantRequests), requests.Load())
			require.Equal(t, tc.wantWaits, *waits)

			// The body of the answer handed out is still readable, so the caller
			// gets the details the BMC reported with it.
			content, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.NotEmpty(t, content)
		})
	}
}

type roundTripperFunc func(req *http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type timeoutError struct{}

func (timeoutError) Error() string { return "net/http: timeout awaiting response headers" }

func (timeoutError) Timeout() bool { return true }

func (timeoutError) Temporary() bool { return true }

func TestRetryTransport_RoundTripTransportErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		method string
		body   string
		err    error

		wantRequests int
		wantWaits    []time.Duration
		assertErr    require.ErrorAssertionFunc
	}{
		{
			name:   "a delete, the BMC did not answer in time, is asked again",
			method: http.MethodDelete,
			err:    timeoutError{},

			wantRequests: 2,
			wantWaits:    []time.Duration{1 * time.Second},
			assertErr:    require.NoError,
		},
		{
			name:   "a read, whose connection the BMC dropped, is asked again",
			method: http.MethodGet,
			err:    &net.OpError{Op: "read", Err: syscall.ECONNRESET},

			wantRequests: 2,
			wantWaits:    []time.Duration{1 * time.Second},
			assertErr:    require.NoError,
		},
		{
			name:   "a read, whose connection the BMC closed, is asked again",
			method: http.MethodGet,
			err:    io.EOF,

			wantRequests: 2,
			wantWaits:    []time.Duration{1 * time.Second},
			assertErr:    require.NoError,
		},
		{
			name:   "a BMC, that can not be reached in time, is not asked again",
			method: http.MethodGet,
			err:    &net.OpError{Op: "dial", Err: timeoutError{}},

			wantRequests: 1,
			assertErr:    require.Error,
		},
		{
			name:   "a write, the BMC did not answer in time, is never replayed",
			method: http.MethodPost,
			body:   `{"CertificateString":"one"}`,
			err:    timeoutError{},

			wantRequests: 1,
			assertErr:    require.Error,
		},
		{
			name:   "a BMC, that can not be reached, is not asked again",
			method: http.MethodGet,
			err:    &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED},

			wantRequests: 1,
			assertErr:    require.Error,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			requests := 0

			transport, waits := newTestRetryTransport(t, roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				if requests == 1 {
					return nil, tc.err
				}

				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}))

			var body io.Reader
			if tc.body != "" {
				body = strings.NewReader(tc.body)
			}

			req, err := http.NewRequestWithContext(t.Context(), tc.method, "https://bmc.example.com/redfish/v1", body)
			require.NoError(t, err)

			resp, err := transport.RoundTrip(req)
			tc.assertErr(t, err)

			if resp != nil {
				_ = resp.Body.Close()
			}

			require.Equal(t, tc.wantRequests, requests)
			require.Equal(t, tc.wantWaits, *waits)
		})
	}
}

func TestRetryTransport_RoundTripChargesUnansweredAttempts(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 9, 3, 21, 4, 30, 0, time.UTC)
	requests := 0

	transport, waits := newTestRetryTransport(t, roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		now = now.Add(20 * time.Second)

		return nil, timeoutError{}
	}))
	transport.now = func() time.Time { return now }

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://bmc.example.com/redfish/v1", nil)
	require.NoError(t, err)

	resp, err := transport.RoundTrip(req)
	if resp != nil {
		_ = resp.Body.Close()
	}

	require.ErrorIs(t, err, timeoutError{})

	require.Equal(t, 2, requests, "the second attempt, that got no answer, does not fit in the budget anymore")
	require.Equal(t, []time.Duration{1 * time.Second}, *waits)
}

func TestRetryTransport_RoundTripSharesItsBudget(t *testing.T) {
	t.Parallel()

	svr, requests := retryTestServer(t, nil, http.StatusServiceUnavailable)

	transport, waits := newTestRetryTransport(t, http.DefaultTransport)
	transport.budget.Store(int64(3 * time.Second))

	for range 2 {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, svr.URL, nil)
		require.NoError(t, err)

		resp, err := transport.RoundTrip(req)
		require.NoError(t, err)

		_ = resp.Body.Close()
	}

	require.Equal(t, []time.Duration{1 * time.Second, 2 * time.Second}, *waits,
		"the second request found the budget of the connection spent",
	)
	require.Equal(t, int64(3+1), requests.Load(),
		"the first request was issued three times, the second one only once",
	)
}

func Test_parseRetryAfter(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 9, 3, 21, 4, 30, 0, time.UTC)

	tests := []struct {
		name   string
		header string

		want   time.Duration
		wantOK bool
	}{
		{name: "no header", header: "", want: 0, wantOK: false},
		{name: "seconds", header: "30", want: 30 * time.Second, wantOK: true},
		{name: "zero seconds", header: "0", want: 0, wantOK: true},
		{name: "negative seconds", header: "-5", want: 0, wantOK: true},
		{
			name:   "an HTTP date",
			header: now.Add(45 * time.Second).Format(http.TimeFormat),
			want:   45 * time.Second,
			wantOK: true,
		},
		{
			name:   "an HTTP date in the past leaves nothing to wait for",
			header: now.Add(-time.Hour).Format(http.TimeFormat),
			want:   0,
			wantOK: true,
		},
		{name: "not a duration at all", header: "soon", want: 0, wantOK: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, ok := parseRetryAfter(tc.header, now)

			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.want, got)
		})
	}
}

package redfish

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
	"github.com/FuturFusion/operations-center/internal/util/testing/testcert"
	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_newBMCHTTPClient_redactsTheBMCPassword(t *testing.T) {
	t.Parallel()

	// Setup
	svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"Message":"Login of admin with s3cret failed"}`)
	}))
	defer svr.Close()

	var exchanges []api.BMCRecordingExchange

	httpClient, err := newBMCHTTPClient(provisioning.Server{
		BMCConfig: api.BMCConfig{Endpoint: svr.URL, Username: "admin", Password: "s3cret"},
	}, 0, time.Second, func(exchange api.BMCRecordingExchange) {
		exchanges = append(exchanges, exchange)
	})
	require.NoError(t, err)

	// Run test
	resp, err := httpClient.Get(svr.URL + "/redfish/v1/")
	require.NoError(t, err)

	_, err = io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	// Assert
	require.Len(t, exchanges, 1, "one exchange is recorded")
	require.JSONEq(t, `{"Message":"Login of admin with <redacted> failed"}`, exchanges[0].ResponseBody, "the BMC password is redacted in every body")
}

func Test_newBMCHTTPClient_boundsEveryRequest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		certificate string
	}{
		{
			name: "without a pinned certificate",
		},
		{
			name:        "with a pinned certificate",
			certificate: testcert.ClientCertificate,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			server := provisioning.Server{
				BMCConfig: api.BMCConfig{
					Endpoint:    "https://bmc.local:8443",
					Certificate: tc.certificate,
				},
			}

			httpClient, err := newBMCHTTPClient(server, 0, responseHeaderTimeout, nil)
			require.NoError(t, err)

			retry, ok := httpClient.Transport.(*retryTransport)
			require.True(t, ok, "the requests of the client go through the retry")
			require.Positive(t, retry.attempts)
			require.Positive(t, retry.delayMax)

			transport, ok := retry.next.(*http.Transport)
			require.True(t, ok, "the client carries a transport of ours instead of falling back to the default one")

			require.NotNil(t, transport.DialContext)
			require.Equal(t, responseHeaderTimeout, transport.ResponseHeaderTimeout)
			require.Positive(t, transport.TLSHandshakeTimeout)
			require.Equal(t, tc.certificate != "", transport.TLSClientConfig != nil, "the TLS configuration is only pinned down for a known certificate")
		})
	}
}

func Test_responseHeaderTimeoutUntilDeadline(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 10, 15, 7, 0, 0, 0, time.UTC)

	tests := []struct {
		name   string
		ctx    func(t *testing.T) context.Context
		expect time.Duration
	}{
		{
			name: "without a deadline",
			ctx: func(t *testing.T) context.Context {
				t.Helper()

				return t.Context()
			},
			expect: responseHeaderTimeout,
		},
		{
			name: "with a deadline before the default timeout",
			ctx: func(t *testing.T) context.Context {
				t.Helper()

				ctx, cancel := context.WithDeadline(t.Context(), now.Add(10*time.Second))
				t.Cleanup(cancel)

				return ctx
			},
			expect: responseHeaderTimeout,
		},
		{
			name: "with a deadline after the default timeout",
			ctx: func(t *testing.T) context.Context {
				t.Helper()

				ctx, cancel := context.WithDeadline(t.Context(), now.Add(5*time.Minute))
				t.Cleanup(cancel)

				return ctx
			},
			expect: 5 * time.Minute,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			ctx := tc.ctx(t)

			// Run test
			got := responseHeaderTimeoutUntilDeadline(ctx, now)

			// Assert
			require.Equal(t, tc.expect, got, "expect the response header timeout to never undercut the default")
		})
	}
}

func Test_parseTimestamp(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		timestamps []string

		want        time.Time
		wantWarning bool
	}{
		{
			name:       "RFC3339 timestamp",
			timestamps: []string{"2026-08-26T09:00:00Z"},

			want: time.Date(2026, 8, 26, 9, 0, 0, 0, time.UTC),
		},
		{
			name:       "RFC3339Nano timestamp",
			timestamps: []string{"2026-08-26T09:00:00.123456789Z"},

			want: time.Date(2026, 8, 26, 9, 0, 0, 123456789, time.UTC),
		},
		{
			name:       "property not reported at all",
			timestamps: []string{""},

			want: time.Time{},
		},
		{
			name:       "all zero timestamp with offset",
			timestamps: []string{"0000-00-00T00:00:00+00:00"},

			want: time.Time{},
		},
		{
			name:       "all zero timestamp in UTC",
			timestamps: []string{"0000-00-00T00:00:00Z"},

			want: time.Time{},
		},
		{
			name:       "all zero timestamp without offset",
			timestamps: []string{"0000-00-00T00:00:00"},

			want: time.Time{},
		},
		{
			name:       "all zero date only",
			timestamps: []string{"0000-00-00"},

			want: time.Time{},
		},
		{
			name:       "malformed timestamp",
			timestamps: []string{"26.08.2026 09:05:30"},

			want:        time.Time{},
			wantWarning: true,
		},
		{
			name:       "all zero timestamp followed by a valid one",
			timestamps: []string{"0000-00-00T00:00:00+00:00", "2026-08-26T09:00:00Z"},

			want: time.Date(2026, 8, 26, 9, 0, 0, 0, time.UTC),
		},
		{
			name:       "all zero timestamp followed by a malformed one",
			timestamps: []string{"0000-00-00T00:00:00+00:00", "not a timestamp"},

			want:        time.Time{},
			wantWarning: true,
		},
		{
			name:       "malformed timestamp followed by a valid one",
			timestamps: []string{"not a timestamp", "2026-08-26T09:00:00Z"},

			want: time.Date(2026, 8, 26, 9, 0, 0, 0, time.UTC),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			buf := &bytes.Buffer{}
			log := slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelWarn}))

			got := parseTimestamp(t.Context(), log, "Property", tc.timestamps...)

			require.Equal(t, tc.want, got)

			if tc.wantWarning {
				require.Contains(t, buf.String(), "Failed to parse timestamp reported by BMC")
			} else {
				require.Empty(t, buf.String())
			}
		})
	}
}

func Test_getClient_warnsInsideOfTransaction(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		run func(ctx context.Context, getClient func(ctx context.Context)) error

		assertLog log.MatcherFunc
	}{
		{
			name: "inside of a transaction",
			run: func(ctx context.Context, getClient func(ctx context.Context)) error {
				return transaction.Do(ctx, func(ctx context.Context) error {
					getClient(ctx)

					return nil
				})
			},

			assertLog: log.Contains("Redfish API call inside of a transaction"),
		},
		{
			name: "outside of a transaction",
			run: func(ctx context.Context, getClient func(ctx context.Context)) error {
				getClient(ctx)

				return nil
			},

			assertLog: log.NotContains("Redfish API call inside of a transaction"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, false)

			server := provisioning.Server{
				Name: "name",
				BMCConfig: api.BMCConfig{
					Endpoint: "://invalid",
				},
			}

			// Run test
			err := tc.run(ctx, func(ctx context.Context) {
				_, _, err := New().getClient(ctx, server)
				require.Error(t, err, "the invalid endpoint makes getClient return before it sends a request")
			})

			// Assert
			require.NoError(t, err)
			tc.assertLog(t, logBuf)
		})
	}
}

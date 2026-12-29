package logger

import (
	"bufio"
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAccessLogMiddleware_ResponseController(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		call func(rc *http.ResponseController) error

		wantFlushed  bool
		wantHijacked bool
	}{
		{
			name: "flush",
			call: (*http.ResponseController).Flush,

			wantFlushed:  true,
			wantHijacked: false,
		},
		{
			name: "hijack",
			call: func(rc *http.ResponseController) error {
				_, _, err := rc.Hijack()
				return err
			},

			wantFlushed:  false,
			wantHijacked: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			w := &controllerWriter{ResponseWriter: httptest.NewRecorder()}

			var err error
			handler := AccessLogMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				err = tc.call(http.NewResponseController(w))
			}))

			// Run test
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))

			// Assert
			require.NoError(t, err, "the response controller reaches the wrapped writer")
			require.Equal(t, tc.wantFlushed, w.flushed, "the wrapped writer is flushed")
			require.Equal(t, tc.wantHijacked, w.hijacked, "the wrapped writer is hijacked")
		})
	}
}

func TestAccessLogMiddleware_redactsRequestURI(t *testing.T) {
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
			logBuf := &bytes.Buffer{}
			ctx := ContextWithTestLogger(t, logBuf, true, false)

			var gotURI string
			handler := AccessLogMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				gotURI = r.RequestURI
			}))

			// Run test
			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodPost, tc.uri, http.NoBody))

			// Assert
			require.Equal(t, tc.uri, gotURI, "the next handler gets the original URI")
			require.Contains(t, logBuf.String(), tc.wantLog)
			require.NotContains(t, logBuf.String(), token)
		})
	}
}

type controllerWriter struct {
	http.ResponseWriter

	flushed  bool
	hijacked bool
}

func (w *controllerWriter) Flush() {
	w.flushed = true
}

func (w *controllerWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.hijacked = true

	return nil, nil, nil
}

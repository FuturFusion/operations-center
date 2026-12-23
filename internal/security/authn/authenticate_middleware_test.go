package authn_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/security/authn"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
)

type trustedAuther struct{}

func (trustedAuther) Auth(w http.ResponseWriter, r *http.Request) (bool, string, string, error) {
	return true, "testuser", "testprotocol", nil
}

func TestAuthenticator_Middleware_crossOrigin(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		method  string
		headers map[string]string

		wantStatusCode int
	}{
		{
			name:   "success - POST without browser headers",
			method: http.MethodPost,
			headers: map[string]string{
				"Content-Type": "application/json",
			},

			wantStatusCode: http.StatusNoContent,
		},
		{
			name:   "success - POST with Sec-Fetch-Site same-origin",
			method: http.MethodPost,
			headers: map[string]string{
				"Sec-Fetch-Site": "same-origin",
				"Content-Type":   "application/json",
			},

			wantStatusCode: http.StatusNoContent,
		},
		{
			name:   "success - POST with Sec-Fetch-Site none",
			method: http.MethodPost,
			headers: map[string]string{
				"Sec-Fetch-Site": "none",
				"Content-Type":   "application/json",
			},

			wantStatusCode: http.StatusNoContent,
		},
		{
			name:   "success - POST with Origin matching Host",
			method: http.MethodPost,
			headers: map[string]string{
				"Origin":       "https://oc.example:8443",
				"Content-Type": "application/json",
			},

			wantStatusCode: http.StatusNoContent,
		},
		{
			name:   "success - GET with Sec-Fetch-Site cross-site",
			method: http.MethodGet,
			headers: map[string]string{
				"Sec-Fetch-Site": "cross-site",
				"Origin":         "https://attacker.example",
			},

			wantStatusCode: http.StatusNoContent,
		},
		{
			name:   "error - POST with Sec-Fetch-Site cross-site",
			method: http.MethodPost,
			headers: map[string]string{
				"Sec-Fetch-Site": "cross-site",
				"Origin":         "https://attacker.example",
				"Content-Type":   "text/plain",
			},

			wantStatusCode: http.StatusForbidden,
		},
		{
			name:   "error - PUT with Sec-Fetch-Site same-site",
			method: http.MethodPut,
			headers: map[string]string{
				"Sec-Fetch-Site": "same-site",
				"Origin":         "https://other.oc.example",
			},

			wantStatusCode: http.StatusForbidden,
		},
		{
			name:   "error - DELETE with foreign Origin and without Sec-Fetch-Site",
			method: http.MethodDelete,
			headers: map[string]string{
				"Origin": "https://attacker.example",
			},

			wantStatusCode: http.StatusForbidden,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			authenticator := authn.New([]authn.Auther{trustedAuther{}})
			handler := authenticator.Middleware()(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			})

			req := httptest.NewRequest(tc.method, "https://oc.example:8443/internal/sql", http.NoBody)
			for key, value := range tc.headers {
				req.Header.Set(key, value)
			}

			rec := httptest.NewRecorder()

			// Run test
			handler(rec, req)

			// Assert
			require.Equal(t, tc.wantStatusCode, rec.Code, "unexpected status code, body: %s", rec.Body.String())
		})
	}
}

func TestAuthenticator_Middleware_contentType(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		opts       []authn.MiddlewareOption
		remoteAddr string
		headers    map[string]string

		wantStatusCode int
	}{
		{
			name:       "success - POST with application/json",
			opts:       nil,
			remoteAddr: "192.0.2.1:1234",
			headers: map[string]string{
				"Content-Type": "application/json",
			},

			wantStatusCode: http.StatusNoContent,
		},
		{
			name:       "success - POST without Content-Type through unix socket",
			opts:       nil,
			remoteAddr: "@",
			headers:    map[string]string{},

			wantStatusCode: http.StatusNoContent,
		},
		{
			name: "success - POST without Content-Type for exempt request",
			opts: []authn.MiddlewareOption{
				authn.WithIsContentTypeCheckExempt(func(r *http.Request) bool { return true }),
			},
			remoteAddr: "192.0.2.1:1234",
			headers:    map[string]string{},

			wantStatusCode: http.StatusNoContent,
		},
		{
			name:       "error - POST without Content-Type",
			opts:       nil,
			remoteAddr: "192.0.2.1:1234",
			headers:    map[string]string{},

			wantStatusCode: http.StatusUnsupportedMediaType,
		},
		{
			name:       "error - POST with text/plain",
			opts:       nil,
			remoteAddr: "192.0.2.1:1234",
			headers: map[string]string{
				"Content-Type": "text/plain",
			},

			wantStatusCode: http.StatusUnsupportedMediaType,
		},
		{
			name: "error - POST with text/plain for request not exempt",
			opts: []authn.MiddlewareOption{
				authn.WithIsContentTypeCheckExempt(func(r *http.Request) bool { return false }),
			},
			remoteAddr: "192.0.2.1:1234",
			headers: map[string]string{
				"Content-Type": "text/plain",
			},

			wantStatusCode: http.StatusUnsupportedMediaType,
		},
		{
			name:       "error - cross-origin POST with text/plain is rejected by the cross-origin check first",
			opts:       nil,
			remoteAddr: "192.0.2.1:1234",
			headers: map[string]string{
				"Content-Type":   "text/plain",
				"Sec-Fetch-Site": "cross-site",
				"Origin":         "https://attacker.example",
			},

			wantStatusCode: http.StatusForbidden,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			authenticator := authn.New([]authn.Auther{trustedAuther{}})
			handler := authenticator.Middleware(tc.opts...)(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			})

			req := httptest.NewRequest(http.MethodPost, "https://oc.example:8443/internal/sql", http.NoBody)
			req.RemoteAddr = tc.remoteAddr
			req.TLS = nil
			for key, value := range tc.headers {
				req.Header.Set(key, value)
			}

			rec := httptest.NewRecorder()

			// Run test
			handler(rec, req)

			// Assert
			require.Equal(t, tc.wantStatusCode, rec.Code, "unexpected status code, body: %s", rec.Body.String())
		})
	}
}

type headerAuther struct{}

func (headerAuther) Auth(_ http.ResponseWriter, r *http.Request) (bool, string, string, error) {
	switch r.Header.Get("X-Error") {
	case "rejected":
		return false, "", "", errors.New("credentials rejected")

	case "unavailable":
		return false, "", "", domain.NewErrorf(domain.ErrUnavailable, "", "Issuer is unavailable")
	}

	return r.Header.Get("X-Trusted") != "", "user", "test", nil
}

func TestAuthenticator_Middleware_starting(t *testing.T) {
	t.Parallel()

	authenticationRequired := func(*http.Request) bool { return true }
	authenticationExempt := func(*http.Request) bool { return false }

	withTrusted := func(r *http.Request) { r.Header.Set("X-Trusted", "1") }
	withForwardedAddress := func(r *http.Request) { r.Header.Set(authn.HeaderForwardedAddress, "192.0.2.1:1234") }
	withoutCredentials := func(*http.Request) {}
	withRejectedCredentials := func(r *http.Request) { r.Header.Set("X-Error", "rejected") }
	withUnavailableIssuer := func(r *http.Request) { r.Header.Set("X-Error", "unavailable") }
	withClientCertificate := func(r *http.Request) {
		r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{}}}
	}

	const (
		nextHandlerCalled = "next handler called"
		unavailableBody   = `"error_code":503,"error":"Operations Center is starting up"`
		unauthorizedBody  = `"error_code":401,"error":"Unauthorized"`
	)

	tests := []struct {
		name                     string
		opts                     []authn.Option
		isAuthenticationRequired func(*http.Request) bool
		middlewareOpts           []authn.MiddlewareOption
		prepareRequest           func(r *http.Request)

		wantStatusCode int
		wantBody       string
	}{
		{
			name:                     "starting - authentication required - trusted",
			opts:                     []authn.Option{authn.WithStarting()},
			isAuthenticationRequired: authenticationRequired,
			middlewareOpts:           nil,
			prepareRequest:           withTrusted,

			wantStatusCode: http.StatusOK,
			wantBody:       nextHandlerCalled,
		},
		{
			name:                     "starting - authentication required - no credentials",
			opts:                     []authn.Option{authn.WithStarting()},
			isAuthenticationRequired: authenticationRequired,
			middlewareOpts:           nil,
			prepareRequest:           withoutCredentials,

			wantStatusCode: http.StatusServiceUnavailable,
			wantBody:       unavailableBody,
		},
		{
			name:                     "starting - authentication required - trusted and forwarded",
			opts:                     []authn.Option{authn.WithStarting()},
			isAuthenticationRequired: authenticationRequired,
			middlewareOpts:           nil,
			prepareRequest: func(r *http.Request) {
				withTrusted(r)
				withForwardedAddress(r)
			},

			wantStatusCode: http.StatusServiceUnavailable,
			wantBody:       unavailableBody,
		},
		{
			name:                     "starting - authentication exempt - no credentials",
			opts:                     []authn.Option{authn.WithStarting()},
			isAuthenticationRequired: authenticationExempt,
			middlewareOpts:           nil,
			prepareRequest:           withoutCredentials,

			wantStatusCode: http.StatusOK,
			wantBody:       nextHandlerCalled,
		},
		{
			name:                     "starting - authentication exempt - trusted with client certificate",
			opts:                     []authn.Option{authn.WithStarting()},
			isAuthenticationRequired: authenticationExempt,
			middlewareOpts:           nil,
			prepareRequest: func(r *http.Request) {
				withTrusted(r)
				withClientCertificate(r)
			},

			wantStatusCode: http.StatusOK,
			wantBody:       nextHandlerCalled,
		},
		{
			name:                     "starting - authentication exempt - client certificate",
			opts:                     []authn.Option{authn.WithStarting()},
			isAuthenticationRequired: authenticationExempt,
			middlewareOpts:           nil,
			prepareRequest:           withClientCertificate,

			wantStatusCode: http.StatusOK,
			wantBody:       nextHandlerCalled,
		},
		{
			name:                     "starting, refusing - authentication required - trusted",
			opts:                     []authn.Option{authn.WithStarting()},
			isAuthenticationRequired: authenticationRequired,
			middlewareOpts:           []authn.MiddlewareOption{authn.WithRefuseWhileStarting()},
			prepareRequest:           withTrusted,

			wantStatusCode: http.StatusServiceUnavailable,
			wantBody:       unavailableBody,
		},
		{
			name:                     "starting, refusing - authentication exempt - no credentials",
			opts:                     []authn.Option{authn.WithStarting()},
			isAuthenticationRequired: authenticationExempt,
			middlewareOpts:           []authn.MiddlewareOption{authn.WithRefuseWhileStarting()},
			prepareRequest:           withoutCredentials,

			wantStatusCode: http.StatusServiceUnavailable,
			wantBody:       unavailableBody,
		},
		{
			name:                     "starting, refusing - authentication exempt - client certificate",
			opts:                     []authn.Option{authn.WithStarting()},
			isAuthenticationRequired: authenticationExempt,
			middlewareOpts:           []authn.MiddlewareOption{authn.WithRefuseWhileStarting()},
			prepareRequest:           withClientCertificate,

			wantStatusCode: http.StatusServiceUnavailable,
			wantBody:       unavailableBody,
		},
		{
			name:                     "started, refusing - authentication required - trusted",
			opts:                     nil,
			isAuthenticationRequired: authenticationRequired,
			middlewareOpts:           []authn.MiddlewareOption{authn.WithRefuseWhileStarting()},
			prepareRequest:           withTrusted,

			wantStatusCode: http.StatusOK,
			wantBody:       nextHandlerCalled,
		},
		{
			name:                     "started - authentication required - no credentials",
			opts:                     nil,
			isAuthenticationRequired: authenticationRequired,
			middlewareOpts:           nil,
			prepareRequest:           withoutCredentials,

			wantStatusCode: http.StatusUnauthorized,
			wantBody:       unauthorizedBody,
		},
		{
			name:                     "started - authentication required - rejected credentials",
			opts:                     nil,
			isAuthenticationRequired: authenticationRequired,
			middlewareOpts:           nil,
			prepareRequest:           withRejectedCredentials,

			wantStatusCode: http.StatusUnauthorized,
			wantBody:       `"error_code":401,"error":"credentials rejected"`,
		},
		{
			name:                     "started - authentication required - issuer unavailable",
			opts:                     nil,
			isAuthenticationRequired: authenticationRequired,
			middlewareOpts:           nil,
			prepareRequest:           withUnavailableIssuer,

			wantStatusCode: http.StatusServiceUnavailable,
			wantBody:       `"error_code":503,"error":"Issuer is unavailable"`,
		},
		{
			name:                     "started - authentication exempt - client certificate",
			opts:                     nil,
			isAuthenticationRequired: authenticationExempt,
			middlewareOpts:           nil,
			prepareRequest:           withClientCertificate,

			wantStatusCode: http.StatusOK,
			wantBody:       nextHandlerCalled,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			authenticator := authn.New([]authn.Auther{headerAuther{}}, tc.opts...)
			middlewareOpts := append([]authn.MiddlewareOption{
				authn.WithIsAuthenticationRequired(tc.isAuthenticationRequired),
			}, tc.middlewareOpts...)

			handler := authenticator.Middleware(middlewareOpts...)(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(nextHandlerCalled))
			})

			r := httptest.NewRequest(http.MethodGet, "/1.0", http.NoBody)
			tc.prepareRequest(r)

			w := httptest.NewRecorder()

			// Run test
			handler(w, r)

			// Assert
			require.Equal(t, tc.wantStatusCode, w.Code, "unexpected status code, body: %s", w.Body.String())
			require.Contains(t, w.Body.String(), tc.wantBody, "unexpected response body")
		})
	}
}

func TestAuthenticator_Replace_concurrent(t *testing.T) {
	authenticator := authn.New([]authn.Auther{headerAuther{}}, authn.WithStarting())
	handler := authenticator.Middleware()(func(w http.ResponseWriter, r *http.Request) {})

	done := make(chan struct{})
	go func() {
		defer close(done)

		for range 100 {
			authenticator.Replace(authn.New([]authn.Auther{headerAuther{}}))
		}
	}()

	for range 100 {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("X-Trusted", "1")

		w := httptest.NewRecorder()
		handler(w, r)
		require.Equal(t, http.StatusOK, w.Code)
	}

	<-done

	// After the replacement, the authenticator is no longer starting.
	w := httptest.NewRecorder()
	handler(w, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusUnauthorized, w.Code)
}

type errAuther struct {
	err error
}

func (a errAuther) Auth(http.ResponseWriter, *http.Request) (bool, string, string, error) {
	return false, "", "", a.err
}

func TestAuthenticator_Middleware_authFailureLogLevel(t *testing.T) {
	t.Parallel()

	unavailable := func(cause error) error {
		return domain.NewErrorf(domain.ErrUnavailable, "", "Issuer is unavailable").WithCause(cause)
	}

	keepRequest := func(context.CancelFunc) {}
	cancelRequest := func(cancel context.CancelFunc) { cancel() }

	tests := []struct {
		name          string
		authErr       error
		cancelRequest func(cancel context.CancelFunc)

		wantStatusCode int
		wantLogRecord  string
	}{
		{
			name:          "rejected credentials",
			authErr:       errors.New("credentials rejected"),
			cancelRequest: keepRequest,

			wantStatusCode: http.StatusUnauthorized,
			wantLogRecord:  " WRN Authentication failed",
		},
		{
			name:          "issuer unavailable",
			authErr:       unavailable(errors.New("connection refused")),
			cancelRequest: keepRequest,

			wantStatusCode: http.StatusServiceUnavailable,
			wantLogRecord:  " ERR Authentication failed",
		},
		{
			name:          "issuer unavailable - client closed the request",
			authErr:       unavailable(context.Canceled),
			cancelRequest: cancelRequest,

			wantStatusCode: http.StatusServiceUnavailable,
			wantLogRecord:  " WRN Authentication failed",
		},
		{
			name:          "issuer unavailable - canceled by the server",
			authErr:       unavailable(context.Canceled),
			cancelRequest: keepRequest,

			wantStatusCode: http.StatusServiceUnavailable,
			wantLogRecord:  " ERR Authentication failed",
		},
		{
			name:          "issuer unavailable - client closed the request - other cause",
			authErr:       unavailable(errors.New("connection refused")),
			cancelRequest: cancelRequest,

			wantStatusCode: http.StatusServiceUnavailable,
			wantLogRecord:  " ERR Authentication failed",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx, cancel := context.WithCancel(logger.ContextWithTestLogger(t, logBuf, false, false))
			defer cancel()

			authenticator := authn.New([]authn.Auther{errAuther{err: tc.authErr}})
			handler := authenticator.Middleware()(func(http.ResponseWriter, *http.Request) {})

			r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/1.0", http.NoBody)
			tc.cancelRequest(cancel)

			w := httptest.NewRecorder()

			// Run test
			handler(w, r)

			// Assert
			require.Equal(t, tc.wantStatusCode, w.Code, "unexpected status code, body: %s", w.Body.String())
			require.Contains(t, logBuf.String(), tc.wantLogRecord, "unexpected log record, log: %s", logBuf.String())
		})
	}
}

func TestAuthenticator_Middleware_redactsRequestURI(t *testing.T) {
	t.Parallel()

	const token = "b5e2c1a4-6f0d-4c39-9a53-0f1f6f3e7a11"

	const (
		queryURI = "/1.0/provisioning/servers?token=" + token
		pathURI  = "/1.0/provisioning/tokens/" + token + "/seeds/default"

		redactedQueryURI = "/1.0/provisioning/servers?token=[REDACTED]"
		redactedPathURI  = "/1.0/provisioning/tokens/[REDACTED]/seeds/default"
	)

	refuseWhileStarting := []authn.MiddlewareOption{authn.WithRefuseWhileStarting()}

	tests := []struct {
		name           string
		authers        []authn.Auther
		opts           []authn.Option
		middlewareOpts []authn.MiddlewareOption
		method         string
		uri            string
		headers        map[string]string

		wantMessage string
		wantURI     string
	}{
		{
			name:           "cross-origin request",
			authers:        []authn.Auther{trustedAuther{}},
			opts:           nil,
			middlewareOpts: nil,
			method:         http.MethodPost,
			uri:            queryURI,
			headers:        map[string]string{"Sec-Fetch-Site": "cross-site"},

			wantMessage: "Rejecting cross-origin request",
			wantURI:     redactedQueryURI,
		},
		{
			name:           "unsupported content type",
			authers:        []authn.Auther{trustedAuther{}},
			opts:           nil,
			middlewareOpts: nil,
			method:         http.MethodPost,
			uri:            queryURI,
			headers:        map[string]string{"Content-Type": "text/plain"},

			wantMessage: "Rejecting request with unsupported content type",
			wantURI:     redactedQueryURI,
		},
		{
			name:           "authentication failed - token in query",
			authers:        []authn.Auther{errAuther{err: errors.New("credentials rejected")}},
			opts:           nil,
			middlewareOpts: nil,
			method:         http.MethodGet,
			uri:            queryURI,
			headers:        nil,

			wantMessage: "Authentication failed",
			wantURI:     redactedQueryURI,
		},
		{
			name:           "authentication failed - token in path",
			authers:        []authn.Auther{errAuther{err: errors.New("credentials rejected")}},
			opts:           nil,
			middlewareOpts: nil,
			method:         http.MethodGet,
			uri:            pathURI,
			headers:        nil,

			wantMessage: "Authentication failed",
			wantURI:     redactedPathURI,
		},
		{
			name:           "untrusted client",
			authers:        nil,
			opts:           nil,
			middlewareOpts: nil,
			method:         http.MethodGet,
			uri:            pathURI,
			headers:        nil,

			wantMessage: "Rejecting request from untrusted client",
			wantURI:     redactedPathURI,
		},
		{
			name:           "handled request",
			authers:        []authn.Auther{trustedAuther{}},
			opts:           nil,
			middlewareOpts: nil,
			method:         http.MethodGet,
			uri:            pathURI,
			headers:        nil,

			wantMessage: "Handling API request",
			wantURI:     redactedPathURI,
		},
		{
			name:           "starting",
			authers:        nil,
			opts:           []authn.Option{authn.WithStarting()},
			middlewareOpts: refuseWhileStarting,
			method:         http.MethodGet,
			uri:            pathURI,
			headers:        nil,

			wantMessage: "Rejecting request while starting",
			wantURI:     redactedPathURI,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, true)

			authenticator := authn.New(tc.authers, tc.opts...)
			handler := authenticator.Middleware(tc.middlewareOpts...)(func(http.ResponseWriter, *http.Request) {})

			r := httptest.NewRequestWithContext(ctx, tc.method, tc.uri, http.NoBody)
			for name, value := range tc.headers {
				r.Header.Set(name, value)
			}

			// Run test
			handler(httptest.NewRecorder(), r)

			// Assert
			require.Contains(t, logBuf.String(), tc.wantMessage)
			require.Contains(t, logBuf.String(), tc.wantURI)
			require.NotContains(t, logBuf.String(), token)
		})
	}
}

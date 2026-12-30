package authn

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/response"
	"github.com/FuturFusion/operations-center/shared/api"
)

var componentAuthn = logger.RegisterComponent("security.authn")

type MiddlewareOption func(c *middlewareConfig)

type middlewareConfig struct {
	isAuthenticationRequired func(r *http.Request) bool
	isContentTypeCheckExempt func(r *http.Request) bool
	refuseWhileStarting      bool
	shouldHold               func(r *http.Request) bool
	holdTimeout              time.Duration
	holdStop                 <-chan struct{}
}

func WithIsAuthenticationRequired(isAuthenticationRequired func(r *http.Request) bool) MiddlewareOption {
	return func(c *middlewareConfig) {
		c.isAuthenticationRequired = isAuthenticationRequired
	}
}

// WithIsContentTypeCheckExempt sets a function, which reports requests that
// skip the Content-Type check. Use it only for callers that are not browsers or
// for media types a browser can send without a CORS preflight.
func WithIsContentTypeCheckExempt(isContentTypeCheckExempt func(r *http.Request) bool) MiddlewareOption {
	return func(c *middlewareConfig) {
		c.isContentTypeCheckExempt = isContentTypeCheckExempt
	}
}

// WithRefuseWhileStarting answers every request while the daemon is starting, before any authentication, like Incus.
func WithRefuseWhileStarting() MiddlewareOption {
	return func(c *middlewareConfig) {
		c.refuseWhileStarting = true
	}
}

// WithHoldWhileStarting makes WithRefuseWhileStarting hold the requests matching shouldHold until the daemon is started. They are refused after timeout or once stop is closed.
func WithHoldWhileStarting(shouldHold func(r *http.Request) bool, timeout time.Duration, stop <-chan struct{}) MiddlewareOption {
	return func(c *middlewareConfig) {
		c.shouldHold = shouldHold
		c.holdTimeout = timeout
		c.holdStop = stop
	}
}

// Middleware returns a http handler middleware, which will try to authenticate
// a request by probing all provided authers in sequence.
// Two checks protect against cross-site request forgery. Both run before
// authentication. Cross-origin browser requests with an unsafe method are
// rejected. Requests with an unsafe method, which a browser can send without a
// CORS preflight, are rejected based on the Content-Type.
// When successful, the authenticated username and the protocol of the
// authentication is stored in the request context.
// For requests, which are not authenticated, only the authentication status is
// stored in the request context.
func (a *Authenticator) Middleware(opts ...MiddlewareOption) func(next http.HandlerFunc) http.HandlerFunc {
	cfg := &middlewareConfig{
		isAuthenticationRequired: func(r *http.Request) bool { return true },
		isContentTypeCheckExempt: func(r *http.Request) bool { return false },
		shouldHold:               func(r *http.Request) bool { return false },
	}

	for _, opt := range opts {
		opt(cfg)
	}

	// Browsers also send TLS client certificates with cross-site requests.
	// Reject these requests to prevent cross-site request forgery.
	crossOriginProtection := http.NewCrossOriginProtection()

	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			// The whole request uses one configuration, also if it is replaced meanwhile. Only a held request loads it again.
			current := a.current.Load()

			var username, protocol string
			var trusted bool
			var err error

			ctx := r.Context()

			// The component is only applied to the records emitted here. The
			// context handed to the next handler keeps the component of the
			// caller, so the whole request is not attributed to authn.
			logCtx := logger.ContextWithComponent(ctx, componentAuthn)

			if cfg.refuseWhileStarting && current.starting && cfg.shouldHold(r) {
				slog.DebugContext(logCtx, "Holding request while starting", slog.String("ip", r.RemoteAddr), slog.String("path", r.RequestURI), slog.String("method", r.Method))

				expired := waitStarted(ctx, current.started, cfg.holdTimeout, cfg.holdStop)
				if ctx.Err() != nil {
					w.WriteHeader(response.StatusClientClosedRequest)
					return
				}

				current = a.current.Load()

				if expired && current.starting {
					slog.WarnContext(logCtx, "Refusing held request, startup takes too long", slog.Duration("timeout", cfg.holdTimeout), slog.String("ip", r.RemoteAddr), slog.String("path", r.RequestURI), slog.String("method", r.Method))
				}
			}

			// Until the security configuration is loaded, a trust answer could be wrong.
			if cfg.refuseWhileStarting && current.starting {
				renderStarting(logCtx, w, r)
				return
			}

			err = crossOriginProtection.Check(r)
			if err != nil {
				slog.WarnContext(logCtx, "Rejecting cross-origin request", logger.Err(err), slog.String("ip", r.RemoteAddr), slog.String("path", r.RequestURI), slog.String("method", r.Method))

				err = response.Forbidden(err).Render(w)
				if err != nil {
					slog.WarnContext(logCtx, "Render forbidden response failed", logger.Err(err))
				}

				return
			}

			if !cfg.isContentTypeCheckExempt(r) {
				err = checkContentType(r)
				if err != nil {
					slog.WarnContext(logCtx, "Rejecting request with unsupported content type", logger.Err(err), slog.String("ip", r.RemoteAddr), slog.String("path", r.RequestURI), slog.String("method", r.Method))

					err = response.UnsupportedMediaType(err).Render(w)
					if err != nil {
						slog.WarnContext(logCtx, "Render unsupported media type response failed", logger.Err(err))
					}

					return
				}
			}

			// Authentication
			for _, auther := range current.authers {
				trusted, username, protocol, err = auther.Auth(w, r)
				if err != nil {
					slog.Log(logCtx, authFailureLogLevel(ctx, err), "Authentication failed", logger.Err(err), slog.String("ip", r.RemoteAddr), slog.String("path", r.RequestURI), slog.String("method", r.Method))

					resp := response.Unauthorized(err)
					if errors.Is(err, domain.ErrUnavailable) {
						resp = response.Unavailable(err)
					}

					err = resp.Render(w)
					if err != nil {
						slog.WarnContext(logCtx, "Render error response failed", logger.Err(err))
					}

					return
				}

				if trusted {
					break
				}
			}

			// While starting, the identity forwarded by a cluster member can not be authorized yet.
			if trusted && current.starting && r.Header.Get(HeaderForwardedAddress) != "" {
				renderStarting(logCtx, w, r)
				return
			}

			// A cluster member forwarding a request passes on the identity of its client, which is not authenticated without one.
			if trusted && current.checkTrustedForward != nil && r.Header.Get(HeaderForwardedAddress) != "" && current.checkTrustedForward(r) {
				username = r.Header.Get(HeaderForwardedUsername)
				protocol = r.Header.Get(HeaderForwardedProtocol)
				// Clients on the unix socket have no username.
				trusted = protocol != ""
				ctx = context.WithValue(ctx, CtxForwardedAddress, r.Header.Get(HeaderForwardedAddress))

				cert, err := forwardedCertificate(r)
				if err != nil {
					err = response.BadRequest(err).Render(w)
					if err != nil {
						slog.WarnContext(logCtx, "Render error response failed", logger.Err(err))
					}

					return
				}

				if cert != nil {
					ctx = context.WithValue(ctx, CtxForwardedCertificate, cert)
				}
			}

			if cfg.isAuthenticationRequired(r) && !trusted && current.starting {
				renderStarting(logCtx, w, r)
				return
			}

			if cfg.isAuthenticationRequired(r) && !trusted {
				slog.WarnContext(logCtx, "Rejecting request from untrusted client", slog.String("ip", r.RemoteAddr), slog.String("path", r.RequestURI), slog.String("method", r.Method))
				err = response.Unauthorized(nil).Render(w)
				if err != nil {
					slog.WarnContext(logCtx, "Render forbidden response failed", logger.Err(err))
				}

				return
			}

			slog.DebugContext(logCtx, "Handling API request", slog.String("method", r.Method), slog.String("url", r.URL.RequestURI()), slog.String("ip", r.RemoteAddr))

			// Add authentication/authorization context data.
			ctx = context.WithValue(ctx, CtxAuthenticated, trusted)
			if trusted {
				ctx = context.WithValue(ctx, CtxUsername, username)
				ctx = context.WithValue(ctx, CtxProtocol, protocol)
			}

			r = r.WithContext(ctx)

			// Call next handler
			next(w, r)
		}
	}
}

// waitStarted blocks until started or stop is closed, the timeout expires or the request is canceled. It reports whether the timeout expired.
func waitStarted(ctx context.Context, started <-chan struct{}, timeout time.Duration, stop <-chan struct{}) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-timer.C:
		return true

	case <-started:
	case <-stop:
	case <-ctx.Done():
	}

	return false
}

// renderStarting answers a request, which can not be authenticated before the security configuration is loaded, as unavailable.
func renderStarting(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	slog.DebugContext(ctx, "Rejecting request while starting", slog.String("ip", r.RemoteAddr), slog.String("path", r.RequestURI), slog.String("method", r.Method))

	err := response.SmartError(api.StatusErrorf(http.StatusServiceUnavailable, "Operations Center is starting up")).Render(w)
	if err != nil {
		slog.WarnContext(ctx, "Render error response failed", logger.Err(err))
	}
}

// OIDCAccessCookieName is the name of the cookie with the OIDC access token.
const OIDCAccessCookieName = "oidc_access"

// forwardedCertificate returns the client certificate passed on by a cluster member, nil if there is none.
func forwardedCertificate(r *http.Request) (*x509.Certificate, error) {
	value := r.Header.Get(HeaderForwardedCertificate)
	if value == "" {
		return nil, nil
	}

	der, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return nil, fmt.Errorf("Invalid forwarded client certificate: %w", err)
	}

	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("Invalid forwarded client certificate: %w", err)
	}

	return cert, nil
}

// authFailureLogLevel logs an unavailable authentication backend as an error.
// Only an administrator can fix it. The failure of a client is a warning, also
// if the client closed the request while the backend was asked.
func authFailureLogLevel(ctx context.Context, err error) slog.Level {
	if !errors.Is(err, domain.ErrUnavailable) {
		return slog.LevelWarn
	}

	if errors.Is(ctx.Err(), context.Canceled) && errors.Is(err, context.Canceled) {
		return slog.LevelWarn
	}

	return slog.LevelError
}

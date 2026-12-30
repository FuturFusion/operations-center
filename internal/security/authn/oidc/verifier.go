package oidc

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/lxc/incus/v7/shared/util"
	"github.com/zitadel/oidc/v3/pkg/client"
	"github.com/zitadel/oidc/v3/pkg/client/rp"
	httphelper "github.com/zitadel/oidc/v3/pkg/http"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
	"golang.org/x/oauth2"
	"golang.org/x/sync/singleflight"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/security/authn"
	"github.com/FuturFusion/operations-center/internal/util/logger"
)

var Component = logger.RegisterComponent("security.authn.oidc")

const (
	defaultRetryInterval = 10 * time.Second

	// initialDiscoveryTimeout is short, because the start of the daemon waits for the first discovery.
	initialDiscoveryTimeout = 5 * time.Second

	// oauthTemporarilyUnavailable is an OAuth error type without a constant in the oidc package.
	oauthTemporarilyUnavailable = "temporarily_unavailable"

	// refreshResultTTL is how long the access token of a refresh is reused.
	// Requests that started with the old tokens get the same new access token.
	// Keep it short, because a reused result bypasses the refresh token
	// rotation of the issuer.
	refreshResultTTL = 10 * time.Second
)

// issuerHTTPClient sends all requests to the issuer. It marks failed requests,
// so Auth can tell an outage of the issuer from rejected tokens. A 429 counts
// as an outage, because a login fails too while the issuer limits requests.
var issuerHTTPClient = &http.Client{
	Transport: issuerTransport{base: http.DefaultTransport},
	Timeout:   30 * time.Second,
}

type issuerTransport struct {
	base http.RoundTripper
}

func (t issuerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, issuerRequestError{err: err}
	}

	if resp.StatusCode >= http.StatusInternalServerError || resp.StatusCode == http.StatusTooManyRequests {
		_ = resp.Body.Close()
		return nil, issuerRequestError{err: fmt.Errorf("OIDC issuer answered with %q", resp.Status)}
	}

	return resp, nil
}

// issuerRequestError is a request to the issuer that failed in the transport,
// with a server error status or with 429.
type issuerRequestError struct {
	err error
}

func (e issuerRequestError) Error() string {
	return e.err.Error()
}

func (e issuerRequestError) Unwrap() error {
	return e.err
}

// Verifier holds all information needed to verify an access token offline.
type Verifier struct {
	state *verifierState

	clientID  string
	issuer    string
	scopes    []string
	audience  string
	claim     string
	cookieKey []byte

	retryInterval time.Duration
}

// verifierState is held through a pointer, so copies of Verifier share it.
type verifierState struct {
	mu                  sync.Mutex
	accessTokenVerifier *op.AccessTokenVerifier

	// Parallel requests carry the same refresh token. Many issuers accept a
	// refresh token only once, so refresh it only once and share the result.
	// Reuse the result for a short time, for requests that started with the
	// old tokens.
	refreshGroup   singleflight.Group
	refreshMu      sync.Mutex
	refreshResults map[string]refreshResult
}

type refreshResult struct {
	accessToken string
	expires     time.Time
}

// AuthError represents an authentication error.
type AuthError struct {
	Err error
}

func (e AuthError) Error() string {
	return fmt.Sprintf("Failed to authenticate: %s", e.Err.Error())
}

func (e AuthError) Unwrap() error {
	return e.Err
}

// Auth extracts the token, validates it and returns the user information.
func (o *Verifier) Auth(ctx context.Context, w http.ResponseWriter, r *http.Request) (string, error) {
	var token string

	auth := r.Header.Get("Authorization")
	if auth != "" {
		// When a client wants to authenticate, it needs to set the Authorization HTTP header like this:
		//    Authorization Bearer <access_token>
		// If set correctly, Incus will attempt to verify the access token, and grant access if it's valid.
		// If the verification fails, Incus will return an InvalidToken error. The client should then either use its refresh token to get a new valid access token, or log in again.
		// If the Authorization header is missing, Incus returns an AuthenticationRequired error.
		// Both returned errors contain information which are needed for the client to authenticate.
		var found bool
		token, found = strings.CutPrefix(auth, "Bearer ")
		if !found {
			return "", &AuthError{fmt.Errorf("Bad authorization token, expected a Bearer token")}
		}
	} else {
		// When not using a Bearer token, fetch the equivalent from a cookie and move on with it.
		cookie, err := r.Cookie(authn.OIDCAccessCookieName)
		if err != nil {
			return "", &AuthError{err}
		}

		token = cookie.Value
	}

	claims, verifyErr := o.VerifyAccessToken(ctx, token)
	if verifyErr != nil {
		// See if we can refresh the access token.
		cookie, cookieErr := r.Cookie("oidc_refresh")
		if cookieErr != nil {
			return "", authError(verifyErr)
		}

		// Get the provider.
		provider, err := o.getProvider(r)
		if err != nil {
			return "", &AuthError{issuerUnavailable(withVerifyError(err, verifyErr))}
		}

		// Attempt the refresh.
		tokens, err := o.refreshTokens(ctx, provider, token, cookie.Value)
		if err != nil {
			// If the issuer rejected the refresh token, clear the OIDC cookies.
			// The next request is then anonymous and the UI offers the login.
			// Keep the cookies on other errors. An outage must not end the session.
			if w != nil && rejectsRefreshToken(err) {
				expireCookie(w, authn.OIDCAccessCookieName)
				expireCookie(w, "oidc_id")
				expireCookie(w, "oidc_refresh")
			}

			return "", refreshError(withVerifyError(err, verifyErr))
		}

		// Validate the refreshed token.
		claims, err = o.VerifyAccessToken(ctx, tokens.AccessToken)
		if err != nil {
			// Keep the new refresh token. The issuer might not accept the old one anymore.
			if w != nil && tokens.RefreshToken != "" {
				http.SetCookie(w, &http.Cookie{Name: "oidc_refresh", Value: tokens.RefreshToken, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
			}

			return "", refreshError(withVerifyError(err, verifyErr))
		}

		// If we have a ResponseWriter, refresh the cookies.
		if w != nil {
			// Update the access token cookie.
			accessCookie := http.Cookie{
				Name:     authn.OIDCAccessCookieName,
				Value:    tokens.AccessToken,
				Path:     "/",
				Secure:   true,
				HttpOnly: true,
				SameSite: http.SameSiteStrictMode,
			}

			http.SetCookie(w, &accessCookie)

			// Update the refresh token cookie.
			if tokens.RefreshToken != "" {
				refreshCookie := http.Cookie{
					Name:     "oidc_refresh",
					Value:    tokens.RefreshToken,
					Path:     "/",
					Secure:   true,
					HttpOnly: true,
					SameSite: http.SameSiteStrictMode,
				}

				http.SetCookie(w, &refreshCookie)
			}
		}
	}

	if o.claim != "" {
		claim := claims.Claims[o.claim]
		username, ok := claim.(string)
		if claim == nil || !ok || username == "" {
			return "", fmt.Errorf("OIDC user is missing required claim %q", o.claim)
		}

		return username, nil
	}

	user, ok := claims.Claims["email"]
	if ok && user != nil {
		v, ok := user.(string)
		if ok && v != "" {
			return v, nil
		}
	}

	if claims.Subject == "" {
		return "", fmt.Errorf("OIDC user is missing required claim %q", "sub")
	}

	return claims.Subject, nil
}

// refreshTokens shares one refresh between requests with the same tokens for
// refreshResultTTL. Otherwise the issuer rejects the parallel refreshes and
// their responses clear the new cookies.
// The access token is part of the key. A stolen refresh token alone does not
// get the result of the refresh.
func (o *Verifier) refreshTokens(ctx context.Context, provider rp.RelyingParty, accessToken string, refreshToken string) (*oidc.Tokens[*oidc.IDTokenClaims], error) {
	if o.state == nil {
		return rp.RefreshTokens[*oidc.IDTokenClaims](ctx, provider, refreshToken, "", "")
	}

	hash := sha256.Sum256([]byte(accessToken + "\x00" + refreshToken))
	key := string(hash[:])

	result, err, _ := o.state.refreshGroup.Do(key, func() (any, error) {
		// Check the cache inside Do. A request that checks it before Do can
		// miss a refresh that ends just before its own Do starts.
		accessToken, ok := o.state.cachedRefresh(key)
		if ok {
			// Without the new refresh token, a replay cannot extend the session.
			return &oidc.Tokens[*oidc.IDTokenClaims]{Token: &oauth2.Token{AccessToken: accessToken}}, nil
		}

		// The waiting requests share the result. Do not let the cancellation
		// of the first request fail them all.
		tokens, err := rp.RefreshTokens[*oidc.IDTokenClaims](context.WithoutCancel(ctx), provider, refreshToken, "", "")
		if err != nil {
			return nil, err
		}

		o.state.storeRefresh(key, tokens.AccessToken)

		return tokens, nil
	})
	if err != nil {
		return nil, err
	}

	tokens, ok := result.(*oidc.Tokens[*oidc.IDTokenClaims])
	if !ok {
		return nil, fmt.Errorf("Unexpected type %T of the refreshed tokens", result)
	}

	return tokens, nil
}

func (s *verifierState) cachedRefresh(key string) (string, bool) {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()

	result, ok := s.refreshResults[key]
	if !ok || time.Now().After(result.expires) {
		return "", false
	}

	return result.accessToken, true
}

func (s *verifierState) storeRefresh(key string, accessToken string) {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()

	now := time.Now()
	maps.DeleteFunc(s.refreshResults, func(_ string, result refreshResult) bool {
		return now.After(result.expires)
	})

	if s.refreshResults == nil {
		s.refreshResults = map[string]refreshResult{}
	}

	s.refreshResults[key] = refreshResult{accessToken: accessToken, expires: now.Add(refreshResultTTL)}
}

func (o *Verifier) Login(w http.ResponseWriter, r *http.Request) {
	// Get the provider.
	provider, err := o.getProvider(r)
	if err != nil {
		writeProviderError(w, r, err)
		return
	}

	handler := rp.AuthURLHandler(func() string { return uuid.New().String() }, provider, rp.WithURLParam("audience", o.audience))
	handler(w, r)
}

func (o *Verifier) Logout(w http.ResponseWriter, r *http.Request) {
	// Attempt to get the provider.
	provider, _ := o.getProvider(r)

	// Attempt to get the token.
	var token string
	cookie, err := r.Cookie("oidc_id")
	if err == nil {
		token = cookie.Value
	}

	// Attempt to end the OIDC session.
	if provider != nil && token != "" {
		_, _ = rp.EndSession(r.Context(), provider, token, fmt.Sprintf("https://%s", r.Host), "", "", nil)
	}

	expireCookie(w, authn.OIDCAccessCookieName)
	expireCookie(w, "oidc_id")
	expireCookie(w, "oidc_refresh")
}

func issuerUnavailable(err error) error {
	return domain.NewErrorf(domain.ErrUnavailable, "", "The OIDC issuer is unavailable").WithCause(err)
}

// authError reports an outage of the issuer and a rejected client as
// unavailable. In both cases a login fails too, so the UI must not offer it.
func authError(err error) *AuthError {
	var requestErr issuerRequestError
	var oidcErr *oidc.Error
	switch {
	case errors.As(err, &requestErr):
		return &AuthError{issuerUnavailable(err)}

	// The transport already handles 5xx answers. This covers issuers that
	// send these errors with a 4xx status.
	case errors.As(err, &oidcErr) && (oidcErr.ErrorType == oidc.ServerError || oidcErr.ErrorType == oauthTemporarilyUnavailable):
		return &AuthError{issuerUnavailable(err)}

	case errors.As(err, &oidcErr) && (oidcErr.ErrorType == oidc.InvalidClient || oidcErr.ErrorType == oidc.UnauthorizedClient):
		return &AuthError{domain.NewErrorf(domain.ErrUnavailable, "", "The OIDC issuer rejects the client").WithHintf("Check the OIDC configuration of the issuer and of Operations Center.").WithCause(err)}
	}

	return &AuthError{err}
}

// refreshError reports only a rejected refresh token as unauthorized. Any
// other failure of the refresh comes from the issuer or the configuration.
// A login fails then too, so the UI must not offer it.
func refreshError(err error) *AuthError {
	if rejectsRefreshToken(err) {
		return &AuthError{err}
	}

	authErr := authError(err)
	if errors.Is(authErr, domain.ErrUnavailable) {
		return authErr
	}

	return &AuthError{domain.NewErrorf(domain.ErrUnavailable, "", "The OIDC token refresh failed").WithHintf("Check the OIDC configuration of the issuer and of Operations Center.").WithCause(err)}
}

// rejectsRefreshToken reports if the issuer rejected the refresh token.
// RFC 6749 asks for invalid_grant, but some issuers send another OAuth error.
// An OAuth error about the issuer itself or about the client does not count.
func rejectsRefreshToken(err error) bool {
	var oidcErr *oidc.Error
	if !errors.As(err, &oidcErr) {
		return false
	}

	switch oidcErr.ErrorType {
	case oidc.ServerError, oauthTemporarilyUnavailable, oidc.InvalidClient, oidc.UnauthorizedClient:
		return false
	}

	return true
}

// withVerifyError keeps the reason why the access token was rejected. The log
// then shows why the refresh was needed. Only err is wrapped, so the
// classification of the error depends on the refresh alone.
func withVerifyError(err error, verifyErr error) error {
	return fmt.Errorf("%w (refresh after the access token was rejected: %v)", err, verifyErr)
}

func expireCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Path:     "/",
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Expires:  time.Unix(0, 0),
	})
}

func (o *Verifier) Callback(w http.ResponseWriter, r *http.Request) {
	// Get the provider.
	provider, err := o.getProvider(r)
	if err != nil {
		writeProviderError(w, r, err)
		return
	}

	handler := rp.CodeExchangeHandler(func(w http.ResponseWriter, r *http.Request, tokens *oidc.Tokens[*oidc.IDTokenClaims], state string, rp rp.RelyingParty) {
		// Access token.
		accessCookie := http.Cookie{
			Name:     authn.OIDCAccessCookieName,
			Value:    tokens.AccessToken,
			Path:     "/",
			Secure:   true,
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
		}

		http.SetCookie(w, &accessCookie)

		// Refresh token.
		if tokens.RefreshToken != "" {
			refreshCookie := http.Cookie{
				Name:     "oidc_refresh",
				Value:    tokens.RefreshToken,
				Path:     "/",
				Secure:   true,
				HttpOnly: true,
				SameSite: http.SameSiteStrictMode,
			}

			http.SetCookie(w, &refreshCookie)
		}

		// ID token.
		if tokens.IDToken != "" {
			idCookie := http.Cookie{
				Name:     "oidc_id",
				Value:    tokens.IDToken,
				Path:     "/",
				Secure:   true,
				HttpOnly: true,
				SameSite: http.SameSiteStrictMode,
			}

			http.SetCookie(w, &idCookie)
		}

		// Send to the UI.
		// NOTE: Once the UI does the redirection on its own, we may be able to use the referer here instead.
		http.Redirect(w, r, "/ui/", http.StatusMovedPermanently)
	}, provider)

	handler(w, r)
}

// VerifyAccessToken is a wrapper around op.VerifyAccessToken which avoids having to deal with Go generics elsewhere. It validates the access token (issuer, signature, expiration, audience and client).
func (o *Verifier) VerifyAccessToken(ctx context.Context, token string) (*oidc.AccessTokenClaims, error) {
	accessTokenVerifier, err := o.getAccessTokenVerifierCached(ctx)
	if err != nil {
		return nil, err
	}

	claims, err := op.VerifyAccessToken[*oidc.AccessTokenClaims](ctx, token, accessTokenVerifier)
	if err != nil {
		return nil, err
	}

	err = checkTokenBinding(claims, o.clientID, o.audience)
	if err != nil {
		return nil, err
	}

	return claims, nil
}

// checkTokenBinding rejects tokens the issuer minted for other clients.
// The issuer signature alone is not enough if the issuer serves other clients too.
func checkTokenBinding(claims *oidc.AccessTokenClaims, clientID string, audience string) error {
	if audience != "" && !slices.Contains(claims.Audience, audience) {
		return fmt.Errorf("Provided OIDC token doesn't allow the configured audience")
	}

	// Identity providers name the client in different claims.
	issuedForClient := slices.Contains(claims.Audience, clientID) || claims.AuthorizedParty == clientID || claims.ClientID == clientID
	if clientID == "" || !issuedForClient {
		return fmt.Errorf("Provided OIDC token was not issued for the configured client")
	}

	return nil
}

// WriteHeaders writes the OIDC configuration as HTTP headers so the client can initatiate the device code flow.
func (o *Verifier) WriteHeaders(w http.ResponseWriter) error {
	w.Header().Set("X-OperationsCenter-OIDC-issuer", o.issuer)
	w.Header().Set("X-OperationsCenter-OIDC-clientid", o.clientID)
	w.Header().Set("X-OperationsCenter-OIDC-audience", o.audience)

	return nil
}

// IsRequest checks if the request is using OIDC authentication.
func (o *Verifier) IsRequest(r *http.Request) bool {
	if r.Header.Get("Authorization") != "" {
		return true
	}

	cookie, err := r.Cookie(authn.OIDCAccessCookieName)
	if err == nil && cookie != nil {
		return true
	}

	return false
}

// writeProviderError logs the error and responds with 502 Bad Gateway, because
// the OIDC issuer is an upstream service.
func writeProviderError(w http.ResponseWriter, r *http.Request, err error) {
	slog.WarnContext(r.Context(), "Failed to get OIDC provider", logger.Err(err))
	http.Error(w, "OIDC provider unavailable", http.StatusBadGateway)
}

func (o *Verifier) getProvider(r *http.Request) (rp.RelyingParty, error) {
	cookieHandler := httphelper.NewCookieHandler(o.cookieKey, o.cookieKey, httphelper.WithUnsecure())
	options := []rp.Option{
		rp.WithCookieHandler(cookieHandler),
		rp.WithVerifierOpts(rp.WithIssuedAtOffset(5 * time.Second)),
		rp.WithPKCE(cookieHandler),
		rp.WithHTTPClient(issuerHTTPClient),
	}

	provider, err := rp.NewRelyingPartyOIDC(r.Context(), o.issuer, o.clientID, "", fmt.Sprintf("https://%s/oidc/callback", r.Host), o.scopes, options...)
	if err != nil {
		return nil, err
	}

	return provider, nil
}

// getAccessTokenVerifierCached returns the cached access token verifier,
// creating it first if not yet available.
func (o *Verifier) getAccessTokenVerifierCached(ctx context.Context) (*op.AccessTokenVerifier, error) {
	if o.state == nil {
		// Zero value Verifier without shared state, no caching possible.
		return getAccessTokenVerifier(ctx, o.issuer)
	}

	o.state.mu.Lock()
	defer o.state.mu.Unlock()

	if o.state.accessTokenVerifier == nil {
		accessTokenVerifier, err := getAccessTokenVerifier(ctx, o.issuer)
		if err != nil {
			return nil, err
		}

		o.state.accessTokenVerifier = accessTokenVerifier
	}

	return o.state.accessTokenVerifier, nil
}

// retryGetAccessTokenVerifier retries to initialize the access token verifier
// until it succeeds or ctx is canceled, e.g. if the OIDC issuer was not
// reachable when the verifier was created.
func (o *Verifier) retryGetAccessTokenVerifier(ctx context.Context) {
	ticker := time.NewTicker(o.retryInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return

		case <-ticker.C:
		}

		o.state.mu.Lock()
		initialized := o.state.accessTokenVerifier != nil
		o.state.mu.Unlock()

		if initialized {
			// Already initialized through a request in the meantime.
			return
		}

		accessTokenVerifier, err := getAccessTokenVerifier(ctx, o.issuer)
		if err != nil {
			slog.WarnContext(ctx, "Failed to initialize OIDC verifier, retrying", slog.String("issuer", o.issuer), logger.Err(err))
			continue
		}

		o.state.mu.Lock()
		o.state.accessTokenVerifier = accessTokenVerifier
		o.state.mu.Unlock()

		slog.InfoContext(ctx, "OIDC verifier initialized", slog.String("issuer", o.issuer))

		return
	}
}

// CheckConnectivity verifies the OIDC issuer is reachable by calling its
// discovery endpoint.
func CheckConnectivity(ctx context.Context, issuer string) error {
	ctx = logger.ContextWithComponent(ctx, Component)

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	_, err := getAccessTokenVerifier(ctx, issuer)

	return err
}

// getAccessTokenVerifier calls the OIDC discovery endpoint in order to get the issuer's remote keys which are needed to create an access token verifier.
func getAccessTokenVerifier(ctx context.Context, issuer string) (*op.AccessTokenVerifier, error) {
	discoveryConfig, err := client.Discover(ctx, issuer, issuerHTTPClient)
	if err != nil {
		return nil, fmt.Errorf("Failed calling OIDC discovery endpoint: %w", err)
	}

	keySet := rp.NewRemoteKeySet(issuerHTTPClient, discoveryConfig.JwksURI)

	return op.NewAccessTokenVerifier(issuer, keySet), nil
}

// NewVerifier returns a Verifier.
func NewVerifier(ctx context.Context, issuer string, clientid string, scope string, audience string, claim string) (*Verifier, error) {
	ctx = logger.ContextWithComponent(ctx, Component)

	cookieKey, err := uuid.New().MarshalBinary()
	if err != nil {
		return nil, fmt.Errorf("Failed to create UUID: %w", err)
	}

	scopes := util.SplitNTrimSpace(scope, ",", -1, false)
	scopesLen := len(scopes)
	if (scopesLen == 0) || (scopesLen == 1 && scopes[0] == "") {
		scopes = defaultOidcScopes
	}

	verifier := &Verifier{issuer: issuer, clientID: clientid, scopes: scopes, audience: audience, cookieKey: cookieKey, claim: claim, state: &verifierState{}, retryInterval: defaultRetryInterval}

	discoveryCtx, cancel := context.WithTimeout(ctx, initialDiscoveryTimeout)
	defer cancel()

	verifier.state.accessTokenVerifier, err = getAccessTokenVerifier(discoveryCtx, issuer)
	if err != nil {
		slog.WarnContext(ctx, "Failed to initialize OIDC verifier, retrying in background", slog.String("issuer", issuer), logger.Err(err))
		go verifier.retryGetAccessTokenVerifier(ctx)
	}

	return verifier, nil
}

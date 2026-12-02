package oidc

import (
	"context"
	"fmt"
	"log/slog"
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

	"github.com/FuturFusion/operations-center/internal/security/authn"
	"github.com/FuturFusion/operations-center/internal/util/logger"
)

var Component = logger.RegisterComponent("security.authn.oidc")

const defaultRetryInterval = 10 * time.Second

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

	claims, err := o.VerifyAccessToken(ctx, token)
	if err != nil {
		// See if we can refresh the access token.
		cookie, cookieErr := r.Cookie("oidc_refresh")
		if cookieErr != nil {
			return "", &AuthError{err}
		}

		// Get the provider.
		provider, err := o.getProvider(r)
		if err != nil {
			return "", &AuthError{err}
		}

		// Attempt the refresh.
		tokens, err := rp.RefreshTokens[*oidc.IDTokenClaims](ctx, provider, cookie.Value, "", "")
		if err != nil {
			return "", &AuthError{err}
		}

		// Validate the refreshed token.
		claims, err = o.VerifyAccessToken(ctx, tokens.AccessToken)
		if err != nil {
			return "", &AuthError{err}
		}

		// If we have a ResponseWriter, refresh the cookies.
		if w != nil {
			// Update the access token cookie.
			accessCookie := http.Cookie{
				Name:     authn.OIDCAccessCookieName,
				Value:    tokens.AccessToken,
				Path:     "/",
				Secure:   true,
				HttpOnly: false,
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
					HttpOnly: false,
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

	// Access token.
	accessCookie := http.Cookie{
		Name:     authn.OIDCAccessCookieName,
		Path:     "/",
		Secure:   true,
		HttpOnly: false,
		SameSite: http.SameSiteStrictMode,
		Expires:  time.Unix(0, 0),
	}

	http.SetCookie(w, &accessCookie)

	// ID token.
	idCookie := http.Cookie{
		Name:     "oidc_id",
		Path:     "/",
		Secure:   true,
		HttpOnly: false,
		SameSite: http.SameSiteStrictMode,
		Expires:  time.Unix(0, 0),
	}

	http.SetCookie(w, &idCookie)

	// Refresh token.
	refreshCookie := http.Cookie{
		Name:     "oidc_refresh",
		Path:     "/",
		Secure:   true,
		HttpOnly: false,
		SameSite: http.SameSiteStrictMode,
		Expires:  time.Unix(0, 0),
	}

	http.SetCookie(w, &refreshCookie)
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
			HttpOnly: false,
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
				HttpOnly: false,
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
				HttpOnly: false,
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
// until it succeeds or ctx is cancelled, e.g. if the OIDC issuer was not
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
	discoveryConfig, err := client.Discover(ctx, issuer, http.DefaultClient)
	if err != nil {
		return nil, fmt.Errorf("Failed calling OIDC discovery endpoint: %w", err)
	}

	keySet := rp.NewRemoteKeySet(http.DefaultClient, discoveryConfig.JwksURI)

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
	verifier.state.accessTokenVerifier, err = getAccessTokenVerifier(ctx, issuer)
	if err != nil {
		slog.WarnContext(ctx, "Failed to initialize OIDC verifier, retrying in background", slog.String("issuer", issuer), logger.Err(err))
		go verifier.retryGetAccessTokenVerifier(ctx)
	}

	return verifier, nil
}

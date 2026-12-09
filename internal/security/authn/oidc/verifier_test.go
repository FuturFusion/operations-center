package oidc

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	httphelper "github.com/zitadel/oidc/v3/pkg/http"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"

	"github.com/FuturFusion/operations-center/internal/domain"
)

func TestCheckTokenBinding(t *testing.T) {
	const clientID = "operations-center"

	tests := []struct {
		name     string
		claims   oidc.TokenClaims
		audience string

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:   "success - client ID in audience",
			claims: oidc.TokenClaims{Audience: oidc.Audience{"other", clientID}},

			assertErr: require.NoError,
		},
		{
			name:   "success - client ID in azp",
			claims: oidc.TokenClaims{Audience: oidc.Audience{"account"}, AuthorizedParty: clientID},

			assertErr: require.NoError,
		},
		{
			name:   "success - client ID in client_id",
			claims: oidc.TokenClaims{Audience: oidc.Audience{"api"}, ClientID: clientID},

			assertErr: require.NoError,
		},
		{
			name:     "success - configured audience and client ID in azp",
			claims:   oidc.TokenClaims{Audience: oidc.Audience{"https://api.example.com"}, AuthorizedParty: clientID},
			audience: "https://api.example.com",

			assertErr: require.NoError,
		},
		{
			name:   "error - token issued for other client",
			claims: oidc.TokenClaims{Audience: oidc.Audience{"other"}, AuthorizedParty: "other", ClientID: "other"},

			assertErr: require.Error,
		},
		{
			name:   "error - no audience and no client claims",
			claims: oidc.TokenClaims{},

			assertErr: require.Error,
		},
		{
			name:     "error - configured audience missing",
			claims:   oidc.TokenClaims{Audience: oidc.Audience{clientID}, AuthorizedParty: clientID},
			audience: "https://api.example.com",

			assertErr: require.Error,
		},
		{
			name:     "error - configured audience present but token issued for other client",
			claims:   oidc.TokenClaims{Audience: oidc.Audience{"https://api.example.com"}, AuthorizedParty: "other"},
			audience: "https://api.example.com",

			assertErr: require.Error,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			claims := &oidc.AccessTokenClaims{TokenClaims: tc.claims}

			// Run test
			err := checkTokenBinding(claims, clientID, tc.audience)

			// Assert
			tc.assertErr(t, err, "unexpected result for token binding check")
		})
	}
}

func TestCheckTokenBinding_emptyClientID(t *testing.T) {
	t.Parallel()

	// Setup
	claims := &oidc.AccessTokenClaims{TokenClaims: oidc.TokenClaims{Audience: oidc.Audience{""}}}

	// Run test
	err := checkTokenBinding(claims, "", "")

	// Assert
	require.Error(t, err, "an empty client ID must never match")
}

func requireAuthError(t require.TestingT, err error, msgAndArgs ...any) {
	var authErr *AuthError
	require.ErrorAs(t, err, &authErr, msgAndArgs...)
}

// Compare with the sentinel errors of the library. Its error texts can change.
func requireAuthErrorIs(target error) require.ErrorAssertionFunc {
	return func(t require.TestingT, err error, msgAndArgs ...any) {
		requireAuthError(t, err, msgAndArgs...)
		require.ErrorIs(t, err, target, msgAndArgs...)
	}
}

func requireAuthErrorWithMessage(target error, message string) require.ErrorAssertionFunc {
	return func(t require.TestingT, err error, msgAndArgs ...any) {
		requireAuthErrorIs(target)(t, err, msgAndArgs...)
		require.Equal(t, message, domain.UserMessage(err), msgAndArgs...)
	}
}

func requireAuthErrorIsNot(target error) require.ErrorAssertionFunc {
	return func(t require.TestingT, err error, msgAndArgs ...any) {
		requireAuthError(t, err, msgAndArgs...)
		require.NotErrorIs(t, err, target, msgAndArgs...)
	}
}

// The error of the refresh keeps the reason why the access token was rejected.
func requireRefreshAfterExpired(assertErr require.ErrorAssertionFunc) require.ErrorAssertionFunc {
	return func(t require.TestingT, err error, msgAndArgs ...any) {
		assertErr(t, err, msgAndArgs...)
		require.ErrorContains(t, err, oidc.ErrExpired.Error(), msgAndArgs...)
	}
}

func requireNotAuthError(t require.TestingT, err error, msgAndArgs ...any) {
	var authErr *AuthError
	require.Error(t, err, msgAndArgs...)
	require.NotErrorAs(t, err, &authErr, msgAndArgs...)
}

func TestVerifier_Auth(t *testing.T) {
	t.Parallel()

	iss := newFakeIssuer(t)
	deadIssuer := unreachableIssuer(t)

	now := time.Now()
	withEmail := iss.sign(t, jwt.MapClaims{"email": "user@example.com"})
	withoutEmail := iss.sign(t, nil)
	withEmptyEmail := iss.sign(t, jwt.MapClaims{"email": ""})
	withoutSubject := iss.sign(t, jwt.MapClaims{"sub": ""})
	withClaim := iss.sign(t, jwt.MapClaims{"preferred_username": "jdoe"})
	withNumberClaim := iss.sign(t, jwt.MapClaims{"preferred_username": 42})
	expired := iss.sign(t, jwt.MapClaims{"iat": now.Add(-2 * time.Hour).Unix(), "exp": now.Add(-time.Hour).Unix()})
	otherClient := iss.sign(t, jwt.MapClaims{"aud": []string{"other"}})
	refreshed := iss.sign(t, jwt.MapClaims{"sub": "refreshed"})
	wrongIssuer := iss.sign(t, jwt.MapClaims{"iss": "https://other.example.com"})
	withoutExpiry := iss.sign(t, jwt.MapClaims{"exp": nil})
	foreignKey := newFakeIssuer(t).sign(t, jwt.MapClaims{"iss": iss.URL})
	unsigned, err := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{
		"iss": iss.URL,
		"sub": testSubject,
		"aud": []string{testClientID},
		"iat": now.Unix(),
		"exp": now.Add(time.Hour).Unix(),
	}).SignedString(jwt.UnsafeAllowNoneSignatureType)
	require.NoError(t, err, "create unsigned token")

	iss.tokenResponses["refresh-ok"] = map[string]any{"access_token": refreshed, "token_type": "Bearer", "refresh_token": "refresh-new", "expires_in": 3600}
	iss.tokenResponses["refresh-keep"] = map[string]any{"access_token": refreshed, "token_type": "Bearer", "expires_in": 3600}
	iss.tokenResponses["refresh-other-client"] = map[string]any{"access_token": otherClient, "token_type": "Bearer", "expires_in": 3600}
	iss.tokenResponses["refresh-bad-id-token"] = map[string]any{"access_token": refreshed, "token_type": "Bearer", "id_token": "not-a-token", "expires_in": 3600}

	tests := []struct {
		name          string
		issuer        string
		claim         string
		authorization string
		cookies       map[string]string

		assertErr   require.ErrorAssertionFunc
		wantUser    string
		wantCookies map[string]string
	}{
		{
			name:          "success - bearer token with email",
			issuer:        iss.URL,
			authorization: "Bearer " + withEmail,

			assertErr:   require.NoError,
			wantUser:    "user@example.com",
			wantCookies: map[string]string{},
		},
		{
			name:    "success - access cookie without email",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_access": withoutEmail},

			assertErr:   require.NoError,
			wantUser:    testSubject,
			wantCookies: map[string]string{},
		},
		{
			name:          "success - empty email falls back to subject",
			issuer:        iss.URL,
			authorization: "Bearer " + withEmptyEmail,

			assertErr:   require.NoError,
			wantUser:    testSubject,
			wantCookies: map[string]string{},
		},
		{
			name:          "success - configured claim",
			issuer:        iss.URL,
			claim:         "preferred_username",
			authorization: "Bearer " + withClaim,

			assertErr:   require.NoError,
			wantUser:    "jdoe",
			wantCookies: map[string]string{},
		},
		{
			name:    "success - refresh with new refresh token",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_access": expired, "oidc_refresh": "refresh-ok"},

			assertErr:   require.NoError,
			wantUser:    "refreshed",
			wantCookies: map[string]string{"oidc_access": refreshed, "oidc_refresh": "refresh-new"},
		},
		{
			name:    "success - refresh without new refresh token",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_access": expired, "oidc_refresh": "refresh-keep"},

			assertErr:   require.NoError,
			wantUser:    "refreshed",
			wantCookies: map[string]string{"oidc_access": refreshed},
		},
		{
			name:          "error - not a bearer token",
			issuer:        iss.URL,
			authorization: "Basic dXNlcjpwYXNz",

			assertErr:   requireAuthError,
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:          "error - bearer not at the start",
			issuer:        iss.URL,
			authorization: "XBearer " + withEmail,

			assertErr:   requireAuthError,
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:   "error - no token",
			issuer: iss.URL,

			assertErr:   requireAuthError,
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:          "error - signed with foreign key",
			issuer:        iss.URL,
			authorization: "Bearer " + foreignKey,

			assertErr:   requireAuthErrorIs(oidc.ErrSignatureInvalid),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:          "error - unsigned token with alg none",
			issuer:        iss.URL,
			authorization: "Bearer " + unsigned,

			assertErr:   requireAuthErrorIs(oidc.ErrSignatureUnsupportedAlg),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:          "error - wrong issuer",
			issuer:        iss.URL,
			authorization: "Bearer " + wrongIssuer,

			assertErr:   requireAuthErrorIs(oidc.ErrIssuerInvalid),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:          "error - no expiry",
			issuer:        iss.URL,
			authorization: "Bearer " + withoutExpiry,

			assertErr:   requireAuthErrorIs(oidc.ErrExpired),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:    "error - expired without refresh token",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_access": expired},

			assertErr:   requireAuthErrorIs(oidc.ErrExpired),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:          "error - malformed token",
			issuer:        iss.URL,
			authorization: "Bearer not-a-token",

			assertErr:   requireAuthErrorIs(oidc.ErrParse),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:          "error - configured claim missing",
			issuer:        iss.URL,
			claim:         "preferred_username",
			authorization: "Bearer " + withEmail,

			assertErr:   requireNotAuthError,
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:          "error - configured claim not a string",
			issuer:        iss.URL,
			claim:         "preferred_username",
			authorization: "Bearer " + withNumberClaim,

			assertErr:   requireNotAuthError,
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:          "error - no subject and no email",
			issuer:        iss.URL,
			authorization: "Bearer " + withoutSubject,

			assertErr:   requireNotAuthError,
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:          "error - token for other client without refresh token",
			issuer:        iss.URL,
			authorization: "Bearer " + otherClient,

			assertErr:   requireAuthError,
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:    "error - refresh rejected by issuer",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_access": expired, "oidc_refresh": "refresh-unknown"},

			assertErr:   requireRefreshAfterExpired(requireAuthErrorIsNot(domain.ErrUnavailable)),
			wantUser:    "",
			wantCookies: map[string]string{"oidc_access": "", "oidc_id": "", "oidc_refresh": ""},
		},
		{
			name:    "error - token endpoint unavailable",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_access": expired, "oidc_refresh": unavailableRefreshToken},

			assertErr:   requireRefreshAfterExpired(requireAuthErrorIs(domain.ErrUnavailable)),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:    "error - token endpoint rate limited",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_access": expired, "oidc_refresh": rateLimitedRefreshToken},

			assertErr:   requireAuthErrorIs(domain.ErrUnavailable),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:    "error - token endpoint answers server_error",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_access": expired, "oidc_refresh": oauthErrorRefreshTokenPrefix + "server_error"},

			assertErr:   requireAuthErrorIs(domain.ErrUnavailable),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:    "error - token endpoint answers temporarily_unavailable",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_access": expired, "oidc_refresh": oauthErrorRefreshTokenPrefix + "temporarily_unavailable"},

			assertErr:   requireAuthErrorIs(domain.ErrUnavailable),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:    "error - token endpoint answers invalid_client",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_access": expired, "oidc_refresh": oauthErrorRefreshTokenPrefix + "invalid_client"},

			assertErr:   requireAuthErrorWithMessage(domain.ErrUnavailable, "The OIDC issuer rejects the client"),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:    "error - token endpoint answers unauthorized_client",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_access": expired, "oidc_refresh": oauthErrorRefreshTokenPrefix + "unauthorized_client"},

			assertErr:   requireAuthErrorWithMessage(domain.ErrUnavailable, "The OIDC issuer rejects the client"),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:    "error - token endpoint answers invalid_request",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_access": expired, "oidc_refresh": oauthErrorRefreshTokenPrefix + "invalid_request"},

			assertErr:   requireRefreshAfterExpired(requireAuthErrorIsNot(domain.ErrUnavailable)),
			wantUser:    "",
			wantCookies: map[string]string{"oidc_access": "", "oidc_id": "", "oidc_refresh": ""},
		},
		{
			name:    "error - token endpoint answers invalid_token",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_access": expired, "oidc_refresh": oauthErrorRefreshTokenPrefix + "invalid_token"},

			assertErr:   requireRefreshAfterExpired(requireAuthErrorIsNot(domain.ErrUnavailable)),
			wantUser:    "",
			wantCookies: map[string]string{"oidc_access": "", "oidc_id": "", "oidc_refresh": ""},
		},
		{
			name:    "error - token endpoint answers bad request without OAuth error",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_access": expired, "oidc_refresh": plainBadRequestRefreshToken},

			assertErr:   requireAuthErrorWithMessage(domain.ErrUnavailable, "The OIDC token refresh failed"),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:    "error - refreshed ID token invalid",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_access": expired, "oidc_refresh": "refresh-bad-id-token"},

			assertErr:   requireAuthErrorWithMessage(domain.ErrUnavailable, "The OIDC token refresh failed"),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:    "error - refreshed token for other client",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_access": expired, "oidc_refresh": "refresh-other-client"},

			assertErr:   requireAuthErrorWithMessage(domain.ErrUnavailable, "The OIDC token refresh failed"),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:          "error - issuer unreachable with bearer token",
			issuer:        deadIssuer,
			authorization: "Bearer " + withEmail,

			assertErr:   requireAuthErrorIs(domain.ErrUnavailable),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:    "error - issuer unreachable without refresh token",
			issuer:  deadIssuer,
			cookies: map[string]string{"oidc_access": expired},

			assertErr:   requireAuthErrorIs(domain.ErrUnavailable),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
		{
			name:    "error - issuer unreachable",
			issuer:  deadIssuer,
			cookies: map[string]string{"oidc_access": expired, "oidc_refresh": "refresh-ok"},

			assertErr:   requireAuthErrorIs(domain.ErrUnavailable),
			wantUser:    "",
			wantCookies: map[string]string{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			verifier, err := NewVerifier(t.Context(), tc.issuer, testClientID, "", "", tc.claim)
			require.NoError(t, err, "create verifier")

			req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
			req.Header.Set("Authorization", tc.authorization)
			for name, value := range tc.cookies {
				req.AddCookie(&http.Cookie{Name: name, Value: value})
			}

			rec := httptest.NewRecorder()

			// Run test
			user, err := verifier.Auth(t.Context(), rec, req)

			// Assert
			tc.assertErr(t, err, "error of Auth")
			require.Equal(t, tc.wantUser, user, "user name")
			require.Equal(t, tc.wantCookies, responseCookies(rec), "cookies set on the response")
			requireHTTPOnlyCookies(t, rec)
		})
	}
}

func TestVerifier_Auth_refreshWithoutResponseWriter(t *testing.T) {
	t.Parallel()

	iss := newFakeIssuer(t)
	expired := iss.sign(t, jwt.MapClaims{"exp": time.Now().Add(-time.Hour).Unix()})
	iss.tokenResponses["refresh-ok"] = map[string]any{"access_token": iss.sign(t, nil), "token_type": "Bearer", "refresh_token": "refresh-new"}

	tests := []struct {
		name         string
		refreshToken string

		assertErr require.ErrorAssertionFunc
		wantUser  string
	}{
		{
			name:         "success - refresh",
			refreshToken: "refresh-ok",

			assertErr: require.NoError,
			wantUser:  testSubject,
		},
		{
			name:         "error - refresh rejected by issuer",
			refreshToken: "refresh-unknown",

			assertErr: requireAuthError,
			wantUser:  "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			verifier, err := NewVerifier(t.Context(), iss.URL, testClientID, "", "", "")
			require.NoError(t, err, "create verifier")

			req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
			req.AddCookie(&http.Cookie{Name: "oidc_access", Value: expired})
			req.AddCookie(&http.Cookie{Name: "oidc_refresh", Value: tc.refreshToken})

			// Run test
			user, err := verifier.Auth(t.Context(), nil, req)

			// Assert
			tc.assertErr(t, err, "Auth must not need a response writer")
			require.Equal(t, tc.wantUser, user, "user name")
		})
	}
}

func TestVerifier_Auth_refreshedTokenWithoutKeys(t *testing.T) {
	t.Parallel()

	// Setup
	iss := newFakeIssuer(t)
	expired := iss.sign(t, jwt.MapClaims{"exp": time.Now().Add(-time.Hour).Unix()})
	// The unknown key makes the verifier fetch the keys again.
	refreshed := newFakeIssuer(t).sign(t, jwt.MapClaims{"iss": iss.URL})
	iss.tokenResponses[jwksOutageRefreshToken] = map[string]any{"access_token": refreshed, "token_type": "Bearer", "refresh_token": "refresh-new", "expires_in": 3600}

	verifier, err := NewVerifier(t.Context(), iss.URL, testClientID, "", "", "")
	require.NoError(t, err, "create verifier")

	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.AddCookie(&http.Cookie{Name: "oidc_access", Value: expired})
	req.AddCookie(&http.Cookie{Name: "oidc_refresh", Value: jwksOutageRefreshToken})

	rec := httptest.NewRecorder()

	// Run test
	user, err := verifier.Auth(t.Context(), rec, req)

	// Assert
	requireAuthErrorIs(domain.ErrUnavailable)(t, err, "the keys of the issuer are unavailable")
	require.Empty(t, user, "user name")
	require.Equal(t, map[string]string{"oidc_refresh": "refresh-new"}, responseCookies(rec), "the new refresh token is stored, because the issuer might not accept the old one anymore")
	requireHTTPOnlyCookies(t, rec)
}

func TestVerifier_Auth_parallelRefresh(t *testing.T) {
	t.Parallel()

	// Setup
	const parallelRequests = 10

	iss := newFakeIssuer(t)
	expired := iss.sign(t, jwt.MapClaims{"exp": time.Now().Add(-time.Hour).Unix()})
	refreshed := iss.sign(t, jwt.MapClaims{"sub": "refreshed"})
	iss.tokenResponses[blockingRefreshToken] = map[string]any{"access_token": refreshed, "token_type": "Bearer", "refresh_token": "refresh-new", "expires_in": 3600}

	verifier, err := NewVerifier(t.Context(), iss.URL, testClientID, "", "", "")
	require.NoError(t, err, "create verifier")

	recorders := make([]*httptest.ResponseRecorder, parallelRequests)
	users := make([]string, parallelRequests)
	errs := make([]error, parallelRequests)

	// Run test
	var started sync.WaitGroup
	var wg sync.WaitGroup
	for i := range parallelRequests {
		started.Add(1)
		wg.Go(func() {
			req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
			req.AddCookie(&http.Cookie{Name: "oidc_access", Value: expired})
			req.AddCookie(&http.Cookie{Name: "oidc_refresh", Value: blockingRefreshToken})
			recorders[i] = httptest.NewRecorder()
			started.Done()

			users[i], errs[i] = verifier.Auth(t.Context(), recorders[i], req)
		})
	}

	// Hold the first refresh at the issuer. The other requests must wait for it
	// instead of starting their own refresh.
	<-iss.tokenStarted
	started.Wait()
	time.Sleep(100 * time.Millisecond)
	close(iss.tokenRelease)
	wg.Wait()

	// Assert
	require.Equal(t, int32(1), iss.tokenCalls.Load(), "parallel requests refresh the token only once")
	refreshCookies := make([]string, 0, parallelRequests)
	for i := range parallelRequests {
		cookies := responseCookies(recorders[i])
		requireHTTPOnlyCookies(t, recorders[i])
		refreshCookies = append(refreshCookies, cookies["oidc_refresh"])

		require.NoError(t, errs[i], "error of Auth of request %d", i)
		require.Equal(t, "refreshed", users[i], "user name of request %d", i)
		require.Equal(t, refreshed, cookies["oidc_access"], "access cookie of request %d", i)
		// Requests that get the result from the cache get no refresh cookie.
		require.Subset(t, map[string]string{"oidc_access": refreshed, "oidc_refresh": "refresh-new"}, cookies, "request %d must not clear or change other cookies", i)
	}

	require.Contains(t, refreshCookies, "refresh-new", "the request that refreshed sets the new refresh cookie")
}

func TestVerifier_Auth_refreshResultReuse(t *testing.T) {
	t.Parallel()

	iss := newFakeIssuer(t)
	expired := iss.sign(t, jwt.MapClaims{"exp": time.Now().Add(-time.Hour).Unix()})
	otherExpired := iss.sign(t, jwt.MapClaims{"sub": "other", "exp": time.Now().Add(-time.Hour).Unix()})
	refreshed := iss.sign(t, jwt.MapClaims{"sub": "refreshed"})
	iss.tokenResponses[singleUseRefreshToken] = map[string]any{"access_token": refreshed, "token_type": "Bearer", "refresh_token": "refresh-new", "expires_in": 3600}

	tests := []struct {
		name              string
		elapsed           time.Duration
		secondAccessToken string

		assertErr      require.ErrorAssertionFunc
		wantUser       string
		wantCookies    map[string]string
		wantTokenCalls int32
	}{
		{
			name:              "success - within the TTL the access token is reused",
			elapsed:           refreshResultTTL - time.Second,
			secondAccessToken: expired,

			assertErr:      require.NoError,
			wantUser:       "refreshed",
			wantCookies:    map[string]string{"oidc_access": refreshed},
			wantTokenCalls: 1,
		},
		{
			name:              "error - after the TTL the issuer rejects the used token",
			elapsed:           refreshResultTTL + time.Second,
			secondAccessToken: expired,

			assertErr:      requireAuthError,
			wantUser:       "",
			wantCookies:    map[string]string{"oidc_access": "", "oidc_id": "", "oidc_refresh": ""},
			wantTokenCalls: 2,
		},
		{
			name:              "error - the refresh token with another access token does not get the result",
			elapsed:           0,
			secondAccessToken: otherExpired,

			assertErr:      requireAuthError,
			wantUser:       "",
			wantCookies:    map[string]string{"oidc_access": "", "oidc_id": "", "oidc_refresh": ""},
			wantTokenCalls: 2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Not parallel, the cases share the single use token of the issuer.

			// Setup
			iss.tokenCalls.Store(0)
			iss.usedTokens.Clear()

			verifier, err := NewVerifier(t.Context(), iss.URL, testClientID, "", "", "")
			require.NoError(t, err, "create verifier")

			newRequest := func(accessToken string) *http.Request {
				req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
				req.AddCookie(&http.Cookie{Name: "oidc_access", Value: accessToken})
				req.AddCookie(&http.Cookie{Name: "oidc_refresh", Value: singleUseRefreshToken})

				return req
			}

			_, err = verifier.Auth(t.Context(), httptest.NewRecorder(), newRequest(expired))
			require.NoError(t, err, "first refresh")

			// Move the expiry back instead of waiting for it.
			for key, result := range verifier.state.refreshResults {
				result.expires = result.expires.Add(-tc.elapsed)
				verifier.state.refreshResults[key] = result
			}

			rec := httptest.NewRecorder()

			// Run test
			user, err := verifier.Auth(t.Context(), rec, newRequest(tc.secondAccessToken))

			// Assert
			tc.assertErr(t, err, "error of Auth")
			require.Equal(t, tc.wantUser, user, "user name")
			require.Equal(t, tc.wantCookies, responseCookies(rec), "cookies set on the response")
			requireHTTPOnlyCookies(t, rec)
			require.Equal(t, tc.wantTokenCalls, iss.tokenCalls.Load(), "calls of the token endpoint")
		})
	}
}

func TestVerifier_Auth_parallelRefreshFirstRequestCanceled(t *testing.T) {
	t.Parallel()

	// Setup
	iss := newFakeIssuer(t)
	expired := iss.sign(t, jwt.MapClaims{"exp": time.Now().Add(-time.Hour).Unix()})
	refreshed := iss.sign(t, jwt.MapClaims{"sub": "refreshed"})
	iss.tokenResponses[blockingRefreshToken] = map[string]any{"access_token": refreshed, "token_type": "Bearer", "refresh_token": "refresh-new", "expires_in": 3600}

	verifier, err := NewVerifier(t.Context(), iss.URL, testClientID, "", "", "")
	require.NoError(t, err, "create verifier")

	newRequest := func() *http.Request {
		req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
		req.AddCookie(&http.Cookie{Name: "oidc_access", Value: expired})
		req.AddCookie(&http.Cookie{Name: "oidc_refresh", Value: blockingRefreshToken})

		return req
	}

	firstCtx, cancelFirst := context.WithCancel(t.Context())
	firstRec := httptest.NewRecorder()
	waitingRec := httptest.NewRecorder()
	var firstUser, waitingUser string
	var firstErr, waitingErr error

	// Run test
	var wg sync.WaitGroup
	wg.Go(func() {
		firstUser, firstErr = verifier.Auth(firstCtx, firstRec, newRequest())
	})

	<-iss.tokenStarted
	wg.Go(func() {
		waitingUser, waitingErr = verifier.Auth(t.Context(), waitingRec, newRequest())
	})

	// Give the waiting request time to join the refresh. If it is late, it
	// starts its own refresh, unless the first refresh ended and its result is
	// in the cache. The assertions catch both.
	time.Sleep(100 * time.Millisecond)
	cancelFirst()
	close(iss.tokenRelease)
	wg.Wait()

	// Assert
	require.NoError(t, waitingErr, "error of Auth of the waiting request")
	require.Equal(t, "refreshed", waitingUser, "user name of the waiting request")
	require.Equal(t, refreshed, responseCookies(waitingRec)["oidc_access"], "access cookie of the waiting request")
	require.NoError(t, firstErr, "error of Auth of the canceled request")
	require.Equal(t, "refreshed", firstUser, "user name of the canceled request")
	require.Equal(t, int32(1), iss.tokenCalls.Load(), "the canceled request does not end the shared refresh")
}

func TestVerifierState_storeRefresh(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		oldExpiresIn time.Duration

		wantKeys []string
	}{
		{
			name:         "expired result is deleted",
			oldExpiresIn: -time.Second,

			wantKeys: []string{"new"},
		},
		{
			name:         "result within the TTL is kept",
			oldExpiresIn: time.Second,

			wantKeys: []string{"new", "old"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			state := &verifierState{
				refreshResults: map[string]refreshResult{
					"old": {accessToken: "access-old", expires: time.Now().Add(tc.oldExpiresIn)},
				},
			}

			// Run test
			state.storeRefresh("new", "access-new")

			// Assert
			require.Equal(t, tc.wantKeys, slices.Sorted(maps.Keys(state.refreshResults)), "keys of the stored results")
		})
	}
}

func TestVerifier_Auth_configuredAudience(t *testing.T) {
	t.Parallel()

	const audience = "https://api.example.com"

	iss := newFakeIssuer(t)
	withAudience := iss.sign(t, jwt.MapClaims{"aud": []string{audience}, "azp": testClientID})
	withoutAudience := iss.sign(t, nil)

	tests := []struct {
		name  string
		token string

		assertErr require.ErrorAssertionFunc
		wantUser  string
	}{
		{
			name:  "success - token for the configured audience",
			token: withAudience,

			assertErr: require.NoError,
			wantUser:  testSubject,
		},
		{
			name:  "error - token without the configured audience",
			token: withoutAudience,

			assertErr: requireAuthError,
			wantUser:  "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			verifier, err := NewVerifier(t.Context(), iss.URL, testClientID, "", audience, "")
			require.NoError(t, err, "create verifier")

			req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
			req.Header.Set("Authorization", "Bearer "+tc.token)

			// Run test
			user, err := verifier.Auth(t.Context(), nil, req)

			// Assert
			tc.assertErr(t, err, "error of Auth")
			require.Equal(t, tc.wantUser, user, "user name")
		})
	}
}

// The daemon uses a zero value Verifier until OIDC is configured.
func TestVerifier_Auth_zeroValue(t *testing.T) {
	t.Parallel()

	// Setup
	iss := newFakeIssuer(t)
	verifier := &Verifier{}

	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+iss.sign(t, nil))

	// Run test
	user, err := verifier.Auth(t.Context(), nil, req)

	// Assert
	requireAuthErrorIs(oidc.ErrDiscoveryFailed)(t, err, "error of Auth")
	require.Empty(t, user, "user name")
}

func TestVerifier_Logout(t *testing.T) {
	t.Parallel()

	iss := newFakeIssuer(t)
	deadIssuer := unreachableIssuer(t)

	tests := []struct {
		name    string
		issuer  string
		cookies map[string]string
		idToken string

		wantEndSession bool
	}{
		{
			name:    "no ID token",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_access": "access"},
			idToken: "",

			wantEndSession: false,
		},
		{
			name:    "ID token ends the session at the issuer",
			issuer:  iss.URL,
			cookies: map[string]string{"oidc_id": "id-token-1"},
			idToken: "id-token-1",

			wantEndSession: true,
		},
		{
			name:    "issuer unreachable",
			issuer:  deadIssuer,
			cookies: map[string]string{"oidc_id": "id-token-2"},
			idToken: "id-token-2",

			wantEndSession: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			verifier, err := NewVerifier(t.Context(), tc.issuer, testClientID, "", "", "")
			require.NoError(t, err, "create verifier")

			req := httptest.NewRequest(http.MethodPost, "/oidc/logout", http.NoBody)
			for name, value := range tc.cookies {
				req.AddCookie(&http.Cookie{Name: name, Value: value})
			}

			rec := httptest.NewRecorder()

			// Run test
			verifier.Logout(rec, req)

			// Assert
			require.Equal(t, map[string]string{"oidc_access": "", "oidc_id": "", "oidc_refresh": ""}, responseCookies(rec), "all OIDC cookies are cleared")
			requireHTTPOnlyCookies(t, rec)
			for _, cookie := range rec.Result().Cookies() {
				require.True(t, cookie.Expires.Equal(time.Unix(0, 0)), "cookie %q must expire", cookie.Name)
			}

			require.Equal(t, tc.wantEndSession, iss.endSessionCalled(tc.idToken), "session ended at the issuer")
		})
	}
}

func TestVerifier_Login(t *testing.T) {
	t.Parallel()

	iss := newFakeIssuer(t)
	deadIssuer := unreachableIssuer(t)

	tests := []struct {
		name   string
		issuer string

		wantStatus      int
		wantLocation    string
		wantQuery       url.Values
		randomQueryKeys []string
		wantCookieNames []string
	}{
		{
			name:   "success - redirect to the issuer",
			issuer: iss.URL,

			wantStatus:   http.StatusFound,
			wantLocation: iss.URL + "/authorize",
			wantQuery: url.Values{
				"audience":              {"https://api.example.com"},
				"client_id":             {testClientID},
				"code_challenge_method": {"S256"},
				"redirect_uri":          {"https://example.com/oidc/callback"},
				"response_type":         {"code"},
				"scope":                 {"openid offline_access"},
			},
			randomQueryKeys: []string{"code_challenge", "state"},
			wantCookieNames: []string{"pkce", "state"},
		},
		{
			name:   "error - issuer unreachable",
			issuer: deadIssuer,

			wantStatus:      http.StatusBadGateway,
			wantLocation:    "",
			wantQuery:       url.Values{},
			randomQueryKeys: []string{},
			wantCookieNames: []string{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			verifier, err := NewVerifier(t.Context(), tc.issuer, testClientID, "", "https://api.example.com", "")
			require.NoError(t, err, "create verifier")

			req := httptest.NewRequest(http.MethodGet, "/oidc/login", http.NoBody)
			rec := httptest.NewRecorder()

			// Run test
			verifier.Login(rec, req)

			// Assert
			require.Equal(t, tc.wantStatus, rec.Code, "status code, body: %s", rec.Body.String())

			location, err := url.Parse(rec.Header().Get("Location"))
			require.NoError(t, err, "parse redirect location")

			query := location.Query()
			for _, key := range tc.randomQueryKeys {
				require.NotEmpty(t, query.Get(key), "random query parameter %q", key)
				query.Del(key)
			}

			location.RawQuery = ""
			require.Equal(t, tc.wantLocation, location.String(), "redirect location without query")
			require.Equal(t, tc.wantQuery, query, "query parameters of the redirect")
			require.ElementsMatch(t, tc.wantCookieNames, slices.Collect(maps.Keys(responseCookies(rec))), "names of the cookies set on the response")
			requireHTTPOnlyCookies(t, rec)
		})
	}
}

func TestVerifier_Callback(t *testing.T) {
	t.Parallel()

	iss := newFakeIssuer(t)
	deadIssuer := unreachableIssuer(t)

	accessToken := iss.sign(t, nil)
	idToken := iss.sign(t, nil)
	iss.tokenResponses["code-full"] = map[string]any{"access_token": accessToken, "token_type": "Bearer", "refresh_token": "refresh", "id_token": idToken, "expires_in": 3600}
	iss.tokenResponses["code-no-refresh"] = map[string]any{"access_token": accessToken, "token_type": "Bearer", "id_token": idToken, "expires_in": 3600}

	tests := []struct {
		name         string
		issuer       string
		query        string
		stateCookies map[string]string

		wantStatus   int
		wantLocation string
		wantCookies  map[string]string
	}{
		{
			name:         "success - all tokens",
			issuer:       iss.URL,
			query:        "code=code-full&state=state-1",
			stateCookies: map[string]string{"state": "state-1", "pkce": "verifier"},

			wantStatus:   http.StatusMovedPermanently,
			wantLocation: "/ui/",
			wantCookies:  map[string]string{"state": "", "pkce": "", "oidc_access": accessToken, "oidc_refresh": "refresh", "oidc_id": idToken},
		},
		{
			name:         "success - no refresh token",
			issuer:       iss.URL,
			query:        "code=code-no-refresh&state=state-1",
			stateCookies: map[string]string{"state": "state-1", "pkce": "verifier"},

			wantStatus:   http.StatusMovedPermanently,
			wantLocation: "/ui/",
			wantCookies:  map[string]string{"state": "", "pkce": "", "oidc_access": accessToken, "oidc_id": idToken},
		},
		{
			name:         "error - code rejected by issuer",
			issuer:       iss.URL,
			query:        "code=code-unknown&state=state-1",
			stateCookies: map[string]string{"state": "state-1", "pkce": "verifier"},

			wantStatus:   http.StatusUnauthorized,
			wantLocation: "",
			wantCookies:  map[string]string{"state": "", "pkce": ""},
		},
		{
			name:         "error - state cookie missing",
			issuer:       iss.URL,
			query:        "code=code-full&state=state-1",
			stateCookies: map[string]string{},

			wantStatus:   http.StatusUnauthorized,
			wantLocation: "",
			wantCookies:  map[string]string{},
		},
		{
			name:         "error - issuer unreachable",
			issuer:       deadIssuer,
			query:        "code=code-full&state=state-1",
			stateCookies: map[string]string{"state": "state-1", "pkce": "verifier"},

			wantStatus:   http.StatusBadGateway,
			wantLocation: "",
			wantCookies:  map[string]string{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			verifier, err := NewVerifier(t.Context(), tc.issuer, testClientID, "", "", "")
			require.NoError(t, err, "create verifier")

			// The relying party stores state and PKCE (proof key for code exchange) in signed cookies.
			cookieHandler := httphelper.NewCookieHandler(verifier.cookieKey, verifier.cookieKey, httphelper.WithUnsecure())
			cookieRec := httptest.NewRecorder()
			for name, value := range tc.stateCookies {
				require.NoError(t, cookieHandler.SetCookie(cookieRec, name, value))
			}

			req := httptest.NewRequest(http.MethodGet, "/oidc/callback?"+tc.query, http.NoBody)
			for _, cookie := range cookieRec.Result().Cookies() {
				req.AddCookie(cookie)
			}

			rec := httptest.NewRecorder()

			// Run test
			verifier.Callback(rec, req)

			// Assert
			require.Equal(t, tc.wantStatus, rec.Code, "status code, body: %s", rec.Body.String())
			require.Equal(t, tc.wantLocation, rec.Header().Get("Location"), "redirect location")
			require.Equal(t, tc.wantCookies, responseCookies(rec), "cookies set on the response")
			requireHTTPOnlyCookies(t, rec)
		})
	}
}

func TestVerifier_retryGetAccessTokenVerifier(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		initial           *op.AccessTokenVerifier
		discoveryFailures int32
		runFor            time.Duration

		wantInitialized    bool
		wantDiscoveryCalls int32
	}{
		{
			name:              "context canceled before first retry",
			initial:           nil,
			discoveryFailures: 0,
			runFor:            5 * time.Second,

			wantInitialized:    false,
			wantDiscoveryCalls: 0,
		},
		{
			name:              "already initialized by a request",
			initial:           &op.AccessTokenVerifier{},
			discoveryFailures: 0,
			runFor:            15 * time.Second,

			wantInitialized:    true,
			wantDiscoveryCalls: 0,
		},
		{
			name:              "issuer available on second retry",
			initial:           nil,
			discoveryFailures: 1,
			runFor:            25 * time.Second,

			wantInitialized:    true,
			wantDiscoveryCalls: 2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			iss := newFakeIssuer(t)
			iss.discoveryFailures.Store(tc.discoveryFailures)

			synctest.Test(t, func(t *testing.T) {
				// Setup
				verifier := &Verifier{issuer: iss.URL, state: &verifierState{accessTokenVerifier: tc.initial}, retryInterval: defaultRetryInterval}
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})

				// Run test
				go func() {
					verifier.retryGetAccessTokenVerifier(ctx)
					close(done)
				}()

				time.Sleep(tc.runFor)
				cancel()
				<-done

				// Assert
				require.Equal(t, tc.wantInitialized, verifier.state.accessTokenVerifier != nil, "access token verifier initialized")
				require.Equal(t, tc.wantDiscoveryCalls, iss.discoveryCalls.Load(), "calls of the discovery endpoint")
			})
		})
	}
}

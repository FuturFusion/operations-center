package oidc

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

const unresponsiveScheme = "unresponsive-once"

// unresponsiveIssuer never answers the first request to each host. It works without a network, so the fake clock of synctest can advance.
type unresponsiveIssuer struct {
	seen sync.Map
}

func (i *unresponsiveIssuer) RoundTrip(req *http.Request) (*http.Response, error) {
	_, seen := i.seen.LoadOrStore(req.URL.Host, struct{}{})
	if !seen {
		<-req.Context().Done()
		return nil, req.Context().Err()
	}

	issuer := unresponsiveScheme + "://" + req.URL.Host

	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(fmt.Sprintf(`{"issuer":%q,"jwks_uri":%q}`, issuer, issuer+"/jwks"))),
		Request:    req,
	}, nil
}

// A protocol can be registered only once, also if the test runs multiple times.
var registerUnresponsiveIssuer = sync.OnceFunc(func() {
	http.DefaultTransport.(*http.Transport).RegisterProtocol(unresponsiveScheme, &unresponsiveIssuer{})
})

func TestNewVerifier_unresponsiveIssuer(t *testing.T) {
	t.Parallel()

	registerUnresponsiveIssuer()

	synctest.Test(t, func(t *testing.T) {
		// Setup
		initialized := func(verifier *Verifier) bool {
			verifier.state.mu.Lock()
			defer verifier.state.mu.Unlock()

			return verifier.state.accessTokenVerifier != nil
		}

		// Run test
		start := time.Now()
		verifier, err := NewVerifier(t.Context(), unresponsiveScheme+"://"+uuid.NewString(), testClientID, "", "", "")
		wait := time.Since(start)

		initializedAtReturn := initialized(verifier)

		time.Sleep(defaultRetryInterval)
		synctest.Wait()

		// Assert
		require.NoError(t, err)
		require.Equal(t, initialDiscoveryTimeout, wait, "expect the first discovery to be limited")
		require.False(t, initializedAtReturn, "expect the first discovery to fail")
		require.True(t, initialized(verifier), "expect the background retry to outlive the first discovery")
	})
}

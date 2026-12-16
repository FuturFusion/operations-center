package api

import (
	"context"
	"net"
	"net/http"

	internalenvironment "github.com/FuturFusion/operations-center/internal/environment/osenv"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/internal/util/response"
	"github.com/FuturFusion/operations-center/shared/api"
)

type osProxyHandler struct {
	prefix string
	env    interface{ HasIncusOSStateDir() bool }
}

func registerOSProxy(router Router, prefix string, authorizer *authz.Authorizer, env interface{ HasIncusOSStateDir() bool }) {
	handler := &osProxyHandler{
		prefix: prefix,
		env:    env,
	}

	router.HandleFunc("/", response.With(handler.apiOSProxy, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)))
}

func (o *osProxyHandler) apiOSProxy(r *http.Request) response.Response {
	// Check if this is an IncusOS system.
	if !o.env.HasIncusOSStateDir() {
		return response.BadRequest(api.NotIncusOSError)
	}

	// Prepare the proxy.
	transport := &http.Transport{
		DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			return net.Dial("unix", internalenvironment.IncusOSSocket)
		},
	}

	proxy := newSanitizingProxy(transport, "http", "incus-os")

	// Allow IncusOS to adjust the returned paths to the prefix used by the proxy.
	r.Header.Add("X-IncusOS-Proxy", o.prefix)

	// Handle the request.
	return response.ManualResponse(func(w http.ResponseWriter) error {
		http.StripPrefix(o.prefix, proxy).ServeHTTP(w, r)

		return nil
	})
}

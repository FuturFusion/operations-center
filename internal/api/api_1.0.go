package api

import (
	"net/http"

	"github.com/FuturFusion/operations-center/internal/security/authn"
	"github.com/FuturFusion/operations-center/internal/util/response"
	"github.com/FuturFusion/operations-center/internal/version"
	"github.com/FuturFusion/operations-center/shared/api"
)

type api10Handler struct {
	// environment returns the environment of this server, which is only shown to trusted clients.
	environment func() api.ServerEnvironment
}

func registerAPI10Handler(router Router, environment func() api.ServerEnvironment) {
	handler := &api10Handler{
		environment: environment,
	}

	router.HandleFunc("GET /{$}", response.With(handler.api10Get))
}

// swagger:operation GET /1.0 server server_get_untrusted
//
//	Get the server environment
//
//	Shows a small subset of the server environment and configuration
//	which is required by untrusted clients to reach a server.
//	Only trusted clients get the environment of the server.
//	For untrusted clients, `auth` is `untrusted` and environment is missing.
//
//	---
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/ServerTrustedResponse"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (h *api10Handler) api10Get(r *http.Request) response.Response {
	srv := api.ServerUntrusted{
		APIStatus:     api.APIStatus,
		APIVersion:    api.APIVersion,
		Auth:          api.AuthenticationUntrusted,
		AuthMethods:   []string{api.AuthenticationMethodOIDC, api.AuthenticationMethodTLS},
		ServerVersion: version.Version,
	}

	// Return the authentication protocol, if any, the client has been authenticated with.
	ctx := r.Context()

	authenticated, authenticatedOK := ctx.Value(authn.CtxAuthenticated).(bool)
	protocol, protocolOK := ctx.Value(authn.CtxProtocol).(string)

	if !authenticatedOK || !authenticated || !protocolOK || protocol == "" {
		return response.SyncResponseETag(true, srv, nil)
	}

	srv.Auth = protocol

	username, ok := ctx.Value(authn.CtxUsername).(string)
	if ok {
		srv.AuthUserName = username
	}

	environment := h.environment()

	return response.SyncResponseETag(true, api.ServerTrusted{
		ServerUntrusted: srv,
		Environment:     &environment,
	}, nil)
}

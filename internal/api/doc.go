// Operations Center API
//
// Operations Center is the central overview of an Incus deployment. Servers
// that run Hypervisor OS register with it. Operations Center tracks and rolls
// out updates, creates Incus clusters and keeps an inventory of the resources
// of all clusters.
//
// The API is served over HTTPS. Most responses are JSON objects with a `type`
// field. The value is `sync` for a completed request, `async` for a request
// that runs in the background and `error` for a failure. A successful response
// carries its result in `metadata`. File downloads, the metrics and the image
// server endpoints return the raw content instead.
//
// Clients authenticate with a TLS client certificate or with an OIDC bearer
// token. The TLS client certificate is negotiated at the transport level.
// Swagger 2.0 cannot express it. The `oidc` security definition describes the
// bearer token. These endpoints need no authentication: GET /1.0, the
// registration of a server with a token (POST /1.0/provisioning/servers), the
// self update of a server (PUT /1.0/provisioning/servers/:self), all GET
// requests below /1.0/provisioning/updates, the images of public token seeds,
// the Secure Boot media and the image server below /incus-images/.
//
// GET on a single object returns an ETag header for most objects. Send this
// value in the If-Match header of a PUT request. If the object changed in the
// meantime, the server rejects the request with status 412.
//
// Besides the documented status codes, any endpoint can return 401 if the
// authentication fails, 502 if a managed server or cluster returns an error,
// and 503 if a required service, for example the cluster leader, is
// temporarily not available.
//
// Every POST request needs a Content-Type header. A PUT, PATCH or DELETE
// request needs it if the request has a body. The server rejects the media
// types `text/plain`, `application/x-www-form-urlencoded` and
// `multipart/form-data` with status 415. This protects against cross-site
// request forgery, because browsers send these media types to other sites
// without a check. The upload of an Incus image is the only exception. It uses
// `multipart/form-data`. Requests through the local Unix socket are not
// checked.
//
//	Schemes: https
//	BasePath: /
//	Version: 1.0
//	License: Apache-2.0 https://www.apache.org/licenses/LICENSE-2.0
//
//	Consumes:
//	  - application/json
//
//	Produces:
//	  - application/json
//
//	SecurityDefinitions:
//	  oidc:
//	    type: apiKey
//	    name: Authorization
//	    in: header
//	    description: OIDC bearer token, sent as `Bearer <token>`.
//
// swagger:meta
package api

# REST API

Operations Center has a REST API over HTTPS. The web UI and the command line
interface (CLI) use this API. The [reference](#reference) at the end of this
page lists all endpoints.

## Endpoints

The API endpoints are below `/1.0`. `GET /1.0` returns information about
Operations Center and the authentication methods. It needs no authentication.

Two further groups of endpoints are not in the reference:

* `/os/` passes requests on to the Hypervisor OS API of the Operations Center
  host.
* `/1.0/provisioning/servers/{name}/os/` passes requests on to the Hypervisor
  OS API of a managed Hypervisor OS server.

See the
[Hypervisor OS API reference](https://docs.futurfusion.io/hypervisor-os/main/reference/api/)
for these endpoints.

## Authentication

A client authenticates with one of these methods:

* A trusted TLS client certificate. See
  [security settings](settings.md#security-settings).
* An OpenID Connect (OIDC) token in the `Authorization: Bearer <token>`
  header. The web UI keeps the token in a cookie. See
  [OIDC](settings.md#oidc).
* The local Unix socket. Only local users with access to the socket can use
  it.

These endpoints need no authentication:

* `GET /1.0`
* the registration of a server with a provisioning token
  (`POST /1.0/provisioning/servers`)
* the self update of a server (`PUT /1.0/provisioning/servers/:self`)
* all `GET` requests below `/1.0/provisioning/updates`
* the installation images of public [token seeds](token.md#public-token-seed)
* the Secure Boot media of the server deployment
* the image server below `/incus-images/`

## Requests

Every `POST` request needs a `Content-Type` header. A `PUT`, `PATCH` or
`DELETE` request needs it if the request has a body. Operations Center rejects
the media types `text/plain`, `application/x-www-form-urlencoded` and
`multipart/form-data` with status 415. This protects against cross-site request
forgery, because browsers send these media types to other sites without a check.
These requests are exceptions:

* The upload of an Incus image with `POST /1.0/images/incus` uses
  `multipart/form-data`.
* The registration of a server with `POST /1.0/provisioning/servers?token=...`
  sends no `Content-Type`.
* The update of a server record by the server itself with
  `PUT /1.0/provisioning/servers/:self` sends no `Content-Type`.

Requests through the local Unix socket are not checked.

A list endpoint returns the URLs of the objects. Add `?recursion=1` to get the
full objects. Many list endpoints also accept a `filter` query parameter. See
[filters](filters.md).

## Responses

Most responses are JSON objects with the following fields:

| Field         | Description                                                                                              |
| :---          | :---                                                                                                     |
| `type`        | `sync` for a completed request, `async` for a request that runs in the background, `error` for a failure |
| `status`      | Status text, for example `Success`                                                                       |
| `status_code` | Status code of the request                                                                               |
| `metadata`    | Result of the request                                                                                    |

File downloads, the metrics and the image server endpoints return the raw
content instead.

An error response has the `error` and `error_code` fields. Its `metadata`
contains:

| Field        | Description                                                               |
| :---         | :---                                                                      |
| `reason`     | Reason of the error, for example `not_found` or `operation_not_permitted` |
| `hint`       | How to fix the error, if Operations Center knows it                       |
| `details`    | Further information as key and value pairs                                |
| `request_id` | ID of the request. The `X-Request-Id` response header has the same value  |

Include the request ID in a bug report. It identifies the request in the log
of Operations Center.

## Concurrent changes

`GET` on a single object returns an `ETag` header for most objects. Send this
value in the `If-Match` header of a `PUT` request. If the object changed in
the meantime, Operations Center rejects the request with status 412. So a
client does not overwrite the change of another client. Without `If-Match`,
Operations Center does not check for changes.

## Compression

The API compresses JSON responses with gzip if the `Accept-Encoding` request
header allows gzip with a quality value above zero. The API does not compress
responses smaller than 1024 bytes. The API does not compress the responses of
the Hypervisor OS endpoints `/os/` and `/1.0/provisioning/servers/{name}/os/`.
Responses outside these endpoints include `Vary: Accept-Encoding`.

## Reference

The reference is generated from the source code. It is read only, so you
cannot send requests from this page. To download the specification, use
<a href="../../rest-api.yaml">`rest-api.yaml`</a>.

<link rel="stylesheet" type="text/css" href="../../_static/swagger-ui/swagger-ui.css" ></link>
<link rel="stylesheet" type="text/css" href="../../_static/swagger-override.css" ></link>
<div id="swagger-ui"></div>

<script src="../../_static/swagger-ui/swagger-ui-bundle.js" charset="UTF-8"> </script>
<script src="../../_static/swagger-ui/swagger-ui-standalone-preset.js" charset="UTF-8"> </script>
<script>
window.onload = function() {
  // Begin Swagger UI call region
  const ui = SwaggerUIBundle({
    url: window.location.pathname +"../../rest-api.yaml",
    dom_id: '#swagger-ui',
    deepLinking: true,
    presets: [
      SwaggerUIBundle.presets.apis,
      SwaggerUIStandalonePreset
    ],
    plugins: [],
    validatorUrl: "none",
    defaultModelsExpandDepth: -1,
    supportedSubmitMethods: []
  })
  // End Swagger UI call region

  window.ui = ui
}
</script>

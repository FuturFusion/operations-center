# Authentication

Operations Center accepts requests only from authenticated clients, with a few
exceptions. Authentication answers who the client is. Authorization answers
what the client may do. See
[access Operations Center](../getting-started/access.md) for the first steps.

## Authentication methods

| Method                 | Protocol | User name                              | Used by                                   |
| :---                   | :---     | :---                                   | :---                                      |
| TLS client certificate | `tls`    | SHA-256 fingerprint of the certificate | CLI, web UI, scripts, monitoring systems  |
| OpenID Connect (OIDC)  | `oidc`   | Value of the OIDC claim                | CLI, web UI                               |
| Local Unix socket      | `unix`   | empty                                  | Local tools on the Operations Center host |

`GET /1.0` shows how Operations Center sees the client. The `auth` field
contains the protocol, or `untrusted` for a client that is not authenticated.
`auth_user_name` contains the user name.

Operations Center tries the methods in this order: Unix socket, OIDC, TLS. If a
client sends an invalid OIDC token, the request fails with status 401, even if
the TLS client certificate is trusted.

### TLS client certificates

Operations Center trusts a TLS client certificate if its fingerprint is in the
[security settings](settings.md#trusted-tls-clients). It only checks the
certificate itself, not a CA. The certificate must be within its validity
period. The connection uses TLS 1.3 or newer.

A metrics only certificate can only read the metrics. See
[metrics](metrics.md#access).

The members of an [Operations Center cluster](high-availability.md) trust each
other through their member certificates.

### OIDC

OIDC is active if `oidc.issuer` and `oidc.client_id` are set. See
[OIDC](settings.md#oidc) for the settings.

Register Operations Center as a public client at the identity provider. It uses
the authorization code flow with PKCE (Proof Key for Code Exchange) and needs
no client secret. Use these values:

* Callback URL: `https://<address>/oidc/callback`. `<address>` is the host name
  and port that the web browsers use to reach Operations Center.
* Logout URL: `https://<address>`.
* Allow the device authorization grant for the CLI.
* Allow refresh tokens. Operations Center requests the `offline_access` scope
  by default.

Operations Center reads the token from the `Authorization: Bearer <token>`
header. The web UI keeps the tokens in cookies instead. Operations Center
refreshes an expired token of the web UI with the refresh token.

Operations Center checks the signature, the expiry and the audience of each
token. See [OIDC](settings.md#oidc) for the audience rules.

If the identity provider is not reachable, Operations Center answers OIDC
requests with status 503. It retries the connection every 10 seconds. Before
Operations Center saves a change of the OIDC settings, it checks that the
issuer is reachable.

### Local Unix socket

Local tools on the Operations Center host use the Unix socket. A request
through the socket has full access. On Hypervisor OS, there is no local shell,
so only Operations Center itself and Hypervisor OS use the socket.

## Requests without authentication

These requests need no authentication:

* `GET /1.0`
* The download of updates below `/1.0/provisioning/updates`
* The download of the installation image of a public
  [token seed](token.md)
* The Secure Boot enrollment media of the automated deployment
* The [Incus image server](image-server.md) below `/incus-images`
* The registration of a new server with a [provisioning token](token.md)
* The update of a registered server with its own certificate

## Authorization

Without OpenFGA, every authenticated client has full access. The only
exception is a metrics only certificate.

With OpenFGA, Operations Center asks OpenFGA for each OIDC request. TLS clients
with full access and the Unix socket do not depend on OpenFGA. See
[OpenFGA](settings.md#openfga) for the settings and for what happens if
OpenFGA is not reachable.

If only some OpenFGA settings are set, OpenFGA is not active. Then OIDC users
have no access.

### Relations and entitlements

The OpenFGA model has one object, `server:operations-center`. A user gets
access through a relation to this object. Each relation includes the rights of
the relations below it:

| Relation   | Entitlements                                                        | Typical use                                |
| :---       | :---                                                                | :---                                       |
| `admin`    | `can_admin`, `can_create`, `can_delete`, `can_debug`, and all below | Change settings, create and remove objects |
| `operator` | `can_edit`, and all below                                           | Change objects and run actions             |
| `user`     | `can_view`, `can_view_metrics`                                      | Read access                                |
| `viewer`   | `can_view`, `can_view_metrics`                                      | Read access                                |

The entitlements protect these requests:

| Entitlement        | Requests                                                                                                                                                                  |
| :---               | :---                                                                                                                                                                      |
| `can_view`         | Read servers, clusters, cluster templates, updates, channels, images, warnings and the inventory                                                                          |
| `can_view_metrics` | Read the [metrics](metrics.md)                                                                                                                                            |
| `can_edit`         | Change objects and run actions, for example update a cluster, deploy a server or acknowledge a warning. Read [tokens](token.md#access)                                    |
| `can_create`       | Create objects, for example clusters, tokens and channels, and refresh the updates                                                                                        |
| `can_delete`       | Remove objects                                                                                                                                                            |
| `can_admin`        | The [settings](settings.md) below `/1.0/system`, the changes to the Operations Center cluster and its join tokens, the Hypervisor OS API below `/os` and the SQL endpoint |
| `can_debug`        | The [pprof debug endpoints](settings.md#pprof-debug-endpoints), the [support bundle](support-bundle.md) and the [BMC dump](server.md#bmc-commands)                        |

Operations Center writes the model to the OpenFGA store when it first uses the
store. It also adds the tuple `user:* authenticated server:operations-center`.
This relation grants no entitlement.

### Grant access to a user

To grant a relation, write a tuple to the OpenFGA store. The user is
`user:<name>`. `<name>` is the value of the OIDC claim, see
[OIDC](settings.md#oidc). For example, to make `alice@example.com` an
operator, write this tuple:

```json
{
  "user": "user:alice@example.com",
  "relation": "operator",
  "object": "server:operations-center"
}
```

Use the OpenFGA CLI or the OpenFGA API to write the tuple. Operations Center
does not write tuples for users.

## Log in with the CLI

To use OIDC with the CLI, add the remote with `--auth-type oidc`:

```shell
operations-center remote add <name> <url> --auth-type oidc
```

The CLI uses the OAuth device authorization flow. It shows a URL and a code
and opens a web browser. Log in at the identity provider and confirm the code.
The CLI stores the tokens in `oidc-tokens/<remote>.json` in its configuration
directory and refreshes them automatically.

The CLI also presents its TLS client certificate to an OIDC remote. If the
OIDC settings of Operations Center change, remove the remote and add it again.

## Log in with the web UI

With a trusted TLS client certificate in the web browser, the web UI is
logged in without further steps. If OIDC is active, select "Log in" to log in
at the identity provider. "Log out" ends the OIDC session. It does not end the
access with a TLS client certificate, because the browser keeps sending the
certificate.

# Settings

The settings of Operations Center are grouped in sections. Each section has its
own CLI command and its own API endpoint:

| Section                                   | CLI command                            | API endpoint              |
| :---                                      | :---                                   | :---                      |
| [Network settings](#network-settings)     | `operations-center system network`     | `/1.0/system/network`     |
| [Security settings](#security-settings)   | `operations-center system security`    | `/1.0/system/security`    |
| [System settings](#system-settings)       | `operations-center system settings`    | `/1.0/system/settings`    |
| [Update settings](#update-settings)       | `operations-center system updates`     | `/1.0/system/updates`     |
| [Cluster settings](#cluster-settings)     | `operations-center system cluster`     | `/1.0/system/cluster`     |
| [Server certificate](#server-certificate) | `operations-center system certificate` | `/1.0/system/certificate` |

To show a section, run `show`. To change it, run `edit`. For example:

```shell
operations-center system network show
operations-center system network edit
```

`edit` opens the section as YAML in a text editor. With the API, `GET` returns
a section and `PUT` replaces it. `PUT` replaces the whole section, so send all
fields. A field that is missing gets its empty value.

With OpenFGA, all endpoints below `/1.0/system` require the `can_admin`
entitlement on the `server:operations-center` object. The `admin` relation
grants this entitlement. The same applies to the Hypervisor OS API below `/os`
and to the SQL endpoint below `/internal/sql`. So only admins can use them.

## Member settings and shared settings

If Operations Center runs as a cluster, most settings are shared by all
members. A few settings are local to each member:

* `rest_server_address` and `cluster_address` of the network settings
* `log_level`, `log_levels`, `pprof_enabled`, `metrics_enabled` and
  `metrics_components` of the system settings

All other settings are shared. A change to a shared setting applies to all
members. See [Operations Center cluster](high-availability.md#configuration) for
details.

## Network settings

| Configuration         | Description                                                                                 | Value(s)       | Default |
| :---                  | :---                                                                                        | :---           | :---    |
| `address`             | URL of Operations Center that the managed Hypervisor OS servers and the BMCs use to connect | `https://` URL |         |
| `rest_server_address` | Address and port that the REST API listens on                                               | address:port   |         |
| `cluster_address`     | Address and port of this member for the communication within the cluster                    | address:port   |         |

`address`
: It is required if `rest_server_address` is set or if Operations Center is
  clustered. Enabling clustering sets it to `https://` and the cluster address
  of the first member, if it is empty. A change also updates the address on all
  managed servers. If a server cannot be updated, Operations Center rejects the
  change.

`rest_server_address`
: If it is empty, the REST API is only available on the local Unix socket. The
  host must be an IP address. Without a host, for example `:8443`, the REST API
  listens on all addresses. Without a port, Operations Center uses port `8443`.

`cluster_address`
: Operations Center sets it when you enable clustering or join a cluster. You
  cannot change it while Operations Center is clustered.

## Security settings

| Configuration                                  | Description                                                               | Value(s)        | Default |
| :---                                           | :---                                                                      | :---            | :---    |
| `trusted_tls_client_cert_fingerprints`         | List of SHA-256 certificate fingerprints belonging to trusted TLS clients | list of strings |         |
| `trusted_tls_client_certificates`              | List of X509 PEM encoded certificates belonging to trusted TLS clients    | list of strings |         |
| `trusted_tls_metrics_client_cert_fingerprints` | List of SHA-256 certificate fingerprints of metrics only certificates     | list of strings |         |
| `trusted_tls_metrics_client_certificates`      | List of X509 PEM encoded metrics only certificates                        | list of strings |         |
| `trusted_https_proxies`                        | List of IP addresses of trusted HTTPS proxies                             | list of strings |         |
| `oidc`                                         | OpenID Connect (OIDC) configuration, see [OIDC](#oidc)                    |                 |         |
| `openfga`                                      | OpenFGA configuration, see [OpenFGA](#openfga)                            |                 |         |
| `acme`                                         | ACME certificate renewal configuration, see [ACME](#acme)                 |                 |         |

### Trusted TLS clients

Operations Center derives the SHA-256 fingerprint of every certificate in
`trusted_tls_client_certificates` when it loads the configuration. It adds
these fingerprints to the trusted fingerprints in memory. So both settings
grant the client access to Operations Center. Operations Center never writes
the derived fingerprints to the configuration. So removing a certificate is
enough to revoke the access it grants.

In contrast to bare fingerprints, Operations Center also passes the
certificates on to the servers and clusters it deploys. So whoever has access
to Operations Center also has access to what Operations Center deploys. See
[application configuration](cluster.md#application-configuration) for how to
opt out of this for a specific cluster.

Operations Center passes a certificate on when it deploys a server. Removing it
from `trusted_tls_client_certificates` only revokes the access to Operations
Center itself. The deployed servers keep trusting the certificate until you
remove it from their trust store as well.

A certificate in `trusted_tls_metrics_client_cert_fingerprints` or
`trusted_tls_metrics_client_certificates` is a metrics only certificate. It can
only read the metrics. See [metrics](metrics.md#access) for details. A change
takes effect without a restart.

A fingerprint is the full SHA-256 fingerprint of the certificate. Upper case and
lower case are both valid. Colons are optional.

A certificate must not be trusted for full access and be a metrics only
certificate at the same time. Operations Center rejects such a configuration.
This also applies to the configuration file at start.

Operations Center does not pass a metrics only certificate on to the servers it
deploys. On Hypervisor OS, a metrics only certificate does not count as a
trusted TLS client. At least one certificate with full access is still
required.

### Trusted HTTPS proxies

Use `trusted_https_proxies` if a load balancer or proxy forwards the
connections to Operations Center. Each entry is the IP address of a proxy.

A connection from a trusted proxy can start with a PROXY protocol header.
Operations Center then uses the client address from this header, for example in
the access log. The proxy must pass TLS through to Operations Center.

Operations Center logs failed TLS handshakes from a trusted proxy only at the
`DEBUG` level. So the health checks of a load balancer do not fill the log. A
change takes effect without a restart.

### OIDC

| Configuration    | Description                                               | Value(s)             | Default                  |
| :---             | :---                                                      | :---                 | :---                     |
| `oidc.issuer`    | OIDC issuer                                               | URL                  |                          |
| `oidc.client_id` | OIDC client ID used for the communication with the issuer | string               |                          |
| `oidc.scopes`    | Scopes to request                                         | comma separated list | `openid, offline_access` |
| `oidc.audience`  | Audience that the OIDC tokens are verified against        | string               |                          |
| `oidc.claim`     | Claim that identifies the user                            | string               | `email`, then `sub`      |

OIDC is active if `oidc.issuer` and `oidc.client_id` are set. Without
`oidc.claim`, Operations Center uses the `email` claim. If the token has no
`email` claim, it uses the `sub` claim.

Operations Center only accepts OIDC tokens that the issuer created for
`oidc.client_id`. The token must contain the client ID in the `aud`, `azp` or
`client_id` claim. If `oidc.audience` is set, the `aud` claim must also contain
this value. This prevents the use of tokens that the issuer created for other
applications.

### OpenFGA

| Configuration       | Description                                              | Value(s) | Default |
| :---                | :---                                                     | :---     | :---    |
| `openfga.api_token` | API token used for communication with the OpenFGA system | string   |         |
| `openfga.api_url`   | URL of the OpenFGA API                                   | URL      |         |
| `openfga.store_id`  | ID of the OpenFGA store                                  | string   |         |

OpenFGA is active if all three settings are set. If OIDC is active and all
three OpenFGA settings are empty, every OIDC user has full access.

If OpenFGA is configured but not reachable, Operations Center denies all
requests from OIDC users. Trusted TLS clients and the local Unix socket keep
working.

Operations Center writes its authorization model to the OpenFGA store. The
`can_admin` entitlement requires the current model. If the store still has an
older model, OpenFGA rejects the check for `can_admin`. Then Operations Center
denies all OIDC users on the endpoints above, including admins. This happens
if the model update fails, for example because the API token has only read
access. Operations Center retries the update in the background. Until the
update succeeds, use a trusted TLS client certificate. Access with a TLS
client certificate does not depend on OpenFGA. It is the emergency access for
when the normal access fails. Use it to fix the OpenFGA configuration in the
security settings.

#### Secret values

Some values in the responses of the REST API are secrets, for example the
password of a BMC. Only a caller with the `can_edit` entitlement gets these
values. With OpenFGA, the `operator` and the `admin` relations grant it. For
every other caller, the response contains `[REDACTED]` instead of a secret
value. In tables and detail views, the command line client and the web UI show
`***` instead of the placeholder, also inside a URL. A configuration in JSON or
YAML format contains the placeholder unchanged.

Operations Center rejects a request that contains `[REDACTED]` in a secret value.
This prevents Operations Center from storing the placeholder in place of the
secret.

The following secret values are hidden:

* The BMC password of a server.
* The encryption recovery keys of a server and the recovery keys of its drives
  and storage pools.
* The WireGuard private keys, the WireGuard pre-shared keys, the proxy passwords
  and the Wake-on-LAN passwords in the network configuration of a server.
* The token UUID and the URL of the installation media in the deployment status
  of a server, and the image URL of a virtual media of its BMC. Operations
  Center also replaces them in the error messages of the deployment status.
* The service configuration template, the application configuration template
  and the default values of the variables of a cluster template.
* The user name, the password, the query values and the fragment in the URL
  of an image source.
* The configuration values with a secret in the configuration and the devices
  of instances, their snapshots and profiles in the inventory. See
  [secrets in the inventory](inventory.md#secrets).

### ACME

With the Automatic Certificate Management Environment (ACME), Operations Center
gets its [server certificate](#server-certificate) from an ACME server, for
example Let's Encrypt.

| Configuration                 | Description                                      | Value(s)            | Default                                          |
| :---                          | :---                                             | :---                | :---                                             |
| `acme.agree_tos`              | Agree to the ACME terms of service               | `true` or `false`   | `false`                                          |
| `acme.ca_url`                 | URL of the directory resource of the ACME server | URL                 | `https://acme-v02.api.letsencrypt.org/directory` |
| `acme.challenge`              | ACME challenge type                              | `HTTP-01`, `DNS-01` | `HTTP-01`                                        |
| `acme.domain`                 | Domain for which the certificate is issued       | string              |                                                  |
| `acme.email`                  | Email address used for the account registration  | string              |                                                  |
| `acme.http_challenge_address` | Address of the HTTP server for `HTTP-01`         | address:port        | `:80`                                            |
| `acme.provider`               | DNS provider for `DNS-01`                        | string              |                                                  |
| `acme.provider_environment`   | Environment variables for the DNS provider       | list of strings     |                                                  |
| `acme.provider_resolvers`     | DNS resolvers for `DNS-01`                       | list of strings     |                                                  |

ACME is active if `acme.domain` and `acme.email` are set and `acme.agree_tos`
is `true`. Only then Operations Center fills in the defaults of
`acme.challenge`, `acme.http_challenge_address` and `acme.ca_url`.

Operations Center checks the certificate every 24 hours. It renews the
certificate after 80% of its validity period. In a cluster, a renewal only
runs if all members are online. To renew the certificate now, run:

```shell
operations-center system certificate renew
```

```{note}
After a change of the ACME configuration, Operations Center renews the
certificate in the background. It can take some time until the new certificate
is available.
```

#### ACME server with a private CA

Operations Center runs `lego` to get the certificate from the ACME server.
`lego` checks the certificate of the ACME server against the system CA pool.
If your ACME server uses a private CA, add the root CA certificate to the
system CA pool. If a different root CA signs the issued certificates, add this
root CA certificate as well.

On Hypervisor OS, add the root CA certificates to `custom_ca_certs` in the
security configuration of the Operations Center host:

```shell
operations-center provisioning server os system security edit <server-name>:
```

Use the name of the server with the type `operations-center`, as shown by
`operations-center provisioning server list`. Then reboot the host, so all
services use the new CA certificates:

```shell
operations-center provisioning server os system reboot <server-name>:
```

Operations Center adds the `custom_ca_certs` of its host to the images it
creates for the provisioning of new servers. So new servers trust the private
CA from the first boot. For servers that are already deployed, add the root
CA certificates in the same way.

Later renewals do not need a restart. `lego` reads the system CA pool on every
run.

If you configure ACME on an Incus cluster, Operations Center trusts the
cluster through the system CA pool of its host after the first renewal. In this
case, the private CA must be in the system CA pool of the Operations Center
host. The connection URL of the cluster must use a host name that the
certificate covers. To add the root CA certificate to `custom_ca_certs` of
the Operations Center host directly, run:

```shell
operations-center admin os system security edit
```

## System settings

| Configuration                   | Description                                                                                                   | Value(s)             | Default                         |
| :---                            | :---                                                                                                          | :---                 | :---                            |
| `log_level`                     | Default log level for Operations Center logs. Empty means `WARN`                                              | string               | `WARN`                          |
| `log_levels`                    | Log levels per component, overriding `log_level`, see *Per component log levels* below for details            | map of string:string |                                 |
| `server_registration_scriptlet` | Scriptlet which is executed during server registration, see *Server registration scriptlet* below for details | string               |                                 |
| `pprof_enabled`                 | Enable the pprof debug endpoints, see *pprof debug endpoints* below for details                               | `true` or `false`    | `false`                         |
| `metrics_enabled`               | Enable the metrics endpoint, see *Metrics components* below for details                                       | `true` or `false`    | `true`                          |
| `metrics_components`            | Components that expose metrics, see *Metrics components* below for details                                    | list of strings      | `runtime`, `api`, `daemon.task`, `state` |

The supported log levels are `TRACE`, `DEBUG`, `INFO`, `WARN` and `ERROR`.

```{warning}
At the `TRACE` level, Operations Center logs every argument and every return
value of the services, repositories and adapters. Operations Center replaces
the secrets that it recognizes by their name or format with `[REDACTED]`. Other
values can still contain secrets, for example keys, tokens or passwords. In
production, use
`TRACE` only for a short time and only for the components under investigation.
Protect the log files and remove them after the investigation. Check the logs
for secrets before you share them.
```

### Per component log levels

`log_level` applies to the whole daemon. `log_levels` raises or lowers the
verbosity for individual components, so a component under investigation can be
logged verbosely while the rest of the daemon stays quiet.

Component names are hierarchical. Dots separate the levels. A level for a
component also applies to all of its children. The most specific configuration
wins. Components without a matching entry use `log_level`.

```yaml
settings:
  log_level: WARN
  log_levels:
    provisioning: DEBUG
    provisioning.server_repo: TRACE
```

With this configuration, Operations Center logs everything below `provisioning`
at `DEBUG` and `provisioning.server_repo` at `TRACE`. It logs the rest at
`WARN`.

Every log record of a component has the component name in the `component` log
attribute.

Operations Center rejects a change of the settings that contains a level for an
unknown component. An unknown component in the configuration file does not stop
the start. Operations Center ignores the component and logs an error. An update
of Operations Center can remove a component. In this case, remove the component from
`log_levels` before or together with the next change of the settings.

The top level component names are:

| Component      | Covers                                                                                                            |
| :---           | :---                                                                                                              |
| `access_log`   | The access log of the REST API                                                                                    |
| `api`          | Serving the REST API requests                                                                                     |
| `config`       | Applying a configuration change                                                                                   |
| `daemon`       | Start and stop of the daemon, with one component per background task, for example `daemon.task.refresh_inventory` |
| `image`        | The Incus image service                                                                                           |
| `inventory`    | The inventory of the cluster resources                                                                            |
| `provisioning` | Servers, clusters, tokens, updates, channels and cluster templates                                                |
| `security`     | Authentication (`security.authn`) and authorization (`security.authz`)                                            |
| `system`       | The system settings                                                                                               |
| `warning`      | The warnings                                                                                                      |

Below the top level, each service, repository and adapter of a component has
its own name, for example `provisioning.server_service`,
`provisioning.server_repo` or `inventory.server_client`.

````{dropdown} Complete list of log components
```{include} settings_log_components.md
```
````

Changes to `log_levels` take effect without a restart. The `--verbose` and
`--debug` command line flags of `operations-centerd` only change the default
log level. The per component log levels always apply.

### Metrics components

Operations Center serves metrics at `/1.0/metrics`. See [Metrics](metrics.md).
`metrics_enabled` enables or disables the endpoint. If it is `false`, the
endpoint returns an error and no metrics are collected.

`metrics_components` lists the components that expose metrics. A component
that is not in the list exposes no metrics.

Component names are hierarchical. Dots separate the levels. Enabling a
component also enables all of its children.

```yaml
settings:
  metrics_enabled: true
  metrics_components:
    - runtime
    - api
    - daemon.task
    - state
```

Operations Center rejects a change of the settings that contains an unknown
component. An unknown component in the configuration file does not stop the
start. Operations Center ignores the component.

````{dropdown} Complete list of metrics components
```{include} settings_metrics_components.md
```
````

Changes to `metrics_enabled` and `metrics_components` take effect immediately.
A restart is not required.

### pprof debug endpoints

Operations Center exposes the Go runtime profiling data in the format of
[pprof](https://pkg.go.dev/net/http/pprof) on the REST API below
`/internal/debug/pprof/`. Use them to collect CPU and memory profiles,
goroutine dumps and execution traces, for example to investigate an issue with
the development team. The endpoints are not part of the versioned API.
They can change or be removed without notice.

The endpoints are disabled by default. To enable them, set `pprof_enabled` to
`true`. Operations Center serves them on the regular REST API listener. They
require authentication. With OpenFGA, they require the `can_debug` entitlement
on the server. The `admin` relation grants this entitlement.

To download a profile, use the command line client:

```shell
operations-center admin debug pprof heap
operations-center admin debug pprof profile --seconds 30
operations-center admin debug pprof goroutine --debug 2
```

For `profile` and `trace`, `--seconds` sets the duration of the capture. The
limit is 300 seconds. Only one capture runs at a time. To analyze a profile,
use `go tool pprof <file>`. To analyze a trace, use `go tool trace <file>`.

### Server registration scriptlet

The server registration scriptlet is a
[Starlark](https://github.com/google/starlark-go/blob/master/doc/spec.md)
scriptlet. Starlark is a subset of Python. Operations Center runs the
scriptlet when a server registers. The scriptlet can set properties of the
server and run actions on the server.

The entry point is the `server_registration` function. It takes one argument
with the data of the registering server. This argument is a dictionary with
the fields of the server as the REST API shows them, for example `name`,
`type`, `hardware_data` and `os_data`. Do not name the argument `server`. This
name would hide the `server` namespace.

Example:

```starlark
def server_registration(candidate):
  server.set_description("some description")
```

The functions are grouped in the following namespaces.

#### Server namespace

The functions in the `server` namespace set properties of the registering
server:

| Function                                    | Description                                                                                                    |
| :---                                        | :---                                                                                                           |
| `server.set_connection_url(connection_url)` | Set the connection URL of the registering server.                                                              |
| `server.set_description(description)`       | Set the description of the registering server.                                                                 |
| `server.set_name(name)`                     | Set the name of the registering server.                                                                        |
| `server.set_properties(properties)`         | Set the properties of the registering server. `properties` is a dictionary with string keys and string values. |
| `server.set_update_channel(update_channel)` | Set the update channel of the registering server. `update_channel` is the name of an existing update channel.  |

#### Hypervisor OS namespace

The functions in the `incusos` namespace read and change the configuration and
the state of the registering server through the Hypervisor OS API:

| Function                                         | Description                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| :---                                             | :---                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| `incusos.add_application(name)`                  | Add a non-primary application to the server. See the [Hypervisor OS documentation](https://docs.futurfusion.io/hypervisor-os/main/reference/applications/non-primary/) for the supported non-primary applications.                                                                                                                                                                                                                                                                                                                                                                             |
| `incusos.get_service(service)`                   | Get the configuration of a service on the registering server. `service` names the service, for example `lvm`. See the [Hypervisor OS API reference](https://docs.futurfusion.io/hypervisor-os/main/reference/api/#/services) for the complete list of services.                                                                                                                                                                                                                                                                                                                                |
| `incusos.get_system(resource)`                   | Get the state and the configuration of a system resource of the registering server. `resource` names the resource, for example `kernel` or `logging`. See the [Hypervisor OS API reference](https://docs.futurfusion.io/hypervisor-os/main/reference/api/#/system) for the complete list of resources.                                                                                                                                                                                                                                                                                         |
| `incusos.set_service(service, config)`           | Set the configuration of a service on the registering server. `service` names the service, for example `lvm`. `config` is the configuration dictionary that the service expects. See the [Hypervisor OS API reference](https://docs.futurfusion.io/hypervisor-os/main/reference/api/#/services) for the complete list of services and their configuration.                                                                                                                                                                                                                                     |
| `incusos.set_system(resource, config)`           | Set the configuration of a system resource on the registering server. `resource` names the resource, for example `kernel` or `logging`. `config` is the configuration dictionary that the resource expects. See the [Hypervisor OS API reference](https://docs.futurfusion.io/hypervisor-os/main/reference/api/#/system) for the complete list of resources and their configuration.                                                                                                                                                                                                           |
| `incusos.trigger_action(resource, action, body)` | Run an action on the registering server. `resource` names the resource, for example `storage`. Use an empty string (`""`) for actions on the root level, for example `reboot`. `action` names the action, for example `reboot` or `scrub-pool`. The colon (`:`) prefix of the REST API is optional. Operations Center adds it if it is missing. `body` is a dictionary with the parameters of the action. See the [Hypervisor OS API reference](https://docs.futurfusion.io/hypervisor-os/main/reference/api/#/system) for the complete list of resources, their actions and their parameters. |

#### Log namespace

The functions in the `log` namespace write messages to the log of Operations
Center.

| Function               | Description                                                                                                    |
| :---                   | :---                                                                                                           |
| `log.error(*messages)` | Add a log entry to the log of Operations Center at error level. `messages` is one or more message arguments.   |
| `log.info(*messages)`  | Add a log entry to the log of Operations Center at info level. `messages` is one or more message arguments.    |
| `log.warn(*messages)`  | Add a log entry to the log of Operations Center at warning level. `messages` is one or more message arguments. |

## Update settings

| Configuration                                | Description                                                                  | Value(s)          | Default                                           |
| :---                                         | :---                                                                         | :---              | :---                                              |
| `source`                                     | URL of the update source                                                     | URL               | `https://images.linuxcontainers.org/os/`          |
| `signature_verification_root_ca`             | Root CA certificate that verifies the signature of the updates from `source` | PEM certificate   | Root CA of the default `source`                   |
| `filter_expression`                          | Filter for updates, see [update filter](update.md#update-filter)             | expression        | `"stable" in upstream_channels`                   |
| `file_filter_expression`                     | Filter for update files, see [file filter](update.md#file-filter)            | expression        | `applies_to_architecture(architecture, "x86_64")` |
| `updates_default_channel`                    | [Update channel](channel.md) of new updates                                  | channel name      | `stable`                                          |
| `server_default_channel`                     | [Update channel](channel.md) of new servers, clusters and tokens             | channel name      | `stable`                                          |
| `image_server_authentication_by_query_param` | Send the authentication token as query parameter                             | `true` or `false` | `false`                                           |

See [update source](update.md#update-source) for how Operations Center uses
`source` and `signature_verification_root_ca`. Before Operations Center saves a
change, it tests the connection to the update source with the new settings.

An empty `source` stops the download of updates, for example in an air-gapped
setup.

An empty `filter_expression` or `file_filter_expression` disables the filter.
Then Operations Center downloads all updates or all files.

An empty `updates_default_channel` or `server_default_channel` gets the default
`stable`.

If Operations Center runs on Hypervisor OS, it authenticates at the update
source with a token of its host. By default, it sends the token in the
`X-IncusOS-Authentication` HTTP header. If
`image_server_authentication_by_query_param` is `true`, it sends the token in
the `token` query parameter instead. Use this for an update source that does
not accept the header.

## Cluster settings

All members of an [Operations Center cluster](high-availability.md) share the
cluster settings.

| Configuration               | Description                                                                                         | Value(s)              | Default |
| :---                        | :---                                                                                                | :---                  | :---    |
| `offline_threshold_seconds` | Time without a heartbeat, after which a member counts as offline. The heartbeats run at half of it. | integer, more than 10 | `20`    |

## Server certificate

Operations Center presents its server certificate to the clients of the REST
API and to the managed servers. In a cluster, all members share one server
certificate.

To show the certificate, run:

```shell
operations-center system certificate show
```

The output contains the certificate, its fingerprint, subject, issuer,
validity period and subject alternative names. Operations Center never returns
the private key.

To replace the certificate, run:

```shell
operations-center system certificate set <cert.crt> <cert.key>
```

The certificate file can contain intermediate CA certificates after the server
certificate. Put them in order, so that each certificate is signed by the next
one. Operations Center rejects a key that does not match the certificate.

After a change, Operations Center uses the new certificate at once. It also
sends the certificate to all managed servers. If a server is not reachable,
Operations Center retries when it checks the server again. On Hypervisor OS,
Operations Center restarts the OpenFGA application on its host, if it is
installed.

If [ACME](#acme) is active, Operations Center replaces the certificate
automatically. To renew an ACME certificate now, run
`operations-center system certificate renew`.

## Cache

Operations Center caches the installation images of
[token seeds](token.md). To remove the cached images, run:

```shell
operations-center system clean-cache
```

The API endpoint is `POST /1.0/system/:clean-cache`. Operations Center creates
the images again when they are downloaded the next time. An image that is
being created at this moment can be removed as well. Then the download fails
and must be retried.

# System settings

With OpenFGA, all endpoints below `/1.0/system` require the `can_admin`
entitlement on the server. The `admin` relation grants this entitlement. These
endpoints include the security settings. The same applies
to the IncusOS API below `/os` and to the SQL endpoint below `/internal/sql`.
So only admins can use them.

Several global settings are available to be configured in Operations Center:

## Network settings

| Configuration         | Description                                                              | Value(s)          | Default                       |
| :---                  | :---                                                                     | :---              | :---                          |
| `address`             | Address of Operations Center which is used by managed servers to connect | https:\/\/address | same as `rest_server_address` |
| `rest_server_address` | Address/port over which the REST API will be served                      | address:port      | `*:8443`                      |
| Configuration         | Description                                                                                                                 | Value(s)          | Default                                                        |
| :---                  | :---                                                                                                                        | :---              | :---                                                           |
| `address`             | Address of Operations Center which is used by managed servers to connect, required if clustered or listening on the network | https:\/\/address | `https://` and the cluster address of the first cluster member |
| `rest_server_address` | Address/port over which the REST API will be served                                                                         | address:port      | `*:8443`                                                       |
| `cluster_address`     | Address/port of this cluster member for the communication within the cluster, can not be changed while clustered            | address:port      |                                                                |

## Security settings

| Configuration                                  | Description                                                                               | Value(s)          | Default |
| :---                                           | :---                                                                                      | :---              | :---    |
| `trusted_tls_client_cert_fingerprints`         | List of SHA256 certificate fingerprints belonging to trusted TLS clients                  | list of strings   |         |
| `trusted_tls_client_certificates`              | List of X509 PEM encoded certificates belonging to trusted TLS clients                    | list of strings   |         |
| `trusted_tls_metrics_client_cert_fingerprints` | List of SHA256 certificate fingerprints of metrics only certificates                      | list of strings   |         |
| `trusted_tls_metrics_client_certificates`      | List of X509 PEM encoded metrics only certificates                                        | list of strings   |         |
| `oidc`                                         | OIDC configuration                                                                        |                   |         |
| `openfga`                                      | OpenFGA configuration                                                                     |                   |         |
| `acme`                                         | ACME certificate renewal configuration                                                    |                   |         |

The SHA256 fingerprint of every certificate in `trusted_tls_client_certificates`
is derived when the configuration is loaded and added to the trusted fingerprints
in memory, therefore both settings grant the respective client access to
Operations Center. The derived fingerprints are never written to the
configuration, so removing a certificate is all it takes to revoke the access it
grants.

In contrast to bare fingerprints, the certificates are additionally passed on to
the servers and clusters deployed by Operations Center, so whoever has access to
Operations Center also has access to what Operations Center deploys. See
[application configuration](cluster.md#application-configuration) for how to opt
out of this for a specific cluster.

A certificate is passed on at the time a system is deployed. Removing it from
`trusted_tls_client_certificates` therefore only revokes the access to Operations
Center itself, the already deployed systems keep trusting the certificate until
it is removed from their trust store as well.

A certificate in `trusted_tls_metrics_client_cert_fingerprints` or
`trusted_tls_metrics_client_certificates` is a metrics only certificate. It can
only read the metrics. See [metrics](metrics.md#access) for details. A change
takes effect without a restart.

A fingerprint is the full SHA256 fingerprint of the certificate. Upper case and
lower case are both valid. Colons are optional.

A certificate must not be trusted for full access and be a metrics only
certificate at the same time. Operations Center rejects such a configuration.
This also applies to the configuration file at start.

Operations Center does not pass a metrics only certificate on to the systems it
deploys. On IncusOS, a metrics only certificate does not count as a trusted TLS
client. At least one certificate with full access is still required.

### OIDC

| Configuration    | Description                                                | Value(s) | Default |
| :---             | :---                                                       | :---     | :---    |
| `oidc.issuer`    | OIDC issuer                                                | string   |         |
| `oidc.client_id` | OIDC client ID used for communication with OIDC issuer     | string   |         |
| `oidc.scope`     | Scopes to be requested                                     | string   |         |
| `oidc.audience`  | Audience the OIDC tokens should be verified against        | string   |         |
| `oidc.claim`     | Claim which should be used to identify the user or subject | string   |         |

Operations Center only accepts OIDC tokens that the issuer created for
`oidc.client_id`. The token must contain the client ID in the `aud`, `azp` or
`client_id` claim. If `oidc.audience` is set, the `aud` claim must also contain
this value. This prevents the use of tokens that the issuer created for other
applications.

### OpenFGA

| Configuration | Description                                              | Value(s) | Default |
| :---          | :---                                                     | :---     | :---    |
| `api_token`   | API token used for communication with the OpenFGA system | string   |         |
| `api_url`     | URL of the OpenFGA API                                   | string   |         |
| `store_id`    | ID of the OpenFGA store                                  | string   |         |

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
client certificate does not depend on OpenFGA. It is the "break glass" access:
an emergency access for when the normal access fails. Use it to fix the
OpenFGA configuration in the security settings.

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

- The BMC password of a server.
- The encryption recovery keys of a server and the recovery keys of its drives
  and storage pools.
- The WireGuard private keys, the WireGuard pre-shared keys, the proxy passwords
  and the Wake-on-LAN passwords in the network configuration of a server.
- The token UUID and the URL of the installation media in the deployment status
  of a server, and the image URL of a virtual media of its BMC. Operations
  Center also replaces them in the error messages of the deployment status.
- The service configuration template, the application configuration template
  and the default values of the variables of a cluster template.
- The user name, the password, the query values and the fragment in the URL
  of an image source.
- The configuration values with a secret in the configuration and the devices
  of instances, their snapshots and profiles in the inventory. See
  [secrets in the inventory](inventory.md#secrets).

### ACME

Certificate renewal will be re-attempted every 24 hours, The certificate will be replaced after 80% of its validity period has passed.

| Configuration             | Description                                                         | Value(s)          | Default                                          |
| :---                      | :---                                                                | :---              | :---                                             |
|  `agree_tos`              | Agree to ACME terms of service.                                     | true/false        | false                                            |
|  `ca_url`                 | URL to the directory resource of the ACME service.                  | string            | `https://acme-v02.api.letsencrypt.org/directory` |
|  `challenge`              | ACME challenge type to use.                                         | HTTP-01 or DNS-01 | `HTTP-01`                                        |
|  `domain`                 | Domain for which the certificate is issued.                         | string            |                                                  |
|  `email`                  | Email address used for the account registration.                    | string            |                                                  |
|  `http_challenge_address` | Address and interface for HTTP server (used by HTTP-01).            | string            | `:80`                                            |
|  `provider`               | Backend provider for the challenge (used by DNS-01).                | string            |                                                  |
|  `provider_environment`   | Environment variables to set during the challenge (used by DNS-01). | list of strings   |                                                  |
|  `provider_resolvers`     | List of DNS resolvers (used by DNS-01).                             | list of strings   |                                                  |

```{note}
Renewal of ACME certificates after a change of the configuration is happening
asynchronously in the background. It may take some time until the new
certificates are available.
```

#### ACME server with a private CA

Operations Center runs `lego` to get the certificate from the ACME server.
`lego` checks the certificate of the ACME server against the system CA pool.
If your ACME server uses a private CA, add the root CA certificate to the
system CA pool. If a different root CA signs the issued certificates, add this
root CA certificate as well.

On IncusOS, add the root CA certificates to `custom_ca_certs` in the security
configuration of the IncusOS host that runs Operations Center:

```shell
operations-center provisioning server os system security edit <server name>:
```

Use the name of the server with the type `operations-center`, as shown by
`operations-center provisioning server list`. Then reboot the host, so all
services use the new CA certificates:

```shell
operations-center provisioning server os system reboot <server name>:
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
certificate covers.

```shell
operations-center admin os system security edit
```

## System settings

| Configuration                   | Description                                                                                                   | Value(s)             | Default                         |
| :---                            | :---                                                                                                          | :---                 | :---                            |
| `log_level`                     | Default log level for Operations Center logs                                                                  | string               | `WARN`                          |
| `log_levels`                    | Log levels per component, overriding `log_level`, see *Per component log levels* below for details            | map of string:string |                                 |
| `server_registration_scriptlet` | Scriptlet which is executed during server registration, see *Server registration scriptlet* below for details | string               |                                 |
| `pprof_enabled`                 | Enable the pprof debug endpoints, see *pprof debug endpoints* below for details                               | true/false           | false                           |
| `metrics_enabled`               | Enable the metrics endpoint, see *Metrics components* below for details                                       | true/false           | true                            |
| `metrics_components`            | Components that expose metrics, see *Metrics components* below for details                                    | list of strings      | `runtime`, `api`, `daemon.task` |

The supported log levels are `TRACE`, `DEBUG`, `INFO`, `WARN` and `ERROR`.

```{warning}
At the `TRACE` level, Operations Center logs every argument and every return
value of the services, repositories and adapters. These values can contain
secrets, e.g. keys, tokens, passwords or certificates. In production, use
`TRACE` only for a short time and only for the components under investigation.
Protect the log files and remove them after the investigation. Check the logs
for secrets before you share them.
```

### Per component log levels

`log_level` applies to the whole daemon. `log_levels` raises or lowers the
verbosity for individual components, so a component under investigation can be
logged verbosely while the rest of the daemon stays quiet.

Component names are hierarchical, the levels are separated by dots. A level
configured for a component applies to all of its children as well and the most
specific configuration wins. Components without a matching entry use `log_level`.

```yaml
settings:
  log_level: WARN
  log_levels:
    provisioning: DEBUG
    provisioning.server_repo: TRACE
```

With this configuration everything below `provisioning` is logged at `DEBUG`,
`provisioning.server_repo` is logged at `TRACE` and the rest of the daemon is
logged at `WARN`.

Every log record emitted by a component carries the component name in the
`component` log attribute.

A level configured for a component which is not known is rejected.

The top level component names are:

| Component      | Covers                                                                                                                |
|:---------------|:----------------------------------------------------------------------------------------------------------------------|
| `access_log`   | The access log of the REST API                                                                                        |
| `api`          | Serving the REST API requests                                                                                         |
| `config`       | Applying a configuration change                                                                                       |
| `daemon`       | Startup and shutdown of the daemon, including one component per background task, e.g. `daemon.task.refresh_inventory` |
| `image`        | The Incus image service                                                                                               |
| `inventory`    | The inventory of the cluster resources                                                                                |
| `provisioning` | Servers, clusters, tokens, updates, channels and cluster templates                                                    |
| `security`     | Authentication (`security.authn`) and authorization (`security.authz`)                                                |
| `system`       | The system settings                                                                                                   |
| `warning`      | The warnings                                                                                                          |

Below the top level, the services, repositories and adapters of a component each
have a name of their own, e.g. `provisioning.server_service`,
`provisioning.server_repo` or `inventory.image_server_client`.

````{dropdown} Complete list of log components
```{include} settings_log_components.md
```
````

Changes to `log_levels` take effect immediately, a restart is not required. The
`--verbose` and `--debug` command line flags of `operations-centerd` only govern
the default log level, the per component log levels always apply.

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
```

Operations Center rejects an update that contains an unknown component. An
unknown component in the configuration file does not stop the start. Operations
Center ignores the component.

````{dropdown} Complete list of metrics components
```{include} settings_metrics_components.md
```
````

Changes to `metrics_enabled` and `metrics_components` take effect immediately.
A restart is not required.

### pprof debug endpoints

Operations Center exposes the Go runtime profiling data in the format of
[pprof](https://pkg.go.dev/net/http/pprof) on the REST API below
`/internal/debug/pprof/`. This allows to collect CPU and memory profiles,
goroutine dumps and execution traces, e.g. when investigating an issue together
with the development team. The endpoints are not part of the versioned API.
They can change or be removed without notice.

The endpoints are disabled by default and need to be enabled with the
`pprof_enabled` setting. They are served on the regular REST API listener and
require authentication. With OpenFGA, the `can_debug` entitlement on the server
is required, which is granted to the `admin` relation.

A profile is downloaded with the command line client:

```shell
operations-center admin debug pprof heap
operations-center admin debug pprof profile --seconds 30
operations-center admin debug pprof goroutine --debug 2
```

For `profile` and `trace`, `--seconds` sets the duration of the capture, which
is limited to 300 seconds. Only one capture runs at a time. The downloaded
profile can be analyzed with `go tool pprof <file>` respectively
`go tool trace <file>`.

### Server registration scriptlet

The server registration scriptlet is a [Starlark language](https://github.com/google/starlark-go/blob/master/doc/spec.md)
(which is a subset of Python) scriptlet which is executed during server
registration. It can be used to set properties of the registered server and
perform additional actions against the server.

The entry point for the server registration scriptlet is the
`server_registration` function which takes a single argument [`candidate`](https://github.com/FuturFusion/operations-center/blob/9cea2aecd9b387afb0e753f710a2b642956164e0/internal/provisioning/server_model.go#L22-L43)
which represents the server being registered.

Example:

```starlark
def server_registration(candidate):
  server.set_description("some description")
```

The functions available in the scriptlet are provided through different
namespaces as follows:

#### Server namespace

Functions in the server namespace can be used to set properties of the server
being registered:

| Function                                    | Description |
| :---                                        | :---        |
| `server.set_connection_url(connection_url)` | Set the connection URL of the server being registered. |
| `server.set_description(description)`       | Set the description of the server being registered. |
| `server.set_name(name)`                     | Set the name of the server being registered. |
| `server.set_properties(properties)`         | Set the properties of the server being registered. Properties is a dictionary of string key-value pairs of type string. |
| `server.set_update_channel(update_channel)` | Set the update channel of the server being registered. Update channel is a string which should match the name of an existing update channel. |

#### IncusOS namespace

Functions in the incusos namespace can be used to get and set information
(config, state) from the actual server being registered:

| Function                                         | Description |
| :---                                             | :---        |
| `incusos.add_application(name)`                         | Add a non-primary application to the server. See the [IncusOS documentation](https://linuxcontainers.org/incus-os/docs/main/reference/applications/non-primary/) for the supported non-primary applications. |
| `incusos.get_service(service)`                   | Get the configuration of a service on the server being registered. Service is a string which identifies the service to get the configuration of, e.g. `lvm`. See the [IncusOS API documentation](https://linuxcontainers.org/incus-os/docs/main/reference/api/#/services) for the complete list of services. |
| `incusos.get_system(resource)`                   | Get the state and configuration of a system resource from the server being registered. Resource is a string which identifies the resource to get, e.g. `kernel` or `logging`. See the [IncusOS API documentation](https://linuxcontainers.org/incus-os/docs/main/reference/api/#/system) for the complete list of resources. |
| `incusos.set_service(service, config)`           | Set the configuration of a service on the server being registered. Service is a string which identifies the service to set the configuration of, e.g. `lvm`. Configuration is the configuration dictionary expected by the respective service. See the [IncusOS API documentation](https://linuxcontainers.org/incus-os/docs/main/reference/api/#/services) for the complete list of services and their expected configuration. |
| `incusos.set_system(resource, config)`           | Set the configuration of a system resource on the server being registered. Resource is a string which identifies the resource to set, e.g. `kernel` or `logging`. Configuration is the configuration dictionary expected by the respective resource. See the [IncusOS API documentation](https://linuxcontainers.org/incus-os/docs/main/reference/api/#/system) for the complete list of resources and their expected configuration. |
| `incusos.trigger_action(resource, action, body)` | Execute a command on the server being registered. Resource is a string which identifies the resource to execute the command on (e.g. `storag`"). Use empty string (`""`) for root level commands like `reboot`. Action is a string which identifies the action to be executed (e.g. `reboot` or `scrub-pool`) The colon (`:`) prefix present in the REST API is optional and added automatically if missing. Body is a dictionary containing the parameters for the action. See the [IncusOS API documentation](https://linuxcontainers.org/incus-os/docs/main/reference/api/#/system) for the complete list of resources, their actions and the expected parameters. |

#### Log namespace

The log namespace provides functions to log messages during server registration.

| Function               | Description |
| :---                   | :---        |
| `log.error(*messages)` | Add a log entry to operations-center's log at error level. `messages` is one or more message arguments.    |
| `log.info(*messages)`  | Add a log entry to operations-center's log at info level. `messages` is one or more message arguments.     |
| `log.warn(*messages)`  | Add a log entry to operations-center's log at warning level. `messages` is one or more message arguments.  |

## Update settings

| Configuration                    | Description                                                              | Value(s) | Default                                                     |
| :---                             | :---                                                                     | :---     | :---                                                        |
| `source`                         | Source is the URL of the origin, the updates should be fetched from      | string   | `https://images.linuxcontainers.org/os/`                    |
| `signature_verification_root_ca` | Certificate used to verify the signature of updates provided by `source` | string   | root certificate used to sign updates from default `source` |
| `filter_expression`              | Filter expression to filter updates, see [update] for details            | string   | `"stable" in upstream_channels`                             |
| `file_filter_expression`         | Filter expression to filter update files, see [update] for details       | string   | `applies_to_architecture(architecture, "x86_64")`           |
| `updates_default_channel`        | Default channel for updates, see [channel] for details                   | string   | `stable`                                                    |
| `server_default_channel`         | Default channel for servers/clusters, see [channel] for details          | string   | `stable`                                                    |

## Cluster settings

The cluster settings are shared by all members of a cluster, see
[high availability](high-availability.md). They are changed through
`/1.0/system/cluster` or `operations-center system cluster edit`.

| Configuration               | Description                                                                                         | Value(s)              | Default |
| :---                        | :---                                                                                                | :---                  | :---    |
| `offline_threshold_seconds` | Time without a heartbeat, after which a member counts as offline. The heartbeats run at half of it. | integer, more than 10 | `20`    |

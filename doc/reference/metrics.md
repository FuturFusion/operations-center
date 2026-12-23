# Metrics

Operations Center exposes metrics about itself on the REST API. A monitoring
system can collect these metrics to observe the health of Operations Center.

## Endpoint

Operations Center serves the metrics at `GET /1.0/metrics` on the regular REST
API listener.

The endpoint supports several formats. The `Accept` header of the request selects
the format:

| `Accept` header                                                                                | Format                                                                      |
| :---                                                                                           | :---                                                                        |
| `application/openmetrics-text; version=1.0.0`                                                  | [OpenMetrics](https://prometheus.io/docs/specs/om/open_metrics_spec/) 1.0.0 |
| `application/openmetrics-text`                                                                 | OpenMetrics 0.0.1                                                           |
| `application/vnd.google.protobuf; proto=io.prometheus.client.MetricFamily; encoding=delimited` | Prometheus protobuf format                                                  |
| any other value                                                                                | Prometheus text format                                                      |

## Access

The endpoint requires authentication. With OpenFGA, the user needs the
`can_view_metrics` entitlement on the server. The `viewer` relation grants this
entitlement.

A monitoring system does not need full access to Operations Center. Add its TLS
client certificate to `trusted_tls_metrics_client_cert_fingerprints` or
`trusted_tls_metrics_client_certificates`. A certificate in one of these lists is
a metrics only certificate. See
[security settings](settings.md#security-settings) for the rules of these
settings.

A metrics only certificate can only read the metrics. Every other request that
needs a permission fails with a 403 error. An OpenFGA relation does not change
this. Endpoints that need no authentication stay reachable.

`GET /1.0` returns `tls` in the `auth` field for a metrics only certificate. The
field shows how the client is authenticated. It does not show what the client is
allowed to do. The web UI and the CLI therefore treat a metrics only certificate
as logged in, but every request except the metrics fails with a 403
error. Use a metrics only certificate only to collect metrics.

The endpoint is enabled by default. Set `metrics_enabled` to `false` in the
[system settings](settings.md#system-settings) to disable it. A request to a
disabled endpoint fails with status 400 and the reason
`operation_not_permitted`.

## Collect the metrics

Fetch the metrics with a trusted TLS client certificate or with a metrics only
certificate:

```shell
curl --cert client.crt --key client.key https://operations-center.example.com:8443/1.0/metrics
```

Request the OpenMetrics format:

```shell
curl --cert client.crt --key client.key \
  -H 'Accept: application/openmetrics-text; version=1.0.0' \
  https://operations-center.example.com:8443/1.0/metrics
```

The following example shows a scrape configuration for Prometheus:

```yaml
scrape_configs:
  - job_name: operations-center
    scheme: https
    metrics_path: /1.0/metrics
    tls_config:
      cert_file: /etc/prometheus/operations-center/client.crt
      key_file: /etc/prometheus/operations-center/client.key
      ca_file: /etc/prometheus/operations-center/server.crt
    static_configs:
      - targets:
          - operations-center.example.com:8443
```

The `access_log` component logs every request to the endpoint at the `INFO`
level. The default log level is `WARN`, so these records do not appear by
default. Set `access_log` to `INFO` in `log_levels` in the system settings to
see them.

## Components

Components group the metrics. The `metrics_components` setting lists the
enabled components. A disabled component exposes no metrics. See
[metrics components](settings.md#metrics-components) for the complete list.

| Component            | Metrics                                                               | Enabled by default |
| :---                 | :---                                                                  | :---               |
| `runtime`            | Go runtime, process, build information and the metrics handler        | yes                |
| `api`                | Count, server errors, aborted responses and duration of HTTP requests | yes                |
| `daemon.task`        | Errors, duration, last success and interval of the background tasks   | yes                |
| `state`              | Number of servers, clusters, updates and other entities               | yes                |
| all other components | Count, errors and duration of the method calls of the component       | no                 |

All other components are services, repositories and adapters, for example
`provisioning.server_service` or `inventory.server_client`. Enable a top
level name, for example `provisioning`, to enable all components below it.

The defaults apply to new installations. Operations Center saves the list of
enabled components in its configuration file. An upgrade keeps the saved list.
It does not enable new components. To enable a new component after an upgrade,
add it to `metrics_components` in the system settings.

## Metrics of the `runtime` component

| Metric                             | Type  | Description                                                                |
| :---                               | :---  | :---                                                                       |
| `go_*`                             | mixed | Go runtime, for example goroutines, memory and garbage collection          |
| `process_*`                        | mixed | Process, for example CPU time, memory and open file descriptors            |
| `promhttp_metric_handler_*`        | mixed | Requests served by the metrics endpoint                                    |
| `operations_center_build_info`     | gauge | Version of Operations Center in the `version` label. The value is always 1 |
| `operations_center_uptime_seconds` | gauge | Time in seconds since the start of Operations Center                       |

## Metrics of the `api` component

| Metric                                            | Type      | Labels                    | Description                                      |
| :---                                              | :---      | :---                      | :---                                             |
| `operations_center_http_requests_total`           | counter   | `method`, `route`, `code` | Number of HTTP requests                          |
| `operations_center_http_request_errors_total`     | counter   | `method`, `route`         | Number of HTTP requests with a server error      |
| `operations_center_http_requests_aborted_total`   | counter   | `method`, `route`         | Number of HTTP requests with an aborted response |
| `operations_center_http_request_duration_seconds` | histogram | `method`, `route`         | Duration of the HTTP requests in seconds         |

The labels have the following values:

| Label    | Value                                                                                                                                           |
| :---     | :---                                                                                                                                            |
| `method` | HTTP method of the request. The value is `other` for a method that is not a standard HTTP method in upper case                                  |
| `route`  | Path pattern of the matched route, for example `/1.0/provisioning/servers/{name}`. The value is `unmatched` for a request that matches no route |
| `code`   | HTTP status code of the response                                                                                                                |

### Covered requests

The metrics cover the HTTP requests that reach the handlers of Operations
Center. This includes requests to the web UI and to the metrics endpoint. The
metrics do not cover requests that the HTTP server rejects before a handler
runs, for example a malformed request.

A request has the route `unmatched` in these cases:

* The path is unknown.
* The route does not support the method of the request.

A redirect, for example to the clean form of the path, has the route of its
target. If the target matches no route, the redirect has the route `unmatched`.

### Server errors and aborted responses

A server error is a response with a status code of 500 or higher. The
following rules apply:

* If a handler aborts before it starts the response, the metrics record the
  code 500 and a server error. The client receives no response.
* If a response aborts after it starts, it keeps its status code. The abort
  counts as an aborted response, not as a server error.
* A handler aborts the response if it cannot write it, for example because the
  client closed the connection. A handler also aborts the response if it cannot
  read the data, for example from Hypervisor OS or from a file. So an aborted
  response does not always mean that the client closed the connection.
* Some handlers ignore a failed read or write, for example the download of an
  image. Then the request keeps its status code. It does not count as an
  aborted response.
* A crash of a handler, for example because of a bug, always counts as a server
  error. This also applies after the response started.

If the client cancels a request, the code depends on the handler:

* The proxy to Hypervisor OS records the code 499 if the client cancels the
  request before Hypervisor OS answers.
* Other handlers record the code 499 if the canceled request causes the server
  error. If an error does not keep its cause, it still counts as a server
  error.

A handler can hijack the connection to switch the protocol. A hijacked
connection has the code 101. The duration ends with the hijack. It does not
include the time of the session after the switch.

The histogram uses the buckets 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5 and 10 seconds.

## Metrics of the `daemon.task` component

Operations Center runs background tasks at a fixed interval, for example the
refresh of the updates or the polling of the servers. These metrics record the
scheduled runs of the background tasks. Each background task has its own
component `daemon.task.<name>`. See
[metrics components](settings.md#metrics-components) for the complete list.
The component is enabled by default. To disable the metrics of all background
tasks, remove `daemon.task` from `metrics_components`.

| Metric                                                  | Type      | Labels              | Description                          |
| :---                                                    | :---      | :---                | :---                                 |
| `operations_center_task_errors_total`                   | counter   | `task`, `retryable` | Number of failed runs                |
| `operations_center_task_duration_seconds`               | histogram | `task`              | Duration of the runs in seconds      |
| `operations_center_task_last_success_timestamp_seconds` | gauge     | `task`              | Unix time of the last successful run |
| `operations_center_task_interval_seconds`               | gauge     | `task`              | Interval of the task in seconds      |

The labels have the following values:

| Label       | Value                                                                                        |
| :---        | :---                                                                                         |
| `task`      | Name of the background task without the `daemon.task.` prefix, for example `refresh_updates` |
| `retryable` | `true` if the error is temporary and a later run can succeed, otherwise `false`              |

A run fails if the task returns an error. Use `retryable="false"` for alerts.
A high rate of `retryable="true"` shows operations that often fail on the first
attempt.

Operations Center does not record a run that ends because Operations Center
stops. It also does not record a run that ends because the member loses the
cluster leadership.

There is no counter for the number of runs, because the interval of the task
defines the rate. `operations_center_task_duration_seconds_count` counts the
recorded runs. Use it as the base for an error ratio.

The histogram uses the buckets 0.1, 0.5, 1, 5, 10, 60, 300 and 600 seconds.
Some tasks run for several minutes. The default Prometheus buckets end at 10
seconds, so these buckets go further. A run longer than 600 seconds counts only
in the `+Inf` bucket.

On Hypervisor OS, the first recorded `refresh_updates` run includes a startup
delay of 30 seconds. The first recorded `refresh_image_sources` run includes a
startup delay of 10 minutes.

### Background tasks in a cluster

In an Operations Center cluster, only the leader runs the background tasks. The
errors and the duration of a member keep their values after the member loses
the leadership.

The gauges `operations_center_task_last_success_timestamp_seconds` and
`operations_center_task_interval_seconds` exist only on the member that runs the
task. When a member starts a task, it sets the last success to the current
time. So an alert on the age of the last success also detects a task that
never succeeds.

## Metrics of the `state` component

These gauges count the entities that Operations Center manages, for example the
Hypervisor OS servers by their status. Operations Center reads the current
numbers from its database on every request.

The component `state` is enabled by default. It has the child components
`state.provisioning`, `state.inventory`, `state.image`, `state.warning` and
`state.system`. To expose only some of them, replace `state` in
`metrics_components` with the names of the child components.

An upgrade does not change the configured list of components. If you upgrade
from v0.12.0 or earlier and the `state` metrics are missing, add `state` to
`metrics_components`. See [Metrics components](settings.md#metrics-components).

### Metrics of the `state.provisioning` component

| Metric                                     | Labels              | Description                                                 |
| :---                                       | :---                | :---                                                        |
| `operations_center_servers`                | `type`, `status`    | Number of servers                                           |
| `operations_center_servers_needing_reboot` |                     | Number of servers that need a reboot                        |
| `operations_center_clusters`               | `status`            | Number of Incus clusters                                    |
| `operations_center_cluster_operations`     | `operation`         | Number of Incus clusters with a running or failed operation |
| `operations_center_tokens`                 | `status`            | Number of provisioning tokens                               |
| `operations_center_updates`                | `status`            | Number of updates                                           |
| `operations_center_channel_updates`        | `channel`, `status` | Number of updates assigned to the channel                   |
| `operations_center_channels`               |                     | Number of channels                                          |
| `operations_center_token_seeds`            |                     | Number of token seeds                                       |
| `operations_center_cluster_templates`      |                     | Number of cluster templates                                 |
| `operations_center_cluster_artifacts`      |                     | Number of cluster artifacts                                 |

The labels have the following values:

| Metric                                                           | Label       | Values                                                                                              |
| :---                                                             | :---        | :---                                                                                                |
| `operations_center_servers`                                      | `type`      | `unknown`, `incus`, `incus-lts-7.0`, `migration-manager`, `operations-center`                       |
| `operations_center_servers`                                      | `status`    | `unknown`, `unregistered`, `deploying`, `pending`, `ready`, `offline`                               |
| `operations_center_clusters`                                     | `status`    | `unknown`, `pending`, `ready`                                                                       |
| `operations_center_cluster_operations`                           | `operation` | `applying updates`, `applying updates with reboot`, `restarting servers`, `rolling reboot`, `error` |
| `operations_center_updates`, `operations_center_channel_updates` | `status`    | `unknown`, `pending`, `ready`                                                                       |

The label `operation` is the cluster wide operation in progress. The value
`error` means that the operation failed permanently.

The label `status` of a token has the following values:

| Value     | Description                                              |
| :---      | :---                                                     |
| `valid`   | The token can still be used                              |
| `used_up` | The token has no remaining uses, but it is not expired   |
| `expired` | The token is expired. It can also have no remaining uses |

A token that is used up and expired counts only as `expired`.

An update can be in several channels or in no channel.
`operations_center_channel_updates` counts an update once for each of its
channels. So its sum can differ from the sum of `operations_center_updates`,
which counts each update once.

### Metrics of the `state.inventory` component

| Metric                                  | Labels            | Description                              |
| :---                                    | :---              | :---                                     |
| `operations_center_inventory_resources` | `cluster`, `type` | Number of inventory objects of a cluster |

The label `type` is the kind of the inventory object, for example `instance` or
`network_acl`.

### Metrics of the `state.image` component

| Metric                            | Labels   | Description                   |
| :---                              | :---     | :---                          |
| `operations_center_images`        | `source` | Number of stored Incus images |
| `operations_center_image_sources` |          | Number of image sources       |

The label `source` is the name of the image source. It is empty for images
without an image source. The metric counts the images that Operations Center
stores, not all images that the source offers. An image with several versions
counts once.

### Metrics of the `state.warning` component

| Metric                       | Labels           | Description        |
| :---                         | :---             | :---               |
| `operations_center_warnings` | `type`, `status` | Number of warnings |

The label `type` is the type of the warning, for example `Server unreachable`.
The label `status` is `new` or `acknowledged`.

A warning that occurs several times counts once.

### Metrics of the `state.system` component

These metrics exist only in an Operations Center cluster.

| Metric                               | Labels   | Description                                                                                     |
| :---                                 | :---     | :---                                                                                            |
| `operations_center_members`          | `status` | Number of members. The status is `online` or `offline`                                          |
| `operations_center_member_file_sets` | `member` | Number of file sets that only this member stores. They are lost if the member fails permanently |
| `operations_center_join_tokens`      |          | Number of join tokens that have not expired                                                     |

A file set holds the files of an update, an image or a cluster artifact. The
metric counts only updates with the status `ready`.

### Values without entities

Some labels have a fixed set of values. The following metrics always expose all
values, also if the number is 0:

* `operations_center_servers`
* `operations_center_clusters`
* `operations_center_cluster_operations`
* `operations_center_tokens`
* `operations_center_members`

`operations_center_member_file_sets` exposes one series for each member, also
if the number is 0.

All other metrics with labels expose only combinations with at least one
entity. A series disappears when its last entity is removed.

### State in a cluster

The members of an Operations Center cluster share the same data. Only the
leader exposes the `state` metrics. Otherwise a sum over all members would
count every entity several times. Collect the metrics from every member
directly, not through the load balancer. Then the series continue on another
member after a leadership change.

### Errors

If Operations Center cannot read the numbers within 5 seconds, it exposes no
metrics of this child component. It still exposes all other metrics. It logs
the error and increases
`promhttp_metric_handler_errors_total{cause="gathering"}`. This counter belongs
to the `runtime` component. Create an alert on it to detect missing numbers.

The counter does not increase if the Operations Center cluster has no leader,
for example because most of the members are offline. Then no member exposes the
`state` metrics. To detect this, create an alert that fires if a metric without
labels is missing on all members, for example:

```text
absent(operations_center_channels)
```

The request can take longer than 5 seconds while Operations Center locks the
database, for example when a member joins the Operations Center cluster. This
also delays all other metrics.

## Metrics of the other components

The services, repositories and adapters share the following metrics. The
`component` label tells them apart.

| Metric                                              | Type      | Labels                             | Description                                   |
| :---                                                | :---      | :---                               | :---                                          |
| `operations_center_component_calls_total`           | counter   | `component`, `method`              | Number of method calls                        |
| `operations_center_component_call_errors_total`     | counter   | `component`, `method`, `retryable` | Number of method calls that returned an error |
| `operations_center_component_call_duration_seconds` | histogram | `component`, `method`              | Duration of the method calls in seconds       |

The labels have the following values:

| Label       | Value                                                                      |
| :---        | :---                                                                       |
| `component` | Name of the component, for example `provisioning.server_service`           |
| `method`    | Name of the method, for example `GetAll`                                   |
| `retryable` | `true` if the error is temporary and the call can be retried, else `false` |

If you disable a component, Operations Center removes its series. The histogram
uses the same buckets as the `api` component.

One request can count for several components, because they call each other. For
example, a request for a server counts as a call of
`provisioning.server_service` and of `provisioning.server_repo`. The duration of
the service includes the duration of the repository.

The duration of a method that returns a stream, for example the content of a
file, ends when the method returns. It does not include the time to read the
stream.

A canceled call counts as an error, for example if a client closes the
connection. The value of `retryable` is `true` for requests to servers and
clusters and `false` for calls of a repository.

### Number of series

These components can expose many series. The number depends on the number of
methods that Operations Center calls. Operations Center adds the series of a
method on the first call.

Each called method adds the following series:

* One series for the number of calls.
* 14 series for the duration. These are 12 buckets, the sum and the count.
* Up to two series for the errors, one for each value of `retryable`.

The OpenMetrics format adds a `_created` series for each counter and each
histogram. A called method then has 17 series without errors, not 15.

So a component with 20 called methods exposes at least 300 series, or 340 in the
OpenMetrics format. Errors add more. Each member of an Operations Center cluster
exposes its own series.

Enable only the components that you need. For example, enable
`provisioning.server_client_port` instead of `provisioning` to observe the
requests of the server service to the servers. A disabled component exposes no
series.

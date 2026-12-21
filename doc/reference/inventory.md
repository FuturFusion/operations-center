# Inventory

The inventory lists the Incus objects of all clusters that Operations Center
manages. Use it to find an object and the cluster that has it. You can also use
it to create reports across all clusters.

The inventory is read only. To change an object, connect to its cluster.

## Inventory objects

The inventory has these kinds of Incus objects. The CLI command is
`operations-center inventory <command>`. A `-` means that `inventory query`
does not support the kind.

| Object                | CLI command             | Kind in `inventory query` |
| ---                   | ---                     | ---                       |
| Image                 | `image`                 | `image`                   |
| Instance              | `instance`              | `instance`                |
| Network               | `network`               | `network`                 |
| Network ACL           | `network-acl`           | `network_acl`             |
| Network address set   | `network-address-set`   | -                         |
| Network forward       | `network-forward`       | `network_forward`         |
| Network integration   | `network-integration`   | `network_integration`     |
| Network load balancer | `network-load-balancer` | `network_load_balancer`   |
| Network peer          | `network-peer`          | `network_peer`            |
| Network zone          | `network-zone`          | `network_zone`            |
| Profile               | `profile`               | `profile`                 |
| Project               | `project`               | `project`                 |
| Storage bucket        | `storage-bucket`        | `storage_bucket`          |
| Storage pool          | `storage-pool`          | `storage_pool`            |
| Storage volume        | `storage-volume`        | `storage_volume`          |

Hypervisor OS servers and clusters are not inventory objects. Operations Center
manages them in the [server](server.md) and the [cluster](cluster.md) commands.

For each object, the inventory stores the fields that identify it, for example
`name`, `cluster`, `server`, `project` and the parent object. It also stores
the current state of the object from Incus in the field `object`.

## Inventory updates

Operations Center updates the inventory in two ways:

* It processes the lifecycle events of the clusters right away.
* It scans all clusters every 6 hours. The scan corrects differences that the
  events missed.

To scan a cluster now, run:

```shell
operations-center provisioning cluster resync <name>
```

To scan a single object, use the `resync` command of its kind, for example
`operations-center inventory network resync <uuid>`.

## Secrets

Operations Center does not store the secrets of these inventory objects. It
stores `[REDACTED]` instead of a secret value:

* Network: configuration values with a secret, for example the passwords of
  the Border Gateway Protocol (BGP) peers.
* Network integration: configuration values with a secret, for example the
  client key of Open Virtual Network (OVN).
* Network zone: configuration values with a secret, for example the
  Transaction Signature (TSIG) keys of the peers.
* Storage bucket: configuration values with a secret and the secret keys of
  the bucket keys.
* Storage pool: configuration values with a secret, for example the API key of
  a TrueNAS storage pool.

Operations Center stores the configuration of instances and profiles
unchanged. A caller that cannot see [secret values](settings.md#secret-values)
gets `[REDACTED]` instead of the configuration values with a secret. This
applies to the configuration and the devices of instances, their snapshots and
profiles. These values include `cloud-init.user-data`,
`cloud-init.vendor-data`, the `environment.*` variables and the
`systemd.credential.*` credentials.

A configuration value contains a secret if its key names a password, a token
or a key, for example `bgp.peers.a.password`. A configuration value also
contains a secret if it contains a private key.

Earlier versions of Operations Center stored these secrets in the inventory.
The inventory keeps them until the next scan of the cluster. A backup of the
database from such a version also contains them.

## List inventory objects

Each kind has the commands `list`, `show` and `resync`. For example:

```shell
operations-center inventory network list --cluster <cluster> --project <project>
```

The `list` command takes these flags:

* `--cluster`: only objects of this cluster.
* `--project`: only objects of this project.
* `--server`: only objects on this server. Only the kinds that belong to a
  server have this flag.
* `--filter`: a [filter expression](filters.md#inventory-filters).
* `--columns`, `-c`: the columns of the output as Go templates, separated by
  commas.
* `--format`, `-f`: the output format, for example `table`, `json` or `yaml`.

## Search across kinds

`operations-center inventory query` searches all kinds at once. It groups the
results by cluster:

```shell
operations-center inventory query --cluster <cluster> --kind instance --kind network
```

The command takes these flags:

* `--kind`: only objects of this kind. See the table in
  [inventory objects](#inventory-objects).
* `--cluster`, `--server`, `--project`, `--parent`: only objects with this
  cluster, server, project or parent object.
* `--server-include-empty`, `--project-include-empty`,
  `--parent-include-empty`: also include objects without a server, project or
  parent object.
* `--filter`: a [filter expression](filters.md#inventory-query-filters).
* `--template`: the output format as a Go template. The value is a file path
  or the name of a built-in template with the prefix `:`. The built-in
  templates are `:resource_tree` (default) and `:cluster_names`.
* `--no-filter`: run the query without a filter.

You can repeat each of the flags `--kind`, `--cluster`, `--server`,
`--project` and `--parent`. A query without a filter can cause a high load and
a large response. For this reason, the command requires at least one filter
or `--no-filter`.

# Cluster

A cluster is a group of Hypervisor OS servers that run Incus together. This
group is also called an Incus cluster. Operations Center creates clusters from
registered [servers](server.md). It then keeps track of the
[inventory](inventory.md) of each cluster and updates its servers.

## Create a cluster

Operations Center creates a cluster in one of two ways:

* [From configuration files](#create-a-cluster-from-configuration-files): you
  provide the [service configuration](#service-configuration) and the
  [application configuration](#application-configuration).
* [From a cluster template](#create-a-cluster-from-a-template): you provide a
  [cluster template](cluster-template.md) and the values of its variables.

### Prerequisites

Each server for the new cluster must meet these conditions:

* The server has the status `ready`.
* The server is not a member of another cluster.
* The server has the server type of the cluster and runs the `incus` or the
  `incus-lts-7.0` application. All servers run the same application in the
  same version.
* The server follows the same [update channel](channel.md) as the cluster.
* The server has no pending update, needs no reboot and is not in maintenance.

All servers must also have the same configuration:

* The same operating system version, and the same applications in the same
  versions. The applications `debug` and `gpu-support` are not compared.
* The same names and virtual LAN (VLAN) tags of the network interfaces and
  bonds.
* The same names and types of the storage pools, and the same storage scrub
  schedule. The devices of a storage pool can differ.

### Create a cluster from configuration files

```shell
operations-center provisioning cluster add <name> <connection-url> --server-names <server> --services-config <file> --application-seed-config <file>
```

The command takes these arguments and flags:

* `<name>`: the name of the cluster.
* `<connection-url>`: the URL that clients use to reach the cluster, for
  example the address of a load balancer. Operations Center shows this URL to
  users. It does not use it to connect to the cluster.
* `--server-names`, `-s`: a server for the cluster. Repeat the flag for each
  server.
* `--services-config`, `-c`: the [service configuration](#service-configuration)
  file.
* `--application-seed-config`, `-a`: the
  [application configuration](#application-configuration) file.
* `--server-type`, `-t`: the server type of the cluster. The default is
  `incus`.
* `--channel`: the [update channel](channel.md) of the cluster. The default is
  the `server_default_channel` [update setting](settings.md#update-settings).
* `--description`: a free text description.
* `--properties`: a YAML file with key value pairs, for example `env: lab`.

While Operations Center creates the cluster, the cluster has the status
`pending`. After the creation, the status is `ready`.

### Create a cluster from a template

```shell
operations-center provisioning cluster add <name> <connection-url> --server-names <server> --cluster-template <template> --cluster-template-variables <file>
```

`--cluster-template` names the [cluster template](cluster-template.md). It
replaces the flags `--services-config` and `--application-seed-config`.
`--cluster-template-variables` is required with `--cluster-template`. It names
a YAML file with the values of the variables:

```yaml
---
SOME_VARIABLE: "the value"
A_BOOLEAN_VARIABLE: true
A_NUMERIC_VARIABLE: 42
```

Operations Center converts the values `true`, `false` and numbers to text
before it puts them into the template.

## Service configuration

Hypervisor OS system services are optional features for the whole server.
They usually connect the server to an external system, for example storage or
networking. The
[Hypervisor OS services documentation](https://docs.futurfusion.io/hypervisor-os/main/reference/services/)
lists all services.

Operations Center applies the service configuration on each server during the
clustering. The service configuration is one file (YAML or JSON) for all
services. Each
[service name](https://docs.futurfusion.io/hypervisor-os/main/reference/api/#/services/services_get)
is a top-level key with the configuration of the service below it.

Example with the Logical Volume Manager (LVM) and the NVMe service:

```yaml
---
lvm:
  enabled: true
  # Operations Center determines the system ID during clustering.
  # system_id: 0
nvme:
  enabled: true
  targets:
    - transport: tcp
      address: 192.168.1.100
      port: 8009
```

### Server dependent addresses

The `tunnel_address` of the `ovn` service and the `listen_address` of the
`linstor` service are different for each server.

If such an address is a concrete IP address, it must belong to one of the
servers of the cluster. For the other servers, Operations Center takes the
address from the network interface with the same role and the same IP family.
The port of the `listen_address` stays the same.

Operations Center applies empty and wildcard addresses, for example
`[::]:3366`, as they are on each server. If the `tunnel_address` is empty,
Hypervisor OS uses the address of the network interface with the `cluster`
role on each server. This is the recommended setting.

## Application configuration

The application configuration that you provide during clustering uses the
same format as the preseed configuration that Incus uses for
[non-interactive configuration](https://linuxcontainers.org/incus/docs/main/howto/initialize/#initialize-preseed).
The [InitLocalPreseed](https://github.com/lxc/incus/blob/main/shared/api/init.go)
definition lists all details.

Operations Center uses OpenTofu to apply the application configuration. It uses
the names of the resources as OpenTofu resource labels. For this reason, it
accepts fewer names than Incus:

* Names must not be empty. They can contain only letters, digits, underscores
  and dashes.
* Names of projects, storage pools, cluster groups and certificates must start
  with a letter or an underscore.
* Names of networks, storage volumes and profiles must also start with a letter
  or an underscore. If the resource sets a `project`, the name can also start
  with a digit.
* The servers of a cluster group can have any server name that is not empty.
  Operations Center replaces special characters in a server name with
  underscores. The resource label of a server is `<group>_<server>`. These
  labels must be unique across all cluster groups. For example, the server
  `b.c` in the cluster group `a` and the server `c` in the cluster group `a_b`
  are not allowed together. Also, two servers of the same cluster group must
  differ in more than special characters. For example, `server1.example` and
  `server1_example` are not allowed together.
* Every profile device must have a `type`.

Operations Center rejects an application configuration that breaks one of these
rules.

Example:

```yaml
---
config:
  user.ui.title: "My wonderful cluster"
certificates:
  - type: client
    name: my-client-cert
    description: "Client certificate for accessing the cluster"
    certificate: |
      -----BEGIN CERTIFICATE-----
      ...
      -----END CERTIFICATE-----
```

If `certificates` is empty, Operations Center adds the certificates from the
`trusted_tls_client_certificates` [security setting](settings.md#security-settings)
to the cluster. In this way, every client that Operations Center trusts can
also access the cluster. If you provide at least one certificate, Operations
Center does not add these certificates.

Operations Center does not add a certificate a second time if the cluster
already trusts it, for example from the seed file of the servers. Instead, it
imports such a certificate into the state of the generated OpenTofu
configuration. Operations Center then manages it like the other certificates.

## Add servers to a cluster

Add servers to an existing cluster:

```shell
operations-center provisioning cluster add-servers <name> --server-names <server>
```

The added servers must meet the [prerequisites](#prerequisites). Their
service configuration must be consistent with the existing servers of the
cluster.
The storage pools of all servers must have the same names and types. The
devices of a storage pool can differ between servers. With `--skip-post-join`,
Operations Center does not apply the post join configuration to the added
servers.

### Copy the service configuration

By default, Operations Center copies the service configuration from an existing
server of the cluster to the added servers. This applies to the CLI and to the
web UI. To skip the copy, set the `--copy-services-config` flag to `false`:

```shell
operations-center provisioning cluster add-servers my-cluster --server-names new-server --copy-services-config=false
```

Without the copy, you must configure the services on the added servers
manually. The configuration must be consistent with the existing servers of
the cluster. The LVM service is an exception: if the existing servers use LVM
and an added server does not, Operations Center enables LVM on the added
server. It uses the LVM settings of an existing server of the cluster.

Operations Center copies the configuration of the `lvm`, `iscsi`, `multipath`,
`nvme` and `ovn` services. It copies the `ceph` and `linstor` services only if
the existing server and the added server both run the `incus-ceph` or
the `incus-linstor` application. It never copies the LVM
`system_id`. If the copy enables the LVM service on an added server, Operations
Center determines a new `system_id` for that server. Otherwise, the added
server keeps its `system_id`.

Operations Center checks that the LVM settings `io_timeout`,
`watchdog_timeout` and `skip_discards` are the same on all servers of the
cluster. The timeouts are in seconds. A timeout of `0` is the default timeout
of `sanlock`: 10 seconds for `io_timeout` and 60 seconds for
`watchdog_timeout`. To align `skip_discards` on the existing servers, use the
bulk update `update_lvm_config`. Change `io_timeout` and `watchdog_timeout` on
each server.

The `listen_address` of the `linstor` service and the `tunnel_address` of the
`ovn` service are [server dependent](#server-dependent-addresses) if they are
set to a concrete IP address. For these addresses, Operations Center uses an
address of the added server. It takes the address from the network interface
with the same role and the same IP family as on the source server.
Operations Center copies empty and wildcard addresses, for example
`[::]:3366`, as they are. If the `tunnel_address` is empty, Hypervisor OS uses
the address of the network interface with the `cluster` role of the added
server.

Operations Center copies the configuration before the servers join the
cluster. If a step before the join fails, Operations Center tries to restore
the previous service configuration of the added servers. It logs failures of
the restore.

## Remove servers from a cluster

Remove servers from a cluster:

```shell
operations-center provisioning cluster remove-servers <name> --server-names <server>
```

For a regular removal, the server must be evacuated and reachable. The server
must not have local instances or custom storage volumes. Operations Center
removes the storage volumes it has created on the server, performs a factory
reset on it and then removes it from the cluster. The factory reset also
removes the server record from Operations Center.

### Remove a lost server

A lost server does not come back online. Operations Center cannot evacuate it
or factory reset it, so the regular removal does not work. Remove such a server
with the `--force` flag:

```shell
operations-center provisioning cluster remove-servers <name> --server-names <server> --force
```

With `--force`, Operations Center:

* does not require the server to be evacuated.
* reports the local instances, custom storage volumes and images that exist
  only on the server. These are lost. Operations Center does not refuse the
  removal because of them.
* tries to clean up the storage volumes that it created on the server. It
  continues if the server does not respond.
* does not perform a factory reset on the server.
* removes the server from the cluster, like `incus cluster remove --force`.
  It also accepts a server that is already removed from the Incus cluster.

Operations Center **keeps** the server record, but the server is no longer part
of the cluster. The record keeps the data of the server, for example the
baseboard management controller (BMC) configuration, the description and the
properties. This data is then available for the replacement server. When you no
longer need the data, remove the record:

```shell
operations-center provisioning server remove <server>
```

At least one reachable server must remain in the cluster. For this reason, you
cannot remove the last server of a cluster this way. To remove a cluster that
is gone entirely, use
`operations-center provisioning cluster remove <name> --force`. See
[remove a cluster](#remove-a-cluster).

## Manage clusters

| Command                                           | Description                                                                                                             |
| :---                                              | :---                                                                                                                    |
| `list`                                            | List the clusters. `--filter` selects clusters, see [filters](filters.md)                                               |
| `show <name>`                                     | Show a cluster, with its certificate and its update status                                                              |
| `edit <name>`                                     | Change the connection URL, the channel, the description, the properties and the [configuration](#cluster-configuration) |
| `rename <name> <new-name>`                        | Rename the cluster                                                                                                      |
| `resync <name>`                                   | Update the [inventory](inventory.md) of the cluster now                                                                 |
| `update <name>`                                   | Update the servers, see [update a cluster](update.md#update-a-cluster)                                                  |
| `reboot <name>`                                   | Reboot the servers one after the other, see [reboot a cluster](#reboot-a-cluster)                                       |
| `cancel-operation <name>`                         | Cancel a running update or reboot                                                                                       |
| `update-certificate <name> <cert.crt> <cert.key>` | Replace the cluster certificate, see [cluster certificate](#cluster-certificate)                                        |
| `artifact <subcommand>`                           | Read the [cluster artifacts](#cluster-artifacts)                                                                        |

All commands start with `operations-center provisioning cluster`.

The `connection_url` of a cluster is the URL that users use to reach the
cluster. Operations Center itself connects to the servers of the cluster.

## Cluster status

| Status    | Meaning                                              |
| ---       | ---                                                  |
| `unknown` | Operations Center does not know the status.          |
| `pending` | Operations Center is creating the cluster.           |
| `ready`   | The cluster exists and Operations Center manages it. |

## Cluster configuration

The `config` field of a cluster controls how Operations Center restarts the
servers of the cluster one after the other, for example during an update. Edit
it with `operations-center provisioning cluster edit <name>`.

```yaml
config:
  rolling_restart:
    post_restore_delay: 15m
    restore_mode: ""
```

* `post_restore_delay`: the time to wait after the restore of a server, before
  Operations Center evacuates the next server. This gives the cluster time to
  move the instances back. The value is a duration, for example `15m`. If it
  is empty, Operations Center waits 1 minute.
* `restore_mode`: `""` (default) moves the evacuated instances back to the
  restored server. `skip` leaves the instances where they are.

## Update channel of a cluster

All servers of a cluster follow the [update channel](channel.md) of the
cluster. If you change the channel of a cluster, Operations Center changes the
channel of all its servers too.

## Update status

The `update_status` field of a cluster lists the servers that need an update,
need a reboot or are in maintenance. While a cluster-wide operation runs,
`update_status.in_progress_status.in_progress` has one of these values:

| Value                          | Meaning                                                                        |
| ---                            | ---                                                                            |
| `""`                           | No operation runs.                                                             |
| `applying updates`             | Operations Center applies updates to the servers.                              |
| `applying updates with reboot` | Operations Center applies updates and reboots the servers one after the other. |
| `restarting servers`           | Operations Center restarts the servers one after the other.                    |
| `rolling reboot`               | Operations Center reboots the servers one after the other.                     |
| `error`                        | The operation failed. The field `error` describes the reason.                  |

`update_status.in_progress_status.status_description` shows the progress,
for example `[3/20] Evacuating server server01`.

An operation in the state `error` still counts as running. Cancel it with
`operations-center provisioning cluster cancel-operation <name>` before you
start a new update or reboot. While an operation runs, you cannot evacuate or
restore a single server of the cluster.

## Reboot a cluster

To reboot all servers of a cluster one after the other, run:

```shell
operations-center provisioning cluster reboot <name>
```

The reboot also runs if no update is pending. All servers must be `ready`, and
no other operation may run. For each server, Operations Center runs these
steps:

1. It evacuates the server.
1. It reboots the server.
1. It waits until the rebooted server sees all other servers of the cluster
   online or evacuated, and all servers in service can reach the rebooted server.
1. It restores the server.
1. It waits for the `post_restore_delay` of the
   [cluster configuration](#cluster-configuration).

Operations Center tries the evacuation and the restore up to 3 times each. Each
try can take up to 1 hour. If the server does not come back from the reboot
within 15 minutes, or if all tries fail, the operation fails with the state
`error`.

While the servers do not see each other after the reboot, Operations Center
reports a warning and checks again later. If the servers still do not see each
other 15 minutes after the reboot, the operation fails with the state `error`.

A server can be `pending` or `offline` for a short time, for example if you
change its network or reboot it yourself. Operations Center then reports a
warning and waits for the server. If the server is not back after 15 minutes, the
operation fails with the state `error`.

Incus can put a server back in service, even if it fails to move some
instances back to it. In this case, the operation fails with the state `error`
right away. Check that all instances are back on the server. Then cancel the
operation and start it again.

Operations Center can lose track of a restore, for example if it restarts during
the restore. It then reports a warning and waits up to 1 hour after the start of
the restore for the result. After that, it reports another warning and
continues. Check that all instances are back on the server.

If the operation fails or you cancel it, a server can stay evacuated. The next
reboot, or the next update with reboot, continues with this server and restores
it. If the cluster needs no update and no reboot, an update does nothing. In this
case, restore the server yourself after you cancel the operation.

Operations Center does not restore a server that you evacuated yourself, if the
evacuation finished before Operations Center starts to evacuate the first server.
Do not evacuate a server after that. The operation can fail or restore the
server.

## Cluster certificate

Each Incus cluster has a Transport Layer Security (TLS) certificate. Operations
Center stores this certificate and trusts only this certificate for the
connections to the servers of the cluster. `show` displays the certificate and
its fingerprint.

To replace the certificate of an Incus cluster, run:

```shell
operations-center provisioning cluster update-certificate <name> <cert.crt> <cert.key>
```

Operations Center checks that the key matches the certificate. It then sets the
new certificate on the Incus cluster and stores it.

If the cluster gets a certificate from a trusted certificate authority (CA), for
example through the Automatic Certificate Management Environment (ACME)
protocol, Operations Center notices that the stored certificate no longer
matches. It then removes the stored certificate and checks the certificate of
the cluster against the trusted CAs. The host name in the `connection_url` must
then match the certificate.

## Cluster artifacts

A cluster artifact is a set of files that Operations Center creates for a
cluster. Operations Center creates the artifact `terraform-configuration` when
it creates a cluster. It contains the OpenTofu configuration that Operations
Center used to configure the cluster. Use it to manage the cluster with
OpenTofu or Terraform. Operations Center does not update the artifact after the
creation of the cluster.

```shell
operations-center provisioning cluster artifact list <cluster-name>
operations-center provisioning cluster artifact show <cluster-name> <artifact>
operations-center provisioning cluster artifact archive <cluster-name> <artifact> <target-file>
operations-center provisioning cluster artifact file <cluster-name> <artifact> <filename> <target-file>
```

`archive` downloads all files of the artifact as a ZIP file. `file` downloads
one file. Neither command overwrites an existing target file. See the
[cluster tutorial](../tutorials/deploy-incusos-cluster.md) for an example.

The files can contain sensitive data, for example certificates. Store them in
a safe place. One member of an
[Operations Center cluster](high-availability.md) stores the files of an
artifact. When you remove the cluster, Operations Center removes its
artifacts.

Listing and showing the cluster artifacts requires the `can_view`
entitlement on the OpenFGA object `server:operations-center`. The files can
contain secrets of the cluster configuration. For this reason, `archive` and
`file` require the `can_edit` entitlement. The `operator` and the `admin`
relations grant this entitlement. See
[relations and entitlements](authentication.md#relations-and-entitlements).

## Remove a cluster

There are three ways to remove a cluster. The REST API selects them with the
`mode` query parameter:

| Mode            | CLI command                                             | Effect                                                                                                              |
| ---             | ---                                                     | ---                                                                                                                 |
| `normal`        | `operations-center provisioning cluster remove`         | Removes the cluster from Operations Center. The cluster must have the status `pending` or `unknown` and no servers. |
| `force`         | `operations-center provisioning cluster remove --force` | Removes the cluster, its servers and its inventory from Operations Center. It does not change the cluster itself.   |
| `factory-reset` | `operations-center provisioning cluster factory-reset`  | Does the same as `force`. It also performs a factory reset on each server of the cluster.                           |

```{warning}
A factory reset deletes all data on the servers.
```

The `factory-reset` command takes an optional [token](token.md) and an
optional token seed:

```shell
operations-center provisioning cluster factory-reset <name> [<token-uuid> [<token-seed-name>]]
```

The servers use the token and the token seed to register again after the
factory reset.

## Bulk updates

A bulk update changes all servers of a cluster at once. Operations Center
supports these bulk updates:

* Add or remove VLAN tags on a network interface.
* Add or remove a storage target of the Internet Small Computer Systems
  Interface (iSCSI), NVMe or multipath service.
* Update the configuration of the LVM service.
* Add a non-primary application.
* Update the system settings for the kernel or the logging.

A bulk update request has an `action` and the `arguments` of the action:

```json
{
  "action": "add_network_interface_vlan_tags",
  "arguments": {
    "interface_name": "eth0",
    "vlan_tags": [100, 200]
  }
}
```

Run a bulk update:

```shell
operations-center provisioning cluster bulk-update <name> [<bulk-request.json>]
```

Without `<bulk-request.json>`, the command reads the request from the standard
input.

### Arguments of the bulk updates

`add_network_interface_vlan_tags`:

```json
{
  "interface_name": "eth0",
  "vlan_tags": [100, 200]
}
```

`remove_network_interface_vlan_tags`:

```json
{
  "interface_name": "eth0",
  "vlan_tags": [100, 200]
}
```

`update_system_logging`:

```json
{
  "config": {
    "syslog": {
      "address": "127.0.0.1",
      "log_format": "",
      "protocol": "tcp"
    }
  }
}
```

See [Update System Logging](https://docs.futurfusion.io/hypervisor-os/main/reference/api/#/system/system_put_logging)
for the full list of accepted parameters.

`update_system_kernel`:

```json
{
  "config": {
    "blacklist_modules": [
      "bad-module"
    ],
    "network": {
      "buffer_size": 33554432,
      "queuing_discipline": "fq",
      "tcp_congestion_algorithm": "bbr"
    },
    "pci": {
      "passthrough": [
        {
          "pci_address": "0000:04:00.0",
          "product_id": "1050",
          "vendor_id": "1af4"
        }
      ]
    }
  }
}
```

See [Update System Kernel](https://docs.futurfusion.io/hypervisor-os/main/reference/api/#/system/system_put_kernel)
for the full list of accepted parameters.

`add_application`:

```json
{
  "name": "debug"
}
```

See [Non-primary applications](https://docs.futurfusion.io/hypervisor-os/main/reference/applications/non-primary/)
for the list of supported applications.

`add_iscsi_storage_target`:

```json
{
  "target": "",
  "address": "",
  "port": 1234
}
```

`remove_iscsi_storage_target`:

```json
{
  "target": "",
  "address": "",
  "port": 1234
}
```

`add_multipath_storage_target`:

```json
{
  "wwn": ""
}
```

`remove_multipath_storage_target`:

```json
{
  "wwn": ""
}
```

`add_nvme_storage_target`:

```json
{
  "transport": "tcp",
  "address": "",
  "port": 1234
}
```

`remove_nvme_storage_target`:

```json
{
  "transport": "tcp",
  "address": "",
  "port": 1234
}
```

The NVMe targets also accept the optional fields `host_address` and `nqn`.

`update_lvm_config`:

```json
{
  "skip_discards": true
}
```

`skip_discards` is required. The bulk update changes only the LVM settings
that Hypervisor OS applies without a restart of the LVM service.

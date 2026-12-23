# Server

A server is a Hypervisor OS server that Operations Center manages. You install
the server from an installation image that contains a [token](token.md). After
the installation, the server uses the token to register itself with Operations
Center.

When servers form a [cluster](cluster.md), Operations Center keeps track of
their [inventory](inventory.md).

## Server types

The server type is the primary application of the server. Operations Center
reads it from the server.

| Type                | Primary application                                   |
| ---                 | ---                                                   |
| `incus`             | Incus                                                 |
| `incus-lts-7.0`     | Incus 7.0 LTS                                         |
| `migration-manager` | Migration Manager                                     |
| `operations-center` | Operations Center                                     |
| `unknown`           | Operations Center could not determine the server type |

## Server status
## Server list

The server list in the API has three levels of detail.
The `recursion` query parameter selects the level:

* `recursion=0` or no value: the URLs of the servers.
* `recursion=1`: the servers without the fields `hardware_data`, `os_data`,
  `bmc_data` and `deployment`.
  The `deployment_state` field shows the state of the deployment.
* `recursion=2`: the servers with all data.

The hardware data and the OS data can be large.
Request them only if you need them.
`GET /1.0/provisioning/servers/{name}` always returns all data of one server.

The command `operations-center provisioning server list` shows the servers
without this data.
Use `operations-center provisioning server show <name>` to see all data of a
server.

## Automated Deployment

A server has a status and an optional status detail. The CLI shows both in the
*Status* column, for example `ready (updating)`.

| Status         | Status details                                                                                           | Meaning                                                                                                                                   |
| ---            | ---                                                                                                      | ---                                                                                                                                       |
| `unknown`      | none                                                                                                     | Operations Center does not know the status.                                                                                               |
| `unregistered` | none, `deployment failed`, `deployment canceled`                                                         | The server is pre-registered, but has not registered itself yet.                                                                          |
| `deploying`    | `preparing`, `configuring BIOS`, `attaching installation media`, `installing`, `finalizing`, `canceling` | An [automated deployment](#automated-deployment) runs.                                                                                    |
| `pending`      | `registering`, `re-configuring`                                                                          | The server has registered itself, or its network or storage configuration changes. Operations Center waits until the server is reachable. |
| `ready`        | none, `updating`, `updating application`, `evacuating`, `restoring`                                      | Operations Center can reach and manage the server.                                                                                        |
| `offline`      | `rebooting`, `shut down`, `unresponsive`                                                                 | Operations Center cannot reach the server.                                                                                                |

The status details of `offline` mean:

* `rebooting`: the server reboots after a request from Operations Center.
* `shut down`: the server is powered off after a request from Operations
  Center.
* `unresponsive`: the connectivity check failed.

The [server status](../development/server-status.md) page describes the status
transitions in detail.

## Server monitoring

A server informs Operations Center when something changes, for example its
network configuration or an applied update. The server then also updates its
`connection_url`.

Operations Center checks the connectivity of all `ready` servers every 5
minutes. This interval cannot be changed. Once per hour, during the first 5
minutes of the hour, the check also refreshes this data:

* the server type
* the hardware data
* the operating system data
* the version information
* the certificate

## Automated deployment

Operations Center can install a pre-registered server with a baseboard
management controller (BMC). The installation runs without a person at the
server. Pre-register the server with the access data of its BMC:

```shell
operations-center provisioning server pre-register <name> --bmc-api-type redfish-v1-generic \
  --bmc-endpoint <url> --bmc-username <user> --bmc-password <password>
```

See [BMC](#bmc) for the BMC settings. Start the deployment:

```shell
operations-center provisioning server deploy <name> <token-uuid> <token-seed-name>
```

The token must have uses left. The token seed must be public, because the BMC
downloads the installation media from Operations Center. For the same reason,
the `address` [network setting](settings.md#network-settings) must be set.

The token seed must set `install.force_reboot`, so the server reboots on its
own after the installation. Without it, Operations Center rejects the
deployment. With `--force`, Operations Center accepts such a token seed. It
then decides from the read progress of the installation media when the
installation is done.

Operations Center then runs these steps:

1. It configures the BIOS of the server from the matching BIOS profiles.
1. It enrolls the Secure Boot certificates of Hypervisor OS.
1. It attaches the installation media of the token seed and boots it.
1. It waits until the server has registered itself.

Follow the progress:

```shell
operations-center provisioning server deploy-status <name>
```

With `--wait`, the command reports each state of the deployment until the
deployment is done.

Stop a running deployment:

```shell
operations-center provisioning server deploy-cancel <name>
```

This ejects the installation media and powers the server off. With
`--skip-cleanup`, Operations Center stops the deployment and leaves the server
as it is.

The [server deployment tutorial](../tutorials/server-deployment.md) explains
all flags of `deploy`.

### BIOS profiles

A BIOS profile sets BIOS attributes for the servers that match it.
Operations Center applies all matching profiles in this order:

1. By `priority`, lowest first.
1. By `name`, for profiles with the same priority.

A profile that Operations Center applies later overrides the values of the
profiles before it. `operations-center provisioning server bios-profile <name>`
lists the matching profiles in the order of application.

To test BIOS profiles that are still in development, use
`--bios-profiles <file>`. You can repeat the flag. Operations Center then
resolves the BIOS configuration only from these files. It ignores its own BIOS
profiles for this deployment.

If such a profile keeps a certificate in a Secure Boot database, and Operations
Center does not know the certificate, provide it with
`--secure-boot-certificate <file>`:

* The file is a Privacy-Enhanced Mail (PEM) file with one certificate.
* The flag requires `--bios-profiles` and `--secure-boot-enrollment-media`.
* You can provide at most 16 certificates.

Operations Center rejects a deployment if it cannot enroll a certificate that
the provided profiles keep.

A BIOS profile can also change the timing of the deployment, for example the
timeouts, for hardware that needs more time.
`operations-center provisioning server bios-profile <name>` shows the settings
that differ from the defaults for a server.
`operations-center provisioning server deploy-status <name>` shows them for a
deployment.

See [BIOS profile format](#bios-profile-format) for the content of a profile.

Operations Center does not change a BIOS attribute or a key database that is
already correct. For this reason, a second deployment of the same server does
not power cycle the server or rewrite its Unified Extensible Firmware
Interface (UEFI) keys without a reason.

Some BMCs do not allow changes to the UEFI key databases through their Redfish
API. For such a server, add `--secure-boot-enrollment-media`. Operations Center
then clears the key databases and boots an enrollment media that enrolls the
certificates. If you enroll the Secure Boot certificates of Hypervisor OS
manually before you start the deployment, or if the server has no Secure Boot,
add `--skip-secure-boot-certificates`.

### Deployment status

While a deployment runs, the server has the status `deploying` with one of
these status details:

| Status         | Status detail                  | Meaning                                                                                            |
| ---            | ---                            | ---                                                                                                |
| `deploying`    | `preparing`                    | Operations Center collects the BMC data, checks the BIOS and powers the server off.                |
| `deploying`    | `configuring BIOS`             | Operations Center applies and checks the BIOS attributes and enrolls the Secure Boot certificates. |
| `deploying`    | `attaching installation media` | Operations Center ejects old media and attaches the installation media.                            |
| `deploying`    | `installing`                   | The server runs the first stage of the installation.                                               |
| `deploying`    | `finalizing`                   | Operations Center ejects the media and waits for the registration.                                 |
| `deploying`    | `canceling`                    | Operations Center ejects the media and powers the server off after a cancel.                       |
| `unregistered` | `deployment failed`            | The deployment failed. Operations Center did not clean up.                                         |
| `unregistered` | `deployment canceled`          | The deployment was canceled.                                                                       |

A successful deployment ends when the server registers itself. The server then
has the status `pending` and later `ready`.

Operations Center does not clean up after a failed deployment. The installation
media stays attached and the power state stays as it is. In this way, you can
inspect the server through the BMC console. A deployment canceled with
`--skip-cleanup` stays the same way.

The [server deployment](../development/server-deployment.md) page describes
the deployment in detail.

#### BIOS profile format

The BIOS profiles of Operations Center are part of the program. You cannot add
or change them at runtime. A profile file is a YAML list of profiles. A profile
has these fields:

| Field                 | Description                                                                    |
| :---                  | :---                                                                           |
| `name`                | Name of the profile. Required                                                  |
| `description`         | Description of the profile                                                     |
| `match`               | List of match rules. The profile applies if one of the rules matches. Required |
| `priority`            | Order of application. Lower values come first                                  |
| `attributes`          | BIOS attributes and their values                                               |
| `deferred_attributes` | BIOS attributes that the BIOS only accepts after the `attributes` are applied  |
| `secure_boot`         | Certificates and signatures to keep in the `db`, `dbx` and `kek` databases     |
| `deployment`          | Timing of the deployment, for example timeouts and retries                     |

A profile needs at least one of `attributes`, `deferred_attributes`,
`secure_boot` and `deployment`. A value of `null` removes an attribute that a
profile with a lower priority set.

A match rule can use these fields. A field that is not set matches every
server. All fields of a rule must match:

| Field                       | Value                                                    |
| :---                        | :---                                                     |
| `manufacturer`              | Regular expression for the manufacturer of the server    |
| `model`                     | Regular expression for the model of the server           |
| `processor_manufacturer`    | Regular expression for the manufacturer of the processor |
| `processor_architecture`    | Regular expression for the processor architecture        |
| `processor_instruction_set` | Regular expression for the instruction set               |
| `cpu_sockets`               | Number of CPU sockets                                    |
| `has_tpm`                   | `true` if the server has a Trusted Platform Module (TPM) |
| `bios_version`              | Version constraint, for example `>= 2.1.0`               |

The regular expressions must match the whole value. Case does not matter.
Operations Center compares the rules with the [BMC data](#bmc) of the server.

Operations Center has profiles for these servers:

| Profile         | Priority | Servers                 |
| :---            | :---     | :---                    |
| `dell`          | 1000     | Dell                    |
| `dell-with-tpm` | 1010     | Dell with a TPM         |
| `dell-r770`     | 1100     | Dell PowerEdge R770     |
| `lenovo`        | 2000     | Lenovo                  |
| `hp`            | 3000     | HPE                     |
| `hp-with-amd`   | 3000     | HPE with AMD processors |

If no profile matches a server, Operations Center rejects the deployment.

## BMC

Operations Center manages servers through their baseboard management
controller (BMC) with the Redfish API. The BMC settings are part of the server:

| Field                  | Description                                                         |
| :---                   | :---                                                                |
| `api_type`             | `redfish-v1-generic`, or empty for a server without BMC             |
| `endpoint`             | URL of the BMC. Required if `api_type` is set                       |
| `username`             | User name for the BMC                                               |
| `password`             | Password for the BMC                                                |
| `certificate`          | Certificate of the BMC in PEM format                                |
| `auto_pin_certificate` | Trust the certificate that the BMC presents on the first connection |

Set the BMC settings with `pre-register` or change them with
`operations-center provisioning server edit <name>` in `bmc_config`.
Operations Center tests the connection to the BMC when you save the settings.

Without `certificate`, a trusted certificate authority (CA) must sign the BMC
certificate. With `auto_pin_certificate`, Operations Center stores the
certificate of the first connection in `certificate`. Then it resets
`auto_pin_certificate` to `false`. Operations Center trusts a certificate
without a subject alternative name by its SHA-256 fingerprint.

### BMC data

Operations Center reads data from the BMC every hour, for example the
manufacturer, the model, the BIOS version, the power state and the Secure Boot
mode. To read the data now, run:

```shell
operations-center provisioning server bmc refresh <name>
```

To show the data, run:

```shell
operations-center provisioning server show <name> --bmc-data
```

If the BMC does not answer for a part of the data, the field `unavailable`
lists this part. Operations Center keeps the data of the last successful read
for this part.

### BMC commands

| Command                                                                     | Description                                                  |
| :---                                                                        | :---                                                         |
| `bmc server-power-on <name>`                                                | Power the server on                                          |
| `bmc server-power-off <name>`                                               | Shut the server down. With `--force`, power it off at once   |
| `bmc server-restart <name>`                                                 | Restart the server. With `--force`, reset it at once         |
| `bmc server-locate <name> on`                                               | Switch the location LED on. Use `off` to switch it off       |
| `bmc logs <name>`                                                           | List the log sources of the BMC                              |
| `bmc log-entries <name> <source>`                                           | Show the entries of a log source                             |
| `bmc bios-attributes list <name>`                                           | List the BIOS attributes                                     |
| `bmc bios-attributes show <name> <attribute>`                               | Show one BIOS attribute                                      |
| `bmc bios-attributes apply <name> [<attributes.yaml>]`                      | Apply BIOS attributes from a YAML file or the standard input |
| `bmc attach-media <name> <virtual-media-id> <token-uuid> <token-seed-name>` | Attach the installation image of a public token seed         |
| `bmc detach-media <name> <virtual-media-id>`                                | Detach a virtual media                                       |
| `bmc reset-secure-boot-keys <name>`                                         | Reset the Secure Boot keys to setup mode                     |
| `bmc apply-secure-boot-certificates <name>`                                 | Enroll the Secure Boot certificates of Hypervisor OS         |
| `bmc dump <name>`                                                           | Download the Redfish data of the BMC for a bug report        |
| `bmc refresh <name>`                                                        | Read the BMC data of the server again                        |

All commands start with `operations-center provisioning server`.

For `attach-media`, the token seed must be public, and the `address`
[network setting](settings.md#network-settings) must be set. The BMC downloads
the image from Operations Center.

`bmc dump` reads the BMC with the stored BMC credentials. It can read any
endpoint of the Redfish API. For this reason, it requires the `can_debug`
entitlement on the OpenFGA object `server:operations-center`. The `admin`
relation grants this entitlement. See
[relations and entitlements](authentication.md#relations-and-entitlements).

## Manage servers

| Command                       | Description                                                                         |
| :---                          | :---                                                                                |
| `show <name>`                 | Show a server. Flags such as `--resources` and `--os-data` add details              |
| `edit <name>`                 | Change the description, properties, channel, public connection URL and BMC settings |
| `rename <name> <new-name>`    | Rename the server                                                                   |
| `remove <name>`               | Remove the server from Operations Center                                            |
| `resync <name>`               | Check the connection and read the data of the server now                            |
| `changelog <name>`            | Show the changes of the available update                                            |
| `system evacuate <name>`      | Move the instances away and put the server in maintenance                           |
| `system restore <name>`       | Bring the server back from maintenance                                              |
| `system reboot <name>`        | Reboot the server                                                                   |
| `system poweroff <name>`      | Power the server off                                                                |
| `system update <name>`        | Update the server, see [update a server](update.md#update-a-server)                 |
| `system factory-reset <name>` | Reset the server to the state after installation                                    |
| `system network show <name>`  | Show the network configuration                                                      |
| `system network edit <name>`  | Change the network configuration                                                    |
| `system storage show <name>`  | Show the storage configuration                                                      |
| `system storage edit <name>`  | Change the storage configuration                                                    |

All commands start with `operations-center provisioning server`.

You cannot rename or remove a server that is part of a cluster or of an
[Operations Center cluster](high-availability.md). Remove it from the cluster
first. `remove` only removes the record in Operations Center. It does not
change the server.

`edit` ignores a change of the channel for a server in a cluster. Change the
channel of the cluster instead, see
[update channel of a cluster](cluster.md#update-channel-of-a-cluster).

`evacuate` and `restore` only work for servers of type `incus` and
`incus-lts-7.0` in a cluster.

`evacuate`, `restore`, `reboot` and `poweroff` refuse to run while a cluster
update is in progress. For a member of an Operations Center cluster, `reboot`
and `poweroff` also refuse to run while another member is not reachable. With
`--force`, Operations Center skips these checks.

`factory-reset` takes an optional provisioning token and token seed. Without
a token, Operations Center creates a token for one use, which expires after 1
hour. Without a token seed, the server keeps only its primary application. The
reset fails for a server of type `operations-center`. It also fails for a
server of type `incus` or `incus-lts-7.0` in a cluster. After the reset,
Operations Center removes the server record. The server registers again with
the token.

### Network and storage configuration

`system network edit` changes the network configuration of the server. This is
useful for servers with several network interfaces. See
[Hypervisor OS network configuration](https://docs.futurfusion.io/hypervisor-os/main/reference/system/network/#configuration-options)
for the details. You cannot change the network of a member of an Operations
Center cluster. While the server applies a change, it has the status `pending`
with the detail `re-configuring`.

### Hypervisor OS API of a server

`operations-center provisioning server os` gives access to the full Hypervisor
OS API of a server, for example the logging, the kernel, the applications and
the services. Write the server name with a colon:

```shell
operations-center provisioning server os system logging show <name>:
```

These commands require the `can_edit` entitlement, also for reading. See the
[Hypervisor OS documentation](https://docs.futurfusion.io/hypervisor-os/main/)
for the details.

## Update state

Operations Center shows for each server if updates are available, if a reboot
is required and if the server is in maintenance. From this information, it
computes the update state and a recommended action. The CLI shows them in the
columns *Update Status* and *Recommended Action* of
`operations-center provisioning server list`.

Operations Center checks the rules in this table from top to bottom. The first
rule that matches sets the update state. A `-` means that the value does not
matter for the rule.

| Status                                              | Status detail                        | Needs update | Needs reboot | Clustered Incus | Maintenance        | Update state                      | Recommended action |
| ---                                                 | ---                                  | ---          | ---          | ---             | ---                | ---                               | ---                |
| `unknown`, `unregistered`, `deploying` or `pending` | ---                                  | ---          | ---          | ---             | ---                | `undefined`                       | none               |
| `offline`                                           | `rebooting`                          | ---          | ---          | ---             | evacuated          | `in maintenance, rebooting`       | none               |
| `offline`                                           | `rebooting`                          | ---          | ---          | ---             | not evacuated      | `rebooting`                       | none               |
| ---                                                 | `updating` or `updating application` | ---          | ---          | ---             | ---                | `updating`                        | none               |
| `ready`                                             | none                                 | false        | false        | ---             | not in maintenance | `up to date`                      | none               |
| `offline`                                           | ---                                  | false        | false        | ---             | not in maintenance | `up to date`                      | none               |
| ---                                                 | ---                                  | true         | ---          | ---             | ---                | `update pending`                  | update             |
| ---                                                 | ---                                  | false        | ---          | ---             | evacuating         | `evacuating`                      | none               |
| ---                                                 | ---                                  | false        | ---          | ---             | restoring          | `restoring`                       | none               |
| ---                                                 | `restoring`                          | false        | ---          | ---             | not in maintenance | `post restore`                    | none               |
| ---                                                 | `restoring`                          | false        | ---          | ---             | evacuated          | `restoring`                       | none               |
| ---                                                 | ---                                  | false        | true         | false           | not in maintenance | `reboot pending`                  | reboot             |
| ---                                                 | ---                                  | false        | true         | true            | not in maintenance | `evacuation pending`              | evacuate           |
| ---                                                 | ---                                  | false        | true         | true            | evacuated          | `in maintenance, reboot pending`  | reboot             |
| ---                                                 | ---                                  | false        | false        | ---             | evacuated          | `in maintenance, restore pending` | restore            |

All other combinations have the update state `undefined`.

*Clustered Incus* is true if the server is part of a cluster and runs the
`incus` or the `incus-lts-7.0` application. Operations Center offers the
actions *evacuate* and *restore* only for such a server.

Operations Center recommends an action only for a server with the status
`ready`.

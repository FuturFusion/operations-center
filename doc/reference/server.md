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

A server has a status and an optional status detail. The CLI shows both in the
*Status* column, for example `ready (updating)`.

| Status         | Status details                                                                                               | Meaning                                                                                  |
| ---            | ---                                                                                                          | ---                                                                                      |
| `unknown`      | none                                                                                                         | Operations Center does not know the status.                                              |
| `unregistered` | none, `deployment failed`, `deployment canceled`                                                             | The server is pre-registered, but has not registered itself yet.                         |
| `deploying`    | `preparing`, `configuring BIOS`, `attaching installation media`, `installing`, `finalizing`, `canceling`     | An [automated deployment](#automated-deployment) runs.                                   |
| `pending`      | `registering`, `re-configuring`                                                                              | The server has registered itself, or its network or storage configuration changes. Operations Center waits until the server is reachable. |
| `ready`        | none, `updating`, `updating application`, `evacuating`, `restoring`                                          | Operations Center can reach and manage the server.                                       |
| `offline`      | `rebooting`, `shut down`, `unresponsive`                                                                     | Operations Center cannot reach the server.                                               |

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
operations-center provisioning server pre-register <name> --bmc-endpoint <url> --bmc-username <user> --bmc-password <password>
```

Start the deployment:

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

## Network configuration

Operations Center can change the network configuration of registered servers.
This is useful for servers with several network interfaces. See
[Hypervisor OS network configuration](https://docs.futurfusion.io/hypervisor-os/main/reference/system/network/#configuration-options)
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

| Status    | Status detail                       | Needs update | Needs reboot | Clustered Incus | Maintenance        | Update state                      | Recommended action |
| ---       | ---                                 | ---          | ---          | ---             | ---                | ---                               | ---                |
| `unknown`, `unregistered`, `deploying` or `pending` | - | -    | -            | -               | -                  | `undefined`                       | none               |
| `offline` | `rebooting`                         | -            | -            | -               | evacuated          | `in maintenance, rebooting`       | none               |
| `offline` | `rebooting`                         | -            | -            | -               | not evacuated      | `rebooting`                       | none               |
| -         | `updating` or `updating application` | -           | -            | -               | -                  | `updating`                        | none               |
| `ready`   | none                                | false        | false        | -               | not in maintenance | `up to date`                      | none               |
| `offline` | -                                   | false        | false        | -               | not in maintenance | `up to date`                      | none               |
| -         | -                                   | true         | -            | -               | -                  | `update pending`                  | update             |
| -         | -                                   | false        | -            | -               | evacuating         | `evacuating`                      | none               |
| -         | -                                   | false        | -            | -               | restoring          | `restoring`                       | none               |
| -         | `restoring`                         | false        | -            | -               | not in maintenance | `post restore`                    | none               |
| -         | `restoring`                         | false        | -            | -               | evacuated          | `restoring`                       | none               |
| -         | -                                   | false        | true         | false           | not in maintenance | `reboot pending`                  | reboot             |
| -         | -                                   | false        | true         | true            | not in maintenance | `evacuation pending`              | evacuate           |
| -         | -                                   | false        | true         | true            | evacuated          | `in maintenance, reboot pending`  | reboot             |
| -         | -                                   | false        | false        | -               | evacuated          | `in maintenance, restore pending` | restore            |

All other combinations have the update state `undefined`.

*Clustered Incus* is true if the server is part of a cluster and runs the
`incus` or the `incus-lts-7.0` application. Operations Center offers the
actions *evacuate* and *restore* only for such a server.

Operations Center recommends an action only for a server with the status
`ready`.

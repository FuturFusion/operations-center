# Update

Operations Center is the update hub for Hypervisor OS servers. The servers ask
Operations Center for new versions and download the updates from it. In this
way, you provide updates in only one place.

An update contains a version of the operating system and of the applications.
Operations Center stores the updates locally.

## Update source

Operations Center downloads updates from the URL in the `source`
[update setting](settings.md#update-settings). It checks the source every hour
for new updates. This interval cannot be changed. To check the source now,
run:

```shell
operations-center provisioning update refresh
```

With `--wait`, the command waits until the refresh is done.

Operations Center checks the signature of each update with the certificate in
the `signature_verification_root_ca` update setting.

Operations Center keeps the 3 newest updates for each
[update channel](channel.md) and component. It also keeps each update that a
server still uses. It removes older updates during the refresh.

### Download a specific version

A refresh downloads only the newest updates. To download an older version,
name the version:

```shell
operations-center provisioning update download 202610272234 --channel legacy
```

The update source keeps only a limited number of versions. If it no longer
provides the version, [export the update](#export-an-update) from another
Operations Center.

The update filter `filter_expression` does not apply to this download. The
file filter `file_filter_expression` still applies. For example, it selects
the architectures.

Operations Center assigns the update to each channel in `--channel`. Repeat
the flag for each channel. The channels must exist, see
[update channels](channel.md). Without `--channel`, Operations Center assigns
the update to the channel in the `updates_default_channel` update setting.

A refresh keeps only the newest updates of each channel and the updates that a
server uses. Assign an older version to a separate channel to keep it.

## Update status

| Status    | Meaning                                          |
| ---       | ---                                              |
| `unknown` | Operations Center does not know the status.      |
| `pending` | Operations Center is downloading the update.     |
| `ready`   | The update is downloaded and servers can use it. |

## Air-gapped environment

In an air-gapped environment, Operations Center has no access to the internet.
You then upload each update manually.

### Prepare an update archive

An update archive is a tar file with one update. Its content must match the
directory tree of `https://images.linuxcontainers.org/os/<version>/`:

* The root of the archive contains the file `update.sjson`.
* Below the root, there is a directory for each architecture with the update
  files.

You can leave out files that you do not need, for example the files of an
architecture that you do not use.

### Upload an update archive

```shell
operations-center provisioning update add <archive-file>
```

Operations Center checks the signature of `update.sjson` and the checksum of each
file. It adds ` (local)` to the origin of the update and assigns the
update to the channel in the `updates_default_channel` update setting. The
update filters do not apply to an uploaded update.

## Export an update

Export an update to copy it to another Operations Center. Use this if the
update source no longer provides the update. For example, deploy the same
version as in another environment.

Run `export` against the Operations Center that has the update. Run `add`
against the Operations Center that needs the update:

```shell
operations-center provisioning update export <uuid> update.tar
operations-center provisioning update add update.tar
```

The export creates an [update archive](#prepare-an-update-archive). It
contains the file `update.sjson` and the update files. Both Operations Center
instances need the same `signature_verification_root_ca`
[update setting](settings.md#update-settings), because `add` checks the
signature of `update.sjson`.

Operations Center stores `update.sjson` when it downloads an update from the
update source. Older Operations Center versions did not store this file. A
refresh downloads the missing file if the update source still provides the
update. Otherwise, the export fails.

## Manage updates

* `operations-center provisioning update list` lists the updates.
* `operations-center provisioning update show <uuid>` shows an update.
* `operations-center provisioning update changelog <uuid>` shows the changes
  of an update.
* `operations-center provisioning update assign-channels <uuid> --channel <channel>`
  assigns an update to channels. Repeat `--channel` for each channel. The
  update leaves all channels that you do not name.
* `operations-center provisioning update cleanup` removes the updates that
  are not protected, see [clean up updates](#clean-up-updates).
* `operations-center provisioning update download <version>` downloads an
  update with a specific version, see
  [download a specific version](#download-a-specific-version).
* `operations-center provisioning update export <uuid> <archive-file>` writes
  an update to an update archive, see [export an update](#export-an-update).

## Clean up updates

The cleanup removes updates and their files from Operations Center. This frees
up disk space:

```shell
operations-center provisioning update cleanup
```

Older Operations Center versions do not protect updates during the cleanup.
They remove all updates and channel assignments, even without `--force` or with
`force=false`. Upgrade Operations Center before you run the cleanup. In an
Operations Center cluster, upgrade every member first.

The cleanup keeps protected updates. An update is protected in the following
cases:

* A server uses the version of the update for its operating system or for an
  application.
* The version of the update is staged as the next operating system version of a
  server. The next reboot activates it.
* An update to the version of the update is triggered on a server. The server
  might still download the files of the update.
* The update was uploaded manually. The origin of such an update ends with
  `(local)`.

A refresh cannot restore a protected update. The update source only provides
the most recent updates, and it does not provide uploaded updates. A new server
for an existing cluster needs the version that the cluster uses. Without this
version, you must update the cluster before it can grow.

To remove an update that a server uses, update the servers first. Only a forced
cleanup or a refresh removes uploaded updates. A refresh removes an uploaded
update if enough newer updates are available and no server uses its version.

The cleanup also keeps updates that are pending for at most 24 hours, because
their download might still be in progress. After this time, the cleanup removes
them, unless they are protected.

The cleanup also removes the channel assignments of the removed updates. A
refresh assigns new updates only to the channel that the
`updates_default_channel` [update setting](settings.md#update-settings) names.
If you use other channels, assign them again after a refresh.

In an [Operations Center cluster](high-availability.md), the cleanup removes the
files on all members. A member that is offline removes its files when it starts
again.

### Remove all updates

Use `--force` to remove all updates, including the protected and pending ones:

```shell
operations-center provisioning update cleanup --force
```

This also removes the channel assignments of all updates. Use it only if the
disk is full and the default cleanup fails. Run
`operations-center provisioning update refresh` afterward to download the
updates again.

## Update a server

Start an update for the whole server, for the operating system only or for
some applications:

```shell
operations-center provisioning server system update <name>
operations-center provisioning server system update <name> --os
operations-center provisioning server system update <name> --application incus
```

* Without a flag, Operations Center updates the operating system and every
  installed application.
* `--os` updates only the operating system. The applications keep their
  version.
* `--application` updates only the given application. Repeat the flag for
  each application.

You cannot combine `--os` and `--application`.

The server stages an update of the operating system and applies it with the
next reboot. The server updates an application right away and restarts it.

The server performs the update itself. For this reason, a successful command
only means that the update has started. While the update runs, the server has
the status `ready` with the status detail `updating`, or `updating application`
for an update with `--application`. The status detail stays until the server
reports no more components that need the update. With `--os`, only the
operating system counts. The server can leave the status detail while its
applications still need an update.

Operations Center rejects the update if its cluster runs a cluster-wide update.
For a member of an Operations Center cluster, it also checks that the other
members are available. `--force` skips both checks.

## Update a cluster

A cluster update updates the servers of a cluster one after the other. The
command takes the same `--os` and `--application` flags as the server update:

```shell
operations-center provisioning cluster update <name> [--reboot]
operations-center provisioning cluster update <name> --os [--reboot]
operations-center provisioning cluster update <name> --application incus
```

With `--reboot`, Operations Center reboots the servers one after the other
after the update. The reboot applies the staged update of the operating
system. An application update applies right away, so you cannot combine
`--reboot` with `--application`.

An application in `--application` must be installed on at least one server of
the cluster. Operations Center skips the servers without this application.

With `--os` or `--application`, Operations Center rejects the update if no
server needs an update of the selected components. With `--reboot`, a pending
reboot is enough to start the update. Without `--os` and `--application`, the
update of a cluster without pending updates ends at once.

The update phase ends when no server reports an update need for the selected
components. With `--reboot`, the reboot phase follows. The cluster still lists
the servers whose other components need an update.

The [cluster](cluster.md#update-status) page describes the update status of a
cluster. The [cluster configuration](cluster.md#cluster-configuration) controls
how Operations Center restarts the servers.

## Filters

Filters select the updates and the update files that Operations Center
downloads. A filter is an expression. The [filter](filters.md) page describes
the syntax.

An empty filter does not filter. The default filters download only updates
from the upstream `stable` channel and only files for `x86_64`.

### Update filter

The `filter_expression` [update setting](settings.md#update-settings) filters
the updates. The default is `"stable" in upstream_channels`.

The filter can use these fields:

| Field               | Description                                                                                    | Example                                     |
| :---                | :---                                                                                           | :---                                        |
| `upstream_channels` | The upstream channels of the update                                                            | `stable`, `testing`, `daily`                |
| `origin`            | The source of the update                                                                       | `linuxcontainers.org`                       |
| `published_at`      | When the update was published                                                                  | `2025-11-21T22:30:02.515408725Z`            |
| `severity`          | The severity of the update                                                                     | `none`, `low`, `medium`, `high`, `critical` |
| `version`           | The version of the update                                                                      | `202511201340`                              |
| `uuid`              | The unique identifier of the update                                                            | `123e4567-e89b-12d3-a456-426614174000`      |
| `files`             | The files of the update                                                                        | -                                           |
| `url`               | The source URL of the update                                                                   | -                                           |
| `format`            | The format version of the update index file                                                    | `1.0`                                       |
| `channels`          | The channels of the update. During the download, this is always the `updates_default_channel`. | `stable`                                    |
| `status`            | The update status. During the download, this is never `ready`.                                 | `pending`                                   |
| `last_updated`      | When Operations Center last changed the update                                                 | -                                           |

Upstream channels are the channels of the update source. They are not the
[update channels](channel.md) of Operations Center.

### File filter

The `file_filter_expression` [update setting](settings.md#update-settings)
filters the files of an update. The default is
`applies_to_architecture(architecture, "x86_64")`.

The filter can use these fields:

| Field          | Description                      | Example                                                                                                                                                                     |
| :---           | :---                             | :---                                                                                                                                                                        |
| `architecture` | The architecture of the file     | `x86_64`, `aarch64`                                                                                                                                                         |
| `component`    | The component of the file        | `os`, `incus`, `incus-ceph`, `incus-linstor`, `operations-center`, `migration-manager`, `openfga`, `gpu-support`, `debug`                                                   |
| `file_name`    | The name of the file             | `x86_64/IncusOS_202511201340.efi.gz`                                                                                                                                        |
| `sha256`       | The SHA-256 checksum of the file | `26705d5d610a8f450d92e073ac0f691197c16c8fbcbd0a3cf71e13fea93f54b2`                                                                                                          |
| `size`         | The size of the file in bytes    | `12345678`                                                                                                                                                                  |
| `type`         | The type of the file             | `image-raw`, `image-iso`, `image-manifest`, `changelog`, `update-efi`, `update-usr`, `update-usr-verity`, `update-usr-verity-signature`, `update-secureboot`, `application` |

The file filter has the function
`applies_to_architecture(architecture, "<arch>", ...)`. It returns `true` if
the architecture of the file is one of the given architectures. It also
returns `true` for a file without an architecture.

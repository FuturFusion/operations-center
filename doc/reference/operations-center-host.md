# Operations Center host

The Operations Center host is the Hypervisor OS server that runs Operations
Center. Hypervisor OS has no local shell. You manage the host through
Operations Center.

## Manage the host

`operations-center admin os` gives access to the Hypervisor OS API of the host.
Operations Center passes these requests on to Hypervisor OS through the `/os/`
API endpoints. They require the `can_admin` entitlement, see
[authentication](authentication.md).

| Command                             | Description                                                           |
| :---                                | :---                                                                  |
| `admin os info`                     | Show the host name, the version, the resources and the last log lines |
| `admin os show`                     | Show the state of Hypervisor OS                                       |
| `admin os system <section> show`    | Show a part of the system configuration                               |
| `admin os system <section> edit`    | Change a part of the system configuration                             |
| `admin os system reboot`            | Reboot the host                                                       |
| `admin os system poweroff`          | Power the host off                                                    |
| `admin os system update check`      | Check for updates and apply them                                      |
| `admin os system backup <file>`     | Back up the system configuration of the host                          |
| `admin os system restore <file>`    | Restore the system configuration and reboot                           |
| `admin os application <subcommand>` | Manage the applications, for example `operations-center`              |
| `admin os service <subcommand>`     | Manage the services of Hypervisor OS                                  |
| `admin os debug <subcommand>`       | Read logs and run network tests                                       |

The sections of the system configuration are `fallback-listener`, `kernel`,
`logging`, `network`, `power`, `provider`, `resources`, `security`, `storage`
and `update`. The `resources` section is read-only and has no `edit`. See the
[Hypervisor OS documentation](https://docs.futurfusion.io/hypervisor-os/main/)
for their content.

For example, to add the root certificate of a private CA to the host, edit
`custom_ca_certs`:

```shell
operations-center admin os system security edit
```

In the web UI, the "OS" page offers the same functions. The page appears only
if Operations Center runs on Hypervisor OS.

The host is also listed as a server of the type `operations-center`, see
[servers](server.md). The commands below
`operations-center provisioning server os <name>:` reach the same API.

## Update Operations Center

The host gets its updates from the Operations Center that runs on it. It
follows the `server_default_channel`
[update setting](settings.md#update-settings). Operations Center does not
update the host automatically.

To update the host and Operations Center, update the server record of the
host:

```shell
operations-center provisioning server system update <name>
```

See [update a server](update.md#update-a-server). An update of the application
restarts Operations Center. An update of the operating system needs a reboot.

To switch back to the previous version of Operations Center, run:

```shell
operations-center admin os application switch-version operations-center
```

In an [Operations Center cluster](high-availability.md), update and reboot the
members one at a time. Operations Center refuses to update, reboot or power off
a member while another member is not reachable. `--force` skips this check.

## Back up Operations Center

Operations Center stores its data in `/var/lib/operations-center` on the host:
the database, the settings, the certificates, the updates, the images and the
cluster artifacts. To back up this directory, run:

```shell
operations-center admin os application backup operations-center operations-center-backup.tar.gz
```

The backup leaves out the downloaded updates. Operations Center downloads them
again. To include them, add `-d '{"complete": true}'`.

The backup contains the private keys and the credentials of Operations Center.
Store it in a safe place.

To back up the system configuration of the host as well, run:

```shell
operations-center admin os system backup host-backup.tar.gz
```

## Restore Operations Center

To restore a backup, run:

```shell
operations-center admin os application restore operations-center operations-center-backup.tar.gz
```

Hypervisor OS replaces the data in `/var/lib/operations-center` and restarts
Operations Center. The restored Operations Center has the state of the time of
the backup.

To restore on a new host, install Hypervisor OS with Operations Center first,
see [install Operations Center](../getting-started/install.md). Then restore
the backup. The restored data contains the certificates of the old host, so
the managed servers trust the new host. The new host must be reachable at the
`address` [network setting](settings.md#network-settings) of the backup.

In the web UI, the "OS" page has the backup and restore actions on the
"Applications" tab.

## Debug Operations Center

| Command                       | Description                                                                        |
| :---                          | :---                                                                               |
| `admin debug pprof <profile>` | Download a profile, see [pprof debug endpoints](settings.md#pprof-debug-endpoints) |
| `admin sql <query>`           | Run an SQL query against the database of Operations Center                         |

`admin sql` is for debugging and disaster recovery. It changes the database
directly, without the checks of Operations Center. Use it only if the
developers ask you to.

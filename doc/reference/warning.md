# Warnings

Operations Center creates a warning when a background task or a check fails,
for example when a Hypervisor OS server is not reachable or the update refresh
fails.
Warnings show problems that need attention, even if nobody watches the log.
Operations Center also writes every warning to its log at the `WARN` level.

## Fields of a warning

| Field              | Description                                                       |
| :---               | :---                                                              |
| `uuid`             | ID of the warning                                                 |
| `type`             | Type of the warning, see [warning types](#warning-types)          |
| `scope`            | Where the warning comes from: `scope`, `entity_type` and `entity` |
| `status`           | `new` or `acknowledged`, see [warning status](#warning-status)    |
| `messages`         | Messages of the warning. The last message is the newest           |
| `count`            | Number of times the warning occurred                              |
| `first_occurrence` | Time of the first occurrence                                      |
| `last_occurrence`  | Time of the last occurrence                                       |
| `last_updated`     | Time of the last change                                           |

The scope has three parts:

* `scope` names the task or the check, for example `poll_server` or `refresh`.
* `entity_type` names the kind of object, for example `server`, `cluster`,
  `update` or `system`.
* `entity` names the object, for example the name of a server.

There is at most one warning for each combination of type and scope. If the
same problem occurs again, Operations Center updates the existing warning. It
increases `count`, sets `last_occurrence` and adds the message, if it is new.

## Warning status

A warning has one of these statuses:

| Status         | Description                          |
| :---           | :---                                 |
| `new`          | The warning is new or occurred again |
| `acknowledged` | A user has seen the warning          |

To acknowledge a warning, run:

```shell
operations-center warning acknowledge <uuid>
```

In the web UI, open the warning and select "Acknowledge".

Acknowledging does not remove the warning. If the problem occurs again, the
warning gets the status `new` again.

## Removal of warnings

Operations Center removes a warning when the task or the check that created it
succeeds again. For example, a successful connection test of a server removes
the `Server unreachable` warning of this server. If you rename or remove a
server, Operations Center also removes the warnings of its periodic checks.

You cannot remove a warning yourself. Operations Center does not remove
warnings after a fixed time.

## Warning types

| Type                                   | Scope                                             | Cause                                                                                                                                            |
| :---                                   | :---                                              | :---                                                                                                                                             |
| `Server unreachable`                   | `poll_server`, `lifecycle_event_handler`          | The connection test of a server failed, or the event stream of a cluster was lost                                                                |
| `Server unreachable`                   | `poll_server_ready`                               | A server with the status `ready` accepts connections, but Hypervisor OS is not ready                                                             |
| `Management address missing`           | `poll_server`                                     | The server has no IP address on the interface with the management role                                                                           |
| `Update channel mismatch`              | `poll_server`                                     | The server reports another update channel than Operations Center expects                                                                         |
| `Server registration scriptlet failed` | `poll_server`                                     | The [server registration scriptlet](settings.md#server-registration-scriptlet) failed                                                            |
| `Server certificate sync failed`       | `server_certificate_sync`                         | Operations Center could not send its server certificate to a server                                                                              |
| `Server lifecycle operation failed`    | `lifecycle_operation`                             | A step on a server failed, for example an evacuation or a restore                                                                                |
| `Update version details missing`       | `version_data`                                    | Operations Center found no update for some components of a server                                                                                |
| `Update refresh failed`                | `refresh`, `member_refresh`                       | The refresh of the updates or of the image sources failed                                                                                        |
| `Cluster update next action failed`    | progress of the update, `poll_servers`            | A step of a rolling cluster update failed                                                                                                        |
| `Inventory resync failed`              | `inventory_resync`, `life_cycle_inventory_resync` | The [inventory](inventory.md) update of a cluster failed                                                                                         |
| `Certificate expiration`               | `certificate_validity_check`                      | A certificate of a server, a cluster or Operations Center expires in less than 30 days                                                           |
| `Certificate invalid`                  | `certificate_validity_check`                      | A certificate is expired, not yet valid or cannot be read                                                                                        |
| `ACME certificate update failed`       | `acme_certificate_update`                         | The [ACME](settings.md#acme) renewal of the server certificate failed                                                                            |
| `Leader handover incomplete`           | `leader_handover`                                 | A new leader started background tasks while other members still ran them, see [Operations Center cluster](high-availability.md#background-tasks) |

Operations Center checks the certificates once a day. For a certificate that
ACME manages, the `Certificate expiration` warning appears after 90% of its
validity period. ACME renews the certificate after 80%, so the warning means
that the renewal is late.

## Show warnings

To list the warnings, run:

```shell
operations-center warning list
```

To show all messages of a warning, run:

```shell
operations-center warning show <uuid>
```

In the web UI, the "Warnings" page lists the warnings. Expand a row to see its
messages.

The API endpoints are `GET /1.0/warnings` and `GET /1.0/warnings/{uuid}`. To
acknowledge a warning, send `{"status": "acknowledged"}` with
`PUT /1.0/warnings/{uuid}`.

With OpenFGA, reading warnings requires the `can_view` entitlement on the
server. Acknowledging requires `can_edit`.

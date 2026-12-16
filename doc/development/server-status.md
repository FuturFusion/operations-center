# Server status

## Status transitions and update state

The overall state of a server is tracked by a combination of different elements:

Server status:

```{mermaid}
stateDiagram-v2
    state "unregistered" as ServerUnregistered
    state "deploying" as ServerDeploying
    state "pending" as ServerPending
    state "ready" as ServerReady
    state "offline" as ServerOffline

    [*] --> ServerUnregistered: pre-registration
    [*] --> ServerPending: registration with a token
    ServerUnregistered --> ServerDeploying: deployment started
    ServerDeploying --> ServerUnregistered: deployment completed, failed or canceled
    ServerUnregistered --> ServerPending: registration with a token
    ServerDeploying --> ServerPending: registration with a token
    ServerPending --> ServerReady: configuration done
    ServerReady --> ServerPending: trigger reconfiguration
    ServerReady --> ServerOffline: reboot|shutdown|unresponsive
    ServerOffline --> ServerReady: online
```

The status `unknown` means that Operations Center does not know the status.

Each status can have a status detail:

* `unregistered`:
   * empty
   * `deployment failed`
   * `deployment canceled`
* `deploying`:
   * `preparing`
   * `configuring BIOS`
   * `attaching installation media`
   * `installing`
   * `finalizing`
   * `canceling`
* `pending`:
   * `registering`
   * `re-configuring`
* `ready`:
   * empty
   * `updating`
   * `updating application`
   * `evacuating`
   * `restoring`
* `offline`:
   * `rebooting`
   * `shut down`
   * `unresponsive`

Each server has a maintenance state:

```{mermaid}
stateDiagram-v2
    state "not in maintenance" as InMaintenanceNotInMaintenance
    state "evacuating" as InMaintenanceEvacuating
    state "evacuated" as InMaintenanceEvacuated
    state "restoring" as InMaintenanceRestoring

    InMaintenanceNotInMaintenance --> InMaintenanceEvacuating: evacuation triggered
    InMaintenanceEvacuating --> InMaintenanceEvacuated: evacuation completed lifecycle event received
    InMaintenanceEvacuated --> InMaintenanceRestoring: restore triggered
    InMaintenanceRestoring --> InMaintenanceNotInMaintenance: restore completed lifecycle event received
```

The combination of the server status (including the status detail) and the
maintenance state then tracks the update cycle of the server. The labels are the
values of the update state in the API. The update state `undefined` is returned
for any other combination.

```{mermaid}
stateDiagram-v2
    state "up to date" as UpdateReady
    state "update pending" as UpdatePending
    state "updating" as UpdateUpdating
    state if_requires_reboot <<choice>>
    state if_incus <<choice>>
    state "evacuation pending" as UpdateNeedsEvacuation
    state "reboot pending" as UpdateNeedsReboot
    state "rebooting" as UpdateRebooting
    state "evacuating" as UpdateEvacuating
    state "in maintenance, reboot pending" as UpdateInMaintenanceRebootPending
    state "in maintenance, rebooting" as UpdateInMaintenanceRebooting
    state "in maintenance, restore pending" as UpdateInMaintenanceRestorePending
    state "restoring" as UpdateRestoring
    state "post restore" as PostRestore

    UpdateReady --> UpdatePending: update available
    UpdatePending --> UpdateUpdating: update triggered
    UpdateUpdating --> if_requires_reboot
    if_requires_reboot --> UpdateReady: requires reboot == false
    if_requires_reboot --> if_incus: requires reboot == true
    if_incus --> UpdateNeedsEvacuation: if clustered Incus
    if_incus --> UpdateNeedsReboot: else
    UpdateNeedsReboot --> UpdateRebooting: trigger reboot
    UpdateRebooting --> UpdateReady: self register or polling

    UpdateNeedsEvacuation --> UpdateEvacuating: evacuation triggered
    UpdateEvacuating --> UpdateInMaintenanceRebootPending: evacuation completed lifecycle event received
    UpdateInMaintenanceRebootPending --> UpdateInMaintenanceRebooting: trigger reboot
    UpdateInMaintenanceRebooting --> UpdateInMaintenanceRestorePending: self register or polling
    UpdateInMaintenanceRestorePending --> UpdateRestoring: restore triggered
    UpdateRestoring --> PostRestore: restore completed lifecycle event received
    PostRestore --> UpdateReady: post restore delay elapsed
```

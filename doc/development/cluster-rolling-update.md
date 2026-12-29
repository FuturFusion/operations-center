# Cluster rolling update

## Cluster-wide operations

A cluster can only ever run a single cluster-wide operation at a time.
Currently, two such operations exist:

* `update`, triggered with `POST /1.0/provisioning/clusters/{name}/:update`,
  which performs a rolling update of OS and applications. The update can be
  restricted to the OS (`os_only`) or to individual applications
  (`applications`).
* `reboot`, triggered with `POST /1.0/provisioning/clusters/{name}/:reboot`,
  which performs a rolling reboot of all servers.

Whichever operation is currently ongoing is canceled with
`POST /1.0/provisioning/clusters/{name}/:cancel-operation`.

Both operations share the same state machine. The following sections describe
it.

## Rolling update

The rolling update process is tracked by a combination of the server state and
the cluster update in progress state and follows the following flow diagram:

```{mermaid}
flowchart TD
    TriggerUpdate[trigger update]@{ shape: circle }
    StatusUpdate[server status event]@{ shape: circle }
    UpdateMonitor[update monitor interval]@{ shape: circle }
    Abort[abort]
    Abort@{ shape: circle }
    UpdateOngoing{update ongoing?}
    RefreshServersTriggerUpdate[refresh all servers]
    ClusterReady{is cluster ready?}
    TriggerAppUpdate[trigger app update]
    AppUpdateRequired{app update required?}
    SetClusterUpdateInProgressStatus[set 'cluster update in progress status']
    TargetStateFromDB[target state from DB]
    OSUpdateDone{OS update done?}
    CleanupDB[cleanup update state from DB]
    End@{ shape: stop }
    NextAction[calculate next action]
    NextActionAllowed{next action allowed?}
    TriggerNextAction[trigger next action, update DB state]
    RefreshServersFromEvent[refresh all servers]
    UpdateOngoingFromEvent{update ongoing?}
    ForEachCluster[for each cluster do]

    TriggerUpdate --> UpdateOngoing
    UpdateOngoing -->|Yes| End
    UpdateOngoing -->|No| RefreshServersTriggerUpdate
    RefreshServersTriggerUpdate --> ClusterReady
    ClusterReady -->|No| End
    ClusterReady -->|Yes| AppUpdateRequired
    AppUpdateRequired -->|No| SetClusterUpdateInProgressStatus
    AppUpdateRequired -->|Yes| TriggerAppUpdate
    TriggerAppUpdate --> AppUpdateRequired
    SetClusterUpdateInProgressStatus --> TargetStateFromDB
    OSUpdateDone -->|Yes| CleanupDB
    CleanupDB --> End
    OSUpdateDone -->|No| NextAction
    NextAction --> NextActionAllowed
    NextActionAllowed -->|No| End
    NextActionAllowed -->|Yes| TriggerNextAction
    TriggerNextAction --> End

    StatusUpdate -----> TargetStateFromDB
    TargetStateFromDB --> UpdateOngoingFromEvent
    UpdateOngoingFromEvent -->|No| End
    UpdateOngoingFromEvent -->|Yes| RefreshServersFromEvent
    RefreshServersFromEvent --> OSUpdateDone

    UpdateMonitor ----> ForEachCluster
    ForEachCluster --> TargetStateFromDB

    Abort -----------> CleanupDB
```

### Tracking the state of a server

What the run has decided about a single server lives in
`Server.StatusInternal.Update`, which is stored as JSON on the server record and
is not part of the REST API surface. It is created for every server of the
cluster when the run is launched and dropped when the run completes or is
aborted. Only `Triggered` and `EvacuatedByRun` outlive the run.

Two rules make the state machine restart safe:

* **Every step is split into a trigger and a wait.** The trigger is persisted.
  A retry re-issues it, a wait that outstays its time falls back to it, and a
  daemon restart re-enters it.
* **The wait condition is deliberately not persisted.** `api.Server.UpdateState`
  re-derives it on every tick from freshly polled data: the Incus cluster
  status of the server and the version data that Hypervisor OS reports. The
  same derivation reports the progress to the user, so the action taken and the
  progress shown cannot disagree.

Both rules rely on one fact: the outcome that Incus reports for an evacuation
or a restore is only an **optimization**. It arrives on a goroutine waiting on
the Incus operation, which dies with the process. If the connection to the
operation is lost, it only reports that the outcome is unknown. It turns a fast failure into an immediate
retry instead of one that waits for the step timeout, and nothing more: it
never decides the fate of the run and never touches the cluster.

A failed restore is the one exception. Incus can put the Incus cluster member
back into service and send `cluster-member-restored`, even if it fails to move
instances back. The Incus branches `main` and `stable-7.0` do this. Incus 7.7.0
puts the Incus cluster member back into the evacuated state instead. If the
server is back in service, it looks up to date, and only the outcome of the
operation tells the difference. So the run waits for this outcome:

* `RestoreTriggeredAt` records the trigger of the restore. Until the outcome
  arrives, or the restore timeout has passed, the server does not leave the
  delay after the restore.
* `RestoreSucceededAt` records the time when a successful outcome arrives. The
  delay after the restore starts at this time. The delay also applies if the
  server misses a poll before or after the successful outcome.
* `RestoreError` records the first restore attempt that Incus has reported as
  failed. Unlike the other fields of the step, it survives the release of the
  step and the next attempt. Only a successful restore and the end of the run
  drop it.

Some failed attempts are not an outcome, because the restore can still succeed:
a failed trigger, a lost connection to the operation, a wait that times out, and
an earlier restore that is still running. They do not set `RestoreError`.
If the server is back in service, the run waits until the restore timeout has
passed. It then continues, unless an earlier attempt has set `RestoreError`. A
restart of the daemon during the restore also loses the outcome. The control
loop emits a warning on the server while it waits, and another one if it
continues without an outcome.

The run also ignores an outcome that it does not wait for. For example, the
restore of a canceled run can end during the next run.

The control loop fails the run for a server that has such a record and is back
in service. For a server that is still evacuated, the control loop retries the
restore instead. The record and the event arrive in either order.

Before it triggers the restore, the control loop asks the rebooted server for
the status of the Incus cluster members. Right after the reboot, the view of
the rebooted server can be stale, and the migrations back to it then fail. The
status `Evacuated` is accepted for the rebooted server and for every Incus
cluster member that was evacuated at the last poll. It does not matter who
evacuated it.

The status `Evacuated` hides that the other Incus cluster members can still
consider the rebooted server offline. Incus then fails the migrations with
`Cluster member is offline` or `Target cluster member is unavailable`. So the
control loop also asks every Incus cluster member in service to forward a
request to the rebooted server. This request fails for the same reasons. The
control loop does not ask evacuated Incus cluster members, because the user can
have shut them down.

While one of these checks fails, the control loop retries the trigger on the
next run without spending an attempt. A check that still fails beyond the limit
ends the run. The limit is measured from the last status change of the server,
or from the start of the run, if this is later. If a restore stalls, the control
loop triggers it again without these checks. The limit has usually passed by
then, so a single offline Incus cluster member would end the run.

### Where the state machine is defined

`rollingUpdateStates` in `internal/provisioning/cluster/cluster_update_states.go`
holds what the control loop knows about every update state a server can be
observed in: whether the state triggers a step, waits for one, settles, is
already done or cannot be driven at all; which step that is; whether the trigger
waits until the server sees all Incus cluster members online; how long the state
is granted and how many attempts it gets; whether a stalled wait falls back to
issuing the step again; how a server sitting in the state is treated while the
run works on another one; and how a server that the run leaves evacuated is
treated in it.

The table covers the rolling restart and the rolling reboot. The update phase is
driven by `executeRollingUpdate`, which reads the polled state directly rather
than the table, so the time an update is granted is only found with the step.

Two things stay outside the table, because they are not properties of a state:
`api.ServerUpdateStateUndefined` and `api.ServerUpdateStateUpdating`, neither of
which belongs to the machine; and the `post_restore_delay` a cluster may configure for itself, which
overrides the delay the table declares.

An update that is observed during the restart phase ends the run. An undefined
state holds the run, because a server is `pending` for a moment after a network
change. A reboot that the run did not trigger holds the run as well. While the
run holds, it triggers nothing and emits a warning. If the server does not leave
the state in time, the run ends.

A state that is missing from the table gets the zero value. The zero value ends
the run and names the state.

The steps themselves live next to `ServerUpdateStep` in
`internal/provisioning/server_update_model.go`: the status details that
Operations Center records while a step is in flight, the time a step is granted
and the attempts it gets. The server service records them and the cluster
service waits on them.

### Retries and timeouts

Every triggered step is granted a time, after which nothing is going to report
its outcome anymore. Within it, the run simply waits. Beyond it, the step is
triggered again, and the attempt is counted. A step that keeps stalling runs
out of attempts and ends the run, naming the server and the step.

The update step covers both states in which a server is updating: the one of
the OS and the one of an application. A rolling update that is not restricted
to applications triggers the OS update alone. Without a restriction, the
Hypervisor OS update covers the applications as well. With `os_only`, it leaves
them on their version. A rolling update that is restricted to applications
triggers, on each server, only the listed applications that need an update
there. It leaves the server in the application state. An update that was
requested for the server directly can also leave it in that state. The run
waits for either under the same budget.

A rolling update that is restricted to the OS or to individual applications
records its restriction in the cluster update in progress state. Only the
covered components decide whether a server still needs to be updated. So the
run completes while the components left out may still report a pending update.
Operations Center rejects a restricted update at launch if a listed application
is installed on none of the servers or if none of the servers needs an update
of the covered components. The run skips servers that do not have a listed
application installed.

The reboot is the exception: a server that does not come back cannot accept
another reboot. So the step has no trigger to fall back to and ends the run
right away. If the response to the reboot request is lost, the server can be
rebooting already. The run then waits for the server as if the trigger had
succeeded.

The same applies to a step whose record shows no outstanding attempt at all.
An operation whose failure was reported leaves a server in this state. A status
detail that no longer has an owner does the same.

Launching a run also rewinds a status detail that an earlier run left behind.
So a relaunch frees a server that is stuck in one of the transient states.

A cluster that configures no `post_restore_delay` gets the delay that the
settle state declares, not zero delay between the restore of a server and the
evacuation of the next.

The defaults live in `internal/config/daemon/consts.go`:

| Step or setting                                  | Time       | Attempts |
|--------------------------------------------------|------------|----------|
| Apply the update                                 | 1 hour     | 3        |
| Evacuate                                         | 1 hour     | 3        |
| Reboot                                           | 15 minutes | 3        |
| Restore                                          | 1 hour     | 3        |
| Backoff after a failed attempt                   | 30 seconds | -        |
| Incus cluster members online before the restore  | 15 minutes | -        |
| Single request of this check                     | 30 seconds | -        |
| Server leaves a state the run did not cause      | 15 minutes | -        |
| Delay after the restore (`post_restore_delay`)   | 1 minute   | -        |

## On-demand rolling reboot

A rolling reboot reboots every server of a cluster, one at a time, independently
of whether an update is pending. It is meant for reboots that Operations Center
cannot derive from the state that Hypervisor OS reports, for example after a
firmware update.

`POST /1.0/provisioning/clusters/{name}/:reboot` triggers it. Like the rolling
update, it is a cluster-wide operation.
`POST /1.0/provisioning/clusters/{name}/:cancel-operation` cancels it.

### Reusing the rolling restart

The rolling reboot does not have a control loop of its own. It sets the cluster
update in progress status to `rolling reboot` and is then driven by
`executeRollingRestartNextStep`, the same one-server-at-a-time loop that
performs the restart phase of a rolling update. It therefore enters the state
machine at `evacuation pending` and skips the two leading update steps, which is
why a rolling reboot has 7 steps per server instead of the 9 steps of a rolling
update with reboot.

### Synthesizing the need for a reboot

The loop is driven entirely by `api.Server.UpdateState`, which derives the state
of a server from `Status`, `StatusDetail` and `VersionData`. With no pending
update, `VersionData.NeedsReboot` is false for every server, so all servers report
`up to date` and the cycle would end immediately.

`ServerUpdate.RebootPending` therefore records that the server still owes a
reboot. `serverUpdateStateForRollingUpdate` reports `NeedsReboot = true` for
every server that owes one. Pending updates are reported as absent for the whole
run, so a newly published update cannot interrupt the cycle, exactly as during
a rolling restart.

A server stops reporting a pending reboot as soon as its reboot has been
triggered.

The rolling update uses the same record, rather than `VersionData.NeedsReboot`,
and for a reason of its own. Hypervisor OS reports the staged version through
`/os/1.0` and the need for a reboot through `/os/1.0/system/update`, and the two
do not flip together. There is a window in which a server has staged its update
and therefore no longer asks for one, while it does not ask for a reboot yet. A
run that hands over to the restart phase within that window sees every server
as `up to date` and finishes without having rebooted anything. The reboot is
therefore recorded as owed the moment the update is triggered. At launch, the
run is seeded with every server whose staged version is ahead of its running
one.

`ClusterUpdateInProgressStatus.PendingReboot` is still reported over the REST
API, calculated from the records of the servers, the same way `NeedsUpdate`,
`NeedsReboot` and `StatusDescription` are.

### Preconditions and side effects

On top of the checks a rolling update performs, a rolling reboot additionally
requires that no server is busy (`StatusDetail` is empty). This is checked at
launch time, so the user gets to see the reason.

Servers that were evacuated manually before the launch are rebooted as well.
They stay in the evacuated state afterward, the same as during a rolling
update.

A rolling update with reboot checks for manually evacuated servers again at the
end of the update phase, before it evacuates the first server. So a server that
the user evacuates during the update phase also stays evacuated. The run does not
support a manual evacuation during the restart phase, or one that is still
running when the restart phase starts. The run can then fail or restore the
server.

A server that an earlier run evacuated is different. If that run failed or was
canceled, `ServerUpdate.EvacuatedByRun` still marks the server. The next rolling
reboot, or the restart phase of the next update with reboot, works on this
server first and restores it. The mark is dropped once the server is back in
service, if its evacuation fails, or if the user evacuates the server.

If the user puts a server back in service before its turn, the run treats it like
any other server and restores it after the reboot.

Rebooting a server applies a Hypervisor OS update that is already staged on it.
This is unavoidable, since the staged image is what the server boots.

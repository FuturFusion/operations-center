# Operations Center cluster

Operations Center itself can run as a cluster of several members. The members
share one database. This gives high availability: if one member fails, the
other members keep serving. Every member serves the complete API. The leader
handles changes. The other members forward changes to the leader.

In this page, "cluster" means the Operations Center cluster, not an Incus
cluster.

## Create a cluster

Enable clustering on the first member. Then issue a join token for every
further member on the cluster, and join the member with the token:

```shell
operations-center cluster enable --server-name m1 --server-address 192.0.2.11:8443
operations-center cluster tokens issue m2
operations-center cluster join <token> --server-name m2 --server-address 192.0.2.12:8443
```

The members use the server address to communicate within the cluster. You
cannot change it later. Without `--server-address`, the member uses the
`cluster_address` of its [network settings](settings.md#network-settings).
The cluster needs at least three members to stay available while one member is
down.

A join token is valid for 3 hours. To change this, use `--expiry`, for example
`--expiry 24h`. Joining uses up the token. To manage the tokens, run:

```shell
operations-center cluster tokens list
operations-center cluster tokens delete <name>
```

Joining replaces the data of the joining member with the data of the cluster.
The joining member discards its servers, clusters, inventory, tokens, images
and updates. If the member still manages servers or clusters, it refuses to
join. To join anyway, use `--force`.

Every member serves the API on its server address. A member only needs
`network.rest_server_address` if it serves the API on another address as well.

## Manage members

To list the members, run:

```shell
operations-center cluster members list
```

A single member stores the files of the updates, the images and the cluster
artifacts. Before you remove this member, move its files to another member.
Both members must be online:

```shell
operations-center cluster members move-files <name> <target>
```

To remove a member, run:

```shell
operations-center cluster members remove <name>
```

Operations Center resets the removed member to an empty standalone Operations
Center. If the member still stores files, Operations Center refuses to remove
it. With `--force`, Operations Center skips these checks and does not reset the
member.
Use `--force` for a member whose files cannot be moved, for example because it
is offline. Its files are lost.

## Web UI

On a standalone Operations Center, enable clustering in the web UI under
Settings, Network. In a cluster, the "Operations Center cluster" page has these
functions:

* List the members. The list marks the leader and the member that serves the
  page.
* Issue and delete join tokens.
* Remove members and move the files of a member to another member.
* Change the [cluster settings](settings.md#cluster-settings).

To join a member, use the CLI. The web UI does not offer this, because joining
replaces the data of the joining member.

## Background tasks

The background tasks run on the leader only. Examples are the rolling cluster
updates, the server deployments and the refresh of the updates.

After a leadership change, the new leader starts each task when the other
members have stopped it. The new leader does not wait for a member that is
offline or not reachable. After 30 seconds, the new leader starts the remaining
tasks anyway. Then a task can run on two members for a short time. The new
leader creates a warning with the scope `leader_handover` in
this case. The next clean handover removes the warning.

## Load balancer

Users and the managed servers reach the cluster through the `address`
[network setting](settings.md#network-settings). Usually this is a load
balancer that forwards to any of the members. Enabling clustering sets the
address to the server address of the first member, if it is empty. You can
change the address while clustered, but you cannot remove it.

The load balancer must pass TLS through. The members present the cluster
certificate, and the managed servers pin it. To log the client addresses, add
the load balancer to `trusted_https_proxies`. See
[trusted HTTPS proxies](settings.md#trusted-https-proxies).

To see which member answered, a trusted client reads `environment.server_name`
of `GET /1.0`. The web UI shows it below its title.

## Configuration

All members share most of the [settings](settings.md):

* `address` of `/1.0/system/network`
* `server_registration_scriptlet` of `/1.0/system/settings`
* all of `/1.0/system/security`, `/1.0/system/updates` and
  `/1.0/system/cluster`

The rest is local to each member: the addresses it listens on
(`rest_server_address` and `cluster_address`) and its logging, metrics and
pprof settings. The API shows both parts together. So a client configures a
member the same way as a standalone Operations Center.

All members apply a change of the shared settings at the same time. If an
online member cannot apply the change, Operations Center rejects and reverts
it. Operations Center also sends the change to members that the heartbeats
count as offline, because a member that just started counts as offline for a
while. A member that misses a change reloads the shared settings in these
cases:

* The member starts.
* The leader sees the member online again.
* A new leader takes over.

Each member also reloads the shared settings every minute.

## Server records of the members

Operations Center lists every member as a server of type `operations-center`.
If clustering is enabled, the server has the `--server-name` of the member.

On Hypervisor OS, Operations Center manages the hosts of the members through
these records:

* Operations Center does not power off, reboot or update a member while
  another member is not reachable. Else the cluster could lose its quorum.
* Hypervisor OS does not reboot the hosts on its own after an update. Reboot
  the members one at a time.
* All members follow the `server_default_channel`
  [update setting](settings.md#update-settings), because they must run the
  same version.
* You cannot change the network of a member, because its address is part of
  the cluster.
* A member is not powered off, rebooted or updated, while another member can
  not be reached, since the cluster could lose its quorum.
* IncusOS does not reboot the hosts on its own after an update, so the members
  are rebooted one at a time.
* All members follow `updates.server_default_channel`, since they have to run
  the same version.
* The network of a member can not be changed, since its address is part of the
  cluster.

## Backup and restore

A backup is created on any member and restored on a standalone Operations
Center, which becomes the first member of the restored cluster. See
[Back up and restore an Operations Center cluster](backup.md#back-up-and-restore-an-operations-center-cluster).

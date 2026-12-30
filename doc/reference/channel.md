# Update channel

An update channel is a group of [updates](update.md). It controls which
updates are available to which Hypervisor OS [servers](server.md). An update
can belong to several channels.

Update channels in Operations Center are not the same as the upstream channels
of the update source. The upstream channels group the updates at the source.
The [update filter](update.md#update-filter) can use them.

## Channel fields

* `name`: the name of the channel.
* `description`: a free text description.

## Assignments

Each server and each [cluster](cluster.md) follows exactly one channel.
Operations Center configures the channel on the servers. A server then
considers only the updates of its channel.

* **Updates**: Operations Center assigns each new update to the channel in the
  `updates_default_channel` [update setting](settings.md#update-settings).
  `operations-center provisioning update assign-channels` changes the channels
  of an update.
* **Servers**: A server gets the channel of the [token](token.md) that it
  registers with. This also replaces the channel of a pre-registered server. A
  server registration scriptlet can change the channel.
  `operations-center provisioning server edit` changes it later.
* **Tokens and clusters**: A new token or cluster gets the channel in the
  `server_default_channel` update setting, unless you name another channel.
* **Operations Center**: The members of the Operations Center cluster follow
  the `server_default_channel` update setting.

A change of the default channels in the update settings affects only new
updates, servers, tokens and clusters. The members of the Operations Center
cluster take the new channel at their next start.

All servers of a cluster follow the channel of the cluster. To create a cluster
or add a server to it, the server must follow the channel of the cluster. If
you change the channel of a cluster, Operations Center changes the channel of
all its servers.

## Remove a channel

```shell
operations-center provisioning channel remove <name>
```

Operations Center does not remove a channel in these cases:

* The channel is the `updates_default_channel` or the `server_default_channel`.
* An update, a server, a cluster or a token uses the channel.

## Manage channels

The commands `add`, `edit`, `remove`, `show`, `list` and `changelog` of
`operations-center provisioning channel` manage the channels.
`operations-center provisioning channel changelog <name>` shows the changes
from one update to the next for all updates in the channel.

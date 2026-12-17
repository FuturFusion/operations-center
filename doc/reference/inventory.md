# Inventory

The goal of the inventory is to allow users to quickly find an object and then
access the correct Incus cluster to interact with it. It will also make it easy
to generate reports across the entire deployed Incus estate.

The global inventory keeps track of servers, clusters as well as as the majority
of the Incus objects available in the clusters managed by Operations Center.

Specifically, the following Incus objects are tracked:

* Image
* Instance
* Network
* Network ACL
* Network Address Set
* Network Forward
* Network Integration
* Network Load Balancer
* Network Peer
* Network Zone
* Profile
* Project
* Query
* Storage Bucket
* Storage Pool
* Storage Volume

For each object, the identity defining keys are tracked (e.g. `name`, `cluster`,
`server`, `project` and parent object).
Furthermore, the inventory contains the current state of these objects.

The inventory is updated both by processing life cycle events and periodic
full scans (in order to compensate for potential drift).

## Secrets

Operations Center does not store the secrets of the following objects in the
inventory. It stores `[REDACTED]` in place of a secret value:

* Network: configuration values with a secret, for example the BGP peer
  passwords.
* Network Integration: configuration values with a secret, for example the OVN
  client key.
* Network Zone: configuration values with a secret, for example the TSIG keys
  of the peers.
* Storage Bucket: configuration values with a secret and the secret keys of the
  bucket keys.
* Storage Pool: configuration values with a secret, for example the API key of
  a TrueNAS storage pool.

Operations Center stores the configuration of instances and profiles
unchanged. It hides the configuration values with a secret in the
configuration and the devices of instances, their snapshots and profiles from a
caller, who may not see [secret values](settings.md#secret-values). These
values include `cloud-init.user-data`, `cloud-init.vendor-data`, the
`environment.*` variables and the `systemd.credential.*` credentials.

A configuration value contains a secret, if its key names a password, a token
or a key, for example `bgp.peers.a.password`, or if the value contains a private
key.

An inventory, which has been updated by an earlier version of Operations
Center, contains these secrets until the next full scan of the inventory. A
backup of the database from such a version contains them as well.

## Querying the Inventory

When querying the inventory, [expr-lang filters](filters.md#filtering-results-from-inventory)
maybe used for more sophisticated selection of results, in particular for
filtering based on object properties.

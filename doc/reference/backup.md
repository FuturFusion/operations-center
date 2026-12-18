# Backup and restore

Operations Center can back up its state into a `gzip` compressed tar archive and
restore it again.

```{note}
A backup is always restored on a standalone Operations Center. A restore is
refused while Operations Center is clustered. See
[Back up and restore a cluster](#back-up-and-restore-a-cluster).
```

## Content of a backup

A backup holds:

* the local configuration (`config.yml`), for reference only
* the server and client certificates and keys
* a consistent snapshot of the database, including the shared configuration
* the cluster artifacts
* the images served by Operations Center, only if requested
* the cached update files, only if requested

The first entry of the archive is the manifest `backup.yaml`. It records the
format version of the backup, the version of Operations Center, which created
it, the time of creation and if the images and the cached update files are
included.

The inventory is not part of a backup. It is synced again from the clusters
after a restore.

```{note}
A backup contains private keys and credentials. Store it safely.
```

## Create a backup

```
operations-center system backup operations-center-backup.tar.gz
```

The images and the cached update files are only included on request:

* `--with-images` includes the images
* `--with-updates` includes the cached update files
* `--complete` includes both

Without the cached update files, a restore keeps the cached update files, which
are known to the restored database, and the missing updates are fetched again
from the update source.

Without the images, the backup holds the image sources but no images. A restore
removes the images present on the system, they are fetched again from the image
sources. Uploaded images have to be uploaded again.

## Restore a backup

```
operations-center system restore operations-center-backup.tar.gz
```

The backup is validated first. A backup without manifest, with a format version
not supported by this version of Operations Center or created by a newer
version of Operations Center is rejected. A backup of an older version is
upgraded on restore.

Operations Center then restarts and replaces its state with the one from the
backup. It rebuilds its database from the snapshot in the backup. The local
configuration in `config.yml`, such as the listen addresses, is kept. If
Operations Center does not start successfully with the restored state, it puts
back the state from before the restore on the next start. A staged restore is
discarded, if Operations Center has been clustered in the meantime.

A restore is refused, while a server is being deployed, updated, evacuated or
restored or while a cluster update is in progress. Operations, which have been
in progress, when the backup has been created, are aborted after the restore:

* Cluster updates are aborted.
* Server deployments are canceled, the servers are left untouched.

## Back up and restore a cluster

A backup can be created on any member of a cluster. It holds the files of all
members, so every member storing files of the backup has to be online. The
backup holds the database and the cluster certificate as the ones of a
standalone Operations Center, which presents the certificate the managed servers
know.

To restore the backup of a cluster:

1. Stop the members of the previous cluster, which are not reused. Otherwise
   both clusters manage the same servers.
1. Restore the backup on a standalone Operations Center, for example a new one
   or a member removed from the cluster.
1. Enable clustering on it.
1. Join the other members to it. A member of the previous cluster is removed
   from it first, a join replaces its state.

Enabling clustering creates a new cluster certificate. Operations Center
updates the certificate pinned by the managed servers.

The managed servers connect to the `address` of the
[network settings](settings.md#network-settings), which the backup holds. If it
names a member of the previous cluster, which is not part of the restored one,
change it to an address of the restored cluster, for example its load balancer.

Backup and restore require the `can_admin` entitlement on the server. The
`admin` relation grants this entitlement.

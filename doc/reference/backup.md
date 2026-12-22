# Backup and restore

Operations Center can back up its state into a `gzip` compressed tar archive and
restore it again.

```{note}
A backup is always restored on a standalone Operations Center. A restore is
refused while Operations Center is clustered. See
[Back up and restore an Operations Center cluster](#back-up-and-restore-an-operations-center-cluster).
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
format version of the backup, the version of Operations Center that created it,
the time of creation and if the images and the cached update files are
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

Without the cached update files, a restore keeps the cached update files that
are known to the restored database, and the missing updates are fetched again
from the update source.

Without the images, the backup holds the image sources but no images. A restore
removes the images present on the system. They are fetched again from the image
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
discarded if Operations Center has been clustered in the meantime.

A restore is refused while a server is being deployed, updated, evacuated or
restored or while a cluster update is in progress. Operations that were in
progress when the backup was created are aborted after the restore:

* Cluster updates are aborted.
* Server deployments are canceled. The servers are left untouched.

## Back up and restore an Operations Center cluster

A backup can be created on any member of an Operations Center cluster. It holds
the files of all members, so every member storing files of the backup has to be
online. Do not remove members or move files while a backup is created. Files
moved meanwhile might be missing from it. The backup holds the database and the
cluster certificate as those of a standalone Operations Center, so the restored
Operations Center presents the certificate that the managed servers know.

To restore the backup of a cluster:

1. Remove the members that are reused from the previous cluster while it is
   still running. A member storing files is not removed, so first move its files
   to a member that stays in the previous cluster:

   ```
   operations-center cluster members move-files <name> <target>
   operations-center cluster members remove <name>
   ```

   A removed member resets itself to an empty standalone Operations Center. It
   then presents its own certificate instead of the cluster certificate. Once
   the member is reset, its fingerprint differs from the one of a member that
   stays in the previous cluster:

   ```
   openssl s_client -connect <address>:8443 </dev/null 2>/dev/null | openssl x509 -noout -fingerprint -sha256
   ```

   A member that is offline during the removal or is removed with `--force` is
   not reset. Reset it as described below.
1. Stop the members of the previous cluster that are not reused. Otherwise both
   clusters manage the same servers.
1. Restore the backup on a standalone Operations Center, for example a removed
   member or a new one.
1. Enable clustering on it.
1. Join the other reused members to it.

The last member of a cluster cannot be removed, nor can a member of a cluster
that is gone. To reuse such a member, reset the Operations Center application
on IncusOS, which erases all its state, and join it like any other standalone
server:

```
incus admin os application factory-reset operations-center
```

Enabling clustering creates a new cluster certificate. Operations Center
updates the certificate pinned by the managed servers.

The managed servers connect to the `address` of the
[network settings](settings.md#network-settings), which the backup holds. If it
names a member of the previous cluster that is not part of the restored one,
change it to an address of the restored cluster, for example its load balancer.

Backup and restore require the `can_admin` entitlement on the server. The
`admin` relation grants this entitlement.

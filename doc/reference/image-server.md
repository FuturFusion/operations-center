# Incus image server

Operations Center can serve Incus images to Incus clusters. The images come
from image sources or from uploads. Incus reads them through a simplestreams
endpoint, like the public image server `images.linuxcontainers.org`.

Operations Center does not configure the Incus clusters to use the image
server. Add it as a remote to each Incus cluster that needs it, see
[use the image server in Incus](#use-the-image-server-in-incus).

The "Images" page below "Inventory" in the web UI is a different feature. It
lists the images on the Incus clusters, see [inventory](inventory.md).

## Incus images

An Incus image has these fields:

| Field          | Description                                          |
| :---           | :---                                                 |
| `name`         | Name in the format `os:release:architecture:variant` |
| `os`           | Operating system, for example `ubuntu`               |
| `release`      | Release, for example `24.04`                         |
| `arch`         | Architecture: `amd64`, `arm64`, `armhf` or `riscv64` |
| `variant`      | Variant, for example `default` or `cloud`            |
| `versions`     | The versions of the image and their files            |
| `aliases`      | Aliases that Incus users can use instead of the name |
| `description`  | Description of the image                             |
| `last_updated` | Time of the last change                              |

A version has a name that starts with a date in the format `yyyymmdd`, for
example `20261215_0712`. A version contains these files:

| File type      | Content                                                 |
| :---           | :---                                                    |
| `incus.tar.xz` | Metadata of the image                                   |
| `squashfs`     | Root file system of a container, in the squashfs format |
| `root.tar.xz`  | Root file system of a container, as tar archive         |
| `disk-kvm.img` | Disk of a virtual machine, in the qcow2 format          |

To list and show the images, run:

```shell
operations-center image incus list
operations-center image incus show <name>
```

To change the aliases and the description, run
`operations-center image incus edit <name>`. A refresh of the image source
can overwrite these changes.

To remove an image or a version, run:

```shell
operations-center image incus remove <name>
operations-center image incus remove-version <name> <version>
```

To download a file of an image, run:

```shell
operations-center image incus file <name> <version> <filename> <target-file>
```

## Upload an image

Upload a version of an image with its metadata tarball and its image files:

```shell
operations-center image incus add incus.tar.xz rootfs.squashfs
```

The metadata tarball is the `incus.tar.xz` file that `incus image export`
writes. It contains `metadata.yaml`, which sets the name and the version of
the image. Operations Center detects the type of each file from its content.

Without a metadata tarball, give the properties of the image as flags.
Operations Center then creates the metadata itself:

```shell
operations-center image incus add rootfs.squashfs disk.qcow2 \
  --os myos --release 1.0 --arch amd64 --image-version 20261215
```

`--os`, `--arch` and `--image-version` are required in this case. `--release`
defaults to `current` and `--variant` defaults to `default`.

Operations Center rejects a version that already exists. A new image gets the
alias `os/release/variant`.

## Image sources

An image source is a simplestreams server, for example
`https://images.linuxcontainers.org`. Operations Center copies the images of
the source that match the filter of the source. There are no predefined image
sources.

| Field               | Description                           |
| :---                | :---                                  |
| `name`              | Name of the image source              |
| `url`               | URL of the simplestreams server       |
| `filter_expression` | Filter that selects the files to copy |
| `last_updated`      | Time of the last change               |

To add an image source, run:

```shell
operations-center image incus source add <name> <url> --filter '<expression>'
```

The filter is required. It runs for each file and must return `true` or
`false`. To copy all images, use `true`. The filter has these fields:
`name`, `operating_system`, `release`, `architecture`, `variant`, `version`,
`filename`, `file_type` and `size`. For example, to copy the Debian 13
containers for `amd64`:

```text
operating_system == "Debian" && release == "trixie" && architecture == "amd64" && file_type == "squashfs"
```

See [filters](filters.md) for the syntax.

Operations Center refreshes all image sources every 6 hours. To refresh a
source now, run:

```shell
operations-center image incus source refresh <name>
```

A refresh makes the copy match the source:

* It downloads the new files that match the filter. It checks the SHA-256
  checksum of each file.
* It removes the images and the files that the source no longer lists or that
  the filter no longer selects.
* It does not download a file if less than 10% of the disk space stay free.
* It stops a request if the source sends no data for one minute.
* It does not list a file if the download failed. The next refresh downloads
  the file again.

If the refresh of a source fails, Operations Center continues with the other
sources. It creates a [warning](warning.md) of the type `Update refresh failed`
with one message for each failed source. After a source recovers, the next
complete refresh of all sources removes its message.

Removing an image source also removes all images of the source.

## Storage

One member of an [Operations Center cluster](high-availability.md) stores all
versions of an image. This is the member that received the upload or that ran
the refresh. Requests for the files are forwarded to this member. To move the
files to another member, use `operations-center cluster members move-files`.

## Use the image server in Incus

The simplestreams endpoint is `https://<address>/incus-images`. `<address>` is
the `address` [network setting](settings.md#network-settings). The endpoint
needs no authentication. It lists all images.

To add the image server as a remote in Incus, run this on the Incus cluster:

```shell
incus remote add operations-center-images https://<address>/incus-images --protocol simplestreams
```

The Incus servers must trust the server certificate of Operations Center. If
the certificate comes from a private CA, add the root CA certificate to
`custom_ca_certs` in the security configuration of each Hypervisor OS server.

Incus caches the image lists of a simplestreams remote for up to one hour. A
new image can take this long to appear in Incus.

## API and permissions

| Endpoint                                    | Description                                 |
| :---                                        | :---                                        |
| `/1.0/images/incus`                         | List and upload images                      |
| `/1.0/images/incus/{name}`                  | Show, change and remove an image            |
| `/1.0/images/incus/{name}/{version}`        | Remove a version                            |
| `/1.0/images/incus/sources`                 | List and add image sources                  |
| `/1.0/images/incus/sources/{name}`          | Show, change and remove an image source     |
| `/1.0/images/incus/sources/{name}/:refresh` | Refresh an image source                     |
| `/incus-images/streams/v1/`                 | Simplestreams index, without authentication |

With OpenFGA, reading images and sources requires `can_view`. Uploading and
changing requires `can_edit`. Adding a source requires `can_create`. Removing
requires `can_delete`. See [authentication](authentication.md).

In the web UI, the "Images" page has the tabs "Images" and "Sources".

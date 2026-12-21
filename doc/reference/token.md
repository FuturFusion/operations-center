# Provisioning token

A token registers new Hypervisor OS servers with Operations Center. An
administrator creates the token. Operations Center builds installation images
that contain the token. A server that is installed from such an image uses the
token to register itself with Operations Center.

A token has a limited number of uses and an expiry date. A server
registration uses the token once.

## Token fields

| Field            | CLI flag        | Default                  | Description                                                 |
| ---              | ---             | ---                      | ---                                                         |
| `uuid`           | -               | generated                | The token itself. Operations Center creates it.             |
| `uses_remaining` | `--uses`        | `1`                      | How many more servers can register with the token.          |
| `expire_at`      | `--lifetime`    | 30 days (`720h`)         | When the token expires. The CLI flag takes a duration.      |
| `description`    | `--description` | empty                    | A free text description.                                    |
| `channel`        | `--channel`     | `server_default_channel` | The [update channel](channel.md) of the installation image. |

Operations Center assigns the token channel to each server that registers with
the token. A server registration scriptlet can change the channel. The default
comes from the `server_default_channel` [update setting](settings.md#update-settings).

Create a token:

```shell
operations-center provisioning token add --uses 3 --description "Rack 4"
```

## Installation image

Download an installation image that contains the token:

```shell
operations-center provisioning token get-image <uuid> <target-file> [<seed.yaml>]
```

The command takes these flags:

* `--type`: `iso` (default) for a CD or a virtual media device, or `raw` for a
  USB flash drive.
* `--architecture`: `x86_64` (default) or `aarch64`.
* `--application`: the applications to install, for example `incus-lts-7.0` or
  `migration-manager`. The flag can be repeated. See
  [primary applications](#primary-applications).

The optional seed file has the format that is described in
[seed file](#seed-file). The image uses the newest update from the channel of
the token.

To download the same image more than once, store the seed in a
[token seed](#token-seed).

## Token seed

A token seed is a named seed configuration for a token. A token can have any
number of token seeds. A token seed has these fields:

* `name`: the name of the token seed. See [token seed name](#token-seed-name).
* `description`: a free text description.
* `public`: if `true`, anyone can download the installation images without
  authentication. See [public token seed](#public-token-seed).
* `seeds`: the seed configuration. See [seed file](#seed-file).

Create a token seed:

```shell
operations-center provisioning token seed add <token-uuid> <token-seed-name> <seed.yaml>
```

Download the installation image of a token seed:

```shell
operations-center provisioning token seed get-image <token-uuid> <token-seed-name> <target-file>
```

The command does not overwrite an existing target file.

This command takes the flags `--type` and `--architecture` too. The image uses
the newest update from the channel that `--channel` names. Without `--channel`,
the image uses the `updates_default_channel`
[update setting](settings.md#update-settings), not the channel of the token.

### Seed file

The seed file configures the installation, the network, the applications and
the application seeds of the server. The
[Hypervisor OS installation seed](https://docs.futurfusion.io/hypervisor-os/main/reference/seed/)
documentation describes the fields.

Operations Center rejects a seed file with unknown fields. It also rejects the
`incus` and the `update` seed, because Operations Center manages these two seeds
itself.

If the application list is empty, Operations Center installs its default
[primary application](#primary-applications). If the application version is
empty, Operations Center uses `"1"`. These defaults
apply when Operations Center builds an image or performs a factory reset. They
do not change the stored token seed.

The seed file has this structure:

```yaml
applications:
  version: "1"
  applications:
    - name: incus-lts-7.0
    - name: debug
# install:
# ...
# migration_manager:
# ...
network:
  interfaces:
    - name: enp5s0
      hwaddr: enp5s0
      required_for_online: both
      addresses:
      - dhcp4
      - dhcp6
      - slaac
# ...
# operations_center:
# ...
```

`hwaddr` selects the network interface. It accepts a media access control (MAC)
address or, as in this example, an interface name.

### Primary applications

The primary applications that Operations Center can deploy depend on the
operating system that Operations Center runs on:

* On Hypervisor OS: `incus-lts-7.0` (default), `migration-manager` and
  `operations-center`. Hypervisor OS does not provide `incus`.
* On any other operating system, for example IncusOS: `incus` (default),
  `incus-lts-7.0`, `migration-manager` and `operations-center`.

Operations Center rejects a primary application that it cannot deploy. It
checks this when it creates or changes a token seed, when it builds an image
and when it runs a factory reset with a token seed. It does not change existing
token seeds. To use such a token seed again, change its primary application.

### Token seed name

The name of a token seed is unique for each token. The name is part of the URL
and of the file name of the installation images. For this reason, the name must
follow these rules:

* The name starts with a letter or a digit.
* The name contains only letters (`a` to `z`, `A` to `Z`), digits, `.`, `_`
  and `-`.
* The name has a maximum length of 63 characters.

A token seed created before these rules existed keeps its name. Rename such a
token seed before you update it.

Rename a token seed:

```shell
operations-center provisioning token seed rename <token-uuid> <token-seed-name> <new-name>
```

The URL of the installation images changes with the name.

### Change a token seed in use

A server deployment uses a token seed until the deployment is finished. During
this time, Operations Center rejects these operations on the token seed:

* An update that changes the seed configuration or the public setting. A change
  of the description is always accepted.
* A rename.
* A removal.

Wait for the server deployments to finish, or cancel them. To apply the
operation anyway, use the `--force` flag of the CLI or the `force` query
parameter of the REST API.

```{warning}
A forced operation can break the server deployments that use the token seed.
```

### Public token seed

A public token seed allows anyone with the URL to download its installation
images without authentication.

Operations Center caches the installation images of a token seed. Operations
Center removes the cached images when the token seed is renamed, removed or
changed from public to not public. It also removes them when the token is
removed. After such a change, the images are no longer available without
authentication.

## Access

Anyone who can read a token can register a server with it. A token seed can
contain secrets, for example a private key. For this reason, these requests
require the `can_edit` entitlement on the OpenFGA object
`server:operations-center`:

* Read tokens, their provider configuration and their token seeds.
* Build and download installation images.

The `operator` and the `admin` relations grant this entitlement.

Creating a token or a token seed requires the `can_create` entitlement. The
`admin` relation grants this entitlement. See
[relations and entitlements](authentication.md#relations-and-entitlements).

Anyone can download the installation images of a
[public token seed](#public-token-seed) without authentication.

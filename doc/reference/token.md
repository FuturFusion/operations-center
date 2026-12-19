# Token

Tokens are used to register new IncusOS servers with Operations Center. The
tokens are time bound by an expiration time and usage count limited by a
maximum usage count.

Tokens are created by an administrator in Operations Center.

Operations Center allows to then generated pre-seeded installation images
(ISO and raw) for easy bootstrapping of new IncusOS servers.
The newly installed IncusOS servers will then use the token to self-register
with Operations Center.

## Token Seed

For each token, zero to many named seed configurations can be created. A seed
configuration may contain seed configuration for installation, network settings,
applications to be installed as well as seed configuration for the applications
themselves.

The details about the installation seed is documented in
[IncusOS Installation Seed](https://linuxcontainers.org/incus-os/docs/main/reference/seed/).

The seed configuration is only accepted, if it exclusively contains fields,
which are part of the respective seed definition. Unknown fields are rejected.

The seed configuration for Incus (`incus.yaml`) and for updates
(`update.yaml`) is managed by Operations Center itself and is therefore
rejected, if provided as part of a seed configuration.

### Token Seed Name

The name of a token seed is unique for each token. The name is part of the URL
and of the file name of the pre-seeded installation images. For this reason,
the name must follow these rules:

- The name starts with a letter or a digit.
- The name only contains letters (`a` to `z`, `A` to `Z`), digits, `.`, `_`
  and `-`.
- The name has a maximum length of 63 characters.

A token seed created before these rules existed keeps its name. Such a token
seed must be renamed before it can be updated.

A token seed can be renamed:

```shell
operations-center provisioning token seed rename <token-uuid> <name> <new-name>
```

The URL of the pre-seeded installation images changes with the name.

### Changing a Token Seed in Use

A server deployment uses a token seed until the deployment is finished. During
this time, Operations Center rejects the following operations on the token seed:

- Update, if the seed configuration or the public setting changes. A change of
  the description is always accepted.
- Rename.
- Remove.

Wait for the server deployments to finish or cancel them. Alternatively, use the
`--force` flag of the command line client or the `force` query parameter of the
REST API to apply the operation anyway.

```{warning}
A forced operation can break the server deployments, which use the token seed.
```

### Seed Configuration (`pre-seed.yaml`)

When generating an image or using a named token seed for a factory reset,
Operations Center defaults an empty application list to its default
application. It defaults an empty applications version to `"1"` and preserves a
non-empty application list. These defaults do not change the stored token seed.

The primary applications, that Operations Center can deploy, depend on the
operating system of Operations Center:

- On HypervisorOS: `incus-lts-7.0` (default), `migration-manager` and
  `operations-center`. HypervisorOS does not provide `incus`.
- On every other operating system, for example IncusOS: `incus` (default),
  `incus-lts-7.0`, `migration-manager` and `operations-center`.

Operations Center rejects a primary application, that it can not deploy. It
checks this when it creates or updates a token seed, when it generates an image
and when it runs a factory reset with a token seed. Existing token seeds are not
changed. To use such a token seed again, change its primary application.

The seed configuration has the following structure:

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

### Public Token Seed

A token seed configuration can be made **public**, which allows fetching of
pre-seeded installation images without authentication.

Operations Center caches the pre-seeded installation images of a token seed.
Operations Center removes these cached images, when the token seed is renamed,
removed or changed from public to not public, or when the token is removed.
After such a change, the images are no longer available without authentication.

## Access

Anyone who can read a token can register a server with it. For this reason,
reading tokens, their provider configuration, their seeds and their images
requires the `can_edit` entitlement on the server. The `operator` and the
`admin` relations grant this entitlement.

Creating a token, a token seed or an installation image requires the
`can_create` entitlement on the server. The `admin` relation grants this
entitlement.

The image of a [public token seed](#public-token-seed) can be downloaded without
authentication.

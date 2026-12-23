# Filters

Operations Center uses [expr-lang](https://expr-lang.org/) expressions as
filters. A filter is an expression that returns `true` or `false`. Operations
Center keeps the items for which the filter returns `true`. An expression that
does not return a boolean value is an error.

You can use filters in these places:

* [Inventory lists](#inventory-filters): `operations-center inventory <kind> list --filter`
* [Inventory query](#inventory-query-filters): `operations-center inventory query --filter`
* [Hypervisor OS servers and clusters](#server-and-cluster-filters):
  `operations-center provisioning server list --filter` and
  `operations-center provisioning cluster list --filter`
* [Updates and update files](#update-filters): the update settings
  `filter_expression` and `file_filter_expression`
* [Incus images](#incus-image-filters): the filter expression of an image
  source

The expressions use a syntax like Go with some operators that are easier to
read, for example `and`, `or`, `not` and `in`. The
[expr-lang language definition](https://expr-lang.org/docs/language-definition)
describes all operators and functions.

```{note}
A filter expression can be at most 4096 bytes long. Brackets can be nested at
most 32 levels deep. Operations Center rejects longer or deeper expressions.
```

A filter expression for servers, instances, profiles or the inventory query
cannot test a secret value. For every caller, Operations Center evaluates the
expression on a copy of the data without the secret values. See
[secret values](settings.md#secret-values) for the list of secret values.

## Functions

Operations Center adds these functions to the expr-lang functions:

* `toFloat64(value)`: converts a number of any type to a floating point
  number. Use it to compare numbers of different types. For a value that is
  not a number, it returns `0`. All filters have this function.
* `applies_to_architecture(architecture, "<arch>", ...)`: returns `true` if the
  architecture is one of the given architectures or if it is empty. Only the
  file filter of updates has this function.

## Field names

The field names in a filter are not always the same as the field names in the
JSON or YAML output. The sections below list the field names for each filter.

## Inventory filters

An inventory filter can use these fields. The column *Kinds* uses the kind
names of [`inventory query`](inventory.md#inventory-objects).

| Field               | Kinds                                                       | Description                                         |
| ---                 | ---                                                         | ---                                                 |
| `uuid`              | all                                                         | The unique identifier of the object                 |
| `cluster`           | all                                                         | The name of the cluster                             |
| `name`              | all                                                         | The name of the object                              |
| `project`           | all except `network_integration`, `project`, `storage_pool` | The name of the project. JSON: `project_name`       |
| `server`            | `instance`, `storage_bucket`, `storage_volume`              | The name of the server                              |
| `network_name`      | `network_forward`, `network_load_balancer`, `network_peer`  | The name of the parent network. JSON: `parent_name` |
| `storage_pool_name` | `storage_bucket`, `storage_volume`                          | The name of the storage pool. JSON: `parent_name`   |
| `type`              | `storage_volume`                                            | The type of the storage volume                      |
| `object`            | all                                                         | The object as the Incus API returns it              |
| `last_updated`      | all                                                         | When Operations Center last updated the object      |

The fields below `object` have the same names as in the Incus API, for example
`object.config` or `object.used_by`.

| Expression                                          | Kind    | Description                                                                            |
| :---                                                | :---    | :---                                                                                   |
| `name != "incusbr0" and name != "meshbr0"`          | network | All networks except the automatically created networks `incusbr0` and `meshbr0`        |
| `object.config["ipv4.address"] == "10.115.25.1/24"` | network | All networks with the IPv4 address `10.115.25.1/24`                                    |
| `"/1.0/profiles/default" in object.used_by`         | network | All networks that the `default` profile uses                                           |

To see the fields of `object` for a kind, run:

```shell
operations-center inventory <kind> list -f json | jq -r 'first | .object | keys | sort | .[]'
```

## Inventory query filters

A filter of `operations-center inventory query` can use these fields:

| Field          | Description                                                            |
| ---            | ---                                                                    |
| `kind`         | The kind of the object, for example `instance` or `storage_volume`     |
| `cluster_name` | The name of the cluster                                                |
| `server_name`  | The name of the server                                                 |
| `project_name` | The name of the project                                                |
| `parent_name`  | The name of the parent object, for example the network or storage pool |
| `name`         | The name of the object                                                 |
| `object`       | The object as the Incus API returns it                                 |

For example, `kind == "instance" and object.status == "Running"` selects all
running instances.

## Server and cluster filters

A server filter can use the fields of the server. Most names are the same as
in the JSON output. These names differ:

| Filter field | JSON field      |
| ---          | ---             |
| `type`       | `server_type`   |
| `status`     | `server_status` |

For example, `status == "ready" and type == "incus"` selects all ready Incus
servers.

A cluster filter can use the fields of the cluster. The names are the same as
in the JSON output, for example `name`, `status`, `channel` and `properties`.

## Update filters

The update filters select the updates and the update files that Operations
Center downloads. If a filter is empty, Operations Center does not filter.

| Expression                                        | Description                                              |
| :---                                              | :---                                                     |
| `"stable" in upstream_channels`                   | Only download updates from the upstream `stable` channel |
| `applies_to_architecture(architecture, "x86_64")` | Only download update files for the `x86_64` architecture |

The [update](update.md#filters) page lists the fields of both update filters.

## Incus image filters

The filter expression of an image source selects the files of the images,
Operations Center fetches from the image source. The filter expression is
evaluated for each file. A file is fetched, if the expression returns `true`.
See [Incus image server](image-server.md#filtering) for the available properties.

| Expression                                                              | Description                                                      |
| :---                                                                    | :---                                                             |
| `true`                                                                  | Fetch all images of the image source                             |
| `architecture == "amd64"`                                               | Only fetch images for the `amd64` architecture                   |
| `architecture == "amd64" and file_type in ["incus.tar.xz", "squashfs"]` | Only fetch the files for containers on the `amd64` architecture  |
| `lower(operating_system) == "debian" and release == "trixie"`           | Only fetch the images of Debian `trixie`                         |
| `variant == "cloud"`                                                    | Only fetch the `cloud` variant of the images                     |
| `size < 1024 * 1024 * 1024`                                             | Only fetch files smaller than 1 GiB                              |

```{note}
An image source does not accept an empty filter expression. Use `true` to
fetch all images. For updates, an empty filter expression has the same effect
as `true`.
```

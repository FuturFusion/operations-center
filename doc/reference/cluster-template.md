# Cluster template

A cluster template is a reusable cluster configuration with variables. Use it
to create several clusters with a similar configuration. For each cluster, you
provide only the values that differ.

A cluster template has these parts:

| Part                                                                      | JSON field                    | CLI flag                          |
| ---                                                                       | ---                           | ---                               |
| [Service configuration template](#service-configuration-template)         | `service_config_template`     | `--services-config`, `-c`         |
| [Application configuration template](#application-configuration-template) | `application_config_template` | `--application-seed-config`, `-a` |
| [Variable definitions](#variable-definitions)                             | `variables`                   | `--variables`                     |

A cluster template also has a `name` and a `description`.

## Variables

A variable in a template has the format `@VARIABLE_NAME@`. The name contains
only letters, digits and underscores. In the variable definitions, write the
name without the `@` characters.

Operations Center checks the cluster template when you create or change it:

* Each variable in the templates must have a definition.
* Each variable definition must be used in at least one template.

Operations Center replaces each variable with its value as plain text. It does
not support conditions or other logic. Make sure that the result is a valid
configuration file. For example, put a string value in double quotes in the
template if the value can contain special characters.

## Service configuration template

A service configuration template has the same structure as a
[service configuration](cluster.md#service-configuration). It can contain
variables.

## Application configuration template

An application configuration template has the same structure as an
[application configuration](cluster.md#application-configuration). It can
contain variables.

## Variable definitions

The variable definition file is a YAML file. Each variable is a top-level key.
Each variable has a `description` and an optional `default`:

```yaml
CLUSTER_TITLE:
  description: Title of the cluster in the web UI
  default: Incus cluster
STORAGE_TARGET:
  description: Address of the NVMe target
```

A variable without a `default`, or with an empty `default`, is required. In
this example, `STORAGE_TARGET` is required.

## Manage cluster templates

Create a cluster template:

```shell
operations-center provisioning cluster-template add <name> --services-config <file> --application-seed-config <file> --variables <file>
```

The commands `edit`, `rename`, `remove`, `show` and `list` of
`operations-center provisioning cluster-template` manage existing cluster
templates.

## Use a cluster template

Use a cluster template to [create a
cluster](cluster.md#create-a-cluster-from-a-template). You provide a file with
the values of the variables. Operations Center checks that the file has a value
for each required variable. For a variable without a value, Operations Center
uses the default.

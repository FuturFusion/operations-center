# CLI

The `operations-center` command line interface (CLI) manages Operations Center
through its [REST API](api.md). See
[access Operations Center](../getting-started/access.md) for how to install the
CLI and connect it to Operations Center.

Every command has a `--help` flag. It shows the arguments, the flags and often
an example.

## Commands

| Command                            | Purpose                                                                                                                                                                                |
| :---                               | :---                                                                                                                                                                                   |
| `operations-center remote`         | Manage the remotes of the CLI, see [remotes](#remotes)                                                                                                                                 |
| `operations-center provisioning`   | Manage [servers](server.md), [provisioning tokens](token.md), [clusters](cluster.md), [cluster templates](cluster-template.md), [updates](update.md) and [update channels](channel.md) |
| `operations-center inventory`      | Read the [inventory](inventory.md) of the Incus clusters                                                                                                                               |
| `operations-center image`          | Manage the Incus images of the [Incus image server](image-server.md)                                                                                                                   |
| `operations-center warning`        | Show and acknowledge [warnings](warning.md)                                                                                                                                            |
| `operations-center support-bundle` | Create a [support bundle](support-bundle.md) for a cluster, a project, an instance or a server                                                                                         |
| `operations-center system`         | Show and change the [settings](settings.md) and the server certificate                                                                                                                 |
| `operations-center cluster`        | Manage the [Operations Center cluster](high-availability.md)                                                                                                                           |
| `operations-center admin`          | Manage the [Operations Center host](operations-center-host.md) and debug Operations Center                                                                                             |
| `operations-center query`          | Send a request to any endpoint of the REST API                                                                                                                                         |

The second level names the object, for example
`operations-center provisioning server`. The third level names the action:

| Action   | Description                    |
| :---     | :---                           |
| `list`   | List the objects               |
| `show`   | Show the details of one object |
| `add`    | Create an object               |
| `edit`   | Change an object               |
| `rename` | Rename an object               |
| `remove` | Remove an object               |

## Global flags

| Flag              | Description                                             |
| :---              | :---                                                    |
| `--force-local`   | Use the local Unix socket instead of the default remote |
| `--quiet`, `-q`   | Do not show progress information                        |
| `--verbose`, `-v` | Show all information messages                           |
| `--debug`         | Show all debug messages                                 |
| `--version`       | Show the version of the CLI                             |
| `--help`, `-h`    | Show the help of a command                              |

## Remotes

A remote is an Operations Center that the CLI connects to. The CLI sends each
command to the default remote. To manage the remotes, run:

```shell
operations-center remote add <name> <url> [--auth-type tls|oidc]
operations-center remote list
operations-center remote switch <name>
operations-center remote remove <name>
```

Without a default remote, the CLI uses the local Unix socket. The name `local`
is reserved for the Unix socket. With `--force-local`, the CLI uses the Unix
socket even if a default remote is set. The `remote` commands always work on
the local configuration of the CLI.

## Output format

`list` commands have a `--format` flag. The values are `table` (default),
`csv`, `json`, `yaml` and `compact`. Add `,noheader` to hide the header, or
`,header` to show it, for example `csv,header`.

Most `list` commands also accept `--filter` with a filter expression. See
[filters](filters.md).

## Edit objects

An `edit` command opens the object as YAML in a text editor. The CLI uses the
editor in the `VISUAL` or `EDITOR` environment variable. Without these
variables, it tries `editor`, `vi`, `emacs` and `nano`.

If the standard input is not a terminal, an `edit` command reads the new YAML
from the standard input. The input uses the same YAML format as the editor.
Use this in scripts:

```shell
operations-center provisioning channel edit stable < channel.yaml
```

## Raw API requests

`operations-center query` sends a request to any API endpoint and prints the
response. It uses the remote and the authentication of the CLI:

```shell
operations-center query /1.0
operations-center query /1.0/provisioning/servers
```

Use `-X` to set the HTTP method and `-d` to send a request body. The path
cannot contain query parameters.

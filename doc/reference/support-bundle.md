# Support bundle

A support bundle is a zip archive with diagnostic data. Create one when you
report a problem, so the support team gets the data it needs. A support bundle
covers one of these resources:

* a cluster
* a project in a cluster
* an instance in a project of a cluster
* a Hypervisor OS server

## Content of a support bundle

Operations Center collects the data live from Incus and Hypervisor OS. If it
cannot collect a part of the data, for example because a server is not
reachable, it adds a file with the suffix `.error.txt` instead. This file holds
the error. The bundle still contains the rest of the data.

The archive contains one directory with the name of the bundle. This directory
contains the following files:

| Path                              | Content                                                                                             |
| :---                              | :---                                                                                                |
| `manifest.json`                   | Request, version of Operations Center, time of creation and the status of every part                |
| `operations-center/`              | Version of Operations Center and its records of the cluster and the servers                         |
| `cluster/`                        | Incus server information, cluster, cluster members with their state and warnings                    |
| `cluster/*.json`                  | Projects, profiles, networks, network ACLs, storage pools and volumes, images and instances         |
| `projects/<project>/`             | Project, its state, instances, profiles, networks, storage volumes and images                       |
| `instances/<project>/<instance>/` | Instance, snapshots, attached storage volumes and networks, instance logs and console log           |
| `servers/<server>/incus/`         | Incus server information and resources of the server                                                |
| `servers/<server>/os/`            | Hypervisor OS version, system configuration, system state and the installed applications            |
| `servers/<server>/os/debug/`      | Journal of the current boot, kernel modules, processes and the logs of the Incus application        |

A cluster or a server that does not run Incus has no `cluster/` and no
`servers/<server>/incus/` directory, and no logs of the Incus application.

The content depends on the resource:

* **Cluster**: the cluster summary, the complete environment of the cluster and
  the data of all servers of the cluster.
* **Project**: the cluster summary, the resources of the project and the data of
  the servers that host the instances of the project.
* **Instance**: the cluster summary, the instance and the data of the server
  that hosts the instance.
* **Server**: the data of the server. If the server is a cluster member, the
  bundle also contains the cluster summary.

The journal contains at most the latest 5000 entries of the current boot.

```{note}
Operations Center replaces secrets in the configuration with `[REDACTED]`, for
example passwords, tokens, private keys, recovery keys and `cloud-init` user
data. In the journal, it replaces only private keys. It does not change the
process list and the logs. The journal, the process list and the logs can still
contain sensitive data. Review a support bundle before you share it.
```

## Create a support bundle

Create a support bundle with the CLI:

```shell
operations-center support-bundle cluster <cluster>
operations-center support-bundle project <cluster> <project>
operations-center support-bundle instance <cluster> <instance> [--project <project>]
operations-center support-bundle server <server>
```

The CLI writes the bundle to the file given with `--output`. Without
`--output`, it writes the bundle to the current directory. The file name
contains the resource and the time of creation, for example
`support-bundle-cluster-cluster01-20261216T093000Z.zip`.

In the web UI, use the support bundle action of a cluster, a server, a project
or an instance.

The collection can take several minutes, in particular for a cluster with many
servers. It stops after 10 minutes. The manifest then notes the timeout, and
the parts that were not collected contain an error.

Creating a support bundle requires the `can_debug` entitlement on the OpenFGA
object `server:operations-center`. The `admin` relation grants this
entitlement. See [relations and entitlements](authentication.md#relations-and-entitlements).

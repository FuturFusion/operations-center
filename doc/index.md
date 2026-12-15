# Operations Center

Operations Center manages a fleet of Hypervisor OS servers and the Incus
clusters that run on them. It has these main roles:

* It is the registration point for all Hypervisor OS servers.
* It deploys Hypervisor OS on new servers, from an installation image or
  automatically through the BMC (baseboard management controller) of the
  server.
* It creates Incus clusters from registered servers.
* It tracks updates and rolls them out to all servers.
* It collects an inventory of the Incus resources of all clusters, for example
  instances, networks and storage volumes.
* It serves Incus images to the clusters.

Administrators use the inventory to find out where a workload runs and which
resources a cluster uses.

Operations Center runs as a service on Hypervisor OS. It provides a REST API.
You use it with the `operations-center` command line interface (CLI) or with
the web UI. You can run two or more Operations Center instances as an
Operations Center cluster for high availability.

```{note}
Hypervisor OS is the commercial variant of IncusOS. For open source use of
Operations Center, you can use
[IncusOS](https://linuxcontainers.org/incus-os/docs/main/) wherever this
documentation says Hypervisor OS. See the [glossary](reference/glossary.md).
```

## Where to start

* Check the [requirements](getting-started/requirements.md) and learn how to
  [access Operations Center](getting-started/access.md).
* Follow the [tutorials](tutorials.md) to deploy servers and create a cluster.
* Look up the details of each resource in the [reference](reference.md).
* Look up terms in the [glossary](reference/glossary.md).

```{toctree}
:hidden:
:titlesonly:

self
Getting started </getting-started>
Tutorials </tutorials>
Reference </reference>
Contributing </contributing>
Development </development>
```

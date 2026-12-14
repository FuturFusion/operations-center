# Operations Center

Operations Center is your central overview of your Incus deployment.

It fulfills four main roles:

* Acts as the registration point for all servers running Hypervisor OS
* Handles update tracking and rollout across the entire cloud
* Provisions new Incus clusters
* Keeps track of resources across all clusters

Most cloud users will interact with the Operations Center to track their own
cloud usage and see what workloads they have on what cluster.

Operations Center runs as a service, exposing a REST API with both a
multi-platform command line tool as well as a web UI as clients.

Through that, the user can create provisioning tokens and pre-seeded Hypervisor OS
images (ISO and raw) for easy bootstrapping of new Hypervisor OS servers, which then
can be clustered together. Operations Center then takes care of providing
updates to the Hypervisor OS servers in the clusters it manages.
Furthermore, Operations Center provides an inventory view of all resources
across all clusters.

```{note}
Hypervisor OS is the commercial variant of IncusOS. For open source use of
Operations Center, you can use
[IncusOS](https://linuxcontainers.org/incus-os/docs/main/) wherever this
documentation says Hypervisor OS. See the [glossary](reference/glossary.md).
```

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

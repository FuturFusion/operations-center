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

Operations Center runs as a service on Hypervisor OS. It provides a REST API.
You use it with the `operations-center` command line interface (CLI) or with
the web UI. For high availability, you can run Operations Center as an
Operations Center cluster with two or more members.

Hypervisor OS is the commercial variant of
[IncusOS](https://linuxcontainers.org/incus-os/docs/main/). For open source
use of Operations Center, you can use IncusOS wherever the documentation says
Hypervisor OS.

## Documentation

The documentation is at
[`https://docs.futurfusion.io/operations-center/main/`](https://docs.futurfusion.io/operations-center/main/).

## Bug reports

You can file bug reports and feature requests at:
[`https://github.com/futurfusion/operations-center/issues/new`](https://github.com/futurfusion/operations-center/issues/new)

## Development

This repository includes all the sources used to build Operations Center.

The CI (continuous integration) pipeline runs for every pull request. In
addition, an end-to-end test runs every day. It tests the most complex API
endpoints, for example the full creation of a cluster. It also runs tests that
are too slow to run for every pull request.

[![Daily API tests](https://github.com/futurfusion/operations-center/actions/workflows/daily.yml/badge.svg)](https://github.com/futurfusion/operations-center/actions/workflows/daily.yml)

## Contributing

This repository is released under the terms of the Apache 2.0 license.

Fixes and new features are welcome. Read the
[contributing guidelines](https://docs.futurfusion.io/operations-center/main/contributing/)
first.

# Requirements

Operations Center runs as an application on Hypervisor OS. For open source
use, IncusOS works the same. See the [glossary](../reference/glossary.md).

## Hardware

* A Hypervisor OS server with an Intel or AMD (`x86_64`) or an ARM
  (`aarch64`) processor.

Operations Center itself needs few resources. Plan the disk size for the
updates that Operations Center stores and for the inventory. The
[tutorial](../tutorials/deploy-incusos-cluster.md) uses a virtual machine with
4 CPUs, 4 GiB of memory and a 50 GiB disk.

## Network

* The managed servers must reach Operations Center at its address. The default
  port is `8443`.
* Operations Center must reach each managed server and each cluster.
* Operations Center must reach the update source on the internet. In an
  air-gapped setup, you upload the updates to Operations Center manually.
* For automated deployment, Operations Center must reach the BMC (baseboard
  management controller) of each server. The BMC must reach Operations Center
  at its address to download the installation image.
* The members of an Operations Center cluster must reach each other at their
  cluster address.
* Clients (the CLI and web browsers) must reach Operations Center at its
  address.

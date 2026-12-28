# Glossary

This page defines the terms that the Operations Center documentation, the
command line interface (CLI), the web UI and the REST API use. Each concept has
one name. Use this name in all user-facing text.

Some identifiers in the CLI, the REST API or the configuration use a different
name for historical reasons. The entries list these identifiers, so you can map
the terms to the commands and fields.

## Products

**Operations Center**
: The service that registers servers, provisions clusters, rolls out updates
  and collects the inventory of all clusters. The command line client is
  `operations-center`. The daemon is `operations-centerd`.

**Hypervisor OS**
: The immutable operating system that runs on every server that Operations
  Center manages. Hypervisor OS is the commercial variant of IncusOS. It is
  provided by FuturFusion. See the
  [Hypervisor OS documentation](https://docs.futurfusion.io/hypervisor-os/main/).

**IncusOS**
: The open source operating system that Hypervisor OS is based on. Hypervisor
  OS and IncusOS are equivalent for Operations Center. For open source use of
  Operations Center, you can use IncusOS wherever the documentation says
  Hypervisor OS.

**Incus**
: The container and virtual machine manager that runs on top of Hypervisor OS.
  A cluster of servers that run Incus is an Incus cluster.

**Migration Manager**
: An application that runs on top of Hypervisor OS. It migrates workloads from
  other platforms to Incus.

**web UI**
: The browser interface of Operations Center. The daemon serves it at
  `https://<address>/ui/`.

## Servers and clusters

**server**
: A physical or virtual machine that runs Hypervisor OS and is registered with
  Operations Center.

**server type**
: The primary application that runs on a server: `incus`, `incus-lts-7.0`,
  `migration-manager` or `operations-center`. The REST API field is
  `server_type`. The filter field is `type`.

**server status**
: The state of a server, for example `pending`, `ready` or `offline`. The REST
  API field is `server_status`. The filter field is `status`.

**status detail**
: Additional information about the server status, for example `updating` or
  `evacuating`. The REST API field is `server_status_detail`.

**cluster**
: A group of servers that Operations Center created and manages as one Incus
  cluster or one Migration Manager cluster. The CLI command is
  `operations-center provisioning cluster`.

**cluster template**
: A reusable definition for the service configuration and the application
  configuration of a new cluster. It contains variables. The CLI command is
  `operations-center provisioning cluster-template`.

**service configuration**
: The configuration of the Hypervisor OS services of the servers, for example
  networking or storage services. Operations Center applies it before it
  creates the cluster. The CLI flag is `--services-config`. The REST API field
  is `services_config`.

**application configuration**
: The configuration of the application, for example Incus, after the cluster
  is created. Operations Center applies it with OpenTofu. The CLI flag is
  `--application-seed-config`. The REST API field is
  `application_seed_config`.

**variable values file**
: A YAML file with the values for the variables of a cluster template. The CLI
  flag is `--cluster-template-variables`.

**cluster artifact**
: A file that Operations Center creates for a cluster, for example the
  OpenTofu configuration of the cluster.

**bulk update**
: A configuration change that Operations Center applies to all servers of a
  cluster in one operation. The CLI command is
  `operations-center provisioning cluster bulk-update`.

**rolling update**
: An update of all servers of a cluster, one server after the other. The
  cluster keeps running during the update.

**resync**
: Read the current data of a server, the inventory of a cluster or one
  inventory object now, without waiting for the next periodic update. The CLI
  command is `resync`, for example
  `operations-center provisioning cluster resync`.

**factory reset**
: Reset a server to the state after the installation. Hypervisor OS deletes
  all data on the server. The server then registers again with a provisioning
  token. The CLI command is `factory-reset`.

## Provisioning

**provisioning token**
: A token that allows a new server to register with Operations Center. It
  limits the number of registrations and has an expiry date. The short form is
  "token". The CLI command is `operations-center provisioning token`.

**token seed**
: A named set of installation settings that is stored with a provisioning
  token. Operations Center uses it to build installation images. The CLI
  command is `operations-center provisioning token seed`. The REST API field
  is `seeds`.

**seed file**
: A YAML file with installation settings. You pass it to the CLI, for example
  as the `<seed.yaml>` argument.

**seed**
: A configuration file in an installation image. Hypervisor OS reads it at
  the first start. For example, the `operations-center` seed sets the first
  trusted client certificate. A token seed contains seeds.

**installation image**
: A Hypervisor OS image that contains a provisioning token and a token seed.
  A new server boots from it to install Hypervisor OS and to register with
  Operations Center. The image types are `iso` and `raw`. A raw image is
  written to a USB stick or a disk.

**pre-register**
: Create a server record before the server is installed. Operations Center
  then deploys the server through its BMC.

**BMC**
: Baseboard management controller. A controller on the server hardware that
  allows Operations Center to control the power, the BIOS settings and the
  virtual media of a server. Operations Center uses the Redfish API to talk to
  the BMC.

**automated deployment**
: The installation of Hypervisor OS on a pre-registered server through its
  BMC, without manual steps.

**BIOS profile**
: A set of BIOS settings for a server model. Operations Center applies it
  during an automated deployment.

## Updates

**update**
: A release of Hypervisor OS and its applications. Operations Center
  downloads updates from the update source and provides them to the servers.

**update file**
: One file of an update, for example the image of an application.

**update channel**
: A named set of updates, for example `stable`. A server receives the updates
  of its update channel. The short form is "channel". The CLI command is
  `operations-center provisioning channel`.

**upstream channel**
: The channel of the update source that an update comes from. It is different
  from the update channel in Operations Center.

**update source**
: The server that Operations Center downloads updates from. The setting is
  `updates.source`.

**update filter**
: An expression that selects the updates that Operations Center downloads. The
  setting is `updates.filter_expression`.

**file filter**
: An expression that selects the update files that Operations Center
  downloads. The setting is `updates.file_filter_expression`.

**air-gapped**
: A setup without a network connection to the internet. In an air-gapped
  setup, you upload updates to Operations Center manually.

## Inventory and images

**inventory**
: The read-only collection of the Incus resources of all clusters, for
  example instances, networks and storage volumes. Operations Center reads
  them from the clusters.

**inventory object**
: One entry in the inventory, for example one instance. The type of an
  inventory object is its kind, for example `instance` or `network_acl`. The
  metric is `operations_center_inventory_resources`.

**Incus image server**
: A feature of Operations Center that provides Incus images to Incus clusters
  in the simplestreams format.

**Incus image**
: An image of a container or a virtual machine that the Incus image server
  provides.

**image source**
: An external image server that the Incus image server copies images from.

## Operations Center itself

**Operations Center host**
: The Hypervisor OS server that runs Operations Center. It is listed as a
  server of the type `operations-center`.

**Operations Center cluster**
: Two or more Operations Center instances that work together for high
  availability. The CLI command is `operations-center cluster`. The UI calls
  this page "Operations Center cluster".

**member**
: One Operations Center instance in an Operations Center cluster.

**file set**
: The files of one update, one Incus image or one cluster artifact. In an
  Operations Center cluster, a single member stores each file set.

**standalone Operations Center**
: An Operations Center instance that is not part of an Operations Center
  cluster.

**join token**
: A token that allows a new member to join an Operations Center cluster. The
  CLI command is `operations-center cluster tokens`.

**leader**
: The member that runs the background tasks of the Operations Center cluster.

**warning**
: A message that Operations Center creates when a background task fails, for
  example an inventory update. You can acknowledge a warning.

**support bundle**
: A zip archive with diagnostic data of a cluster, a project, an instance or a
  server. The CLI command is `operations-center support-bundle`.

## Access and security

**remote**
: A connection from the CLI to an Operations Center. The CLI command is
  `operations-center remote`. The name `local` is the local Unix socket.

**trusted client certificate**
: A TLS client certificate that Operations Center accepts for authentication.
  The setting is `security.trusted_tls_client_cert_fingerprints`.

**OIDC**
: OpenID Connect. A protocol to log in with an external identity provider.

**OpenFGA**
: An authorization service. Operations Center uses it to decide what an
  authenticated user can do.

**ACME**
: Automatic Certificate Management Environment. A protocol to get and renew
  the TLS certificate of Operations Center automatically, for example from
  Let's Encrypt.

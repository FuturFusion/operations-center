# Deploy Operations Center and an Incus cluster

This tutorial shows how to:

1. Install Operations Center.
1. Install Hypervisor OS servers with an installation image from Operations
   Center.
1. Create an Incus cluster from these servers.

All servers run as virtual machines (VMs) in Incus.

```{note}
This tutorial uses IncusOS, because the IncusOS installation images are
publicly available. With Hypervisor OS, download the installation image for
Operations Center from the FuturFusion Customer Portal instead. See
[Downloading Hypervisor OS](https://docs.futurfusion.io/hypervisor-os/main/getting-started/download/).
All other steps are the same.
```

For more information about running IncusOS in Incus, see the
[IncusOS documentation](https://linuxcontainers.org/incus-os/docs/main/getting-started/installation/virtual-incus/).

## Prerequisites

You need:

* A working Incus installation.
* Enough resources for the VMs. Each VM uses 4 CPUs, 4 GiB of memory and a
  50 GiB disk. With one server, you need two VMs: one for Operations Center
  and one for the server. Add one VM for each additional server.
* An Incus client certificate. To create one, run
  `incus remote generate-certificate`.
* A recent version of the `operations-center` CLI. Download the version for
  your system from
  [GitHub releases](https://github.com/FuturFusion/operations-center/releases).

## Create a project (optional)

A separate project makes it easy to start over. See [Start over](#start-over).

```shell
incus project create tutorial-incusos-cluster
incus project switch tutorial-incusos-cluster

incus profile device add default eth0 nic network=incusbr0 name=eth0
incus profile device add default root disk pool=default path=/
```

## Get the Operations Center installation image

Show your client certificate. You add it to the installation image, so that
Operations Center trusts it.

```shell
incus remote get-client-certificate
```

`````{tabs}
````{group-tab} IncusOS image downloader

Open the [IncusOS image downloader](https://incusos-customizer.linuxcontainers.org/)
and configure the image:

* Image type: *ISO*
* Image usage: *Installation*
* Image architecture: according to your system's architecture
* Image application: *Operations Center*
* Do not select *Wipe the target drive* and *Automatic reboot after
  installation*.
* Select *Apply default configuration*.
* Paste your client certificate.
* Optional: use OpenID Connect (OIDC) authentication with
  [`https://sso.linuxcontainers.org`](https://sso.linuxcontainers.org).
* Leave the *Advanced settings* unchanged.

Click *Download* and save the image as `~/Downloads/IncusOS_OperationsCenter.iso`.

````

````{group-tab} Command line

Download the Operations Center installation image on the command line:

```shell
OPERATIONS_CENTER_SEED_FILE=$(mktemp --suffix=.json)
cat << EOF > "${OPERATIONS_CENTER_SEED_FILE}"
{
  "seeds": {
    "install": {
      "version": "1",
      "force_install": false,
      "force_reboot": false
    },
    "applications": {
      "version": "1",
      "applications": [
        {
          "name": "operations-center"
        }
      ]
    },
    "operations-center": {
      "version": "1",
      "trusted_client_certificates": [
        $(incus remote get-client-certificate | jq -Rs .)
      ]
    }
  },
  "type": "iso",
  "architecture": "x86_64"
}
EOF

IMAGES_RESP=$(curl -s -X POST -d @${OPERATIONS_CENTER_SEED_FILE} "https://incusos-customizer.linuxcontainers.org/1.0/images")
DOWNLOAD_PATH=$(echo ${IMAGES_RESP} | jq -r '.metadata.image')
curl -o ~/Downloads/IncusOS_OperationsCenter.iso --compressed "https://incusos-customizer.linuxcontainers.org${DOWNLOAD_PATH}"
```

Optional: add the OIDC client configuration to the `seeds.operations-center`
section:

```text
{
  "seeds": {
    ...
    "operations-center": {
      ...
      "preseed": {
        "system_security": {
          "oidc": {
            "claim": "preferred_username",
            "client_id": "<your_client_id>",
            "issuer": "https://sso.linuxcontainers.org",
            "scopes": "openid,offline_access"
          }
        }
      }
    }
  },
  ...
}
```

````

`````

## Install Operations Center

Import the image as a storage volume. Create the Operations Center VM and start
it:

```shell
incus storage volume import default ~/Downloads/IncusOS_OperationsCenter.iso IncusOS_OperationsCenter.iso --type=iso

incus init --empty --vm OperationsCenter \
  -c security.secureboot=false \
  -c limits.cpu=4 \
  -c limits.memory=4GiB \
  -d root,size=50GiB
incus config device add OperationsCenter vtpm tpm
incus config device add OperationsCenter boot-media disk pool=default source=IncusOS_OperationsCenter.iso boot.priority=10

incus start OperationsCenter --console
```

The VM first enrolls the Secure Boot keys. Then it shows this message:

```text
Enrolling secure boot keys from directory: \loader\keys\auto
Custom Secure Boot keys successfully enrolled, rebooting the system now!
```

Attach again to the console with:

```shell
incus console OperationsCenter
```

Wait until the first installation stage shows this message:

```text
IncusOS was successfully installed.
Please remove the install media to complete the installation.
```

Exit the console with `<ctrl>+a q`. If your terminal looks wrong afterward,
run `reset`.

Stop the VM, remove the installation image and start the VM again:

```shell
incus stop OperationsCenter
incus config device remove OperationsCenter boot-media
incus start OperationsCenter --console
```

Wait until Operations Center is installed. The console then shows this
message:

```text
System is ready
```

```{note}
The first boot can install an update. The VM then reboots automatically.
After the reboot, attach to the console again with
`incus console OperationsCenter`.
```

Note the IP address at the bottom of the screen.

Note the server certificate fingerprint from this log line. You compare it in
the next step.

```text
2025-12-02 13:24:43 INFO Application TLS certificate fingerprint fingerprint=d3e2f6e179f062b29e1243af9b3826c4b1dbeac303586c1243ef5119da05fa93 name=operations-center
```

Exit the console again with `<ctrl>+a q`.

## Access Operations Center

`````{tabs}
````{group-tab} CLI

Operations Center trusts the Incus client certificate that you added to the
installation image. Copy this certificate and its key to the configuration
directory of the `operations-center` CLI. Then add Operations Center as the
remote `tutorial-operations-center`.

Replace `<operations-center-ip>` with the IP address that you noted.

`remote add` asks you to confirm the server certificate fingerprint. Compare it
with the fingerprint that you noted.

```shell
mkdir -p ~/.config/operations-center
cp ~/.config/incus/client.* ~/.config/operations-center/
operations-center remote add tutorial-operations-center https://<operations-center-ip>:8443 --auth-type tls
operations-center remote switch tutorial-operations-center
```

````
````{group-tab} Web UI

If you added OIDC to the installation image, log in with OIDC. Otherwise, set
up certificate based authentication first. See
[Set up the web UI](./setup-operations-center-ui.md).

Open `https://<operations-center-ip>:8443` in your web browser. Replace
`<operations-center-ip>` with the IP address that you noted.

The web UI looks like this:

![Operations Center UI - Logged in](../images/tutorial-setup-operations-center-ui-logged-in.png)

````
`````

## Check the self-registration

Operations Center registers itself as a server when it starts for the first
time. Check that it is in the list of servers.

`````{tabs}
````{group-tab} CLI

```shell
operations-center provisioning server list
```

````
````{group-tab} Web UI

Navigate to *Servers*.

![Operations Center UI - Self Registration](../images/tutorial-deploy-incusos-cluster-operations-center-self-registration.png)

````
`````

## Wait for updates

Operations Center checks for updates and downloads them automatically. It
builds the installation images for the servers from these updates. Wait until
at least one update is downloaded before you continue.

`````{tabs}
````{group-tab} CLI

List the updates. Continue when at least one update has the status `ready`.

```shell
operations-center provisioning update list
```

````
````{group-tab} Web UI

Navigate to *Updates*.

![Operations Center UI - Updates](../images/tutorial-deploy-incusos-cluster-updates.png)

Continue when at least one update has the status `ready`.

````
`````

## Get the installation image for the servers

`````{tabs}
````{group-tab} CLI

Create a [provisioning token](../reference/token.md) for the servers. Then list
the tokens to get the UUID of the token:

```shell
operations-center provisioning token add --description "IncusOS Cluster Tutorial" --uses 20
operations-center provisioning token list
```

By default, IncusOS prefers IPv6. After the installation, Incus listens only on
the IPv6 address. To use IPv4 as well, create the seed file `pre-seed.yaml`
with a network configuration:

```yaml
network:
  version: "1"
  interfaces:
    - name: enp5s0
      hwaddr: enp5s0
      required_for_online: both
      addresses:
      - dhcp4
      - dhcp6
      - slaac
```

The seed file is optional. `hwaddr` selects the network interface. It
accepts a MAC address or, as in this example, an interface name.

```{note}
Operations Center manages the `incus` and `update` seeds itself. A seed file
must not contain them.

Operations Center adds the certificates from its
`security.trusted_tls_client_certificates` setting to the Incus seed of every
image. In this tutorial, this list is empty. The installation image of
Operations Center adds your client certificate only as a fingerprint to
`security.trusted_tls_client_cert_fingerprints`. Therefore, you add your client
certificate to the application configuration when you create the cluster.
```

Get the installation image. This can take a while:

```shell
operations-center provisioning token get-image <token-uuid> ~/Downloads/IncusOS.iso pre-seed.yaml --architecture x86_64 --type iso --application incus
```

````
````{group-tab} Web UI

Go to *Servers*, select the *Tokens* tab and click *Issue token*.

![Operations Center UI - Tokens](../images/tutorial-deploy-incusos-cluster-tokens.png)

Enter a description, set *Remaining uses* to `20` and click *Submit*.

![Operations Center UI - Issue Token](../images/tutorial-deploy-incusos-cluster-issue-token.png)

Click the download icon of the new token. In the *Download image* dialog:

* Select *ISO* as the image type.
* Select *Incus* as the *Application*.
* Optional: paste the network configuration from the CLI tab into
  *Network seed*. Leave out the first line `network:` and remove the
  indentation of the other lines.

Click *Download* and save the image as `~/Downloads/IncusOS.iso`.

![Operations Center UI - Download ISO](../images/tutorial-deploy-incusos-cluster-token-download-iso.png)

````
`````

## Install the servers

```{note}
For a cluster with more than one server, repeat these steps for each server.
Give each VM a unique name, for example `IncusOS01` and `IncusOS02`.
```

Import the image as a storage volume. Create the VM for the server and start
it:

```shell
incus storage volume import default ~/Downloads/IncusOS.iso IncusOS.iso --type=iso

incus init --empty --vm IncusOS \
  -c security.secureboot=false \
  -c limits.cpu=4 \
  -c limits.memory=4GiB \
  -d root,size=50GiB
incus config device add IncusOS vtpm tpm
incus config device add IncusOS boot-media disk pool=default source=IncusOS.iso boot.priority=10

incus start IncusOS --console
```

The VM first enrolls the Secure Boot keys. Then it shows this message:

```text
Enrolling secure boot keys from directory: \loader\keys\auto
Custom Secure Boot keys successfully enrolled, rebooting the system now!
```

Attach again to the console with:

```shell
incus console IncusOS
```

Wait until the first installation stage shows this message:

```text
IncusOS was successfully installed.
Please remove the install media to complete the installation.
```

Exit the console with `<ctrl>+a q`. If your terminal looks wrong afterward,
run `reset`.

Stop the VM, remove the installation image and start the VM again:

```shell
incus stop IncusOS
incus config device remove IncusOS boot-media
incus start IncusOS --console
```

Wait until IncusOS is installed. The console then shows this message:

```text
System is ready
```

```{note}
The first boot can install an update. The VM then reboots automatically.
After the reboot, attach to the console again with `incus console IncusOS`.
```

The server then registers with Operations Center.

## Rename the servers (optional)

The name of a server is its host name. If the host name is not set, the name is
the machine ID. In this tutorial, the servers therefore have random UUIDs as
names. Rename them, so you can identify them more easily.

`````{tabs}
````{group-tab} CLI

List the servers to get their current names:

```shell
operations-center provisioning server list
```

Rename the server from `<current-server-name>` to `IncusOS`:

```shell
operations-center provisioning server rename <current-server-name> IncusOS
```

````
````{group-tab} Web UI

Go to *Servers* and click the server. Select the *Configuration* tab, change
the *Name* and click *Rename*.

![Operations Center UI - Rename Server](../images/tutorial-deploy-incusos-cluster-rename-server.png)

````

`````

## Create the cluster

To connect to the [cluster](../reference/cluster.md) with Incus later, add your
client certificate to the application configuration. Run
`incus remote get-client-certificate` to show it.

```{note}
To get the indentation right, run
`incus remote get-client-certificate | sed 's/^/      /'` and paste the
output.
```

`````{tabs}
````{group-tab} CLI

Create the file `application-config.yaml`. Paste your client certificate and
check the indentation:

```yaml
certificates:
  - type: client
    name: my-client-cert
    description: "Client certificate for accessing the cluster"
    certificate: |-
      <paste your client certificate here>
config:
  core.https_address: ":8443"
```

Optional: for OIDC, add the OIDC settings to the same `config` section:

```yaml
config:
  core.https_address: ":8443"
  oidc.claim: "preferred_username"
  oidc.client.id: "<your_client_id>"
  oidc.issuer: "https://sso.linuxcontainers.org"
  oidc.scopes: "openid,offline_access"
```

The [servers](../reference/server.md) for the cluster must be registered and
have the status `ready`. Check this in the list of servers:

```shell
operations-center provisioning server list
```

Note the name and the connection URL of each server. The list shows them in
the columns *Name* and *Connection URL*.

```{note}
For more than one server, repeat the flag `--server-names` (short `-s`) for
each server.
```

The cluster name is `tutorial-incusos-cluster`. Use the connection URL of the
first server as the `<connection-url>` of the cluster.

```{note}
In production, use DNS round robin or a load balancer, so that clients reach
the cluster through all servers.
```

```shell
operations-center provisioning cluster add tutorial-incusos-cluster <connection-url> --server-names <server-name> --application-seed-config application-config.yaml
```

Check the existence of the newly created cluster with:

```shell
operations-center provisioning cluster list
```

Show the cluster and note its certificate fingerprint:

```shell
operations-center provisioning cluster show tutorial-incusos-cluster
```

````
````{group-tab} Web UI

Go to *Clusters* and click *Create cluster*. Select the *From configuration* tab.

![Operations Center UI - Clusters](../images/tutorial-deploy-incusos-cluster-clusters.png)

Fill in the form:

* *Name*: `tutorial-incusos-cluster`
* *Description* and *Properties*: leave empty.
* *Connection URL*: the connection URL of the first server.
* *Channel*: leave the default.
* *Server type*: *Incus*
* *Servers*: select all servers that you installed.
* *Service configuration*: leave empty.
* *Application configuration*: paste the content of `application-config.yaml`
  from the CLI tab. Check that it is valid YAML.

![Operations Center UI - Create Cluster](../images/tutorial-deploy-incusos-cluster-create-cluster.png)

Click *Create*. The new cluster appears in the list.

Click the cluster and note its certificate fingerprint.

````
`````

```{note}
If the cluster creation fails, run
`operations-center provisioning cluster factory-reset tutorial-incusos-cluster`.
This command removes the cluster from Operations Center and resets all its
servers to the factory state. All data on the servers is deleted. The command
optionally accepts a token and the name of a token seed for the new installation.

Then wait until all servers are registered again and have the status `ready`.
Check this with `operations-center provisioning server list`.
```

```{note}
This tutorial uses a minimal
[application configuration](../reference/cluster.md#application-configuration)
and no [service configuration](../reference/cluster.md#service-configuration).
For a production setup, review the options of both.
```

## Access the cluster

Add the cluster as a remote to Incus. `incus remote add` asks you to confirm the
certificate fingerprint. Compare it with the fingerprint that you noted.

```shell
incus remote add tutorial-incusos-cluster <connection-url> --auth-type tls
incus remote switch tutorial-incusos-cluster
```

Test the connection to Incus:

```shell
incus cluster list
```

The cluster already trusts your client certificate through the application
configuration. To use the Incus web UI, import the certificate into your web
browser. See [Set up the web UI](./setup-operations-center-ui.md#certificate-based-authentication).
Then open the connection URL of the cluster in your web browser.

## Get the OpenTofu configuration

To manage the cluster with [OpenTofu](https://opentofu.org/) or
[Terraform](https://developer.hashicorp.com/terraform), download the
`terraform-configuration` cluster artifact:

```shell
operations-center provisioning cluster artifact archive tutorial-incusos-cluster terraform-configuration ~/Downloads/tutorial-incusos-cluster-terraform.zip
```

Extract the archive, for example to
`~/Downloads/tutorial-incusos-cluster-terraform`. Then use `tofu` or
`terraform` in this directory:

```shell
mkdir -p ~/Downloads/tutorial-incusos-cluster-terraform
unzip ~/Downloads/tutorial-incusos-cluster-terraform.zip -d ~/Downloads/tutorial-incusos-cluster-terraform
cd ~/Downloads/tutorial-incusos-cluster-terraform
tofu init
tofu plan
cd -
```

## Explore the inventory (optional)

The inventory shows the resources of the cluster, for example projects,
profiles, networks and storage pools.

If the inventory is empty, resync the cluster.

`````{tabs}
````{group-tab} CLI

```shell
operations-center provisioning cluster resync tutorial-incusos-cluster
```

````
````{group-tab} Web UI

Go to *Clusters* and click the *Resync cluster inventory* icon of the cluster.

````
`````

Then explore the inventory.

`````{tabs}
````{group-tab} CLI

```shell
operations-center inventory --help

operations-center inventory project list
operations-center inventory profile list
...
```

````
````{group-tab} Web UI

Go to *Inventory* and select a resource type.

````
`````

## Start over

If you created the project at the beginning of this tutorial, delete it with
everything in it. Then remove the remotes:

```shell
incus project switch default
incus project delete tutorial-incusos-cluster --force
operations-center remote remove tutorial-operations-center
incus remote switch local
incus remote remove tutorial-incusos-cluster
```

## Debug a server

The servers run as VMs in Incus. To open a shell in a VM, run
`incus exec <vm-name> -- bash`.

This requires the full `incus-agent` support in the VM. Enable it before you
start the VM for the first time:

```shell
incus config set <vm> systemd.credential.fully-enable-incus-agent=true
```

See also [Debugging](https://linuxcontainers.org/incus-os/docs/main/contributing/#debugging)
in the IncusOS documentation.

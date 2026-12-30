# Deploy a server automatically

This tutorial shows how to install a physical Hypervisor OS server without
manual steps. This is called an automated deployment.

Operations Center controls the installation through the BMC (baseboard
management controller) of the server. It uses the Redfish API of the BMC. The
deployment has these steps:

1. Operations Center configures the BIOS from the BIOS profiles that match the
   server.
1. It enrolls the Secure Boot certificates of Hypervisor OS.
1. It attaches the installation image of a token seed as virtual media and
   boots the server from it.
1. It waits until the server registers.

A deployment can take up to two hours. Most of the time is spent in the
power-on self-test (POST) of the server and in the first stage of the
installation.

## Prerequisites

You need:

* A running Operations Center. See
  [Deploy Operations Center and an Incus cluster](./deploy-incusos-cluster.md).
* A recent version of the `operations-center` CLI with a remote for your
  Operations Center. Download the version for your system from
  [GitHub releases](https://github.com/FuturFusion/operations-center/releases).
* A supported server with a BMC that provides the Redfish API, and the
  credentials of the BMC.
* A network connection in both directions. Operations Center must reach the
  Redfish API of the BMC. The BMC must reach Operations Center to download the
  installation image.
* An empty target disk in the server. The installer does not overwrite an
  existing Hypervisor OS installation. See [Retry a deployment](#retry-a-deployment).

### Configure the address of Operations Center

Operations Center builds the URL of the installation image from its `address`
setting. The BMC must be able to reach this address. If `address` is not set,
Operations Center rejects the deployment.

Show the current network configuration:

```shell
operations-center system network show
```

If `address` is empty or the BMC cannot reach it, set it:

```shell
operations-center system network edit
```

```yaml
rest_server_address: :8443
address: https://operations-center.example.com:8443
```

```{note}
Keep the address short. Some BMCs cut the image URL after 255 characters.
Some BMC firmware also parses an IPv6 address with a non-default port
incorrectly.
```

### Wait for updates

Operations Center builds the installation image from the updates that it
stores. At least one update must have the status `ready` before you start a
deployment:

```shell
operations-center provisioning update list
```

## Check the target server

Hypervisor OS uses a TPM (Trusted Platform Module) 2.0 and Secure Boot for its
security features. At least one of the two must be available. Your answers to
the following questions decide what the token seed must contain.

**Does the server have a TPM 2.0?**

* Yes: nothing to do.
* No: set `install.security.missing_tpm: true` in the token seed. This works
  only if Secure Boot is available.

**Does the server support Secure Boot?**

* Yes, and the BMC can configure the Secure Boot certificates through its
  Redfish API: nothing to do. The deployment enrolls the certificates of
  Hypervisor OS automatically.
* Yes, but the BMC cannot configure the Secure Boot certificates through its
  Redfish API: choose one option:
   * Pass `--secure-boot-enrollment-media` to `server deploy`. Operations Center
     then clears the key databases through the BMC and boots an enrollment
     image that enrolls the certificates.
   * Enroll the certificates manually. See
     [Enroll the Secure Boot certificates manually](#enroll-the-secure-boot-certificates-manually).
     Then pass `--skip-secure-boot-certificates` to `server deploy`.
* No: set `install.security.missing_secure_boot: true` in the token seed and
  pass `--skip-secure-boot-certificates` to `server deploy`. This works only if
  a TPM 2.0 is available.

```{note}
`missing_tpm` and `missing_secure_boot` reduce the security of the server. Use
them only if the hardware requires it.
```

After you pre-register the server, Operations Center shows whether the BMC
reports a TPM. See [Check the data of the BMC](#check-the-data-of-the-bmc).

## Create a token

Create a [provisioning token](../reference/token.md). The server uses it to
register with Operations Center after the installation:

```shell
operations-center provisioning token add --description "Server deployment tutorial" --uses 5
```

List the tokens and note the UUID of the new token:

```shell
operations-center provisioning token list
```

```{note}
Give the token enough uses for retries. Each deployment uses the token once,
when the server registers. The token must stay valid for the whole deployment.
A deployment takes up to two hours, unless the BIOS profiles of the server
allow more time.
```

## Create the token seed

The [token seed](../reference/token.md#token-seed) defines what is installed on
the server and how. Create the file `deploy-seed.yaml` and adjust it to your
server:

```yaml
applications:
  version: "1"
  applications:
    - name: incus-lts-7.0
install:
  version: "1"
  force_install: false
  force_reboot: true
  security:
    missing_tpm: false
    missing_secure_boot: false
  target: null
network:
  version: "1"
  dns:
    domain: example.com
    hostname: myhost
    nameservers:
      - 1.0.0.1
      - 1.1.1.1
      - 2606:4700:4700::1001
      - 2606:4700:4700::1111
  time:
    timezone: UTC
```

The important fields are:

* `applications`: the application to install, for example `incus-lts-7.0`.
  The applications that Operations Center can deploy depend on its operating
  system. See [token](../reference/token.md).
* `install.force_install`: set it to `true` to overwrite an existing
  installation. See [Retry a deployment](#retry-a-deployment).
* `install.target`: needed only if the server has more than one disk. Without
  it, the installer expects exactly one disk. You can select the disk by `bus`,
  `id`, `min_size`, `max_size` or `sort_order`. See
  [Hypervisor OS installation seed](https://docs.futurfusion.io/hypervisor-os/main/reference/seed/).
* `install.security`: set `missing_tpm` or `missing_secure_boot` as described
  in [Check the target server](#check-the-target-server).
* `install.force_reboot`: recommended. With `true`, the server reboots on its
  own after the first stage of the installation. This makes the deployment
  faster, but it does not work on all servers. Without it, pass `--force` to
  `server deploy`. The deployment then detects the end of the first stage only
  from the read progress of the installation image.
* `network`: needed only if the server does not get its network configuration
  through DHCP.

Add the seed to the token. Replace `<token-uuid>` with the UUID of the token:

```shell
operations-center provisioning token seed add <token-uuid> server-deployment-tutorial deploy-seed.yaml --public --description "Server deployment tutorial"
```

```{note}
The automated deployment requires `--public`. The BMC downloads the
installation image without authentication. Operations Center rejects a
deployment with a token seed that is not public.
```

Verify the seed:

```shell
operations-center provisioning token seed list <token-uuid>
operations-center provisioning token seed show <token-uuid> server-deployment-tutorial
```

## Pre-register the server

Pre-register the server with the connection details of its BMC. Replace the
placeholders with the name of the server and the address and credentials of
its BMC:

```shell
operations-center provisioning server pre-register <server-name> \
  --bmc-api-type redfish-v1-generic \
  --bmc-auto-pin-certificate \
  --bmc-endpoint https://<bmc-address> \
  --bmc-username <bmc-user-name> \
  --bmc-password <bmc-password> \
  --description "Some description of the server"
```

`--bmc-auto-pin-certificate` accepts the certificate of the BMC on the first
connection and pins it. If you have the certificate of the BMC, pass it with
`--bmc-certificate-file <filename>` instead. You cannot use both flags.

The pre-registered server has the status `unregistered`:

```shell
operations-center provisioning server list
```

## Check the data of the BMC

After the pre-registration, Operations Center reads data from the BMC. Check
this data before you start the deployment:

```shell
operations-center provisioning server show <server-name> --bmc-data
```

Important fields:

* `server_manufacturer` and `server_model`: the BIOS profiles are matched
  against these values.
* `server_has_tpm`: whether the BMC reports a TPM. This answers the first
  question in [Check the target server](#check-the-target-server).
* `virtual_media`: the virtual media devices for the installation image. The
  key has the format `<service>:<id>`, for example `system:1`.

Show the BIOS attributes that the deployment applies before it installs
Hypervisor OS:

```shell
operations-center provisioning server bios-profile <server-name>
```

```text
Profiles: dell, dell-with-tpm
Attributes:
  SecureBoot: Enabled
  SecureBootMode: UserMode
  SecureBootPolicy: Custom
  TpmSecurity: On
Deferred attributes:
  Tpm2Algorithm: SHA256
```

Operations Center combines the attributes of all BIOS profiles that match the
data of the BMC. See [Automated deployment](../reference/server.md#automated-deployment)
for the order. The BIOS profiles of Operations Center cover Dell, Lenovo and
HPE servers. If no BIOS profile matches, Operations Center rejects the
deployment. To use your own BIOS profiles, pass `--bios-profiles <file>` to
`server deploy`.

Add `--validate` to check the attributes against the BIOS attribute registry of
the BMC. This finds attribute names or values that the firmware of the server
does not know:

```shell
operations-center provisioning server bios-profile <server-name> --validate
```

## Enroll the Secure Boot certificates manually

Some BMCs cannot change the Unified Extensible Firmware Interface (UEFI) key
databases through their Redfish API. For such a server, either use
`--secure-boot-enrollment-media`, or enroll the Secure Boot certificates of
Hypervisor OS manually in the BIOS setup. Enroll them **before** you start the
deployment, and pass
`--skip-secure-boot-certificates` to `server deploy`.

```{note}
The order is important. If Secure Boot is enabled and the certificates of
Hypervisor OS are missing, the firmware does not boot the installation image.
```

The certificates are `.der` files in the `keys` folder of the installation
image. Download the image of the token seed to get them:

```shell
operations-center provisioning token seed get-image <token-uuid> server-deployment-tutorial ~/Downloads/IncusOS.iso --type iso
```

Then enroll them in the BIOS setup of the server. The steps differ between
vendors, but the order is always the same:

1. Enable Secure Boot.
1. Wipe the key exchange key (KEK) database and enroll the Hypervisor OS KEK
   (`secureboot-KEK-R1.der`).
1. Wipe the DB and enroll the Hypervisor OS DB key(s).
1. Save the settings and power the server off.

Enroll the KEK before the keys of the DB (signature database).

```{note}
Do not delete all keys from the DB. On some servers, the NVMe and storage
controllers need the Microsoft UEFI CA or the certificates of the vendor to
boot. Keep these keys on such servers.
```

For the details of each vendor, see
[Installing on a physical machine](https://docs.futurfusion.io/hypervisor-os/main/getting-started/installation/physical/)
in the Hypervisor OS documentation.

The deployment still applies the BIOS attributes. It skips only the enrollment
of the certificates.

## Start the deployment

Start the deployment. Replace `<server-name>` with the name of the
pre-registered server and `<token-uuid>` with the UUID of the token:

```shell
operations-center provisioning server deploy <server-name> <token-uuid> server-deployment-tutorial --wait
```

The flags of `server deploy`:

* `--wait`: show the progress and wait until the deployment ends. Without it,
  the command returns as soon as Operations Center accepts the deployment.
* `--secure-boot-enrollment-media`: enroll the Secure Boot certificates with
  an enrollment image instead of through the Redfish API. Use it if the BMC
  cannot change the key databases.
* `--skip-secure-boot-certificates`: do not enroll the Secure Boot
  certificates. Use it if you enrolled them manually, or if the server does not
  support Secure Boot. See
  [Enroll the Secure Boot certificates manually](#enroll-the-secure-boot-certificates-manually).
* `--virtual-media-id <virtual-media-id>`: the virtual media device for the
  installation image. Without the flag, Operations Center uses the first device
  that supports the image type. Devices of the system come before devices of
  the manager.
* `--type raw`: use the raw image instead of the ISO image. Some virtual media
  devices do not support ISO images. If no device supports the image type,
  Operations Center rejects the deployment.
* `--architecture <architecture>`: the CPU architecture of the image, `x86_64`
  or `aarch64`. Without the flag, Operations Center takes it from the BMC.
* `--channel <channel>`: the update channel to build the image from. Without
  the flag, Operations Center uses the channel of the token.
* `--force`: accept a token seed without `force_reboot`. The deployment then
  detects the end of the first installation stage only from the read progress
  of the installation image. This requires a virtual media device that streams
  the image. A BMC that uploads the whole image before the server boots shows
  no read progress. Operations Center rejects such a device for this kind of
  deployment.
* `--bios-profiles <file>`: use the BIOS profiles from the file instead of the
  BIOS profiles of Operations Center. See
  [Automated deployment](../reference/server.md#automated-deployment).
* `--secure-boot-certificate <file>`: an additional Secure Boot certificate that
  your own BIOS profiles keep. Requires `--bios-profiles` and
  `--secure-boot-enrollment-media`.

Operations Center checks everything that it can check before the deployment
starts. An impossible deployment fails right away and not halfway through.

## Watch the progress

With `--wait`, the CLI prints each state of the deployment and the time when
the deployment entered it:

```text
2026-09-02T09:12:01Z refresh-bmc-data
2026-09-02T09:12:11Z check-bios
2026-09-02T09:12:21Z power-off-bios
2026-09-02T09:12:31Z wait-power-off-bios
2026-09-02T09:13:41Z apply-bios
...
2026-09-02T09:20:33Z verify-bios
2026-09-02T09:21:47Z verify-bios (retried 1x)
2026-09-02T09:21:47Z wait-install
2026-09-02T09:48:12Z detach-media
2026-09-02T09:49:02Z wait-reboot
2026-09-02T09:52:38Z wait-registration
2026-09-02T09:58:11Z cleanup
2026-09-02T09:58:21Z completed
```

If a step is repeated, the CLI prints it a second time. The line shows the time
when the step ended and the number of retries.

To show the same information and the applied settings at any time, for example
from another terminal:

```shell
operations-center provisioning server deploy-status <server-name>
```

```text
State: wait-install
Started at: 2026-09-02T09:12:01Z
State entered at: 2026-09-02T09:21:47Z
Token: 4b2d1c9e-6f3a-4c58-9a7d-2e5b8c1f0a34
Seed: server-deployment-tutorial
Virtual media: system:1
Force reboot: true
Skip secure boot certificates: false
Secure boot enrollment media: false
Media URL: https://operations-center.example.com:8443/1.0/provisioning/tokens/...
Media read: 423.01MB
BIOS profiles: dell, dell-with-tpm
BIOS attributes:
  SecureBoot: Enabled
  SecureBootMode: UserMode
  SecureBootPolicy: Custom
  TpmSecurity: On
BIOS deferred attributes:
  Tpm2Algorithm: SHA256
History:
  2026-09-02T09:12:01Z refresh-bmc-data
  2026-09-02T09:12:11Z check-bios
  ...
```

Add `--format yaml` or `--format json` to get the full status for scripts.

Add `--wait` to follow the deployment until it ends. The command prints the
states like `deploy --wait`, starting with the states that the deployment
already passed. With `--format`, the command prints nothing until the
deployment ends, and then prints the final status.

```shell
operations-center provisioning server deploy-status <server-name> --wait
```

While the deployment runs, the server has the status `deploying`. The status
detail shows the current step:

```shell
operations-center provisioning server list
```

For the meaning of each status detail, see
[Automated deployment](../reference/server.md#automated-deployment).

To stop a running deployment:

```shell
operations-center provisioning server deploy-cancel <server-name>
```

This ejects the installation image and powers off the server. A failed
deployment does not do this, so you can inspect the server through the BMC
console. To stop a deployment and leave the server as it is, add
`--skip-cleanup`:

```shell
operations-center provisioning server deploy-cancel <server-name> --skip-cleanup
```

## Use the web UI

The web UI supports the same steps:

* To pre-register a server, go to *Servers* and click *Pre-register*.
* To start a deployment, click the deploy action of the server in the server
  list. The dialog asks for the token, the token seed and the virtual media.
  It has options for the Secure Boot certificates and for a token seed without
  automatic reboot (`--force`).
* The server list shows the deployment status. It also has an action to cancel
  the deployment.
* The *BMC* tab of a server shows the data of the BMC.

## After the deployment

After a successful deployment, the server registers with Operations Center. It
first has the status `pending` and then `ready`:

```shell
operations-center provisioning server list
```

The name of the server is its host name. Set the host name with
`network.dns.hostname` in the token seed. Without a host name, the name is the
machine ID. To rename the server:

```shell
operations-center provisioning server rename <current-server-name> <new-server-name>
```

The server is now a normal [server](../reference/server.md) in Operations
Center. You can add it to a cluster. See
[Create the cluster](./deploy-incusos-cluster.md#create-the-cluster).

## Retry a deployment

The installer does not overwrite an existing installation. To deploy an
installed server again, either wipe its disks, or set
`install.force_install: true` in the token seed. `server remove` does not wipe
the disks.

To start over with the same server, remove it:

```shell
operations-center provisioning server remove <server-name>
```

Then continue with [Pre-register the server](#pre-register-the-server).

```{note}
Remove the server only if it registered. After a failed deployment, the server
stays `unregistered`. You can deploy it again directly.
```

## Troubleshooting

* **Operations Center rejects the deployment right away.** The error shows the
  reason, for example:
   * The address of Operations Center is not set.
   * The token has no uses left or is expired.
   * The token seed is not public.
   * The token seed does not set `force_reboot`, and `--force` is not given.
   * The BMC reports no virtual media device.
   * No BIOS profile matches the server.
* **The deployment fails in `wait-install`.** The server did not complete the
  first stage of the installation. The installation image stays attached and
  the server stays powered on. Open the BMC console and read the messages of
  the installer. If the server does not boot from the ISO image, try
  `--type raw`.
* **The deployment fails while applying the BIOS.** Check the resolved
  attributes against the attribute registry of the BMC with
  `operations-center provisioning server bios-profile <server-name> --validate`
  Show the BIOS attributes that the BMC reports with
  `operations-center provisioning server bmc bios-attributes list <server-name>`.
  If they do not match, report it to the Operations Center maintainers, so
  they can extend the BIOS profiles. Until then, use your own BIOS profiles
  with `--bios-profiles`.
* **The deployment fails in `wait-registration`.** The installation is
  complete, but the server did not reach Operations Center. Check the network
  configuration in the token seed. Check that the server can reach the address
  of Operations Center.
* **The deployment fails in `wait-secure-boot-settled`.** Read the error. If
  the key databases do not hold the expected certificates, the BMC accepted the
  certificates, but the key databases differ: certificates are missing or
  there are unexpected entries. Check the key databases through the BMC. Try
  `--secure-boot-enrollment-media` instead.
* **The deployment fails in `wait-reboot`, or the server does not boot.** The
  server did not boot from its disk after the installation. Open the BMC
  console. Check that the installation completed and that the firmware accepts
  the installed system with Secure Boot.
* **A state in the history shows an error, but the deployment continued.** The
  history records the last error of each state and its retries. If another
  state follows, the state succeeded on a later attempt, or the deployment
  went back to an earlier state. The deployment failed only if it ends in
  `failed`.
* **Read the logs of the BMC:**

  ```shell
  operations-center provisioning server bmc logs <server-name>
  operations-center provisioning server bmc log-entries <server-name> <source>
  ```

  The log source has the format `<service>/<log-service>`, for example
  `chassis/Logs`. The `logs` command lists the available log sources.

For the internals of the automated deployment, including the states and the
timeouts of each step, see [Server deployment](../development/server-deployment.md).

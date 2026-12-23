# End to End Tests

## Usage

In order to run the end to end tests, the environment variable `OPERATIONS_CENTER_E2E_TEST`
needs to be set to a truthy value when running `go test`.

```shell
export OPERATIONS_CENTER_E2E_TEST=1
go test ./e2e_tests/ -v -timeout 180m -count 1 | tee e2e_tests_$(date +%F-%H-%M-%S).out
```

Use `-count 1` to disable test caching, which is important since the tests have side effects
that would not be re-executed on a cached run.

Use `-timeout` to set a suitable timeout for the tests.

Use `-run` to run specific tests, e.g.
`-run '^TestE2E_FromManualUpload_CreateCluster$'`.
Use `-run '^TestE2E_OperationsCenter$/^oidc_authentication$'` to run a single
scenario of a suite (see [Suites and scenarios](#suites-and-scenarios)).

Other environment variables that can be set to control the tests:

* `OPERATIONS_CENTER_E2E_TEST_TMP_DIR`: Directory to use for temporary files. If not set, a temporary directory is created below the home directory of the current user. It is *not* removed automatically. Setting this explicitly is recommended for developers, since artifacts (e.g. ISO files) are taken from the temporary directory if present, which speeds up the tests on subsequent runs. A cached IncusOS image is validated before it is reused and discarded, if it is not usable, so a failed download does not poison the directory.
* `OPERATIONS_CENTER_E2E_TEST_DISK_SIZE`: Disk size to use for the IncusOS instances (default: "50GiB")
* `OPERATIONS_CENTER_E2E_TEST_MEMORY_SIZE`: Memory size to use for the IncusOS instances (default: "4GiB")
* `OPERATIONS_CENTER_E2E_TEST_CPU_COUNT`: CPU count to use for the IncusOS instances (default: "2")
* `OPERATIONS_CENTER_E2E_TEST_CONCURRENT_SETUP`: Whether to setup the IncusOS instances concurrently (default: "true")
* `OPERATIONS_CENTER_E2E_TEST_TIMEOUT_STRETCH_FACTOR`: Factor to stretch timeouts by (default: "1.0"). This also stretches the deployment timeouts in the BIOS profile of `TestE2E_WithTokenSeed_DeployServer`. It does not change the `-timeout` flag of `go test`. Raise this flag by the same factor.
* `OPERATIONS_CENTER_E2E_TEST_TIMEOUT`: Timeout for a single test case or a single scenario of a suite, subject to `OPERATIONS_CENTER_E2E_TEST_TIMEOUT_STRETCH_FACTOR` (default: "45m"). This is not the same as the `-timeout` flag of `go test`, which is a budget shared by all the test cases of the suite. Exceeding the timeout of a single test case fails this test case, which allows the cleanup and the collection of the debug output to take place, while exceeding the `go test` timeout panics the whole test binary. A test therefore caps its timeout, so it ends 10 minutes before the `go test` deadline. If less than 15 minutes are left, the test fails right away and does not start (see `cappedTestTimeout`). Both values are subject to the stretch factor.
* `OPERATIONS_CENTER_E2E_TEST_CPU_ARCH`: CPU architecture used (default: "amd64")
* `OPERATIONS_CENTER_E2E_TEST_DEBUG`: Enable debug output (default: "false")
* `OPERATIONS_CENTER_E2E_TEST_NO_CLEANUP`: Disable cleanup of resources after tests, WARNING: this might cause errors, only use with single test cases (default: "false")
* `OPERATIONS_CENTER_E2E_TEST_NO_CLEANUP_ON_ERROR`: Disable cleanup of resources after failed tests, WARNING: this might cause errors, only use with single test cases or with `-failfast` flag of `go test` (default: "false")
* `OPERATIONS_CENTER_E2E_TEST_LIST`: Only list the test cases and the scenarios of the suites, do not run them. `make e2e-test-list` uses this (default: "false")
* `OPERATIONS_CENTER_E2E_TEST_HOST_ADDRESS`: Address of the end 2 end test host. The Operations Center VM reaches the services of the tests at this address (the Redfish proxy, the fake OIDC provider, and the OpenFGA server). If not set, the address is derived from the network the Operations Center VM is attached to (default: "")
* `OPERATIONS_CENTER_E2E_TEST_REDFISH_PROFILES`: Comma separated list of the profiles of the Redfish proxy, for which `TestE2E_WithTokenSeed_DeployServer` deploys a server. Up to `OPERATIONS_CENTER_E2E_TEST_REDFISH_PARALLEL` profiles deploy at the same time. Every further round adds 20 to 30 minutes. An unknown profile fails the test. See [Fake BMC](#fake-bmc) (default: "generic,hpe-ilo5,dell-idrac9,lenovo-xcc")
* `OPERATIONS_CENTER_E2E_TEST_REDFISH_PARALLEL`: Number of deployments of `TestE2E_WithTokenSeed_DeployServer` that run at the same time. Each one needs its own instance, see [Fake BMC](#fake-bmc). A value below 1 falls back to the default (default: "4")
* `OPERATIONS_CENTER_E2E_TEST_BMC_PROXY_ADDRESS`: Same as `OPERATIONS_CENTER_E2E_TEST_HOST_ADDRESS`, but only for the in-process Redfish proxy used by the BMC tests. Takes precedence over `OPERATIONS_CENTER_E2E_TEST_HOST_ADDRESS` (default: "")
* `OPERATIONS_CENTER_E2E_TEST_OC_CLUSTER`: Run the tests against a cluster of three Operations Center VMs instead of a single one. `make e2e-cluster-test` sets this. See [Clustered Operations Center](#clustered-operations-center) (default: "false")
* `OPERATIONS_CENTER_E2E_TEST_SELF_UPDATE_FROM_VERSION`: Version of IncusOS and Operations Center, which `TestE2E_OperationsCenterSelfUpdate` installs before the update. If not set, the second newest version of the stable channel of the image server is used (default: "")
* `OPERATIONS_CENTER_E2E_TEST_SELF_UPDATE_REPLACE_DAEMON`: Replace the daemon of the old version with the local build before `TestE2E_OperationsCenterSelfUpdate` triggers the update. See [`TestE2E_OperationsCenterSelfUpdate`](#teste2e_operationscenterselfupdate) (default: "false")

## Test structure

The end to end tests consist of suites and of single tests. A suite runs
several scenarios in a fixed order. The scenarios of a suite share a pool of
IncusOS servers, so the servers are only installed once per suite in the best
case. See [Suites and scenarios](#suites-and-scenarios) for the details.

All the tests share one Operations Center VM, `OperationsCenter01`, or one
cluster of Operations Center VMs (see
[Clustered Operations Center](#clustered-operations-center)). The tests run in
the following order:

| Top level test                           | Server pool                                  | Content                                                                    |
|------------------------------------------|----------------------------------------------|----------------------------------------------------------------------------|
| `TestE2E_OperationsCenter`               | none                                         | Suite of the scenarios, which need no IncusOS server                       |
| `TestE2E_OperationsCenterCluster`        | none                                         | Suite of the scenarios of the Operations Center cluster                    |
| `TestE2E_StableServers`                  | IncusOS01 to IncusOS04 on the stable channel | Suite of the scenarios with servers and clusters                           |
| `TestE2E_UpdateChannel`                  | IncusOS01 to IncusOS04 on the prod channel   | Suite of the update scenarios                                              |
| `TestE2E_WithTokenSeed_DeployServer`     | none                                         | Deploys IncusOS01 and up through their BMC, one per proxy profile          |
| `TestE2E_FromManualUpload_CreateCluster` | none                                         | Single test, creates a single node cluster from a manually uploaded update |

### `TestE2E_OperationsCenter`

| Scenario                               | Content                                                                                                      |
|----------------------------------------|--------------------------------------------------------------------------------------------------------------|
| `basic_interactions`                   | CLI commands for admin, query, system, debug, metrics, backup and restore, token seeds and cluster templates |
| `provisioning_updates_channels_tokens` | Updates, channels and tokens, see [Updates, channels and tokens](#updates-channels-and-tokens)               |
| `oidc_authentication`                  | Authentication through OIDC, see [Fake OIDC provider](#fake-oidc-provider)                                   |
| `openfga_authorization`                | Authorization through OpenFGA, see [OpenFGA server](#openfga-server)                                         |
| `updates_cleanup_and_refresh`          | Cleanup keeps the protected updates, forced cleanup removes all. Refreshes the updates. Runs last.           |

### `TestE2E_OperationsCenterCluster`

The scenarios of this suite only run with `OPERATIONS_CENTER_E2E_TEST_OC_CLUSTER`.
Otherwise they are skipped. Each scenario talks to the members through the
remotes of the members (see [Clustered Operations Center](#clustered-operations-center)).

| Scenario                            | Content                                                                                              |
|-------------------------------------|------------------------------------------------------------------------------------------------------|
| `write_through_any_member`          | Changes a channel, a token and the settings through one member. Reads them through the other members |
| `seed_image_through_any_member`     | Requests the image of a public token seed through every member                                       |
| `member_server_records`             | Checks the server records of the members. Their rename and their removal are refused                 |
| `leader_handover`                   | Stops the daemon of the leader. Another member takes over. The former leader catches up              |
| `stopped_member_catches_up`         | Changes the updates configuration while a member is stopped. The member applies it after its start   |
| `backup_and_restore_to_new_cluster` | Backs up the cluster, restores it on a fresh standalone Operations Center and scales it to a cluster |
| `remove_and_rejoin_member`          | Moves the files of a member, removes the member and joins it again. Runs last.                       |

`leader_handover` and `stopped_member_catches_up` stop the daemon with
`systemctl`. They do not reboot the VM. A reboot would replace the local build
with the daemon shipped with IncusOS.

`seed_image_through_any_member` needs the files of an update to build the
image. Only one member stores them. So the other members read them from this
member.

`member_server_records` checks that each member registers itself under its
own name. The record holds the address and the certificate of the member, not
the certificate of the cluster.

`stopped_member_catches_up` changes the filter expression of the updates to an
equivalent expression. So the change does not affect which updates Operations
Center keeps. The test changes the configuration only after the stopped member
counts as offline. Before that, the cluster reverts the change, since it can
not reach the member.

`backup_and_restore_to_new_cluster` installs three more Operations Center VMs,
`OperationsCenterRestore01` to `OperationsCenterRestore03`, and removes them at
the end. It backs up the cluster through a member, which does not store the
uploaded image, so the backup reads the image from another member. The backup
holds the cluster certificate as server certificate. The test restores the
backup on `OperationsCenterRestore01`, which is a standalone server, points the
address at it and checks the token and the image. The server list shows only
the restored server as `operations-center`, not the members of the backed up
cluster. Then it enables clustering on it and joins the two other VMs. The
server list then shows the three members by name. The cluster of the tests
stays untouched. The scenario is skipped if the cluster of the tests manages
servers, since the restored copy would point them at itself.

`remove_and_rejoin_member` removes the member with the most file sets. These
are usually update files, so the test also moves large files. It compares the
checksums of the files before and after the move. The removed member is reset
to a standalone server. It no longer trusts the client certificate of the
tests. So the test copies the CLI into the VM and joins the member through the
unix socket. At the end, the test removes an uploaded image through a member,
which does not store the image file.

### `TestE2E_StableServers`

The servers register with a token of the stable channel. The registration
scriptlet sets their description and their properties. IncusOS01 is installed
from the ISO of a token seed, the other servers from the ISO of the token.
The scenario `acme_renewal` runs first. It adds the CA certificates of the
fake ACME server to the Operations Center host before the pool installs the
servers, so the seed of all the servers contains them.

| Scenario                                | Standalone servers     | Cluster members                 | Content                                                                   |
|-----------------------------------------|------------------------|---------------------------------|---------------------------------------------------------------------------|
| `acme_renewal`                          | IncusOS01, IncusOS02   |                                 | ACME renewal with a private CA, see [Fake ACME server](#fake-acme-server) |
| `register_server`                       | IncusOS01              |                                 | Effects of the registration scriptlet                                     |
| `bmc_power_off_and_on`                  | IncusOS01              |                                 | Power off and on through the BMC, see [Fake BMC](#fake-bmc)               |
| `create_cluster`                        | IncusOS01 to IncusOS03 |                                 | Creates the cluster and asserts it                                        |
| `cluster_rolling_reboot`                |                        | IncusOS01 to IncusOS03          | Rolling reboot with workload                                              |
| `manual_evacuate_and_restore`           |                        | IncusOS01 to IncusOS03          | Evacuates and restores IncusOS02 with workload                            |
| `oc_rolling_reboot_through_members`     |                        | IncusOS01 to IncusOS03          | Rolling reboot through two members, which are not the leader, see below   |
| `oc_leader_handover_managed_cluster`    |                        | IncusOS01 to IncusOS03          | Leader handover of the Operations Center cluster, see below               |
| `oc_address_points_to_other_member`     |                        | IncusOS01 to IncusOS03          | Points the address of Operations Center at another member, see below      |
| `factory_reset_cluster`                 |                        | IncusOS01 to IncusOS03          | Factory reset with a token, which Operations Center creates               |
| `create_cluster_from_template`          | IncusOS01 to IncusOS03 |                                 | Creates the cluster from a cluster template                               |
| `add_and_remove_server`                 | IncusOS04              | IncusOS01 to IncusOS03          | Adds IncusOS04 and removes IncusOS03                                      |
| `factory_reset_cluster_with_token_seed` |                        | IncusOS01, IncusOS02, IncusOS04 | Factory reset with a given token and token seed                           |
| `images_remote_launch_instance`         | IncusOS03              |                                 | Incus images, see [Incus images](#incus-images)                           |
| `force_remove_lost_server`              |                        | IncusOS01, IncusOS02, IncusOS04 | Stops IncusOS04 and removes it from the cluster. Runs last.               |

`oc_rolling_reboot_through_members`, `oc_leader_handover_managed_cluster` and
`oc_address_points_to_other_member` only run with
`OPERATIONS_CENTER_E2E_TEST_OC_CLUSTER`.

`oc_rolling_reboot_through_members` starts the rolling reboot through a member,
which is not the leader. The member forwards the request to the leader. The
test follows the progress through the third member.

`oc_leader_handover_managed_cluster` stops the daemon of the leader of the
Operations Center cluster. Then it launches and deletes an instance on the
managed cluster. Only the leader monitors the lifecycle events of the managed
clusters. So the inventory only shows the change if the new leader runs the
monitor.

`oc_address_points_to_other_member` points the address, which the managed
servers use, at another member. Every member presents the certificate of the
cluster, so the servers trust any member. The test checks the provider
configuration of the servers and the server records of the members. Then it
restores the address through a third member.

### `TestE2E_UpdateChannel`

The servers register with a token of the prod channel. The prod channel holds
the oldest update, so the servers have updates pending. Every scenario updates
its servers, so the pool installs them again before their next use.

| Scenario                    | Standalone servers | Cluster members        | Content                      |
|-----------------------------|--------------------|------------------------|------------------------------|
| `update_server_application` | IncusOS04          |                        | Updates a single application |
| `update_server_os_only`     | IncusOS04          |                        | Updates only the OS          |
| `cluster_rolling_update`    |                    | IncusOS01 to IncusOS03 | Rolling update with workload |

### `TestE2E_OperationsCenterSelfUpdate`

The test updates Operations Center itself. It uses its own VM
`OperationsCenterSelfUpdate`, so the shared Operations Center VM is not
involved. The test does the following:

1. Install the previous stable release of IncusOS and Operations Center from
   the official image server. The test requests the offline image of the IncusOS
   customizer. Its resources image holds the applications of the same version.
   Without it, IncusOS installs the newest applications.
2. Wait until Operations Center is self registered and reports an update for
   itself and its OS.
3. Trigger the update with `provisioning server system update operations-center`.
   The application update is applied right away. The OS update is staged.
4. Reboot with `provisioning server system reboot operations-center`.
5. Assert that Operations Center is ready, runs the new versions, has no
   pending update and logs no errors.

By default, the test does not replace the daemon with the local build. This
way, the test covers the path the users take: a released version updates to a
released version. The test can not be faked by the local build. The local build
is only active until the next reboot, and it hides the daemon of the update
until then. Also, the local build might migrate the database to a schema, which
the target release does not know yet. The target release then refuses to start,
which does not happen in production.

Set `OPERATIONS_CENTER_E2E_TEST_SELF_UPDATE_REPLACE_DAEMON=true` to replace the
daemon of the old version with the local build. Use this to test a change of
the code, which triggers the update, before it is released. The target of the
update is still the released version. The test only checks the versions after
the reboot and asserts that the local build is no longer mounted.

## Setup

A simple way to run the end to end tests as a developer is to create a VM using Incus
and run the tests inside the VM.

The tests create up to five virtual machines (seven with
`OPERATIONS_CENTER_E2E_TEST_OC_CLUSTER`) with a thin provisioned root disk of
`OPERATIONS_CENTER_E2E_TEST_DISK_SIZE` (50 GiB by default) each, plus one ISO
storage volume per Operations Center installation and per provisioning token.
Plan for at least 150 GiB on the storage pool. Since the tests rely on thin
provisioning, it is recommended to use a ZFS storage pool.

> **Note:**
> Running out of disk space during a run leaves the instances in `ERROR` state,
> from which they do not recover. `incus info <instance> --show-log` is the only
> place, where the cause is visible. Run `make clean-e2e-test-soft` between runs
> to reclaim the artifacts, which accumulate over the runs.

```shell
incus storage create zfs local-zfs
incus create images:debian/13 e2e --vm -c limits.cpu=8 -c limits.memory=24GiB
incus config device override e2e root size=50GiB io.cache=unsafe
incus storage volume create local-zfs zstorage --type=block size=150GiB
incus storage volume attach local-zfs zstorage e2e
incus start e2e
incus exec e2e -- bash
```

> **Note:**
> With more advanced setups, the performance of the tests can be improved
> significantly. If this is a concern, consider using ZFS for the storage
> volume.
>
> Be aware, that using ZFS inside the VM requires installation of the specific
> ZFS packages and DKMS modules.

### Install software inside the VM

#### Stage 1: Install ZFS and DKMS modules

```shell
apt update
apt install -y mokutil dkms
dkms autoinstall
DEBIAN_FRONTEND=noninteractive apt install -y linux-headers-amd64 zfs-dkms zfsutils-linux
mokutil --import /var/lib/dkms/mok.pub

# Halt the VM to complete the DKMS module installation.
shutdown -h now
```

Start the VM again:

```shell
incus start e2e --console
```

Enroll the MOK key.

#### Stage 2: Install required packages and get Operations Center repository

```shell
apt install -y curl jq golang git make build-essential systemd-timesyncd unzip bsdextrautils
systemctl enable systemd-timesyncd
systemctl restart systemd-timesyncd

# Install Incus
curl https://pkgs.zabbly.com/get/incus-stable | sudo sh

# Install OpenTofu
curl --proto '=https' --tlsv1.2 -fsSL https://get.opentofu.org/install-opentofu.sh -o install-opentofu.sh
chmod +x install-opentofu.sh
./install-opentofu.sh --install-method deb
rm -f install-opentofu.sh
```

Initialize Incus with ZFS storage backend using the ZFS block device:

```shell
incus admin init --auto --storage-backend=zfs --storage-create-device=/dev/disk/by-id/$(ls -1 /dev/disk/by-id | grep zstorage)
# Disable ZFS sync for better performance in ephemeral environments,
# since the tests are not concerned with data integrity in case of power loss.
#zfs set sync=disabled default
```

Get the source code and build the Operations Center binaries:

```shell
git clone https://github.com/FuturFusion/operations-center.git
cd operations-center
go get -v ./...
make build
```

`operations-centerd` links against raft and cowsql, which `make e2e-test` builds
if neither the system nor `make deps` provides them. The tests push the shared libraries of
`bin/operations-centerd`, which IncusOS does not ship, next to it into the
Operations Center VM (`scripts/e2e/sideload-libs.sh`). `make e2e-test` sets
`LD_LIBRARY_PATH` for this. Running the tests without make requires it to be set
as printed by `make deps`.

### Workload VMs on Intel hosts

Some tests launch a workload VM on the cluster, which is nested three levels
deep: host, e2e VM, IncusOS VM, workload VM. On Intel hosts, the workload VM can
boot so slowly, that its incus agent does not answer in time. The kernel of
IncusOS ticks at 1000 Hz and every tick of a nested guest causes a series of
expensive exits up to the e2e VM.

If this happens, let the IncusOS VMs believe they run on Hyper-V. Their KVM then
uses the Enlightened VMCS, which made the workload VM boot about three times
faster. Set this in the default profile inside the e2e VM, while the Operations
Center VM is stopped:

```shell
incus profile set default raw.qemu='-cpu "host,kvm=off,hv-vendor-id=Microsoft Hv,hv_relaxed,hv_vapic,hv_vpindex,hv_runtime,hv_time,hv_synic,hv_stimer,hv_tlbflush,hv_ipi,hv_frequencies,hv_reenlightenment,hv_stimer_direct,hv_xmm_input,hv_tlbflush_ext,hv_evmcs"'
```

QEMU uses the last `-cpu` argument, so this replaces the CPU settings of Incus
completely. Apart from the flags below, the list repeats the Hyper-V flags,
which Incus sets by default for live migratable VMs. The added flags are:

* `kvm=off`: Hides the KVM signature. Linux prefers KVM over Hyper-V and
  ignores the Hyper-V features otherwise.
* `hv-vendor-id=Microsoft Hv`: Linux only enables its Hyper-V support for this
  vendor. `hv_passthrough`, the default of Incus, ignores this flag, hence the
  explicit list.
* `hv_evmcs`: The actual fix. KVM inside IncusOS keeps the VMCS of the workload
  VM in memory, so `VMREAD` and `VMWRITE` no longer exit to the e2e VM.
* `hv_vapic`: Required by `hv_evmcs`. It provides the VP assist page, which
  holds the address of the current Enlightened VMCS.
* `hv_reenlightenment`: Notifies the guest about TSC frequency changes, so the
  clock of nested guests stays correct. Optional.

Remove it again with `incus profile unset default raw.qemu`.

If the workload VMs still get stuck at 100% CPU, mostly while they are live
migrated during the cluster reboot and update tests, apply the same to the e2e
VM itself. This matters most on CPUs without VMCS shadowing (no `shadow_vmcs` in
the `vmx flags` of `/proc/cpuinfo` on the host), where every `VMREAD` and
`VMWRITE` of the KVM inside the e2e VM exits to the host.
Set this on the host and restart the e2e VM:

```shell
incus stop e2e
incus config set e2e raw.qemu='-cpu "host,kvm=off,hv-vendor-id=Microsoft Hv,hv_relaxed,hv_vapic,hv_vpindex,hv_runtime,hv_time,hv_synic,hv_stimer,hv_tlbflush,hv_ipi,hv_frequencies,hv_reenlightenment,hv_stimer_direct,hv_xmm_input,hv_tlbflush_ext,hv_evmcs,migratable=no,+invtsc"'
incus start e2e

### Run the tests

```shell
export OPERATIONS_CENTER_E2E_TEST=1
export OPERATIONS_CENTER_E2E_TEST_TMP_DIR=$HOME/tmp-e2e
go test ./e2e_tests/ -v -timeout 240m -count 1 | tee e2e_tests.out
```

or

```shell
make e2e-test
```

or a specific test:

```shell
make e2e-test GO_TEST_RUN='^TestE2E_FromManualUpload_CreateCluster$'
```

or a single scenario of a suite:

```shell
make e2e-test GO_TEST_RUN='^TestE2E_OperationsCenter$/^oidc_authentication$'
```

or all the tests against a cluster of three Operations Center VMs (see
[Clustered Operations Center](#clustered-operations-center)):

```shell
make e2e-cluster-test
```

or to show all available test cases and scenarios:

```shell
make e2e-test-list
```

`make e2e-cluster-test` accepts `GO_TEST_RUN` as well.
`make e2e-cluster-test-select` and `make e2e-cluster-test-select-multi`
select the tests interactively.

## Cleanup

Remove everything, including the Operations Center VMs and the temporary
directory:

```shell
make clean-e2e-test
```

Remove the test artifacts, but keep the Operations Center VMs and their ISO, which
are expensive to recreate. This is the one to run between test runs:

```shell
make clean-e2e-test-soft
```

Remove the log files accumulated by previous test runs:

```shell
make clean-e2e-test-logs
```

All three commands work after a run with or without
`OPERATIONS_CENTER_E2E_TEST_OC_CLUSTER`.

`make clean-e2e-test` and `make clean-e2e-test-soft` hide the errors for
resources that are already gone. They report all other errors, continue with
the remaining steps and fail at the end.

## Development

### Suites and scenarios

A suite is a top level test, which runs several scenarios with `runE2ESuite`.
Each scenario is a subtest, so `-run 'Suite/scenario'` selects it. Use
snake_case for the name of a scenario, since `go test` replaces spaces with
underscores.

The scenarios of a suite run in the given order and share the setup of the
Operations Center. The setup runs in the first scenario, which is selected by
`-run`, and again after a failed scenario. A scenario has its own timeout and
its own debug output on failure, like a top level test.

A suite can share a pool of IncusOS servers between its scenarios (see
`serverPool`). A scenario lists the servers it requires, either as standalone
servers or as the members of the cluster `incus-os-cluster`. The cluster uses
the update channel of the pool. Before the scenario runs, the pool reads the
state of the servers from Incus and from Operations Center.

The pool installs each server from its own ISO. This way, a suite covers
several ways of installing without a separate top level test. For example,
`TestE2E_StableServers` installs IncusOS01 from the ISO of a token seed.

For standalone servers, the pool decides for each server (see
`nextServerAction` and `planStandalone`):

* A server, which is ready, not clustered and registered with the name of its
  VM, is used as it is.
* A server, which registered with the hostname of its VM, is renamed. A server
  does this after a factory reset.
* A ready member of a cluster is recycled with a factory reset of the cluster.
  This takes about half the time of an install. The pool renames all the
  members after the reset.
* Any other server is removed and installed again. This covers a missing or
  stopped VM, a missing record and a server, which is not ready. Removing a
  clustered server removes its cluster, so the other members of this cluster
  are installed again as well.

A cluster is used as it is, if it consists of exactly the required servers and
all of them are ready (see `clusterReady`). Otherwise the pool brings the
servers into the standalone state first and then creates the cluster. The pool
adds the cluster as Incus remote for the duration of the scenario.

The servers of a failed scenario are installed again before their next use. A
scenario lists the servers in `leavesDirty`, if it changes them in a way the
pool does not observe. An example is the version of a server after an update.
The pool installs these servers again before their next use as well. The pool
keeps this state in memory only. After a run with
`OPERATIONS_CENTER_E2E_TEST_NO_CLEANUP`, remove the VMs of `TestE2E_UpdateChannel`
before running it again. Otherwise the pool reuses the updated servers.

### Failed scenarios

A failed scenario does not stop the suite. The next scenario does not depend on
the success of the scenario before. It depends on the state of the servers. The
pool checks this state and brings the servers into the required state. A
passing scenario therefore always starts from a checked state. After a failed
scenario:

* The pool installs the servers of the failed scenario again before their next
  use. The pool logs the reason, when it installs a server again.
* The next scenario runs the setup of the Operations Center again. The setup
  keeps a usable Operations Center VM, so this is cheap.

A failure while the pool brings the servers into the required state is a failed
pool step: `standalone` (install, factory reset, rename) or `cluster` (create
the cluster). The first failure of a pool step might be caused by the scenario
before, so the next scenario tries again with servers, which the pool installs
again. If the same pool step fails twice in a row, the suite skips the remaining
scenarios, which need this step (see `poolStepFailures`). A scenario, which
needs a cluster, also needs the `standalone` step. A scenario, which reaches its
run, resets the failures of its pool steps. The other scenarios of the suite
and the other suites still run. This way, one run of the suites reports as many
independent problems as possible, without repeating the same failure.

A failure in the run of a scenario never blocks other scenarios.

The pool does not cover the state of the Operations Center itself. Before the
run of a scenario, the suite records the system configs (security, settings,
updates, network) and the tokens, channels, cluster templates, image sources
and images (see `ocState`). The cleanups of a failed scenario might miss some
of its changes. So after a failed run, the next scenario compares the
Operations Center with the recorded state and restores it. This also happens,
if the next scenario belongs to the next suite or is a top level test. The
restore applies the changed system configs again and removes the added objects.
A system config, which it can not restore, marks the setup as broken (see
[Broken setup of the Operations Center](#broken-setup-of-the-operations-center)),
since all the remaining tests share the Operations Center. Other remaining
differences are only logged, since the tests select objects by name.

At the end, a suite logs a summary with the result, the duration and the failed
step of each scenario, which ran.

`make e2e-test` uses `-failfast`, so locally the first failed scenario stops
the run. Together with `OPERATIONS_CENTER_E2E_TEST_NO_CLEANUP_ON_ERROR`, this
keeps the state for debugging. The CI workflow runs without `-failfast`.

Some changes only reach a server during its install, e.g. the content of its
seed. A scenario, which needs such a change, sets `prepare`. The suite runs
`prepare` before the pool brings the servers into the required state. The pool
installs the servers of the scenario again after `prepare`. An example is
`acme_renewal`, which adds custom CA certificates to the Operations Center
host. Place such a scenario first, so the pool installs all the servers only
once.

The pool caches the ISOs of the stable token in
`OPERATIONS_CENTER_E2E_TEST_TMP_DIR` and as storage volumes. The cached ISOs
of an earlier run lack the change of `prepare`. So `prepare` also removes the
cached ISOs. The pool generates them again with the current seed.

The pool only installs servers, which a selected scenario requires, so a single
scenario only pays for its own servers. If it installs, it also installs all
the missing VMs of the pool, since concurrent installs take about as long as a
single one.

The pool removes its servers and its cluster when the suite ends, so a
scenario does not remove a cluster, which the next scenario can use. A
scenario still removes other resources it creates, e.g. its workload. Order the
scenarios so that each one leaves a state the next one can use. A scenario,
which leaves its servers unusable, runs last.

The other servers of the pool stay registered while a scenario runs. An
assertion therefore selects the servers by name. It does not expect a certain
number of servers in Operations Center, e.g. see
`assertRemovedServerToReappear`.

`go test -list` only shows the top level tests. With
`OPERATIONS_CENTER_E2E_TEST_LIST` set, a suite creates a skipped subtest for each
scenario and runs nothing else. `scripts/e2e/select.sh` reads the scenarios from
this output and creates a regex like `^Suite$/^scenario$|^OtherTest$`. The
alternatives are joined on the top level, since `go test` splits a regex at a
top level `/` into the levels of the subtests. The Makefile passes
`GO_TEST_RUN` with `$(value ...)`, so make does not expand the `$` anchors.

### Clustered Operations Center

With `OPERATIONS_CENTER_E2E_TEST_OC_CLUSTER`, `setupOperationsCenter` installs
the VMs `OperationsCenter01`, `OperationsCenter02` and `OperationsCenter03`
from the same ISO. The installation is concurrent by default. It is sequential
with `OPERATIONS_CENTER_E2E_TEST_CONCURRENT_SETUP=false`. The setup runs the
local build in each VM. Then it forms the cluster with the CLI, the way a user
does:

1. `cluster enable` on `OperationsCenter01`.
2. For each other member: `cluster tokens issue` on `OperationsCenter01`, then
   `cluster join` on the member.

The members are named after their VMs. The server address of a member is the
address of its VM on port 8443. Each member has its own isolated CLI config dir.
These dirs are in `oc-member-cli-config` in the temporary directory. The remote
in such a dir talks to its member directly. Enabling clustering creates the
cluster certificate. After that, every member presents it. So the setup adds
the remotes of the members and the remote `e2e-test` again.

The setup is done when three conditions are true:

* Every member sees all the members online with three voters and a single
  leader.
* Every member presents the same certificate.
* Every member is registered as server of type `operations-center`.

The tests talk to `OperationsCenter01` through the remote `e2e-test`. The
managed IncusOS servers talk to it through `network.address`.
`OperationsCenter01` is only the entry point. It is not necessarily the leader.
Any member can become the leader, for example after a restart. So the tests do
not depend on the leader. They check files and certificates on every member,
and they restart every member.

The cluster is reused across tests and test runs like the single VM. A cluster
is only reused if all its members are clustered and healthy. A partial or
unhealthy cluster is installed again from scratch. A VM counts as clustered if
Operations Center stores a cluster certificate in it.

A run without `OPERATIONS_CENTER_E2E_TEST_OC_CLUSTER` always removes
`OperationsCenter02` and `OperationsCenter03`. It installs `OperationsCenter01`
again if it is clustered.

A run with `OPERATIONS_CENTER_E2E_TEST_OC_CLUSTER` can reuse a usable
`OperationsCenter01` that is not clustered. This works if none of the three VMs
is clustered. The setup then enables clustering on it.

On failure, `onTestFailDebugOutput` saves the journal of every member to its
own file in `OPERATIONS_CENTER_E2E_TEST_TMP_DIR`.

The two additional VMs need `OPERATIONS_CENTER_E2E_TEST_MEMORY_SIZE` (4 GiB by
default) of memory each, on top of the memory needed for the IncusOS servers.

### CI

The workflow `.github/workflows/e2e.yml` runs the tests on a self-hosted
runner. The daily run on `main` runs all the tests twice: first with a
standalone Operations Center, then with a clustered Operations Center. The
clustered run also starts if the standalone run failed.

A writer starts the tests for a pull request with a label:

| Label              | Runs the tests with                              |
|--------------------|--------------------------------------------------|
| `e2e-test`         | A standalone Operations Center                   |
| `e2e-test-cluster` | A clustered Operations Center                    |
| `e2e-test-full`    | A standalone, then a clustered Operations Center |

Only adding the label starts the tests. A push does not. To run the tests
again, remove the label and add it again.

The standalone run installs `OperationsCenter01` again, if the run before was
clustered. The clustered run then reuses `OperationsCenter01` and adds the
other two members.

### Shell commands

The test helpers (`run`, `mustRun` and friends) execute their commands with
`bash -o pipefail`, so a command, which fails anywhere in a pipeline, fails the
whole command.

### Instance lifecycle and transient storage errors

Instances are not stopped, started, removed or restarted with `mustRun` directly.
Use `stopInstanceWithContext`, `startInstanceWithContext`,
`removeInstanceWithContext` and `restartInstanceWithContext` instead.

The helpers therefore treat the exit code as a weaker signal than the actual
state of the instance:

* `stopInstanceWithContext` tolerates a failed `incus stop`, as long as the
  instance does not report the status `Running` anymore. The tolerated failure
  is written to the test log.
* `startInstanceWithContext` and `removeInstanceWithContext` retry, if the
  output of the command matches one of the `transientStorageErrors`. Any other
  failure is returned immediately, so genuine errors are not retried.

A single attempt to shut an instance down cleanly is bounded by
`instanceStopTimeout`, so an instance, which can not shut down, e.g. because it
never booted an OS, fails the attempt instead of blocking for as long as Incus is
willing to wait. Since a tolerated stall costs up to that timeout, the timeouts
of `createIncusOSInstances` and of the cleanup registered by `cleanupIncusOS`
contain the corresponding headroom.

### Waiting for an IncusOS VM

`waitAgentRunningWithContext` and `waitExpectedLogWithContext` keep waiting until
the incus agent shows up, respectively until the wanted log line appears. Both
give up early on a state the VM can not recover from:

* The instance status `Error`, see `errUnrecoverableStatus`. The cause is on the
  host, most likely an exhausted storage pool or filesystem.
* A failed start of incus-osd, see `errIncusOSStartupFailure`. The known instance
  of this is incus-osd aborting the boot with `unable to configure incus-agent`,
  because restarting `incus-agent.service` failed. incus-osd exits in this case
  and IncusOS paints `!! IncusOS critical startup error !!` on the console, while
  the instance itself stays in the status `Running`, so neither the instance
  status nor `incus exec` reveals it. The console log is the only source.

  Since this is a flaky condition, the VM is restarted once and only then the
  test is failed. Restarting is not guaranteed to help, so the final error names
  the failure, even if the VM recovered but the incus agent stayed away.

  If incus-osd fails during the installation, `createIncusOSInstances` removes
  the VM and installs it once more from scratch. A restart in place does not
  help in this case, since the VM keeps its partially written disk and TPM
  state.

### Debug output

The debug output is collected in two places, both only written on a failing test:

* `logVMDebugInfo` writes to the test log. It collects the information for every
  VM at most once per test, since a failure propagated through an errgroup
  cancels and therefore fails every sibling goroutine as well. The output of each
  command is truncated, the console log through `sanitizeConsoleLog`, everything
  else through `tailMsg`.
* `onTestFailDebugOutput` writes the buffer filled by `debugf`, the journals and
  the complete console log of every VM to files in
  `OPERATIONS_CENTER_E2E_TEST_TMP_DIR`.

The console log of an IncusOS VM contains the redraws of its boot splash, which
is stripped of the terminal escape sequences and truncated by size, not by lines.

Commands, which are executed in a poll loop, use `runQuietWithContext` or
`mustRunQuiet`. Of a successful run only a summary is recorded, since a loop,
which polls e.g. a growing journal once per second for several minutes, would
otherwise fill the debug output with hundreds of copies of the very same log.
Failures are always recorded in full.

### Broken setup of the Operations Center

Every test and every scenario depends on `setupOperationsCenter`, so a failure
of it is terminal for the whole run.

`setupOperationsCenterOrMarkBroken` therefore records such a failure and the
remaining tests skip with that reason instead of reproducing it. A failed
restore of the Operations Center state after a failed scenario is recorded the
same way. Only the shared
setup is covered, a failure of the per test setup or of a test body is
independent and keeps its signal.

### Idempotent tests

The existing end to end tests are designed to be run individually as well as in
a sequence. This means, that each test case and each scenario should clean up
any resources it creates, so that the next one can run without interference.

This is achieved by using `t.Cleanup` to register cleanup functions that are
executed after the test case finishes, regardless of whether it passes or fails.

The cleanup functions should be designed to not fail if the resource they are
trying to clean up does not exist.

In most cases, the cleanup functions should be registered before the actual
resource is created, to ensure that they are executed even if the resource
creation is only partially successful.

The servers of a server pool are the exception within a suite. The pool
registers their cleanup on the suite, so the scenarios can share them.

The Operations Center VMs are the exception, they are deliberately not cleaned up and
reused across test cases and test runs. `setupOperationsCenter` therefore only
reuses a VM, if it is running *and* its incus agent answers. A VM found in any
other state, or one, which is running but stuck, e.g. at the boot manager of a
boot media it can not boot, is removed and installed from scratch.
The same applies to left over `IncusOS0x` instances in `createIncusOSInstances`.

Examples:

* `t.Cleanup(clusterCleanup(t))`, cleans up any cluster created during the test
  case.
* `t.Cleanup(cleanupTokenSeed(t, token, name))`, cleans up the token seed created
  during the test case.
* `t.Cleanup(serverBMCConfigCleanup(t, tmpDir, name))`, resets the BMC config of
  a server, so that Operations Center stops talking to a BMC, which is about to
  go away.
* `t.Cleanup(ocIncusImageSourceCleanup(t, name))`, removes an Incus image
  source, which also removes all the images provided by that source.
* `t.Cleanup(systemSecurityOIDCAndOpenFGACleanup(t, tmpDir))`, resets the OIDC
  part and the OpenFGA part of the security config in a single update. The
  services behind them are about to go away. Operations Center rejects an
  update of one part if the other part points at a missing service. A failed
  run without cleanup leaves the config behind, so the tests also reset it at
  the start.

For debug purposes, the cleanup can be disabled by setting the environment
variable `OPERATIONS_CENTER_E2E_TEST_NO_CLEANUP` or
`OPERATIONS_CENTER_E2E_TEST_NO_CLEANUP_ON_ERROR` to a truthy value.

### Migratable workload

A rolling reboot and a rolling update migrate the workload of a server away and
back again. An instance, whose status is `Running`, is not necessarily migratable
yet: the wrapper, which fetches the incus agent binary, mounts the 9p share of
the agent in the guest, and for as long as it is mounted, QEMU refuses to migrate
the instance with `Migration is disabled when VirtFS export path ... is mounted
in the guest using mount_tag 'agent'`.

The wrapper unmounts the share before it execs the agent, and the agent only
answers afterwards, so `assertWorkloadRunning` waits for `incus exec` to succeed
for every instance of the workload before the run is triggered. The share is
mounted again whenever the agent restarts, so this narrows the window rather than
closing it.

### Fake BMC

The BMC support of Operations Center is tested against
[incus-redfish-proxy](https://github.com/FuturFusion/incus-redfish-proxy), which
exposes an Incus instance through a subset of the Redfish API. The proxy is
served in-process by the test on an ephemeral port of the end 2 end test host
(see `startRedfishProxy`), so no additional service needs to be installed.

The proxy presents a self signed certificate, which Operations Center pins
during the connection test performed by `provisioning server edit`.

The Operations Center VM reaches the proxy at the address of the end 2 end test
host on the network the VM is attached to. If this address can not be derived
automatically, set `OPERATIONS_CENTER_E2E_TEST_BMC_PROXY_ADDRESS`.

`TestE2E_WithTokenSeed_DeployServer` covers the automated deployment of a
server. It creates an empty instance, pre-registers it with the proxy as its BMC
and has Operations Center deploy IncusOS on it. The BIOS attributes of the proxy
are the config keys of the instance, so the BIOS profile matching it is handed
in with the deployment (see `redfishProxyBIOSProfileYAMLTemplate`) and is not
part of the profiles shipped with Operations Center.

The proxy fetches the installation media from Operations Center when it is
attached, so Operations Center needs to be reachable from the end 2 end test
host at the address it advertises.

The proxy only answers the request to attach the media after it has imported
the media into Incus. This can take longer than a minute. The BIOS profile
therefore sets `attach_media_call_timeout` to 5 minutes. The value is lower
than the default, so a different error does not waste CI time. The test
stretches this value and the other deployment timeouts of the BIOS profile by
`OPERATIONS_CENTER_E2E_TEST_TIMEOUT_STRETCH_FACTOR`.

The proxy fetches the complete installation media with a single request. A BMC
streaming the media requests byte ranges instead. The test therefore reads the
installation media a second time, the way such a BMC does: the start
sequentially, then the end, then random portions (see
`assertVirtualMediaRandomRead`).

The deployment test records the BMC traffic of the deployment (see
`assertBMCRecording`). It downloads the recording twice into the test
directory: as recorded, as `<server>-<profile>-bmc-recording-raw.zip`, and
anonymized, as `<server>-<profile>-bmc-recording.zip`. The test checks the
content of the anonymized archive and that it holds none of the addresses of the
proxy. The raw archive stays in the test directory. It can hold the token UUID
and the addresses of the network. The CI workflow uploads only the anonymized
archives with the logs.

If a deployment fails, the test keeps the anonymized recordings of the server
as `<server>-<profile>-bmc-recording-failed-<id>.zip` (see
`exportBMCRecordingsOnFailure`). It downloads them before the cleanup removes
the server, since the removal deletes the recordings.

The deployment test runs once for every profile of the proxy named in
`OPERATIONS_CENTER_E2E_TEST_REDFISH_PROFILES`. A profile changes how the proxy
behaves, for example how it applies BIOS attributes or how it inserts the
media. Each profile has its own subtest, for example
`TestE2E_WithTokenSeed_DeployServer/generic`.

Up to `OPERATIONS_CENTER_E2E_TEST_REDFISH_PARALLEL` deployments run at the
same time, 4 by default. Each deployment has its own instance, from IncusOS01
to IncusOS04 by default, its own Redfish proxy on its own port and its own
token seed. A further profile waits for a deployment to end and then uses its
instance again. The host needs the resources for these instances, each with
`OPERATIONS_CENTER_E2E_TEST_CPU_COUNT` CPUs,
`OPERATIONS_CENTER_E2E_TEST_MEMORY_SIZE` memory and
`OPERATIONS_CENTER_E2E_TEST_DISK_SIZE` disk. Every round of parallel
deployments gets the timeout of one test. The debug output of a failed
deployment holds the debug output of all the deployments.
`redfishProfileDefinitions` lists the profiles the test knows. For each profile,
it defines the BIOS profile, the additional flags of the deployment and the
deployment states that must or must not appear in the history of the
deployment. The BIOS profile only matches the model that the proxy reports
for the profile, for example `Incus (generic)`. The test checks this model
before the deployment starts. A proxy without support for the profile fails
fast this way.

The profiles `hpe-ilo5`, `dell-idrac9` and `lenovo-xcc` are drawn from
recordings of real servers. Together with `generic`, these are the default.
Their expected deployment states are the states of the recorded deployments.
Their deployment repeats the recorded deployment, so a comparison with the
recording only shows the differences of the profile:

* The BIOS profile sets the BIOS attributes of the recording. `hpe-ilo5` and
  `lenovo-xcc` set none, since the real servers needed no change.
  `dell-idrac9` uses the neutral attribute names of the profile for the
  attributes of the recording.
* The deployment gets the flags of the recording, like `--force`,
  `--secure-boot-enrollment-media` and, for `lenovo-xcc`, `--type raw`. The
  proxy attaches the raw image as a USB stick.
* The deployment attaches the media to the same kind of virtual media device,
  below `Managers` or below `Systems`. The proxy names its only device `CD`,
  so the member ID differs from the recording.

The other profiles also set the BIOS attribute `incus.config.user.e2e.bios-profile`.
The proxy stores it as a config key of the instance. The test checks this key
to see that the BIOS profile was applied.

The profile `stream-media` mounts the media through FUSE. The proxy reads the
media from Operations Center with range requests, while the server reads it.
The end 2 end test host needs `/dev/fuse` and the `fuse3` package. Since
`incusd` reads the mounted media, `/etc/fuse.conf` must contain
`user_allow_other`, if the tests do not run as root. The proxy mounts the media
below `redfish-proxy-media/<instance>` in
`OPERATIONS_CENTER_E2E_TEST_TMP_DIR`. The profiles `dell-idrac9` and
`lenovo-xcc` also stream the media. Without FUSE, they download the whole media
instead.

The CI workflow runs the default profiles. The daily workflow runs the
deployment test a second time with all 8 profiles of
`redfishProfileDefinitions`. The proxy also ships the profile `metal3`. This
profile is not part of the test matrix of Operations Center, so no test covers
it.

#### Comparing the recordings with the real servers

The profiles `hpe-ilo5`, `dell-idrac9` and `lenovo-xcc` are drawn from
recordings of real servers. Compare the recordings of the deployment test with
these recordings after the test:

```sh
make e2e-test GO_TEST_RUN='^TestE2E_WithTokenSeed_DeployServer$'
make e2e-compare-recordings
```

`make e2e-compare-recordings` runs `scripts/e2e/compare-recordings.sh`. The
script compares every anonymized recording in
`OPERATIONS_CENTER_E2E_TEST_TMP_DIR`, including the recordings of failed
deployments. It takes the profile from the file name and skips a profile
without a recording of a real server, like `generic`. It writes the report of a
recording next to it, as `<server>-<profile>-bmc-recording.compare.md`, and
prints the summary of each report.

The report compares the deployment states, the Redfish operations of each
state, the errors and retries and the profile values drawn from both
recordings. See "Comparing a profile with its recording" in the `profiles`
README of incus-redfish-proxy for how to read it.

The recordings of the real servers are part of the incus-redfish-proxy module.
The script takes them from the Go module cache, in the version that `go.mod`
requires. So the reference always matches the profile the test ran with. The
script runs the tool `redfish-recording-compare` of the same module with
`go run`. To compare a single recording, pass it to the script:

```sh
scripts/e2e/compare-recordings.sh "$OPERATIONS_CENTER_E2E_TEST_TMP_DIR/IncusOS01-hpe-ilo5-bmc-recording.zip"
```

### Incus images

The scenario `images_remote_launch_instance` of the suite
`TestE2E_StableServers` covers the Incus image and the Incus image source
handling. It uploads images manually, syncs an image from
`https://images.linuxcontainers.org` through an image source, asserts the public
simplestreams endpoints of Operations Center and launches a container from a
manually uploaded and from a source synced image.

The scenario restarts the Operations Center daemon first. The first background
refresh of the image sources runs 10 minutes after the start of the daemon, so
it can not interfere with the assertions.

The filter expression of the image source is pinned to a single image and a
single version of that image, which is discovered from the image server at the
beginning of the test. This keeps the amount of downloaded data small and makes
the assertions on the synced images exact, even though the content of the image
server changes over time.

The Incus CLI caches the simplestreams responses of a remote for an hour, so the
test populates Operations Center completely before it registers Operations
Center as image remote on the server. Everything asserted after that point goes
through the public endpoints directly instead of through the server.

### Updates, channels and tokens

The scenario `provisioning_updates_channels_tokens` of the suite
`TestE2E_OperationsCenter` covers the updates, the channels and the tokens of
Operations Center. It needs no IncusOS server.

The test sends server registrations with curl. Each of these registrations
fails before a server record is created: the body has no server name, or the
token is exhausted, expired or unknown. This way the test checks the token
handling of the registration without a VM.

The test reads the ISO and the raw image of a public token seed with byte ranges
only, so the images are not downloaded. Operations Center still generates each
image completely, so the first request of an image takes a while.

### Fake OIDC provider

The OIDC support of Operations Center is tested against a fake OIDC provider,
which is built on the storage of
[mini-oidc](https://github.com/lxc/incus/tree/main/test/mini-oidc), the same
building block the unit tests of the OIDC client use. The provider is served
in-process by the test on an ephemeral port of the end 2 end test host (see
`startOIDCProvider`), so no additional service needs to be installed.

Device authorizations are approved automatically, so no browser is involved.
The provider counts the device authorizations, which allows to verify, that a
refresh of the access token does not trigger a new interactive login.

The test uses an isolated config directory for the `operations-center` CLI
(`OPERATIONS_CENTER_CONF`). This way the CLI presents a fresh client
certificate, which is not trusted by Operations Center, so authentication can
only succeed through OIDC, and the remotes used by the other tests stay
untouched.

### Fake ACME server

The ACME support of Operations Center is tested against
[Pebble](https://github.com/letsencrypt/pebble), the ACME test server of
Let's Encrypt. Pebble is served in-process by the test on an ephemeral port of
the end 2 end test host (see `startACMEProvider`), so no additional service
needs to be installed.

Pebble skips the validation of the challenges, so it needs no access to
Operations Center. The certificate of its directory is self signed and the root
CA of the issued certificates is new for every run. So neither is in any
default CA bundle, like with the internal ACME server of a company.

The scenario `acme_renewal` of the suite `TestE2E_StableServers` covers the
ACME support. In its `prepare` step, it adds both CA certificates to the custom
CA certificates of the IncusOS host of Operations Center. The step also removes
the cached ISOs of the stable token, since the CA certificates are new for
every run. The pool generates the ISOs again and installs the servers after
this step. This way the seed of the servers contains the CA certificates as
well. The servers keep these CA certificates for the following scenarios.
The scenario removes the cached ISOs again on cleanup. This way the other
scenarios do not install the CA certificates of this run.

The scenario changes the certificate of Operations Center. The CLI pins this
certificate, so the scenario adds the remote of the CLI again after every
change. On cleanup, the scenario disables ACME, restores the original
certificate and the custom CA certificates of the host. Operations Center
pushes the restored certificate to the servers, so the following scenarios can
reuse them.

### OpenFGA server

The OpenFGA authorization of Operations Center is tested against a real OpenFGA
server. The test starts OpenFGA as a process on the end 2 end test host (see
`startOpenFGA`).

The test downloads the OpenFGA release into the `openfga` folder of the
temporary directory (see `ensureOpenFGABinary`). It verifies the SHA-256 sum of
the download. The version and the SHA-256 sums are pinned in
`openfga_binary_test.go`. The test reuses an existing binary if it has the
pinned version. OpenFGA writes its log to `openfga.log` in the temporary
directory.

The download needs access to `github.com`. Only Linux hosts on amd64 and arm64
are supported. The pinned version must match the OpenFGA module version in
`go.mod`. `TestOpenFGAVersionMatchesGoMod` verifies this.

A test run without cleanup leaves OpenFGA running. Run
`make clean-e2e-test-soft` to stop it.

The HTTP API of OpenFGA listens on a free port on all the IPv4 addresses of
the end 2 end test host. Operations Center reaches OpenFGA at the address of the host on the
network of the Operations Center VM. Set
`OPERATIONS_CENTER_E2E_TEST_HOST_ADDRESS` to use a different address.

OpenFGA only authorizes users who authenticate through OIDC. The test
therefore also starts the fake OIDC provider. It uses an isolated config
directory for the `operations-center` CLI, so the remotes used by the other
tests stay untouched.

The test assigns one role after the other to the OIDC user by writing the
respective tuple to OpenFGA directly. For each role, it verifies which commands
of the `operations-center` CLI are allowed and which are denied.

The TLS based authentication keeps its unrestricted access. The test verifies
this at the end. Finally, the test verifies that Operations Center rejects an
OpenFGA server it cannot reach.

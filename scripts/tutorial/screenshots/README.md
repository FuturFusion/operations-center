# Tutorial screenshots

`capture.sh` follows the web UI path of the tutorials in `doc/tutorials`. It
captures the screenshots in `doc/images/tutorial-*.png`. It installs Operations
Center and the servers as virtual machines (VMs) in a separate Incus project.
It then drives the web UI with Playwright and headless Chromium. Your current
Incus project and your `operations-center` remotes stay unchanged.

## Requirements

* Incus with KVM support, the storage pool `default` and the network
  `incusbr0`. With the default settings, the VMs use 12 GiB of memory and
  150 GiB of disk space.
* The `operations-center` CLI, `jq`, `curl`, Node.js and Chromium. On Debian,
  install Chromium with `apt install chromium`.
* An Incus client certificate in `~/.config/incus`. To create one, run
  `incus remote generate-certificate`.
* Internet access to `incusos-customizer.linuxcontainers.org`.

`capture.sh` installs the Playwright library with `npm ci` in this directory
on the first run.

## Usage

```shell
EXPECTED_VERSION=0.11.0 ./capture.sh
git diff --stat doc/images
./capture.sh cleanup
```

A run takes about one hour. Most of the time goes to the installation of the
VMs and to the image builds. Review the screenshots in
`~/.cache/operations-center-tutorial-screenshots/screenshots` before you
commit them.

To capture the web UI of the current branch, build `operations-centerd` with
the embedded web UI and pass it in `OC_DAEMON`. `capture.sh` installs the
released Operations Center and then replaces its daemon until the next reboot,
like the end-to-end tests do. If the VM reboots, for example for an update,
`capture.sh` replaces the daemon again before the next web UI step. The local
build reports the version of the last release, so `EXPECTED_VERSION` cannot
tell the two apart.

```shell
make -C ../../.. bld
export LD_LIBRARY_PATH="$(go env GOPATH)/deps/raft/.libs:$(go env GOPATH)/deps/cowsql/.libs"
OC_DAEMON="$(realpath ../../../bin/operations-centerd)" \
OC_CLI="$(realpath ../../../bin/operations-center.linux.amd64)" \
./capture.sh
```

`capture.sh` runs all steps in order. To resume after a failure, pass the steps
to run, for example `./capture.sh ui_rename ui_cluster publish`.

| Step                   | Tutorial section                                       | Screenshots                                                            |
|------------------------|--------------------------------------------------------|------------------------------------------------------------------------|
| `check`                | Prerequisites                                          |                                                                        |
| `project`              | Create a project (optional)                            |                                                                        |
| `oc_iso`               | Get the Operations Center installation image (command line) |                                                                   |
| `oc_install`           | Install Operations Center                              |                                                                        |
| `oc_sideload`          | Replaces the daemon with `OC_DAEMON`, if set           |                                                                        |
| `oc_access`            | Access Operations Center (CLI)                         |                                                                        |
| `ui_login`             | Set up the web UI                                      | `setup-operations-center-ui-not-logged-in`, `-logged-in`               |
| `ui_self_registration` | Check the self-registration                            | `deploy-incusos-cluster-operations-center-self-registration`           |
| `ui_updates`           | Wait for updates                                       | `deploy-incusos-cluster-updates`                                       |
| `ui_token`             | Get the installation image for the servers             | `deploy-incusos-cluster-tokens`, `-issue-token`, `-token-download-iso` |
| `incusos_install`      | Install the servers                                    |                                                                        |
| `ui_rename`            | Rename the servers (optional)                          | `deploy-incusos-cluster-rename-server`                                 |
| `ui_cluster`           | Create the cluster                                     | `deploy-incusos-cluster-clusters`, `-create-cluster`                   |
| `publish`              | Copies the screenshots to `doc/images`                 |                                                                        |
| `cleanup`              | Deletes the Incus project and the work directory       |                                                                        |

The tutorials tell you to import the client certificate into your web browser.
`capture.sh` gives the certificate to the browser directly instead. All other
UI steps follow the tutorials: they use the sidebar, the links and the tabs. If
a step fails because a label changed, the tutorial most likely needs an update
too.

## Settings

| Variable                    | Default                                                   |
|-----------------------------|-----------------------------------------------------------|
| `PROJECT`                   | `tutorial-screenshots`                                    |
| `WORK_DIR`                  | `~/.cache/operations-center-tutorial-screenshots`         |
| `SERVER_COUNT`              | `2`, the number of servers in the cluster                 |
| `VM_CPUS`                   | `4`                                                       |
| `VM_MEMORY`                 | `4GiB`                                                    |
| `VM_DISK_SIZE`              | `50GiB`                                                   |
| `EXPECTED_VERSION`          | Not set. If set, the run fails on another version of Operations Center |
| `WAIT_TIMEOUT`              | `3600`, the timeout of each wait in seconds               |
| `CHROMIUM`                  | `chromium` from `PATH`                                    |
| `OC_DAEMON`                 | Not set. A local build of `operations-centerd` to use instead of the released daemon |
| `OC_CLI`                    | `operations-center` from `PATH`                           |
| `CLIENT_CERT`, `CLIENT_KEY` | `~/.config/incus/client.crt`, `~/.config/incus/client.key` |

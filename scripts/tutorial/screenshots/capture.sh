#!/bin/bash
# Follows the web UI path of the tutorials in doc/tutorials and captures their screenshots.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_DIR="$(cd "${SCRIPT_DIR}/../../.." && pwd)"

PROJECT="${PROJECT:-tutorial-screenshots}"
WORK_DIR="${WORK_DIR:-${XDG_CACHE_HOME:-${HOME}/.cache}/operations-center-tutorial-screenshots}"
VM_CPUS="${VM_CPUS:-4}"
VM_MEMORY="${VM_MEMORY:-4GiB}"
VM_DISK_SIZE="${VM_DISK_SIZE:-50GiB}"
SERVER_COUNT="${SERVER_COUNT:-2}"
EXPECTED_VERSION="${EXPECTED_VERSION:-}"
WAIT_TIMEOUT="${WAIT_TIMEOUT:-3600}"
CHROMIUM="${CHROMIUM:-$(command -v chromium || command -v chromium-browser || true)}"
# A local build of operations-centerd, for example from "make bld", replaces the released daemon.
OC_DAEMON="${OC_DAEMON:-}"
OC_CLI="${OC_CLI:-operations-center}"

# Keep the CLI remote configuration of the user untouched.
export OPERATIONS_CENTER_CONF="${WORK_DIR}/operations-center-cli"
export OC_URL_FILE="${WORK_DIR}/operations-center-url"
export SCREENSHOT_DIR="${WORK_DIR}/screenshots"
export CHROMIUM
export CLIENT_CERT="${CLIENT_CERT:-${HOME}/.config/incus/client.crt}"
export CLIENT_KEY="${CLIENT_KEY:-${HOME}/.config/incus/client.key}"

inc() {
  incus --project "${PROJECT}" "$@"
}

oc() {
  "${OC_CLI}" "$@"
}

ui() {
  ensure_sideloaded
  node "${SCRIPT_DIR}/screenshots.mjs" "$@"
}

log() {
  echo "====[ $* ]===="
}

wait_for() {
  local what="$1"
  shift
  local deadline=$((SECONDS + WAIT_TIMEOUT))
  echo -n "Waiting for ${what} "
  until "$@" > /dev/null 2>&1; do
    if [ "${SECONDS}" -gt "${deadline}" ]; then
      echo " timed out"
      return 1
    fi

    echo -n "."
    sleep 5
  done
  echo " done"
}

vm_journal_has() {
  inc exec "$1" -- bash -c "journalctl -b -u incus-osd | grep -q '$2'"
}

vm_addresses() {
  inc list "$1" -f json | jq -c '[.[0].state.network | to_entries[] | .value.addresses[]? | select(.scope == "global") | .address]'
}

vm_ipv4() {
  inc list "$1" -f json | jq -r '.[0].state.network | to_entries[] | .value.addresses[]? | select(.family == "inet" and .scope == "global") | .address' | head -n1
}

# Boots a VM from an ISO volume through both installation stages until IncusOS is ready.
install_vm() {
  local name="$1" iso="$2"

  inc init --empty --vm "${name}" \
    -c security.secureboot=false \
    -c limits.cpu="${VM_CPUS}" \
    -c limits.memory="${VM_MEMORY}" \
    -d root,size="${VM_DISK_SIZE}"
  inc config device add "${name}" vtpm tpm
  inc config device add "${name}" boot-media disk pool=default source="${iso}" boot.priority=10
  # Only needed to observe the installation progress from the host.
  inc config set "${name}" systemd.credential.fully-enable-incus-agent=true
  inc start "${name}"

  wait_for "${name} to be installed" vm_journal_has "${name}" "IncusOS was successfully installed"
  inc stop "${name}"
  inc config device remove "${name}" boot-media
  inc start "${name}"
  wait_for "${name} to be ready" vm_journal_has "${name}" "System is ready"
}

step_check() {
  log "Checking prerequisites"
  local missing=0
  for cmd in incus "${OC_CLI}" jq curl node; do
    if ! command -v "${cmd}" > /dev/null; then
      echo "missing command: ${cmd}"
      missing=1
    fi
  done

  if [ -z "${CHROMIUM}" ]; then
    echo "missing Chromium, set CHROMIUM to its path"
    missing=1
  fi

  if [ ! -r "${CLIENT_CERT}" ] || [ ! -r "${CLIENT_KEY}" ]; then
    echo "missing client certificate, run: incus remote generate-certificate"
    missing=1
  fi

  if [ -n "${OC_DAEMON}" ] && ldd "${OC_DAEMON}" | grep "not found"; then
    echo "missing libraries of ${OC_DAEMON}, set LD_LIBRARY_PATH as printed by \"make deps\""
    missing=1
  fi

  if [ "${missing}" -ne 0 ]; then
    exit 1
  fi

  if [ ! -d "${SCRIPT_DIR}/node_modules/playwright-core" ]; then
    (cd "${SCRIPT_DIR}" && npm ci --no-fund --no-audit)
  fi

  mkdir -p "${WORK_DIR}" "${SCREENSHOT_DIR}" "${OPERATIONS_CENTER_CONF}"
}

step_project() {
  log "Creating Incus project ${PROJECT}"
  incus project create "${PROJECT}"
  inc profile device add default eth0 nic network=incusbr0 name=eth0
  inc profile device add default root disk pool=default path=/
}

# Tutorial: deploy-incusos-cluster, "Get the Operations Center installation image" (command line tab).
step_oc_iso() {
  log "Getting the Operations Center installation image from the IncusOS image downloader"
  local seed="${WORK_DIR}/operations-center-seed.json"
  jq -n --arg cert "$(cat "${CLIENT_CERT}")" '{
    seeds: {
      install: {version: "1", force_install: false, force_reboot: false},
      applications: {version: "1", applications: [{name: "operations-center"}]},
      "operations-center": {version: "1", trusted_client_certificates: [$cert]}
    },
    type: "iso",
    architecture: "x86_64"
  }' > "${seed}"

  local path
  path=$(curl -sf -X POST -d @"${seed}" "https://incusos-customizer.linuxcontainers.org/1.0/images" | jq -r '.metadata.image')
  curl -sf -o "${WORK_DIR}/IncusOS_OperationsCenter.iso" --compressed "https://incusos-customizer.linuxcontainers.org${path}"
  inc storage volume import default "${WORK_DIR}/IncusOS_OperationsCenter.iso" IncusOS_OperationsCenter.iso --type=iso
}

# Tutorial: deploy-incusos-cluster, "Install Operations Center".
step_oc_install() {
  log "Installing Operations Center"
  install_vm OperationsCenter IncusOS_OperationsCenter.iso
}

sideloaded() {
  inc exec OperationsCenter -- grep -q " /usr/local/bin/operations-centerd " /proc/mounts
}

# Replaces the released daemon with OC_DAEMON until the next reboot, like the e2e tests do.
sideload_daemon() {
  local vm=OperationsCenter dir=/root/dev
  inc exec "${vm}" -- bash -c "mkdir -p ${dir} && (grep -q ' ${dir} ' /proc/mounts || mount -t tmpfs tmpfs ${dir})"
  inc exec "${vm}" -- bash -c "systemctl stop operations-center || true; umount -l /usr/local/bin/operations-centerd || true"
  inc file push "${OC_DAEMON}" "${vm}${dir}/operations-centerd"

  # IncusOS ships the C library, but not the other shared libraries of a local build.
  inc exec "${vm}" -- mkdir -p "${dir}/lib"
  local lib
  for lib in $(ldd "${OC_DAEMON}" | awk '$2 == "=>" && $3 ~ /^\// {print $3}' | grep -vE '/(libc|libm|libpthread|libdl|librt|libresolv)\.so'); do
    inc file push "$(readlink -f "${lib}")" "${vm}${dir}/lib/$(basename "${lib}")"
  done

  inc exec "${vm}" -- bash -c "mkdir -p /run/systemd/system/operations-center.service.d && printf '[Service]\nEnvironment=LD_LIBRARY_PATH=${dir}/lib\n' > /run/systemd/system/operations-center.service.d/sideload.conf && systemctl daemon-reload"
  # Let the local build apply its own default settings.
  inc exec "${vm}" -- sed -i '/^settings:/,/^[^ ]/{/^settings:/d;/^ /d}' /var/lib/operations-center/config.yml
  inc exec "${vm}" -- bash -c "mount -o bind ${dir}/operations-centerd /usr/local/bin/operations-centerd && systemctl start operations-center"
  wait_for "the local Operations Center daemon" curl -sfk "https://$(vm_ipv4 "${vm}"):8443/1.0"
}

# A reboot of the VM, for example for an update, restores the released daemon.
ensure_sideloaded() {
  if [ -z "${OC_DAEMON}" ] || sideloaded; then
    return
  fi

  log "Sideloading ${OC_DAEMON} again"
  sideload_daemon
}

step_oc_sideload() {
  if [ -z "${OC_DAEMON}" ]; then
    return
  fi

  log "Replacing the Operations Center daemon with ${OC_DAEMON}"
  sideload_daemon
}

# Tutorial: deploy-incusos-cluster, "Access Operations Center" (CLI tab).
step_oc_access() {
  log "Adding Operations Center as CLI remote"
  local url
  url="https://$(vm_ipv4 OperationsCenter):8443"
  echo "${url}" > "${OC_URL_FILE}"
  cp "${CLIENT_CERT}" "${OPERATIONS_CENTER_CONF}/client.crt"
  cp "${CLIENT_KEY}" "${OPERATIONS_CENTER_CONF}/client.key"
  if oc remote list -f json | jq -e '."tutorial-operations-center"' > /dev/null; then
    oc remote remove tutorial-operations-center
  fi

  oc remote add tutorial-operations-center "${url}" --auth-type tls --accept-certificate
  oc remote switch tutorial-operations-center
  wait_for "the Operations Center API" oc provisioning server list

  local version
  version=$(curl -sk "${url}/1.0" | jq -r '.metadata.server_version')
  echo "Operations Center version: ${version}"
  echo "${version}" > "${WORK_DIR}/operations-center-version"
  if [ -n "${EXPECTED_VERSION}" ] && [ "${version}" != "${EXPECTED_VERSION}" ]; then
    echo "expected version ${EXPECTED_VERSION}, got ${version}"
    exit 1
  fi
}

# Tutorial: setup-operations-center-ui, "Set up the web UI".
step_ui_login() {
  log "Screenshots: login"
  ui login
}

self_registered() {
  oc provisioning server list -f json | jq -e '[.[] | select(.name == "operations-center")] | length == 1'
}

# Tutorial: deploy-incusos-cluster, "Check the self-registration".
step_ui_self_registration() {
  wait_for "Operations Center to register itself" self_registered
  log "Screenshots: self-registration"
  ui self-registration
}

update_ready() {
  oc provisioning update list -f json | jq -e '[.[] | select(.update_status == "ready")] | length >= 1'
}

# Tutorial: deploy-incusos-cluster, "Wait for updates".
step_ui_updates() {
  wait_for "an update to be ready" update_ready
  log "Screenshots: updates"
  ui updates
}

# Tutorial: deploy-incusos-cluster, "Get the installation image for the servers".
step_ui_token() {
  log "Screenshots: issue a token and download the installation image"
  rm -f "${WORK_DIR}/IncusOS.iso"
  ui token
  ui download "${WORK_DIR}/IncusOS.iso"
  inc storage volume import default "${WORK_DIR}/IncusOS.iso" IncusOS.iso --type=iso
}

# Tutorial: deploy-incusos-cluster, "Install the servers".
step_incusos_install() {
  log "Installing ${SERVER_COUNT} servers"
  local pids=()
  for i in $(seq 1 "${SERVER_COUNT}"); do
    install_vm "$(printf "IncusOS%02d" "${i}")" IncusOS.iso &
    pids+=($!)
  done

  for pid in "${pids[@]}"; do
    wait "${pid}"
  done
}

servers_registered() {
  oc provisioning server list -f json | jq -e --argjson n "${SERVER_COUNT}" '[.[] | select(.server_type == "incus")] | length == $n'
}

# Tutorial: deploy-incusos-cluster, "Rename the servers (optional)".
step_ui_rename() {
  wait_for "all servers to register" servers_registered
  log "Screenshots: rename servers"

  # Map the generated server names to the VM names by their IP address.
  local args=()
  for i in $(seq 1 "${SERVER_COUNT}"); do
    local vm name
    vm=$(printf "IncusOS%02d" "${i}")
    name=$(oc provisioning server list -f json | jq -r --argjson addrs "$(vm_addresses "${vm}")" '.[] | select(.server_type == "incus") | select(.connection_url as $url | any($addrs[]; . as $a | $url | contains($a))) | .name')
    if [ -z "${name}" ]; then
      echo "no registered server found for ${vm}"
      return 1
    fi

    args+=("${name}" "${vm}")
  done

  ui rename "${args[@]}"
}

servers_ready() {
  oc provisioning server list -f json | jq -e --argjson n "${SERVER_COUNT}" '[.[] | select((.name | test("^IncusOS[0-9]+$")) and .server_status == "ready")] | length == $n'
}

cluster_ready() {
  oc provisioning cluster list -f json | jq -e '[.[] | select(.name == "tutorial-incusos-cluster" and .status == "ready")] | length == 1'
}

# Tutorial: deploy-incusos-cluster, "Create the cluster".
step_ui_cluster() {
  wait_for "all servers to be ready" servers_ready
  log "Screenshots: create cluster"
  local names=()
  for i in $(seq 1 "${SERVER_COUNT}"); do
    names+=("$(printf "IncusOS%02d" "${i}")")
  done

  ui cluster "https://$(vm_ipv4 IncusOS01):8443" "${names[@]}"
  wait_for "the cluster to be ready" cluster_ready
}

step_publish() {
  log "Copying screenshots to doc/images"
  cp -v "${SCREENSHOT_DIR}"/*.png "${REPO_DIR}/doc/images/"
}

step_cleanup() {
  log "Removing Incus project ${PROJECT} and ${WORK_DIR}"
  if incus project show "${PROJECT}" > /dev/null 2>&1; then
    # Answers the confirmation prompt.
    echo yes | incus project delete "${PROJECT}" --force
  fi

  rm -rf "${WORK_DIR}"
}

ALL_STEPS=(check project oc_iso oc_install oc_sideload oc_access ui_login ui_self_registration ui_updates ui_token incusos_install ui_rename ui_cluster publish)

if [ "$#" -eq 0 ]; then
  set -- "${ALL_STEPS[@]}"
fi

for step in "$@"; do
  if ! declare -F "step_${step}" > /dev/null; then
    echo "unknown step: ${step}, known steps: ${ALL_STEPS[*]} cleanup"
    exit 1
  fi

  if [ "${step}" != "check" ] && [ "${step}" != "cleanup" ]; then
    step_check > /dev/null
  fi

  "step_${step}"
done

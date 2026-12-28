package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"golang.org/x/sync/errgroup"
)

const (
	incusOSCustomizerURL            = "https://incusos-customizer.linuxcontainers.org"
	operationsCenterISOName         = "IncusOS_OperationsCenter.iso"
	operationsCenterVMName          = "OperationsCenter01"
	operationsCenterVMHealthTimeout = 2 * time.Minute
	instanceCreationStagger         = 5 * time.Second
	incusOSClusterName              = "incus-os-cluster"
)

// operationsCenterAllVMNames are the names of the shared Operations Center VMs.
// The first VM backs the remote e2e-test. The self update test uses its own VM.
var operationsCenterAllVMNames = []string{operationsCenterVMName, "OperationsCenter02", "OperationsCenter03"}

// operationsCenterVMNames returns the names of the Operations Center VMs, which
// the current run uses. With OPERATIONS_CENTER_E2E_TEST_OC_CLUSTER, they form
// a cluster.
func operationsCenterVMNames() []string {
	if ocCluster {
		return operationsCenterAllVMNames
	}

	return operationsCenterAllVMNames[:1]
}

// setupOperationsCenter prepares the selected Operations Center VMs. With
// OPERATIONS_CENTER_E2E_TEST_OC_CLUSTER, it forms the cluster or reuses it. It
// collects the coverage data of the daemons when owner ends. In a suite, owner
// is the suite. It outlives the scenario t.
func setupOperationsCenter(ctx context.Context, t *testing.T, owner *testing.T, tmpDir string) {
	t.Helper()

	stop := timeTrack(t)
	defer stop()

	// Older versions of the tests used the VM name OperationsCenter.
	removeOperationsCenterVMs(ctx, t, []string{"OperationsCenter"})

	fresh := getOperationsCenterIncusOSISO(ctx, t, tmpDir)

	importOperationsCenterIncusOSISOStorageVolume(ctx, t, tmpDir, fresh)

	names := operationsCenterVMNames()

	removeOperationsCenterVMs(ctx, t, slices.DeleteFunc(slices.Clone(operationsCenterAllVMNames), func(name string) bool {
		return slices.Contains(names, name)
	}))

	installed := prepareOperationsCenterVMs(ctx, t, tmpDir, names)

	if operationsCenterVMsNeedReinstall(ctx, t, tmpDir, names) {
		removeOperationsCenterVMs(ctx, t, names)

		installed = prepareOperationsCenterVMs(ctx, t, tmpDir, names)
	}

	registerOperationsCenterCoverageCleanup(owner, names)

	setupLocalOperationsCenterConfig(ctx, t, slices.Contains(installed, operationsCenterVMName))

	if ocCluster {
		ensureOperationsCenterCluster(ctx, t, tmpDir, names)
		assertOperationsCenterMembersSelfRegistration(ctx, t, names)
	} else {
		assertOperationsCenterSelfRegistration(t)
	}

	mustWaitUpdatesReady(ctx, t)
}

// stableTokenISOs returns the names of the ISOs, which prepareStableTokenISOs
// caches for token.
func stableTokenISOs(token string) []string {
	return []string{
		incusOSPreseededISOName(token),
		incusOSPreseededISOFromTokenSeedName(token),
	}
}

func cleanupIncusOSISOs(t *testing.T, tmpDir string, incusOSPreseededISOFilenames []string) func() {
	t.Helper()

	return func() {
		if noCleanup || (noCleanupOnError && t.Failed()) {
			return
		}

		// In t.Cleanup, t.Context() is canceled, so we need a detached context.
		ctx, cancel := context.WithTimeout(context.Background(), strechedTimeout(2*time.Minute))
		defer cancel()

		stop := timeTrack(t, "cleanup IncusOS ISOs")
		defer stop()

		for _, incusOSPreseededISOFilename := range incusOSPreseededISOFilenames {
			err := removeIncusOSISOWithContext(ctx, t, tmpDir, incusOSPreseededISOFilename)
			if err != nil {
				t.Logf("Failed to remove the ISO %q during cleanup: %v", incusOSPreseededISOFilename, err)
			}
		}
	}
}

// removeIncusOSISOWithContext removes the ISO file and its storage volume.
func removeIncusOSISOWithContext(ctx context.Context, t *testing.T, tmpDir string, incusOSPreseededISOFilename string) error {
	t.Helper()

	for _, filename := range []string{incusOSISOFingerprintName(incusOSPreseededISOFilename), incusOSPreseededISOFilename} {
		err := os.Remove(filepath.Join(tmpDir, filename))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	resp := runWithContext(ctx, t, `incus storage volume list default -f json | jq -r -e '[ .[] | select(.name == "%s") ] | length == 1'`, incusOSPreseededISOFilename)
	if !resp.Success() {
		return nil
	}

	return retryStorageCmdWithContext(ctx, t, fmt.Sprintf("delete the storage volume %q", incusOSPreseededISOFilename), `incus storage volume delete default %s`, incusOSPreseededISOFilename)
}

// prepareStableTokenISOs returns the ISO storage volumes, which install servers
// with a token of the stable channel. The server fromTokenSeed is installed from
// the ISO of a token seed, so this way of installing is covered as well. The
// registration scriptlet sets the description and the properties of the
// servers.
func prepareStableTokenISOs(fromTokenSeed string) func(ctx context.Context, t *testing.T, tmpDir string, names []string) map[string]string {
	return func(ctx context.Context, t *testing.T, tmpDir string, names []string) map[string]string {
		t.Helper()

		updateSystemSettingsWithRegistrationScriptlet(t, tmpDir)

		token := createProvisioningToken(t)

		isos := make(map[string]string, len(names))
		for _, name := range names {
			var iso string
			if name == fromTokenSeed {
				iso = createIncusOSPreseededISOFromTokenSeed(t, tmpDir, token)
			} else {
				iso = createIncusOSPreseededISO(t, tmpDir, token)
			}

			importIncusOSISOStorageVolume(t, tmpDir, iso)

			isos[name] = iso
		}

		return isos
	}
}

// prepareProdChannelISOs returns the ISO storage volume, which installs servers
// with a token of the prod channel. The prod channel holds the oldest update
// with a working ISO, so the servers have updates pending.
func prepareProdChannelISOs(ctx context.Context, t *testing.T, tmpDir string, names []string) map[string]string {
	t.Helper()

	token := createProvisioningTokenWithUpdateChannel(t, "prod", "")

	incusOSPreseededISOFilename := createIncusOSPreseededISO(t, tmpDir, token)

	importIncusOSISOStorageVolume(t, tmpDir, incusOSPreseededISOFilename)

	return sameISO(names, incusOSPreseededISOFilename)
}

// sameISO installs all the given servers from the same ISO storage volume.
func sameISO(names []string, iso string) map[string]string {
	isos := make(map[string]string, len(names))
	for _, name := range names {
		isos[name] = iso
	}

	return isos
}

func setupIncusOSFromManualUpload(names []string) func(ctx context.Context, t *testing.T, tmpDir string) {
	return func(ctx context.Context, t *testing.T, tmpDir string) {
		t.Helper()

		stop := timeTrack(t)
		defer stop()

		if oldestWorkingUpdateUUID(t, "(local)") == "" {
			err := os.WriteFile(filepath.Join(tmpDir, "create_manual_update.sh"), createManualUpdateScript, 0o700)
			require.NoError(t, err)

			mustRunWithTimeout(t, `cd %s && ./create_manual_update.sh`, 5*time.Minute, tmpDir)

			mustRunWithTimeout(t, `../bin/operations-center.linux.%s provisioning update add %s/manual_update.tar`, 5*time.Minute, cpuArch, tmpDir)
		}

		// Register cleanup
		t.Cleanup(cleanupIncusOS(t, names))
		t.Cleanup(channelCleanup(t, "manual"))

		token := createProvisioningTokenWithUpdateChannel(t, "manual", "(local)")

		incusOSPreseededISOFilename := createIncusOSPreseededISO(t, tmpDir, token)

		importIncusOSISOStorageVolume(t, tmpDir, incusOSPreseededISOFilename)

		createIncusOSInstances(ctx, t, sameISO(names, incusOSPreseededISOFilename))

		printServerList(t)
	}
}

func cleanupIncusOS(t *testing.T, names []string) func() {
	t.Helper()

	return func() {
		if noCleanup || (noCleanupOnError && t.Failed()) {
			return
		}

		// In t.Cleanup, t.Context() is canceled, so we need a detached context.
		ctx, cancel := context.WithTimeout(context.Background(), strechedTimeout(time.Duration(len(names))*6*time.Minute+time.Minute))
		defer cancel()

		stop := timeTrack(t, "cleanup IncusOS")
		defer stop()

		for _, name := range names {
			err := removeInstanceWithContext(ctx, t, name)
			if err != nil {
				t.Logf("Failed to remove instance %q during cleanup: %v", name, err)
			}
		}

		resp := runWithContext(ctx, t, `../bin/operations-center.linux.%s provisioning server list -f json | jq -r '.[] | select(.server_type == "incus") | .name'`, cpuArch)
		if !resp.Success() {
			t.Error(resp.Error())
		}

		for server := range strings.Lines(resp.OutputTrimmed()) {
			server = strings.TrimSpace(server)
			resp := runWithContext(ctx, t, `../bin/operations-center.linux.%s provisioning server remove %s`, cpuArch, server)
			if !resp.Success() {
				t.Error(resp.Error())
			}
		}
	}
}

// mustCreateCluster creates the cluster incus-os-cluster from the given
// servers.
func mustCreateCluster(t *testing.T, tmpDir string, channelName string, serverNames []string) {
	t.Helper()

	err := os.WriteFile(filepath.Join(tmpDir, "services.yaml"), incusOSClusterServicesConfig, 0o600)
	require.NoError(t, err)

	clientCertificate := getClientCertificate(t)

	err = os.WriteFile(
		filepath.Join(tmpDir, "application.yaml"),
		replacePlaceholders(
			incusOSClusterApplicationConfig,
			map[string]string{
				"$CLIENT_CERTIFICATE$": indent(clientCertificate, strings.Repeat(" ", 6)),
			},
		),
		0o600,
	)
	require.NoError(t, err)

	instanceIPs, _ := mustGetInstanceIPAndNames(t, serverNames)

	servers := strings.Join(serverNames, " --server-names ")

	t.Log("Create cluster")
	mustRun(t, `../bin/operations-center.linux.%s provisioning cluster add %s https://%s --server-names %s --channel %s --services-config %s --application-seed-config %s`, cpuArch, incusOSClusterName, net.JoinHostPort(instanceIPs[0], "8443"), servers, channelName, filepath.Join(tmpDir, "services.yaml"), filepath.Join(tmpDir, "application.yaml"))
}

func clusterCleanup(t *testing.T) func() {
	t.Helper()

	return func() {
		if noCleanup || (noCleanupOnError && t.Failed()) {
			return
		}

		// In t.Cleanup, t.Context() is canceled, so we need a detached context.
		ctx, cancel := context.WithTimeout(context.Background(), strechedTimeout(30*time.Second))
		defer cancel()

		stop := timeTrack(t, "cluster cleanup")
		defer stop()

		resp := runWithContext(ctx, t, `../bin/operations-center.linux.%s provisioning cluster list -f json | jq -r '.[].name'`, cpuArch)
		if !resp.Success() {
			t.Error(resp.Error())
			return
		}

		for cluster := range strings.Lines(resp.Output()) {
			cluster = strings.TrimSpace(cluster)
			resp := runWithContext(ctx, t, `../bin/operations-center.linux.%s provisioning cluster remove %s --force`, cpuArch, cluster)
			if !resp.Success() {
				t.Error(resp.Error())
			}
		}
	}
}

func cleanupTokenSeed(t *testing.T, token string, name string) func() {
	t.Helper()

	return func() {
		if noCleanup || (noCleanupOnError && t.Failed()) {
			return
		}

		// In t.Cleanup, t.Context() is canceled, so we need a detached context.
		ctx, cancel := context.WithTimeout(context.Background(), strechedTimeout(30*time.Second))
		defer cancel()

		stop := timeTrack(t, "cleanup token seed")
		defer stop()

		resp := runWithContext(ctx, t, `../bin/operations-center.linux.%s provisioning token seed remove %s %s`, cpuArch, token, name)
		if !resp.Success() {
			t.Logf("failed to cleanup token seed %s %q: %s", token, name, resp.Error())
		}
	}
}

func createTokenSeed(t *testing.T, token string, name string, seedFilename string) {
	t.Helper()

	resp := run(t, `../bin/operations-center.linux.%s provisioning token seed remove %s %s`, cpuArch, token, name)
	if resp.Success() {
		t.Logf("Removed left over token seed %q of token %q", name, token)
	}

	mustRun(t, `../bin/operations-center.linux.%s provisioning token seed add %s %s %s`, cpuArch, token, name, seedFilename)
}

func getClientCertificate(t *testing.T) string {
	t.Helper()

	homeDir, err := os.UserHomeDir()
	require.NoError(t, err)
	clientCertPath := filepath.Join(homeDir, ".config/incus/client.crt")

	if !isFile(clientCertPath) {
		stop := timeTrack(t)
		defer stop()

		resp := run(t, `incus remote generate-certificate`)
		require.NoError(t, resp.err)
	}

	clientCertificate, err := os.ReadFile(clientCertPath)
	require.NoError(t, err)

	return string(clientCertificate)
}

// getOperationsCenterIncusOSISO makes the IncusOS image of the Operations
// Center VM available in tmpDir and reports, whether it had to be downloaded.
func getOperationsCenterIncusOSISO(ctx context.Context, t *testing.T, tmpDir string) (fresh bool) {
	t.Helper()

	isoPath := filepath.Join(tmpDir, operationsCenterISOName)

	if isFile(isoPath) {
		err := errNotAnIncusOSImage(isoPath)
		if err == nil {
			return false
		}

		t.Logf("Discarding the cached Operations Center image: %v", err)
		require.NoError(t, os.Remove(isoPath))
	}

	stop := timeTrack(t)
	defer stop()

	clientCertificate := getClientCertificate(t)

	clientCertificateJSONString, err := json.Marshal(clientCertificate)
	require.NoError(t, err)

	operationsCenterSeed := replacePlaceholders(
		operationsCenterSeedTemplate,
		map[string]string{
			"$CLIENT_CERTIFICATE$": string(clientCertificateJSONString),
		},
	)

	imagesData := mustPostIncusOSCustomizerImages(ctx, t, operationsCenterSeed)

	mustDownloadIncusOSCustomizerFile(t, imagesData, "metadata.image", isoPath)

	err = errNotAnIncusOSImage(isoPath)
	if err != nil {
		fileResp := runWithContext(ctx, t, `ls -l %s; file %s`, isoPath, isoPath)
		t.Logf("The downloaded Operations Center image is not usable: %s", fileResp.Output())

		require.NoError(t, os.Remove(isoPath))
		require.NoError(t, err)
	}

	return true
}

// mustPostIncusOSCustomizerImages sends the image request body to the IncusOS
// customizer and returns its response.
func mustPostIncusOSCustomizerImages(ctx context.Context, t *testing.T, body []byte) []byte {
	t.Helper()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, incusOSCustomizerURL+"/1.0/images", bytes.NewBuffer(body))
	require.NoError(t, err)

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	imagesData, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	err = resp.Body.Close()
	require.NoError(t, err)

	require.Equalf(t, http.StatusOK, resp.StatusCode, "The IncusOS customizer rejected the image request: %s", tail(string(imagesData), 20))

	return imagesData
}

// mustDownloadIncusOSCustomizerFile downloads the file, which the field of the
// customizer response imagesData points to, to dest.
func mustDownloadIncusOSCustomizerFile(t *testing.T, imagesData []byte, field string, dest string) {
	t.Helper()

	downloadPath := gjson.GetBytes(imagesData, field).String()

	require.NotEmptyf(t, downloadPath, "The IncusOS customizer returned no path in %q: %s", field, tail(string(imagesData), 20))

	mustRunWithTimeout(t, `curl -fsSL -o %s --compressed --retry 3 --retry-connrefused --retry-delay 5 %s%s`, 5*time.Minute, dest, incusOSCustomizerURL, downloadPath)
}

// importOperationsCenterIncusOSISOStorageVolume imports the IncusOS image of the
// Operations Center VM as a storage volume.
func importOperationsCenterIncusOSISOStorageVolume(ctx context.Context, t *testing.T, tmpDir string, fresh bool) {
	t.Helper()

	storageVolumes := mustRun(t, "incus storage volume list default -f compact")
	volumeExists := strings.Contains(storageVolumes.Output(), operationsCenterISOName)

	if volumeExists && !fresh {
		return
	}

	stop := timeTrack(t)
	defer stop()

	if volumeExists {
		t.Logf("Replacing the storage volume %q with the freshly downloaded image", operationsCenterISOName)

		removeOperationsCenterVMs(ctx, t, operationsCenterAllVMNames)

		require.NoError(t, retryStorageCmdWithContext(ctx, t, fmt.Sprintf("delete the storage volume %q", operationsCenterISOName), `incus storage volume delete default %s`, operationsCenterISOName))
	}

	mustRunWithTimeout(t, `incus storage volume import default %s %s --type=iso`, 5*time.Minute, filepath.Join(tmpDir, operationsCenterISOName), operationsCenterISOName)
}

// prepareOperationsCenterVMs installs the VMs in names if necessary. It runs the
// local build in them. It returns the VMs that it installed.
func prepareOperationsCenterVMs(ctx context.Context, t *testing.T, tmpDir string, names []string) (installed []string) {
	t.Helper()

	installed = installOperationsCenterVMs(ctx, t, names)

	for _, name := range names {
		removeBootMedia(ctx, t, name)

		mustWaitAgentRunning(ctx, t, name)

		mustWaitExpectedLog(ctx, t, name, "incus-osd", "System is ready")
	}

	for _, name := range names {
		replaceOperationsCenterExecutable(t, tmpDir, name)
	}

	return installed
}

// removeOperationsCenterVMs removes the VMs in names. It skips VMs that do not
// exist.
func removeOperationsCenterVMs(ctx context.Context, t *testing.T, names []string) {
	t.Helper()

	for _, name := range names {
		status := mustInstanceStatus(ctx, t, name)
		if status == "" {
			continue
		}

		t.Logf("Removing the Operations Center VM %s", name)
		require.NoError(t, removeInstanceWithContext(ctx, t, name))
	}
}

// installOperationsCenterVMs installs missing or unusable VMs from one ISO,
// concurrently unless concurrentSetup is false.
func installOperationsCenterVMs(ctx context.Context, t *testing.T, names []string) (installed []string) {
	t.Helper()

	for _, name := range names {
		status := mustInstanceStatus(ctx, t, name)
		if status != "" && status != instanceStatusRunning {
			// The VM might be restarting. Wait for it before you recreate it.
			t.Logf("Operations Center VM %s is in status %q, waiting for it to become running", name, status)
			status = waitInstanceStatusRunning(ctx, t, name, 2*time.Minute)
		}

		if status == instanceStatusRunning && operationsCenterVMUsable(ctx, t, name) {
			continue
		}

		if status != "" {
			t.Logf("Operations Center VM %s is in status %q, removing it in order to install it from scratch", name, status)
			require.NoError(t, removeInstanceWithContext(ctx, t, name))
		}

		installed = append(installed, name)
	}

	if len(installed) == 0 {
		return nil
	}

	stop := timeTrack(t)
	defer stop()

	// Leave room for one more wait for the agent after a boot hang.
	timeout := 20*time.Minute + time.Duration(len(installed))*instanceCreationStagger
	if !concurrentSetup {
		timeout = time.Duration(int(timeout) * len(installed))
	}

	timeoutCtx, cancel := context.WithTimeout(ctx, strechedTimeout(timeout))
	defer cancel()

	errgrp, errgrpctx := errgroup.WithContext(timeoutCtx)
	if !concurrentSetup {
		errgrp.SetLimit(1)
	}

	for i, name := range installed {
		errgrp.Go(func() error {
			if concurrentSetup && i > 0 {
				err := sleepWithContext(errgrpctx, time.Duration(i)*instanceCreationStagger)
				if err != nil {
					return err
				}
			}

			err := installIncusOSInstance(errgrpctx, t, name, operationsCenterISOName)
			if err != nil {
				logVMDebugInfo(t, name)

				return fmt.Errorf("%s: %w", name, err)
			}

			return nil
		})
	}

	require.NoError(t, errgrp.Wait(), "Failed to install the Operations Center VMs %v", installed)

	return installed
}

// operationsCenterVMUsable reports whether the running VM name is usable. A VM
// is usable if its incus agent answers. The status alone is no evidence. A VM
// can be stuck at the boot manager of a boot media it can not boot. It then
// stays in the status "Running", and every test that reuses it fails the same
// way.
func operationsCenterVMUsable(ctx context.Context, t *testing.T, name string) bool {
	t.Helper()

	ctx, cancel := context.WithTimeout(ctx, strechedTimeout(operationsCenterVMHealthTimeout))
	defer cancel()

	err := waitAgentRunningWithContext(ctx, t, name)
	if err != nil {
		t.Logf("Operations Center VM %s is running, but not usable, installing it from scratch: %v", name, err)

		return false
	}

	return true
}

func removeBootMedia(ctx context.Context, t *testing.T, name string) {
	t.Helper()

	instanceHasBootMedia := mustRun(t, `incus config device list %s`, name)
	if !strings.Contains(instanceHasBootMedia.Output(), "boot-media") {
		return
	}

	stop := timeTrack(t)
	defer stop()

	require.NoError(t, stopInstanceWithContext(ctx, t, name))

	mustRun(t, `incus config device remove %s boot-media`, name)

	require.NoError(t, startInstanceWithContext(ctx, t, name))

	t.Logf("Waiting for Operations Center VM %s to be ready", name)
}

func replaceOperationsCenterExecutable(t *testing.T, tmpDir string, name string) {
	t.Helper()

	stop := timeTrack(t)
	defer stop()

	stageLocalOperationsCenterExecutable(t, name)
	resetOperationsCenterSettings(t, name)

	if testing.CoverMode() != "" {
		err := os.WriteFile(filepath.Join(tmpDir, "environment"), []byte(`GOCOVERDIR=/tmp/coverdata
`), 0o700)
		require.NoError(t, err)

		mustRun(t, `incus file push %s %s/etc/environment`, filepath.Join(tmpDir, "environment"), name)
		mustRun(t, `incus exec %s -- bash -c "rm -rf /tmp/coverdata; mkdir -p /tmp/coverdata"`, name)
	}

	startLocalOperationsCenterExecutable(t, name)
}

// resetOperationsCenterSettings removes the settings persisted by the previous
// daemon in the VM name, so the local build applies its own defaults. The
// daemon must be stopped. Keep the other sections. IncusOS sets the network and
// security configuration only once.
func resetOperationsCenterSettings(t *testing.T, name string) {
	t.Helper()

	mustRun(t, `incus exec %s -- sed -i '/^settings:/,/^[^ ]/{/^settings:/d;/^ /d}' /var/lib/operations-center/config.yml`, name)
}

// registerOperationsCenterCoverageCleanup collects the coverage data of the
// daemons in the VMs names when t ends. The setup registers it once, even if
// it prepares the VMs twice.
func registerOperationsCenterCoverageCleanup(t *testing.T, names []string) {
	t.Helper()

	if testing.CoverMode() == "" {
		return
	}

	for _, name := range names {
		t.Cleanup(func() {
			// Stop operations-centerd to flush coverage data.
			mustRunWithContext(context.Background(), t, `incus exec %s -- systemctl stop operations-center`, name)
			mustRunWithContext(context.Background(), t, `incus exec %s -- tar -czf - -C /tmp/coverdata . | tar -xzf - -C %s`, name, ocE2EGoCoverDir)
			mustRunWithContext(context.Background(), t, `incus exec %s -- systemctl start operations-center`, name)
		})
	}
}

// stageLocalOperationsCenterExecutable stops the daemon in the VM name and
// copies the local build to a tmpfs. Nothing is persisted, so a reboot of the
// VM restores the daemon shipped with IncusOS.
func stageLocalOperationsCenterExecutable(t *testing.T, name string) {
	t.Helper()

	mustRun(t, `incus exec %s -- bash -c "mkdir -p /root/dev/ && mount -t tmpfs tmpfs /root/dev/"`, name)
	mustRun(t, `incus exec %s -- bash -c "systemctl stop operations-center || true"`, name)
	mustRun(t, `incus exec %s -- bash -c "umount -l /usr/local/bin/operations-centerd || true"`, name)
	mustRun(t, `incus file push ../bin/operations-centerd %s/root/dev/operations-centerd`, name)
	mustRun(t, `../scripts/e2e/sideload-libs.sh ../bin/operations-centerd %s /root/dev/lib`, name)
}

// startLocalOperationsCenterExecutable bind mounts the staged local build over
// the daemon in the VM name and starts it.
func startLocalOperationsCenterExecutable(t *testing.T, name string) {
	t.Helper()

	mustRun(t, `incus exec %s -- bash -c "mount -o bind /root/dev/operations-centerd /usr/local/bin/operations-centerd && systemctl start operations-center"`, name)
}

// restartOperationsCenter restarts the daemons of the selected Operations
// Center VMs one after the other. It waits until the API and the cluster are
// ready again. In a cluster, the leader runs the background tasks, and every
// member can be the leader.
func restartOperationsCenter(ctx context.Context, t *testing.T, tmpDir string) {
	t.Helper()

	stop := timeTrack(t)
	defer stop()

	names := operationsCenterVMNames()

	var members []operationsCenterMember
	if ocCluster {
		members = mustTrustOperationsCenterMembers(ctx, t, tmpDir, names)
	}

	for _, name := range names {
		mustRunWithTimeout(t, `incus exec %s -- systemctl restart operations-center`, 3*time.Minute, name)

		if ocCluster {
			assertOperationsCenterClusterHealthy(ctx, t, members)
		}
	}

	success, err := waitForSuccessWithTimeout(ctx, t, "Operations Center API", `../bin/operations-center.linux.%s provisioning server list -f json`, time.Minute, cpuArch)
	require.NoError(t, err)
	require.True(t, success, "expect the Operations Center API to be available after the restart")
}

func setupLocalOperationsCenterConfig(ctx context.Context, t *testing.T, freshInstall bool) {
	t.Helper()

	stop := timeTrack(t)
	defer stop()

	homeDir, err := os.UserHomeDir()
	require.NoError(t, err)

	// Preparing local configuration for operations-center CLI
	err = os.MkdirAll(filepath.Join(homeDir, ".config/operations-center"), 0o700)
	require.NoError(t, err)
	mustRun(t, `cp %[1]s/.config/incus/client.* %[1]s/.config/operations-center/`, homeDir)

	// Adding Operations Center instance as remote
	operationsCenterHostPort := net.JoinHostPort(operationsCenterIPAddress(t), "8443")

	ctxWithTimeout, cancel := context.WithTimeout(ctx, strechedTimeout(60*time.Second))
	err = waitForTCPPort(ctxWithTimeout, t, operationsCenterHostPort, 1*time.Second)
	cancel()
	require.NoError(t, err)

	operationsCenterAddress := fmt.Sprintf("https://%s/", operationsCenterHostPort)

	remoteAddrResp := mustRun(t, `../bin/operations-center.linux.%s remote list -f json | jq -r '.["e2e-test"].addr // empty'`, cpuArch)
	remoteAddr := remoteAddrResp.OutputTrimmed()

	if remoteAddr != "" && (freshInstall || remoteAddr != operationsCenterAddress || operationsCenterRemoteNeedsRetrust(ctx, t)) {
		mustRun(t, `../bin/operations-center.linux.%s remote remove e2e-test`, cpuArch)
		remoteAddr = ""
	}

	if remoteAddr == "" {
		oc := fmt.Sprintf("../bin/operations-center.linux.%s", cpuArch)
		addOperationsCenterRemote(ctx, t, oc, "e2e-test", operationsCenterAddress)
	}

	resp := mustRun(t, `../bin/operations-center.linux.%s remote list`, cpuArch)
	fmt.Println(resp.Output())

	mustRun(t, `../bin/operations-center.linux.%s remote switch e2e-test`, cpuArch)
}

// addOperationsCenterRemote retries only while the daemon is starting. The
// open port does not mean the daemon is ready. It answers with 503 Service
// Unavailable until the security configuration is loaded. oc is the command
// prefix to run the CLI.
func addOperationsCenterRemote(ctx context.Context, t *testing.T, oc string, remoteName string, operationsCenterAddress string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(ctx, strechedTimeout(time.Minute))
	defer cancel()

	for {
		resp := runQuietWithContext(ctx, t, `%s remote add --accept-certificate %s %s`, oc, remoteName, operationsCenterAddress)
		if resp.Success() {
			return
		}

		if !strings.Contains(resp.Output(), "Operations Center is starting up") {
			t.Fatalf("Failed to add the Operations Center remote: %s", resp.Error())
		}

		select {
		case <-ctx.Done():
			t.Fatalf("Failed to add the Operations Center remote: %v: %s", ctx.Err(), resp.Error())

		case <-time.After(1 * time.Second):
		}
	}
}

func updateSystemSettingsWithRegistrationScriptlet(t *testing.T, tmpDir string) {
	t.Helper()

	err := os.WriteFile(filepath.Join(tmpDir, "operations_center_settings.yaml"), operationsCenterSettingsWithRegistrationScriptletYAML, 0o600)
	require.NoError(t, err)

	mustRun(t, `../bin/operations-center.linux.%s system settings edit < %s/operations_center_settings.yaml`, cpuArch, tmpDir)
}

func createProvisioningToken(t *testing.T) string {
	t.Helper()

	tokenResp := mustRun(t, `../bin/operations-center.linux.%s provisioning token list -f json | jq -r '[ .[] | select(.channel == "stable" and .uses_remaining > 20) ] | first | .uuid // empty'`, cpuArch)
	token := tokenResp.OutputTrimmed()
	if token == "" {
		stop := timeTrack(t)
		defer stop()

		mustRun(t, `../bin/operations-center.linux.%s provisioning token add --description "test" --uses 100`, cpuArch)
		tokenResp := mustRun(t, `../bin/operations-center.linux.%s provisioning token list -f json | jq -r '[ .[] | select(.channel == "stable" and .uses_remaining > 20) ] | first | .uuid'`, cpuArch)
		token = tokenResp.OutputTrimmed()
	}

	return token
}

// brokenISOVersions are the IncusOS releases, whose ISO does not boot. The
// tests, that install an older release, skip them. The list can be empty.
//
// With the normal release cadence of IncusOS, an entry can be removed after 3
// months. The image server normally no longer provides the release by then.
var brokenISOVersions = []string{
	"202612182214", // https://github.com/lxc/incus-os/issues/1588
}

// jqStringArray returns the values as jq array literal. Without values, it
// returns an empty array.
func jqStringArray(values []string) string {
	quoted := make([]string, 0, len(values))
	for _, value := range values {
		quoted = append(quoted, strconv.Quote(value))
	}

	return "[" + strings.Join(quoted, ", ") + "]"
}

// oldestWorkingUpdateUUID returns the UUID of the oldest ready update of the
// upstream stable channel with a working ISO. Without such an update, it
// returns an empty string.
func oldestWorkingUpdateUUID(t *testing.T, originFilter string) string {
	t.Helper()

	resp := mustRun(t, `../bin/operations-center.linux.%s provisioning update list -f json | jq -r '[ .[] | select(.update_status == "ready" and (.origin | contains("%s") ) and (.upstream_channels | index("stable")) and ([ .version ] - %s | length > 0) ) ] | sort_by(.version) | first | .uuid // empty'`, cpuArch, originFilter, jqStringArray(brokenISOVersions))

	return resp.OutputTrimmed()
}

func createProvisioningTokenWithUpdateChannel(t *testing.T, channelName string, originFilter string) string {
	t.Helper()

	channelProdResp := run(t, `../bin/operations-center.linux.%s provisioning channel list -f json | jq -e -r '[ .[]| select(.name == "%s") ] | length > 0'`, cpuArch, channelName)
	require.NoError(t, channelProdResp.err)
	if !channelProdResp.Success() {
		mustRun(t, `../bin/operations-center.linux.%s provisioning channel add %s`, cpuArch, channelName)
	}

	oldestUpdateUUID := oldestWorkingUpdateUUID(t, originFilter)
	require.NotEmpty(t, oldestUpdateUUID, "expect a ready update of the upstream stable channel with a working ISO")

	mustRun(t, `../bin/operations-center.linux.%s provisioning update assign-channels %s --channel stable,%s`, cpuArch, oldestUpdateUUID, channelName)

	tokenResp := mustRun(t, `../bin/operations-center.linux.%s provisioning token list -f json | jq -r '[ .[] | select(.channel == "%s" and .uses_remaining > 20) ] | first | .uuid // empty'`, cpuArch, channelName)
	token := tokenResp.OutputTrimmed()
	if token == "" {
		stop := timeTrack(t)
		defer stop()

		mustRun(t, `../bin/operations-center.linux.%s provisioning token add --description "test" --uses 50 --channel %s`, cpuArch, channelName)
		tokenResp := mustRun(t, `../bin/operations-center.linux.%s provisioning token list -f json | jq -r '[ .[] | select(.channel == "%s" and .uses_remaining > 20) ] | first | .uuid'`, cpuArch, channelName)
		token = tokenResp.OutputTrimmed()
	}

	return token
}

// channelCleanup assigns all the updates of the given channel to the stable
// channel only. The channel itself is kept, since the provisioning token of the
// channel and its cached ISO are reused by the next run.
func channelCleanup(t *testing.T, channelName string) func() {
	t.Helper()

	return func() {
		if noCleanup || (noCleanupOnError && t.Failed()) {
			return
		}

		// In t.Cleanup, t.Context() is canceled, so we need a detached context.
		ctx, cancel := context.WithTimeout(context.Background(), strechedTimeout(30*time.Second))
		defer cancel()

		stop := timeTrack(t, fmt.Sprintf("%s channel cleanup", channelName))
		defer stop()

		resp := runWithContext(ctx, t, `../bin/operations-center.linux.%s provisioning update list -f json | jq -r '.[] | select(.channels | index("%s")) | .uuid'`, cpuArch, channelName)
		if !resp.Success() {
			t.Error(resp.Error())
			return
		}

		for updateUUID := range strings.Lines(resp.Output()) {
			updateUUID = strings.TrimSpace(updateUUID)
			resp := runWithContext(ctx, t, `../bin/operations-center.linux.%s provisioning update assign-channels %s --channel stable`, cpuArch, updateUUID)
			if !resp.Success() {
				t.Error(resp.Error())
			}
		}
	}
}

func createIncusOSPreseededISO(t *testing.T, tmpDir string, token string) string {
	t.Helper()

	incusOSPreseededISOFilename := incusOSPreseededISOName(token)
	fingerprint := mustIncusOSISOFingerprint(t, token)

	if !mustReuseIncusOSISO(t, tmpDir, incusOSPreseededISOFilename, fingerprint) {
		generateIncusOSPreseededISO(t, tmpDir, token, incusOSPreseededISOFilename)
		writeIncusOSISOFingerprint(t, tmpDir, incusOSPreseededISOFilename, fingerprint)
	}

	return incusOSPreseededISOFilename
}

func incusOSPreseededISOName(token string) string {
	return fmt.Sprintf("IncusOS-preseeded-%s.iso", token)
}

func generateIncusOSPreseededISO(t *testing.T, tmpDir string, token string, incusOSPreseededISOFilename string) {
	t.Helper()

	stop := timeTrack(t)
	defer stop()

	err := os.WriteFile(filepath.Join(tmpDir, "incusos_seed.yaml"), incusOSSeedFileYAMLTemplate, 0o600)
	require.NoError(t, err)

	mustRunWithTimeout(t, `../bin/operations-center.linux.%[1]s provisioning token get-image %[2]s %[3]s/%[4]s %[3]s/incusos_seed.yaml`, 10*time.Minute, cpuArch, token, tmpDir, incusOSPreseededISOFilename)
}

func createIncusOSPreseededISOFromTokenSeed(t *testing.T, tmpDir string, token string) string {
	t.Helper()

	const tokenSeedName = "incus-os-cluster"

	incusOSPreseededISOFilename := incusOSPreseededISOFromTokenSeedName(token)
	fingerprint := mustIncusOSISOFingerprint(t, token)

	if !mustReuseIncusOSISO(t, tmpDir, incusOSPreseededISOFilename, fingerprint) {
		stop := timeTrack(t)
		defer stop()

		// The token seed only exists if the ISO is not cached.
		t.Cleanup(cleanupTokenSeed(t, token, tokenSeedName))

		seedFilename := filepath.Join(tmpDir, "incusos_seed.yaml")

		err := os.WriteFile(seedFilename, incusOSSeedFileYAMLTemplate, 0o600)
		require.NoError(t, err)

		createTokenSeed(t, token, tokenSeedName, seedFilename)
		mustRunWithTimeout(t, `../bin/operations-center.linux.%s provisioning token seed get-image %s %s %s/%s`, 10*time.Minute, cpuArch, token, tokenSeedName, tmpDir, incusOSPreseededISOFilename)
		writeIncusOSISOFingerprint(t, tmpDir, incusOSPreseededISOFilename, fingerprint)
	}

	return incusOSPreseededISOFilename
}

func incusOSPreseededISOFromTokenSeedName(token string) string {
	return fmt.Sprintf("IncusOS-preseeded-from-token-seed-%s.iso", token[:8])
}

// mustIncusOSISOFingerprint returns the certificate fingerprint of Operations
// Center and the version of the update, from which an ISO for token is
// generated.
func mustIncusOSISOFingerprint(t *testing.T, token string) string {
	t.Helper()

	channel := mustRun(t, `../bin/operations-center.linux.%s provisioning token list -f json | jq -r -e '.[] | select(.uuid == "%s") | .channel'`, cpuArch, token).OutputTrimmed()
	version := mustRun(t, `../bin/operations-center.linux.%s provisioning update list -f json | jq -r -e '[ .[] | select(.update_status == "ready" and (.channels | index("%s"))) ] | sort_by(.version) | last | .version'`, cpuArch, channel).OutputTrimmed()

	return mustServedOperationsCenterCertificateFingerprint(t.Context(), t) + "\n" + version
}

// incusOSISOFingerprintName returns the name of the file, which holds the
// result of mustIncusOSISOFingerprint for the ISO.
func incusOSISOFingerprintName(incusOSPreseededISOFilename string) string {
	return incusOSPreseededISOFilename + ".fingerprint"
}

// mustReuseIncusOSISO reports, whether the cached ISO has been generated with
// fingerprint. The seed pins the certificate, which Operations Center serves
// during the generation. The certificate changes, e.g. if Operations Center
// becomes clustered. A server installed from an ISO with another certificate
// can not register. An ISO of another update might not boot. An ISO with
// another fingerprint and its storage volume are removed.
func mustReuseIncusOSISO(t *testing.T, tmpDir string, incusOSPreseededISOFilename string, fingerprint string) bool {
	t.Helper()

	cachedFingerprint, err := os.ReadFile(filepath.Join(tmpDir, incusOSISOFingerprintName(incusOSPreseededISOFilename)))
	if err == nil && string(cachedFingerprint) == fingerprint && isFile(filepath.Join(tmpDir, incusOSPreseededISOFilename)) {
		return true
	}

	err = removeIncusOSISOWithContext(t.Context(), t, tmpDir, incusOSPreseededISOFilename)
	require.NoError(t, err, "Failed to remove the cached ISO %q, which has another fingerprint", incusOSPreseededISOFilename)

	return false
}

func writeIncusOSISOFingerprint(t *testing.T, tmpDir string, incusOSPreseededISOFilename string, fingerprint string) {
	t.Helper()

	err := os.WriteFile(filepath.Join(tmpDir, incusOSISOFingerprintName(incusOSPreseededISOFilename)), []byte(fingerprint), 0o600)
	require.NoError(t, err)
}

func importIncusOSISOStorageVolume(t *testing.T, tmpDir string, incusOSPreseededISOFilename string) {
	t.Helper()

	storageVolumes := mustRun(t, "incus storage volume list default -f compact")
	if !strings.Contains(storageVolumes.Output(), incusOSPreseededISOFilename) {
		stop := timeTrack(t)
		defer stop()

		mustRunWithTimeout(t, `incus storage volume import default %[1]s/%[2]s %[2]s --type=iso`, 5*time.Minute, tmpDir, incusOSPreseededISOFilename)
	}
}

// createIncusOSInstances installs a VM for each server of isos from the ISO
// storage volume of the server.
func createIncusOSInstances(ctx context.Context, t *testing.T, isos map[string]string) {
	t.Helper()

	names := slices.Sorted(maps.Keys(isos))

	stop := timeTrack(t)
	defer stop()

	// Leave room for one more wait for the agent after a boot hang, both
	// during and after the installation.
	timeout := 30*time.Minute + time.Duration(len(names))*3*time.Minute
	if !concurrentSetup {
		timeout = time.Duration(int(timeout) * len(names))
	}

	// Leave room for one reinstall from scratch, see below.
	timeout += 30 * time.Minute

	timeoutCtx, cancel := context.WithTimeout(ctx, strechedTimeout(timeout))
	defer cancel()

	errgrp, errgrpctx := errgroup.WithContext(timeoutCtx)
	if !concurrentSetup {
		errgrp.SetLimit(1)
	}

	for i, name := range names {
		errgrp.Go(func() (err error) {
			// Reduce the load during instance creation, attempt to mitigate the
			// "Failed to deactivate zvol." issue. Serialized instance creation
			// spreads the load by itself, so the stagger is only needed, if the
			// instances are created concurrently.
			if concurrentSetup && i > 0 {
				err = sleepWithContext(errgrpctx, time.Duration(i)*instanceCreationStagger)
				if err != nil {
					return err
				}
			}

			stop := timeTrack(t, fmt.Sprintf("createIncusOSInstance %s", name), "false")
			defer stop()

			defer func() {
				if err != nil {
					err = fmt.Errorf("%s: %w", name, err)
				}
			}()

			status, err := instanceStatusWithContext(errgrpctx, t, name)
			if err != nil {
				return err
			}

			if status != instanceStatusRunning {
				t.Logf("Setting up %s", name)

				// A left over instance, which is not running, might be in any
				// state, so remove it and install it from scratch.
				if status != "" {
					t.Logf("%s is in status %q, removing it in order to install it from scratch", name, status)

					err = removeInstanceWithContext(errgrpctx, t, name)
					if err != nil {
						return err
					}
				}

				err = installIncusOSInstance(errgrpctx, t, name, isos[name])

				// A restart in place does not help, if incus-osd fails during
				// the installation, since the VM keeps its partially written
				// disk and TPM state. So install it once more from scratch.
				if errors.Is(err, errIncusOSStartupFailed) && errgrpctx.Err() == nil {
					t.Logf("Reinstalling %s from scratch, since incus-osd failed to start during installation: %v", name, err)

					startupErr := err

					err = removeInstanceWithContext(errgrpctx, t, name)
					if err != nil {
						return fmt.Errorf("Failed to remove %q after a failed installation (%w): %w", name, startupErr, err)
					}

					// The debug information of the first attempt is already
					// logged. Collect it again, if the reinstalled VM fails.
					forgetVMDebugInfo(name)

					err = installIncusOSInstance(errgrpctx, t, name, isos[name])
					if err != nil {
						return fmt.Errorf("Failed to reinstall %q after a failed installation (%w): %w", name, startupErr, err)
					}
				}

				if err != nil {
					return err
				}
			}

			deviceListResp := runWithContext(errgrpctx, t, `incus config device list %s`, name)

			err = fmtRunErr(deviceListResp)
			if err != nil {
				return fmt.Errorf("Failed to list the devices of instance %q: %w", name, err)
			}

			if strings.Contains(deviceListResp.Output(), "boot-media") {
				t.Logf("Removing boot media from %s VM", name)

				err = stopInstanceWithContext(errgrpctx, t, name)
				if err != nil {
					return err
				}

				err = retryStorageCmdWithContext(errgrpctx, t, fmt.Sprintf("remove boot media of instance %q", name), `incus config device remove %s boot-media`, name)
				if err != nil {
					return err
				}

				err = startInstanceWithContext(errgrpctx, t, name)
				if err != nil {
					return err
				}
			}

			t.Logf("Waiting for %s to be ready", name)
			err = waitAgentRunningRetryBootHang(errgrpctx, t, name, strechedTimeout(5*time.Minute))
			if err != nil {
				return err
			}

			logWaitCtx, cancel := context.WithTimeout(errgrpctx, strechedTimeout(5*time.Minute))
			err = waitExpectedLogWithContext(logWaitCtx, t, name, "incus-osd", "System is ready", false)
			cancel()
			if err != nil {
				return err
			}

			return nil
		})
	}

	err := errgrp.Wait()
	if err != nil {
		logVMDebugInfo(t, names...)

		require.NoError(t, err, "Failed to create IncusOS VMs for e2e test")
	}

	// A new server registers with its hostname. Wait for these records only,
	// since the status of the other servers can change in the meantime.
	_, hostnames := mustGetInstanceIPAndNames(t, names)
	mustWaitInventoryReady(ctx, t, hostnames)

	renameServers(t, names)
}

// renameServers renames the records of the given servers from the hostname of
// their VM to the name of their VM. A server registers with its hostname.
func renameServers(t *testing.T, names []string) {
	t.Helper()

	incusServers := mustRun(t, `incus list -f json | jq -r '.[] | select(.name as $n | %s | index($n) ) | .name + "," + .state.os_info.hostname'`, asJSON(t, names))
	incusServerNameHostnamePairs := strings.Split(incusServers.OutputTrimmed(), "\n")
	if len(names) != len(incusServerNameHostnamePairs) {
		t.Fatalf("expected a server %v for each name %v", incusServerNameHostnamePairs, names)
	}

	for _, serverNameHostnamePair := range incusServerNameHostnamePairs {
		nameHostnamePair := strings.SplitN(serverNameHostnamePair, ",", 2)
		mustRunWithTimeout(t, `../bin/operations-center.linux.%s provisioning server rename %s %s`, 10*time.Second, cpuArch, nameHostnamePair[1], nameHostnamePair[0])
	}
}

// installIncusOSInstance creates the VM name, boots it from the preseeded ISO
// and waits for the installation to complete.
func installIncusOSInstance(ctx context.Context, t *testing.T, name string, incusOSPreseededISOFilename string) error {
	t.Helper()

	err := fmtRunErr(runWithContext(ctx, t, `incus init --empty --vm %s -c security.secureboot=false -c limits.cpu=%s -c limits.memory=%s -d root,size=%s -d root,io.cache=unsafe`, name, cpuCount, memorySize, diskSize))
	if err != nil {
		return err
	}

	err = fmtRunErr(runWithContext(ctx, t, `incus config device add %s vtpm tpm`, name))
	if err != nil {
		return err
	}

	err = fmtRunErr(runWithContext(ctx, t, `incus config device add %s boot-media disk pool=default source=%s boot.priority=10`, name, incusOSPreseededISOFilename))
	if err != nil {
		return err
	}

	err = fmtRunErr(runWithContext(ctx, t, `incus config set %s systemd.credential.fully-enable-incus-agent=true`, name))
	if err != nil {
		return err
	}

	err = startInstanceWithContext(ctx, t, name)
	if err != nil {
		return err
	}

	t.Logf("Waiting for %s to complete installation", name)
	err = waitAgentRunningRetryBootHang(ctx, t, name, strechedTimeout(5*time.Minute))
	if err != nil {
		return err
	}

	logWaitCtx, cancel := context.WithTimeout(ctx, strechedTimeout(10*time.Minute))
	defer cancel()

	return waitExpectedLogWithContext(logWaitCtx, t, "%s", "incus-osd", "IncusOS was successfully installed|System is ready", true, name)
}

func asJSON(t *testing.T, in any) string {
	t.Helper()

	b, err := json.Marshal(in)
	require.NoError(t, err)

	return string(b)
}

func printServerList(t *testing.T) {
	t.Helper()

	stop := timeTrack(t)
	defer stop()

	resp := mustRun(t, "../bin/operations-center.linux.%s provisioning server list", cpuArch)
	fmt.Println(resp.Output())
}

func printUpdateList(t *testing.T) {
	t.Helper()

	stop := timeTrack(t)
	defer stop()

	resp := mustRun(t, "../bin/operations-center.linux.%s provisioning update list", cpuArch)
	fmt.Println(resp.Output())
}

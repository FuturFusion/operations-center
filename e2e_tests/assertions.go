package e2e

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"github.com/FuturFusion/operations-center/shared/api"
)

func assertOperationsCenterSelfRegistration(t *testing.T) {
	t.Helper()

	t.Log("Assert operations-center is self-registered")

	resp := run(t, `../bin/operations-center.linux.%s provisioning server list -f json | jq -r -e '[ .[] | select(.name == "operations-center") ] | length == 1'`, cpuArch)
	require.NoError(t, resp.err, "expect operations-center to be self registered")
	if !resp.Success() {
		t.Errorf("expect operations-center to be self registered")
		fmt.Println("====[ Server List ]====")
		resp := mustRun(t, "../bin/operations-center.linux.%s provisioning server list", cpuArch)
		fmt.Println(resp.Output())
	}

	require.True(t, resp.Success(), "failed to assert self registration of operations-center")
}

// assertOperationsCenterMembersSelfRegistration asserts that every member in
// names is registered with its name.
func assertOperationsCenterMembersSelfRegistration(ctx context.Context, t *testing.T, names []string) {
	t.Helper()

	t.Logf("Assert the Operations Center members %v are self-registered", names)

	// A member registers itself after it joined the cluster.
	err := waitForCLIOutput(ctx, t, 2*time.Minute, func(output []byte) (bool, error) {
		return operationsCenterServersRegistered(output, names)
	}, `../bin/operations-center.linux.%s provisioning server list -f json`, cpuArch)
	require.NoError(t, err, "expect the Operations Center members %v to be self registered", names)
}

// operationsCenterServersRegistered reports whether output of the server list
// contains exactly the Operations Center servers in names.
func operationsCenterServersRegistered(output []byte, names []string) (bool, error) {
	var servers []struct {
		Name string         `json:"name"`
		Type api.ServerType `json:"server_type"`
	}

	err := json.Unmarshal(output, &servers)
	if err != nil {
		return false, fmt.Errorf("decode the servers: %w", err)
	}

	var registered []string
	for _, server := range servers {
		if server.Type == api.ServerTypeOperationsCenter {
			registered = append(registered, server.Name)
		}
	}

	slices.Sort(registered)

	return slices.Equal(registered, slices.Sorted(slices.Values(names))), nil
}

func assertServerRegistrationScriptletEffects(t *testing.T) {
	t.Helper()

	var resp cmdResponse
	success := true

	t.Log("Assert operations-center server registration scriptlet effects")

	resp = run(t, `../bin/operations-center.linux.%s provisioning server list -f json | jq -r -e '.[] | select(.name == "IncusOS01") | .description == "some description"'`, cpuArch)
	require.NoError(t, resp.err, "expect server description to be set by server registration scriptlet")
	if !resp.Success() {
		t.Errorf("expect server description to be set by server registration scriptlet")
		success = false
		resp = mustRun(t, `../bin/operations-center.linux.%s provisioning server list -f json | jq -r -e '.[] | select(.name == "IncusOS01")'`, cpuArch)
		fmt.Println(resp.Output())
	}

	resp = run(t, `../bin/operations-center.linux.%s provisioning server list -f json | jq -r -e '.[] | select(.name == "IncusOS01") | .properties.timezone == "UTC"'`, cpuArch)
	require.NoError(t, resp.err, "expect server properties to be set by server registration scriptlet")
	if !resp.Success() {
		t.Errorf("expect server properties to be set by server registration scriptlet")
		success = false
		resp = mustRun(t, `../bin/operations-center.linux.%s provisioning server list -f json | jq -r -e '.[] | select(.name == "IncusOS01")'`, cpuArch)
		fmt.Println(resp.Output())
	}

	require.True(t, success, "operations-center server registration scriptlet effects failed")
}

func assertOperationsCenterCliAdmin(t *testing.T) {
	t.Helper()

	var resp cmdResponse
	success := true

	t.Log("Assert operations-center cli admin")

	resp = run(t, `../bin/operations-center.linux.%s admin os show -f json | jq -r -e '.environment.os_name == "IncusOS"'`, cpuArch)
	require.NoError(t, resp.err, "expect operations center OS to be IncusOS")
	if !resp.Success() {
		t.Errorf("expect operations center OS to be IncusOS")
		success = false
		resp = mustRun(t, "../bin/operations-center.linux.%s admin os show -f json", cpuArch)
		fmt.Println(resp.Output())
	}

	resp = run(t, `../bin/operations-center.linux.%s admin os application list -f json | jq -r -e '(. | length >= 1) and ([ .[] | select(contains("operations-center")) ] | length == 1)'`, cpuArch)
	require.NoError(t, resp.err, "expect operations center application to be installed")
	if !resp.Success() {
		t.Errorf("expect operations center application to be installed")
		success = false
		resp = mustRun(t, "../bin/operations-center.linux.%s admin os application list -f json", cpuArch)
		fmt.Println(resp.Output())
	}

	resp = run(t, `../bin/operations-center.linux.%s admin os application show operations-center -f json | jq -r -e '.state.initialized'`, cpuArch)
	require.NoError(t, resp.err, "expect operations center application to be initialized")
	if !resp.Success() {
		t.Errorf("expect operations center application to be initialized")
		success = false
		resp = mustRun(t, "../bin/operations-center.linux.%s admin os application show operations-center -f json", cpuArch)
		fmt.Println(resp.Output())
	}

	resp = run(t, `../bin/operations-center.linux.%s admin os debug log -u operations-center -n 10`, cpuArch)
	require.NoError(t, resp.err, "expect operations center debug log to be fetchable")
	if !resp.Success() {
		t.Errorf("expect operations center debug log to be fetchable")
		success = false
		fmt.Println(resp.Output())
	}

	resp = run(t, `../bin/operations-center.linux.%s admin os debug processes | grep operations-center`, cpuArch)
	require.NoError(t, resp.err, "expect operations center process to be contained in the process output")
	if !resp.Success() {
		t.Errorf("expect operations center process to be contained in the process output")
		success = false
		resp := mustRun(t, "../bin/operations-center.linux.%s admin os debug processes", cpuArch)
		fmt.Println(resp.Output())
	}

	resp = run(t, `../bin/operations-center.linux.%s admin os service list -f json | jq -r -e '. | length > 0'`, cpuArch)
	require.NoError(t, resp.err, "expect operations center to have services")
	if !resp.Success() {
		t.Errorf("expect operations center to have services")
		success = false
		resp := mustRun(t, "../bin/operations-center.linux.%s admin os service list -f json", cpuArch)
		fmt.Println(resp.Output())
	}

	resp = run(t, `../bin/operations-center.linux.%s admin os system network show -f json | jq -r -e '. | keys | length >= 2'`, cpuArch)
	require.NoError(t, resp.err, "expect operations center to system network output to contain config and state")
	if !resp.Success() {
		t.Errorf("expect operations center to system network output to contain config and state")
		success = false
		resp := mustRun(t, "../bin/operations-center.linux.%s admin os system network show -f json", cpuArch)
		fmt.Println(resp.Output())
	}

	require.True(t, success, "operations-center cli admin assertions failed")
}

func assertOperationsCenterCliQuery(t *testing.T) {
	t.Helper()

	var resp cmdResponse
	success := true

	t.Log("Assert operations-center cli query")

	resp = run(t, `../bin/operations-center.linux.%s query /system/settings | jq -r -e '.metadata | keys | length > 0'`, cpuArch)
	require.NoError(t, resp.err, "expect operations center query command to work")
	if !resp.Success() {
		t.Errorf("expect operations center query command to work")
		success = false
		resp = mustRun(t, "../bin/operations-center.linux.%s query /system/settings", cpuArch)
		fmt.Println(resp.Output())
	}

	require.True(t, success, "operations-center cli query assertions failed")
}

func assertOperationsCenterCliSystem(t *testing.T) {
	t.Helper()

	var resp cmdResponse
	success := true

	t.Log("Assert operations-center cli system")

	// system network show (backup original value
	resp = mustRun(t, `../bin/operations-center.linux.%s system network show`, cpuArch)
	matches := regexp.MustCompile("(?m)^address: (.*)$").FindAllStringSubmatch(resp.Output(), -1)
	if len(matches) != 1 || len(matches[0]) != 2 {
		t.Fatalf("address match not found, got: %v", matches)
	}

	previousAddress := matches[0][1]

	// system network edit
	resp = run(t, `EDITOR='sed -i "s|^address: .*|address: https://127.0.0.1:8443|"' script -q -c '../bin/operations-center.linux.%s system network edit' /dev/null`, cpuArch)
	require.NoError(t, resp.err, "expect operations-center system network edit to work")
	if !resp.Success() {
		t.Errorf("expect operations-center system network edit to work")
		success = false
		fmt.Println(resp.Output())
	}

	// system network show
	resp = run(t, `../bin/operations-center.linux.%s system network show`, cpuArch)
	require.NoError(t, resp.err, "expect operations-center system network show to work")
	if !resp.Success() {
		t.Errorf("expect operations-center system network show to work")
		success = false
		fmt.Println(resp.Output())
	} else {
		require.Contains(t, resp.Output(), "address: https://127.0.0.1:8443")
	}

	// system network edit (reset)
	resp = run(t, `EDITOR='sed -i "s|^address: .*|address: %s|"' script -q -c '../bin/operations-center.linux.%s system network edit' /dev/null`, previousAddress, cpuArch)
	require.NoError(t, resp.err, "expect operations-center system network edit to work")
	if !resp.Success() {
		t.Errorf("expect operations-center system network edit to work")
		success = false
		fmt.Println(resp.Output())
	}

	// system security edit
	resp = run(t, `EDITOR='sed -i "/^trusted_tls_client_cert_fingerprints:/a\\  - ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"' script -q -c '../bin/operations-center.linux.%s system security edit' /dev/null`, cpuArch)
	require.NoError(t, resp.err, "expect operations-center system security edit to work")
	if !resp.Success() {
		t.Errorf("expect operations-center system security edit to work")
		success = false
		fmt.Println(resp.Output())
	}

	// system security show
	resp = run(t, `../bin/operations-center.linux.%s system security show`, cpuArch)
	require.NoError(t, resp.err, "expect operations-center system security show to work")
	if !resp.Success() {
		t.Errorf("expect operations-center system security show to work")
		success = false
		fmt.Println(resp.Output())
	} else {
		require.Contains(t, resp.Output(), "  - ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff")
	}

	// system security edit (reset)
	resp = run(t, `EDITOR='sed -i "/^  - ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff/d"' script -q -c '../bin/operations-center.linux.%s system security edit' /dev/null`, cpuArch)
	require.NoError(t, resp.err, "expect operations-center system security edit to work")
	if !resp.Success() {
		t.Errorf("expect operations-center system security edit to work")
		success = false
		fmt.Println(resp.Output())
	}

	// system settings edit
	resp = run(t, `EDITOR='sed -i "s|^log_level: .*|log_level: ERROR|"' script -q -c '../bin/operations-center.linux.%s system settings edit' /dev/null`, cpuArch)
	require.NoError(t, resp.err, "expect operations-center system settings edit to work")
	if !resp.Success() {
		t.Errorf("expect operations-center system settings edit to work")
		success = false
		fmt.Println(resp.Output())
	}

	// system settings show
	resp = run(t, `../bin/operations-center.linux.%s system settings show`, cpuArch)
	require.NoError(t, resp.err, "expect operations-center system settings show to work")
	if !resp.Success() {
		t.Errorf("expect operations-center system settings show to work")
		success = false
		fmt.Println(resp.Output())
	} else {
		require.Contains(t, resp.Output(), "log_level: ERROR")
	}

	// system settings edit (reset)
	resp = run(t, `EDITOR='sed -i "s|^log_level: .*|log_level: INFO|"' script -q -c '../bin/operations-center.linux.%s system settings edit' /dev/null`, cpuArch)
	require.NoError(t, resp.err, "expect operations-center system settings edit to work")
	if !resp.Success() {
		t.Errorf("expect operations-center system settings edit to work")
		success = false
		fmt.Println(resp.Output())
	}

	// system updates edit
	resp = run(t, `EDITOR='sed -i "s|^filter_expression: .*|filter_expression: \"true\"|"' script -q -c '../bin/operations-center.linux.%s system updates edit' /dev/null`, cpuArch)
	require.NoError(t, resp.err, "expect operations-center system updates edit to work")
	if !resp.Success() {
		t.Errorf("expect operations-center system updates edit to work")
		success = false
		fmt.Println(resp.Output())
	}

	// system updates show
	resp = run(t, `../bin/operations-center.linux.%s system updates show`, cpuArch)
	require.NoError(t, resp.err, "expect operations-center system updates show to work")
	if !resp.Success() {
		t.Errorf("expect operations-center system updates show to work")
		success = false
		fmt.Println(resp.Output())
	} else {
		require.Contains(t, resp.Output(), `filter_expression: "true"`)
	}

	// system updates edit (reset)
	resp = run(t, `EDITOR='sed -i "s|^filter_expression: .*|filter_expression: '\''\"stable\" in upstream_channels'\''|"' script -q -c '../bin/operations-center.linux.%s system updates edit' /dev/null`, cpuArch)
	require.NoError(t, resp.err, "expect operations-center system updates edit to work")
	if !resp.Success() {
		t.Errorf("expect operations-center system updates edit to work")
		success = false
		fmt.Println(resp.Output())
	}

	// system certificate show
	resp = run(t, `../bin/operations-center.linux.%s system certificate show`, cpuArch)
	require.NoError(t, resp.err, "expect operations-center system certificate show to work")
	if !resp.Success() {
		t.Errorf("expect operations-center system certificate show to work")
		success = false
		fmt.Println(resp.Output())
	} else {
		require.Contains(t, resp.Output(), "-----BEGIN CERTIFICATE-----")
		require.NotContains(t, resp.Output(), "PRIVATE KEY")
	}

	// system certificate show -f json
	resp = run(t, `../bin/operations-center.linux.%s system certificate show -f json | jq -e -r '.fingerprint | length == 64'`, cpuArch)
	require.NoError(t, resp.err, "expect operations-center system certificate show -f json to work")
	if !resp.Success() {
		t.Errorf("expect operations-center system certificate show -f json to work")
		success = false
		fmt.Println(resp.Output())
	}

	require.True(t, success, "operations-center cli system assertions failed")
}

func assertOperationsCenterCliUpdateCleanupAndRefresh(ctx context.Context, t *testing.T, tmpDir string) {
	t.Helper()

	// Updates in use by a server or uploaded are protected. Pending updates are
	// kept as well.
	protectedCmd := `../bin/operations-center.linux.%s provisioning update list -f json | jq -r --argjson inuse "$(../bin/operations-center.linux.%s provisioning server list -f json | jq -c '[ .[].version_data | .os.version, .os.version_next, .applications[]?.version ]')" '[ .[] | select((.update_status == "pending") or (.origin | endswith(" (local)")) or (.version as $v | $inuse | index($v))) | .uuid ] | sort | .[]'`
	protectedUpdates := strings.Fields(mustRun(t, protectedCmd, cpuArch, cpuArch).Output())

	mustRun(t, `../bin/operations-center.linux.%s provisioning update cleanup`, cpuArch)

	remainingUpdates := strings.Fields(mustRun(t, `../bin/operations-center.linux.%s provisioning update list -f json | jq -r '[ .[].uuid ] | sort | .[]'`, cpuArch).Output())
	require.Equal(t, protectedUpdates, remainingUpdates, "expect cleanup to keep exactly the protected updates")

	mustRun(t, `../bin/operations-center.linux.%s provisioning update cleanup --force`, cpuArch)

	// assert no updates
	mustRun(t, `../bin/operations-center.linux.%s provisioning update list -f json | jq -e -r '. | length == 0'`, cpuArch)

	// Without cached updates, a backup with the update files stays small.
	assertOperationsCenterCliSystemBackupWithUpdates(ctx, t, tmpDir)

	// Give Operations Center a little bit of time to update disk usage metadata
	time.Sleep(strechedTimeout(10 * time.Second))

	mustRun(t, `../bin/operations-center.linux.%s provisioning update refresh`, cpuArch)

	// wait for updates to become ready
	mustWaitUpdatesReady(ctx, t)
}

func assertOperationsCenterCliSystemBackupRestore(ctx context.Context, t *testing.T, tmpDir string) {
	t.Helper()

	t.Log("Assert operations-center cli system backup and restore")

	backupFile := filepath.Join(tmpDir, "operations-center-backup.tar.gz")
	t.Cleanup(func() {
		_ = os.Remove(backupFile)
	})

	// A cluster is backed up as a standalone server, the restore needs a standalone server.
	if ocCluster {
		mustRun(t, `../bin/operations-center.linux.%s system backup %s`, cpuArch, backupFile)

		resp := run(t, `../bin/operations-center.linux.%s system restore %s`, cpuArch, backupFile)
		require.False(t, resp.Success(), "expect restore to be rejected while clustered")
		require.Contains(t, resp.Output(), "Backup cannot be restored while Operations Center is clustered")

		return
	}

	readyUpdatesCmd := `../bin/operations-center.linux.%s provisioning update list -f json | jq -r '.[] | select(.update_status == "ready") | .uuid'`
	readyUpdates := strings.Fields(mustRun(t, readyUpdatesCmd, cpuArch).Output())

	tokenCmd := `../bin/operations-center.linux.%s provisioning token list -f json | jq -r '.[] | select(.description == "%s") | .uuid'`

	mustRun(t, `../bin/operations-center.linux.%s provisioning token add --description "backup-kept" --uses 1 --lifetime 1h`, cpuArch)
	keptToken := mustRun(t, tokenCmd, cpuArch, "backup-kept").OutputTrimmed()
	require.NotEmpty(t, keptToken)

	mustRun(t, `../bin/operations-center.linux.%s system backup %s`, cpuArch, backupFile)

	// Change the state after the backup.
	mustRun(t, `../bin/operations-center.linux.%s provisioning token remove %s`, cpuArch, keptToken)
	mustRun(t, `../bin/operations-center.linux.%s provisioning token add --description "backup-dropped" --uses 1 --lifetime 1h`, cpuArch)

	mustRun(t, `EDITOR='sed -i "s|^log_level: .*|log_level: ERROR|"' script -q -c '../bin/operations-center.linux.%s system settings edit' /dev/null`, cpuArch)

	resp := mustRun(t, `../bin/operations-center.linux.%s system settings show`, cpuArch)
	require.Contains(t, resp.Output(), "log_level: ERROR")

	// Operations Center restarts with the database of the backup.
	mustRestoreBackup(ctx, t, backupFile)

	require.Equal(t, keptToken, mustRun(t, tokenCmd, cpuArch, "backup-kept").OutputTrimmed(), "expect token removed after the backup to be restored")
	require.Empty(t, mustRun(t, tokenCmd, cpuArch, "backup-dropped").OutputTrimmed(), "expect token added after the backup to be gone")

	// The local configuration is not part of the restore.
	resp = mustRun(t, `../bin/operations-center.linux.%s system settings show`, cpuArch)
	require.Contains(t, resp.Output(), "log_level: ERROR")

	mustRun(t, `EDITOR='sed -i "s|^log_level: .*|log_level: INFO|"' script -q -c '../bin/operations-center.linux.%s system settings edit' /dev/null`, cpuArch)

	mustRun(t, `../bin/operations-center.linux.%s provisioning token remove %s`, cpuArch, keptToken)

	// The updates are not part of the backup, the restore keeps them.
	restoredUpdates := strings.Fields(mustRun(t, readyUpdatesCmd, cpuArch).Output())
	require.Subset(t, restoredUpdates, readyUpdates, "expect ready updates to be kept by the restore")
}

// assertOperationsCenterCliSystemBackupImages asserts, that the images are only
// part of a backup on request and that a restore without them removes them.
func assertOperationsCenterCliSystemBackupImages(ctx context.Context, t *testing.T, tmpDir string) {
	t.Helper()

	// Restores are refused while clustered, see assertOperationsCenterCliSystemBackupRestore.
	if ocCluster {
		return
	}

	t.Log("Assert operations-center cli system backup with images")

	const (
		imageOS      = "e2ebackup"
		imageVersion = "20260303"
		imageSize    = 64 * 1024
	)

	imageName := fmt.Sprintf("%s:1:%s:default", imageOS, cpuArch)

	workDir := filepath.Join(tmpDir, "backup-images")
	err := os.RemoveAll(workDir)
	require.NoError(t, err)

	err = os.MkdirAll(workDir, 0o700)
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = os.RemoveAll(workDir)
	})

	payloadSHA := mustWriteFileWithContent(t, filepath.Join(workDir, "rootfs.squashfs"), squashfsMagic, imageSize)
	mustRunWithTimeout(t, `../bin/operations-center.linux.%[1]s image incus add %[2]s/rootfs.squashfs --os %[3]s --release 1 --arch %[1]s --variant default --image-version %[4]s`, time.Minute, cpuArch, workDir, imageOS, imageVersion)

	withoutImages := filepath.Join(workDir, "backup-without-images.tar.gz")
	mustRun(t, `../bin/operations-center.linux.%s system backup %s`, cpuArch, withoutImages)

	entries := backupArchiveEntries(t, withoutImages)
	require.Equal(t, "backup.yaml", entries[0], "expect the manifest to be the first entry")
	require.NotContains(t, entries, "images/")
	require.NotContains(t, entries, "updates/")
	requireBackupManifest(t, withoutImages, false, false)

	withImages := filepath.Join(workDir, "backup-with-images.tar.gz")
	mustRun(t, `../bin/operations-center.linux.%s system backup --with-images %s`, cpuArch, withImages)

	entries = backupArchiveEntries(t, withImages)
	require.Contains(t, entries, "images/")
	require.NotContains(t, entries, "updates/")
	require.True(t, slices.ContainsFunc(entries, func(entry string) bool {
		return strings.HasPrefix(entry, "images/") && !strings.HasSuffix(entry, "/")
	}), "expect the image files in the backup")
	requireBackupManifest(t, withImages, true, false)

	imageCmd := `../bin/operations-center.linux.%s image incus list -f json | jq -r '.[] | select(.name == "%s") | .name'`

	// A restore without images removes the images present on the system.
	mustRestoreBackup(ctx, t, withoutImages)
	require.Empty(t, mustRun(t, imageCmd, cpuArch, imageName).OutputTrimmed(), "expect the image to be removed by a restore without images")

	// A restore with images brings back the image and its files.
	mustRestoreBackup(ctx, t, withImages)
	require.Equal(t, imageName, mustRun(t, imageCmd, cpuArch, imageName).OutputTrimmed(), "expect the image to be restored")

	downloaded := filepath.Join(workDir, "root.squashfs")
	mustRunWithTimeout(t, `../bin/operations-center.linux.%s image incus file %s %s root.squashfs %s`, time.Minute, cpuArch, imageName, imageVersion, downloaded)
	require.Equal(t, payloadSHA, mustSHA256(t, downloaded), "expect the restored image file to match the uploaded file")

	mustRun(t, `../bin/operations-center.linux.%s image incus remove %s`, cpuArch, imageName)
}

// assertOperationsCenterCliSystemBackupWithUpdates asserts the backup options
// for the cached update files. It runs while no update is cached, a backup of
// the cached update files is too large otherwise.
func assertOperationsCenterCliSystemBackupWithUpdates(ctx context.Context, t *testing.T, tmpDir string) {
	t.Helper()

	// Restores are refused while clustered, see assertOperationsCenterCliSystemBackupRestore.
	if ocCluster {
		return
	}

	t.Log("Assert operations-center cli system backup with updates")

	withUpdates := filepath.Join(tmpDir, "operations-center-backup-with-updates.tar.gz")
	complete := filepath.Join(tmpDir, "operations-center-backup-complete.tar.gz")
	t.Cleanup(func() {
		_ = os.Remove(withUpdates)
		_ = os.Remove(complete)
	})

	mustRun(t, `../bin/operations-center.linux.%s system backup --with-updates %s`, cpuArch, withUpdates)

	entries := backupArchiveEntries(t, withUpdates)
	require.Contains(t, entries, "updates/")
	require.NotContains(t, entries, "images/")
	requireBackupManifest(t, withUpdates, false, true)

	mustRun(t, `../bin/operations-center.linux.%s system backup --complete %s`, cpuArch, complete)

	entries = backupArchiveEntries(t, complete)
	require.Contains(t, entries, "updates/")
	require.Contains(t, entries, "images/")
	requireBackupManifest(t, complete, true, true)

	mustRestoreBackup(ctx, t, complete)
}

// backupArchiveEntries returns the names of the entries of the backup in archive order.
func backupArchiveEntries(t *testing.T, backupFile string) []string {
	t.Helper()

	entries := strings.Fields(mustRun(t, `tar -tzf %s`, backupFile).Output())
	require.NotEmpty(t, entries, "expect the backup to have entries")

	return entries
}

// requireBackupManifest asserts the optional content recorded in the manifest of the backup.
func requireBackupManifest(t *testing.T, backupFile string, withImages bool, withUpdates bool) {
	t.Helper()

	manifest := mustRun(t, `tar -xzOf %s backup.yaml`, backupFile).Output()
	require.Contains(t, manifest, fmt.Sprintf("with_images: %t", withImages))
	require.Contains(t, manifest, fmt.Sprintf("with_updates: %t", withUpdates))
}

// mustRestoreBackup restores the backup and waits until the restarted Operations Center has completed the restore.
func mustRestoreBackup(ctx context.Context, t *testing.T, backupFile string) {
	t.Helper()

	mustRun(t, `../bin/operations-center.linux.%s system restore %s`, cpuArch, backupFile)

	// The restore is staged in .restore, which is removed once the restore is completed. The log level might hide the log of the completion.
	ok, err := waitForSuccessWithTimeout(ctx, t, "restore completed", `incus exec %s -- test ! -e /var/lib/operations-center/.restore`, 2*time.Minute, operationsCenterVMNames()[0])
	require.NoError(t, err)
	require.True(t, ok, "expect Operations Center to complete the restore")
}

func assertOperationsCenterCliProvisioningTokenSeed(t *testing.T, tmpDir string) {
	t.Helper()

	t.Log("Assert operations-center cli provisioning token seed")

	t.Cleanup(tokenSeedCleanup(t))

	// Create token.
	mustRun(t, `../bin/operations-center.linux.%s provisioning token add --description "CRUD" --uses 1 --lifetime 1h`, cpuArch)
	tokenResp := mustRun(t, `../bin/operations-center.linux.%s provisioning token list -f json | jq -r '.[] | select(.description == "CRUD") | .uuid'`, cpuArch)
	token := tokenResp.OutputTrimmed()

	err := os.WriteFile(filepath.Join(tmpDir, "incusos_seed.yaml"), incusOSSeedFileYAMLTemplate, 0o600)
	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(tmpDir, "token_seed_put.yaml"), tokenSeedPutYAMLTemplate, 0o600)
	require.NoError(t, err)

	// Create seed.
	mustRun(t, `../bin/operations-center.linux.%s provisioning token seed add %s test %s/incusos_seed.yaml --public --description "CRUD seed"`, cpuArch, token, tmpDir)

	// List seeds.
	mustRun(t, `../bin/operations-center.linux.%s provisioning token seed list %s -f json | jq -e -r '. | length == 1'`, cpuArch, token)

	// Show seed
	mustRun(t, `../bin/operations-center.linux.%s provisioning token seed show %s test`, cpuArch, token)

	seed := mustRun(t, `../bin/operations-center.linux.%s provisioning token seed show %s test -f json`, cpuArch, token).Output()
	require.True(t, gjson.Get(seed, "public").Bool(), "expect created token seed to be public")
	require.Equal(t, "CRUD seed", gjson.Get(seed, "description").String(), "expect created token seed to have the given description")
	require.JSONEq(t, `["incus","debug"]`, gjson.Get(seed, "seeds.applications.applications.#.name").Raw, "expect created token seed to contain the applications of the seed file")

	// Edit seed.
	mustRun(t, `../bin/operations-center.linux.%s provisioning token seed edit %s test < %s/token_seed_put.yaml`, cpuArch, token, tmpDir)

	seed = mustRun(t, `../bin/operations-center.linux.%s provisioning token seed show %s test -f json`, cpuArch, token).Output()
	require.False(t, gjson.Get(seed, "public").Bool(), "expect edited token seed to be private")
	require.Equal(t, "E2E test token seed", gjson.Get(seed, "description").String(), "expect edited token seed to have the new description")
	require.JSONEq(t, `["incus"]`, gjson.Get(seed, "seeds.applications.applications.#.name").Raw, "expect edited token seed to contain the new applications")
	require.Equal(t, "Europe/Zurich", gjson.Get(seed, "seeds.network.time.timezone").String(), "expect edited token seed to contain the new timezone")

	// Rename seed.
	mustRun(t, `../bin/operations-center.linux.%s provisioning token seed rename %s test test-renamed`, cpuArch, token)
	mustRun(t, `../bin/operations-center.linux.%s provisioning token seed show %s test-renamed`, cpuArch, token)

	// Remove seed
	mustRun(t, `../bin/operations-center.linux.%s provisioning token seed remove %s test-renamed`, cpuArch, token)

	// Create seed.
	mustRun(t, `../bin/operations-center.linux.%s provisioning token seed add %s test2 %s/incusos_seed.yaml`, cpuArch, token, tmpDir)

	// Remove token with seed.
	mustRun(t, `../bin/operations-center.linux.%s provisioning token remove %s`, cpuArch, token)
}

func tokenSeedCleanup(t *testing.T) func() {
	t.Helper()

	return func() {
		if noCleanup || (noCleanupOnError && t.Failed()) {
			return
		}

		// In t.Cleanup, t.Context() is canceled, so we need a detached context.
		ctx, cancel := context.WithTimeout(context.Background(), strechedTimeout(30*time.Second))
		defer cancel()

		resp := runWithContext(ctx, t, `../bin/operations-center.linux.%s provisioning token list -f json | jq -r '.[] | select(.description == "CRUD") | .uuid'`, cpuArch)
		if !resp.Success() {
			return
		}

		token := resp.OutputTrimmed()
		resp = runWithContext(ctx, t, `../bin/operations-center.linux.%s provisioning token remove %s || true`, cpuArch, token)
		if !resp.Success() {
			t.Error(resp.Error())
			return
		}
	}
}

func assertOperationsCenterCliProvisioningClusterTemplate(t *testing.T, tmpDir string) {
	t.Helper()

	t.Log("Assert operations-center cli provisioning cluster-template")

	// Create cluster template.
	err := os.WriteFile(filepath.Join(tmpDir, "services_template.yaml"), incusOSClusterServicesConfigTemplate, 0o600)
	require.NoError(t, err)

	clientCertificate := getClientCertificate(t)

	err = os.WriteFile(
		filepath.Join(tmpDir, "application_template.yaml"),
		replacePlaceholders(
			incusOSClusterApplicationConfigTemplate,
			map[string]string{
				"$CLIENT_CERTIFICATE$": indent(clientCertificate, strings.Repeat(" ", 6)),
			},
		),
		0o600,
	)
	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(tmpDir, "variable_definition.yaml"), incusOSClusterTemplateVariableDefinition, 0o600)
	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(tmpDir, "variables.yaml"), incusOSClusterTemplateVariables, 0o600)
	require.NoError(t, err)

	mustRun(t, `../bin/operations-center.linux.%s provisioning cluster-template add test --services-config %s --application-seed-config %s --variables %s --description "Cluster template for incus-os-cluster"`, cpuArch, filepath.Join(tmpDir, "services_template.yaml"), filepath.Join(tmpDir, "application_template.yaml"), filepath.Join(tmpDir, "variable_definition.yaml"))

	// List cluster template.
	mustRun(t, `../bin/operations-center.linux.%s provisioning cluster-template list -f json | jq -e -r '. | length == 1'`, cpuArch)

	// Show cluster template.
	mustRun(t, `../bin/operations-center.linux.%s provisioning cluster-template show test`, cpuArch)

	// Remove cluster template.
	mustRun(t, `../bin/operations-center.linux.%s provisioning cluster-template remove test`, cpuArch)
}

func assertIncusRemote(t *testing.T, clusterName string, serverNames []string) {
	t.Helper()

	mustAddIncusRemote(t, clusterName)

	mustRun(t, `incus cluster list %s: -f json | jq -r -e '. | length == %d'`, clusterName, len(serverNames))

	// Every cluster member has its own source address pinned for the internal mesh network.
	resp := mustRun(t, `incus cluster list %s: -f json | jq -r '.[].server_name'`, clusterName)

	meshTunnelLocalAddresses := map[string]string{}
	for memberName := range strings.FieldsSeq(resp.Output()) {
		resp = mustRun(t, `incus network get %s:meshbr0 tunnel.mesh.local --target %s`, clusterName, memberName)
		localAddress := resp.OutputTrimmed()
		require.NotEmpty(t, localAddress, "expect tunnel.mesh.local to be set for cluster member %s", memberName)

		otherMemberName, ok := meshTunnelLocalAddresses[localAddress]
		require.False(t, ok, "expect tunnel.mesh.local %s of cluster member %s to be unique, also used by %s", localAddress, memberName, otherMemberName)

		meshTunnelLocalAddresses[localAddress] = memberName
	}
}

func assertInventory(t *testing.T, clusterName string, names []string) {
	t.Helper()

	var resp cmdResponse
	success := true

	t.Log("Assert inventory content after cluster creation")

	resp = run(t, `../bin/operations-center.linux.%s provisioning cluster list -f json | jq -r -e '[ .[] | select(.name == "%s") ] | length == 1'`, cpuArch, clusterName)
	require.NoError(t, resp.err, "expect 1 cluster entry with name %s", clusterName)
	if !resp.Success() {
		t.Errorf("expect 1 cluster entry with name %s", clusterName)
		success = false
		fmt.Println("====[ Cluster List ]====")
		resp := mustRun(t, "../bin/operations-center.linux.%s provisioning cluster list", cpuArch)
		fmt.Println(resp.Output())
	}

	resp = run(t, `../bin/operations-center.linux.%s provisioning server list -f json | jq -r -e '[ .[] | select(.cluster == "%s" and .server_type == "incus" and .server_status == "ready") ] | length == %d'`, cpuArch, clusterName, len(names))
	require.NoError(t, resp.err, "expect %d incus servers in ready state", len(names))
	if !resp.Success() {
		t.Errorf("expect %d incus servers in ready state", len(names))
		success = false
		fmt.Println("====[ Server List ]====")
		resp := mustRun(t, "../bin/operations-center.linux.%s provisioning server list", cpuArch)
		fmt.Println(resp.Output())
	}

	resp = run(t, `../bin/operations-center.linux.%s provisioning server list -f json | jq -r -e '[ .[] | select(.server_type == "operations-center" and .server_status == "ready") ] | length == %d'`, cpuArch, len(operationsCenterVMNames()))
	require.NoError(t, resp.err, "expect %d operations-center in ready state", len(operationsCenterVMNames()))
	if !resp.Success() {
		t.Errorf("expect %d operations-center in ready state", len(operationsCenterVMNames()))
		success = false
		fmt.Println("====[ Server List ]====")
		resp := mustRun(t, "../bin/operations-center.linux.%s provisioning server list", cpuArch)
		fmt.Println(resp.Output())
	}

	// Performing cluster resync of inventory data.
	mustRun(t, "../bin/operations-center.linux.%s provisioning cluster resync %s", cpuArch, clusterName)

	resp = run(t, `../bin/operations-center.linux.%s inventory network list -f json | jq -r -e '[ .[] | select(.cluster == "%s") | .name ] | length == 2'`, cpuArch, clusterName)
	require.NoError(t, resp.err, "expect 2 networks: incusbr0, meshbr0")
	if !resp.Success() {
		t.Error("expect 2 networks: incusbr0, meshbr0")
		success = false
		fmt.Println("====[ Network List ]====")
		resp = mustRun(t, "../bin/operations-center.linux.%s inventory network list", cpuArch)
		fmt.Println(resp.Output())
	}

	resp = run(t, `../bin/operations-center.linux.%s inventory profile list -f json | jq -r -e '[ .[] | select(.cluster == "%s") | .name ] | length == 2'`, cpuArch, clusterName)
	require.NoError(t, resp.err, "expect 2 profiles: default, internal")
	if !resp.Success() {
		t.Error("expect 2 profiles: default, internal")
		success = false
		fmt.Println("====[ Profile List ]====")
		resp = mustRun(t, "../bin/operations-center.linux.%s inventory profile list", cpuArch)
		fmt.Println(resp.Output())
	}

	resp = run(t, `../bin/operations-center.linux.%s inventory project list -f json | jq -r -e '[ .[] | select(.cluster == "%s") | .name ] | length == 2'`, cpuArch, clusterName)
	require.NoError(t, resp.err, "expect 2 projects: default, internal")
	if !resp.Success() {
		t.Error("expect 2 projects: default, internal")
		success = false
		fmt.Println("====[ Project List ]====")
		resp = mustRun(t, "../bin/operations-center.linux.%s inventory project list", cpuArch)
		fmt.Println(resp.Output())
	}

	resp = run(t, `../bin/operations-center.linux.%s inventory storage-pool list -f json | jq -r -e '[ .[] | select(.cluster == "%s") | .name ] | length == 1'`, cpuArch, clusterName)
	require.NoError(t, resp.err, "expect 1 storage pool: local")
	if !resp.Success() {
		t.Error("expect 1 storage pool: local")
		success = false
		fmt.Println("====[ Storage Pool List ]====")
		resp = mustRun(t, "../bin/operations-center.linux.%s inventory storage-pool list", cpuArch)
		fmt.Println(resp.Output())
	}

	resp = run(t, `../bin/operations-center.linux.%s inventory storage-volume list -f json | jq -r -e '[ .[] | select(.cluster == "%s") | .name ] | length == %d'`, cpuArch, clusterName, len(names)*3)
	require.NoError(t, resp.err, "expect 9 storage-volumes: images, backups and logs for each server of the cluster")
	if !resp.Success() {
		t.Error("expect 9 storage-volumes: images, backups and logs for each server of the cluster")
		success = false
		fmt.Println("====[ Storage Volume List ]====")
		resp = mustRun(t, "../bin/operations-center.linux.%s inventory storage-volume list", cpuArch)
		fmt.Println(resp.Output())
	}

	require.True(t, success, "inventory assertions failed")
}

func assertTerraformArtifact(t *testing.T, clusterName string) {
	t.Helper()

	var resp cmdResponse
	success := true

	tmpDir := t.TempDir()

	t.Log("List cluster artifacts")
	resp = run(t, `../bin/operations-center.linux.%[1]s provisioning cluster artifact list %[2]s -f json | jq -r -e '[ .[] | select(.cluster == "%[2]s") ] | length == 1'`, cpuArch, clusterName)
	require.NoError(t, resp.err, "expect 1 artifact for cluster %s: terraform-cofiguration", clusterName)
	if !resp.Success() {
		success = false
		fmt.Println("====[ Cluster List ]====")
		resp := mustRun(t, "../bin/operations-center.linux.%s provisioning cluster artifact list %s", cpuArch, clusterName)
		fmt.Println(resp.Output())
	}

	require.True(t, success, "terraform artifact assertion failed")

	t.Log("Fetch terraform-configuration cluster artifact")
	mustRun(t, `../bin/operations-center.linux.%s provisioning cluster artifact archive %s terraform-configuration %s/terraform.zip`, cpuArch, clusterName, tmpDir)

	t.Log("Uncompress terraform-configuration cluster artifact")
	mustRun(t, `unzip %[1]s/terraform.zip -d %[1]s`, tmpDir)

	t.Log("Terrafrom init")
	mustRun(t, `tofu -chdir=%s init`, tmpDir)

	t.Log("Terraform plan")
	mustRun(t, `tofu -chdir=%s plan`, tmpDir)
}

func assertWebsocketEventsInventoryUpdate(ctx context.Context, t *testing.T, clusterName string) {
	t.Helper()

	var resp cmdResponse
	success := true

	t.Log("Launch instance to trigger websocket event")
	mustRun(t, `incus launch images:alpine/edge %s:c1`, clusterName)

	t.Log("Wait for inventory update")
	ok, err := waitForSuccessWithTimeout(ctx, t, "instance list", `../bin/operations-center.linux.%s inventory instance list -f json | jq -r -e '[ .[] | select(.cluster == "%s") | .name ] | length == 1'`, 30*time.Second, cpuArch, clusterName)
	require.NoError(t, err, "expect 1 instance: c1")
	if !ok {
		success = false
		fmt.Println("====[ Instance List ]====")
		resp = mustRun(t, "../bin/operations-center.linux.%s inventory instance list", cpuArch)
		fmt.Println(resp.Output())
	}

	require.True(t, success, "inventory assertions failed after websocket events")
}

func assertClusterMembers(t *testing.T, clusterName string, clusterMembers []string) {
	t.Helper()

	printServerList(t)

	servers := mustRun(t, `../bin/operations-center.linux.%s provisioning server list -f json | jq -r '[ .[] | select(.cluster == %q and .server_type == "incus" and .server_status == "ready" and (.name as $n | %s | index($n) ) ) ] | .[].name'`, cpuArch, clusterName, asJSON(t, clusterMembers))
	serverNames := strings.Split(servers.OutputTrimmed(), "\n")
	if len(clusterMembers) != len(serverNames) {
		t.Fatalf("expected cluster %q to have a server %v for each name %v", clusterName, serverNames, clusterMembers)
	}
}

// assertServerDetachedFromCluster verifies, that the server record is kept in
// operations center, no longer being part of a cluster.
func assertServerDetachedFromCluster(t *testing.T, serverName string) {
	t.Helper()

	mustRun(t, `../bin/operations-center.linux.%s provisioning server list -f json | jq -r -e '[ .[] | select(.name == %q and .cluster == "") ] | length == 1'`, cpuArch, serverName)
}

// assertServerGone verifies, that the server record is removed from operations
// center.
func assertServerGone(t *testing.T, serverName string) {
	t.Helper()

	mustRun(t, `../bin/operations-center.linux.%s provisioning server list -f json | jq -r -e '[ .[] | select(.name == %q) ] | length == 0'`, cpuArch, serverName)
}

// assertClusterFactoryReset verifies, that the factory reset removed the
// cluster and with it the records of its servers.
func assertClusterFactoryReset(t *testing.T, clusterName string, serverNames []string) {
	t.Helper()

	resp := run(t, `../bin/operations-center.linux.%s provisioning cluster list -f json | jq -r -e '[ .[] | select(.name == %q) ] | length == 0'`, cpuArch, clusterName)
	require.NoError(t, resp.err)
	require.Truef(t, resp.Success(), "expect cluster %q to be removed by the factory reset", clusterName)

	for _, serverName := range serverNames {
		assertServerGone(t, serverName)
	}
}

// assertServersTimezone verifies the timezone, which the server registration
// scriptlet copies from the network config of the server to its properties.
func assertServersTimezone(ctx context.Context, t *testing.T, serverNames []string, timezone string) {
	t.Helper()

	for _, serverName := range serverNames {
		ok, err := waitForSuccessWithTimeout(ctx, t, fmt.Sprintf("timezone of %s", serverName),
			`../bin/operations-center.linux.%s provisioning server list -f json | jq -r -e '.[] | select(.name == %q) | .properties.timezone == %q'`,
			1*time.Minute, cpuArch, serverName, timezone)
		require.NoError(t, err)
		if !ok {
			printServerList(t)
		}

		require.Truef(t, ok, "expect server %q to have the timezone %q", serverName, timezone)
	}
}

// assertServersRunManualUpdate verifies, that the servers run an update, which
// has been uploaded manually and is assigned to the "manual" channel.
func assertServersRunManualUpdate(t *testing.T, serverNames []string) {
	t.Helper()

	resp := mustRun(t, `../bin/operations-center.linux.%s provisioning update list -f json | jq -r '[ .[] | select((.channels | index("manual")) and (.origin | contains("(local)")) and (.upstream_channels | index("stable"))) | .version ] | unique | .[]'`, cpuArch)
	manualVersions := strings.Fields(resp.Output())
	require.NotEmpty(t, manualVersions, "expect a manually uploaded update of the upstream stable channel to be assigned to the manual channel")

	for _, serverName := range serverNames {
		server := mustRun(t, `../bin/operations-center.linux.%s provisioning server list -f json | jq -c '.[] | select(.name == %q)'`, cpuArch, serverName).Output()
		require.Equalf(t, "manual", gjson.Get(server, "version_data.update_channel").String(), "expect server %q to report the manual update channel", serverName)
		require.Containsf(t, manualVersions, gjson.Get(server, "version_data.os.version").String(), "expect server %q to run a manually uploaded update", serverName)
	}
}

// assertClusterTemplateApplied verifies, that the cluster has been created with
// the variables of the cluster template applied. LVM_ENABLED is given
// explicitly, USER_UI_TITLE uses the default of the variable definition.
func assertClusterTemplateApplied(t *testing.T, clusterName string, serverNames []string) {
	t.Helper()

	for _, serverName := range serverNames {
		resp := run(t, `../bin/operations-center.linux.%s provisioning server os service show %s:lvm -f json | jq -r -e '.config.enabled == true'`, cpuArch, serverName)
		require.NoError(t, resp.err)
		require.Truef(t, resp.Success(), "expect LVM to be enabled on %q by the services config of the cluster template", serverName)
	}

	resp := mustRun(t, `incus config get %s: user.ui.title`, clusterName)
	require.Equal(t, "E2E Test IncusOS Cluster", resp.OutputTrimmed(), "expect UI title to be set from the default of the cluster template variable")
}

// assertRemovedServerToReappear waits for the removed server to register again
// with its hostname after the factory reset. It also waits for the server to
// become ready, so the next scenario can use it.
func assertRemovedServerToReappear(ctx context.Context, t *testing.T, hostname string) {
	t.Helper()

	t.Log("Wait for removed server to reappear in Operations Center after factory reset")
	ok, err := waitForSuccessWithTimeout(ctx, t, "instance list", `../bin/operations-center.linux.%s provisioning server list -f json | jq -r -e '[ .[] | select(.name == "%s" and .cluster == "" and .server_type == "incus" and .server_status == "ready") ] | length == 1'`, 5*time.Minute, cpuArch, hostname)
	require.NoErrorf(t, err, "expect the not clustered server %q", hostname)
	if !ok {
		fmt.Println("====[ Server List ]====")
		resp := mustRun(t, "../bin/operations-center.linux.%s provisioning server list", cpuArch)
		fmt.Println(resp.Output())
		t.FailNow()
	}
}

func assertOperationsCenterCliAdminDebugPprof(t *testing.T, tmpDir string) {
	t.Helper()

	t.Log("Assert operations-center cli admin debug pprof")

	// Disabled by default.
	resp := run(t, `../bin/operations-center.linux.%s admin debug pprof heap -o %s/heap.pprof`, cpuArch, tmpDir)
	require.NoError(t, resp.err)
	require.False(t, resp.Success(), "expect pprof to be disabled by default")
	require.Contains(t, resp.Output(), "pprof_enabled")

	// Enable pprof.
	mustRun(t, `EDITOR='sed -i "s|^pprof_enabled: .*|pprof_enabled: true|"' script -q -c '../bin/operations-center.linux.%s system settings edit' /dev/null`, cpuArch)
	t.Cleanup(func() {
		if noCleanup || (noCleanupOnError && t.Failed()) {
			return
		}

		// In t.Cleanup, t.Context() is canceled, so we need a detached context.
		ctx, cancel := context.WithTimeout(context.Background(), strechedTimeout(30*time.Second))
		defer cancel()

		mustRunWithContext(ctx, t, `EDITOR='sed -i "s|^pprof_enabled: .*|pprof_enabled: false|"' script -q -c '../bin/operations-center.linux.%s system settings edit' /dev/null`, cpuArch)
	})

	// Binary profile.
	mustRun(t, `../bin/operations-center.linux.%s admin debug pprof heap -o %s/heap.pprof`, cpuArch, tmpDir)
	mustRun(t, `gzip -t %s/heap.pprof`, tmpDir)

	// Text profile.
	mustRun(t, `../bin/operations-center.linux.%s admin debug pprof goroutine --debug 1 | grep "goroutine profile:"`, cpuArch)
}

func assertOperationsCenterMetrics(t *testing.T) {
	t.Helper()

	t.Log("Assert operations-center metrics endpoint")

	ocAPI := newOperationsCenterAPI(t)
	metricsURL := ocAPI.baseURL + "/metrics"

	disableMetrics := fmt.Sprintf(`EDITOR='sed -i "s|^metrics_enabled: .*|metrics_enabled: false|"' script -q -c '../bin/operations-center.linux.%s system settings edit' /dev/null`, cpuArch)
	enableMetrics := fmt.Sprintf(`EDITOR='sed -i "s|^metrics_enabled: .*|metrics_enabled: true|"' script -q -c '../bin/operations-center.linux.%s system settings edit' /dev/null`, cpuArch)

	// The metrics endpoint rejects an unauthenticated request.
	mustCurl(t, http.StatusUnauthorized, `-o /dev/null %s`, metricsURL)

	body := mustCurl(t, http.StatusOK, `%s %s`, ocAPI.clientAuth, metricsURL)
	require.Regexp(t, `(?m)^go_goroutines `, body, "expect the metrics endpoint to be enabled by default")
	require.Regexp(t, `(?m)^operations_center_http_requests_total\{.*route="/1\.0`, body, "expect the HTTP API metrics to be enabled by default and to carry the matched route")
	require.NotRegexp(t, `route="[^"]*[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-`, body, "expect the route label to hold the path pattern and not the request path")
	require.Regexp(t, `(?m)^operations_center_task_duration_seconds_count\{task="server_deployment"\} `, body, "expect the background task metrics to be exposed if daemon.task is enabled")
	require.Regexp(t, `(?m)^operations_center_task_interval_seconds\{task="server_deployment"\} `, body, "expect the leader to expose the interval of its running background tasks")
	require.Regexp(t, `(?m)^operations_center_servers\{status="ready",type="incus"\} \d+$`, body, "expect the state metrics to be enabled by default and to expose every server type and status")
	require.Regexp(t, `(?m)^operations_center_channels [1-9]\d*$`, body, "expect the default channel to be counted")

	body = mustCurl(t, http.StatusOK, `%s -H 'Accept: application/openmetrics-text; version=1.0.0' %s`, ocAPI.clientAuth, metricsURL)
	require.True(t, strings.HasSuffix(strings.TrimSpace(body), "# EOF"), "expect the OpenMetrics format to end with the end marker")

	mustRun(t, "%s", disableMetrics)
	t.Cleanup(func() {
		if noCleanup || (noCleanupOnError && t.Failed()) {
			return
		}

		// In t.Cleanup, t.Context() is canceled, so we need a detached context.
		ctx, cancel := context.WithTimeout(context.Background(), strechedTimeout(30*time.Second))
		defer cancel()

		mustRunWithContext(ctx, t, "%s", enableMetrics)
	})

	body = mustCurl(t, http.StatusBadRequest, `%s %s`, ocAPI.clientAuth, metricsURL)
	require.Contains(t, body, "metrics_enabled", "expect the disabled metrics endpoint to hint at the setting")

	mustRun(t, "%s", enableMetrics)

	body = mustCurl(t, http.StatusOK, `%s %s`, ocAPI.clientAuth, metricsURL)
	require.Regexp(t, `(?m)^go_goroutines `, body, "expect the metrics endpoint to serve metrics after it is enabled again")

	enableProvisioning := fmt.Sprintf(`EDITOR='sed -i "s|^  - runtime|  - provisioning|"' script -q -c '../bin/operations-center.linux.%s system settings edit' /dev/null`, cpuArch)
	disableProvisioning := fmt.Sprintf(`EDITOR='sed -i "s|^  - provisioning|  - runtime|"' script -q -c '../bin/operations-center.linux.%s system settings edit' /dev/null`, cpuArch)

	require.NotContains(t, body, "operations_center_component_", "expect the component metrics to be disabled by default")

	mustRun(t, "%s", enableProvisioning)
	t.Cleanup(func() {
		if noCleanup || (noCleanupOnError && t.Failed()) {
			return
		}

		// t.Context() is canceled in t.Cleanup. Use a detached context.
		ctx, cancel := context.WithTimeout(context.Background(), strechedTimeout(30*time.Second))
		defer cancel()

		mustRunWithContext(ctx, t, "%s", disableProvisioning)
	})

	mustCurl(t, http.StatusOK, `-o /dev/null %s %s`, ocAPI.clientAuth, ocAPI.baseURL+"/provisioning/servers")

	body = mustCurl(t, http.StatusOK, `%s %s`, ocAPI.clientAuth, metricsURL)
	require.Regexp(t, `(?m)^operations_center_component_calls_total\{component="provisioning\.server_service",`, body, "expect the calls of a service to be counted after its parent component is enabled")
	require.Regexp(t, `(?m)^operations_center_component_calls_total\{component="provisioning\.server_repo",`, body, "expect the calls of a repository to be counted after its parent component is enabled")

	mustRun(t, "%s", disableProvisioning)

	body = mustCurl(t, http.StatusOK, `%s %s`, ocAPI.clientAuth, metricsURL)
	require.NotContains(t, body, "operations_center_component_", "expect a disabled component to expose no metrics")

	tmpDir := t.TempDir()
	metricsCert := filepath.Join(tmpDir, "metrics.crt")
	metricsKey := filepath.Join(tmpDir, "metrics.key")
	metricsAuth := fmt.Sprintf("--cert %s --key %s", metricsCert, metricsKey)
	settingsURL := ocAPI.baseURL + "/system/settings"

	mustRun(t, `openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:secp384r1 -sha384 -nodes -days 1 -subj "/CN=metrics" -addext "extendedKeyUsage=clientAuth" -keyout %s -out %s`, metricsKey, metricsCert)
	resp := mustRun(t, `openssl x509 -in %s -noout -fingerprint -sha256 | cut -d= -f2 | tr -d ':' | tr 'A-F' 'a-f'`, metricsCert)
	metricsFingerprint := resp.OutputTrimmed()

	// The edit shows an empty list on the line of the key and a list with entries
	// as one entry per line. Adding and removing need different expressions.
	addMetricsFingerprint := `EDITOR='sed -i "s|^trusted_tls_metrics_client_cert_fingerprints: .*|trusted_tls_metrics_client_cert_fingerprints: [%s]|"' script -q -c '../bin/operations-center.linux.%s system security edit' /dev/null`
	removeMetricsFingerprint := `EDITOR='sed -i "/^  - %s/d"' script -q -c '../bin/operations-center.linux.%s system security edit' /dev/null`

	mustCurl(t, http.StatusUnauthorized, `-o /dev/null %s %s`, metricsAuth, metricsURL)

	mustRun(t, addMetricsFingerprint, metricsFingerprint, cpuArch)
	t.Cleanup(func() {
		if noCleanup || (noCleanupOnError && t.Failed()) {
			return
		}

		// t.Context() is canceled in t.Cleanup. Use a detached context.
		ctx, cancel := context.WithTimeout(context.Background(), strechedTimeout(30*time.Second))
		defer cancel()

		mustRunWithContext(ctx, t, removeMetricsFingerprint, metricsFingerprint, cpuArch)
	})

	body = mustCurl(t, http.StatusOK, `%s %s`, metricsAuth, metricsURL)
	require.Regexp(t, `(?m)^go_goroutines `, body, "expect the metrics endpoint to accept a metrics only certificate")

	resp = mustRun(t, `curl -sfk %s %s | jq -r .metadata.auth`, metricsAuth, ocAPI.baseURL)
	require.Equal(t, "tls", resp.OutputTrimmed(), "expect GET /1.0 to report the authentication method of a metrics only certificate")

	mustCurl(t, http.StatusForbidden, `-o /dev/null %s %s`, metricsAuth, settingsURL)

	mustRun(t, removeMetricsFingerprint, metricsFingerprint, cpuArch)

	resp = mustRun(t, `../bin/operations-center.linux.%s system security show`, cpuArch)
	require.NotContains(t, resp.Output(), metricsFingerprint, "expect the metrics only certificate to be removed from the security config")

	mustCurl(t, http.StatusUnauthorized, `-o /dev/null %s %s`, metricsAuth, metricsURL)
}

func assertSupportBundle(t *testing.T, tmpDir string, clusterName string, serverNames []string) {
	t.Helper()

	t.Log("Assert operations-center cli support bundle")

	bundles := []struct {
		args     string
		sections []string
	}{
		{
			args:     "cluster " + clusterName,
			sections: []string{"cluster/members.json", "cluster/instances.json"},
		},
		{
			args:     "instance " + clusterName + " c1",
			sections: []string{"instances/default/c1/instance.json", "instances/default/c1/volumes.json"},
		},
		{
			args:     "server " + serverNames[0],
			sections: []string{"cluster/members.json"},
		},
	}

	bundleDir, err := os.MkdirTemp(tmpDir, "support-bundle-*")
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = os.RemoveAll(bundleDir)
	})

	for i, bundle := range bundles {
		target := filepath.Join(bundleDir, fmt.Sprintf("support-bundle-%d.zip", i))
		mustRun(t, `../bin/operations-center.linux.%s support-bundle %s -o %s`, cpuArch, bundle.args, target)

		files, m := readSupportBundle(t, target)

		for _, section := range m.Sections {
			if section.Status != "ok" {
				t.Logf("Support bundle %q section %q: %s %s", bundle.args, section.Path, section.Status, section.Error)
			}
		}

		involved := serverNames
		if strings.HasPrefix(bundle.args, "server ") {
			involved = serverNames[:1]
		}

		expected := bundle.sections
		for _, name := range involved {
			if strings.HasPrefix(bundle.args, "instance ") && !slices.Contains(m.servers(), name) {
				continue
			}

			expected = append(expected,
				"servers/"+name+"/os/debug/journal.json",
				"servers/"+name+"/os/debug/incus-logs.tar.gz",
				"servers/"+name+"/os/system/security.json",
			)

			require.NotRegexp(t, `"encryption_recovery_keys":\s*\[`, files["servers/"+name+"/os/system/security.json"], "expect recovery keys to be redacted")
		}

		for _, section := range expected {
			require.Equal(t, "ok", m.status(section), "expect support bundle %q section %q to be collected", bundle.args, section)
		}
	}
}

type supportBundleManifest struct {
	Sections []struct {
		Path   string `json:"path"`
		Status string `json:"status"`
		Error  string `json:"error"`
	} `json:"sections"`
}

func (m supportBundleManifest) status(path string) string {
	for _, section := range m.Sections {
		if section.Path == path {
			return section.Status
		}
	}

	return "missing"
}

// servers returns the servers, for which data is collected.
func (m supportBundleManifest) servers() []string {
	var names []string
	for _, section := range m.Sections {
		if strings.HasPrefix(section.Path, "servers/") && strings.HasSuffix(section.Path, "/os/os.json") {
			names = append(names, strings.Split(section.Path, "/")[1])
		}
	}

	return names
}

// readSupportBundle returns the files of the support bundle relative to its root directory and the manifest.
func readSupportBundle(t *testing.T, filename string) (map[string]string, supportBundleManifest) {
	t.Helper()

	archive, err := zip.OpenReader(filename)
	require.NoError(t, err)
	defer func() {
		require.NoError(t, archive.Close())
	}()

	files := map[string]string{}
	for _, f := range archive.File {
		_, name, _ := strings.Cut(f.Name, "/")

		r, err := f.Open()
		require.NoError(t, err)

		content, err := io.ReadAll(r)
		require.NoError(t, err)
		require.NoError(t, r.Close())

		files[name] = string(content)
	}

	var m supportBundleManifest
	err = json.Unmarshal([]byte(files["manifest.json"]), &m)
	require.NoError(t, err)

	return files, m
}

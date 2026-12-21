package e2e

import (
	"context"
	"encoding/pem"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/shared/api"
)

const (
	// ocClusterBackupTokenDescription marks the token, which the restore brings back.
	ocClusterBackupTokenDescription = "oc-cluster-backup"

	// ocClusterRestoreTimeout covers the restart of the daemon with the restored state.
	ocClusterRestoreTimeout = 5 * time.Minute
)

// ocRestoreVMNames are the fresh Operations Center VMs, which the backup of the cluster is restored on.
var ocRestoreVMNames = []string{"OperationsCenterRestore01", "OperationsCenterRestore02", "OperationsCenterRestore03"}

// ocClusterBackupAndRestoreToNewCluster backs up the cluster, restores the
// backup on a freshly installed standalone Operations Center and scales it to
// a cluster of three members. The cluster of the tests stays untouched.
func ocClusterBackupAndRestoreToNewCluster(ctx context.Context, t *testing.T, tmpDir string) {
	t.Helper()

	stop := timeTrack(t)
	defer stop()

	members := mustTrustOperationsCenterMembers(ctx, t, tmpDir, operationsCenterVMNames())

	// The restored copy would point the managed servers at itself.
	managed := mustRun(t, `%s provisioning server list -f json | jq -r '.[] | select(.server_type != "%s") | .name'`, members[0].oc, api.ServerTypeOperationsCenter).OutputTrimmed()
	if managed != "" {
		t.Skipf("The cluster manages servers that a restored copy would take over: %s", strings.Join(strings.Fields(managed), ", "))
	}

	// Leftovers of a previous run would be reused as they are.
	removeOperationsCenterVMs(ctx, t, ocRestoreVMNames)
	t.Cleanup(ocRestoreVMsCleanup(t))

	prepareOperationsCenterVMs(ctx, t, tmpDir, ocRestoreVMNames)
	registerOperationsCenterCoverageCleanup(t, ocRestoreVMNames)

	tokenUUID := mustAddClusterBackupToken(t, members[0])

	imageName, imageSHA := mustUploadMembershipImage(t, tmpDir, members[1])

	imageStoredBy := mustOperationsCenterVMsWithFile(t, membershipImageFile())
	require.Len(t, imageStoredBy, 1, "expect the image to be stored by a single member")

	// The backup reads the image from the member, which stores it.
	backupMember := otherOperationsCenterMembers(members, imageStoredBy[0])[0]
	clusterCertificate := mustServedCertificate(ctx, t, backupMember.address)

	backupFile := filepath.Join(tmpDir, "oc-cluster-backup.tar.gz")
	require.NoError(t, os.RemoveAll(backupFile))
	t.Cleanup(func() {
		_ = os.Remove(backupFile)
	})

	t.Logf("Back up the cluster through %s, the image is stored by %s", backupMember.name, imageStoredBy[0])

	mustRunWithTimeout(t, `%s system backup --with-images %s`, 10*time.Minute, backupMember.oc, backupFile)

	assertClusterBackupContent(t, backupFile, clusterCertificate)

	restored := mustTrustOperationsCenterMember(ctx, t, tmpDir, ocRestoreVMNames[0])
	mustRun(t, `%s cluster members list -f json | jq -e 'length == 0'`, restored.oc)

	t.Logf("Restore the backup on the standalone %s", restored.name)

	restored = mustRestoreClusterBackup(ctx, t, tmpDir, restored, backupFile, clusterCertificate)

	mustRun(t, `%s cluster members list -f json | jq -e 'length == 0'`, restored.oc)
	assertOperationsCenterServersRegisteredOn(ctx, t, restored, []string{api.ServerNameOperationsCenter})
	mustRun(t, `%s provisioning token list -f json | jq -e '[ .[] | select(.uuid == "%s" and .description == "%s") ] | length == 1'`, restored.oc, tokenUUID, ocClusterBackupTokenDescription)
	assertImageServedByMembers(t, tmpDir, []operationsCenterMember{restored}, imageName, imageSHA)

	// The backup holds the address of the previous cluster.
	mustRun(t, `%[1]s system network show | sed "s|^address: .*|address: https://%[2]s|" | %[1]s system network edit`, restored.oc, restored.address)

	t.Logf("Scale %s to a cluster of %v", restored.name, ocRestoreVMNames)

	formOperationsCenterCluster(ctx, t, tmpDir, ocRestoreVMNames)

	newMembers := mustTrustOperationsCenterMembers(ctx, t, tmpDir, ocRestoreVMNames)
	assertOperationsCenterClusterHealthy(ctx, t, newMembers)
	assertOperationsCenterServersRegisteredOn(ctx, t, newMembers[len(newMembers)-1], ocRestoreVMNames)

	for _, member := range newMembers {
		mustRun(t, `%s provisioning token list -f json | jq -e '[ .[] | select(.uuid == "%s") ] | length == 1'`, member.oc, tokenUUID)
	}

	assertImageServedByMembers(t, tmpDir, newMembers, imageName, imageSHA)

	// The restore of the backup does not affect the cluster of the tests.
	assertOperationsCenterClusterHealthy(ctx, t, members)

	mustRun(t, `%s provisioning token remove %s`, members[0].oc, tokenUUID)
	mustRun(t, `%s image incus remove %s`, members[0].oc, imageName)
}

// mustAddClusterBackupToken adds a token through member and returns its UUID.
func mustAddClusterBackupToken(t *testing.T, member operationsCenterMember) string {
	t.Helper()

	listUUIDs := func() []string {
		return strings.Fields(mustRun(t, `%s provisioning token list -f json | jq -r '.[].uuid'`, member.oc).Output())
	}

	before := listUUIDs()

	mustRun(t, `%s provisioning token add --description %s --uses 1 --lifetime 1h`, member.oc, ocClusterBackupTokenDescription)

	added := slices.DeleteFunc(listUUIDs(), func(uuid string) bool {
		return slices.Contains(before, uuid)
	})
	require.Len(t, added, 1, "expect a single new token")

	tokenUUID := added[0]

	t.Cleanup(leftoverCleanup(t, "token "+tokenUUID, `%s provisioning token remove %s`, member.oc, tokenUUID))

	return tokenUUID
}

// assertOperationsCenterServersRegisteredOn waits until member lists exactly the Operations Center servers in names.
func assertOperationsCenterServersRegisteredOn(ctx context.Context, t *testing.T, member operationsCenterMember, names []string) {
	t.Helper()

	err := waitForCLIOutput(ctx, t, 2*time.Minute, func(output []byte) (bool, error) {
		return operationsCenterServersRegistered(output, names)
	}, `%s provisioning server list -f json`, member.oc)
	require.NoError(t, err, "expect %s to list the Operations Center servers %v", member.name, names)
}

// assertClusterBackupContent asserts that the backup holds the image file and the cluster certificate as server certificate.
func assertClusterBackupContent(t *testing.T, backupFile string, clusterCertificate []byte) {
	t.Helper()

	entries := backupArchiveEntries(t, backupFile)
	imageEntry := strings.TrimPrefix(membershipImageFile(), ocDataDir+"/")
	require.True(t, slices.Contains(entries, imageEntry), "expect the backup to hold %s", imageEntry)
	requireBackupManifest(t, backupFile, true, false)

	block, _ := pem.Decode([]byte(mustRun(t, `tar -xzOf %s server.crt`, backupFile).Output()))
	require.NotNil(t, block, "expect a PEM encoded server certificate in the backup")
	require.Equal(t, clusterCertificate, block.Bytes, "expect the cluster certificate as server certificate in the backup")
}

// mustRestoreClusterBackup restores the backup on member and waits until it presents the certificate of the backup.
func mustRestoreClusterBackup(ctx context.Context, t *testing.T, tmpDir string, member operationsCenterMember, backupFile string, certificate []byte) operationsCenterMember {
	t.Helper()

	mustRunWithTimeout(t, `%s system restore %s`, 10*time.Minute, member.oc, backupFile)

	// The restore is staged in .restore, which is removed once the restore is completed.
	ok, err := waitForSuccessWithTimeout(ctx, t, "restore completed", `incus exec %s -- test ! -e %s/.restore`, ocClusterRestoreTimeout, member.name, ocDataDir)
	require.NoError(t, err)
	require.True(t, ok, "expect %s to complete the restore", member.name)

	mustWaitServedCertificate(ctx, t, member.address, func(served []byte) bool {
		return slices.Equal(served, certificate)
	})

	return mustTrustOperationsCenterMember(ctx, t, tmpDir, member.name)
}

// ocRestoreVMsCleanup removes the VMs, which the backup of the cluster has been restored on.
func ocRestoreVMsCleanup(t *testing.T) func() {
	t.Helper()

	return func() {
		if noCleanup || (noCleanupOnError && t.Failed()) {
			return
		}

		// In t.Cleanup, t.Context() is canceled, so we need a detached context.
		ctx, cancel := context.WithTimeout(context.Background(), strechedTimeout(time.Duration(len(ocRestoreVMNames))*6*time.Minute))
		defer cancel()

		for _, name := range ocRestoreVMNames {
			err := removeInstanceWithContext(ctx, t, name)
			if err != nil {
				t.Logf("Failed to remove instance %q during cleanup: %v", name, err)
			}
		}
	}
}

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/shared/api"
)

// deployBIOSProfileName is the name of the BIOS profile handed in with the
// deployment.
const deployBIOSProfileName = "incus-redfish-proxy"

// deployTokenSeedName returns the name of the token seed an instance is
// deployed from. Each instance has its own, since the deployments can share
// the token.
func deployTokenSeedName(name string) string {
	return "incus-os-deploy-" + strings.ToLower(name)
}

// serverDeployments deploys a server for every profile. Up to
// redfishParallel deployments run at the same time. Each deployment runs a VM
// with cpuCount CPUs, memorySize memory and diskSize disk. Each one has
// its own instance and its own Redfish proxy. An instance name is used again,
// once its deployment has ended.
func serverDeployments(profiles []redfishProfile) func(ctx context.Context, t *testing.T, tmpDir string) {
	return func(ctx context.Context, t *testing.T, tmpDir string) {
		t.Helper()

		names := make(chan string, redfishParallel)
		for i := range redfishParallel {
			names <- fmt.Sprintf("IncusOS%02d", i+1)
		}

		var wg sync.WaitGroup

		for _, profile := range profiles {
			// Taking the name here starts the deployments in the order of the
			// profiles.
			name := <-names

			wg.Go(func() {
				defer func() { names <- name }()

				t.Run(profile.name, func(t *testing.T) {
					setupEmptyInstance(name)(ctx, t, tmpDir)
					serverDeployment(name, profile)(ctx, t, tmpDir)
				})
			})
		}

		wg.Wait()
	}
}

// setupEmptyInstance creates an Incus instance without any operating system,
// which is the equivalent of a server as it is delivered.
func setupEmptyInstance(name string) func(ctx context.Context, t *testing.T, tmpDir string) {
	return func(ctx context.Context, t *testing.T, tmpDir string) {
		t.Helper()

		stop := timeTrack(t, "setupEmptyInstance "+name)
		defer stop()

		// The cleanups only touch this instance and this server, since other
		// deployments run at the same time.
		t.Cleanup(serverDeploymentCleanup(t, name, removeDeployMedia))
		t.Cleanup(serverDeploymentCleanup(t, name, removeEmptyInstance))
		t.Cleanup(serverDeploymentCleanup(t, name, removeDeployedServer))

		removeDeployedServer(ctx, t, name)

		status := mustInstanceStatus(ctx, t, name)
		if status != "" {
			t.Logf("%s is in status %q, removing it in order to deploy it from scratch", name, status)
			require.NoError(t, removeInstanceWithContext(ctx, t, name))
		}

		removeDeployMedia(ctx, t, name)

		// Secure boot is enabled from the start, since Incus resets the UEFI
		// variables of an instance, when the setting changes.
		mustRun(t, `incus init --empty --vm %s -c security.secureboot=true -c limits.cpu=%s -c limits.memory=%s -d root,size=%s -d root,io.cache=unsafe`, name, cpuCount, memorySize, diskSize)
		mustRun(t, `incus config device add %s vtpm tpm`, name)
		mustRun(t, `incus config set %s systemd.credential.fully-enable-incus-agent=true`, name)
	}
}

// removeEmptyInstance removes the instance of a deployment.
func removeEmptyInstance(ctx context.Context, t *testing.T, name string) {
	t.Helper()

	err := removeInstanceWithContext(ctx, t, name)
	if err != nil {
		t.Logf("Failed to remove instance %q during cleanup: %v", name, err)
	}
}

// removeDeployedServer removes the server from Operations Center.
func removeDeployedServer(ctx context.Context, t *testing.T, name string) {
	t.Helper()

	resp := runWithContext(ctx, t, `../bin/operations-center.linux.%s provisioning server list -f json | jq -r -e '[ .[] | select(.name == "%s") ] | length == 1'`, cpuArch, name)
	if !resp.Success() {
		return
	}

	resp = runWithContext(ctx, t, `../bin/operations-center.linux.%s provisioning server deploy-cancel %s --skip-cleanup`, cpuArch, name)
	if resp.Success() {
		waitCtx, cancel := context.WithTimeout(ctx, strechedTimeout(time.Minute))
		resp = runWithContext(waitCtx, t, `../bin/operations-center.linux.%s provisioning server deploy-status %s --wait`, cpuArch, name)
		cancel()

		t.Logf("Cancelled the deployment of server %q: %s", name, resp.OutputTrimmed())
	}

	resp = runWithContext(ctx, t, `../bin/operations-center.linux.%s provisioning server remove %s`, cpuArch, name)
	if !resp.Success() {
		t.Logf("Failed to remove server %q: %s", name, resp.Error())
	}
}

// removeDeployMedia removes the installation media the Redfish proxy has
// imported for the instance.
func removeDeployMedia(ctx context.Context, t *testing.T, name string) {
	t.Helper()

	volume := name + "-boot-media.iso"

	resp := runWithContext(ctx, t, `incus storage volume list default -f json | jq -r -e '[ .[] | select(.name == "%s") ] | length == 1'`, volume)
	if !resp.Success() {
		return
	}

	err := retryStorageCmdWithContext(ctx, t, fmt.Sprintf("delete the storage volume %q", volume), `incus storage volume delete default %s`, volume)
	if err != nil {
		t.Logf("Failed to remove the installation media of %q: %v", name, err)
	}
}

func serverDeploymentCleanup(t *testing.T, name string, cleanup func(ctx context.Context, t *testing.T, name string)) func() {
	t.Helper()

	return func() {
		if noCleanup || (noCleanupOnError && t.Failed()) {
			return
		}

		// In t.Cleanup, t.Context() is cancelled, so we need a detached context.
		// Removing a running VM can take several minutes.
		ctx, cancel := context.WithTimeout(context.Background(), strechedTimeout(7*time.Minute))
		defer cancel()

		cleanup(ctx, t, name)
	}
}

// serverDeployment pre-registers the empty instance as a server and has
// Operations Center deploy IncusOS on it through the BMC. The BMC is a Redfish
// proxy with the given profile.
func serverDeployment(name string, profile redfishProfile) func(ctx context.Context, t *testing.T, tmpDir string) {
	return func(ctx context.Context, t *testing.T, tmpDir string) {
		t.Helper()

		stop := timeTrack(t, "serverDeployment "+name+" "+profile.name)
		defer stop()

		endpoint := startRedfishProxy(t, name, profile.name, redfishProxyMediaDir(tmpDir, name))

		t.Cleanup(exportBMCRecordingsOnFailure(t, name, profile.name, tmpDir))

		// Setup
		token := createProvisioningToken(t)

		t.Cleanup(cleanupTokenSeed(t, token, deployTokenSeedName(name)))

		createDeployTokenSeed(t, tmpDir, name, token)

		biosProfileFilename := filepath.Join(tmpDir, name+"_bios_profile.yaml")

		err := os.WriteFile(biosProfileFilename, redfishProxyBIOSProfileYAML(profile), 0o600)
		require.NoError(t, err)

		// Run test
		t.Log("Pre-register the server")
		mustRunWithTimeout(t, `../bin/operations-center.linux.%s provisioning server pre-register %s --bmc-api-type redfish-v1-generic --bmc-endpoint %s --bmc-auto-pin-certificate --bmc-username e2e --bmc-password e2e`, time.Minute, cpuArch, name, endpoint)

		// Assertions
		assertServerPreRegistered(t, name, endpoint, profile.virtualMediaID)

		// Run test
		//
		// The BIOS profile is only handed in with the deployment, it is not part
		// of the profiles shipped with Operations Center. The BMC traffic is
		// recorded, so the recorder is covered against the Redfish proxy.
		t.Log("Deploy the server")

		// The profiles of real servers wait for the POST of the server after
		// every power on, which adds several minutes.
		resp := runWithTimeoutAndProgress(t, "Deployment "+name+": ", `../bin/operations-center.linux.%s provisioning server deploy %s %s %s --bios-profiles %s --virtual-media-id %s --record-bmc --wait %s`, 45*time.Minute, cpuArch, name, token, deployTokenSeedName(name), biosProfileFilename, profile.virtualMediaID, strings.Join(profile.deployFlags, " "))
		if !resp.Success() {
			fmt.Println("====[ Deployment status ]====")
			fmt.Println(run(t, `../bin/operations-center.linux.%s provisioning server deploy-status %s -f yaml`, cpuArch, name).Output())
			fmt.Println("====[ Instance ]====")
			fmt.Println(run(t, `incus config show %s`, name).Output())
		}

		require.NoError(t, fmtRunErr(resp), "expect the deployment of the server to complete")

		// Assertions
		assertServerDeployed(ctx, t, name, profile)
		assertBMCRecording(t, name, profile, endpoint, tmpDir)
		assertVirtualMediaRandomRead(t, name)

		mustWaitIncusOSReady(ctx, t, []string{name})
		mustWaitInventoryReady(ctx, t, []string{name})

		printServerList(t)
	}
}

// createDeployTokenSeed adds the public token seed the server is deployed from.
func createDeployTokenSeed(t *testing.T, tmpDir string, name string, token string) {
	t.Helper()

	seedFilename := filepath.Join(tmpDir, name+"_incusos_deploy_seed.yaml")

	err := os.WriteFile(seedFilename, deployIncusOSSeedFileYAMLTemplate, 0o600)
	require.NoError(t, err)

	seedName := deployTokenSeedName(name)

	resp := run(t, `../bin/operations-center.linux.%s provisioning token seed remove %s %s`, cpuArch, token, seedName)
	if resp.Success() {
		t.Logf("Removed left over token seed %q of token %q", seedName, token)
	}

	mustRun(t, `../bin/operations-center.linux.%s provisioning token seed add %s %s %s --public --description "E2E test server deployment"`, cpuArch, token, seedName, seedFilename)
}

// assertServerPreRegistered verifies, that the server is known to Operations
// Center, that the data of its BMC has been collected and that the BIOS
// profiles shipped with Operations Center do not cover it.
func assertServerPreRegistered(t *testing.T, name string, endpoint string, virtualMediaID string) {
	t.Helper()

	stop := timeTrack(t)
	defer stop()

	resp := mustRun(t, `../bin/operations-center.linux.%s provisioning server show %s -f json | jq -r -e '.server_status'`, cpuArch, name)
	require.Equal(t, "unregistered", resp.OutputTrimmed(), "expect the server to be pre-registered")

	// Refreshes the BMC data, which is otherwise collected in the background.
	assertBMCConfig(t, name, endpoint, "Off")

	// The deployment addresses the virtual media device by its ID.
	mustRun(t, `../bin/operations-center.linux.%s provisioning server show %s -f json | jq -r -e '.bmc_data.virtual_media | has("%s")'`, cpuArch, name, virtualMediaID)

	instanceUUID := mustRun(t, `incus config get %s volatile.uuid`, name).OutputTrimmed()
	require.NotEmpty(t, instanceUUID, "expect the instance to have a UUID")

	resp = mustRun(t, `../bin/operations-center.linux.%s provisioning server show %s -f json | jq -r -e '.bmc_data.system_uuid'`, cpuArch, name)
	require.Equal(t, strings.ToLower(instanceUUID), strings.ToLower(resp.OutputTrimmed()), "expect the BMC to report the UUID of the instance")

	resp = run(t, `../bin/operations-center.linux.%s provisioning server bios-profile %s`, cpuArch, name)
	require.NoError(t, resp.err)
	require.False(t, resp.Success(), "expect none of the BIOS profiles of Operations Center to match the server")
	require.Contains(t, resp.Output(), "No BIOS profile matches", "expect none of the BIOS profiles of Operations Center to match the server")
}

// assertServerDeployed verifies, that the deployment has completed with the
// BIOS profile handed in that it took the code paths expected for the
// profile of the Redfish proxy and that it left the instance in the expected
// state.
func assertServerDeployed(ctx context.Context, t *testing.T, name string, profile redfishProfile) {
	t.Helper()

	stop := timeTrack(t)
	defer stop()

	var deployment api.ServerDeploymentStatus

	err := json.Unmarshal([]byte(mustRun(t, `../bin/operations-center.linux.%s provisioning server deploy-status %s -f json`, cpuArch, name).Output()), &deployment)
	require.NoError(t, err, "expect the deployment status to be shown as JSON")

	require.Equal(t, api.ServerDeploymentStateCompleted, deployment.State, "expect the deployment to be completed")
	require.Equal(t, []string{deployBIOSProfileName}, deployment.BIOSProfiles, "expect the BIOS profile handed in to be applied")

	states := make([]api.ServerDeploymentState, 0, len(deployment.History))
	for _, step := range deployment.History {
		states = append(states, step.State)
	}

	for _, state := range profile.requiredStates {
		require.Contains(t, states, state, "expect the deployment to pass state %q with profile %q", state, profile.name)
	}

	for _, state := range profile.forbiddenStates {
		require.NotContains(t, states, state, "expect the deployment to skip state %q with profile %q", state, profile.name)
	}

	mediaSize := mustDeployMediaSize(t, deployment.MediaURL)
	switch profile.mediaRead {
	case mediaReadWhole:
		require.Equal(t, mediaSize, deployment.MediaBytesRead, "expect the Redfish proxy to download the whole media")

	case mediaReadPartial:
		require.Positive(t, deployment.MediaBytesRead, "expect the server to read the streamed media")
		require.Less(t, deployment.MediaBytesRead, mediaSize, "expect the server to read only parts of the streamed media")

	case mediaReadStreamedOrWhole:
		require.Positive(t, deployment.MediaBytesRead, "expect the server to read the media")
		require.LessOrEqual(t, deployment.MediaBytesRead, mediaSize, "expect the server to read at most the whole media")
	}

	for key, value := range profile.expectInstanceConfig {
		resp := mustRun(t, `incus config get %s %s`, name, key)
		require.Equal(t, value, resp.OutputTrimmed(), "expect the BIOS attribute of the profile to set %q on the instance", key)
	}

	resp := mustRun(t, `incus config get %s security.secureboot`, name)
	require.Equal(t, profile.expectSecureBoot, resp.OutputTrimmed(), "expect security.secureboot of the instance")

	resp = mustRun(t, `incus config device list %s`, name)
	require.NotContains(t, resp.Output(), "boot-media", "expect the installation media to be detached")

	// The installed server has taken over the pre-registered one. Other
	// deployments run at the same time, so only this server is counted. The type
	// is only known after the first poll, which follows the registration.
	ok, err := waitForSuccessWithTimeout(ctx, t, "server type of "+name, `../bin/operations-center.linux.%s provisioning server list -f json | jq -r -e '[ .[] | select(.server_type == "incus" and .name == "%s") ] | length == 1'`, time.Minute, cpuArch, name)
	require.NoError(t, err)
	require.True(t, ok, "expect the server to be of type incus")
}

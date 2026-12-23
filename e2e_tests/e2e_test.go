package e2e

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestE2E_OperationsCenter(t *testing.T) {
	runE2ESuite(t, nil, []e2eScenario{
		{
			name: "basic_interactions",
			run:  basicOperationsCenterInteractions,
		},
		{
			name: "provisioning_updates_channels_tokens",
			run:  provisioningUpdatesChannelsAndTokens,
		},
		{
			name: "oidc_authentication",
			run:  oidcAuthentication,
		},
		{
			name: "openfga_authorization",
			run:  openFGAAuthorization,
		},
		{
			// Deletes all the updates, so it runs last.
			name: "updates_cleanup_and_refresh",
			run:  basicOperationsCenterInteractionsUpdatesCleanupAndRefresh,
		},
	})
}

// TestE2E_OperationsCenterCluster covers the cluster of Operations Center
// VMs. It needs no IncusOS server.
func TestE2E_OperationsCenterCluster(t *testing.T) {
	runE2ESuite(t, nil, []e2eScenario{
		{
			name:              "write_through_any_member",
			requiresOCCluster: true,
			run:               ocClusterWriteThroughAnyMember,
		},
		{
			name:              "seed_image_through_any_member",
			requiresOCCluster: true,
			run:               ocClusterSeedImageThroughAnyMember,
		},
		{
			name:              "member_server_records",
			requiresOCCluster: true,
			run:               ocClusterMemberServerRecords,
		},
		{
			name:              "leader_handover",
			requiresOCCluster: true,
			run:               ocClusterLeaderHandover,
		},
		{
			name:              "stopped_member_catches_up",
			requiresOCCluster: true,
			run:               ocClusterStoppedMemberCatchesUp,
		},
		{
			name:              "backup_and_restore_to_new_cluster",
			requiresOCCluster: true,
			run:               ocClusterBackupAndRestoreToNewCluster,
		},
		{
			// Changes the membership, so it runs last.
			name:              "remove_and_rejoin_member",
			requiresOCCluster: true,
			run:               ocClusterRemoveAndRejoinMember,
		},
	})
}

func TestE2E_StableServers(t *testing.T) {
	names := []string{"IncusOS01", "IncusOS02", "IncusOS03"}

	// The members of the cluster after add_and_remove_server.
	remainingNames := []string{"IncusOS01", "IncusOS02", "IncusOS04"}

	acmeNames := []string{"IncusOS01", "IncusOS02"}
	acme := newACMERenewal(acmeNames)

	pool := newServerPool(t, []string{"IncusOS01", "IncusOS02", "IncusOS03", "IncusOS04"}, "stable", prepareStableTokenISOs("IncusOS01"))

	runE2ESuite(t, pool, []e2eScenario{
		{
			// Runs first, so the pool installs all the servers after prepare.
			// This way, the following scenarios reuse the servers.
			name:       "acme_renewal",
			standalone: acmeNames,
			prepare:    acme.prepare,
			run:        acme.run,
		},
		{
			name:       "register_server",
			standalone: []string{"IncusOS01"},
			run:        registerServer,
		},
		{
			name:       "bmc_power_off_and_on",
			standalone: []string{"IncusOS01"},
			run:        serverBMCPowerOffAndOn("IncusOS01"),
		},
		{
			name:       "create_cluster",
			standalone: names,
			run:        createClusterAndSupportBundle(names),
		},
		{
			name:    "cluster_rolling_reboot",
			cluster: names,
			run:     clusterRollingReboot,
		},
		{
			name:    "manual_evacuate_and_restore",
			cluster: names,
			run:     manualEvacuateAndRestore,
		},
		{
			name:              "oc_rolling_reboot_through_members",
			cluster:           names,
			requiresOCCluster: true,
			run:               ocClusterRollingRebootThroughMembers,
		},
		{
			name:              "oc_leader_handover_managed_cluster",
			cluster:           names,
			requiresOCCluster: true,
			run:               ocLeaderHandoverWithManagedCluster,
		},
		{
			name:              "oc_address_points_to_other_member",
			cluster:           names,
			requiresOCCluster: true,
			run:               ocAddressPointsToOtherMember,
		},
		{
			name:    "factory_reset_cluster",
			cluster: names,
			run:     factoryResetCluster,
		},
		{
			name:       "create_cluster_from_template",
			standalone: names,
			run:        createClusterFromTemplate,
		},
		{
			name:       "add_and_remove_server",
			standalone: []string{"IncusOS04"},
			cluster:    names,
			run:        addAndRemoveServer,
		},
		{
			name:    "factory_reset_cluster_with_token_seed",
			cluster: remainingNames,
			run:     factoryResetClusterWithTokenSeed(remainingNames),
		},
		{
			// Uses the server, which add_and_remove_server removed from the
			// cluster. It leaves IncusOS03 clustered without a record.
			name:       "images_remote_launch_instance",
			standalone: []string{"IncusOS03"},
			run:        ocIncusImagesRemoteLaunchInstance([]string{"IncusOS03"}),
		},
		{
			// Stops IncusOS04, so it runs last.
			name:    "force_remove_lost_server",
			cluster: remainingNames,
			run:     forceRemoveLostServer("IncusOS04", []string{"IncusOS01", "IncusOS02"}),
		},
	})
}

// TestE2E_UpdateChannel installs the servers with the oldest update. Every
// scenario updates its servers, so the pool installs them again before their
// next use.
func TestE2E_UpdateChannel(t *testing.T) {
	names := []string{"IncusOS01", "IncusOS02", "IncusOS03"}

	pool := newServerPool(t, []string{"IncusOS01", "IncusOS02", "IncusOS03", "IncusOS04"}, "prod", prepareProdChannelISOs)

	runE2ESuite(t, pool, []e2eScenario{
		{
			name:        "update_server_application",
			standalone:  []string{"IncusOS04"},
			leavesDirty: []string{"IncusOS04"},
			run:         updateServerApplication("IncusOS04"),
		},
		{
			name:        "update_server_os_only",
			standalone:  []string{"IncusOS04"},
			leavesDirty: []string{"IncusOS04"},
			run:         updateServerOSOnly("IncusOS04"),
		},
		{
			name:        "cluster_rolling_update",
			cluster:     names,
			leavesDirty: names,
			run:         clusterRollingUpdate,
		},
	})
}

func TestE2E_WithTokenSeed_DeployServer(t *testing.T) {
	profiles, err := redfishProfiles(redfishProfileNames)
	require.NoError(t, err, "expect OPERATIONS_CENTER_E2E_TEST_REDFISH_PROFILES to name known profiles")

	if listOnly {
		for _, profile := range profiles {
			t.Run(profile.name, func(t *testing.T) {
				t.Skip("OPERATIONS_CENTER_E2E_TEST_LIST env var set, only listing end 2 end tests.")
			})
		}

		return
	}

	// Each round of parallel deployments gets the timeout of one test.
	rounds := (len(profiles) + redfishParallel - 1) / redfishParallel

	runE2ETestWithTimeout(
		t,
		"token seed - pre-register servers and deploy them via BMC with Redfish proxy profiles",
		time.Duration(rounds)*testTimeout,
		noSetup,
		serverDeployments(profiles),
	)
}

// noSetup is the setup of a test, which sets up everything itself.
func noSetup(ctx context.Context, t *testing.T, tmpDir string) {
	t.Helper()
}

func TestE2E_FromManualUpload_CreateCluster(t *testing.T) {
	runE2ETest(
		t,
		"download update - upload update - create channel - assign manual uploaded update - create cluster",
		setupIncusOSFromManualUpload([]string{"IncusOS01"}),
		createClusterFromManualUpload([]string{"IncusOS01"}),
	)
}

func runE2ETest(
	t *testing.T,
	name string,
	setup func(ctx context.Context, t *testing.T, tmpDir string),
	test func(ctx context.Context, t *testing.T, tmpDir string),
) {
	t.Helper()

	runE2ETestWithTimeout(t, name, testTimeout, setup, test)
}

// runE2ETestWithTimeout is runE2ETest with a timeout other than testTimeout.
func runE2ETestWithTimeout(
	t *testing.T,
	name string,
	timeout time.Duration,
	setup func(ctx context.Context, t *testing.T, tmpDir string),
	test func(ctx context.Context, t *testing.T, tmpDir string),
) {
	t.Helper()

	if listOnly {
		t.Skip("OPERATIONS_CENTER_E2E_TEST_LIST env var set, only listing end 2 end tests.")
	}

	skipUnlessE2ETestEnabled(t)

	runE2EScenarioWithTimeout(t, name, timeout, func(ctx context.Context, t *testing.T, tmpDir string) {
		t.Helper()

		setupOperationsCenterOrMarkBroken(ctx, t, t, tmpDir)

		if pendingOCRestore != nil {
			restoreOCStateOrMarkBroken(ctx, t, tmpDir, *pendingOCRestore)
			pendingOCRestore = nil
		}

		setup(ctx, t, tmpDir)

		test(ctx, t, tmpDir)
	})
}

var (
	setupBrokenMu     sync.Mutex
	setupBrokenReport string
)

// setupOperationsCenterOrMarkBroken sets the Operations Center up and records a
// failure to do so, so the remaining tests skip instead of reproducing it.
func setupOperationsCenterOrMarkBroken(ctx context.Context, t *testing.T, owner *testing.T, tmpDir string) {
	t.Helper()

	defer markSetupBrokenOnFailure(t, "setup of the Operations Center")

	setupOperationsCenter(ctx, t, owner, tmpDir)
}

// markSetupBrokenOnFailure records a failure of t as a broken setup. Call it
// deferred. A failure unwinds through runtime.Goexit, which runs the deferred
// functions, so the report is recorded either way.
func markSetupBrokenOnFailure(t *testing.T, step string) {
	t.Helper()

	if !t.Failed() {
		return
	}

	setupBrokenMu.Lock()
	defer setupBrokenMu.Unlock()

	if setupBrokenReport == "" {
		setupBrokenReport = fmt.Sprintf("%s failed in %s", step, t.Name())
	}
}

// setupBrokenReason returns the report of the test, which found the setup of the
// Operations Center broken, or an empty string, if none did so far.
func setupBrokenReason() string {
	setupBrokenMu.Lock()
	defer setupBrokenMu.Unlock()

	return setupBrokenReport
}

// e2eTestTmpDir verifies the preconditions of an end 2 end test and returns the
// temporary directory it works in.
func e2eTestTmpDir(t *testing.T) string {
	t.Helper()

	// Precheck
	executables := []string{
		fmt.Sprintf("../bin/operations-center.linux.%s", cpuArch),
		"../bin/operations-centerd",
		"/usr/bin/incus",
	}

	for _, executable := range executables {
		if !isExecutable(t, executable) {
			t.Fatalf("%q is not executable by the current user", executable)
		}
	}

	homeDir, err := os.UserHomeDir()
	require.NoError(t, err)

	// We don't use the system /tmp, because we need to download large ISO files,
	// which might exceed the available space in /tmp.
	tmpDir := os.Getenv("OPERATIONS_CENTER_E2E_TEST_TMP_DIR")
	if tmpDir == "" {
		tmpDir, err = os.MkdirTemp(homeDir, "tmp-e2e-*")
	} else {
		err = os.MkdirAll(tmpDir, 0o700)
	}

	require.NoError(t, err)

	t.Logf("Temporary directory: %s", tmpDir)

	return tmpDir
}

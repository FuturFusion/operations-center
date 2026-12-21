package e2e

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	testingnet "github.com/FuturFusion/operations-center/internal/util/testing/net"
)

const (
	openFGAConfDirName      = "openfga-cli-config"
	openFGATokenDescription = "e2e OpenFGA authorization"
	openFGASecretTemplate   = "e2e-openfga-secret"
	openFGASecret           = "e2e-openfga-secret-value"
)

type assertCmd func(t *testing.T, resp cmdResponse, msgAndArgs ...any)

func assertCmdAllowed(t *testing.T, resp cmdResponse, msgAndArgs ...any) {
	t.Helper()

	require.NoError(t, fmtRunErr(resp), msgAndArgs...)
}

func assertCmdOutput(want string) assertCmd {
	return func(t *testing.T, resp cmdResponse, msgAndArgs ...any) {
		t.Helper()

		require.NoError(t, fmtRunErr(resp), msgAndArgs...)
		require.Equal(t, want, resp.OutputTrimmed(), msgAndArgs...)
	}
}

func assertCmdDenied(entitlement string) assertCmd {
	return func(t *testing.T, resp cmdResponse, msgAndArgs ...any) {
		t.Helper()

		require.NoError(t, resp.err, msgAndArgs...)
		require.False(t, resp.Success(), msgAndArgs...)
		require.Contains(t, resp.Output(), fmt.Sprintf("User does not have entitlement %q", entitlement), msgAndArgs...)
	}
}

// openFGAAuthorization verifies the OpenFGA authorization of OIDC users. Each
// role of the built-in authorization model grants the expected entitlements.
// TLS authentication keeps its unrestricted access. Operations Center rejects
// an unreachable OpenFGA server.
func openFGAAuthorization(ctx context.Context, t *testing.T, tmpDir string) {
	t.Helper()

	stop := timeTrack(t)
	defer stop()

	// Setup
	provider := startOIDCProvider(t)
	backend := startOpenFGA(t, tmpDir)

	operationsCenterAddress := mustRun(t, `../bin/operations-center.linux.%s remote list -f json | jq -r -e '."e2e-test".addr'`, cpuArch).OutputTrimmed()
	require.NotEmpty(t, operationsCenterAddress, "Failed to determine the address of Operations Center")

	t.Cleanup(systemSecurityOIDCAndOpenFGACleanup(t, tmpDir))
	t.Cleanup(provisioningTokenCleanup(t, openFGATokenDescription))
	t.Cleanup(openFGAClusterTemplateCleanup(t, openFGASecretTemplate))

	// A failed run without cleanup leaves its security config behind.
	mustResetSystemSecurityOIDCAndOpenFGA(ctx, t, tmpDir)

	t.Log("Configure the OIDC issuer and the OpenFGA server of Operations Center")
	mustSetSystemSecurityOIDC(ctx, t, tmpDir, provider.Issuer, provider.ClientID, provider.ClientID, "")
	mustSetSystemSecurityOpenFGA(ctx, t, tmpDir, backend.APIURL, openFGAAPIToken, backend.StoreID)

	assertSystemSecurityOpenFGAConfig(t, backend.APIURL, backend.StoreID)

	backend.mustAssertInitialized(t)

	confDir := mustCreateIsolatedCLIConfigDir(t, tmpDir, openFGAConfDirName)

	t.Log("Create a cluster template with a secret through the TLS remote")
	servicesConfigFilename := filepath.Join(tmpDir, "openfga_services_config.yaml")
	err := os.WriteFile(servicesConfigFilename, []byte("secret: "+openFGASecret+"\n"), 0o600)
	require.NoError(t, err)

	mustRunWithTimeout(t, `../bin/operations-center.linux.%s provisioning cluster-template add %s --services-config %s`, time.Minute, cpuArch, openFGASecretTemplate, servicesConfigFilename)

	_ = mustOIDCLogin(t, confDir, operationsCenterAddress)

	tests := []struct {
		name string
		// role is the relation of the OIDC user on the Operations Center server
		// object.
		role string

		assertInfo   assertCmd
		assertView   assertCmd
		assertEdit   assertCmd
		assertCreate assertCmd
		assertDelete assertCmd
		assertAdmin  assertCmd
		// assertSecret checks the secret of a cluster template. Operations Center
		// hides it from callers without the permission to edit.
		assertSecret assertCmd
	}{
		{
			name: "no role",
			role: "",

			assertInfo:   assertCmdAllowed,
			assertView:   assertCmdDenied("can_view"),
			assertEdit:   assertCmdDenied("can_edit"),
			assertCreate: assertCmdDenied("can_create"),
			assertDelete: assertCmdDenied("can_delete"),
			assertAdmin:  assertCmdDenied("can_admin"),
			assertSecret: assertCmdDenied("can_view"),
		},
		{
			name: "viewer",
			role: "viewer",

			assertInfo:   assertCmdAllowed,
			assertView:   assertCmdAllowed,
			assertEdit:   assertCmdDenied("can_edit"),
			assertCreate: assertCmdDenied("can_create"),
			assertDelete: assertCmdDenied("can_delete"),
			assertAdmin:  assertCmdDenied("can_admin"),
			assertSecret: assertCmdOutput("[REDACTED]"),
		},
		{
			name: "user",
			role: "user",

			assertInfo:   assertCmdAllowed,
			assertView:   assertCmdAllowed,
			assertEdit:   assertCmdDenied("can_edit"),
			assertCreate: assertCmdDenied("can_create"),
			assertDelete: assertCmdDenied("can_delete"),
			assertAdmin:  assertCmdDenied("can_admin"),
			assertSecret: assertCmdOutput("[REDACTED]"),
		},
		{
			name: "operator",
			role: "operator",

			assertInfo:   assertCmdAllowed,
			assertView:   assertCmdAllowed,
			assertEdit:   assertCmdAllowed,
			assertCreate: assertCmdDenied("can_create"),
			assertDelete: assertCmdDenied("can_delete"),
			assertAdmin:  assertCmdDenied("can_admin"),
			assertSecret: assertCmdOutput("secret: " + openFGASecret),
		},
		{
			name: "admin",
			role: "admin",

			assertInfo:   assertCmdAllowed,
			assertView:   assertCmdAllowed,
			assertEdit:   assertCmdAllowed,
			assertCreate: assertCmdAllowed,
			assertDelete: assertCmdAllowed,
			assertAdmin:  assertCmdAllowed,
			assertSecret: assertCmdOutput("secret: " + openFGASecret),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stop := timeTrack(t, "role "+tc.name)
			defer stop()

			// Setup
			backend.mustSetRole(t, oidcSubject, tc.role)

			// Create the token through the TLS remote. The edit and the remove
			// command need a target for every role.
			token := mustCreateOpenFGATargetToken(t, tmpDir)

			// Run test
			infoResp := runWithTimeout(t, `OPERATIONS_CENTER_CONF=%s ../bin/operations-center.linux.%s query /1.0 | jq -r -e '.metadata.auth == "oidc"'`, time.Minute, confDir, cpuArch)
			viewResp := runWithTimeout(t, `OPERATIONS_CENTER_CONF=%s ../bin/operations-center.linux.%s provisioning cluster list -f json`, time.Minute, confDir, cpuArch)
			tokenListResp := runWithTimeout(t, `OPERATIONS_CENTER_CONF=%s ../bin/operations-center.linux.%s provisioning token list -f json`, time.Minute, confDir, cpuArch)
			editResp := runWithTimeout(t, `OPERATIONS_CENTER_CONF=%s ../bin/operations-center.linux.%s provisioning token edit %s < %s`, time.Minute, confDir, cpuArch, token.uuid, token.putFilename)
			createResp := runWithTimeout(t, `OPERATIONS_CENTER_CONF=%s ../bin/operations-center.linux.%s provisioning token add --description "%s" --uses 1 --lifetime 1h`, time.Minute, confDir, cpuArch, openFGATokenDescription)
			deleteResp := runWithTimeout(t, `OPERATIONS_CENTER_CONF=%s ../bin/operations-center.linux.%s provisioning token remove %s`, time.Minute, confDir, cpuArch, token.uuid)
			adminResp := runWithTimeout(t, `OPERATIONS_CENTER_CONF=%s ../bin/operations-center.linux.%s system settings show -f json`, time.Minute, confDir, cpuArch)
			secretResp := runWithTimeout(t, `OPERATIONS_CENTER_CONF=%s ../bin/operations-center.linux.%s provisioning cluster-template show %s -f json | jq -r -e '.service_config_template'`, time.Minute, confDir, cpuArch, openFGASecretTemplate)

			// Assertions
			tc.assertInfo(t, infoResp, "role %q: query /1.0", tc.role)
			tc.assertView(t, viewResp, "role %q: provisioning cluster list (can_view)", tc.role)
			tc.assertEdit(t, tokenListResp, "role %q: provisioning token list (can_edit)", tc.role)
			tc.assertEdit(t, editResp, "role %q: provisioning token edit (can_edit)", tc.role)
			tc.assertCreate(t, createResp, "role %q: provisioning token add (can_create)", tc.role)
			tc.assertDelete(t, deleteResp, "role %q: provisioning token remove (can_delete)", tc.role)
			tc.assertAdmin(t, adminResp, "role %q: system settings show (can_admin)", tc.role)
			tc.assertSecret(t, secretResp, "role %q: cluster template secret", tc.role)
		})
	}

	// Run test
	t.Log("Verify that the TLS based authentication keeps its unrestricted access")
	mustRunWithTimeout(t, `../bin/operations-center.linux.%s query /1.0 | jq -r -e '.metadata.auth == "tls"'`, time.Minute, cpuArch)

	token := mustCreateOpenFGATargetToken(t, tmpDir)
	mustRunWithTimeout(t, `../bin/operations-center.linux.%s provisioning token remove %s`, time.Minute, cpuArch, token.uuid)
	mustRunWithTimeout(t, `../bin/operations-center.linux.%s system settings show -f json`, time.Minute, cpuArch)

	assertUnreachableOpenFGAIsRejected(ctx, t, tmpDir, backend)
}

func assertSystemSecurityOpenFGAConfig(t *testing.T, apiURL string, storeID string) {
	t.Helper()

	stop := timeTrack(t)
	defer stop()

	mustRun(t, `../bin/operations-center.linux.%s system security show -f json | jq -r -e '.openfga.api_url == "%s" and .openfga.store_id == "%s"'`, cpuArch, apiURL, storeID)
	mustRun(t, `../bin/operations-center.linux.%s system security show -f json | jq -r -e '.trusted_tls_client_cert_fingerprints | length > 0'`, cpuArch)
}

func assertUnreachableOpenFGAIsRejected(ctx context.Context, t *testing.T, tmpDir string, backend *openFGABackend) {
	t.Helper()

	stop := timeTrack(t)
	defer stop()

	// Setup
	unreachableAPIURL := "http://" + net.JoinHostPort(e2eHostAddress(t), testingnet.FreePort(t, "0.0.0.0"))

	// Run test
	t.Log("Verify that Operations Center rejects an unreachable OpenFGA server")
	err := setSystemSecurityOpenFGAWithContext(ctx, t, tmpDir, unreachableAPIURL, openFGAAPIToken, backend.StoreID)

	// Assertions
	require.ErrorContains(t, err, "Failed to reach OpenFGA", "expect Operations Center to reject an OpenFGA server it cannot reach")

	assertSystemSecurityOpenFGAConfig(t, backend.APIURL, backend.StoreID)
}

type openFGATargetToken struct {
	uuid string
	// putFilename holds the current properties of the token. It is the input
	// for "provisioning token edit".
	putFilename string
}

// mustCreateOpenFGATargetToken creates a provisioning token through the TLS
// remote. It also writes the input file for "provisioning token edit".
func mustCreateOpenFGATargetToken(t *testing.T, tmpDir string) openFGATargetToken {
	t.Helper()

	before := mustRunWithTimeout(t, `../bin/operations-center.linux.%s provisioning token list -f json | jq -c '[ .[].uuid ]'`, time.Minute, cpuArch).OutputTrimmed()

	mustRunWithTimeout(t, `../bin/operations-center.linux.%s provisioning token add --description "%s" --uses 1 --lifetime 1h`, time.Minute, cpuArch, openFGATokenDescription)

	uuid := mustRunWithTimeout(t, `../bin/operations-center.linux.%s provisioning token list -f json | jq -r -e --argjson before '%s' '[ .[] | select(.description == "%s") | .uuid ] - $before | first'`, time.Minute, cpuArch, before, openFGATokenDescription).OutputTrimmed()
	require.NotEmpty(t, uuid, "Failed to determine the UUID of the created provisioning token")

	putFilename := filepath.Join(tmpDir, "openfga_token_put.json")

	mustRunWithTimeout(t, `../bin/operations-center.linux.%s provisioning token list -f json | jq -c -e '.[] | select(.uuid == "%s") | del(.uuid)' > %s`, time.Minute, cpuArch, uuid, putFilename)

	return openFGATargetToken{
		uuid:        uuid,
		putFilename: putFilename,
	}
}

func openFGAClusterTemplateCleanup(t *testing.T, name string) func() {
	t.Helper()

	return func() {
		if noCleanup || (noCleanupOnError && t.Failed()) {
			return
		}

		// In t.Cleanup, t.Context() is already canceled, so we need a detached context.
		ctx, cancel := context.WithTimeout(context.Background(), strechedTimeout(60*time.Second))
		defer cancel()

		stop := timeTrack(t, "cluster template cleanup")
		defer stop()

		resp := runWithContext(ctx, t, `../bin/operations-center.linux.%s provisioning cluster-template remove %s`, cpuArch, name)
		if !resp.Success() {
			t.Log(resp.Error())
		}
	}
}

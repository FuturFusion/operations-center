package patches

import (
	"context"
	"os"
	"strings"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
)

type patchStage int

// Define the stages that patches can run at.
const (
	noStageSet patchStage = iota
	PreSecurityInfrastructure
)

type patchScope int

const (
	// scopeCluster patches change the database or the shared config and run once per cluster.
	scopeCluster patchScope = iota

	// scopeMember patches change the files of a member and run once on every member.
	scopeMember
)

/*
Patches are one-time actions that are sometimes needed to update:

  - move things around on the filesystem
  - migrate settings in the configuration

Those patches are applied at startup time after the database schema
has been fully updated. Patches can therefore assume a working database.

DO NOT use this mechanism for database update. Schema updates must be
done through the separate schema update mechanism.

Only append to the patches list, never remove entries and never re-order them.
*/
var patches = []patch{
	{name: "rename_channels_to_upstream_channels", stage: PreSecurityInfrastructure, scope: scopeCluster, run: patchRenameChannelsToUpstreamChannels},
	{name: "remove_var_lib_operations_center_terraform_dirs", stage: PreSecurityInfrastructure, scope: scopeMember, run: patchRemoveVarLibOperationCenterTerraformDirs},
	{name: "remove_var_cache_operations_center_acme_dir", stage: PreSecurityInfrastructure, scope: scopeMember, run: patchRemoveVarCacheOperationsCenterACMEDir},
}

func patchRenameChannelsToUpstreamChannels(ctx context.Context, name string, _ *os.Root, _ *os.Root) error {
	updatesCfg := config.GetUpdates()

	updatesCfg.FilterExpression = strings.ReplaceAll(updatesCfg.FilterExpression, "channels", "upstream_channels")
	return config.UpdateUpdates(ctx, updatesCfg.UpdatesPut)
}

func patchRemoveVarLibOperationCenterTerraformDirs(ctx context.Context, name string, varRoot *os.Root, _ *os.Root) error {
	err := varRoot.RemoveAll("servercerts")
	if err != nil {
		return err
	}

	return varRoot.RemoveAll("terraform")
}

func patchRemoveVarCacheOperationsCenterACMEDir(ctx context.Context, name string, _ *os.Root, cacheRoot *os.Root) error {
	return cacheRoot.RemoveAll("acme")
}

package patches

import (
	"context"
	"os"
	"strings"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	dbdriver "github.com/FuturFusion/operations-center/internal/sql/sqlite"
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
  - remove obsolete records from the database

Those patches are applied at startup time after the database schema
has been fully updated. Patches can therefore assume a working database.

DO NOT use this mechanism for database schema updates. Schema updates must be
done through the separate schema update mechanism.

Only append to the patches list, never remove entries and never re-order them.
*/
var patches = []patch{
	{name: "rename_channels_to_upstream_channels", stage: PreSecurityInfrastructure, scope: scopeCluster, run: patchRenameChannelsToUpstreamChannels},
	{name: "remove_var_lib_operations_center_terraform_dirs", stage: PreSecurityInfrastructure, scope: scopeMember, run: patchRemoveVarLibOperationCenterTerraformDirs},
	{name: "remove_var_cache_operations_center_acme_dir", stage: PreSecurityInfrastructure, scope: scopeMember, run: patchRemoveVarCacheOperationsCenterACMEDir},
	{name: "remove_rolling_update_warnings_with_progress_scope", stage: PreSecurityInfrastructure, scope: scopeCluster, run: patchRemoveRollingUpdateWarningsWithProgressScope},
	{name: "remove_warnings_of_deleted_servers_and_clusters", stage: PreSecurityInfrastructure, scope: scopeCluster, run: patchRemoveWarningsOfDeletedServersAndClusters},
}

func patchRenameChannelsToUpstreamChannels(ctx context.Context, name string, _ dbdriver.DBTX, _ *os.Root, _ *os.Root) error {
	updatesCfg := config.GetUpdates()

	updatesCfg.FilterExpression = strings.ReplaceAll(updatesCfg.FilterExpression, "channels", "upstream_channels")
	return config.UpdateUpdates(ctx, updatesCfg.UpdatesPut)
}

func patchRemoveVarLibOperationCenterTerraformDirs(ctx context.Context, name string, _ dbdriver.DBTX, varRoot *os.Root, _ *os.Root) error {
	err := varRoot.RemoveAll("servercerts")
	if err != nil {
		return err
	}

	return varRoot.RemoveAll("terraform")
}

func patchRemoveVarCacheOperationsCenterACMEDir(ctx context.Context, name string, _ dbdriver.DBTX, _ *os.Root, cacheRoot *os.Root) error {
	return cacheRoot.RemoveAll("acme")
}

// The progress of the update was the scope of these warnings, so nothing removes them anymore.
// The values are literals, since a released patch must not change with the constants.
func patchRemoveRollingUpdateWarningsWithProgressScope(ctx context.Context, name string, db dbdriver.DBTX, _ *os.Root, _ *os.Root) error {
	_, err := db.ExecContext(ctx, `DELETE FROM warnings WHERE type = ? AND entity_type = ? AND scope NOT IN (?, ?)`, "Cluster update next action failed", "cluster", "poll_servers", "rolling_update")
	return err
}

// Only a delete or a rename removes these warnings, so nothing removes the ones from before the upgrade.
// The certificate check also reports the shared certificate of a clustered Operations Center, which has no server record.
func patchRemoveWarningsOfDeletedServersAndClusters(ctx context.Context, name string, db dbdriver.DBTX, _ *os.Root, _ *os.Root) error {
	_, err := db.ExecContext(ctx, `DELETE FROM warnings
WHERE (entity_type = 'cluster' AND entity NOT IN (SELECT name FROM clusters))
   OR (entity_type = 'server' AND entity NOT IN (SELECT name FROM servers) AND NOT (scope = 'certificate_validity_check' AND entity = 'operations-center'))`)
	return err
}

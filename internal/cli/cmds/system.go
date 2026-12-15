package cmds

import (
	"github.com/spf13/cobra"

	"github.com/FuturFusion/operations-center/internal/cli/cmds/system"
	"github.com/FuturFusion/operations-center/internal/client"
)

type CmdSystem struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdSystem) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "system"
	cmd.Short = "Configure Operations Center"
	cmd.Long = `Description:
  Configure Operations Center

  Shows and changes the configuration of Operations Center itself. To configure
  the Hypervisor OS of a server, use
  "operations-center provisioning server system". To configure the Hypervisor
  OS of Operations Center, use "operations-center admin os system".
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	certificateCmd := system.CmdCertificate{
		OCClient: c.OCClient,
	}

	cmd.AddCommand(certificateCmd.Command())

	networkCmd := system.CmdNetwork{
		OCClient: c.OCClient,
	}

	cmd.AddCommand(networkCmd.Command())

	securityCmd := system.CmdSecurity{
		OCClient: c.OCClient,
	}

	cmd.AddCommand(securityCmd.Command())

	settingsCmd := system.CmdSettings{
		OCClient: c.OCClient,
	}

	cmd.AddCommand(settingsCmd.Command())

	updatesCmd := system.CmdUpdates{
		OCClient: c.OCClient,
	}

	cmd.AddCommand(updatesCmd.Command())

	clusterCmd := system.CmdCluster{
		OCClient: c.OCClient,
	}

	cmd.AddCommand(clusterCmd.Command())

	cleanCacheCmd := system.CmdCleanCache{
		OCClient: c.OCClient,
	}

	cmd.AddCommand(cleanCacheCmd.Command())

	backupCmd := system.CmdBackup{
		OCClient: c.OCClient,
	}

	cmd.AddCommand(backupCmd.Command())

	restoreCmd := system.CmdRestore{
		OCClient: c.OCClient,
	}

	cmd.AddCommand(restoreCmd.Command())

	return cmd
}

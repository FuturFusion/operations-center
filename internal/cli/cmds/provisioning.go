package cmds

import (
	"github.com/spf13/cobra"

	"github.com/FuturFusion/operations-center/internal/cli/cmds/provisioning"
	"github.com/FuturFusion/operations-center/internal/client"
)

type CmdProvisioning struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdProvisioning) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "provisioning"
	cmd.Short = "Manage servers, clusters and their updates"
	cmd.Long = `Description:
  Manage servers, clusters and their updates

  Manages the servers, the Incus clusters, the cluster templates, the
  provisioning tokens, the updates and the update channels.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	ChannelCmd := provisioning.CmdChannel{
		OCClient: c.OCClient,
	}

	cmd.AddCommand(ChannelCmd.Command())

	clusterCmd := provisioning.CmdCluster{
		OCClient: c.OCClient,
	}

	cmd.AddCommand(clusterCmd.Command())

	clusterTemplateCmd := provisioning.CmdClusterTemplate{
		OCClient: c.OCClient,
	}

	cmd.AddCommand(clusterTemplateCmd.Command())

	serverCmd := provisioning.CmdServer{
		OCClient: c.OCClient,
	}

	cmd.AddCommand(serverCmd.Command())

	tokenCmd := provisioning.CmdToken{
		OCClient: c.OCClient,
	}

	cmd.AddCommand(tokenCmd.Command())

	updateCmd := provisioning.CmdUpdate{
		OCClient: c.OCClient,
	}

	cmd.AddCommand(updateCmd.Command())

	return cmd
}

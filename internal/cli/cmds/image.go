package cmds

import (
	"github.com/spf13/cobra"

	"github.com/FuturFusion/operations-center/internal/cli/cmds/image"
	"github.com/FuturFusion/operations-center/internal/client"
)

type CmdImage struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdImage) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "image"
	cmd.Short = "Manage images"
	cmd.Long = `Description:
  Manage images

  Manages the images that Operations Center provides to Incus.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	IncusImageCmd := image.CmdIncusImage{
		OCClient: c.OCClient,
	}

	cmd.AddCommand(IncusImageCmd.Command())

	return cmd
}

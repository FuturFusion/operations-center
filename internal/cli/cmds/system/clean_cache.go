package system

import (
	"github.com/spf13/cobra"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
)

type CmdCleanCache struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdCleanCache) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "clean-cache"
	cmd.Short = "Clean up the cache"
	cmd.Long = `Description:
  Clean up the cache

  Removes the cached installation images of token seeds. Operations Center
  creates them again on the next download. An image that is being created at
  this moment is removed as well. Its download fails and must be retried.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *CmdCleanCache) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return nil
}

func (c *CmdCleanCache) run(cmd *cobra.Command, args []string) error {
	err := c.OCClient.CleanSystemCache(cmd.Context())
	if err != nil {
		return err
	}

	return nil
}

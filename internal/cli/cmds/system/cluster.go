package system

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"

	"github.com/lxc/incus/v7/shared/termios"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v4"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/environment/osenv"
	"github.com/FuturFusion/operations-center/internal/util/editor"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

type CmdCluster struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdCluster) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "cluster"
	cmd.Short = "Show and change the cluster configuration"
	cmd.Long = `Description:
  Show and change the cluster configuration

  The cluster configuration holds the time without heartbeats after which a
  member of the Operations Center cluster counts as offline.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// Show
	clusterShowCmd := cmdClusterShow{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterShowCmd.Command())

	// Update
	clusterEditCmd := cmdClusterEdit{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterEditCmd.Command())

	return cmd
}

// Show cluster config.
type cmdClusterShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdClusterShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show"
	cmd.Short = "Show the cluster configuration"
	cmd.Long = `Description:
  Show the cluster configuration

  The output is YAML, unless --format is set.
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "", `Format (json|yaml)`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	validFormats := []string{"", "json", "yaml"}
	if !slices.Contains(validFormats, c.flagFormat) {
		return fmt.Errorf(`Invalid value for flag "--format": %q`, c.flagFormat)
	}

	return nil
}

func (c *cmdClusterShow) run(cmd *cobra.Command, args []string) error {
	config, _, err := c.ocClient.GetSystemClusterConfig(cmd.Context())
	if err != nil {
		return err
	}

	switch c.flagFormat {
	case "json":
		enc := json.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent("", "  ")
		err = enc.Encode(config)

	default:
		enc := yaml.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent(2)
		err = enc.Encode(config)
	}

	return err
}

// Edit server system cluster configuration.
type cmdClusterEdit struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdClusterEdit) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "edit"
	cmd.Short = "Edit the cluster configuration"
	cmd.Long = `Description:
  Edit the cluster configuration

  ` + editor.HelpText + `
`
	cmd.Example = `  operations-center system cluster show > cluster.yaml
  operations-center system cluster edit < cluster.yaml`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

// helpTemplate returns a sample YAML configuration and guidelines for editing instance configurations.
func (c *cmdClusterEdit) helpTemplate() string {
	return `### This is a YAML representation of the cluster configuration.
### Any line starting with a '#' is ignored.`
}

func (c *cmdClusterEdit) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return nil
}

func (c *cmdClusterEdit) run(cmd *cobra.Command, args []string) error {
	// If stdin isn't a terminal, read text from it.
	if !termios.IsTerminal(osenv.GetStdinFd()) {
		return editor.FromReader(
			os.Stdin,
			func(newdata system.ClusterPut) error {
				return c.ocClient.UpdateSystemClusterConfig(cmd.Context(), newdata, "")
			},
		)
	}

	clusterConfig, etag, err := c.ocClient.GetSystemClusterConfig(cmd.Context())
	if err != nil {
		return err
	}

	return editor.Edit(
		c.helpTemplate(),
		clusterConfig,
		func(newdata system.ClusterPut) error {
			return c.ocClient.UpdateSystemClusterConfig(cmd.Context(), newdata, etag)
		},
		editor.WithErrorFormatter(client.FormatError),
	)
}

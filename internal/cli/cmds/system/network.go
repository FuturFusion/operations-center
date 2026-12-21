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

type CmdNetwork struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdNetwork) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "network"
	cmd.Short = "Show and change the network configuration"
	cmd.Long = `Description:
  Show and change the network configuration

  The network configuration holds the address that servers use to connect to
  Operations Center, the listen address of the REST API and the address for
  the communication between the members of the Operations Center cluster.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// Show
	networkShowCmd := cmdNetworkShow{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(networkShowCmd.Command())

	// Update
	networkEditCmd := cmdNetworkEdit{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(networkEditCmd.Command())

	return cmd
}

// Show network config.
type cmdNetworkShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdNetworkShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show"
	cmd.Short = "Show the network configuration"
	cmd.Long = `Description:
  Show the network configuration

  The output is YAML, unless --format is set.
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "", `Format (json|yaml)`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdNetworkShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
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

func (c *cmdNetworkShow) run(cmd *cobra.Command, args []string) error {
	config, _, err := c.ocClient.GetSystemNetworkConfig(cmd.Context())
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

// Edit server system network configuration.
type cmdNetworkEdit struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdNetworkEdit) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "edit"
	cmd.Short = "Edit the network configuration"
	cmd.Long = `Description:
  Edit the network configuration

  ` + editor.HelpText + `
`
	cmd.Example = `  operations-center system network show > network.yaml
  operations-center system network edit < network.yaml`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

// helpTemplate returns a sample YAML configuration and guidelines for editing instance configurations.
func (c *cmdNetworkEdit) helpTemplate() string {
	return `### This is a YAML representation of the network configuration.
### Any line starting with a '#' is ignored.`
}

func (c *cmdNetworkEdit) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return nil
}

func (c *cmdNetworkEdit) run(cmd *cobra.Command, args []string) error {
	// If stdin isn't a terminal, read text from it.
	if !termios.IsTerminal(osenv.GetStdinFd()) {
		return editor.FromReader(
			os.Stdin,
			func(newdata system.NetworkPut) error {
				return c.ocClient.UpdateSystemNetworkConfig(cmd.Context(), newdata, "")
			},
		)
	}

	networkConfig, etag, err := c.ocClient.GetSystemNetworkConfig(cmd.Context())
	if err != nil {
		return err
	}

	return editor.Edit(
		c.helpTemplate(),
		networkConfig,
		func(newdata system.NetworkPut) error {
			return c.ocClient.UpdateSystemNetworkConfig(cmd.Context(), newdata, etag)
		},
		editor.WithErrorFormatter(client.FormatError),
	)
}

package provisioning

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"

	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus/v7/shared/termios"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v4"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/environment/osenv"
	"github.com/FuturFusion/operations-center/internal/util/editor"
	"github.com/FuturFusion/operations-center/shared/api"
)

// Configure server system network.
type cmdServerSystemNetwork struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdServerSystemNetwork) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "network"
	cmd.Short = "Show and change the network configuration of a server"
	cmd.Long = `Description:
  Show and change the network configuration of a server

  The configuration has the format of the Hypervisor OS API.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// Edit
	serverSystemNetworkEditCmd := cmdServerSystemNetworkEdit{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverSystemNetworkEditCmd.Command())

	// Show
	serverSystemNetworkShowCmd := cmdServerSystemNetworkShow{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverSystemNetworkShowCmd.Command())

	return cmd
}

// Edit server system network configuration.
type cmdServerSystemNetworkEdit struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdServerSystemNetworkEdit) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "edit <name>"
	cmd.Short = "Edit the network configuration of a server"
	cmd.Long = `Description:
  Edit the network configuration of a server

  ` + editor.HelpText + `
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

// helpTemplate returns a sample YAML configuration and guidelines for editing system network configuration.
func (c *cmdServerSystemNetworkEdit) helpTemplate() string {
	return `### This is a YAML representation of the configuration.
### Any line starting with a '# will be ignored.
###
### A sample configuration looks like:
###
### dns:
###   hostname: host
###   domain: local
###   search_domains:
###     - local
###   nameservers:
###     - 1.1.1.1
### time:
###   ntp_servers:
###     - 0.pool.ntp.org
### interfaces:
###   - name: eth0
###     mtu: 1500
###     addresses:
###       - 192.168.1.2`
}

func (c *cmdServerSystemNetworkEdit) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerSystemNetworkEdit) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	// If stdin isn't a terminal, read text from it.
	if !termios.IsTerminal(osenv.GetStdinFd()) {
		return editor.FromReader(
			os.Stdin,
			func(newdata api.ServerSystemNetwork) error {
				return c.ocClient.UpdateServerSystemNetwork(cmd.Context(), name, newdata)
			},
		)
	}

	networkConfig, err := c.ocClient.GetServerSystemNetwork(cmd.Context(), name)
	if err != nil {
		return err
	}

	return editor.Edit(
		c.helpTemplate(),
		networkConfig.Config,
		func(newdata incusosapi.SystemNetworkConfig) error {
			return c.ocClient.UpdateServerSystemNetwork(cmd.Context(), name, api.ServerSystemNetwork{
				Config: &newdata,
			})
		},
		editor.WithErrorFormatter(client.FormatError),
	)
}

// Show server system network configuration.
type cmdServerSystemNetworkShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdServerSystemNetworkShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show <name>"
	cmd.Short = "Show the network configuration of a server"
	cmd.Long = `Description:
  Show the network configuration of a server
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "", `Format (json|yaml)`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerSystemNetworkShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	validFormats := []string{"", "json", "yaml"}
	if !slices.Contains(validFormats, c.flagFormat) {
		return fmt.Errorf(`Invalid value for flag "--format": %q`, c.flagFormat)
	}

	return nil
}

func (c *cmdServerSystemNetworkShow) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	networkConfig, err := c.ocClient.GetServerSystemNetwork(cmd.Context(), name)
	if err != nil {
		return err
	}

	switch c.flagFormat {
	case "json":
		enc := json.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent("", "  ")
		err = enc.Encode(networkConfig)

	default:
		enc := yaml.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent(2)
		err = enc.Encode(networkConfig)
	}

	return err
}

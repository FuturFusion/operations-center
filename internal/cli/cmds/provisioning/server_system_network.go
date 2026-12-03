package provisioning

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"

	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus/v7/shared/termios"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v4"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/environment"
	"github.com/FuturFusion/operations-center/internal/util/decodestrict"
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
	cmd.Short = "Interact with system network configuration of servers"
	cmd.Long = `Description:
  Interact with system network configuration of servers

  Configure system network of servers.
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
	cmd.Short = "Edit server system network"
	cmd.Long = `Description:
  Edit server system network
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
	if !termios.IsTerminal(environment.GetStdinFd()) {
		contents, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}

		newdata := api.ServerSystemNetwork{}
		err = decodestrict.YAML(contents, &newdata)
		if err != nil {
			return err
		}

		err = c.ocClient.UpdateServerSystemNetwork(cmd.Context(), name, newdata)
		if err != nil {
			return err
		}

		return nil
	}

	networkConfig, err := c.ocClient.GetServerSystemNetwork(cmd.Context(), name)
	if err != nil {
		return err
	}

	b := &bytes.Buffer{}
	encoder := yaml.NewEncoder(b)
	encoder.SetIndent(2)
	err = encoder.Encode(networkConfig.Config)
	if err != nil {
		return err
	}

	// Spawn the editor
	content, err := editor.Spawn("", append([]byte(c.helpTemplate()+"\n\n"), b.Bytes()...))
	if err != nil {
		return err
	}

	for {
		newdata := incusosapi.SystemNetworkConfig{}
		err = decodestrict.YAML(content, &newdata)
		if err == nil {
			err = c.ocClient.UpdateServerSystemNetwork(cmd.Context(), name, api.ServerSystemNetwork{
				Config: &newdata,
			})
		}

		// Respawn the editor
		if err != nil {
			fmt.Fprintf(os.Stderr, "Config parsing error: %s\n", err)
			fmt.Println("Press enter to open the editor again or ctrl+c to abort change")

			_, err := os.Stdin.Read(make([]byte, 1))
			if err != nil {
				return err
			}

			content, err = editor.Spawn("", content)
			if err != nil {
				return err
			}

			continue
		}

		break
	}

	return nil
}

// Show server system network configuration.
type cmdServerSystemNetworkShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdServerSystemNetworkShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show <name>"
	cmd.Short = "Show server system network"
	cmd.Long = `Description:
  Show server system network.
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

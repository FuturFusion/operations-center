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

type CmdUpdates struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdUpdates) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "updates"
	cmd.Short = "Show and change the update configuration"
	cmd.Long = `Description:
  Show and change the update configuration

  The update configuration holds the source of updates, the root CA
  certificate that signs them, the filter expressions for updates and update
  files and the default channels.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// Show
	updatesShowCmd := cmdUpdatesShow{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(updatesShowCmd.Command())

	// Update
	updatesEditCmd := cmdUpdatesEdit{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(updatesEditCmd.Command())

	return cmd
}

// Show updates config.
type cmdUpdatesShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdUpdatesShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show"
	cmd.Short = "Show the update configuration"
	cmd.Long = `Description:
  Show the update configuration

  The output is YAML, unless --format is set.
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "", `Format (json|yaml)`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdUpdatesShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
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

func (c *cmdUpdatesShow) run(cmd *cobra.Command, args []string) error {
	config, _, err := c.ocClient.GetSystemUpdatesConfig(cmd.Context())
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

// Edit server system updates configuration.
type cmdUpdatesEdit struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdUpdatesEdit) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "edit"
	cmd.Short = "Edit the update configuration"
	cmd.Long = `Description:
  Edit the update configuration

  ` + editor.HelpText + `
`
	cmd.Example = `  operations-center system updates show > updates.yaml
  operations-center system updates edit < updates.yaml`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

// helpTemplate returns a sample YAML configuration and guidelines for editing instance configurations.
func (c *cmdUpdatesEdit) helpTemplate() string {
	return `### This is a YAML representation of the updates configuration.
### Any line starting with a '#' is ignored.`
}

func (c *cmdUpdatesEdit) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return nil
}

func (c *cmdUpdatesEdit) run(cmd *cobra.Command, args []string) error {
	// If stdin isn't a terminal, read text from it.
	if !termios.IsTerminal(osenv.GetStdinFd()) {
		return editor.FromReader(
			os.Stdin,
			func(newdata system.UpdatesPut) error {
				return c.ocClient.UpdateSystemUpdatesConfig(cmd.Context(), newdata, "")
			},
		)
	}

	updatesConfig, etag, err := c.ocClient.GetSystemUpdatesConfig(cmd.Context())
	if err != nil {
		return err
	}

	return editor.Edit(
		c.helpTemplate(),
		updatesConfig,
		func(newdata system.UpdatesPut) error {
			return c.ocClient.UpdateSystemUpdatesConfig(cmd.Context(), newdata, etag)
		},
		editor.WithErrorFormatter(client.FormatError),
	)
}

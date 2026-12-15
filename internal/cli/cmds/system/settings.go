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

type CmdSettings struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdSettings) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "settings"
	cmd.Short = "Show and change the settings"
	cmd.Long = `Description:
  Show and change the settings

  The settings hold the log levels, pprof, the metrics endpoint and the
  scriptlet that runs when a server registers.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// Show
	settingsShowCmd := cmdSettingsShow{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(settingsShowCmd.Command())

	// Update
	settingsEditCmd := cmdSettingsEdit{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(settingsEditCmd.Command())

	return cmd
}

// Show settings config.
type cmdSettingsShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdSettingsShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show"
	cmd.Short = "Show the settings"
	cmd.Long = `Description:
  Show the settings

  The output is YAML, unless --format is set.
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "", `Format (json|yaml)`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdSettingsShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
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

func (c *cmdSettingsShow) run(cmd *cobra.Command, args []string) error {
	config, _, err := c.ocClient.GetSystemSettingsConfig(cmd.Context())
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

// Edit server system settings configuration.
type cmdSettingsEdit struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdSettingsEdit) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "edit"
	cmd.Short = "Edit the settings"
	cmd.Long = `Description:
  Edit the settings

  ` + editor.HelpText + `
`
	cmd.Example = `  operations-center system settings show > settings.yaml
  operations-center system settings edit < settings.yaml`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

// helpTemplate returns a sample YAML configuration and guidelines for editing instance configurations.
func (c *cmdSettingsEdit) helpTemplate() string {
	return `### This is a YAML representation of the settings configuration.
### Any line starting with a '#' is ignored.`
}

func (c *cmdSettingsEdit) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return nil
}

func (c *cmdSettingsEdit) run(cmd *cobra.Command, args []string) error {
	// If stdin isn't a terminal, read text from it.
	if !termios.IsTerminal(osenv.GetStdinFd()) {
		return editor.FromReader(
			os.Stdin,
			func(newdata system.SettingsPut) error {
				return c.ocClient.UpdateSystemSettingsConfig(cmd.Context(), newdata, "")
			},
		)
	}

	settingsConfig, etag, err := c.ocClient.GetSystemSettingsConfig(cmd.Context())
	if err != nil {
		return err
	}

	return editor.Edit(
		c.helpTemplate(),
		settingsConfig,
		func(newdata system.SettingsPut) error {
			return c.ocClient.UpdateSystemSettingsConfig(cmd.Context(), newdata, etag)
		},
		editor.WithErrorFormatter(client.FormatError),
	)
}

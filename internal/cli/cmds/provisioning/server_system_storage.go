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

// Configure server system storage.
type cmdServerSystemStorage struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdServerSystemStorage) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "storage"
	cmd.Short = "Show and change the storage configuration of a server"
	cmd.Long = `Description:
  Show and change the storage configuration of a server

  The configuration has the format of the Hypervisor OS API.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// Edit
	serverSystemStorageEditCmd := cmdServerSystemStorageEdit{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverSystemStorageEditCmd.Command())

	// Show
	serverSystemStorageShowCmd := cmdServerSystemStorageShow{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverSystemStorageShowCmd.Command())

	return cmd
}

// Edit server system storage configuration.
type cmdServerSystemStorageEdit struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdServerSystemStorageEdit) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "edit <name>"
	cmd.Short = "Edit the storage configuration of a server"
	cmd.Long = `Description:
  Edit the storage configuration of a server

  ` + editor.HelpText + `
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

// helpTemplate returns a sample YAML configuration and guidelines for editing system storage configuration.
func (c *cmdServerSystemStorageEdit) helpTemplate() string {
	return `### This is a YAML representation of the configuration.
### Any line starting with a '# will be ignored.
###
### scrub_schedule: ""
### pools:
###   - name: zfs0
###     type: zfs-raid0
###     devices: []
###     cache: []
###     log: []`
}

func (c *cmdServerSystemStorageEdit) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerSystemStorageEdit) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	// If stdin isn't a terminal, read text from it.
	if !termios.IsTerminal(osenv.GetStdinFd()) {
		return editor.FromReader(
			os.Stdin,
			func(newdata api.ServerSystemStorage) error {
				return c.ocClient.UpdateServerSystemStorage(cmd.Context(), name, newdata)
			},
		)
	}

	storageConfig, err := c.ocClient.GetServerSystemStorage(cmd.Context(), name)
	if err != nil {
		return err
	}

	return editor.Edit(
		c.helpTemplate(),
		storageConfig.Config,
		func(newdata incusosapi.SystemStorageConfig) error {
			return c.ocClient.UpdateServerSystemStorage(cmd.Context(), name, api.ServerSystemStorage{
				Config: newdata,
			})
		},
		editor.WithErrorFormatter(client.FormatError),
	)
}

// Show server system storage configuration.
type cmdServerSystemStorageShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdServerSystemStorageShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show <name>"
	cmd.Short = "Show the storage configuration of a server"
	cmd.Long = `Description:
  Show the storage configuration of a server
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "", `Format (json|yaml)`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerSystemStorageShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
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

func (c *cmdServerSystemStorageShow) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	storageConfig, err := c.ocClient.GetServerSystemStorage(cmd.Context(), name)
	if err != nil {
		return err
	}

	switch c.flagFormat {
	case "json":
		enc := json.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent("", "  ")
		err = enc.Encode(storageConfig)

	default:
		enc := yaml.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent(2)
		err = enc.Encode(storageConfig)
	}

	return err
}

package provisioning

import (
	"fmt"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/shared/api"
)

// Configure server system.
type cmdServerSystem struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdServerSystem) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "system"
	cmd.Short = "Run system actions on a server"
	cmd.Long = `Description:
  Run system actions on a server

  Evacuates, restores, reboots, powers off, updates and resets servers, and
  changes their network and storage configuration.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// System Network
	serverSystemNetworkCmd := cmdServerSystemNetwork{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverSystemNetworkCmd.Command())

	// Evacuate
	serverEvacuateCmd := cmdServerEvacuate{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverEvacuateCmd.Command())

	// Factory reset
	serverFactoryResetCmd := cmdServerFactoryReset{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverFactoryResetCmd.Command())

	// Poweroff
	serverPoweroffCmd := cmdServerPoweroff{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverPoweroffCmd.Command())

	// System Reboot
	serverRebootCmd := cmdServerReboot{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverRebootCmd.Command())

	// Restore
	serverRestoreCmd := cmdServerRestore{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverRestoreCmd.Command())

	// System Update
	serverUpdateCmd := cmdServerUpdate{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverUpdateCmd.Command())

	// System Storage
	serverSystemStorageCmd := cmdServerSystemStorage{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverSystemStorageCmd.Command())

	return cmd
}

// Evacuate server.
type cmdServerEvacuate struct {
	ocClient *client.OperationsCenterClient

	flagForce bool
}

func (c *cmdServerEvacuate) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "evacuate <name>"
	cmd.Short = "Evacuate a server"
	cmd.Long = `Description:
  Evacuate a server

  Moves all instances away from a server of an Incus cluster and puts the
  server in maintenance.
`

	cmd.Flags().BoolVar(&c.flagForce, "force", false, "Run even if a cluster-wide update or reboot is in progress")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerEvacuate) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerEvacuate) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.EvacuateServerSystem(cmd.Context(), name, c.flagForce)
	if err != nil {
		return err
	}

	return nil
}

// Factory reset server.
type cmdServerFactoryReset struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdServerFactoryReset) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "factory-reset <name> [<token-uuid> [<token-seed-name>]]"
	cmd.Short = "Factory reset a server"
	cmd.Long = `Description:
  Factory reset a server

  Performs a factory reset on the server. This deletes all data on the server.
  The server and its inventory are removed from Operations Center. A server in
  a cluster cannot be reset.

  <token-uuid> is the UUID of a provisioning token. <token-seed-name> is the
  name of a token seed of this token. The server uses them to register again.
  Without them, Operations Center creates a token and uses the default seed
  values.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerFactoryReset) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 3)
	if exit {
		return err
	}

	if len(args) > 1 {
		_, err := uuid.Parse(args[1])
		if err != nil {
			return fmt.Errorf("Failed to parse token: %w", err)
		}
	}

	if len(args) > 2 {
		if args[2] == "" {
			return fmt.Errorf("Invalid token seed name: empty string")
		}
	}

	return nil
}

func (c *cmdServerFactoryReset) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	tokenArgs := make([]string, 0, 2)
	if len(args) > 1 {
		tokenArgs = args[1:]
	}

	err := c.ocClient.FactoryResetServerSystem(cmd.Context(), name, tokenArgs...)
	if err != nil {
		return err
	}

	return nil
}

// Poweroff server.
type cmdServerPoweroff struct {
	ocClient *client.OperationsCenterClient

	flagForce bool
}

func (c *cmdServerPoweroff) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "poweroff <name>"
	cmd.Short = "Power off a server"
	cmd.Long = `Description:
  Power off a server

  Shuts the server down through Hypervisor OS.
`

	cmd.Flags().BoolVar(&c.flagForce, "force", false, "Run even if a cluster-wide update or reboot is in progress, or a member of the Operations Center cluster is offline")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerPoweroff) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerPoweroff) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.PoweroffServerSystem(cmd.Context(), name, c.flagForce)
	if err != nil {
		return err
	}

	return nil
}

// Reboot server.
type cmdServerReboot struct {
	ocClient *client.OperationsCenterClient

	flagForce bool
}

func (c *cmdServerReboot) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "reboot <name>"
	cmd.Short = "Reboot a server"
	cmd.Long = `Description:
  Reboot a server

  Reboots the server through Hypervisor OS.
`

	cmd.Flags().BoolVar(&c.flagForce, "force", false, "Run even if a cluster-wide update or reboot is in progress, or a member of the Operations Center cluster is offline")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerReboot) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerReboot) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.RebootServerSystem(cmd.Context(), name, c.flagForce)
	if err != nil {
		return err
	}

	return nil
}

// Restore server.
type cmdServerRestore struct {
	ocClient *client.OperationsCenterClient

	flagForce bool
}

func (c *cmdServerRestore) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "restore <name>"
	cmd.Short = "Restore a server"
	cmd.Long = `Description:
  Restore a server

  Brings a server back from maintenance after an evacuation. The instances
  move back to the server.
`

	cmd.Flags().BoolVar(&c.flagForce, "force", false, "Run even if a cluster-wide update or reboot is in progress")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerRestore) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerRestore) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.RestoreServerSystem(cmd.Context(), name, c.flagForce)
	if err != nil {
		return err
	}

	return nil
}

// Update server.
type cmdServerUpdate struct {
	ocClient *client.OperationsCenterClient

	flagForce        bool
	flagUpdateOS     bool
	flagApplications []string
}

func (c *cmdServerUpdate) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "update <name>"
	cmd.Short = "Update a server"
	cmd.Long = `Description:
  Update a server

  Updates the Hypervisor OS and the applications of a server.

  Without any flag, the OS and every installed application are updated. Use
  "--os" to update the OS on its own or "--application" to update the given
  applications. The two flags can not be combined.
`

	cmd.Flags().BoolVar(&c.flagForce, "force", false, "Run even if a cluster-wide update or reboot is in progress, or a member of the Operations Center cluster is offline")
	cmd.Flags().BoolVar(&c.flagUpdateOS, "os", false, "Update only the OS, not the applications")
	cmd.Flags().StringSliceVar(&c.flagApplications, "application", nil, "Update only this application. Can be repeated")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerUpdate) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	if c.flagUpdateOS && len(c.flagApplications) > 0 {
		return fmt.Errorf(`"--os" and "--application" can not be combined`)
	}

	return nil
}

func (c *cmdServerUpdate) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	// Without "--application", the OS is updated, which covers the applications unless "--os" is given.
	updateRequest := api.ServerUpdatePost{
		OS: api.ServerUpdateApplication{
			Name:          "os",
			TriggerUpdate: len(c.flagApplications) == 0,
		},
		OSOnly: c.flagUpdateOS,
	}

	for _, application := range c.flagApplications {
		updateRequest.Applications = append(updateRequest.Applications, api.ServerUpdateApplication{
			Name:          application,
			TriggerUpdate: true,
		})
	}

	err := c.ocClient.UpdateServerSystem(cmd.Context(), name, updateRequest, c.flagForce)
	if err != nil {
		return err
	}

	return nil
}

package provisioning

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
)

// Interact with BMC of servers.
type cmdServerBMC struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdServerBMC) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "bmc"
	cmd.Short = "Control a server through its BMC"
	cmd.Long = `Description:
  Control a server through its BMC

  Controls a server through its baseboard management controller (BMC), for
  example the power, the BIOS settings and the virtual media.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// Refresh
	serverBMCDataRefreshCmd := cmdServerBMCDataRefresh{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverBMCDataRefreshCmd.Command())
	// Server Power On
	serverBMCServerPowerOnCmd := cmdServerBMCServerPowerOn{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverBMCServerPowerOnCmd.Command())

	// Server Power Off
	serverBMCServerPowerOffCmd := cmdServerBMCServerPowerOff{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverBMCServerPowerOffCmd.Command())

	// Server Restart
	serverBMCServerRestartCmd := cmdServerBMCServerRestart{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverBMCServerRestartCmd.Command())

	// Server locate
	serverBMCServerLocateCmd := cmdServerBMCServerLocate{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverBMCServerLocateCmd.Command())

	// BIOS attributes
	serverBMCBIOSAttributesCmd := cmdServerBMCBIOSAttributes{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverBMCBIOSAttributesCmd.Command())

	// Apply secure boot certificates
	serverBMCApplySecureBootCertificatesCmd := cmdServerBMCApplySecureBootCertificates{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverBMCApplySecureBootCertificatesCmd.Command())

	// Reset secure boot keys
	serverBMCResetSecureBootKeysCmd := cmdServerBMCResetSecureBootKeys{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverBMCResetSecureBootKeysCmd.Command())

	// Logs
	serverBMCLogsCmd := cmdServerBMCLogs{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverBMCLogsCmd.Command())

	// Log entries
	serverBMCLogEntriesCmd := cmdServerBMCLogEntries{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverBMCLogEntriesCmd.Command())

	// Dump
	serverBMCDumpCmd := cmdServerBMCDump{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverBMCDumpCmd.Command())

	// Attach media
	serverBMCAttachMediaCmd := cmdServerBMCAttachMedia{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverBMCAttachMediaCmd.Command())

	// Detach media
	serverBMCDetachMediaCmd := cmdServerBMCDetachMedia{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(serverBMCDetachMediaCmd.Command())

	return cmd
}

// Refresh server's BMC data.
type cmdServerBMCDataRefresh struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdServerBMCDataRefresh) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "refresh <name>"
	cmd.Short = "Refresh the BMC data of a server"
	cmd.Long = `Description:
  Refresh the BMC data of a server

  Reads the BMC data of the server again, for example the hardware and the
  virtual media devices.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerBMCDataRefresh) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerBMCDataRefresh) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.BMCDataRefresh(cmd.Context(), name)
	if err != nil {
		return err
	}

	return nil
}

// Power on server via BMC.
type cmdServerBMCServerPowerOn struct {
	ocClient *client.OperationsCenterClient

	flagForce bool
}

func (c *cmdServerBMCServerPowerOn) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "server-power-on <name>"
	cmd.Short = "Power on a server through its BMC"
	cmd.Long = `Description:
  Power on a server through its BMC

  Sends the Redfish reset type On to the server. With --force, it sends the
  reset type ForceOn instead, which turns the server on at once.
`

	cmd.Flags().BoolVar(&c.flagForce, "force", false, "Use the Redfish reset type ForceOn instead of On")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerBMCServerPowerOn) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerBMCServerPowerOn) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.BMCServerPowerOn(cmd.Context(), name, c.flagForce)
	if err != nil {
		return err
	}

	return nil
}

// Power off server via BMC.
type cmdServerBMCServerPowerOff struct {
	ocClient *client.OperationsCenterClient

	flagForce bool
}

func (c *cmdServerBMCServerPowerOff) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "server-power-off <name>"
	cmd.Short = "Power off a server through its BMC"
	cmd.Long = `Description:
  Power off a server through its BMC

  Shuts the server down gracefully.
`

	cmd.Flags().BoolVar(&c.flagForce, "force", false, "Turn the power off at once instead of a graceful shutdown")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerBMCServerPowerOff) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerBMCServerPowerOff) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.BMCServerPowerOff(cmd.Context(), name, c.flagForce)
	if err != nil {
		return err
	}

	return nil
}

// Restart server via BMC.
type cmdServerBMCServerRestart struct {
	ocClient *client.OperationsCenterClient

	flagForce bool
}

func (c *cmdServerBMCServerRestart) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "server-restart <name>"
	cmd.Short = "Restart a server through its BMC"
	cmd.Long = `Description:
  Restart a server through its BMC

  Restarts the server gracefully.
`

	cmd.Flags().BoolVar(&c.flagForce, "force", false, "Reset the server at once instead of a graceful restart")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerBMCServerRestart) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerBMCServerRestart) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.BMCServerRestart(cmd.Context(), name, c.flagForce)
	if err != nil {
		return err
	}

	return nil
}

// Set the state of the location indicator LED of a server via BMC.
type cmdServerBMCServerLocate struct {
	ocClient *client.OperationsCenterClient
}

const (
	locationIndicatorStateOn  = "on"
	locationIndicatorStateOff = "off"
)

func (c *cmdServerBMCServerLocate) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "server-locate <name> <on|off>"
	cmd.Short = "Switch the location LED of a server on or off"
	cmd.Long = `Description:
  Switch the location LED of a server on or off

  The location LED helps to find the server in the data center.
`
	cmd.Example = `  operations-center provisioning server bmc server-locate server1 on`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerBMCServerLocate) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	if args[1] != locationIndicatorStateOn && args[1] != locationIndicatorStateOff {
		return fmt.Errorf("Invalid state %q, must be one of %q, %q", args[1], locationIndicatorStateOn, locationIndicatorStateOff)
	}

	return nil
}

func (c *cmdServerBMCServerLocate) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.BMCServerSetLocationIndicator(cmd.Context(), name, args[1] == locationIndicatorStateOn)
	if err != nil {
		return err
	}

	return nil
}

// Apply the secure boot certificates of a server via BMC.
type cmdServerBMCApplySecureBootCertificates struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdServerBMCApplySecureBootCertificates) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "apply-secure-boot-certificates <name>"
	cmd.Short = "Enroll the Secure Boot certificates of Hypervisor OS"
	cmd.Long = `Description:
  Enroll the Secure Boot certificates of Hypervisor OS

  Clears the KEK, DB and DBX Secure Boot databases of the server and fills them
  with the Secure Boot certificates of Hypervisor OS. A database that already
  holds these certificates is not changed. The Secure Boot allow lists of the
  matching BIOS profiles define which current entries stay.

  The server must be powered off. Its BIOS must allow changes to the Secure
  Boot databases. On most servers, this means Secure Boot is enabled with a
  custom policy in user mode. Configure the BIOS with
  "operations-center provisioning server bmc bios-attributes apply" and power
  cycle the server first.

  The certificates take effect when the server is powered on again.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerBMCApplySecureBootCertificates) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerBMCApplySecureBootCertificates) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.BMCApplySecureBootCertificates(cmd.Context(), name)
	if err != nil {
		return err
	}

	return nil
}

// Reset the secure boot keys of a server via BMC.
type cmdServerBMCResetSecureBootKeys struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdServerBMCResetSecureBootKeys) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "reset-secure-boot-keys <name>"
	cmd.Short = "Reset the Secure Boot keys of a server"
	cmd.Long = `Description:
  Reset the Secure Boot keys of a server

  Clears the UEFI Secure Boot key databases of the server. This puts the server
  in Secure Boot setup mode. In setup mode, the firmware accepts new keys
  without checks.

  The server must be powered off. A server that is already in setup mode is not
  changed. The change takes effect when the server is powered on again.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerBMCResetSecureBootKeys) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerBMCResetSecureBootKeys) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.BMCResetSecureBootKeys(cmd.Context(), name)
	if err != nil {
		return err
	}

	return nil
}

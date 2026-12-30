package provisioning

import (
	"github.com/spf13/cobra"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/shared/api"
)

// Attach installation media to a server via BMC.
type cmdServerBMCAttachMedia struct {
	ocClient *client.OperationsCenterClient

	flagType          string
	flagArchitecture  string
	flagChannel       string
	flagSetBootDevice bool
}

func (c *cmdServerBMCAttachMedia) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "attach-media <name> <virtual-media-id> <token-uuid> <token-seed-name>"
	cmd.Short = "Attach installation media to a server"
	cmd.Long = `Description:
  Attach installation media to a server

  Attaches the installation image of a token seed to a virtual media device of
  the server through its BMC. The BMC downloads the image from Operations
  Center without authentication, so the token seed must be public.

  <virtual-media-id> is the ID of a virtual media device in the form
  <service>:<id>, for example system:1 or manager:2. The BMC data of the
  server lists the devices.

  With --set-boot-device, the server boots from the media at the next boot.
  The permanent boot order is not changed. Detaching the media restores the
  default boot configuration.
`
	cmd.Example = `  operations-center provisioning server bmc attach-media server1 system:1 <token-uuid> bmc-seed --set-boot-device`

	cmd.Flags().StringVar(&c.flagType, "type", "iso", "Type of the image (iso|raw)")
	cmd.Flags().StringVar(&c.flagArchitecture, "architecture", "x86_64", "CPU architecture of the image (x86_64|aarch64)")
	cmd.Flags().StringVar(&c.flagChannel, "channel", "", "Channel of the update that is used to create the image. The default is the channel of the token")
	cmd.Flags().BoolVar(&c.flagSetBootDevice, "set-boot-device", false, "Register the virtual media as the boot device for the next boot")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerBMCAttachMedia) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 4, 4)
	if exit {
		return err
	}

	return validateImageTypeAndArchitecture(cmd.Flag("type").Value.String(), cmd.Flag("architecture").Value.String())
}

func (c *cmdServerBMCAttachMedia) run(cmd *cobra.Command, args []string) error {
	name := args[0]
	virtualMediaID := args[1]
	tokenUUID := args[2]
	seed := args[3]

	err := c.ocClient.BMCAttachMedia(cmd.Context(), name, api.ServerBMCAttachMedia{
		TokenUUID:      tokenUUID,
		Seed:           seed,
		Type:           c.flagType,
		Architecture:   c.flagArchitecture,
		Channel:        c.flagChannel,
		VirtualMediaID: virtualMediaID,
		SetBootDevice:  c.flagSetBootDevice,
	})
	if err != nil {
		return err
	}

	return nil
}

// Detach installation media from a server via BMC.
type cmdServerBMCDetachMedia struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdServerBMCDetachMedia) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "detach-media <name> <virtual-media-id>"
	cmd.Short = "Detach installation media from a server"
	cmd.Long = `Description:
  Detach installation media from a server

  <virtual-media-id> is the ID of a virtual media device in the form
  <service>:<id>, for example system:1 or manager:2. The BMC data of the
  server lists the devices.

  If the server boots from this media, the default boot configuration is
  restored as well.
`
	cmd.Example = `  operations-center provisioning server bmc detach-media server1 system:1`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerBMCDetachMedia) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerBMCDetachMedia) run(cmd *cobra.Command, args []string) error {
	name := args[0]
	virtualMediaID := args[1]

	err := c.ocClient.BMCDetachMedia(cmd.Context(), name, api.ServerBMCDetachMedia{
		VirtualMediaID: virtualMediaID,
	})
	if err != nil {
		return err
	}

	return nil
}

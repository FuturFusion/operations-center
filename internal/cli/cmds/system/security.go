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

type CmdSecurity struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdSecurity) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "security"
	cmd.Short = "Show and change the security configuration"
	cmd.Long = `Description:
  Show and change the security configuration

  The security configuration holds OpenID Connect (OIDC), OpenFGA, ACME
  (automatic certificates), the trusted client certificates and the trusted
  HTTPS proxies.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// Show
	securityShowCmd := cmdSecurityShow{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(securityShowCmd.Command())

	// Update
	securityEditCmd := cmdSecurityEdit{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(securityEditCmd.Command())

	return cmd
}

// Show security config.
type cmdSecurityShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdSecurityShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show"
	cmd.Short = "Show the security configuration"
	cmd.Long = `Description:
  Show the security configuration

  The output is YAML, unless --format is set.
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "", `Format (json|yaml)`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdSecurityShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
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

func (c *cmdSecurityShow) run(cmd *cobra.Command, args []string) error {
	config, _, err := c.ocClient.GetSystemSecurityConfig(cmd.Context())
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

// Edit server system security configuration.
type cmdSecurityEdit struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdSecurityEdit) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "edit"
	cmd.Short = "Edit the security configuration"
	cmd.Long = `Description:
  Edit the security configuration

  ` + editor.HelpText + `
`
	cmd.Example = `  operations-center system security show > security.yaml
  operations-center system security edit < security.yaml`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

// helpTemplate returns a sample YAML configuration and guidelines for editing instance configurations.
func (c *cmdSecurityEdit) helpTemplate() string {
	return `### This is a YAML representation of the security configuration.
### Any line starting with a '#' is ignored.`
}

func (c *cmdSecurityEdit) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return nil
}

func (c *cmdSecurityEdit) run(cmd *cobra.Command, args []string) error {
	// If stdin isn't a terminal, read text from it.
	if !termios.IsTerminal(osenv.GetStdinFd()) {
		return editor.FromReader(
			os.Stdin,
			func(newdata system.SecurityPut) error {
				return c.ocClient.UpdateSystemSecurityConfig(cmd.Context(), newdata, "")
			},
		)
	}

	securityConfig, etag, err := c.ocClient.GetSystemSecurityConfig(cmd.Context())
	if err != nil {
		return err
	}

	return editor.Edit(
		c.helpTemplate(),
		securityConfig,
		func(newdata system.SecurityPut) error {
			return c.ocClient.UpdateSystemSecurityConfig(cmd.Context(), newdata, etag)
		},
		editor.WithErrorFormatter(client.FormatError),
	)
}

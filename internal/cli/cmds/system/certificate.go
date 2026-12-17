package system

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v4"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

type CmdCertificate struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdCertificate) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "certificate"
	cmd.Short = "Manage the server certificate"
	cmd.Long = `Description:
  Manage the server certificate

  Operations Center presents its server certificate to the clients of the REST
  API and to the managed servers. All members of an Operations Center cluster
  share one server certificate.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// Show
	certificateShowCmd := cmdCertificateShow{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(certificateShowCmd.Command())

	// Set
	certificateSetCmd := cmdCertificateSet{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(certificateSetCmd.Command())

	// Renew
	certificateRenewCmd := cmdCertificateRenew{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(certificateRenewCmd.Command())

	return cmd
}

// Show system server certificate.
type cmdCertificateShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdCertificateShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show"
	cmd.Short = "Show the server certificate"
	cmd.Long = `Description:
  Show the server certificate

  The private key is never shown.
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "", `Format (json|yaml)`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdCertificateShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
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

func (c *cmdCertificateShow) run(cmd *cobra.Command, args []string) error {
	certificate, err := c.ocClient.GetSystemCertificate(cmd.Context())
	if err != nil {
		return err
	}

	switch c.flagFormat {
	case "json":
		enc := json.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent("", "  ")
		err = enc.Encode(certificate)

	default:
		enc := yaml.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent(2)
		err = enc.Encode(certificate)
	}

	return err
}

// Set system server certificate.
type cmdCertificateSet struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdCertificateSet) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "set <cert.crt> <cert.key>"
	cmd.Short = "Set the server certificate"
	cmd.Long = `Description:
  Set the server certificate

  Replaces the server certificate and its private key. <cert.crt> and
  <cert.key> are PEM files. The certificate file can contain intermediate CA
  certificates after the server certificate. Operations Center uses the new
  certificate at once and sends it to the managed servers.
`
	cmd.Example = `  operations-center system certificate set server.crt server.key`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdCertificateSet) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	return nil
}

func (c *cmdCertificateSet) run(cmd *cobra.Command, args []string) error {
	certificateFilename := args[0]
	keyFilename := args[1]

	certificatePEM, err := os.ReadFile(certificateFilename)
	if err != nil {
		return err
	}

	keyPEM, err := os.ReadFile(keyFilename)
	if err != nil {
		return err
	}

	certificateRequest := system.CertificatePost{
		Certificate: string(certificatePEM),
		Key:         string(keyPEM),
	}

	err = c.ocClient.SetSystemCertificate(cmd.Context(), certificateRequest)
	if err != nil {
		return err
	}

	return nil
}

// Renew system server certificate.
type cmdCertificateRenew struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdCertificateRenew) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "renew"
	cmd.Short = "Renew the server certificate"
	cmd.Long = `Description:
  Renew the server certificate

  Renews the server certificate through ACME now. ACME must be configured in
  "operations-center system security".
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdCertificateRenew) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return nil
}

func (c *cmdCertificateRenew) run(cmd *cobra.Command, args []string) error {
	err := c.ocClient.RenewSystemCertificate(cmd.Context())
	if err != nil {
		return err
	}

	return nil
}

package provisioning

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/lxc/incus-os/incus-osd/cli"
	"github.com/lxc/incus/v7/shared/termios"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v4"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/environment/osenv"
	"github.com/FuturFusion/operations-center/internal/util/editor"
	"github.com/FuturFusion/operations-center/internal/util/render"
	"github.com/FuturFusion/operations-center/internal/util/sort"
	"github.com/FuturFusion/operations-center/shared/api"
)

type CmdServer struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdServer) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "server"
	cmd.Short = "Manage servers"
	cmd.Long = `Description:
  Manage servers

  Manages the Hypervisor OS servers that are registered with Operations
  Center.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// BIOS profile
	serverBIOSProfileCmd := cmdServerBIOSProfile{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(serverBIOSProfileCmd.Command())

	// List
	serverListCmd := cmdServerList{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(serverListCmd.Command())

	// Pre-register
	serverPreRegisterCmd := cmdServerPreRegister{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(serverPreRegisterCmd.Command())

	// Edit
	serverEditCmd := cmdServerEdit{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(serverEditCmd.Command())

	// Remove
	serverRemoveCmd := cmdServerRemove{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(serverRemoveCmd.Command())

	// Rename
	serverRenameCmd := cmdServerRename{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(serverRenameCmd.Command())

	// Resync
	serverResyncCmd := cmdServerResync{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(serverResyncCmd.Command())

	// Show
	serverShowCmd := cmdServerShow{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(serverShowCmd.Command())

	// Changelog
	serverChangelogCmd := cmdServerChangelog{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(serverChangelogCmd.Command())

	// OS
	serverOSCmd := cmdServerOS{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(serverOSCmd.Command())

	// System
	serverSystemCmd := cmdServerSystem{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(serverSystemCmd.Command())

	// BMC
	serverBMCCmd := cmdServerBMC{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(serverBMCCmd.Command())

	// Deploy
	serverDeployCmd := cmdServerDeploy{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(serverDeployCmd.Command())

	// Deploy status
	serverDeployStatusCmd := cmdServerDeployStatus{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(serverDeployStatusCmd.Command())

	// Deploy cancel
	serverDeployCancelCmd := cmdServerDeployCancel{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(serverDeployCancelCmd.Command())

	return cmd
}

// List servers.
type cmdServerList struct {
	ocClient *client.OperationsCenterClient

	flagFilterCluster    string
	flagFilterStatus     string
	flagFilterExpression string

	flagFormat string
}

func (c *cmdServerList) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "list"
	cmd.Short = "List the servers"
	cmd.Long = `Description:
  List the servers

  The list does not contain the hardware data, the OS data, the BMC data and
  the full deployment status of the servers. Use
  "operations-center provisioning server show <name>" to see them.
`

	cmd.Flags().StringVar(&c.flagFilterCluster, "cluster", "", "Show only the servers of this cluster")
	cmd.Flags().StringVar(&c.flagFilterStatus, "status", "", "Show only the servers with this status (unknown|unregistered|deploying|pending|ready|offline)")
	cmd.Flags().StringVar(&c.flagFilterExpression, "filter", "", "Filter expression")

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "table", validate.FormatFlagUsage)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerList) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return validate.FormatFlag(cmd.Flag("format").Value.String())
}

func (c *cmdServerList) run(cmd *cobra.Command, args []string) error {
	var filter api.ServerFilter

	if c.flagFilterCluster != "" {
		filter.Cluster = new(c.flagFilterCluster)
	}

	if c.flagFilterStatus != "" {
		var status api.ServerStatus
		err := status.UnmarshalText([]byte(c.flagFilterStatus))
		if err != nil {
			return fmt.Errorf("Invalid value for status: %v", err)
		}

		filter.Status = &status
	}

	if c.flagFilterExpression != "" {
		filter.Expression = new(c.flagFilterExpression)
	}

	servers, err := c.ocClient.GetWithFilterServers(cmd.Context(), filter)
	if err != nil {
		return err
	}

	// Render the table.
	header := []string{"Cluster", "Name", "Connection URL", "Description", "Public Connection URL", "Certificate Fingerprint", "Type", "Channel", "Status", "Update Status", "Last Updated", "Last Seen", "Recommended Action"}
	data := [][]string{}

	for _, server := range servers {
		data = append(data, []string{
			server.Cluster,
			server.Name,
			server.ConnectionURL,
			server.Description,
			server.PublicConnectionURL,
			server.Fingerprint[:min(len(server.Fingerprint), 12)],
			server.Type.String(),
			server.Channel,
			server.State(),
			server.UpdateState().String(),
			server.LastUpdated.Truncate(time.Second).String(),
			server.LastSeen.Truncate(time.Second).String(),
			string(server.RecommendedAction()),
		})
	}

	sort.ColumnsNaturally(data)

	return render.Table(cmd.OutOrStdout(), c.flagFormat, header, data, servers)
}

// New server.
type cmdServerPreRegister struct {
	ocClient *client.OperationsCenterClient

	description           string
	channel               string
	publicConnectionURL   string
	bmcAPIType            string
	bmcEndpoint           string
	bmcCertificateFile    string
	bmcAutoPinCertificate bool
	bmcUsername           string
	bmcPassword           string
}

func (c *cmdServerPreRegister) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "pre-register <name>"
	cmd.Short = "Pre-register a server"
	cmd.Long = `Description:
  Pre-register a server

  Creates a server with the status unregistered and the access data of its BMC
  (baseboard management controller). Install the server with
  "operations-center provisioning server deploy". Operations Center tests the
  connection to the BMC.
`
	cmd.Example = `  operations-center provisioning server pre-register server1 \
    --bmc-api-type redfish-v1-generic --bmc-endpoint https://192.0.2.20 \
    --bmc-username admin --bmc-password secret`

	cmd.Flags().StringVar(&c.description, "description", "", "Description of the server")
	cmd.Flags().StringVar(&c.channel, "channel", "stable", "Update channel of the server")
	cmd.Flags().StringVar(&c.publicConnectionURL, "public-connection-url", "", "Public connection URL of the server")
	cmd.Flags().StringVar(&c.bmcAPIType, "bmc-api-type", "", "API type of the BMC (redfish-v1-generic)")
	cmd.Flags().StringVar(&c.bmcEndpoint, "bmc-endpoint", "", "URL of the BMC, for example https://192.0.2.20")
	cmd.Flags().StringVar(&c.bmcCertificateFile, "bmc-certificate-file", "", "PEM file with the trusted certificate of the BMC")
	cmd.Flags().BoolVar(&c.bmcAutoPinCertificate, "bmc-auto-pin-certificate", false, "Trust the certificate that the BMC presents on the first connection")
	cmd.Flags().StringVar(&c.bmcUsername, "bmc-username", "", "Username for the BMC")
	cmd.Flags().StringVar(&c.bmcPassword, "bmc-password", "", "Password for the BMC")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerPreRegister) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	if c.bmcAutoPinCertificate && c.bmcCertificateFile != "" {
		return fmt.Errorf("Providing a certificate and using auto pinning are mutual exclusive")
	}

	return nil
}

func (c *cmdServerPreRegister) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	var certificatePEM []byte
	var err error
	if c.bmcCertificateFile != "" {
		certificatePEM, err = os.ReadFile(c.bmcCertificateFile)
		if err != nil {
			return err
		}
	}

	err = c.ocClient.PreRegisterServer(cmd.Context(), api.ServerPost{
		Name: name,
		ServerPut: api.ServerPut{
			Description:         c.description,
			Channel:             c.channel,
			PublicConnectionURL: c.publicConnectionURL,
			BMCConfig: api.BMCConfig{
				APIType:            api.BMCAPIType(c.bmcAPIType),
				Endpoint:           c.bmcEndpoint,
				Certificate:        string(certificatePEM),
				AutoPinCertificate: c.bmcAutoPinCertificate,
				Username:           c.bmcUsername,
				Password:           c.bmcPassword,
			},
		},
	})
	if err != nil {
		return fmt.Errorf("Failed to pre register server %q: %w", name, err)
	}

	return nil
}

// Edit servers.
type cmdServerEdit struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdServerEdit) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "edit <name>"
	cmd.Short = "Edit a server"
	cmd.Long = `Description:
  Edit a server

  Edits the description, the properties, the channel, the public connection
  URL and the BMC settings of a server. A server in a cluster cannot change its
  channel. Change the channel of the cluster instead.

  ` + editor.HelpText + `
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

// helpTemplate returns a sample YAML configuration and guidelines for editing server configurations.
func (c *cmdServerEdit) helpTemplate() string {
	return `### This is a YAML representation of the configuration.
### Any line starting with a '#' is ignored.
###
### A sample configuration looks like:
###
### public_connection_url: ""
### channel: stable
### description: ""
### properties: {}
`
}

func (c *cmdServerEdit) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerEdit) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	// If stdin isn't a terminal, read text from it.
	if !termios.IsTerminal(osenv.GetStdinFd()) {
		return editor.FromReader(
			os.Stdin,
			func(newdata api.ServerPut) error {
				return c.ocClient.UpdateServer(cmd.Context(), name, newdata)
			},
		)
	}

	serverConfig, err := c.ocClient.GetServer(cmd.Context(), name)
	if err != nil {
		return err
	}

	return editor.Edit(
		c.helpTemplate(),
		serverConfig.ServerPut,
		func(newdata api.ServerPut) error {
			return c.ocClient.UpdateServer(cmd.Context(), name, newdata)
		},
		editor.WithErrorFormatter(client.FormatError),
	)
}

// Remove server.
type cmdServerRemove struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdServerRemove) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "remove <name>"
	cmd.Short = "Remove a server"
	cmd.Long = `Description:
  Remove a server

  Removes a server from Operations Center. The server itself is not changed. A
  server in a cluster or in the Operations Center cluster cannot be removed.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerRemove) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerRemove) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.DeleteServer(cmd.Context(), name)
	if err != nil {
		return err
	}

	return nil
}

// Rename server.
type cmdServerRename struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdServerRename) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "rename <name> <new-name>"
	cmd.Short = "Rename a server"
	cmd.Long = `Description:
  Rename a server

  Renames a server in Operations Center. A server in a cluster or in the
  Operations Center cluster cannot be renamed.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerRename) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerRename) run(cmd *cobra.Command, args []string) error {
	name := args[0]
	newName := args[1]

	if name == newName {
		return fmt.Errorf("Rename failed, name and new name are equal")
	}

	err := c.ocClient.RenameServer(cmd.Context(), name, newName)
	if err != nil {
		return err
	}

	return nil
}

// Resync server.
type cmdServerResync struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdServerResync) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "resync <name>"
	cmd.Short = "Resync a server"
	cmd.Long = `Description:
  Resync a server

  Checks the connection to the server and reads its data now.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerResync) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerResync) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.ResyncServer(cmd.Context(), name)
	if err != nil {
		return err
	}

	return nil
}

// Show server.
type cmdServerShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat          string
	flagShowProperties  bool
	flagShowResources   bool
	flagShowOSData      bool
	flagShowVersionData bool
	flagShowBMCData     bool
}

func (c *cmdServerShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show <name>"
	cmd.Short = "Show a server"
	cmd.Long = `Description:
  Show a server
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "", `Format (json|yaml). Without this flag, a text summary is shown`)
	cmd.Flags().BoolVar(&c.flagShowProperties, "properties", false, "Add the properties to the text summary")
	cmd.Flags().BoolVar(&c.flagShowResources, "resources", false, "Add the hardware resources to the text summary")
	cmd.Flags().BoolVar(&c.flagShowOSData, "os-data", false, "Add the OS data to the text summary")
	cmd.Flags().BoolVar(&c.flagShowVersionData, "version-data", false, "Add the version data to the text summary")
	cmd.Flags().BoolVar(&c.flagShowBMCData, "bmc-data", false, "Add the BMC data to the text summary")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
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

func (c *cmdServerShow) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	server, err := c.ocClient.GetServer(cmd.Context(), name)
	if err != nil {
		return err
	}

	switch c.flagFormat {
	case "json":
		enc := json.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent("", "  ")
		err = enc.Encode(server)
		if err != nil {
			return err
		}

	case "yaml":
		enc := yaml.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent(2)
		err = enc.Encode(server)
		if err != nil {
			return err
		}

	default:
		fmt.Printf("Cluster: %s\n", server.Cluster)
		fmt.Printf("Name: %s\n", server.Name)
		fmt.Printf("Connection URL: %s\n", server.ConnectionURL)
		fmt.Printf("Description: %s\n", server.Description)
		fmt.Printf("Public Connection URL: %s\n", server.PublicConnectionURL)
		fmt.Printf("Certificate:\n%s", indent("  ", strings.TrimSpace(server.Certificate)))
		fmt.Printf("Certificate Fingerprint: %s\n", server.Fingerprint)
		fmt.Printf("Type: %s\n", server.Type.String())
		fmt.Printf("Channel: %s\n", server.Channel)
		fmt.Printf("BMC API Type: %s\n", server.BMCConfig.APIType.String())
		fmt.Printf("BMC Endpoint: %s\n", server.BMCConfig.Endpoint)
		fmt.Printf("BMC Username: %s\n", server.BMCConfig.Username)
		fmt.Printf("System UUID: %s\n", server.SystemUUID)
		fmt.Printf("Machine ID: %s\n", server.MachineID)
		fmt.Printf("Status: %s\n", server.State())
		fmt.Printf("Update Status: %s\n", server.UpdateState().String())
		fmt.Printf("Last Updated: %s\n", server.LastUpdated.Truncate(time.Second).String())
		fmt.Printf("Last Seen: %s\n", server.LastSeen.Truncate(time.Second).String())
		fmt.Printf("Recommended Action: %v\n", server.RecommendedAction())

		if c.flagShowProperties {
			propertiesYAML, err := yaml.Marshal(server.Properties)
			if err != nil {
				return err
			}

			fmt.Printf("Properties:\n%s\n", render.Indent(4, string(propertiesYAML)))
		}

		if c.flagShowResources {
			hardwareDataJSON, err := json.MarshalIndent(server.HardwareData, "", "  ")
			if err != nil {
				return err
			}

			fmt.Printf("Resources:\n%s\n", render.Indent(4, string(hardwareDataJSON)))
		}

		if c.flagShowOSData {
			osDataJSON, err := json.MarshalIndent(server.OSData, "", "  ")
			if err != nil {
				return err
			}

			fmt.Printf("OS Data:\n%s\n", render.Indent(4, string(osDataJSON)))
		}

		if c.flagShowVersionData {
			versionDataJSON, err := json.MarshalIndent(server.VersionData, "", "  ")
			if err != nil {
				return err
			}

			fmt.Printf("Version Data:\n%s\n", render.Indent(4, string(versionDataJSON)))
		}

		if c.flagShowBMCData {
			bmcDataJSON, err := json.MarshalIndent(server.BMCData, "", "  ")
			if err != nil {
				return err
			}

			fmt.Printf("BMC Data:\n%s\n", render.Indent(4, string(bmcDataJSON)))
		}
	}

	return nil
}

// Changelog server.
type cmdServerChangelog struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdServerChangelog) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "changelog <name>"
	cmd.Short = "Show the changelog of a server"
	cmd.Long = `Description:
  Show the changelog of a server

  Shows the changes from the installed version to the newest update in the
  channel of the server.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerChangelog) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdServerChangelog) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	changelog, err := c.ocClient.GetServerChangelog(cmd.Context(), name)
	if err != nil {
		return err
	}

	changelogYAML, err := yaml.Marshal(changelog)
	if err != nil {
		return err
	}

	fmt.Printf("Changelog:\n%s\n", render.Indent(4, string(changelogYAML)))

	return nil
}

// OS server.
type cmdServerOS struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdServerOS) Command() *cobra.Command {
	args := &cli.Args{
		SupportsTarget:    false,
		SupportsRemote:    true,
		DefaultListFormat: "table",
		DoHTTP: func(remote string, req *http.Request) (*http.Response, error) {
			var err error

			if remote == "" {
				return nil, fmt.Errorf("Remote is not optional, provide the server name with a subsequent colon, e.g. server1:")
			}

			req.URL, err = url.Parse(c.ocClient.GetBaseAddr() + path.Join("/1.0/provisioning/servers/", remote, req.URL.String()))
			if err != nil {
				return nil, err
			}

			return c.ocClient.DoHTTP(req)
		},
	}

	cmd := cli.NewCommand(args)
	cmd.Short = "Use the Hypervisor OS API of a server"
	cmd.Long = `Description:
  Use the Hypervisor OS API of a server

  Gives access to the full Hypervisor OS API of a server. Add the server name
  with a colon to each command, for example "server1:".
`
	cmd.Example = `  operations-center provisioning server os system logging show server1:`

	return cmd
}

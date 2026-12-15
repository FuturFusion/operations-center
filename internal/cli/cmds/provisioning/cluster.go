package provisioning

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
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

type CmdCluster struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdCluster) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "cluster"
	cmd.Short = "Manage Incus clusters"
	cmd.Long = `Description:
  Manage Incus clusters

  Manages the Incus clusters that Operations Center creates from its servers.
  To manage the Operations Center cluster, use "operations-center cluster".
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// Add
	clusterAddCmd := cmdClusterAdd{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterAddCmd.Command())

	// List
	clusterListCmd := cmdClusterList{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterListCmd.Command())

	// Remove
	clusterRemoveCmd := cmdClusterRemove{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterRemoveCmd.Command())

	// Factory Reset
	clusterFactoryResetCmd := cmdClusterFactoryReset{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterFactoryResetCmd.Command())

	// Edit
	clusterEditCmd := cmdClusterEdit{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterEditCmd.Command())

	// Rename
	clusterRenameCmd := cmdClusterRename{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterRenameCmd.Command())

	// Show
	clusterShowCmd := cmdClusterShow{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterShowCmd.Command())

	// Add servers to cluster
	clusterAddServersCmd := cmdClusterAddServers{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterAddServersCmd.Command())

	// Remove server from cluster
	clusterRemoveServerCmd := cmdClusterRemoveServer{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterRemoveServerCmd.Command())

	// Resync
	clusterResyncCmd := cmdClusterResync{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterResyncCmd.Command())

	// Update certificate
	clusterUpdateCertificateCmd := cmdClusterUpdateCertificate{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterUpdateCertificateCmd.Command())

	// Bulk update
	clusterWideUpdateCmd := cmdClusterBulkUpdate{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterWideUpdateCmd.Command())

	// Cluster wide update
	clusterUpdateCmd := cmdClusterUpdate{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterUpdateCmd.Command())

	// Cluster wide reboot
	clusterRebootCmd := cmdClusterReboot{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterRebootCmd.Command())

	// Cancel cluster wide operation
	clusterCancelOperationCmd := cmdClusterCancelOperation{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterCancelOperationCmd.Command())

	// artifact sub-command
	clusterArtifactCmd := cmdClusterArtifact{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(clusterArtifactCmd.Command())

	return cmd
}

// Add cluster.
type cmdClusterAdd struct {
	ocClient *client.OperationsCenterClient

	flagServerNames                  []string
	flagServerType                   string
	flagServicesConfigFile           string
	flagApplicationConfigFile        string
	flagClusterTemplate              string
	flagClusterTemplateVariablesFile string
	flagChannel                      string
	flagDescription                  string
	flagPropertiesFile               string
}

func (c *cmdClusterAdd) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "add <name> <connection-url>"
	cmd.Short = "Create a cluster"
	cmd.Long = `Description:
  Create a cluster

  Creates an Incus cluster from servers with the status ready.
  <connection-url> is the URL that users use to reach the cluster, for example
  the address of a load balancer.

  Give the configuration either as files with --services-config and
  --application-seed-config, or as a cluster template with --cluster-template
  and --cluster-template-variables.
`
	cmd.Example = `  operations-center provisioning cluster add cluster1 https://192.0.2.50:8443 \
    -s server1 -s server2 -s server3 \
    --services-config services.yaml --application-seed-config application.yaml

  operations-center provisioning cluster add cluster1 https://192.0.2.50:8443 \
    -s server1,server2,server3 \
    --cluster-template my-template --cluster-template-variables variables.yaml`

	const flagServerNames = "server-names"
	cmd.Flags().StringSliceVarP(&c.flagServerNames, flagServerNames, "s", nil, "Servers of the cluster. Can be repeated")
	_ = cmd.MarkFlagRequired(flagServerNames)

	cmd.Flags().StringVarP(&c.flagServerType, "server-type", "t", "incus", "Type of the servers (incus|migration-manager|operations-center)")
	cmd.Flags().StringVarP(&c.flagServicesConfigFile, "services-config", "c", "", "YAML file with the service configuration, applied to the servers before the cluster is created")
	cmd.Flags().StringVarP(&c.flagApplicationConfigFile, "application-seed-config", "a", "", "YAML file with the application configuration, applied to the cluster after it is created")
	cmd.Flags().StringVar(&c.flagClusterTemplate, "cluster-template", "", "Cluster template to use. Cannot be combined with --services-config and --application-seed-config")
	cmd.Flags().StringVar(&c.flagClusterTemplateVariablesFile, "cluster-template-variables", "", "YAML file with the values of the template variables. Required with --cluster-template")
	cmd.Flags().StringVar(&c.flagChannel, "channel", "", "Update channel of the cluster")
	cmd.Flags().StringVar(&c.flagDescription, "description", "", "Description of the cluster")
	cmd.Flags().StringVar(&c.flagPropertiesFile, "properties", "", "YAML file with the properties of the cluster")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterAdd) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	if c.flagClusterTemplate != "" {
		if c.flagServicesConfigFile != "" || c.flagApplicationConfigFile != "" {
			return fmt.Errorf(`--cluster-template is mutual exclusive with --services-config and --application-seed-config`)
		}

		if c.flagClusterTemplateVariablesFile == "" {
			return fmt.Errorf(`--cluster-template-variables is required with --cluster-template`)
		}
	}

	// TODO: maybe we could support in-flight templates, where the user provides
	// templated service config and application config files, a variables.yaml
	// and a variables definition. This would allow the user to use cluster
	// templates without storing them in Operations Center.
	if (c.flagServicesConfigFile != "" || c.flagApplicationConfigFile != "") && c.flagClusterTemplateVariablesFile != "" {
		return fmt.Errorf(`--cluster-template-variables is incompatible with required with --services-config and --application-seed-config`)
	}

	return nil
}

func (c *cmdClusterAdd) run(cmd *cobra.Command, args []string) error {
	name := args[0]
	connectionURL := args[1]

	var serverType api.ServerType
	err := serverType.UnmarshalText([]byte(c.flagServerType))
	if err != nil {
		return err
	}

	servicesConfig := map[string]any{}

	if c.flagServicesConfigFile != "" {
		body, err := os.ReadFile(c.flagServicesConfigFile)
		if err != nil {
			return err
		}

		err = yaml.Unmarshal(body, &servicesConfig)
		if err != nil {
			return err
		}
	}

	applicationConfig := map[string]any{}

	if c.flagApplicationConfigFile != "" {
		body, err := os.ReadFile(c.flagApplicationConfigFile)
		if err != nil {
			return err
		}

		err = yaml.Unmarshal(body, &applicationConfig)
		if err != nil {
			return err
		}
	}

	clusterTemplateVariables := api.ConfigMap{}

	if c.flagClusterTemplateVariablesFile != "" {
		body, err := os.ReadFile(c.flagClusterTemplateVariablesFile)
		if err != nil {
			return err
		}

		err = yaml.Unmarshal(body, &clusterTemplateVariables)
		if err != nil {
			return err
		}
	}

	clusterProperties := api.ConfigMap{}

	if c.flagPropertiesFile != "" {
		body, err := os.ReadFile(c.flagPropertiesFile)
		if err != nil {
			return err
		}

		err = yaml.Unmarshal(body, &clusterProperties)
		if err != nil {
			return err
		}
	}

	err = c.ocClient.CreateCluster(cmd.Context(), api.ClusterPost{
		Cluster: api.Cluster{
			Name: name,
			ClusterPut: api.ClusterPut{
				ConnectionURL: connectionURL,
				Channel:       c.flagChannel,
				Description:   c.flagDescription,
				Properties:    clusterProperties,
			},
		},
		ServerNames:                   c.flagServerNames,
		ServerType:                    serverType,
		ServicesConfig:                servicesConfig,
		ApplicationSeedConfig:         applicationConfig,
		ClusterTemplate:               c.flagClusterTemplate,
		ClusterTemplateVariableValues: clusterTemplateVariables,
	})
	if err != nil {
		return err
	}

	return nil
}

// List clusters.
type cmdClusterList struct {
	ocClient *client.OperationsCenterClient

	flagFilterExpression string

	flagFormat string
}

func (c *cmdClusterList) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "list"
	cmd.Short = "List the clusters"
	cmd.Long = `Description:
  List the clusters
`

	cmd.Flags().StringVar(&c.flagFilterExpression, "filter", "", "Filter expression")
	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "table", validate.FormatFlagUsage)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterList) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return validate.FormatFlag(cmd.Flag("format").Value.String())
}

func (c *cmdClusterList) run(cmd *cobra.Command, args []string) error {
	var filter api.ClusterFilter

	if c.flagFilterExpression != "" {
		filter.Expression = new(c.flagFilterExpression)
	}

	clusters, err := c.ocClient.GetWithFilterClusters(cmd.Context(), filter)
	if err != nil {
		return err
	}

	// Render the table.
	header := []string{"Name", "Connection URL", "Description", "Certificate Fingerprint", "Channel", "Status", "Update Status", "Last Updated"}
	data := [][]string{}

	for _, cluster := range clusters {
		updateStatusDescription := ""
		if cluster.UpdateStatus.InProgressStatus.StatusDescription != nil {
			updateStatusDescription = fmt.Sprintf(" (%s)", *cluster.UpdateStatus.InProgressStatus.StatusDescription)
		}

		data = append(data, []string{
			cluster.Name,
			cluster.ConnectionURL,
			cluster.Description,
			cluster.Fingerprint[:min(len(cluster.Fingerprint), 12)],
			cluster.Channel,
			cluster.Status.String(),
			fmt.Sprintf("%d / %d / %d%s", len(cluster.UpdateStatus.NeedsUpdate), len(cluster.UpdateStatus.NeedsReboot), len(cluster.UpdateStatus.InMaintenance), updateStatusDescription),
			cluster.LastUpdated.Truncate(time.Second).String(),
		})
	}

	sort.ColumnsNaturally(data)

	return render.Table(cmd.OutOrStdout(), c.flagFormat, header, data, clusters)
}

// Remove cluster.
type cmdClusterRemove struct {
	ocClient *client.OperationsCenterClient

	flagForce bool
}

func (c *cmdClusterRemove) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "remove <name>"
	cmd.Short = "Remove a cluster"
	cmd.Long = `Description:
  Remove a cluster

  Removes a cluster from Operations Center. The cluster itself is not changed.

  Without --force, the cluster must have the status pending or unknown and no
  servers. With --force, the cluster, its servers and their inventory are
  removed from Operations Center.
`

	cmd.Flags().BoolVarP(&c.flagForce, "force", "f", false, "Skip the status and server checks. Also remove the servers and the inventory of the cluster")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterRemove) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdClusterRemove) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	if c.flagForce {
		cmd.Println(`WARNING: removal of a cluster with delete mode "force" does not do any change to the actual cluster, but the cluster and the server records including all associated inventory information are removed from Operations Center.`)
	}

	err := c.ocClient.DeleteCluster(cmd.Context(), name, c.flagForce)
	if err != nil {
		return err
	}

	return nil
}

// FactoryReset cluster.
type cmdClusterFactoryReset struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdClusterFactoryReset) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "factory-reset <name> [<token-uuid> [<token-seed-name>]]"
	cmd.Short = "Factory reset a cluster"
	cmd.Long = `Description:
  Factory reset a cluster

  Performs a factory reset on every server of the cluster. This deletes all
  data on the servers. The cluster, its servers and their inventory are
  removed from Operations Center.

  <token-uuid> is the UUID of a provisioning token. <token-seed-name> is the
  name of a token seed of this token. The servers use them to register again.
  Without them, Operations Center creates a token and uses the default seed
  values.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterFactoryReset) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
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

func (c *cmdClusterFactoryReset) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	tokenArgs := make([]string, 0, 2)
	if len(args) > 1 {
		tokenArgs = args[1:]
	}

	err := c.ocClient.FactoryResetCluster(cmd.Context(), name, tokenArgs...)
	if err != nil {
		return err
	}

	return nil
}

// Update cluster.
type cmdClusterEdit struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdClusterEdit) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "edit <name>"
	cmd.Short = "Edit a cluster"
	cmd.Long = `Description:
  Edit a cluster

  Edits the connection URL, the channel, the description, the properties and
  the configuration of a cluster.

  ` + editor.HelpText + `
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

// helpTemplate returns a sample YAML configuration and guidelines for editing cluster configurations.
func (c *cmdClusterEdit) helpTemplate() string {
	return `### This is a YAML representation of the configuration.
### Any line starting with a '# will be ignored.
###
### A sample configuration looks like:
###
### connection_url: ""
### channel: stable
### description: ""
### properties: {}
`
}

func (c *cmdClusterEdit) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdClusterEdit) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	// If stdin isn't a terminal, read text from it.
	if !termios.IsTerminal(osenv.GetStdinFd()) {
		return editor.FromReader(
			os.Stdin,
			func(newdata api.ClusterPut) error {
				return c.ocClient.UpdateCluster(cmd.Context(), name, newdata)
			},
		)
	}

	clusterConfig, err := c.ocClient.GetCluster(cmd.Context(), name)
	if err != nil {
		return err
	}

	return editor.Edit(
		c.helpTemplate(),
		clusterConfig.ClusterPut,
		func(newdata api.ClusterPut) error {
			return c.ocClient.UpdateCluster(cmd.Context(), name, newdata)
		},
		editor.WithErrorFormatter(client.FormatError),
	)
}

// Rename cluster.
type cmdClusterRename struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdClusterRename) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "rename <name> <new-name>"
	cmd.Short = "Rename a cluster"
	cmd.Long = `Description:
  Rename a cluster

  Renames a cluster in Operations Center. The Incus cluster is not changed.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterRename) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	return nil
}

func (c *cmdClusterRename) run(cmd *cobra.Command, args []string) error {
	name := args[0]
	newName := args[1]

	if name == newName {
		return fmt.Errorf("Rename failed, name and new name are equal")
	}

	err := c.ocClient.RenameCluster(cmd.Context(), name, newName)
	if err != nil {
		return err
	}

	return nil
}

// Show cluster.
type cmdClusterShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat         string
	flagShowProperties bool
}

func (c *cmdClusterShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show <name>"
	cmd.Short = "Show a cluster"
	cmd.Long = `Description:
  Show a cluster
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "", `Format (json|yaml). Without this flag, a text summary is shown`)
	cmd.Flags().BoolVar(&c.flagShowProperties, "properties", false, "Add the properties to the text summary")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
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

func (c *cmdClusterShow) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	cluster, err := c.ocClient.GetCluster(cmd.Context(), name)
	if err != nil {
		return err
	}

	switch c.flagFormat {
	case "json":
		enc := json.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent("", "  ")
		err = enc.Encode(cluster)
		if err != nil {
			return err
		}

	case "yaml":
		enc := yaml.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent(2)
		err = enc.Encode(cluster)
		if err != nil {
			return err
		}

	default:
		needUpdate := strings.Join(cluster.UpdateStatus.NeedsUpdate, ", ")
		if needUpdate == "" {
			needUpdate = "-"
		}

		needReboot := strings.Join(cluster.UpdateStatus.NeedsReboot, ", ")
		if needReboot == "" {
			needReboot = "-"
		}

		inMaintenance := strings.Join(cluster.UpdateStatus.InMaintenance, ", ")
		if inMaintenance == "" {
			inMaintenance = "-"
		}

		fmt.Printf("Name: %s\n", cluster.Name)
		fmt.Printf("Connection URL: %s\n", cluster.ConnectionURL)
		fmt.Printf("Description: %s\n", cluster.Description)
		fmt.Printf("Certificate:\n%s", indent("  ", strings.TrimSpace(cluster.Certificate)))
		fmt.Printf("Certificate Fingerprint: %s\n", cluster.Fingerprint)
		fmt.Printf("Channel: %s\n", cluster.Channel)
		fmt.Printf("Status: %s\n", cluster.Status.String())
		fmt.Printf("Update Status:\n")
		fmt.Printf("  Need Update: %s\n", needUpdate)
		fmt.Printf("  Need Reboot: %s\n", needReboot)
		fmt.Printf("  In Maintenance: %s\n", inMaintenance)
		fmt.Printf("Last Updated: %s\n", cluster.LastUpdated.Truncate(time.Second).String())

		if c.flagShowProperties {
			propertiesYAML, err := yaml.Marshal(cluster.Properties)
			if err != nil {
				return err
			}

			fmt.Printf("Properties:\n%s\n", render.Indent(4, string(propertiesYAML)))
		}
	}

	return nil
}

// Cluster add servers.
type cmdClusterAddServers struct {
	ocClient *client.OperationsCenterClient

	flagServerNames            []string
	flagSkipPostJoinOperations bool
	flagCopyServicesConfig     bool
}

func (c *cmdClusterAddServers) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "add-servers <name>"
	cmd.Short = "Add servers to an existing cluster"
	cmd.Long = `Description:
  Add servers to an existing cluster

  The servers must have the status ready. By default, the service
  configuration of an existing member is copied to the added servers. After
  the join, Operations Center creates the local storage volumes for backups,
  images and logs on the added servers.
`
	cmd.Example = `  operations-center provisioning cluster add-servers cluster1 -s server4 -s server5`

	const flagServerNames = "server-names"
	cmd.Flags().StringSliceVarP(&c.flagServerNames, flagServerNames, "s", nil, "Servers to add. Can be repeated")
	_ = cmd.MarkFlagRequired(flagServerNames)

	cmd.Flags().BoolVar(&c.flagSkipPostJoinOperations, "skip-post-join", false, "Do not create the local storage volumes on the added servers")
	cmd.Flags().BoolVar(&c.flagCopyServicesConfig, "copy-services-config", true, "Copy the service configuration of an existing member to the added servers")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterAddServers) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdClusterAddServers) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.AddServersToCluster(cmd.Context(), name, c.flagServerNames, c.flagSkipPostJoinOperations, c.flagCopyServicesConfig)
	if err != nil {
		return err
	}

	return nil
}

// Cluster remove server.
type cmdClusterRemoveServer struct {
	ocClient *client.OperationsCenterClient

	flagServerNames []string
	flagForce       bool
}

func (c *cmdClusterRemoveServer) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "remove-servers <name>"
	cmd.Short = "Remove servers from a cluster"
	cmd.Long = `Description:
  Remove servers from a cluster

  The servers must be evacuated and reachable. They must not have local
  instances or custom storage volumes. Operations Center removes the
  storage volumes it created on each server, performs a factory reset and
  removes the server from the cluster.

  Use --force for a server that is lost. Its local instances and custom
  storage volumes are lost. The server is not factory reset and stays in
  Operations Center.
`

	const flagServerNames = "server-names"
	cmd.Flags().StringSliceVarP(&c.flagServerNames, flagServerNames, "s", nil, "Servers to remove. Can be repeated")
	_ = cmd.MarkFlagRequired(flagServerNames)
	cmd.Flags().BoolVarP(&c.flagForce, "force", "f", false, "Skip the checks that the servers are reachable, evacuated and have no local instances or custom storage volumes. Do not factory reset them")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterRemoveServer) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdClusterRemoveServer) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	if c.flagForce {
		cmd.Println(`WARNING: forceful removal of a cluster member does not evacuate and does not factory reset the server, the local instances and custom storage volumes of the removed server are lost. The server record is kept in operations center and can be removed with "provisioning server remove <name>".`)
	}

	err := c.ocClient.RemoveServerFromCluster(cmd.Context(), name, c.flagServerNames, c.flagForce)
	if err != nil {
		return err
	}

	return nil
}

// Resync cluster.
type cmdClusterResync struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdClusterResync) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "resync <name>"
	cmd.Short = "Resync the inventory of a cluster"
	cmd.Long = `Description:
  Resync the inventory of a cluster

  Reads all inventory resources of the cluster again.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterResync) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdClusterResync) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.ResyncCluster(cmd.Context(), name)
	if err != nil {
		return err
	}

	return nil
}

// Update cluster certificate.
type cmdClusterUpdateCertificate struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdClusterUpdateCertificate) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "update-certificate <name> <cert.crt> <cert.key>"
	cmd.Short = "Replace the certificate of a cluster"
	cmd.Long = `Description:
  Replace the certificate of a cluster

  Sets a new TLS certificate and key on the Incus cluster. <cert.crt> and
  <cert.key> are PEM files. Operations Center trusts this certificate for the
  connections to the cluster.
`
	cmd.Example = `  operations-center provisioning cluster update-certificate cluster1 cluster1.crt cluster1.key`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterUpdateCertificate) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 3, 3)
	if exit {
		return err
	}

	return nil
}

func (c *cmdClusterUpdateCertificate) run(cmd *cobra.Command, args []string) error {
	name := args[0]
	certificateFilename := args[1]
	certificateKeyFilename := args[2]

	certificatePEM, err := os.ReadFile(certificateFilename)
	if err != nil {
		return fmt.Errorf("Failed to read certificate file %q: %w", certificateFilename, err)
	}

	certificateKeyPEM, err := os.ReadFile(certificateKeyFilename)
	if err != nil {
		return fmt.Errorf("Failed to read key file %q: %w", certificateKeyFilename, err)
	}

	_, err = tls.LoadX509KeyPair(certificateFilename, certificateKeyFilename)
	if err != nil {
		return fmt.Errorf("Failed to load X509 key pair: %w", err)
	}

	err = c.ocClient.UpdateClusterCertificate(cmd.Context(), name, api.ClusterCertificatePut{
		ClusterCertificate:    string(certificatePEM),
		ClusterCertificateKey: string(certificateKeyPEM),
	})
	if err != nil {
		return err
	}

	return nil
}

// Bulk update cluster.
type cmdClusterBulkUpdate struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdClusterBulkUpdate) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "bulk-update <name> [<bulk-request.json>]"
	cmd.Short = "Change all servers of a cluster at once"
	cmd.Long = `Description:
  Change all servers of a cluster at once

  The request is a JSON object with an action and its arguments. Without a
  file, the request is read from the standard input.

  The actions are add_network_interface_vlan_tags,
  remove_network_interface_vlan_tags, update_system_logging,
  update_system_kernel, add_application, add_iscsi_storage_target,
  remove_iscsi_storage_target, add_multipath_storage_target,
  remove_multipath_storage_target, add_nvme_storage_target and
  remove_nvme_storage_target.
`
	cmd.Example = `  echo '{"action": "add_application", "arguments": {"name": "debug"}}' | \
    operations-center provisioning cluster bulk-update cluster1`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterBulkUpdate) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 2)
	if exit {
		return err
	}

	return nil
}

func (c *cmdClusterBulkUpdate) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	var err error
	bulkUpdateRequestReader := os.Stdin

	if len(args) > 1 {
		bulkUpdateRequestFile := args[1]

		bulkUpdateRequestReader, err = os.Open(bulkUpdateRequestFile)
		if err != nil {
			return fmt.Errorf("Failed to read file %q: %w", bulkUpdateRequestFile, err)
		}

		defer func() {
			_ = bulkUpdateRequestReader.Close()
		}()
	}

	var bulkUpdateRequest api.ClusterBulkUpdatePost
	err = json.NewDecoder(bulkUpdateRequestReader).Decode(&bulkUpdateRequest)
	if err != nil {
		return fmt.Errorf("Failed to decode bulk update request: %w", err)
	}

	err = c.ocClient.BulkUpdateCluster(cmd.Context(), name, bulkUpdateRequest)
	if err != nil {
		return err
	}

	return nil
}

// Cluster wide update.
type cmdClusterUpdate struct {
	ocClient *client.OperationsCenterClient

	flagReboot       bool
	flagUpdateOS     bool
	flagApplications []string
}

func (c *cmdClusterUpdate) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "update <name>"
	cmd.Short = "Update all servers of a cluster"
	cmd.Long = `Description:
  Update all servers of a cluster

  Without "--os" and "--application", the OS and all the installed applications
  are updated. "--application" can be combined neither with "--os" nor with
  "--reboot". Servers, which do not have the application installed, are skipped.

  A cluster can only run a single cluster wide operation at a time, either an
  update or a reboot. Cancel it with:

    operations-center provisioning cluster cancel-operation <name>
`

	cmd.Flags().BoolVar(&c.flagReboot, "reboot", false, "Reboot the servers one after the other after the update")
	cmd.Flags().BoolVar(&c.flagUpdateOS, "os", false, "Update only the OS, not the applications")
	cmd.Flags().StringSliceVar(&c.flagApplications, "application", nil, "Update only this application. Can be repeated")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterUpdate) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	if cmd.Flags().Changed("application") && len(c.flagApplications) == 0 {
		return fmt.Errorf(`"--application" requires the name of an application`)
	}

	if c.flagUpdateOS && len(c.flagApplications) > 0 {
		return fmt.Errorf(`"--os" and "--application" can not be combined`)
	}

	if c.flagReboot && len(c.flagApplications) > 0 {
		return fmt.Errorf(`"--reboot" and "--application" can not be combined`)
	}

	return nil
}

func (c *cmdClusterUpdate) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.LaunchClusterWideUpdate(cmd.Context(), name, api.ClusterUpdatePost{
		Reboot:       c.flagReboot,
		Applications: c.flagApplications,
		OSOnly:       c.flagUpdateOS,
	})
	if err != nil {
		return err
	}

	return nil
}

// Cluster wide reboot.
type cmdClusterReboot struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdClusterReboot) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "reboot <name>"
	cmd.Short = "Reboot all servers of a cluster"
	cmd.Long = `Description:
  Reboot all servers of a cluster

  Every server of the cluster is evacuated, rebooted and restored again, one
  server at a time.

  A cluster can only run a single cluster wide operation at a time, either an
  update or a reboot. Cancel it with:

    operations-center provisioning cluster cancel-operation <name>
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterReboot) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdClusterReboot) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.LaunchClusterWideReboot(cmd.Context(), name)
	if err != nil {
		return err
	}

	return nil
}

// Cancel cluster wide operation.
type cmdClusterCancelOperation struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdClusterCancelOperation) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "cancel-operation <name>"
	cmd.Short = "Cancel the running update or reboot of a cluster"
	cmd.Long = `Description:
  Cancel the running update or reboot of a cluster

  Also cancel an operation that failed with the state error, before you start
  a new one.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterCancelOperation) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdClusterCancelOperation) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.CancelClusterWideOperation(cmd.Context(), name)
	if err != nil {
		return err
	}

	return nil
}

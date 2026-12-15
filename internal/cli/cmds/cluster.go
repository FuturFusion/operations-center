package cmds

import (
	"net/http"

	"github.com/spf13/cobra"

	"github.com/FuturFusion/operations-center/internal/cli/cmds/cluster"
	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/shared/api"
)

type CmdCluster struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdCluster) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "cluster"
	cmd.Short = "Manage the Operations Center cluster"
	cmd.Long = `Description:
  Manage the Operations Center cluster

  Operations Center can run as a cluster of several members for high
  availability. This is not an Incus cluster. To manage Incus clusters, use
  "operations-center provisioning cluster".
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	cmd.AddCommand((&cluster.CmdMembers{OCClient: c.OCClient}).Command())
	cmd.AddCommand((&cluster.CmdTokens{OCClient: c.OCClient}).Command())

	cmd.AddCommand((&cmdClusterEnable{ocClient: c.OCClient}).Command())
	cmd.AddCommand((&cmdClusterJoin{ocClient: c.OCClient}).Command())

	return cmd
}

// Enable clustering.
type cmdClusterEnable struct {
	ocClient *client.OperationsCenterClient

	flagName    string
	flagAddress string
}

func (c *cmdClusterEnable) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "enable"
	cmd.Short = "Enable clustering"
	cmd.Long = `Description:
  Enable clustering

  Makes this Operations Center the first member of a new Operations Center
  cluster. Other Operations Center instances join with
  "operations-center cluster join". The server address cannot be changed later.
`
	cmd.Example = `  operations-center cluster enable --server-name m1 --server-address 192.0.2.11:8443`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	cmd.Flags().StringVarP(&c.flagName, "server-name", "n", "", "Name of this member in the cluster")
	cmd.Flags().StringVarP(&c.flagAddress, "server-address", "a", "", "Address for the communication between the members, in the form <ip>:<port>. Without it, the cluster_address network setting is used")

	return cmd
}

func (c *cmdClusterEnable) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return nil
}

func (c *cmdClusterEnable) run(cmd *cobra.Command, args []string) error {
	_, err := c.ocClient.DoRequest(cmd.Context(), http.MethodPost, "/membership/:enable", nil, api.ClusterBootstrapPost{ServerName: c.flagName, ClusterAddress: c.flagAddress})

	return err
}

// Join a cluster.
type cmdClusterJoin struct {
	ocClient *client.OperationsCenterClient

	flagName    string
	flagAddress string
	flagForce   bool
}

func (c *cmdClusterJoin) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "join <token>"
	cmd.Short = "Join an existing cluster"
	cmd.Long = `Description:
  Join an existing cluster

  Makes this Operations Center a member of an existing Operations Center
  cluster. Get the token with "operations-center cluster tokens issue <name>"
  on a member of the cluster. Use the same name for --server-name.

  The data of the cluster replaces the data of this Operations Center. If this
  Operations Center manages servers or clusters, the command fails. Use --force
  to join anyway.
`
	cmd.Example = `  operations-center cluster join <token> --server-name m2 --server-address 192.0.2.12:8443`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	cmd.Flags().StringVarP(&c.flagName, "server-name", "n", "", "Name of this member in the cluster")
	cmd.Flags().StringVarP(&c.flagAddress, "server-address", "a", "", "Address for the communication between the members, in the form <ip>:<port>. Without it, the cluster_address network setting is used")
	cmd.Flags().BoolVar(&c.flagForce, "force", false, "Join even if this Operations Center manages servers or clusters. Their data is deleted")

	return cmd
}

func (c *cmdClusterJoin) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdClusterJoin) run(cmd *cobra.Command, args []string) error {
	_, err := c.ocClient.DoRequest(cmd.Context(), http.MethodPost, "/membership/:join", nil, api.ClusterJoinPost{ServerName: c.flagName, ClusterAddress: c.flagAddress, Token: args[0], Force: c.flagForce})

	return err
}

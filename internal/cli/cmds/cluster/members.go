package cluster

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/util/render"
	"github.com/FuturFusion/operations-center/internal/util/sort"
	"github.com/FuturFusion/operations-center/shared/api"
)

type CmdMembers struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdMembers) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "members"
	cmd.Short = "Manage the members of the Operations Center cluster"

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// Add
	clusterListCmd := cmdMembersList{ocClient: c.OCClient}
	cmd.AddCommand(clusterListCmd.Command())

	// Remove
	clusterRemoveCmd := cmdMembersRemove{ocClient: c.OCClient}
	cmd.AddCommand(clusterRemoveCmd.Command())

	// Move files
	clusterMoveFilesCmd := cmdMembersMoveFiles{ocClient: c.OCClient}
	cmd.AddCommand(clusterMoveFilesCmd.Command())

	return cmd
}

// List clusters.
type cmdMembersList struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdMembersList) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "list"
	cmd.Short = "List the members"

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "table", validate.FormatFlagUsage)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdMembersList) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return validate.FormatFlag(cmd.Flag("format").Value.String())
}

func (c *cmdMembersList) run(cmd *cobra.Command, args []string) error {
	resp, err := c.ocClient.DoRequest(cmd.Context(), http.MethodGet, "/membership/members", nil, nil)
	if err != nil {
		return err
	}

	var members []api.ClusterMember
	err = json.Unmarshal(resp.Metadata, &members)
	if err != nil {
		return err
	}

	// Render the table.
	header := []string{"Name", "Address", "Role", "Last Heartbeat", "Status", "File Sets"}
	data := [][]string{}

	for _, m := range members {
		status := "Online"
		if m.Offline {
			status = "Offline"
		}

		role := m.Roles[0]
		if m.Leader {
			role += " (leader)"
		}

		data = append(data, []string{
			m.Name,
			m.Address,
			role,
			time.Since(m.LastHeartbeat).Truncate(time.Second).String() + " ago",
			status,
			strconv.Itoa(m.FileSets),
		})
	}

	sort.ColumnsNaturally(data)

	return render.Table(cmd.OutOrStdout(), c.flagFormat, header, data, members)
}

// Remove cluster members.
type cmdMembersRemove struct {
	ocClient *client.OperationsCenterClient

	flagForce bool
}

func (c *cmdMembersRemove) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "remove <name>"
	cmd.Aliases = []string{"rm", "delete"}
	cmd.Short = "Remove a member"
	cmd.Long = `Description:
  Remove a member

  Removes a member from the Operations Center cluster and resets it to an empty
  standalone Operations Center. A member that stores the files of updates,
  images or cluster artifacts is not removed. Move its files first with
  "operations-center cluster members move-files".

  Use --force to remove a member whose files cannot be moved, for example
  because it is offline. Its files are lost.
`

	cmd.Flags().BoolVar(&c.flagForce, "force", false, "Skip the checks for stored files and do not reset the member. Its files are lost")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdMembersRemove) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdMembersRemove) run(cmd *cobra.Command, args []string) error {
	query := url.Values{}
	if c.flagForce {
		query.Add("force", "1")
	}

	_, err := c.ocClient.DoRequest(cmd.Context(), http.MethodDelete, "/membership/members/"+url.PathEscape(args[0]), query, nil)

	return err
}

// Move the files of cluster members.
type cmdMembersMoveFiles struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdMembersMoveFiles) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "move-files <name> <target>"
	cmd.Short = "Move the files of a member to another member"
	cmd.Long = `Description:
  Move the files of a member to another member

  One member stores the files of each update, image and cluster artifact. Move
  the files of a member before you remove it from the cluster. Both members
  must be online.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdMembersMoveFiles) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	return nil
}

func (c *cmdMembersMoveFiles) run(cmd *cobra.Command, args []string) error {
	_, err := c.ocClient.DoRequest(cmd.Context(), http.MethodPost, "/membership/members/"+url.PathEscape(args[0])+"/:move-files", nil, api.ClusterMemberMoveFilesPost{Target: args[1]})

	return err
}

package cluster

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/util/render"
	"github.com/FuturFusion/operations-center/internal/util/sort"
	"github.com/FuturFusion/operations-center/shared/api"
)

type CmdTokens struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdTokens) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "tokens"
	cmd.Short = "Manage the join tokens of the Operations Center cluster"
	cmd.Long = `Description:
  Manage the join tokens of the Operations Center cluster

  A join token allows a new member to join the Operations Center cluster.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// List
	cmd.AddCommand((&cmdTokensList{ocClient: c.OCClient}).Command())
	// Issue
	cmd.AddCommand((&cmdTokensIssue{ocClient: c.OCClient}).Command())
	// Delete
	cmd.AddCommand((&cmdTokensDelete{ocClient: c.OCClient}).Command())

	return cmd
}

// List tokens.
type cmdTokensList struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdTokensList) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "list"
	cmd.Short = "List the join tokens"

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "table", validate.FormatFlagUsage)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdTokensList) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return validate.FormatFlag(cmd.Flag("format").Value.String())
}

func (c *cmdTokensList) run(cmd *cobra.Command, args []string) error {
	resp, err := c.ocClient.DoRequest(cmd.Context(), http.MethodGet, "/membership/tokens", nil, nil)
	if err != nil {
		return err
	}

	var tokens []api.ClusterJoinToken
	err = json.Unmarshal(resp.Metadata, &tokens)
	if err != nil {
		return err
	}

	// Render the table.
	header := []string{"Member Name", "Token"}
	data := [][]string{}

	for _, m := range tokens {
		token, err := m.String()
		if err != nil {
			return err
		}

		data = append(data, []string{
			m.ServerName,
			token,
		})
	}

	sort.ColumnsNaturally(data)

	return render.Table(cmd.OutOrStdout(), c.flagFormat, header, data, tokens)
}

// Issue a token.
type cmdTokensIssue struct {
	ocClient *client.OperationsCenterClient

	flagExpiry time.Duration
}

func (c *cmdTokensIssue) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "issue <name>"
	cmd.Aliases = []string{"add"}
	cmd.Short = "Issue a join token"
	cmd.Long = `Description:
  Issue a join token

  Issues a join token for a new member and prints the token. <name> is the
  name of the new member. Use the token with "operations-center cluster join"
  on the new member. The token can be used once.
`
	cmd.Example = `  operations-center cluster tokens issue m2 --expiry 24h`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	cmd.Flags().DurationVarP(&c.flagExpiry, "expiry", "e", 3*time.Hour, "Time until the token expires")

	return cmd
}

func (c *cmdTokensIssue) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdTokensIssue) run(cmd *cobra.Command, args []string) error {
	_, err := c.ocClient.DoRequest(cmd.Context(), http.MethodPost, "/membership/tokens", nil, api.ClusterTokenPost{ServerName: args[0], Expiry: c.flagExpiry.String()})
	if err != nil {
		return err
	}

	resp, err := c.ocClient.DoRequest(cmd.Context(), http.MethodGet, "/membership/tokens/"+args[0], nil, nil)
	if err != nil {
		return err
	}

	var token string
	err = json.Unmarshal(resp.Metadata, &token)
	if err != nil {
		return err
	}

	fmt.Println(token)

	return nil
}

// Delete a token.
type cmdTokensDelete struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdTokensDelete) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "delete <name>"
	cmd.Aliases = []string{"remove", "rm", "del"}
	cmd.Short = "Delete a join token"
	cmd.Long = `Description:
  Delete a join token

  Deletes the join token that was issued for the member <name>. The token can
  no longer be used to join the Operations Center cluster.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdTokensDelete) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdTokensDelete) run(cmd *cobra.Command, args []string) error {
	_, err := c.ocClient.DoRequest(cmd.Context(), http.MethodDelete, "/membership/tokens/"+args[0], nil, nil)

	return err
}

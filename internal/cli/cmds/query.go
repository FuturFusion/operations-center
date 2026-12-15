package cmds

import (
	"encoding/json"
	"strings"

	"github.com/spf13/cobra"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
)

type CmdQuery struct {
	OCClient *client.OperationsCenterClient

	flagData    string
	flagRequest string
}

func (c *CmdQuery) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "query <api-path>"
	cmd.Short = "Send a request to the REST API"
	cmd.Long = `Description:
  Send a request to the REST API

  Sends a request to the REST API of Operations Center and prints the JSON
  response. The path can start with /1.0 or with /internal. A path without
  either prefix is sent below /1.0. The path cannot contain query parameters.
`
	cmd.Example = `  operations-center query /1.0
  operations-center query /1.0/provisioning/servers
  operations-center query -X PUT -d '{"offline_threshold_seconds": 30}' /1.0/system/cluster`

	cmd.Flags().StringVarP(&c.flagData, "data", "d", "", "Request body as JSON")
	cmd.Flags().StringVarP(&c.flagRequest, "request", "X", "GET", "HTTP method")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *CmdQuery) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *CmdQuery) run(cmd *cobra.Command, args []string) error {
	doRequest := c.OCClient.DoRequest
	query, _ := strings.CutPrefix(args[0], "/1.0")

	internalQuery, isInternal := strings.CutPrefix(args[0], "/internal")
	if isInternal {
		doRequest = c.OCClient.DoInternalRequest
		query = internalQuery
	}

	resp, err := doRequest(cmd.Context(), c.flagRequest, query, nil, []byte(c.flagData))
	if err != nil {
		return err
	}

	marshalled, err := json.Marshal(resp)
	if err != nil {
		return err
	}

	cmd.Printf("%s\n", marshalled)

	return nil
}

package provisioning

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/util/render"
	"github.com/FuturFusion/operations-center/internal/util/sort"
)

// List server's BMC log sources.
type cmdServerBMCLogs struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdServerBMCLogs) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "logs <name>"
	cmd.Short = "List the log sources of the BMC of a server"
	cmd.Long = `Description:
  List the log sources of the BMC of a server
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "table", validate.FormatFlagUsage)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerBMCLogs) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return validate.FormatFlag(cmd.Flag("format").Value.String())
}

func (c *cmdServerBMCLogs) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	logSources, err := c.ocClient.GetServerBMCLogSources(cmd.Context(), name)
	if err != nil {
		return err
	}

	// Render the table.
	header := []string{"Log Source"}
	data := [][]string{}

	for _, logSource := range logSources {
		data = append(data, []string{logSource})
	}

	sort.ColumnsNaturally(data)

	return render.Table(cmd.OutOrStdout(), c.flagFormat, header, data, logSources)
}

// List server's BMC log entries of a log source.
type cmdServerBMCLogEntries struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdServerBMCLogEntries) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "log-entries <name> <source>"
	cmd.Short = "List the entries of a BMC log source"
	cmd.Long = `Description:
  List the entries of a BMC log source

  <source> is a log source in the form <service>/<log-service>, for example
  chassis/Logs. List the log sources with
  "operations-center provisioning server bmc logs".
`
	cmd.Example = `  operations-center provisioning server bmc log-entries server1 chassis/Logs`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "table", validate.FormatFlagUsage)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerBMCLogEntries) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	return validate.FormatFlag(cmd.Flag("format").Value.String())
}

func (c *cmdServerBMCLogEntries) run(cmd *cobra.Command, args []string) error {
	name := args[0]
	logSource := args[1]

	logEntries, err := c.ocClient.GetServerBMCLogEntries(cmd.Context(), name, logSource)
	if err != nil {
		return err
	}

	// Render the table. The entries are already ordered by timestamp, so the
	// order is kept as returned.
	header := []string{"Timestamp", "Severity", "Type", "Code", "Message"}
	data := [][]string{}

	for _, logEntry := range logEntries {
		data = append(data, []string{
			logEntry.Timestamp.Format(time.RFC3339),
			logEntry.Severity,
			logEntry.EntryType,
			logEntry.EntryCode,
			logEntry.Message,
		})
	}

	return render.Table(cmd.OutOrStdout(), c.flagFormat, header, data, logEntries)
}

// Dump the raw responses of a server's BMC API.
type cmdServerBMCDump struct {
	ocClient *client.OperationsCenterClient

	flagEndpoints      []string
	flagEndpointFile   string
	flagSkipPredefined bool
	flagTrace          bool
}

func (c *cmdServerBMCDump) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "dump <name>"
	cmd.Short = "Download the raw data of the BMC of a server"
	cmd.Long = `Description:
  Download the raw data of the BMC of a server

  Downloads the responses of a predefined set of BMC API endpoints, for example
  for a bug report. Add more endpoints with --endpoint or --endpoint-file. Use
  --skip-predefined to download only these endpoints.

  A failing endpoint is included with its error. The dump continues.
`

	cmd.Flags().StringSliceVar(&c.flagEndpoints, "endpoint", nil, "Additional BMC endpoint to download. Can be repeated")
	cmd.Flags().StringVar(&c.flagEndpointFile, "endpoint-file", "", "File with additional BMC endpoints, one per line")
	cmd.Flags().BoolVar(&c.flagSkipPredefined, "skip-predefined", false, "Download only the additional endpoints")
	cmd.Flags().BoolVar(&c.flagTrace, "trace", false, "Include trace information, for example the HTTP headers")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdServerBMCDump) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	if c.flagSkipPredefined && len(c.flagEndpoints) == 0 && c.flagEndpointFile == "" {
		return fmt.Errorf("At least one --endpoint or --endpoint-file must be given when --skip-predefined is set")
	}

	return nil
}

func (c *cmdServerBMCDump) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	endpoints := c.flagEndpoints

	if c.flagEndpointFile != "" {
		content, err := os.ReadFile(c.flagEndpointFile)
		if err != nil {
			return fmt.Errorf("Failed to read endpoint file %q: %w", c.flagEndpointFile, err)
		}

		for _, line := range strings.Split(string(content), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}

			endpoints = append(endpoints, line)
		}
	}

	dump, err := c.ocClient.GetServerBMCDump(cmd.Context(), name, endpoints, c.flagSkipPredefined, c.flagTrace)
	if err != nil {
		return err
	}

	dumpJSON, err := json.MarshalIndent(dump, "", "  ")
	if err != nil {
		return err
	}

	_, err = fmt.Fprintln(cmd.OutOrStdout(), string(dumpJSON))

	return err
}

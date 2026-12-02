package cmds

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"

	"github.com/lxc/incus-os/incus-osd/cli"
	"github.com/spf13/cobra"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/sql/dump"
	"github.com/FuturFusion/operations-center/internal/util/render"
)

type CmdAdmin struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdAdmin) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "admin"
	cmd.Short = "Run administrative and debug commands"
	cmd.Long = `Description:
  Run administrative and debug commands

  Use "os" to manage the Hypervisor OS that runs this Operations Center. Use
  "sql" and "debug" for troubleshooting.
`

	// os
	adminOSCmd := cmdAdminOS{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(adminOSCmd.Command())

	// sql
	adminSQLCmd := cmdAdminSQL{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(adminSQLCmd.Command())

	// bmc-recording
	adminBMCRecordingCmd := cmdAdminBMCRecording{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(adminBMCRecordingCmd.Command())

	// debug
	adminDebugCmd := cmdAdminDebug{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(adminDebugCmd.Command())

	return cmd
}

type cmdAdminOS struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdAdminOS) Command() *cobra.Command {
	args := &cli.Args{
		SupportsTarget:    false,
		SupportsRemote:    false,
		DefaultListFormat: "table",
		DoHTTP: func(_ string, req *http.Request) (*http.Response, error) {
			var err error

			req.URL, err = url.Parse(c.ocClient.GetBaseAddr() + req.URL.String())
			if err != nil {
				return nil, err
			}

			return c.ocClient.DoHTTP(req)
		},
	}

	cmd := cli.NewCommand(args)
	cmd.Short = "Manage the Hypervisor OS of Operations Center"
	cmd.Long = `Description:
  Manage the Hypervisor OS of Operations Center

  Manages the Hypervisor OS of the Operations Center member that the client
  connects to. This works only if Operations Center runs on Hypervisor OS.
`

	return cmd
}

type cmdAdminSQL struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdAdminSQL) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "sql <query>"
	cmd.Short = "Run an SQL query against the database"
	cmd.Long = `Description:
  Run an SQL query against the database

  Use this command for debugging and disaster recovery. The developers can give
  you SQL statements to fix inconsistent data.

  Some values of <query> are special:

  -        Read the query from the standard input.
  .dump    Print the schema and the data of the database as SQL statements.
  .schema  Print the schema of the database as SQL statements.
  .tables  Print the names of the tables.
`
	cmd.Example = `  operations-center admin sql .tables
  operations-center admin sql "SELECT name, status FROM servers"
  operations-center admin sql - < fix.sql`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "table", validate.FormatFlagUsage)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdAdminSQL) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdAdminSQL) run(cmd *cobra.Command, args []string) error {
	query := args[0]

	if query == "-" {
		// Read from stdin
		bytes, err := io.ReadAll(os.Stdin)
		if err != nil {
			return fmt.Errorf("Failed to read from stdin: %w", err)
		}

		query = string(bytes)
	}

	if query == ".dump" || query == ".schema" || query == ".tables" {
		queryParams := url.Values{}
		switch query {
		case ".schema":
			queryParams.Add("dump", dump.OptionSchema.String())

		case ".tables":
			queryParams.Add("dump", dump.OptionTables.String())
		}

		response, err := c.ocClient.DoInternalRequest(cmd.Context(), http.MethodGet, "/sql", queryParams, nil)
		if err != nil {
			return fmt.Errorf("Failed to request dump: %w", err)
		}

		dumpResult := dump.SQLDump{}
		err = json.Unmarshal(response.Metadata, &dumpResult)
		if err != nil {
			return fmt.Errorf("Failed to parse dump response: %w", err)
		}

		fmt.Print(dumpResult.Text)
		return nil
	}

	data := dump.SQLQuery{
		Query: query,
	}

	response, err := c.ocClient.DoInternalRequest(cmd.Context(), http.MethodPost, "/sql", nil, data)
	if err != nil {
		return err
	}

	batch := dump.SQLBatch{}
	err = json.Unmarshal(response.Metadata, &batch)
	if err != nil {
		return err
	}

	for i, result := range batch.Results {
		if len(batch.Results) > 1 {
			fmt.Printf("=> Query %d:"+"\n\n", i)
		}

		if result.Type == "select" {
			err := c.sqlPrintSelectResult(cmd, result)
			if err != nil {
				return err
			}
		} else {
			fmt.Printf("Rows affected: %d"+"\n", result.RowsAffected)
		}

		if len(batch.Results) > 1 {
			fmt.Println("")
		}
	}

	return nil
}

func (c *cmdAdminSQL) sqlPrintSelectResult(cmd *cobra.Command, result dump.SQLResult) error {
	data := make([][]string, 0, len(result.Rows))

	for _, row := range result.Rows {
		rowData := make([]string, 0, len(row))

		for _, col := range row {
			rowData = append(rowData, fmt.Sprintf("%v", col))
		}

		data = append(data, rowData)
	}

	return render.Table(cmd.OutOrStdout(), c.flagFormat, result.Columns, data, result)
}

type cmdAdminDebug struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdAdminDebug) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "debug"
	cmd.Short = "Debug Operations Center"
	cmd.Long = `Description:
  Debug Operations Center

  Downloads debug data. Enable the pprof endpoints first with the
  "pprof_enabled" setting of "operations-center system settings".
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// pprof
	adminDebugPprofCmd := cmdAdminDebugPprof{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(adminDebugPprofCmd.Command())

	return cmd
}

type cmdAdminDebugPprof struct {
	ocClient *client.OperationsCenterClient

	flagSeconds int
	flagDebug   int
	flagOutput  string
}

func (c *cmdAdminDebugPprof) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "pprof <profile>"
	cmd.Short = "Download a pprof profile"
	cmd.Long = `Description:
  Download a pprof profile

  The profiles are allocs, block, cmdline, goroutine, heap, mutex, profile
  (CPU), threadcreate and trace. Enable the pprof endpoints first with the
  "pprof_enabled" setting.

  For profile and trace, --seconds sets the capture duration. For the other
  profiles, --seconds returns the difference over this duration.

  By default, the profile is written to <profile>.pprof. The cmdline profile
  is written to the standard output. With --debug above 0, the profile is text
  and is written to the standard output. Profile and trace are only available
  in the binary format.

  Analyze the profile with "go tool pprof <file>". Analyze a trace with
  "go tool trace <file>".
`
	cmd.Example = `  operations-center admin debug pprof heap
  operations-center admin debug pprof profile --seconds 30 -o cpu.pprof
  operations-center admin debug pprof goroutine --debug 2`

	cmd.Flags().IntVar(&c.flagSeconds, "seconds", 0, "Capture duration in seconds")
	cmd.Flags().IntVar(&c.flagDebug, "debug", 0, "Text output level of the profile, 0 for the binary format. Overrides the global --debug flag")
	cmd.Flags().StringVarP(&c.flagOutput, "output", "o", "", `Output file, "-" for the standard output`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdAdminDebugPprof) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	// The profile and trace captures are only available in binary format.
	if c.flagDebug > 0 && (args[0] == "profile" || args[0] == "trace") {
		return fmt.Errorf("Flag --debug is not supported for %q", args[0])
	}

	return nil
}

func (c *cmdAdminDebugPprof) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	query := url.Values{}
	if c.flagSeconds > 0 {
		query.Set("seconds", strconv.Itoa(c.flagSeconds))
	}

	if c.flagDebug > 0 {
		query.Set("debug", strconv.Itoa(c.flagDebug))
	}

	output := c.flagOutput
	if output == "" {
		output = name + ".pprof"

		if c.flagDebug > 0 || name == "cmdline" {
			output = "-"
		}
	}

	profile, err := c.ocClient.GetPprof(cmd.Context(), name, query)
	if err != nil {
		return err
	}

	defer profile.Close()

	if output == "-" {
		_, err = io.Copy(cmd.OutOrStdout(), profile)
		return err
	}

	targetFile, err := os.OpenFile(output, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}

	defer targetFile.Close()

	_, err = io.Copy(targetFile, profile)
	if err != nil {
		return err
	}

	err = targetFile.Close()
	if err != nil {
		return err
	}

	cmd.Printf("Profile written to %q\n", output)

	return nil
}

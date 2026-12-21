package cmds

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v4"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/util/render"
	"github.com/FuturFusion/operations-center/internal/util/sort"
	"github.com/FuturFusion/operations-center/shared/api"
)

type CmdWarning struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdWarning) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "warning"
	cmd.Short = "Manage warnings"
	cmd.Long = `Description:
  Manage warnings

  Operations Center creates a warning when a background task fails, for
  example the inventory update of a cluster. The warning is removed when the
  task succeeds again.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// List
	warningListCmd := cmdWarningList{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(warningListCmd.Command())

	// Show
	warningShowCmd := cmdWarningShow{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(warningShowCmd.Command())

	// Acknowledge
	warningAck := cmdWarningAck{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(warningAck.Command())

	return cmd
}

// List warnings.
type cmdWarningList struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdWarningList) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "list"
	cmd.Short = "List the warnings"
	cmd.Long = `Description:
  List the warnings
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "table", validate.FormatFlagUsage)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdWarningList) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return nil
}

func (c *cmdWarningList) run(cmd *cobra.Command, args []string) error {
	warnings, err := c.ocClient.GetWarnings(cmd.Context())
	if err != nil {
		return err
	}

	// Render the table.
	header := []string{"UUID", "Status", "Scope", "Entity Type", "Entity", "Type", "Last Updated", "Num Messages", "Count"}
	data := [][]string{}

	for _, warning := range warnings {
		data = append(data, []string{warning.UUID.String(), string(warning.Status), warning.Scope.Scope, warning.Scope.EntityType, warning.Scope.Entity, string(warning.Type), warning.LastUpdated.String(), strconv.Itoa(len(warning.Messages)), strconv.Itoa(warning.Count)})
	}

	sort.ColumnsSort(data, []sort.ColumnSorter{
		{
			Index: 2, // Scope
			Less:  sort.NaturalLess,
		},
		{
			Index: 3, // Entity Type
			Less:  sort.NaturalLess,
		},
		{
			Index: 4, // Entity
			Less:  sort.NaturalLess,
		},
	})

	return render.Table(cmd.OutOrStdout(), c.flagFormat, header, data, warnings)
}

// Show warning.
type cmdWarningShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdWarningShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show <uuid>"
	cmd.Short = "Show a warning"
	cmd.Long = `Description:
  Show a warning

  Shows the fields and the messages of a warning.
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "", `Format (json|yaml). Without this flag, a text summary is shown`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdWarningShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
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

func (c *cmdWarningShow) run(cmd *cobra.Command, args []string) error {
	id := args[0]

	warning, err := c.ocClient.GetWarning(cmd.Context(), id)
	if err != nil {
		return err
	}

	switch c.flagFormat {
	case "json":
		enc := json.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent("", "  ")
		err = enc.Encode(warning)
		if err != nil {
			return err
		}

	case "yaml":
		enc := yaml.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent(2)
		err = enc.Encode(warning)
		if err != nil {
			return err
		}

	default:
		fmt.Printf("UUID: %s\n", warning.UUID.String())
		fmt.Printf("Status: %s\n", warning.Status)
		fmt.Printf("Scope: %s\n", warning.Scope.Scope)
		fmt.Printf("Entity Type: %s\n", warning.Scope.EntityType)
		fmt.Printf("Entity: %s\n", warning.Scope.Entity)
		fmt.Printf("Type: %s\n", warning.Type)
		fmt.Printf("First Occurrence: %s\n", warning.FirstOccurrence.Truncate(time.Second).String())
		fmt.Printf("Last Occurrence: %s\n", warning.LastOccurrence.Truncate(time.Second).String())
		fmt.Printf("Last Updated: %s\n", warning.LastUpdated.Truncate(time.Second).String())
		fmt.Printf("Messages:\n")

		for _, message := range warning.Messages {
			fmt.Printf("  - %s\n", message)
		}

		fmt.Printf("Count: %d\n", warning.Count)
	}

	return nil
}

// Acknowledge warning.
type cmdWarningAck struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdWarningAck) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "acknowledge <uuid>"
	cmd.Aliases = []string{"ack"}
	cmd.Short = "Acknowledge a warning"
	cmd.Long = `Description:
  Acknowledge a warning

  Sets the status of the warning to "acknowledged". If the problem occurs
  again, the status changes back to "new".
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdWarningAck) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdWarningAck) run(cmd *cobra.Command, args []string) error {
	warningUUID := args[0]

	err := c.ocClient.UpdateWarningStatus(cmd.Context(), warningUUID, api.WarningStatusAcknowledged)
	if err != nil {
		return err
	}

	return nil
}

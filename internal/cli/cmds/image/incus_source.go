package image

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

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

type CmdSource struct {
	ocClient *client.OperationsCenterClient
}

func (c *CmdSource) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "source"
	cmd.Short = "Manage image sources"
	cmd.Long = `Description:
  Manage image sources

  An image source is a simplestreams server. Operations Center copies the
  images of the source that match its filter. It refreshes all image sources
  every 6 hours.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// List
	imageSourceListCmd := cmdImageSourceList{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(imageSourceListCmd.Command())

	// Show
	imageSourceShowCmd := cmdImageSourceShow{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(imageSourceShowCmd.Command())

	// Add
	imageSourceAddCmd := cmdImageSourceAdd{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(imageSourceAddCmd.Command())

	// Edit
	imageSourceEditCmd := cmdImageSourceEdit{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(imageSourceEditCmd.Command())

	// Remove
	imageSourceRemoveCmd := cmdImageSourceRemove{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(imageSourceRemoveCmd.Command())

	// Refresh
	imageSourceRefreshCmd := cmdImageSourceRefresh{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(imageSourceRefreshCmd.Command())

	return cmd
}

// List image sources.
type cmdImageSourceList struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdImageSourceList) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "list"
	cmd.Short = "List the image sources"
	cmd.Long = `Description:
  List the image sources
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "table", validate.FormatFlagUsage)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdImageSourceList) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return validate.FormatFlag(cmd.Flag("format").Value.String())
}

func (c *cmdImageSourceList) run(cmd *cobra.Command, args []string) error {
	imageSource, err := c.ocClient.GetImageIncusSources(cmd.Context())
	if err != nil {
		return err
	}

	// Render the table.
	header := []string{"Name", "URL", "Filter Expression", "Last Updated"}
	data := [][]string{}

	for _, imageSource := range imageSource {
		data = append(data, []string{imageSource.Name, displaySecrets(imageSource.URL), imageSource.FilterExpression, imageSource.LastUpdated.Truncate(time.Second).String()})
	}

	sort.ColumnsSort(data, []sort.ColumnSorter{
		{
			Index: 0, // Name
			Less:  sort.NaturalLess,
		},
	})

	return render.Table(cmd.OutOrStdout(), c.flagFormat, header, data, imageSource)
}

// Show image source.
type cmdImageSourceShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdImageSourceShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show <name>"
	cmd.Short = "Show an image source"
	cmd.Long = `Description:
  Show an image source
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "", `Format (json|yaml)`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdImageSourceShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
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

func (c *cmdImageSourceShow) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	imageSource, err := c.ocClient.GetImageIncusSource(cmd.Context(), name)
	if err != nil {
		return err
	}

	switch c.flagFormat {
	case "json":
		enc := json.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent("", "  ")
		err = enc.Encode(imageSource)
		if err != nil {
			return err
		}

	case "yaml":
		enc := yaml.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent(2)
		err = enc.Encode(imageSource)
		if err != nil {
			return err
		}

	default:
		fmt.Printf("Name: %s\n", imageSource.Name)
		fmt.Printf("URL: %s\n", displaySecrets(imageSource.URL))
		fmt.Printf("Filter Expression: %s\n", imageSource.FilterExpression)
		fmt.Printf("Last Updated: %s\n", imageSource.LastUpdated.Truncate(time.Second).String())
	}

	return nil
}

// Add image source.
type cmdImageSourceAdd struct {
	ocClient *client.OperationsCenterClient

	flagFilterExpression string
}

func (c *cmdImageSourceAdd) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "add <name> <url>"
	cmd.Short = "Add an image source"
	cmd.Long = `Description:
  Add an image source

  <url> is the URL of a simplestreams server. The filter is required and
  selects the files to copy. It is an expression that returns true or false
  for each file. It has the fields name, operating_system, release,
  architecture, variant, version, filename, file_type and size. Use true to
  copy all files.
`
	cmd.Example = `  operations-center image incus source add lxc https://images.linuxcontainers.org \
    --filter 'operating_system == "Debian" && release == "trixie" && architecture == "amd64"'`

	cmd.Flags().StringVarP(&c.flagFilterExpression, "filter", "f", "", `Filter expression that selects the files to copy`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdImageSourceAdd) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	if c.flagFilterExpression == "" {
		return fmt.Errorf(`Filter expression can not be empty. To allow all images from being fetch, use "true" as the filter expression.`)
	}

	return nil
}

func (c *cmdImageSourceAdd) run(cmd *cobra.Command, args []string) error {
	name := args[0]
	url := args[1]

	imageSource := api.ImageSourcePost{
		Name: name,
		ImageSourcePut: api.ImageSourcePut{
			URL:              url,
			FilterExpression: c.flagFilterExpression,
		},
	}

	err := c.ocClient.CreateImageIncusSource(cmd.Context(), imageSource)
	if err != nil {
		return fmt.Errorf("Failed to create image source: %w", err)
	}

	return nil
}

// Edit image source.
type cmdImageSourceEdit struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdImageSourceEdit) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "edit <name>"
	cmd.Short = "Edit an image source"
	cmd.Long = `Description:
  Edit an image source

  ` + editor.HelpText + `
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

// helpTemplate returns a sample YAML configuration and guidelines for editing image source settings.
func (c *cmdImageSourceEdit) helpTemplate() string {
	return `### This is a YAML representation of the configuration.
### Any line starting with a '#' is ignored.
###
### A sample configuration looks like:
###
### url: ""
### type: incus
### filter_expression: ""
`
}

func (c *cmdImageSourceEdit) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdImageSourceEdit) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	// If stdin isn't a terminal, read text from it.
	if !termios.IsTerminal(osenv.GetStdinFd()) {
		return editor.FromReader(
			os.Stdin,
			func(newdata api.ImageSourcePut) error {
				return c.ocClient.UpdateImageIncusSource(cmd.Context(), name, newdata)
			},
		)
	}

	imageSource, err := c.ocClient.GetImageIncusSource(cmd.Context(), name)
	if err != nil {
		return err
	}

	return editor.Edit(
		c.helpTemplate(),
		imageSource.ImageSourcePut,
		func(newdata api.ImageSourcePut) error {
			return c.ocClient.UpdateImageIncusSource(cmd.Context(), name, newdata)
		},
		editor.WithErrorFormatter(client.FormatError),
	)
}

// Remove image source.
type cmdImageSourceRemove struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdImageSourceRemove) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "remove <name>"
	cmd.Short = "Remove an image source"
	cmd.Long = `Description:
  Remove an image source

  Removes an image source and all images that were copied from it.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdImageSourceRemove) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdImageSourceRemove) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.DeleteImageIncusSource(cmd.Context(), name)
	if err != nil {
		return err
	}

	return nil
}

// Refresh image source.
type cmdImageSourceRefresh struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdImageSourceRefresh) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "refresh <name>"
	cmd.Short = "Refresh an image source"
	cmd.Long = `Description:
  Refresh an image source

  Copies the new matching files of the image source now. Removes the images
  and files that the source no longer lists or that the filter no longer
  selects.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdImageSourceRefresh) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdImageSourceRefresh) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	err := c.ocClient.RefreshImageIncusSource(cmd.Context(), name)
	if err != nil {
		return err
	}

	return nil
}

// displaySecrets replaces the placeholders of hidden secrets in value by stars.
func displaySecrets(value string) string {
	return strings.ReplaceAll(value, api.Redacted, "***")
}

package provisioning

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/lxc/incus-os/incus-osd/api/images"
	"github.com/lxc/incus/v7/shared/termios"
	"github.com/lxc/incus/v7/shared/units"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v4"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/environment/osenv"
	"github.com/FuturFusion/operations-center/internal/util/decodestrict"
	"github.com/FuturFusion/operations-center/internal/util/editor"
	"github.com/FuturFusion/operations-center/internal/util/file"
	"github.com/FuturFusion/operations-center/internal/util/iox"
	"github.com/FuturFusion/operations-center/internal/util/render"
	"github.com/FuturFusion/operations-center/internal/util/sort"
	"github.com/FuturFusion/operations-center/shared/api"
)

type CmdToken struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdToken) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "token"
	cmd.Short = "Manage provisioning tokens"
	cmd.Long = `Description:
  Manage provisioning tokens

  A new server uses a provisioning token to register with Operations Center.
  Install the server from an image that contains the token.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// Add
	tokenAddCmd := cmdTokenAdd{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(tokenAddCmd.Command())

	// Edit
	tokenEditCmd := cmdTokenEdit{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(tokenEditCmd.Command())

	// List
	tokenListCmd := cmdTokenList{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(tokenListCmd.Command())

	// Remove
	tokenRemoveCmd := cmdTokenRemove{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(tokenRemoveCmd.Command())

	// Show
	tokenShowCmd := cmdTokenShow{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(tokenShowCmd.Command())

	// Get Image
	tokenGetImageCmd := cmdTokenGetImage{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(tokenGetImageCmd.Command())

	// Token seed sub-command
	tokenSeedCmd := cmdTokenSeed{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(tokenSeedCmd.Command())

	return cmd
}

// Add token.
type cmdTokenAdd struct {
	ocClient *client.OperationsCenterClient

	uses          int
	validDuration time.Duration
	description   string
	channel       string
}

func (c *cmdTokenAdd) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "add"
	cmd.Short = "Add a provisioning token"
	cmd.Long = `Description:
  Add a provisioning token

  Creates a token. Get its UUID with
  "operations-center provisioning token list".
`
	cmd.Example = `  operations-center provisioning token add --uses 3 --lifetime 168h --description "Rack 4"`

	cmd.Flags().IntVar(&c.uses, "uses", 1, "Number of servers that can register with the token")
	cmd.Flags().DurationVar(&c.validDuration, "lifetime", 24*30*time.Hour, "Time until the token expires")
	cmd.Flags().StringVar(&c.description, "description", "", "Description of the token")
	cmd.Flags().StringVar(&c.channel, "channel", "", "Update channel of the servers that register with the token")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdTokenAdd) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	if c.uses <= 0 {
		return fmt.Errorf(`Value for flag "--uses" needs to be greater or equal to 1`)
	}

	if c.validDuration <= 0 {
		return fmt.Errorf(`Value for flag "--lifetime" needs to be greater or equal to 1`)
	}

	return nil
}

func (c *cmdTokenAdd) run(cmd *cobra.Command, args []string) error {
	err := c.ocClient.CreateToken(cmd.Context(), api.TokenPut{
		UsesRemaining: c.uses,
		ExpireAt:      time.Now().Add(c.validDuration),
		Description:   c.description,
		Channel:       c.channel,
	})
	if err != nil {
		return err
	}

	return nil
}

// Edit token.
type cmdTokenEdit struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdTokenEdit) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "edit <uuid>"
	cmd.Short = "Edit a token"
	cmd.Long = `Description:
  Edit a token

  Edits the remaining uses, the expiry, the description and the channel of a
  token. In contrast to "operations-center provisioning token add", the expiry
  is given as an absolute point in time, not as a lifetime.

  ` + editor.HelpText + `
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

// helpTemplate returns a sample YAML configuration and guidelines for editing token configurations.
func (c *cmdTokenEdit) helpTemplate() string {
	return `### This is a YAML representation of the configuration.
### Any line starting with a '# will be ignored.
###
### A sample configuration looks like:
###
### uses_remaining: 1
### expire_at: "2025-02-04T07:25:47Z"
### description: ""
### channel: ""
`
}

func (c *cmdTokenEdit) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdTokenEdit) run(cmd *cobra.Command, args []string) error {
	id := args[0]

	// If stdin isn't a terminal, read text from it.
	if !termios.IsTerminal(osenv.GetStdinFd()) {
		return editor.FromReader(
			os.Stdin,
			func(newdata api.TokenPut) error {
				return c.ocClient.UpdateToken(cmd.Context(), id, newdata)
			},
		)
	}

	token, err := c.ocClient.GetToken(cmd.Context(), id)
	if err != nil {
		return err
	}

	return editor.Edit(
		c.helpTemplate(),
		token.TokenPut,
		func(newdata api.TokenPut) error {
			return c.ocClient.UpdateToken(cmd.Context(), id, newdata)
		},
		editor.WithErrorFormatter(client.FormatError),
	)
}

// List tokens.
type cmdTokenList struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdTokenList) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "list"
	cmd.Short = "List the provisioning tokens"
	cmd.Long = `Description:
  List the provisioning tokens
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "table", validate.FormatFlagUsage)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdTokenList) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return validate.FormatFlag(cmd.Flag("format").Value.String())
}

func (c *cmdTokenList) run(cmd *cobra.Command, args []string) error {
	tokens, err := c.ocClient.GetTokens(cmd.Context())
	if err != nil {
		return err
	}

	// Render the table.
	header := []string{"UUID", "Uses Remaining", "Expire At", "Channel", "Description"}
	data := [][]string{}

	for _, token := range tokens {
		data = append(data, []string{token.UUID.String(), strconv.FormatInt(int64(token.UsesRemaining), 10), token.ExpireAt.Truncate(time.Second).String(), token.Channel, token.Description})
	}

	sort.ColumnsSort(data, []sort.ColumnSorter{
		{
			Index: 0, // UUID
			Less:  sort.StringLess,
		},
	})

	return render.Table(cmd.OutOrStdout(), c.flagFormat, header, data, tokens)
}

// Remove token.
type cmdTokenRemove struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdTokenRemove) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "remove <uuid>"
	cmd.Short = "Remove a token"
	cmd.Long = `Description:
  Remove a token

  Removes a token and its token seeds. Servers can no longer register with it.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdTokenRemove) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdTokenRemove) run(cmd *cobra.Command, args []string) error {
	id := args[0]

	err := c.ocClient.DeleteToken(cmd.Context(), id)
	if err != nil {
		return err
	}

	return nil
}

// Show token.
type cmdTokenShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdTokenShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show <uuid>"
	cmd.Short = "Show a token"
	cmd.Long = `Description:
  Show a token
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "", `Format (json|yaml)`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdTokenShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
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

func (c *cmdTokenShow) run(cmd *cobra.Command, args []string) error {
	id := args[0]

	token, err := c.ocClient.GetToken(cmd.Context(), id)
	if err != nil {
		return err
	}

	switch c.flagFormat {
	case "json":
		enc := json.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent("", "  ")
		err = enc.Encode(token)
		if err != nil {
			return err
		}

	case "yaml":
		enc := yaml.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent(2)
		err = enc.Encode(token)
		if err != nil {
			return err
		}

	default:
		fmt.Printf("UUID: %s\n", token.UUID.String())
		fmt.Printf("Uses Remaining: %s\n", strconv.FormatInt(int64(token.UsesRemaining), 10))
		fmt.Printf("Expire At: %s\n", token.ExpireAt.Truncate(time.Second).String())
		fmt.Printf("Channel: %s\n", token.Channel)
		fmt.Printf("Description: %s\n", token.Description)
	}

	return nil
}

// Get image for token.
type cmdTokenGetImage struct {
	ocClient *client.OperationsCenterClient

	flagImageType    string
	flagArchitecture string
	flagApplications []string
}

func (c *cmdTokenGetImage) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "get-image <uuid> <target-file> [<seed.yaml>]"
	cmd.Short = "Download an installation image for a token"
	cmd.Long = `Description:
  Download an installation image for a token

  Downloads an installation image of Hypervisor OS that contains the token.
  The image uses the newest update of the channel of the token.

  The optional seed file configures the installation, the network and the
  applications. It has the format of the Hypervisor OS installation seed.
`
	cmd.Example = `  operations-center provisioning token get-image <uuid> hypervisor-os.iso seed.yaml
  operations-center provisioning token get-image <uuid> hypervisor-os.img --type raw --application incus-lts-7.0`

	cmd.Flags().StringVar(&c.flagImageType, "type", "iso", "Type of the image (iso|raw)")
	cmd.Flags().StringVar(&c.flagArchitecture, "architecture", "x86_64", "CPU architecture of the image (x86_64|aarch64)")
	cmd.Flags().StringSliceVar(&c.flagApplications, "application", []string{}, "Application to install. Can be repeated. Exactly one primary application is required, for example incus-lts-7.0 or migration-manager")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdTokenGetImage) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 3)
	if exit {
		return err
	}

	switch c.flagImageType {
	case api.ImageTypeISO.String(), api.ImageTypeRaw.String():
	default:
		return fmt.Errorf(`Invalid value for flag "--type": %q`, c.flagImageType)
	}

	_, ok := images.UpdateFileArchitectures[images.UpdateFileArchitecture(c.flagArchitecture)]
	if !ok {
		return fmt.Errorf(`Invalid value for flag "--architecture": %q`, c.flagArchitecture)
	}

	var primaryApplicationCount int
	for _, application := range c.flagApplications {
		if application == string(images.UpdateFileComponentOperationsCenter) {
			return fmt.Errorf(`Deploying operations-center through operations-center is not supported`)
		}

		if domain.IsPrimaryApplication(application) {
			primaryApplicationCount++
			continue
		}

		// The server checks, which primary applications are deployable.
		_, ok := images.UpdateFileComponents[images.UpdateFileComponent(application)]
		if !ok {
			return fmt.Errorf(`Invalid value for flag "--application": %q`, application)
		}
	}

	if len(c.flagApplications) > 0 && primaryApplicationCount != 1 {
		return fmt.Errorf(`Exactly one primary application (e.g. incus-lts-7.0, migration-manager) is required`)
	}

	return nil
}

func (c *cmdTokenGetImage) run(cmd *cobra.Command, args []string) (err error) {
	id := args[0]
	targetFilename := args[1]

	if file.PathExists(targetFilename) {
		return fmt.Errorf("target file %q already exists", targetFilename)
	}

	var imageType api.ImageType
	err = imageType.UnmarshalText([]byte(c.flagImageType))
	if err != nil {
		return err
	}

	var architecture images.UpdateFileArchitecture
	err = architecture.UnmarshalText([]byte(c.flagArchitecture))
	if err != nil {
		return err
	}

	preseed := api.TokenImagePost{
		Type:         imageType,
		Architecture: architecture,
	}

	if len(c.flagApplications) > 0 {
		applications := make([]api.SeedApplication, 0, len(c.flagApplications))
		for _, application := range c.flagApplications {
			applications = append(applications, api.SeedApplication{
				Name: application,
			})
		}

		preseed.Seeds.Applications = api.SeedApplications{
			Version:      "1",
			Applications: applications,
		}
	}

	if len(args) == 3 {
		body, err := os.ReadFile(args[2])
		if err != nil {
			return err
		}

		err = decodestrict.YAML(body, &preseed.Seeds, decodestrict.WithUnknownFieldHints(api.TokenSeedManagedSeedHints()))
		if err != nil {
			return err
		}
	}

	targetFile, err := os.OpenFile(targetFilename, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}

	defer func() {
		closeErr := targetFile.Close()
		var removeErr error
		if err != nil {
			removeErr = os.Remove(targetFilename)
		}

		err = errors.Join(err, closeErr, removeErr)
	}()

	imageID, err := c.ocClient.PreparePreSeededImage(cmd.Context(), id, preseed)
	if err != nil {
		return err
	}

	imageReader, err := c.ocClient.GetPreSeededImage(cmd.Context(), id, imageID)
	if err != nil {
		return err
	}

	defer imageReader.Close()

	quiet, _ := cmd.Flags().GetBool("quiet")
	format := fmt.Sprintf("Fetching image for token %s: %%s", id)

	progress, writer := render.ProgressWriter(targetFile, format, quiet)

	size, err := iox.SafeCopy(writer, imageReader)
	if err != nil {
		return err
	}

	progress.Done(fmt.Sprintf("Successfully written %s to %q ", units.GetByteSizeString(size, 2), targetFilename))

	return nil
}

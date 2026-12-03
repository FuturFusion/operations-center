package provisioning

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	"github.com/FuturFusion/operations-center/internal/environment"
	"github.com/FuturFusion/operations-center/internal/util/decodestrict"
	"github.com/FuturFusion/operations-center/internal/util/editor"
	"github.com/FuturFusion/operations-center/internal/util/file"
	"github.com/FuturFusion/operations-center/internal/util/iox"
	"github.com/FuturFusion/operations-center/internal/util/render"
	"github.com/FuturFusion/operations-center/internal/util/sort"
	"github.com/FuturFusion/operations-center/shared/api"
)

type cmdTokenSeed struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdTokenSeed) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "seed"
	cmd.Short = "Interact with token seeds"
	cmd.Long = `Description:
  Interact with token seeds

  Configure token seeds for use by operations center.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// Add
	tokenSeedAddCmd := cmdTokenSeedAdd{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(tokenSeedAddCmd.Command())

	// List
	tokenListCmd := cmdTokenSeedList{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(tokenListCmd.Command())

	// Edit
	tokenEditCmd := cmdTokenSeedEdit{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(tokenEditCmd.Command())

	// Rename
	tokenRenameCmd := cmdTokenSeedRename{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(tokenRenameCmd.Command())

	// Remove
	tokenRemoveCmd := cmdTokenSeedRemove{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(tokenRemoveCmd.Command())

	// Show
	tokenSeedShowCmd := cmdTokenSeedShow{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(tokenSeedShowCmd.Command())

	// Get Image
	tokenSeedGetImageCmd := cmdTokenSeedGetImage{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(tokenSeedGetImageCmd.Command())

	return cmd
}

// Add token seed.
type cmdTokenSeedAdd struct {
	ocClient *client.OperationsCenterClient

	public      bool
	description string
}

func (c *cmdTokenSeedAdd) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "add <uuid> <name> <pre-seed.yaml>"
	cmd.Short = "Add a new token seed"
	cmd.Long = `Description:
  Add a new token seed

  Adds a new token seed to the operations center.
`

	cmd.Flags().BoolVar(&c.public, "public", false, "Is fetching images based on this configuration allowed without authentication")
	cmd.Flags().StringVar(&c.description, "description", "", "Description of the token")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdTokenSeedAdd) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 3, 3)
	if exit {
		return err
	}

	return nil
}

func (c *cmdTokenSeedAdd) run(cmd *cobra.Command, args []string) error {
	id := args[0]
	name := args[1]

	tokenSeedPost := api.TokenSeedPost{
		Name: name,
		TokenSeedPut: api.TokenSeedPut{
			Public:      c.public,
			Description: c.description,
		},
	}

	body, err := os.ReadFile(args[2])
	if err != nil {
		return err
	}

	err = decodestrict.YAML(body, &tokenSeedPost.Seeds, decodestrict.WithUnknownFieldHints(api.TokenSeedManagedSeedHints()))
	if err != nil {
		return err
	}

	err = c.ocClient.CreateTokenSeed(cmd.Context(), id, tokenSeedPost)
	if err != nil {
		return err
	}

	return nil
}

// List token seeds.
type cmdTokenSeedList struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdTokenSeedList) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "list <uuid>"
	cmd.Short = "List available token seed configurations"
	cmd.Long = `Description:
  List the available seed configurations for the given token
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "table", `Format (csv|json|table|yaml|compact), use suffix ",noheader" to disable headers and ",header" to enable if demanded, e.g. csv,header`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdTokenSeedList) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return validate.FormatFlag(cmd.Flag("format").Value.String())
}

func (c *cmdTokenSeedList) run(cmd *cobra.Command, args []string) error {
	id := args[0]

	tokenSeeds, err := c.ocClient.GetTokenSeeds(cmd.Context(), id)
	if err != nil {
		return err
	}

	// Render the table.
	header := []string{"Token", "Name", "Public", "Description", "Last Updated"}
	data := [][]string{}

	for _, tokenSeed := range tokenSeeds {
		data = append(data, []string{tokenSeed.Token.String(), tokenSeed.Name, strconv.FormatBool(tokenSeed.Public), tokenSeed.Description, tokenSeed.LastUpdated.Truncate(time.Second).String()})
	}

	sort.ColumnsSort(data, []sort.ColumnSorter{
		{
			Index: 0, // UUID
			Less:  sort.StringLess,
		},
		{
			Index: 1, // Name
			Less:  sort.NaturalLess,
		},
	})

	return render.Table(cmd.OutOrStdout(), c.flagFormat, header, data, tokenSeeds)
}

// Edit token seeds.
type cmdTokenSeedEdit struct {
	ocClient *client.OperationsCenterClient

	flagForce bool
}

func (c *cmdTokenSeedEdit) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "edit <uuid> <name>"
	cmd.Short = "Edit available token seed configuration"
	cmd.Long = `Description:
  Edit the seed configuration for the given token
`

	cmd.Flags().BoolVar(&c.flagForce, "force", false, "forcefully edit the token seed, even if it is in use by an active server deployment")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

// helpTemplate returns a sample YAML configuration and guidelines for editing token seed configurations.
func (c *cmdTokenSeedEdit) helpTemplate() string {
	return `### This is a YAML representation of the configuration.
### Any line starting with a '# will be ignored.
###
### A sample configuration looks like:
###
### description: ""
### public: false
### seeds:
###   applications: {}
###   network: {}
###   install: {}
`
}

func (c *cmdTokenSeedEdit) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	return nil
}

func (c *cmdTokenSeedEdit) run(cmd *cobra.Command, args []string) error {
	id := args[0]
	name := args[1]

	// If stdin isn't a terminal, read text from it.
	if !termios.IsTerminal(environment.GetStdinFd()) {
		contents, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}

		newdata := api.TokenSeedPut{}
		err = decodestrict.YAML(contents, &newdata, decodestrict.WithUnknownFieldHints(api.TokenSeedManagedSeedHints()))
		if err != nil {
			return err
		}

		err = c.ocClient.UpdateTokenSeed(cmd.Context(), id, name, newdata, c.flagForce)
		if err != nil {
			return err
		}

		return nil
	}

	tokenSeedConfig, err := c.ocClient.GetTokenSeed(cmd.Context(), id, name)
	if err != nil {
		return err
	}

	b := &bytes.Buffer{}
	encoder := yaml.NewEncoder(b)
	encoder.SetIndent(2)
	err = encoder.Encode(tokenSeedConfig.TokenSeedPut)
	if err != nil {
		return err
	}

	// Spawn the editor
	content, err := editor.Spawn("", append([]byte(c.helpTemplate()+"\n\n"), b.Bytes()...))
	if err != nil {
		return err
	}

	for {
		newdata := api.TokenSeedPut{}
		err = decodestrict.YAML(content, &newdata, decodestrict.WithUnknownFieldHints(api.TokenSeedManagedSeedHints()))
		if err == nil {
			err = c.ocClient.UpdateTokenSeed(cmd.Context(), id, name, newdata, c.flagForce)
		}

		// Respawn the editor
		if err != nil {
			fmt.Fprintf(os.Stderr, "Config parsing error: %s\n", err)

			var domainErr *domain.Error
			if errors.As(err, &domainErr) && domainErr.Hint() != "" {
				fmt.Fprintf(os.Stderr, "Hint: %s\n", domainErr.Hint())
			}

			fmt.Println("Press enter to open the editor again or ctrl+c to abort change")

			_, err := os.Stdin.Read(make([]byte, 1))
			if err != nil {
				return err
			}

			content, err = editor.Spawn("", content)
			if err != nil {
				return err
			}

			continue
		}

		break
	}

	return nil
}

// Rename token seed.
type cmdTokenSeedRename struct {
	ocClient *client.OperationsCenterClient

	flagForce bool
}

func (c *cmdTokenSeedRename) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "rename <uuid> <name> <new-name>"
	cmd.Short = "Rename a token seed configuration"
	cmd.Long = `Description:
  Rename a token seed configuration

  Renames a token seed configuration to a new name.
`

	cmd.Flags().BoolVar(&c.flagForce, "force", false, "forcefully rename the token seed, even if it is in use by an active server deployment")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdTokenSeedRename) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 3, 3)
	if exit {
		return err
	}

	return nil
}

func (c *cmdTokenSeedRename) run(cmd *cobra.Command, args []string) error {
	id := args[0]
	name := args[1]
	newName := args[2]

	if name == newName {
		return fmt.Errorf("Rename failed, name and new name are equal")
	}

	err := c.ocClient.RenameTokenSeed(cmd.Context(), id, name, newName, c.flagForce)
	if err != nil {
		return err
	}

	return nil
}

// Remove token seed.
type cmdTokenSeedRemove struct {
	ocClient *client.OperationsCenterClient

	flagForce bool
}

func (c *cmdTokenSeedRemove) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "remove <uuid> <name>"
	cmd.Short = "Remove a token seed configuration"
	cmd.Long = `Description:
  Remove a token seed configuration

  Removes a token seed configuration from the operations center.
`

	cmd.Flags().BoolVar(&c.flagForce, "force", false, "forcefully remove the token seed, even if it is in use by an active server deployment")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdTokenSeedRemove) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	return nil
}

func (c *cmdTokenSeedRemove) run(cmd *cobra.Command, args []string) error {
	id := args[0]
	name := args[1]

	err := c.ocClient.DeleteTokenSeed(cmd.Context(), id, name, c.flagForce)
	if err != nil {
		return err
	}

	return nil
}

// Show token seed.
type cmdTokenSeedShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdTokenSeedShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show <uuid> <name>"
	cmd.Short = "Show information about a token seed"
	cmd.Long = `Description:
  Show information about a token seed.
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "", `Format (json|yaml)`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdTokenSeedShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	validFormats := []string{"", "json", "yaml"}
	if !slices.Contains(validFormats, c.flagFormat) {
		return fmt.Errorf(`Invalid value for flag "--format": %q`, c.flagFormat)
	}

	return nil
}

func (c *cmdTokenSeedShow) run(cmd *cobra.Command, args []string) error {
	id := args[0]
	name := args[1]

	tokenSeed, err := c.ocClient.GetTokenSeed(cmd.Context(), id, name)
	if err != nil {
		return err
	}

	switch c.flagFormat {
	case "json":
		enc := json.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent("", "  ")
		err = enc.Encode(tokenSeed)
		if err != nil {
			return err
		}

	case "yaml":
		enc := yaml.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent(2)
		err = enc.Encode(tokenSeed)
		if err != nil {
			return err
		}

	default:
		seeds, err := yaml.Marshal(tokenSeed.Seeds)
		if err != nil {
			return fmt.Errorf("Invalid token seed: %w", err)
		}

		fmt.Printf("Token : %s\n", tokenSeed.Token)
		fmt.Printf("Name: %s\n", tokenSeed.Name)
		fmt.Printf("Public: %t\n", tokenSeed.Public)
		fmt.Printf("Description: %s\n", tokenSeed.Description)
		fmt.Printf("Last updated: %s\n", tokenSeed.LastUpdated.Truncate(time.Second).String())
		fmt.Printf("Seeds:\n%s\n", render.Indent(4, string(seeds)))
	}

	return nil
}

// Get image for token seed.
type cmdTokenSeedGetImage struct {
	ocClient *client.OperationsCenterClient

	flagImageType    string
	flagArchitecture string
	flagChannel      string
}

func (c *cmdTokenSeedGetImage) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "get-image <uuid> <name> <target-file>"
	cmd.Short = "Get a pre-seeded ISO or raw image for a token seed"
	cmd.Long = `Description:
  Get a pre-seeded ISO or raw image for a token seed.
`

	cmd.Flags().StringVar(&c.flagImageType, "type", "iso", "type of image (iso|raw)")
	cmd.Flags().StringVar(&c.flagArchitecture, "architecture", "x86_64", "CPU architecture for the image (x86_64|aarch64)")
	cmd.Flags().StringVar(&c.flagChannel, "channel", "", "Channel, the most recent update should be taken from to generate the image")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdTokenSeedGetImage) validateArgsAndFlags(cmd *cobra.Command, args []string) (err error) {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 3, 3)
	if exit {
		return err
	}

	return validateImageTypeAndArchitecture(cmd.Flag("type").Value.String(), cmd.Flag("architecture").Value.String())
}

func (c *cmdTokenSeedGetImage) run(cmd *cobra.Command, args []string) (err error) {
	id := args[0]
	name := args[1]
	targetFilename := args[2]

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

	imageReader, err := c.ocClient.GetTokenImageFromSeed(cmd.Context(), id, name, imageType, architecture, c.flagChannel)
	if err != nil {
		return err
	}

	defer imageReader.Close()

	quiet, _ := cmd.Flags().GetBool("quiet")
	format := fmt.Sprintf("Fetching image for token seed %q: %%s", name)

	progress, writer := render.ProgressWriter(targetFile, format, quiet)

	size, err := iox.SafeCopy(writer, imageReader)
	if err != nil {
		return err
	}

	progress.Done(fmt.Sprintf("Successfully written %s to %q ", units.GetByteSizeString(size, 2), targetFilename))

	return nil
}

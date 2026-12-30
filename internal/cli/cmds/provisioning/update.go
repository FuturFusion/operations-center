package provisioning

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dustin/go-humanize"
	"github.com/lxc/incus-os/incus-osd/api/images"
	"github.com/lxc/incus/v7/shared/units"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v4"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/util/iox"
	"github.com/FuturFusion/operations-center/internal/util/render"
	"github.com/FuturFusion/operations-center/internal/util/sort"
	"github.com/FuturFusion/operations-center/shared/api"
)

type CmdUpdate struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdUpdate) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "update"
	cmd.Short = "Manage updates"
	cmd.Long = `Description:
  Manage updates

  Operations Center downloads the updates for Hypervisor OS from the update
  source every hour and provides them to the servers.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// List
	updateListCmd := cmdUpdateList{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(updateListCmd.Command())

	// Show
	updateShowCmd := cmdUpdateShow{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(updateShowCmd.Command())

	// Changelog
	updateChangelogCmd := cmdUpdateChangelog{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(updateChangelogCmd.Command())

	// Add
	updateAddCmd := cmdUpdateAdd{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(updateAddCmd.Command())

	// Download
	updateDownloadCmd := cmdUpdateDownload{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(updateDownloadCmd.Command())

	// Export
	updateExportCmd := cmdUpdateExport{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(updateExportCmd.Command())

	// Assign Channels
	updateAssignChannelsCmd := cmdUpdateAssignChannels{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(updateAssignChannelsCmd.Command())

	// Files
	updateFilesCmd := cmdUpdateFiles{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(updateFilesCmd.Command())

	// Cleanup
	updateCleanupCmd := cmdUpdateCleanup{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(updateCleanupCmd.Command())

	// Refresh
	updateRefreshCmd := cmdUpdateRefresh{
		ocClient: c.OCClient,
	}

	cmd.AddCommand(updateRefreshCmd.Command())

	return cmd
}

// List updates.
type cmdUpdateList struct {
	ocClient *client.OperationsCenterClient

	flagFilterUpstreamChannel string
	flagFilterChannel         string
	flagFilterOrigin          string
	flagFilterStatus          string

	flagFormat string
}

func (c *cmdUpdateList) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "list"
	cmd.Short = "List the updates"
	cmd.Long = `Description:
  List the updates
`

	cmd.Flags().StringVar(&c.flagFilterUpstreamChannel, "upstream-channel", "", "Show only updates of this upstream channel, for example stable")
	cmd.Flags().StringVar(&c.flagFilterChannel, "channel", "", "Show only updates of this update channel")
	cmd.Flags().StringVar(&c.flagFilterOrigin, "origin", "", "Show only updates of this origin, for example linuxcontainers.org")
	cmd.Flags().StringVar(&c.flagFilterStatus, "status", "", "Show only updates with this status (unknown|pending|ready)")

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "table", validate.FormatFlagUsage)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdUpdateList) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return validate.FormatFlag(cmd.Flag("format").Value.String())
}

func (c *cmdUpdateList) run(cmd *cobra.Command, args []string) error {
	var filter api.UpdateFilter

	if c.flagFilterUpstreamChannel != "" {
		filter.UpstreamChannel = new(c.flagFilterUpstreamChannel)
	}

	if c.flagFilterChannel != "" {
		filter.Channel = new(c.flagFilterChannel)
	}

	if c.flagFilterOrigin != "" {
		filter.Origin = new(c.flagFilterOrigin)
	}

	if c.flagFilterStatus != "" {
		var status api.UpdateStatus
		err := status.UnmarshalText([]byte(c.flagFilterStatus))
		if err != nil {
			return fmt.Errorf("Invalid value for status: %v", err)
		}

		filter.Status = &status
	}

	updates, err := c.ocClient.GetWithFilterUpdates(cmd.Context(), filter)
	if err != nil {
		return err
	}

	// Render the table.
	header := []string{"UUID", "Origin", "Channels", "Upstream Channels", "Version", "Published At", "Severity", "Status"}
	data := [][]string{}

	for _, update := range updates {
		data = append(data, []string{update.UUID.String(), update.Origin, strings.Join(update.Channels, ", "), strings.Join(update.UpstreamChannels, ", "), update.Version, update.PublishedAt.Truncate(time.Second).String(), update.Severity.String(), update.Status.String()})
	}

	sort.ColumnsSort(data, []sort.ColumnSorter{
		{
			Index:   3, // Version
			Reverse: true,
			Less:    sort.NaturalLess,
		},
		{
			Index: 1, // Origin
			Less:  sort.NaturalLess,
		},
		{
			Index: 0, // UUID
			Less:  sort.StringLess,
		},
	})

	return render.Table(cmd.OutOrStdout(), c.flagFormat, header, data, updates)
}

// Show update.
type cmdUpdateShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdUpdateShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show <uuid>"
	cmd.Short = "Show an update"
	cmd.Long = `Description:
  Show an update
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "", `Format (json|yaml)`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdUpdateShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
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

func (c *cmdUpdateShow) run(cmd *cobra.Command, args []string) error {
	id := args[0]

	update, err := c.ocClient.GetUpdate(cmd.Context(), id)
	if err != nil {
		return err
	}

	switch c.flagFormat {
	case "json":
		enc := json.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent("", "  ")
		err = enc.Encode(update)
		if err != nil {
			return err
		}

	case "yaml":
		enc := yaml.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent(2)
		err = enc.Encode(update)
		if err != nil {
			return err
		}

	default:
		updateFiles, err := c.ocClient.GetUpdateFiles(cmd.Context(), id)
		if err != nil {
			return err
		}

		fmt.Printf("UUID: %s\n", update.UUID.String())
		fmt.Printf("Origin: %s\n", update.Origin)
		fmt.Printf("Channels: %s\n", strings.Join(update.Channels, ", "))
		fmt.Printf("Upstream Channels: %s\n", strings.Join(update.UpstreamChannels, ", "))
		fmt.Printf("Version: %s\n", update.Version)
		fmt.Printf("Published At: %s\n", update.PublishedAt.Truncate(time.Second).String())
		fmt.Printf("Severity: %s\n", update.Severity.String())
		fmt.Printf("Status: %s\n", update.Status.String())
		fmt.Println("Files:")

		for _, updateFile := range updateFiles {
			fmt.Printf("- %s (%s)\n", updateFile.Filename, humanize.Bytes(uint64(updateFile.Size)))
		}
	}

	return nil
}

// Changelog update.
type cmdUpdateChangelog struct {
	ocClient *client.OperationsCenterClient

	flagArchitecture string
	flagChannel      string
	flagUpstream     bool
}

func (c *cmdUpdateChangelog) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "changelog <uuid>"
	cmd.Short = "Show the changelog of an update"
	cmd.Long = `Description:
  Show the changelog of an update

  Shows the changes from the previous update in the channel to this update.
`

	cmd.Flags().StringVar(&c.flagArchitecture, "architecture", string(images.UpdateFileArchitecture64BitX86), "Architecture of the changelog (x86_64|aarch64)")
	cmd.Flags().StringVar(&c.flagChannel, "channel", "stable", "Channel of the changelog")
	cmd.Flags().BoolVar(&c.flagUpstream, "upstream", false, "Use an upstream channel of the update source instead of an update channel")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdUpdateChangelog) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdUpdateChangelog) run(cmd *cobra.Command, args []string) error {
	id := args[0]

	changelog, err := c.ocClient.GetUpdateChangelog(cmd.Context(), id, c.flagChannel, c.flagUpstream, c.flagArchitecture)
	if err != nil {
		return err
	}

	changelogYAML, err := yaml.Marshal(changelog)
	if err != nil {
		return err
	}

	fmt.Printf("Changelog:\n%s\n", render.Indent(4, string(changelogYAML)))

	return nil
}

// Add update.
type cmdUpdateAdd struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdUpdateAdd) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "add <archive-file>"
	cmd.Short = "Upload an update"
	cmd.Long = `Description:
  Upload an update

  Uploads an update for an air-gapped environment. The archive is a tar file
  with the file update.sjson and a directory for each architecture with the
  update files. Operations Center checks the signature and the checksums, and
  assigns the update to the default update channel.

  To create such an archive from another Operations Center, use
  "operations-center provisioning update export".
`
	cmd.Example = `  operations-center provisioning update add update.tar`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdUpdateAdd) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdUpdateAdd) run(cmd *cobra.Command, args []string) error {
	filename := args[0]

	f, err := os.Open(filename)
	if err != nil {
		return fmt.Errorf("Failed to open %q: %w", filename, err)
	}

	defer f.Close()

	err = c.ocClient.CreateUpdate(cmd.Context(), f)
	if err != nil {
		return fmt.Errorf("Failed to create update from %q: %w", filename, err)
	}

	return nil
}

// Download update.
type cmdUpdateDownload struct {
	ocClient *client.OperationsCenterClient

	flagChannels []string
}

func (c *cmdUpdateDownload) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "download <version>"
	cmd.Short = "Download an update with a specific version"
	cmd.Long = `Description:
  Download an update with a specific version

  Downloads the update from the update source, even if the update source no
  longer lists the version. The command returns after the download is done.

  The update filter filter_expression does not apply to this download. The
  file filter file_filter_expression still applies.

  Without --channel, Operations Center assigns the update to the channel in
  the updates_default_channel update setting. A refresh keeps only the newest
  updates of each channel and the updates that a server uses. Assign an older
  version to a separate channel to keep it.
`
	cmd.Example = `  operations-center provisioning update download 202610272234 --channel legacy`

	cmd.Flags().StringSliceVar(&c.flagChannels, "channel", []string{}, "Update channel of the update. Can be repeated")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdUpdateDownload) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdUpdateDownload) run(cmd *cobra.Command, args []string) error {
	version := args[0]

	err := c.ocClient.DownloadUpdate(cmd.Context(), api.UpdateDownloadPost{
		Version:  version,
		Channels: c.flagChannels,
	})
	if err != nil {
		return fmt.Errorf("Failed to download update %q: %w", version, err)
	}

	return nil
}

// Export update.
type cmdUpdateExport struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdUpdateExport) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "export <uuid> <archive-file>"
	cmd.Short = "Export an update"
	cmd.Long = `Description:
  Export an update

  Writes the update to a tar file. The archive contains the file update.sjson
  and the update files. Use "operations-center provisioning update add" to
  upload the archive to another Operations Center. Both Operations Center
  instances need the same signature_verification_root_ca update setting.
`
	cmd.Example = `  operations-center provisioning update export <uuid> update.tar`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdUpdateExport) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	return nil
}

func (c *cmdUpdateExport) run(cmd *cobra.Command, args []string) (err error) {
	id := args[0]
	targetFilename := args[1]

	archive, err := c.ocClient.GetUpdateArchive(cmd.Context(), id)
	if err != nil {
		return fmt.Errorf("Failed to export update %q: %w", id, err)
	}

	defer archive.Close()

	targetFile, err := os.OpenFile(targetFilename, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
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

	quiet, _ := cmd.Flags().GetBool("quiet")
	format := fmt.Sprintf("Exporting update %s: %%s", id)

	progress, writer := render.ProgressWriter(targetFile, format, quiet)

	size, err := iox.SafeCopy(writer, archive)
	if err != nil {
		return fmt.Errorf("Failed to export update %q: %w", id, err)
	}

	progress.Done(fmt.Sprintf("Successfully written %s to %q ", units.GetByteSizeString(size, 2), targetFilename))

	return nil
}

// Assign Channels to update.
type cmdUpdateAssignChannels struct {
	ocClient *client.OperationsCenterClient

	flagChannels []string
}

func (c *cmdUpdateAssignChannels) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "assign-channels <uuid>"
	cmd.Short = "Assign channels to an update"
	cmd.Long = `Description:
  Assign channels to an update

  The update leaves all channels that are not named.
`
	cmd.Example = `  operations-center provisioning update assign-channels <uuid> --channel stable --channel testing`

	cmd.Flags().StringSliceVar(&c.flagChannels, "channel", []string{}, "Update channel of the update. Can be repeated")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdUpdateAssignChannels) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdUpdateAssignChannels) run(cmd *cobra.Command, args []string) error {
	id := args[0]

	err := c.ocClient.UpdateUpdate(cmd.Context(), id, api.UpdatePut{
		Channels: c.flagChannels,
	})
	if err != nil {
		return fmt.Errorf("Failed to assign channels to update: %w", err)
	}

	return nil
}

// Cleanup updates.
type cmdUpdateCleanup struct {
	ocClient *client.OperationsCenterClient

	flagForce bool
}

func (c *cmdUpdateCleanup) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "cleanup"
	cmd.Short = "Clean up updates"
	cmd.Long = `Description:
  Clean up updates

  Removes updates and their files from Operations Center, without asking.
  The cleanup keeps protected updates. An update is protected if a server uses
  its version or if it was uploaded. A server uses the versions of its
  operating system and its applications. It also uses the operating system
  version that is staged for the next reboot.

  The cleanup also keeps updates that are pending for at most 24 hours, because
  their download might still be in progress.

  With --force, the cleanup removes all updates, including the protected and
  pending ones. Use it only if the disk is full and the default cleanup fails.
  Run "operations-center provisioning update refresh" afterwards to download
  the updates again.
`

	cmd.Flags().BoolVar(&c.flagForce, "force", false, "Remove all updates, including the protected and pending ones")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdUpdateCleanup) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return nil
}

func (c *cmdUpdateCleanup) run(cmd *cobra.Command, args []string) error {
	cleanup := c.ocClient.CleanupUpdates
	if c.flagForce {
		cleanup = c.ocClient.CleanupAllUpdates
	}

	err := cleanup(cmd.Context())
	if err != nil {
		return fmt.Errorf("Failed to cleanup updates: %w", err)
	}

	return nil
}

// Refresh updates.
type cmdUpdateRefresh struct {
	ocClient *client.OperationsCenterClient

	flagWait bool
}

func (c *cmdUpdateRefresh) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "refresh"
	cmd.Short = "Check the update source now"
	cmd.Long = `Description:
  Check the update source now

  Downloads new updates and removes old updates. Operations Center also does
  this every hour.
`

	cmd.Flags().BoolVar(&c.flagWait, "wait", false, "Wait until the refresh is done")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdUpdateRefresh) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return nil
}

func (c *cmdUpdateRefresh) run(cmd *cobra.Command, args []string) error {
	err := c.ocClient.RefreshUpdates(cmd.Context(), c.flagWait)
	if err != nil {
		return fmt.Errorf("Failed to refresh updates: %w", err)
	}

	return nil
}

// File sub-command.
type cmdUpdateFiles struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdUpdateFiles) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "file"
	cmd.Short = "Read the files of an update"
	cmd.Long = `Description:
  Read the files of an update
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// List
	updateFileListCmd := cmdUpdateFileList{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(updateFileListCmd.Command())

	// Show
	updateFileShowCmd := cmdUpdateFileShow{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(updateFileShowCmd.Command())

	// Get
	updateFileGetCmd := cmdUpdateFileGet{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(updateFileGetCmd.Command())

	return cmd
}

// List updateFiles.
type cmdUpdateFileList struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdUpdateFileList) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "list <uuid>"
	cmd.Short = "List the files of an update"
	cmd.Long = `Description:
  List the files of an update
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "table", validate.FormatFlagUsage)
	cmd.PreRunE = func(cmd *cobra.Command, _ []string) error {
		return validate.FormatFlag(cmd.Flag("format").Value.String())
	}

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdUpdateFileList) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdUpdateFileList) run(cmd *cobra.Command, args []string) error {
	id := args[0]

	updateFiles, err := c.ocClient.GetUpdateFiles(cmd.Context(), id)
	if err != nil {
		return err
	}

	// Render the table.
	header := []string{"Filename", "Size", "SHA256", "Component", "Type", "Architecture"}
	data := [][]string{}

	for _, updateFile := range updateFiles {
		data = append(data, []string{updateFile.Filename, humanize.Bytes(uint64(updateFile.Size)), updateFile.Sha256[:min(len(updateFile.Sha256), 12)], updateFile.Component.String(), updateFile.Type.String(), updateFile.Architecture.String()})
	}

	sort.ColumnsNaturally(data)

	return render.Table(cmd.OutOrStdout(), c.flagFormat, header, data, updateFiles)
}

// Show updateFile.
type cmdUpdateFileShow struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdUpdateFileShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show <uuid> <filename>"
	cmd.Short = "Show an update file"
	cmd.Long = `Description:
  Show an update file
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.Run

	return cmd
}

func (c *cmdUpdateFileShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	return nil
}

func (c *cmdUpdateFileShow) Run(cmd *cobra.Command, args []string) error {
	id := args[0]
	filename := args[1]

	updateFiles, err := c.ocClient.GetUpdateFiles(cmd.Context(), id)
	if err != nil {
		return err
	}

	var updateFile api.UpdateFile
	var found bool

	for _, updateFile = range updateFiles {
		if updateFile.Filename == filename {
			found = true
			break
		}
	}

	if !found {
		return fmt.Errorf("File %q for Update %q not found", filename, id)
	}

	fmt.Printf("Filename: %s\n", updateFile.Filename)
	fmt.Printf("Size: %s\n", humanize.Bytes(uint64(updateFile.Size)))
	fmt.Printf("SHA256: %s\n", updateFile.Sha256)
	fmt.Printf("Component: %s\n", updateFile.Component)
	fmt.Printf("Type: %s\n", updateFile.Type)
	fmt.Printf("Architecture: %s\n", updateFile.Architecture.String())

	return nil
}

// Get updateFile.
type cmdUpdateFileGet struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdUpdateFileGet) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "get <uuid> <source-filename> <target-file>"
	cmd.Short = "Download an update file"
	cmd.Long = `Description:
  Download an update file

  Writes the update file <source-filename> to <target-file>. The target file
  must not exist. Get the file names with
  "operations-center provisioning update file list".
`
	cmd.Example = `  operations-center provisioning update file get <uuid> x86_64/incus.raw.gz incus.raw.gz`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdUpdateFileGet) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 3, 3)
	if exit {
		return err
	}

	return nil
}

func (c *cmdUpdateFileGet) run(cmd *cobra.Command, args []string) error {
	id := args[0]
	sourceFilename := args[1]
	targetFilename := args[2]

	updateFiles, err := c.ocClient.GetUpdateFiles(cmd.Context(), id)
	if err != nil {
		return err
	}

	var updateFile api.UpdateFile
	var found bool

	for _, updateFile = range updateFiles {
		if updateFile.Filename == sourceFilename {
			found = true
			break
		}
	}

	if !found {
		return fmt.Errorf("File %q for Update %q not found", sourceFilename, id)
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

	imageReader, err := c.ocClient.GetUpdatesFile(cmd.Context(), id, sourceFilename)
	if err != nil {
		return err
	}

	defer imageReader.Close()

	quiet, _ := cmd.Flags().GetBool("quiet")
	format := fmt.Sprintf("Fetching file %q for update %s: %%s", sourceFilename, id)

	progress, writer := render.ProgressWriter(targetFile, format, quiet)

	size, err := iox.SafeCopy(writer, imageReader)
	if err != nil {
		return err
	}

	progress.Done(fmt.Sprintf("Successfully written %s to %q ", units.GetByteSizeString(size, 2), targetFilename))

	return nil
}

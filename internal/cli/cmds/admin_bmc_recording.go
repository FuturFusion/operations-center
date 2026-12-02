package cmds

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lxc/incus/v7/shared/units"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v4"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/util/iox"
	"github.com/FuturFusion/operations-center/internal/util/render"
	"github.com/FuturFusion/operations-center/shared/api"
)

const bmcRecordingIncompleteNote = `Note: An incomplete BMC recording can not be completed. To get a complete recording, deploy the server again with "server deploy --record-bmc".`

type cmdAdminBMCRecording struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdAdminBMCRecording) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "bmc-recording"
	cmd.Short = "Manage recordings of the BMC traffic of server deployments"
	cmd.Long = `Description:
  Manage recordings of the BMC traffic of server deployments

  A recording is made for a deployment started with "server deploy --record-bmc".
  The commands are internal and can change at any time.

  Limitations:
  - A recording is stored on one cluster member only, which is the leader at
    the start of the deployment. The commands work through every member, but
    the member that stores the recording must be reachable.
  - In a cluster, a leader change or a restart of the leader makes a running
    recording incomplete. The deployment continues without it. A restart of
    the background tasks of the leader has the same effect. Deploy the server
    again to get a complete recording. Also do this if no recording is listed.
  - Incomplete recordings are removed 1 day and complete ones 7 days after
    their start. Each member keeps at most 5 recordings per server.
  - Recordings are not moved to other members. Download them before you remove
    a member from the cluster. If the removal is forced or the member can not
    be reached, the recordings stay on the disk of the removed member.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	listCmd := cmdAdminBMCRecordingList{ocClient: c.ocClient}
	cmd.AddCommand(listCmd.Command())

	showCmd := cmdAdminBMCRecordingShow{ocClient: c.ocClient}
	cmd.AddCommand(showCmd.Command())

	downloadCmd := cmdAdminBMCRecordingDownload{ocClient: c.ocClient}
	cmd.AddCommand(downloadCmd.Command())

	deleteCmd := cmdAdminBMCRecordingDelete{ocClient: c.ocClient}
	cmd.AddCommand(deleteCmd.Command())

	return cmd
}

type cmdAdminBMCRecordingList struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdAdminBMCRecordingList) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "list <server>"
	cmd.Short = "List the BMC recordings of a server"
	cmd.Long = `Description:
  List the BMC recordings of a server on all cluster members, the newest
  first. Members that can not be reached are reported.
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "table", `Format (csv|json|table|yaml|compact), use suffix ",noheader" to disable headers and ",header" to enable if demanded, e.g. csv,header`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdAdminBMCRecordingList) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return validate.FormatFlag(cmd.Flag("format").Value.String())
}

func (c *cmdAdminBMCRecordingList) run(cmd *cobra.Command, args []string) error {
	recordings, err := c.ocClient.GetServerBMCRecordings(cmd.Context(), args[0])
	if err != nil {
		return err
	}

	manifests := recordings.Recordings
	incomplete := false

	header := []string{"ID", "Started", "Finished", "Final State", "Status", "Reason", "Member", "Exchanges", "Bytes"}
	data := make([][]string, 0, len(manifests))

	for _, manifest := range manifests {
		finished := ""
		if !manifest.FinishedAt.IsZero() {
			finished = manifest.FinishedAt.Truncate(time.Second).String()
		}

		incomplete = incomplete || manifest.Status == api.BMCRecordingStatusIncomplete

		data = append(data, []string{
			manifest.RecordingID,
			manifest.StartedAt.Truncate(time.Second).String(),
			finished,
			manifest.FinalState.String(),
			string(manifest.Status),
			manifest.IncompleteReason,
			manifest.Member,
			strconv.FormatInt(manifest.Exchanges, 10),
			units.GetByteSizeString(manifest.Bytes, 2),
		})
	}

	err = render.Table(cmd.OutOrStdout(), c.flagFormat, header, data, manifests)
	if err != nil {
		return err
	}

	if len(recordings.UnavailableMembers) > 0 {
		cmd.PrintErrf("Warning: These cluster members could not be asked, so recordings can be missing: %s\n", strings.Join(recordings.UnavailableMembers, ", "))
	}

	if incomplete {
		cmd.PrintErrln(bmcRecordingIncompleteNote)
	}

	return nil
}

type cmdAdminBMCRecordingShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdAdminBMCRecordingShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show <server> <id>"
	cmd.Short = "Show the manifest of a BMC recording"
	cmd.Long = `Description:
  Show the manifest of a BMC recording.
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "yaml", `Format (json|yaml)`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdAdminBMCRecordingShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	if !slices.Contains([]string{"json", "yaml"}, c.flagFormat) {
		return fmt.Errorf(`Invalid value for flag "--format": %q`, c.flagFormat)
	}

	return nil
}

func (c *cmdAdminBMCRecordingShow) run(cmd *cobra.Command, args []string) error {
	manifest, err := c.ocClient.GetServerBMCRecording(cmd.Context(), args[0], args[1])
	if err != nil {
		return err
	}

	if manifest.Status == api.BMCRecordingStatusIncomplete {
		cmd.PrintErrln(bmcRecordingIncompleteNote)
	}

	if c.flagFormat == "json" {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")

		return enc.Encode(manifest)
	}

	enc := yaml.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent(2)

	err = enc.Encode(manifest)
	if err != nil {
		return err
	}

	return enc.Close()
}

type cmdAdminBMCRecordingDownload struct {
	ocClient *client.OperationsCenterClient

	flagOutput    string
	flagAnonymize bool
	flagForce     bool
}

func (c *cmdAdminBMCRecordingDownload) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "download <server> <id>"
	cmd.Short = "Download a BMC recording as zip archive"
	cmd.Long = `Description:
  Download a BMC recording as zip archive.

  The archive is written to "<server>-<id>.zip" in the working directory,
  unless --output is given. With --anonymize, the default is
  "<server>-<id>-anonymized.zip". An existing file is only replaced with
  --force.

  With --anonymize, Operations Center replaces the identifying values of the
  server, the BMC and Operations Center itself with placeholders. This
  includes the serial numbers, the service tags, the asset tags, the SKU, the
  system UUID, the host names, the MAC addresses and the IP addresses. Check
  the archive before it is published.
`

	cmd.Flags().StringVarP(&c.flagOutput, "output", "o", "", "Target file of the zip archive")
	cmd.Flags().BoolVar(&c.flagAnonymize, "anonymize", false, "Replace the identifying values in the recording with placeholders")
	cmd.Flags().BoolVar(&c.flagForce, "force", false, "Replace an existing target file")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdAdminBMCRecordingDownload) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	return nil
}

func (c *cmdAdminBMCRecordingDownload) run(cmd *cobra.Command, args []string) error {
	name := args[0]
	id := args[1]

	targetFilename := c.targetFilename(name, id)

	getArchive := c.ocClient.GetServerBMCRecordingArchive
	if c.flagAnonymize {
		getArchive = c.ocClient.GetAnonymizedServerBMCRecordingArchive
	}

	archiveReader, err := getArchive(cmd.Context(), name, id)
	if err != nil {
		return err
	}

	defer archiveReader.Close()

	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if c.flagForce {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}

	targetFile, err := os.OpenFile(targetFilename, flags, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("Target file %q already exists, use --force to replace it", targetFilename)
	}

	if err != nil {
		return err
	}

	quiet, _ := cmd.Flags().GetBool("quiet")
	format := fmt.Sprintf("Fetching BMC recording %q of server %q: %%s", id, name)

	progress, writer := render.ProgressWriter(targetFile, format, quiet)

	size, err := iox.SafeCopy(writer, archiveReader)
	err = errors.Join(err, targetFile.Close())
	if err != nil {
		// A partial archive is of no use and blocks the next try without --force.
		_ = os.Remove(targetFilename)
		return err
	}

	progress.Done(fmt.Sprintf("Successfully written %s to %q", units.GetByteSizeString(size, 2), targetFilename))

	if bmcRecordingArchiveStatus(targetFilename) == api.BMCRecordingStatusIncomplete {
		cmd.PrintErrln(bmcRecordingIncompleteNote)
	}

	return nil
}

// bmcRecordingArchiveStatus returns the status from the manifest in the
// archive, empty if it can not be read. The status is only used for a note.
func bmcRecordingArchiveStatus(filename string) api.BMCRecordingStatus {
	archive, err := zip.OpenReader(filename)
	if err != nil {
		return ""
	}

	defer func() { _ = archive.Close() }()

	f, err := archive.Open("manifest.json")
	if err != nil {
		return ""
	}

	defer func() { _ = f.Close() }()

	var manifest api.BMCRecordingManifest

	err = json.NewDecoder(f).Decode(&manifest)
	if err != nil {
		return ""
	}

	return manifest.Status
}

func (c *cmdAdminBMCRecordingDownload) targetFilename(name string, id string) string {
	if c.flagOutput != "" {
		return c.flagOutput
	}

	// A raw and an anonymized export of the same recording must not collide.
	if c.flagAnonymize {
		return fmt.Sprintf("%s-%s-anonymized.zip", name, id)
	}

	return fmt.Sprintf("%s-%s.zip", name, id)
}

type cmdAdminBMCRecordingDelete struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdAdminBMCRecordingDelete) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "delete <server> <id>"
	cmd.Short = "Delete a BMC recording"
	cmd.Long = `Description:
  Delete a BMC recording. A recording that is still in progress can not be
  deleted.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdAdminBMCRecordingDelete) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	return nil
}

func (c *cmdAdminBMCRecordingDelete) run(cmd *cobra.Command, args []string) error {
	return c.ocClient.DeleteServerBMCRecording(cmd.Context(), args[0], args[1])
}

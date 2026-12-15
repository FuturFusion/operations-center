package provisioning

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/lxc/incus/v7/shared/units"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v4"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/util/file"
	"github.com/FuturFusion/operations-center/internal/util/iox"
	"github.com/FuturFusion/operations-center/internal/util/render"
	"github.com/FuturFusion/operations-center/internal/util/sort"
)

type cmdClusterArtifact struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdClusterArtifact) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "artifact"
	cmd.Short = "Read the artifacts of a cluster"
	cmd.Long = `Description:
  Read the artifacts of a cluster

  A cluster artifact is a set of files that Operations Center creates for a
  cluster, for example the OpenTofu configuration "terraform-configuration".
  The files can contain sensitive data.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// List
	clusterArtifactListCmd := cmdClusterArtifactList{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(clusterArtifactListCmd.Command())

	// Show
	clusterArtifactShowCmd := cmdClusterArtifactShow{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(clusterArtifactShowCmd.Command())

	// Get Archive
	clusterArtifactArchiveCmd := cmdClusterArtifactGetArchive{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(clusterArtifactArchiveCmd.Command())

	// Get File
	clusterArtifactFileCmd := cmdClusterArtifactGetFile{
		ocClient: c.ocClient,
	}

	cmd.AddCommand(clusterArtifactFileCmd.Command())

	return cmd
}

// List cluster artifacts.
type cmdClusterArtifactList struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdClusterArtifactList) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "list <cluster-name>"
	cmd.Short = "List the artifacts of a cluster"
	cmd.Long = `Description:
  List the artifacts of a cluster
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "table", validate.FormatFlagUsage)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterArtifactList) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return validate.FormatFlag(cmd.Flag("format").Value.String())
}

func (c *cmdClusterArtifactList) run(cmd *cobra.Command, args []string) error {
	clusterName := args[0]

	clusterArtifacts, err := c.ocClient.GetClusterArtifacts(cmd.Context(), clusterName)
	if err != nil {
		return err
	}

	// Render the table.
	header := []string{"Name", "Cluster", "Description", "Last Updated"}
	data := [][]string{}

	for _, artifact := range clusterArtifacts {
		data = append(data, []string{artifact.Name, artifact.Cluster, artifact.Description, artifact.LastUpdated.Truncate(time.Second).String()})
	}

	sort.ColumnsNaturally(data)

	return render.Table(cmd.OutOrStdout(), c.flagFormat, header, data, clusterArtifacts)
}

// Show cluster artifact.
type cmdClusterArtifactShow struct {
	ocClient *client.OperationsCenterClient

	flagFormat string
}

func (c *cmdClusterArtifactShow) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "show <cluster-name> <artifact>"
	cmd.Short = "Show a cluster artifact"
	cmd.Long = `Description:
  Show a cluster artifact

  Shows the fields and the files of an artifact.
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "", `Format (json|yaml)`)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterArtifactShow) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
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

func (c *cmdClusterArtifactShow) run(cmd *cobra.Command, args []string) error {
	clusterName := args[0]
	artifactName := args[1]

	clusterArtifact, err := c.ocClient.GetClusterArtifact(cmd.Context(), clusterName, artifactName)
	if err != nil {
		return err
	}

	switch c.flagFormat {
	case "json":
		enc := json.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent("", "  ")
		err = enc.Encode(clusterArtifact)
		if err != nil {
			return err
		}

	case "yaml":
		enc := yaml.NewEncoder(c.Command().OutOrStdout())
		enc.SetIndent(2)
		err = enc.Encode(clusterArtifact)
		if err != nil {
			return err
		}

	default:
		fmt.Printf("Name: %s\n", clusterArtifact.Name)
		fmt.Printf("Cluster: %s\n", clusterArtifact.Cluster)
		fmt.Printf("Description: %s\n", clusterArtifact.Description)

		fmt.Printf("Properties:\n")
		header := []string{"Key", "Value"}
		data := [][]string{}

		for key, value := range clusterArtifact.Properties {
			data = append(data, []string{key, value})
		}

		if len(data) > 0 {
			sort.ColumnsNaturally(data)

			renderErr := render.Table(cmd.OutOrStdout(), "compact", header, data, nil)
			if renderErr != nil {
				err = renderErr
			}
		}

		fmt.Printf("Files:\n")
		header = []string{"Filename", "Mimetype", "Size"}
		data = [][]string{}

		for _, f := range clusterArtifact.Files {
			data = append(data, []string{f.Name, f.MimeType, units.GetByteSizeString(f.Size, 2)})
		}

		if len(data) > 0 {
			sort.ColumnsNaturally(data)

			renderErr := render.Table(cmd.OutOrStdout(), "compact", header, data, nil)
			if err != nil {
				err = errors.Join(err, renderErr)
			}
		}

		fmt.Printf("Last Updated: %s\n", clusterArtifact.LastUpdated.Truncate(time.Second).String())
	}

	return err
}

// Get cluster artifact archive.
type cmdClusterArtifactGetArchive struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdClusterArtifactGetArchive) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "archive <cluster-name> <artifact> <target-file>"
	cmd.Short = "Download a cluster artifact as ZIP file"
	cmd.Long = `Description:
  Download a cluster artifact as ZIP file

  Writes all files of the artifact to <target-file> as a ZIP file. The target
  file must not exist.
`
	cmd.Example = `  operations-center provisioning cluster artifact archive cluster1 terraform-configuration tf.zip`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterArtifactGetArchive) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 3, 3)
	if exit {
		return err
	}

	return nil
}

func (c *cmdClusterArtifactGetArchive) run(cmd *cobra.Command, args []string) error {
	clusterName := args[0]
	artifactName := args[1]
	targetFilename := args[2]

	if file.PathExists(targetFilename) {
		return fmt.Errorf("target file %q already exists", targetFilename)
	}

	targetFile, err := os.OpenFile(targetFilename, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}

	defer targetFile.Close()

	archiveReader, err := c.ocClient.GetClusterArtifactArchive(cmd.Context(), clusterName, artifactName, "zip")
	if err != nil {
		return err
	}

	defer archiveReader.Close()

	quiet, _ := cmd.Flags().GetBool("quiet")
	format := fmt.Sprintf("Fetching artifact %q archive for cluster %q: %%s", artifactName, clusterName)

	progress, writer := render.ProgressWriter(targetFile, format, quiet)

	size, err := iox.SafeCopy(writer, archiveReader)
	if err != nil {
		return err
	}

	progress.Done(fmt.Sprintf("Successfully written %s to %q ", units.GetByteSizeString(size, 2), targetFilename))

	return nil
}

// Get cluster artifact file.
type cmdClusterArtifactGetFile struct {
	ocClient *client.OperationsCenterClient
}

func (c *cmdClusterArtifactGetFile) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "file <cluster-name> <artifact> <filename> <target-file>"
	cmd.Short = "Download a file of a cluster artifact"
	cmd.Long = `Description:
  Download a file of a cluster artifact

  Writes the file to <target-file>. The target file must not exist. Get the
  file names with "operations-center provisioning cluster artifact show".
`
	cmd.Example = `  operations-center provisioning cluster artifact file cluster1 terraform-configuration providers.tf providers.tf`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdClusterArtifactGetFile) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 4, 4)
	if exit {
		return err
	}

	return nil
}

func (c *cmdClusterArtifactGetFile) run(cmd *cobra.Command, args []string) error {
	clusterName := args[0]
	artifactName := args[1]
	filename := args[2]
	targetFilename := args[3]

	if file.PathExists(targetFilename) {
		return fmt.Errorf("target file %q already exists", targetFilename)
	}

	targetFile, err := os.OpenFile(targetFilename, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}

	defer targetFile.Close()

	fileReader, err := c.ocClient.GetClusterArtifactFile(cmd.Context(), clusterName, artifactName, filename)
	if err != nil {
		return err
	}

	defer fileReader.Close()

	quiet, _ := cmd.Flags().GetBool("quiet")
	format := fmt.Sprintf("Fetching file %q for artifact %q of cluster %q: %%s", filename, artifactName, clusterName)

	progress, writer := render.ProgressWriter(targetFile, format, quiet)

	size, err := iox.SafeCopy(writer, fileReader)
	if err != nil {
		return err
	}

	progress.Done(fmt.Sprintf("Successfully written %s to %q ", units.GetByteSizeString(size, 2), targetFilename))

	return nil
}

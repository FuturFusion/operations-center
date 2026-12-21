package cmds

import (
	"archive/zip"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/lxc/incus/v7/shared/units"
	"github.com/spf13/cobra"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/util/file"
	"github.com/FuturFusion/operations-center/internal/util/iox"
	"github.com/FuturFusion/operations-center/internal/util/render"
	"github.com/FuturFusion/operations-center/shared/api"
)

type CmdSupportBundle struct {
	OCClient *client.OperationsCenterClient
}

func (c *CmdSupportBundle) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "support-bundle"
	cmd.Short = "Create support bundles"
	cmd.Long = `Description:
  Create support bundles

  A support bundle is a zip archive with diagnostic data of a cluster, a
  project, an instance or a server. It contains the records of Operations
  Center, the configuration and the state from Incus and Hypervisor OS, and
  the journal and the logs of the servers.

  Operations Center replaces the secrets in the configuration with
  [REDACTED]. It does not change the logs. Review a support bundle before you
  share it.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	subcommands := []cmdSupportBundleCreate{
		{
			ocClient: c.OCClient,
			use:      "cluster <cluster>",
			short:    "Create a support bundle for a cluster",
			content:  "The bundle contains the data of the cluster and of all its servers.",
			args:     1,
			request: func(c *cmdSupportBundleCreate, args []string) api.SupportBundlePost {
				return api.SupportBundlePost{Type: api.SupportBundleTypeCluster, Cluster: args[0]}
			},
		},
		{
			ocClient: c.OCClient,
			use:      "project <cluster> <project>",
			short:    "Create a support bundle for a project of a cluster",
			content:  "The bundle contains the resources of the project and the data of the\n  servers that host its instances.",
			args:     2,
			request: func(c *cmdSupportBundleCreate, args []string) api.SupportBundlePost {
				return api.SupportBundlePost{Type: api.SupportBundleTypeProject, Cluster: args[0], Project: args[1]}
			},
		},
		{
			ocClient:    c.OCClient,
			use:         "instance <cluster> <instance>",
			short:       "Create a support bundle for an instance of a cluster",
			content:     "The bundle contains the instance and the data of the server that hosts it.",
			args:        2,
			withProject: true,
			request: func(c *cmdSupportBundleCreate, args []string) api.SupportBundlePost {
				return api.SupportBundlePost{Type: api.SupportBundleTypeInstance, Cluster: args[0], Project: c.flagProject, Name: args[1]}
			},
		},
		{
			ocClient: c.OCClient,
			use:      "server <server>",
			short:    "Create a support bundle for a server",
			content:  "The bundle contains the data of the server.",
			args:     1,
			request: func(c *cmdSupportBundleCreate, args []string) api.SupportBundlePost {
				return api.SupportBundlePost{Type: api.SupportBundleTypeServer, Server: args[0]}
			},
		},
	}

	for i := range subcommands {
		cmd.AddCommand(subcommands[i].Command())
	}

	return cmd
}

type cmdSupportBundleCreate struct {
	ocClient *client.OperationsCenterClient

	use         string
	short       string
	content     string
	args        int
	withProject bool
	request     func(c *cmdSupportBundleCreate, args []string) api.SupportBundlePost

	flagOutput  string
	flagProject string
}

func (c *cmdSupportBundleCreate) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = c.use
	cmd.Short = c.short
	cmd.Long = fmt.Sprintf(`Description:
  %s

  %s
  The collection can take several minutes. It stops after 10 minutes.

  The command writes the support bundle to the file given with --output. The
  file must not exist. Without --output, the command writes the support bundle
  to the current directory. The file name contains the resource and the time
  of creation.

  The command needs the can_debug entitlement.
`, c.short, c.content)

	cmd.Flags().StringVarP(&c.flagOutput, "output", "o", "", "File to write the support bundle to")
	if c.withProject {
		cmd.Flags().StringVar(&c.flagProject, "project", "default", "Project of the instance")
	}

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdSupportBundleCreate) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, c.args, c.args)
	if exit {
		return err
	}

	return nil
}

func (c *cmdSupportBundleCreate) run(cmd *cobra.Command, args []string) (err error) {
	if c.flagOutput != "" && file.PathExists(c.flagOutput) {
		return fmt.Errorf("target file %q already exists", c.flagOutput)
	}

	filename, bundleReader, err := c.ocClient.GetSupportBundle(cmd.Context(), c.request(c, args))
	if err != nil {
		return err
	}

	defer func() {
		closeErr := bundleReader.Close()
		if closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()

	targetFilename := c.flagOutput
	if targetFilename == "" {
		targetFilename = filepath.Base(filename)
	}

	if targetFilename == "" || targetFilename == "." || targetFilename == "/" {
		targetFilename = "support-bundle.zip"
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

	quiet, _ := cmd.Flags().GetBool("quiet")
	progress, writer := render.ProgressWriter(targetFile, "Fetching support bundle: %s", quiet)

	size, err := iox.SafeCopy(writer, bundleReader)
	if err != nil {
		return err
	}

	// A support bundle, which failed on the server while being streamed, is incomplete.
	_, err = zip.NewReader(targetFile, size)
	if err != nil {
		return fmt.Errorf("received support bundle is not a valid archive, it might have failed on the server: %w", err)
	}

	progress.Done(fmt.Sprintf("Successfully written %s to %q", units.GetByteSizeString(size, 2), targetFilename))

	return nil
}

package cmds

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	"github.com/lxc/incus/v7/shared/ask"
	localtls "github.com/lxc/incus/v7/shared/tls"
	"github.com/spf13/cobra"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	config "github.com/FuturFusion/operations-center/internal/config/cli"
	"github.com/FuturFusion/operations-center/internal/util/pathutil"
	"github.com/FuturFusion/operations-center/internal/util/render"
	"github.com/FuturFusion/operations-center/internal/util/sort"
)

type environment interface {
	UserConfigDir() (string, error)
}

type CmdRemote struct {
	Env environment
}

func (c *CmdRemote) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "remote"
	cmd.Short = "Manage the remotes of the client"
	cmd.Long = `Description:
  Manage the remotes of the client

  A remote is an Operations Center that the client connects to. The client
  sends each command to the default remote. The name "local" stands for the
  local Unix socket.
`

	// Workaround for subcommand usage errors. See: https://github.com/spf13/cobra/issues/706
	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	// Allow this sub-command to function even with pre-run checks failing.
	cmd.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		root := cmd
		for root.HasParent() {
			root = root.Parent()
		}

		err := root.PersistentPreRunE(root, args)
		if err != nil {
			cmd.PrintErrf("Warning: %v\n", err.Error())
		}

		return nil
	}

	// Add
	remoteAddCmd := cmdRemoteAdd{
		env:   c.Env,
		asker: new(ask.NewAsker(bufio.NewReader(cmd.InOrStdin()))),
	}

	cmd.AddCommand(remoteAddCmd.Command())

	// List
	remoteListCmd := cmdRemoteList{
		env: c.Env,
	}

	cmd.AddCommand(remoteListCmd.Command())

	// Remove
	remoteRemoveCmd := cmdRemoteRemove{
		env: c.Env,
	}

	cmd.AddCommand(remoteRemoveCmd.Command())

	// Switch
	remoteSwitchCmd := cmdRemoteSwitch{
		env: c.Env,
	}

	cmd.AddCommand(remoteSwitchCmd.Command())

	return cmd
}

type asker interface {
	AskBool(question string, defaultAnswer string) (bool, error)
}

// Add remote.
type cmdRemoteAdd struct {
	env   environment
	asker asker

	flagAuthType          string
	flagAcceptCertificate bool
}

func (c *cmdRemoteAdd) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "add <name> <url>"
	cmd.Short = "Add a remote"
	cmd.Long = `Description:
  Add a remote

  Adds an Operations Center as a remote. The URL must start with https://. The
  name "local" is reserved for the local Unix socket.

  The command shows the fingerprint of the server certificate and asks you to
  trust it. Compare it with the fingerprint of Operations Center.

  With --auth-type tls, the client authenticates with its client certificate.
  Operations Center must trust this certificate before you add the remote. With
  --auth-type oidc, the client logs in with OpenID Connect (OIDC). The command
  opens a web browser for the login.
`
	cmd.Example = `  operations-center remote add oc1 https://192.0.2.100:8443
  operations-center remote add oc1 https://oc.example.com:8443 --auth-type oidc`

	cmd.Flags().StringVar(&c.flagAuthType, "auth-type", "tls", "Authentication method of the client (tls|oidc)")
	cmd.Flags().BoolVar(&c.flagAcceptCertificate, "accept-certificate", false, "Trust the server certificate without asking")

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdRemoteAdd) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 2, 2)
	if exit {
		return err
	}

	name := args[0]
	addr := args[1]

	if name == "" {
		return fmt.Errorf(`Name of remote can not be empty`)
	}

	if name == "local" {
		return fmt.Errorf(`Name of remote can not be "local", since it is a reserved name for the local access through unix socket`)
	}

	if !pathutil.IsPathElement(name) {
		return fmt.Errorf(`Name of remote %q is invalid, it can not contain path separators and can not be "." or ".."`, name)
	}

	addrURL, err := url.Parse(addr)
	if err != nil {
		return fmt.Errorf(`Provided URL %q is not valid: %v`, addr, err)
	}

	if addrURL.Scheme != "https" {
		return fmt.Errorf(`Provided URL %q is not valid: protocol scheme needs to be https`, addr)
	}

	if config.AuthType(c.flagAuthType) != config.AuthTypeTLS && config.AuthType(c.flagAuthType) != config.AuthTypeOIDC {
		return fmt.Errorf(`Value for flag "--auth-type" needs to be %q or %q`, config.AuthTypeTLS, config.AuthTypeOIDC)
	}

	return nil
}

func (c *cmdRemoteAdd) run(cmd *cobra.Command, args []string) (err error) {
	name := args[0]
	remote := config.Remote{
		Addr:     args[1],
		AuthType: config.AuthType(c.flagAuthType),
	}

	cfg := config.Config{}

	configDir, err := c.env.UserConfigDir()
	if err != nil {
		return err
	}

	err = cfg.LoadConfig(configDir)
	if err != nil {
		return err
	}

	_, ok := cfg.Remotes[name]
	if ok {
		return fmt.Errorf(`Remote with name %q already exists`, name)
	}

	tokensFile := ""
	if remote.AuthType == config.AuthTypeOIDC {
		tokensFile = oidcTokensFile(configDir, name)

		// The remote does not exist yet. A file left from an earlier attempt
		// must not be used, because it might hold a different trust tuple or tokens.
		err = os.Remove(tokensFile)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("Failed to remove stale OIDC tokens file: %w", err)
		}

		defer func() {
			if err != nil {
				_ = os.Remove(tokensFile)
			}
		}()
	}

	err = c.checkRemoteConnectivity(cmd.Context(), tokensFile, &remote, cfg.CertInfo, c.flagAcceptCertificate)
	if err != nil {
		return err
	}

	if cfg.Remotes == nil {
		cfg.Remotes = map[string]config.Remote{}
	}

	cfg.Remotes[name] = remote

	err = cfg.SaveConfig()
	if err != nil {
		return fmt.Errorf(`Failed to update client config: %v`, err)
	}

	return nil
}

func (c *cmdRemoteAdd) checkRemoteConnectivity(ctx context.Context, tokensFile string, remote *config.Remote, clientCertInfo *localtls.CertInfo, acceptCertificate bool) error {
	// Setup an operations center client with the newly provided remote configuration.
	opts := []client.Option{}
	opts = append(opts, client.WithClientCertificate(clientCertInfo))

	if remote.ServerCert.Certificate != nil {
		opts = append(opts, client.WithTrustedServerCertificate(remote.ServerCert.Certificate))
	}

	if remote.AuthType == config.AuthTypeOIDC {
		opts = append(opts, client.WithOIDCTokensFile(tokensFile))
	}

	remoteOCClient, err := client.New(remote.Addr, opts...)
	if err != nil {
		return fmt.Errorf(`Failed to create client for new remote: %v`, err)
	}

	// Verify the servers certificate.
	serverCert, ok, err := remoteOCClient.IsServerTrusted(ctx, remote.ServerCert)
	if err != nil {
		return err
	}

	if !ok {
		if !acceptCertificate {
			// asker to verify fingerprint
			trustedCert, err := c.asker.AskBool(fmt.Sprintf("Server presented an untrusted TLS certificate with SHA256 fingerprint %s. Is this the correct fingerprint? (yes/no) [default=no]: ", localtls.CertFingerprint(serverCert.Certificate)), "no")
			if err != nil {
				return err
			}

			if !trustedCert {
				return fmt.Errorf("Aborting due to untrusted server TLS certificate")
			}
		}

		remote.ServerCert = serverCert

		// Recreate the client, with the just accepted server certificate.
		remoteOCClient, err = client.New(remote.Addr, append(opts, client.WithTrustedServerCertificate(remote.ServerCert.Certificate))...)
		if err != nil {
			return fmt.Errorf(`Failed to create client for new remote: %v`, err)
		}
	}

	// Verify the users credentials (TLS client cert or OIDC).
	serverInfo, err := remoteOCClient.GetAPIServerInfo(ctx)
	if err != nil {
		return fmt.Errorf("Failed to verify the credentials: %w", err)
	}

	if serverInfo.Auth != string(remote.AuthType) {
		return fmt.Errorf("Received authentication mismatch: got %q, expected %q. Ensure the server trusts the client fingerprint %q", serverInfo.Auth, remote.AuthType, clientCertInfo.Fingerprint())
	}

	return nil
}

// List remotes.
type cmdRemoteList struct {
	env environment

	flagFormat string
}

func (c *cmdRemoteList) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "list"
	cmd.Short = "List the remotes"
	cmd.Long = `Description:
  List the remotes

  The list always contains the remote "local" for the local Unix socket.
`

	cmd.Flags().StringVarP(&c.flagFormat, "format", "f", "table", validate.FormatFlagUsage)

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdRemoteList) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	return validate.FormatFlag(cmd.Flag("format").Value.String())
}

func (c *cmdRemoteList) run(cmd *cobra.Command, args []string) error {
	cfg := config.Config{}

	configDir, err := c.env.UserConfigDir()
	if err != nil {
		return err
	}

	err = cfg.LoadConfig(configDir)
	if err != nil {
		return err
	}

	// Render the table.
	header := []string{"Name", "Address", "Auth Type"}
	data := [][]string{}
	localName := "local"
	if cfg.DefaultRemote == "" {
		localName = "local (current)"
	}

	data = append(data, []string{localName, "unix://", "file access"})

	for name, remote := range cfg.Remotes {
		if name == cfg.DefaultRemote {
			name += " (current)"
		}

		data = append(data, []string{name, remote.Addr, string(remote.AuthType)})
	}

	sort.ColumnsSort(data, []sort.ColumnSorter{
		{
			Index: 0, // Name
			Less:  sort.NaturalLess,
		},
		{
			Index: 1, // Address
			Less:  sort.NaturalLess,
		},
		{
			Index: 2, // Auth type
			Less:  sort.NaturalLess,
		},
	})

	return render.Table(cmd.OutOrStdout(), c.flagFormat, header, data, cfg.Remotes)
}

// Remove remote.
type cmdRemoteRemove struct {
	env environment
}

func (c *cmdRemoteRemove) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "remove <name>"
	cmd.Short = "Remove a remote"
	cmd.Long = `Description:
  Remove a remote

  Removes a remote from the configuration of the client. Operations Center is
  not changed.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdRemoteRemove) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	name := args[0]

	if name == "local" {
		return fmt.Errorf(`Remote "local" can not be remove, it does always exist explicitly`)
	}

	return nil
}

func (c *cmdRemoteRemove) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	cfg := config.Config{}

	configDir, err := c.env.UserConfigDir()
	if err != nil {
		return err
	}

	err = cfg.LoadConfig(configDir)
	if err != nil {
		return err
	}

	remote, ok := cfg.Remotes[name]
	if !ok {
		return fmt.Errorf(`Remote with name %q does not exist`, name)
	}

	delete(cfg.Remotes, name)

	if cfg.DefaultRemote == name {
		cfg.DefaultRemote = ""
	}

	if remote.AuthType == config.AuthTypeOIDC {
		err = os.Remove(oidcTokensFile(configDir, name))
		if err != nil {
			cmd.PrintErrf("Warning: Failed to remove oidc tokens file: %v\n", err)
		}
	}

	err = cfg.SaveConfig()
	if err != nil {
		return fmt.Errorf(`Failed to update client config: %v`, err)
	}

	return nil
}

// Switch remote.
type cmdRemoteSwitch struct {
	env environment
}

func (c *cmdRemoteSwitch) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "switch <name>"
	cmd.Short = "Switch the default remote"
	cmd.Long = `Description:
  Switch the default remote

  Sets the remote that the client sends all commands to. Use "local" to switch
  back to the local Unix socket.
`

	cmd.PreRunE = c.validateArgsAndFlags
	cmd.RunE = c.run

	return cmd
}

func (c *cmdRemoteSwitch) validateArgsAndFlags(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 1, 1)
	if exit {
		return err
	}

	return nil
}

func (c *cmdRemoteSwitch) run(cmd *cobra.Command, args []string) error {
	name := args[0]

	if name == "local" {
		name = ""
	}

	cfg := config.Config{}

	configDir, err := c.env.UserConfigDir()
	if err != nil {
		return err
	}

	err = cfg.LoadConfig(configDir)
	if err != nil {
		return err
	}

	_, ok := cfg.Remotes[name]
	if !ok && name != "" {
		return fmt.Errorf(`Remote with name %q does not exist`, name)
	}

	cfg.DefaultRemote = name

	err = cfg.SaveConfig()
	if err != nil {
		return fmt.Errorf(`Failed to update client config: %v`, err)
	}

	return nil
}

func oidcTokensFile(configDir string, name string) string {
	return filepath.Join(configDir, "oidc-tokens", name+".json")
}

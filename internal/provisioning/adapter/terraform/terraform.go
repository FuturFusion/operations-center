package terraform

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"

	"github.com/Masterminds/sprig/v3"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclwrite"
	incusapi "github.com/lxc/incus/v7/shared/api"
	"github.com/zclconf/go-cty/cty"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/environment/osenv"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	securitytls "github.com/FuturFusion/operations-center/internal/security/tls"
	"github.com/FuturFusion/operations-center/internal/util/file"
	"github.com/FuturFusion/operations-center/internal/util/pathutil"
)

var terraformProviders = map[string]struct {
	source          string
	pluginDirectory string
	minVersion      string
}{
	"incus": {
		source:          "lxc/incus",
		pluginDirectory: "/usr/share/terraform/plugins/registry.opentofu.org/lxc/incus",
		minVersion:      "1.0.2",
	},
	"random": {
		source:          "hashicorp/random",
		pluginDirectory: "/usr/share/terraform/plugins/registry.opentofu.org/hashicorp/random",
		minVersion:      "3.8.0",
	},
	"null": {
		source:          "hashicorp/null",
		pluginDirectory: "/usr/share/terraform/plugins/registry.opentofu.org/hashicorp/null",
		minVersion:      "3.2.4",
	},
}

//go:embed templates
var templatesFS embed.FS

// clusterConfigsDir holds the Terraform configuration of every cluster.
const clusterConfigsDir = "cluster-configs"

type terraform struct {
	// root is a temporary directory. It is also used as INCUS_CONF.
	root      *os.Root
	templates fs.FS
	keypair   *securitytls.ClientKeypairHolder

	terraformInitFunc  func(ctx context.Context, configDir string) error
	terraformApplyFunc func(ctx context.Context, configDir string) error

	incusProviderVersion  string
	randomProviderVersion string
	nullProviderVersion   string
}

func init() {
	if !osenv.HasIncusOSStateDir() {
		return
	}

	for name, provider := range terraformProviders {
		files, err := filepath.Glob(filepath.Join(provider.pluginDirectory, "*")) //nolint:forbidigo // Fixed system directory.
		if err != nil {
			continue
		}

		if len(files) == 0 {
			continue
		}

		provider.minVersion = filepath.Base(files[0])
		terraformProviders[name] = provider
	}
}

var _ provisioning.ClusterProvisioningPort = &terraform{}

type Option func(*terraform)

// New returns the Terraform provisioner. It stores the configuration of the
// clusters and the certificates for Incus in root.
func New(
	root *os.Root,
	keypair *securitytls.ClientKeypairHolder,
	opts ...Option,
) (terraform, error) {
	err := root.MkdirAll(clusterConfigsDir, 0o700)
	if err != nil {
		return terraform{}, fmt.Errorf("Failed to create directory for terraform provisioner: %w", err)
	}

	templates, err := fs.Sub(templatesFS, "templates")
	if err != nil {
		return terraform{}, fmt.Errorf("Failed to open terraform templates: %w", err)
	}

	t := terraform{
		root:      root,
		templates: templates,
		keypair:   keypair,

		incusProviderVersion:  terraformProviders["incus"].minVersion,
		randomProviderVersion: terraformProviders["random"].minVersion,
		nullProviderVersion:   terraformProviders["null"].minVersion,
	}

	t.terraformInitFunc = t.terraformInit
	t.terraformApplyFunc = t.terraformApply

	for _, opt := range opts {
		opt(&t)
	}

	return t, nil
}

func (t terraform) Init(ctx context.Context, name string, config provisioning.ClusterProvisioningConfig) (string, func() error, error) {
	incusPreseed, knownTrustedCertificates, err := incusPreseedWithDefaults(config.Cluster.ApplicationSeedConfig, config.TrustedClientCertificates, config.KnownTrustedClientCertificates)
	if err != nil {
		return "", nil, fmt.Errorf("Application seed config is not valid: %w", err)
	}

	err = validateIdentifiers(incusPreseed, knownTrustedCertificates)
	if err != nil {
		return "", nil, fmt.Errorf("Application seed config is not valid: %w", err)
	}

	configDir, err := clusterConfigDir(name)
	if err != nil {
		return "", nil, err
	}

	meshTunnelInterfaces := make(map[string]string, len(config.Servers))
	meshTunnelLocalAddresses := make(map[string]string, len(config.Servers))
	for _, server := range config.Servers {
		meshTunnelInterface, err := provisioning.DetermineMeshTunnelInterface(server.OSData)
		if err != nil {
			return "", nil, fmt.Errorf("Server %q: %w", server.Name, err)
		}

		meshTunnelInterfaces[server.Name] = meshTunnelInterface
		meshTunnelLocalAddresses[server.Name] = provisioning.DetermineMeshTunnelLocalAddress(server.OSData)
	}

	// Render and check all files before any write. A failed check must not
	// leave a partial configuration on disk.
	files, err := t.renderConfig(name, map[string]any{
		"ClusterID":                config.Cluster.ID,
		"ClusterName":              name,
		"ClusterAddress":           config.ClusterEndpoint.GetConnectionURL(),
		"MeshTunnelInterfaces":     meshTunnelInterfaces,
		"MeshTunnelLocalAddresses": meshTunnelLocalAddresses,
		"IncusPreseed":             incusPreseed,

		"KnownTrustedCertificates": knownTrustedCertificates,

		"IncusProviderVersion":  t.incusProviderVersion,
		"RandomProviderVersion": t.randomProviderVersion,
		"NullProviderVersion":   t.nullProviderVersion,
	}, config.NodeSpecificConfigKeys)
	if err != nil {
		return "", nil, err
	}

	err = t.SeedCertificate(ctx, name, config.ClusterEndpoint.GetCertificate())
	if err != nil {
		return "", nil, fmt.Errorf("Failed to seed server certificates: %w", err)
	}

	err = t.root.MkdirAll(configDir, 0o700)
	if err != nil {
		return "", nil, fmt.Errorf("Failed to create directory target terraform configuration directory for cluster %q: %w", name, err)
	}

	for _, f := range files {
		err = t.writeFile(filepath.Join(configDir, f.name), f.content)
		if err != nil {
			return "", nil, fmt.Errorf("Failed to write terraform target file %q for cluster %q: %w", f.name, name, err)
		}
	}

	absConfigDir := filepath.Join(t.root.Name(), configDir)

	err = t.terraformInitFunc(ctx, absConfigDir)
	if err != nil {
		return "", nil, fmt.Errorf("Failed to init Terraform: %w", err)
	}

	return absConfigDir, t.cleanup(configDir), nil
}

type renderedFile struct {
	name    string
	content []byte
}

func (t terraform) renderConfig(name string, data map[string]any, nodeSpecificConfigKeys map[string]map[string]bool) ([]renderedFile, error) {
	tmpl := template.New("").Funcs(sprig.FuncMap())
	tmpl = tmpl.Funcs(template.FuncMap{
		"splitConfig":             splitConfig(nodeSpecificConfigKeys),
		"maxKeyLength":            maxKeyLength,
		"tfString":                tfString,
		"isNil":                   isNil,
		"clusterGroupMemberLabel": provisioning.ClusterGroupMemberLabel,
	})

	tmpl, err := tmpl.ParseFS(t.templates, "*")
	if err != nil {
		return nil, fmt.Errorf("Failed to parse terraform configuration templates: %w", err)
	}

	templateFiles, err := fs.ReadDir(t.templates, ".")
	if err != nil {
		return nil, fmt.Errorf("Failed to read templates directory: %w", err)
	}

	files := make([]renderedFile, 0, len(templateFiles))
	for _, templateFile := range templateFiles {
		targetFilename, isTemplate := strings.CutSuffix(templateFile.Name(), ".gotmpl")

		if !isTemplate {
			content, err := fs.ReadFile(t.templates, templateFile.Name())
			if err != nil {
				return nil, fmt.Errorf("Failed to read template file %q: %w", templateFile.Name(), err)
			}

			files = append(files, renderedFile{name: targetFilename, content: content})
			continue
		}

		var rendered bytes.Buffer
		err = tmpl.ExecuteTemplate(&rendered, templateFile.Name(), data)
		if err != nil {
			return nil, fmt.Errorf("Failed to execute template %q for cluster %q: %w", templateFile.Name(), name, err)
		}

		err = validateConfigStructure(targetFilename, rendered.Bytes())
		if err != nil {
			return nil, fmt.Errorf("Structure check failed for cluster %q: %w", name, err)
		}

		files = append(files, renderedFile{name: targetFilename, content: rendered.Bytes()})
	}

	return files, nil
}

func (t terraform) writeFile(filename string, content []byte) (err error) {
	targetFile, err := t.root.Create(filename)
	if err != nil {
		return err
	}

	defer func() {
		err = errors.Join(err, targetFile.Close())
	}()

	_, err = targetFile.Write(content)
	return err
}

// clusterConfigDir returns the directory of the Terraform configuration of the
// cluster relative to the root.
func clusterConfigDir(clusterName string) (string, error) {
	if !pathutil.IsPathElement(clusterName) {
		return "", domain.NewValidationErrf("Invalid cluster name %q for the Terraform configuration", clusterName)
	}

	return filepath.Join(clusterConfigsDir, clusterName), nil
}

func (t terraform) SeedCertificate(ctx context.Context, clusterName string, certificatePEM string) error {
	// Since we override the INCUS_CONF directory with the operations center var dir,
	// we need to store the server certificates in the "servercerts" folder
	// as expected by Incus.
	if !pathutil.IsPathElement(clusterName) {
		return domain.NewValidationErrf("Invalid cluster name %q for the server certificate", clusterName)
	}

	servercertsDir := "servercerts"
	err := t.root.MkdirAll(servercertsDir, 0o700)
	if err != nil {
		return fmt.Errorf("Failed to create directory %q: %w", servercertsDir, err)
	}

	servercertsFilename := filepath.Join(servercertsDir, clusterName+".crt")
	err = t.root.WriteFile(servercertsFilename, []byte(certificatePEM), 0o600)
	if err != nil {
		return fmt.Errorf("Failed to write servercert for %q (%s): %w", clusterName, servercertsFilename, err)
	}

	// Additionally, we need to make sure, the client.crt and client.key are available
	// for Incus as well.
	keypair := t.keypair.Get()

	err = t.root.WriteFile("client.key", []byte(keypair.Key), 0o600)
	if err != nil {
		return err
	}

	err = t.root.WriteFile("client.crt", []byte(keypair.Certificate), 0o600)
	if err != nil {
		return err
	}

	return err
}

func (t terraform) cleanup(configDir string) func() error {
	return func() error {
		return t.root.RemoveAll(configDir)
	}
}

// incusPreseedWithDefaults returns the Incus preseed for the cluster, which is
// provisioned by Operations Center, together with the Incus certificate
// definitions for the client certificates, the cluster does already trust.
func incusPreseedWithDefaults(config map[string]any, trustedClientCertificates []string, knownTrustedClientCertificates []string) (_ incusapi.InitLocalPreseed, knownCertificates []securitytls.TrustedClientCertificate, _ error) {
	body, err := json.Marshal(config)
	if err != nil {
		return incusapi.InitLocalPreseed{}, nil, err
	}

	preseed := incusapi.InitLocalPreseed{
		ServerPut: incusapi.ServerPut{
			Config: map[string]string{},
		},
	}

	err = json.Unmarshal(body, &preseed)
	if err != nil {
		return incusapi.InitLocalPreseed{}, nil, err
	}

	// Default values for server configuration.
	_, ok := preseed.Config["storage.backups_volume"]
	if !ok {
		preseed.Config["storage.backups_volume"] = "local/backups"
	}

	_, ok = preseed.Config["storage.images_volume"]
	if !ok {
		preseed.Config["storage.images_volume"] = "local/images"
	}

	_, ok = preseed.Config["storage.logs_volume"]
	if !ok {
		preseed.Config["storage.logs_volume"] = "local/logs"
	}

	// Set default configuration for local storage pool, if the local storage pool
	// exists in the preseed.
	var hasLocalStoragePool bool
	for i := range preseed.StoragePools {
		switch preseed.StoragePools[i].Name {
		case "local":
			if preseed.StoragePools[i].Description == "" {
				preseed.StoragePools[i].Description = "Local storage pool (on system drive)"
			}

			if preseed.StoragePools[i].Config == nil {
				preseed.StoragePools[i].Config = map[string]string{}
			}

			_, ok := preseed.StoragePools[i].Config["source"]
			if !ok {
				preseed.StoragePools[i].Config["source"] = "local/incus"
			}

			hasLocalStoragePool = true
		}
	}

	// Add local storage pool, if it is not defined in the preseed.
	if !hasLocalStoragePool {
		preseed.StoragePools = append(preseed.StoragePools, incusapi.StoragePoolsPost{
			Name:   "local",
			Driver: "zfs",
			StoragePoolPut: incusapi.StoragePoolPut{
				Config: map[string]string{
					"source": "local/incus",
				},
				Description: "Local storage pool (on system drive)",
			},
		})
	}

	// Set default configuration for the internal project, if the default project
	// exists in the preseed.
	var hasInternalProject bool
	for i := range preseed.Projects {
		switch preseed.Projects[i].Name {
		case "internal":
			if preseed.Projects[i].Description == "" {
				preseed.Projects[i].Description = "Internal project to isolate fully managed resources."
			}

			hasInternalProject = true
		}
	}

	// Add internal project, if it is not defined in the preseed.
	if !hasInternalProject {
		preseed.Projects = append(preseed.Projects, incusapi.ProjectsPost{
			Name: "internal",
			ProjectPut: incusapi.ProjectPut{
				Description: "Internal project to isolate fully managed resources.",
			},
		})
	}

	// Set default configuration for the incusbr0 network, if the incusbr0 network
	// exists in the preseed.
	var hasIncusbr0Network bool
	for i := range preseed.Networks {
		switch preseed.Networks[i].Name {
		case "incusbr0":
			if preseed.Networks[i].Description == "" {
				preseed.Networks[i].Description = "Local network bridge (NAT)"
			}

			hasIncusbr0Network = true
		}
	}

	// Network meshbr0 is reserved and can not be overwritten with the seed config.
	// Ensure, it is not present in the preseed.
	for i := range preseed.Networks {
		if preseed.Networks[i].Name == "meshbr0" {
			preseed.Networks = slices.Delete(preseed.Networks, i, i+1)
			break
		}
	}

	// Add incusbr0 network, if it is not defined in the preseed.
	if !hasIncusbr0Network {
		preseed.Networks = append(preseed.Networks, incusapi.InitNetworksProjectPost{
			NetworksPost: incusapi.NetworksPost{
				Name: "incusbr0",
				Type: "bridge",
				NetworkPut: incusapi.NetworkPut{
					Description: "Local network bridge (NAT)",
				},
			},
		})
	}

	// Set default configuration for the backups and images storage volumes on
	// the local storage pool, if they exist in the preseed.
	var hasLocalBackupsStorageVolume bool
	var hasLocalImagesStorageVolume bool
	var hasLocalLogsStorageVolume bool
	for i := range preseed.StorageVolumes {
		switch {
		case preseed.StorageVolumes[i].Pool == "local" && preseed.StorageVolumes[i].Name == "backups":
			if preseed.StorageVolumes[i].Description == "" {
				preseed.StorageVolumes[i].Description = "Volume holding system backups"
			}

			hasLocalBackupsStorageVolume = true

		case preseed.StorageVolumes[i].Pool == "local" && preseed.StorageVolumes[i].Name == "images":
			if preseed.StorageVolumes[i].Description == "" {
				preseed.StorageVolumes[i].Description = "Volume holding system images"
			}

			hasLocalImagesStorageVolume = true

		case preseed.StorageVolumes[i].Pool == "local" && preseed.StorageVolumes[i].Name == "logs":
			if preseed.StorageVolumes[i].Description == "" {
				preseed.StorageVolumes[i].Description = "Volume holding system logs"
			}

			hasLocalLogsStorageVolume = true
		}
	}

	// Add backups storage volume on the local storage pool if it is not defined
	// in the preseed.
	if !hasLocalBackupsStorageVolume {
		preseed.StorageVolumes = append(preseed.StorageVolumes, incusapi.InitStorageVolumesProjectPost{
			Pool: "local",
			StorageVolumesPost: incusapi.StorageVolumesPost{
				Name:        "backups",
				Type:        "custom",
				ContentType: "filesystem",
				StorageVolumePut: incusapi.StorageVolumePut{
					Description: "Volume holding system backups",
				},
			},
		})
	}

	// Add images storage volume on the local storage pool if it is not defined
	// in the preseed.
	if !hasLocalImagesStorageVolume {
		preseed.StorageVolumes = append(preseed.StorageVolumes, incusapi.InitStorageVolumesProjectPost{
			Pool: "local",
			StorageVolumesPost: incusapi.StorageVolumesPost{
				Name:        "images",
				Type:        "custom",
				ContentType: "filesystem",
				StorageVolumePut: incusapi.StorageVolumePut{
					Description: "Volume holding system images",
				},
			},
		})
	}

	// Add logs storage volume on the local storage pool if it is not defined
	// in the preseed.
	if !hasLocalLogsStorageVolume {
		preseed.StorageVolumes = append(preseed.StorageVolumes, incusapi.InitStorageVolumesProjectPost{
			Pool: "local",
			StorageVolumesPost: incusapi.StorageVolumesPost{
				Name:        "logs",
				Type:        "custom",
				ContentType: "filesystem",
				StorageVolumePut: incusapi.StorageVolumePut{
					Description: "Volume holding system logs",
				},
			},
		})
	}

	// Set default configuration values for default profiles of the default and
	// the internal projects, if these profiles exist in the preseed.
	var hasDefaultProjectDefaultProfile bool
	var hasInternalProjectDefaultProfile bool
	for i := range preseed.Profiles {
		switch {
		case preseed.Profiles[i].Project == "" && preseed.Profiles[i].Name == "default":
			if preseed.Profiles[i].Devices == nil {
				preseed.Profiles[i].Devices = map[string]map[string]string{}
			}

			_, ok := preseed.Profiles[i].Devices["root"]
			if !ok {
				preseed.Profiles[i].Devices["root"] = map[string]string{
					"type": "disk",
					"path": "/",
					"pool": "local",
				}
			}

			_, ok = preseed.Profiles[i].Devices["eth0"]
			if !ok {
				preseed.Profiles[i].Devices["eth0"] = map[string]string{
					"type":    "nic",
					"network": "incusbr0",
				}
			}

			hasDefaultProjectDefaultProfile = true

		case preseed.Profiles[i].Project == "internal" && preseed.Profiles[i].Name == "default":
			if preseed.Profiles[i].Devices == nil {
				preseed.Profiles[i].Devices = map[string]map[string]string{}
			}

			_, ok := preseed.Profiles[i].Devices["root"]
			if !ok {
				preseed.Profiles[i].Devices["root"] = map[string]string{
					"type": "disk",
					"path": "/",
					"pool": "local",
				}
			}

			_, ok = preseed.Profiles[i].Devices["eth0"]
			if !ok {
				preseed.Profiles[i].Devices["eth0"] = map[string]string{
					"type":    "nic",
					"network": "meshbr0",
				}
			}

			hasInternalProjectDefaultProfile = true
		}
	}

	// Add default profile for the default project, if it is not defined in the
	// preseed.
	if !hasDefaultProjectDefaultProfile {
		preseed.Profiles = append(preseed.Profiles, incusapi.InitProfileProjectPost{
			ProfilesPost: incusapi.ProfilesPost{
				Name: "default",
				ProfilePut: incusapi.ProfilePut{
					Devices: map[string]map[string]string{
						"root": {
							"type": "disk",
							"path": "/",
							"pool": "local",
						},
						"eth0": {
							"type":    "nic",
							"network": "incusbr0",
						},
					},
				},
			},
		})
	}

	// Add default profile for the internal project, if it is not defined in the
	// preseed.
	if !hasInternalProjectDefaultProfile {
		preseed.Profiles = append(preseed.Profiles, incusapi.InitProfileProjectPost{
			ProfilesPost: incusapi.ProfilesPost{
				Name: "default",
				ProfilePut: incusapi.ProfilePut{
					Devices: map[string]map[string]string{
						"root": {
							"type": "disk",
							"path": "/",
							"pool": "local",
						},
						"eth0": {
							"type":    "nic",
							"network": "meshbr0",
						},
					},
				},
			},
			Project: "internal",
		})
	}

	// Add the client certificates trusted by Operations Center, if the user did
	// not provide their own set of certificates in the preseed.
	if len(preseed.Certificates) == 0 {
		preseed.Certificates, err = securitytls.TrustedClientCertificates(trustedClientCertificates)
		if err != nil {
			return incusapi.InitLocalPreseed{}, nil, fmt.Errorf("Failed to derive Incus certificates from the trusted client certificates: %w", err)
		}

		knownCertificates, err = securitytls.TrustedClientCertificatesWithFingerprint(knownTrustedClientCertificates)
		if err != nil {
			return incusapi.InitLocalPreseed{}, nil, fmt.Errorf("Failed to derive Incus certificates from the already trusted client certificates: %w", err)
		}
	}

	return preseed, knownCertificates, nil
}

func (t terraform) Apply(ctx context.Context, cluster provisioning.Cluster) error {
	configDir, err := clusterConfigDir(cluster.Name)
	if err != nil {
		return err
	}

	if !file.PathExistsIn(t.root, configDir) {
		return fmt.Errorf("Initialized Terraform config not found")
	}

	err = t.terraformApplyFunc(ctx, filepath.Join(t.root.Name(), configDir))
	if err != nil {
		return fmt.Errorf("Failed to apply Terraform configuration: %w", err)
	}

	err = terraformConfigPostProcessing(t.root, configDir, cluster)
	if err != nil {
		return fmt.Errorf("Failed to post process terraform configuration: %w", err)
	}

	return nil
}

// terraformConfigPostProcessing updates the Terraform configuration after
// successful initial apply for future external use.
func terraformConfigPostProcessing(root *os.Root, configDir string, cluster provisioning.Cluster) error {
	// Update "remote" for incus provider to match the cluster's connection URL.
	providerTf := filepath.Join(configDir, "providers.tf")
	src, err := root.ReadFile(providerTf)
	if err != nil {
		return err
	}

	f, diags := hclwrite.ParseConfig(src, "providers.tf", hcl.Pos{Line: 1, Column: 1})
	if diags.HasErrors() {
		return errors.Join(diags.Errs()...)
	}

	f.Body().FirstMatchingBlock("provider", []string{"incus"}).Body().FirstMatchingBlock("remote", []string{}).Body().SetAttributeValue("address", cty.StringVal(cluster.ConnectionURL))

	err = root.WriteFile(providerTf, f.Bytes(), 0o600)
	if err != nil {
		return err
	}

	return nil
}

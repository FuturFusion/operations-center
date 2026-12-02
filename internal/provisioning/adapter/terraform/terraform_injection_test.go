package terraform_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/require"
	"github.com/zclconf/go-cty/cty"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/terraform"
	securitytls "github.com/FuturFusion/operations-center/internal/security/tls"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/internal/util/testing/fsroot"
)

const (
	injectionPayload    = "x\"\n  provisioner \"local-exec\" {\n    command = \"id\"\n  }\n  #"
	heredocPayload      = "cert\nEOT\n  provisioner \"local-exec\" {\n    command = \"id\"\n  }\n}\n#"
	interpolatedPayload = `${file("/etc/passwd")}%{ if true }x%{ endif }`
)

var quotedInjectionPayload = strconv.Quote(injectionPayload)

func TestTerraform_Init_injectionInFreeText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config provisioning.ClusterProvisioningConfig

		wantFile   string
		wantValues map[string]string
	}{
		{
			name: "project",
			config: clusterProvisioningConfig(map[string]any{
				"projects": []any{map[string]any{
					"name":        "project1",
					"description": injectionPayload,
					"config":      map[string]any{injectionPayload: "value", "key": interpolatedPayload},
				}},
			}),

			wantFile: "resources_projects.tf",
			wantValues: map[string]string{
				"resource.incus_project.project1.description":                            injectionPayload,
				"resource.incus_project.project1.config[" + quotedInjectionPayload + "]": "value",
				`resource.incus_project.project1.config["key"]`:                          interpolatedPayload,
			},
		},
		{
			name: "network with global config",
			config: clusterProvisioningConfig(map[string]any{
				"networks": []any{map[string]any{
					"name":        "net1",
					"type":        injectionPayload,
					"description": interpolatedPayload,
					"config":      map[string]any{injectionPayload: "value", "key": interpolatedPayload},
				}},
			}),

			wantFile: "resources_networks.tf",
			wantValues: map[string]string{
				"resource.incus_network.net1_per_node.type":                          injectionPayload,
				"resource.incus_network.net1.description":                            interpolatedPayload,
				"resource.incus_network.net1.config[" + quotedInjectionPayload + "]": "value",
				`resource.incus_network.net1.config["key"]`:                          interpolatedPayload,
			},
		},
		{
			name: "network with node specific config",
			config: withNodeSpecificConfigKeys(clusterProvisioningConfig(map[string]any{
				"networks": []any{map[string]any{
					"name":   "net1",
					"type":   "bridge",
					"config": map[string]any{injectionPayload: "value", "key": interpolatedPayload},
				}},
			}), "network_bridge", injectionPayload, "key"),

			wantFile: "resources_networks.tf",
			wantValues: map[string]string{
				"resource.incus_network.net1_per_node.config[" + quotedInjectionPayload + "]": "value",
				`resource.incus_network.net1_per_node.config["key"]`:                          interpolatedPayload,
			},
		},
		{
			name: "storage pool with global config",
			config: clusterProvisioningConfig(map[string]any{
				"storage_pools": []any{map[string]any{
					"name":        "pool1",
					"driver":      injectionPayload,
					"description": interpolatedPayload,
					"config":      map[string]any{injectionPayload: "value", "key": interpolatedPayload},
				}},
			}),

			wantFile: "resources_storage_pools.tf",
			wantValues: map[string]string{
				"resource.incus_storage_pool.pool1_per_node.driver":                        injectionPayload,
				"resource.incus_storage_pool.pool1.driver":                                 injectionPayload,
				"resource.incus_storage_pool.pool1.description":                            interpolatedPayload,
				"resource.incus_storage_pool.pool1.config[" + quotedInjectionPayload + "]": "value",
				`resource.incus_storage_pool.pool1.config["key"]`:                          interpolatedPayload,
			},
		},
		{
			name: "storage pool with node specific config",
			config: withNodeSpecificConfigKeys(clusterProvisioningConfig(map[string]any{
				"storage_pools": []any{map[string]any{
					"name":   "pool1",
					"driver": "zfs",
					"config": map[string]any{injectionPayload: "value", "key": interpolatedPayload},
				}},
			}), "storage_zfs", injectionPayload, "key"),

			wantFile: "resources_storage_pools.tf",
			wantValues: map[string]string{
				"resource.incus_storage_pool.pool1_per_node.config[" + quotedInjectionPayload + "]": "value",
				`resource.incus_storage_pool.pool1_per_node.config["key"]`:                          interpolatedPayload,
			},
		},
		{
			name: "storage volume",
			config: clusterProvisioningConfig(map[string]any{
				"storage_volumes": []any{map[string]any{
					"name":         "volume1",
					"description":  injectionPayload,
					"pool":         interpolatedPayload,
					"type":         injectionPayload,
					"content_type": interpolatedPayload,
					"config":       map[string]any{injectionPayload: "value", "key": interpolatedPayload},
				}},
			}),

			wantFile: "resources_storage_volumes.tf",
			wantValues: map[string]string{
				"resource.incus_storage_volume.volume1.description":                            injectionPayload,
				"resource.incus_storage_volume.volume1.pool":                                   interpolatedPayload,
				"resource.incus_storage_volume.volume1.type":                                   injectionPayload,
				"resource.incus_storage_volume.volume1.content_type":                           interpolatedPayload,
				"resource.incus_storage_volume.volume1.config[" + quotedInjectionPayload + "]": "value",
				`resource.incus_storage_volume.volume1.config["key"]`:                          interpolatedPayload,
			},
		},
		{
			name: "profile",
			config: clusterProvisioningConfig(map[string]any{
				"profiles": []any{map[string]any{
					"name":        "profile1",
					"description": injectionPayload,
					"config":      map[string]any{injectionPayload: "value", "key": interpolatedPayload},
					"devices": map[string]any{
						injectionPayload: map[string]any{"type": interpolatedPayload, injectionPayload: "value", "key": interpolatedPayload},
					},
				}},
			}),

			wantFile: "resources_profiles.tf",
			wantValues: map[string]string{
				"resource.incus_profile.profile1.description":                                          injectionPayload,
				"resource.incus_profile.profile1.config[" + quotedInjectionPayload + "]":               "value",
				`resource.incus_profile.profile1.config["key"]`:                                        interpolatedPayload,
				"resource.incus_profile.profile1.device[0].name":                                       injectionPayload,
				"resource.incus_profile.profile1.device[0].type":                                       interpolatedPayload,
				"resource.incus_profile.profile1.device[0].properties[" + quotedInjectionPayload + "]": "value",
				`resource.incus_profile.profile1.device[0].properties["key"]`:                          interpolatedPayload,
			},
		},
		{
			name: "cluster group",
			config: clusterProvisioningConfig(map[string]any{
				"cluster_groups": []any{map[string]any{
					"name":        "group1",
					"description": injectionPayload,
					"config":      map[string]any{injectionPayload: "value", "key": interpolatedPayload},
					"members":     []any{"server1"},
				}},
			}),

			wantFile: "resources_cluster_groups.tf",
			wantValues: map[string]string{
				"resource.incus_cluster_group.group1.description":                            injectionPayload,
				"resource.incus_cluster_group.group1.config[" + quotedInjectionPayload + "]": "value",
				`resource.incus_cluster_group.group1.config["key"]`:                          interpolatedPayload,
			},
		},
		{
			name: "cluster group member starts with digit",
			config: clusterProvisioningConfig(map[string]any{
				"cluster_groups": []any{map[string]any{
					"name":    "group1",
					"members": []any{"4c4c4544-0042"},
				}},
			}),

			wantFile: "resources_cluster_groups.tf",
			wantValues: map[string]string{
				"resource.incus_cluster_group_member.group1_4c4c4544-0042.member": "4c4c4544-0042",
			},
		},
		{
			name: "cluster group member with special characters",
			config: clusterProvisioningConfig(map[string]any{
				"cluster_groups": []any{map[string]any{
					"name":    "group1",
					"members": []any{`file("/etc/passwd")`},
				}},
			}),

			wantFile: "resources_cluster_groups.tf",
			wantValues: map[string]string{
				"resource.incus_cluster_group_member.group1_file___etc_passwd__.member": `file("/etc/passwd")`,
			},
		},
		{
			name: "profile in project starts with digit",
			config: clusterProvisioningConfig(map[string]any{
				"profiles": []any{map[string]any{"name": "10gbe", "project": "internal"}},
			}),

			wantFile: "resources_profiles.tf",
			wantValues: map[string]string{
				"resource.incus_profile.internal_10gbe.name": "10gbe",
			},
		},
		{
			name: "server with global config",
			config: clusterProvisioningConfig(map[string]any{
				"config": map[string]any{injectionPayload: "value", "key": interpolatedPayload},
			}),

			wantFile: "resources_server.tf",
			wantValues: map[string]string{
				"resource.incus_server.this.config[" + quotedInjectionPayload + "]": "value",
				`resource.incus_server.this.config["key"]`:                          interpolatedPayload,
			},
		},
		{
			name: "server with node specific config",
			config: withNodeSpecificConfigKeys(clusterProvisioningConfig(map[string]any{
				"config": map[string]any{injectionPayload: "value", "key": interpolatedPayload},
			}), "server", injectionPayload, "key"),

			wantFile: "resources_server.tf",
			wantValues: map[string]string{
				"resource.incus_server.this_per_node.config[" + quotedInjectionPayload + "]": "value",
				`resource.incus_server.this_per_node.config["key"]`:                          interpolatedPayload,
			},
		},
		{
			name: "certificate, the body keeps the trailing newline of the former heredoc",
			config: clusterProvisioningConfig(map[string]any{
				"certificates": []any{map[string]any{
					"name":        "cert1",
					"type":        injectionPayload,
					"description": interpolatedPayload,
					"certificate": heredocPayload,
					"projects":    []any{injectionPayload},
				}},
			}),

			wantFile: "resources_certificates.tf",
			wantValues: map[string]string{
				"resource.incus_certificate.cert1.type":        injectionPayload,
				"resource.incus_certificate.cert1.description": interpolatedPayload,
				"resource.incus_certificate.cert1.certificate": heredocPayload + "\n",
				"resource.incus_certificate.cert1.projects[0]": injectionPayload,
			},
		},
		{
			name:   "cluster address",
			config: withClusterAddress(clusterProvisioningConfig(nil), interpolatedPayload),

			wantFile: "providers.tf",
			wantValues: map[string]string{
				`provider.incus.default_remote`:    "foobar",
				`provider.incus.remote[0].name`:    "foobar",
				`provider.incus.remote[0].address`: interpolatedPayload,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			tf, _ := newTerraform(t)

			// Run test
			temporaryPath, cleanup, err := tf.Init(t.Context(), "foobar", tc.config)
			require.NoError(t, err)

			defer func() {
				err := cleanup()
				require.NoError(t, err)
			}()

			// Assert
			blockTypes, values := parseRenderedConfig(t, filepath.Join(temporaryPath, tc.wantFile))
			require.NotContains(t, blockTypes, "provisioner", "rendered configuration must not contain injected blocks")
			for path, wantValue := range tc.wantValues {
				require.Equal(t, wantValue, values[path], "rendered configuration must hold the unmodified value at %s. Attributes that cannot be evaluated without context are skipped, so an unescaped template sequence makes the value missing", path)
			}
		})
	}
}

func TestTerraform_Init_certificateProjects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		certificate map[string]any

		wantProjects string
	}{
		{
			name:        "nil projects",
			certificate: map[string]any{"name": "cert1", "type": "client"},

			wantProjects: "  projects = null\n",
		},
		{
			name:        "empty projects",
			certificate: map[string]any{"name": "cert1", "type": "client", "projects": []any{}},

			wantProjects: "  projects = [\n  ]\n",
		},
		{
			name:        "two projects",
			certificate: map[string]any{"name": "cert1", "type": "client", "projects": []any{"project1", "project2"}},

			wantProjects: "  projects = [\n    \"project1\",\n    \"project2\",\n  ]\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			tf, _ := newTerraform(t)

			// Run test
			temporaryPath, cleanup, err := tf.Init(t.Context(), "foobar", clusterProvisioningConfig(map[string]any{
				"certificates": []any{tc.certificate},
			}))
			require.NoError(t, err)

			defer func() {
				err := cleanup()
				require.NoError(t, err)
			}()

			// Assert
			rendered, err := os.ReadFile(filepath.Join(temporaryPath, "resources_certificates.tf"))
			require.NoError(t, err)
			require.Contains(t, string(rendered), tc.wantProjects, "a nil list renders as null like the former toPrettyJson, an empty list renders as a list")
		})
	}
}

func TestTerraform_Init_injectionInIdentifier(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                  string
		applicationSeedConfig map[string]any

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "project name",
			applicationSeedConfig: map[string]any{
				"projects": []any{map[string]any{"name": injectionPayload}},
			},

			assertErr: errassert.ValidationErrorContains("Invalid project name"),
		},
		{
			name: "network project",
			applicationSeedConfig: map[string]any{
				"networks": []any{map[string]any{"name": "net1", "type": "bridge", "project": "a.b"}},
			},

			assertErr: errassert.ValidationErrorContains("Invalid network project name"),
		},
		{
			name: "storage pool name",
			applicationSeedConfig: map[string]any{
				"storage_pools": []any{map[string]any{"name": "pool1 {}", "driver": "zfs"}},
			},

			assertErr: errassert.ValidationErrorContains("Invalid storage pool name"),
		},
		{
			name: "cluster group member",
			applicationSeedConfig: map[string]any{
				"cluster_groups": []any{map[string]any{"name": "group1", "members": []any{""}}},
			},

			assertErr: errassert.ValidationErrorContains("Invalid cluster group member name"),
		},
		{
			name: "certificate name",
			applicationSeedConfig: map[string]any{
				"certificates": []any{map[string]any{"name": "", "type": "client"}},
			},

			assertErr: errassert.ValidationErrorContains("Invalid certificate name"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			tf, rootDir := newTerraform(t)

			// Run test
			_, _, err := tf.Init(t.Context(), "foobar", clusterProvisioningConfig(tc.applicationSeedConfig))

			// Assert
			tc.assertErr(t, err)
			requireNothingWritten(t, rootDir)
		})
	}
}

func TestTerraform_Init_rejectedConfig(t *testing.T) {
	t.Parallel()

	// Setup
	rootDir := t.TempDir()
	var terraformInitCalled bool

	tf, err := terraform.New(
		fsroot.Open(t, rootDir),
		securitytls.NewClientKeypairHolder("", ""),
		terraform.WithTerraformInitFunc(func(ctx context.Context, configDir string) error {
			terraformInitCalled = true
			return nil
		}),
		terraform.WithTemplates(fstest.MapFS{
			"a_valid.tf.gotmpl":    {Data: []byte(`resource "null_resource" "a" {}`)},
			"b_rejected.tf.gotmpl": {Data: []byte(`module "a" {}`)},
		}),
	)
	require.NoError(t, err)

	// Run test
	_, _, err = tf.Init(t.Context(), "foobar", clusterProvisioningConfig(nil))

	// Assert
	require.ErrorContains(t, err, `Structure check failed for cluster "foobar": Rendered Terraform configuration "b_rejected.tf"`)

	var validationErr domain.ErrValidation
	require.NotErrorAs(t, err, &validationErr, "a rejected rendered configuration is an internal error, not invalid user input")
	require.False(t, terraformInitCalled, "Init must not run terraform init for a rejected configuration")
	requireNothingWritten(t, rootDir)
}

func newTerraform(t *testing.T) (provisioning.ClusterProvisioningPort, string) {
	t.Helper()

	rootDir := t.TempDir()

	tf, err := terraform.New(
		fsroot.Open(t, rootDir),
		securitytls.NewClientKeypairHolder("", ""),
		terraform.WithTerraformInitFunc(func(ctx context.Context, configDir string) error {
			return nil
		}),
	)
	require.NoError(t, err)

	return tf, rootDir
}

func requireNothingWritten(t *testing.T, rootDir string) {
	t.Helper()

	require.NoDirExists(t, filepath.Join(rootDir, "cluster-configs", "foobar"), "Init must not write the configuration after an error")
	require.NoFileExists(t, filepath.Join(rootDir, "servercerts", "foobar.crt"), "Init must not seed the server certificate after an error")
	require.NoFileExists(t, filepath.Join(rootDir, "client.crt"), "Init must not write the client certificate after an error")
	require.NoFileExists(t, filepath.Join(rootDir, "client.key"), "Init must not write the client key after an error")
}

func clusterProvisioningConfig(applicationSeedConfig map[string]any) provisioning.ClusterProvisioningConfig {
	return provisioning.ClusterProvisioningConfig{
		ClusterEndpoint: provisioning.ClusterEndpoint{
			provisioning.Server{
				ConnectionURL:      "https://127.0.0.1:8443",
				Cluster:            new("cluster"),
				ClusterCertificate: new("cluster certificate"),
			},
		},
		Cluster: provisioning.Cluster{
			ID:                    1,
			ApplicationSeedConfig: applicationSeedConfig,
		},
	}
}

func withNodeSpecificConfigKeys(config provisioning.ClusterProvisioningConfig, entity string, keys ...string) provisioning.ClusterProvisioningConfig {
	nodeSpecific := map[string]bool{}
	for _, key := range keys {
		nodeSpecific[key] = true
	}

	config.NodeSpecificConfigKeys = map[string]map[string]bool{entity: nodeSpecific}

	return config
}

func withClusterAddress(config provisioning.ClusterProvisioningConfig, address string) provisioning.ClusterProvisioningConfig {
	config.ClusterEndpoint[0].ConnectionURL = address

	return config
}

// parseRenderedConfig returns the types of all blocks and the string values by
// path, for example resource.incus_project.p1.config["key"]. A block without
// labels gets its index, for example device[0].
func parseRenderedConfig(t *testing.T, filename string) (blockTypes []string, values map[string]string) {
	t.Helper()

	src, err := os.ReadFile(filename)
	require.NoError(t, err)

	file, diags := hclsyntax.ParseConfig(src, filename, hcl.Pos{Line: 1, Column: 1})
	require.False(t, diags.HasErrors(), "rendered configuration is not valid HCL: %s", diags.Error())

	values = map[string]string{}

	var walk func(prefix string, body *hclsyntax.Body)
	walk = func(prefix string, body *hclsyntax.Body) {
		for name, attr := range body.Attributes {
			value, diags := attr.Expr.Value(nil)
			if diags.HasErrors() {
				// Attributes with references cannot be evaluated without context.
				continue
			}

			collectStrings(values, prefix+name, value)
		}

		index := map[string]int{}
		for _, block := range body.Blocks {
			blockTypes = append(blockTypes, block.Type)

			path := prefix + strings.Join(append([]string{block.Type}, block.Labels...), ".")
			if len(block.Labels) == 0 {
				path = fmt.Sprintf("%s%s[%d]", prefix, block.Type, index[block.Type])
				index[block.Type]++
			}

			walk(path+".", block.Body)
		}
	}

	body, ok := file.Body.(*hclsyntax.Body)
	require.True(t, ok, "hclsyntax.ParseConfig returns a *hclsyntax.Body")

	walk("", body)

	return blockTypes, values
}

func collectStrings(values map[string]string, path string, value cty.Value) {
	if value.IsNull() || !value.IsKnown() {
		return
	}

	switch {
	case value.Type() == cty.String:
		values[path] = value.AsString()

	case value.CanIterateElements():
		for it := value.ElementIterator(); it.Next(); {
			key, element := it.Element()
			if key.Type() == cty.String {
				collectStrings(values, path+"["+strconv.Quote(key.AsString())+"]", element)
				continue
			}

			collectStrings(values, path+"["+key.AsBigFloat().String()+"]", element)
		}
	}
}

package terraform

import (
	"testing"

	incusapi "github.com/lxc/incus/v7/shared/api"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	securitytls "github.com/FuturFusion/operations-center/internal/security/tls"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
)

func Test_validateIdentifiers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		preseed           incusapi.InitLocalPreseed
		knownCertificates []securitytls.TrustedClientCertificate

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success - all valid",
			preseed: incusapi.InitLocalPreseed{
				Projects:       []incusapi.ProjectsPost{{Name: "internal"}},
				Networks:       []incusapi.InitNetworksProjectPost{{NetworksPost: incusapi.NetworksPost{Name: "incusbr0"}, Project: "internal"}},
				StoragePools:   []incusapi.StoragePoolsPost{{Name: "local"}},
				StorageVolumes: []incusapi.InitStorageVolumesProjectPost{{StorageVolumesPost: incusapi.StorageVolumesPost{Name: "backups"}}},
				Profiles:       []incusapi.InitProfileProjectPost{{ProfilesPost: incusapi.ProfilesPost{Name: "default"}}},
				ClusterGroups:  []incusapi.ClusterGroupsPost{{Name: "_group-1", ClusterGroupPut: incusapi.ClusterGroupPut{Members: []string{"server-1"}}}},
				Certificates:   []incusapi.CertificatesPost{{CertificatePut: incusapi.CertificatePut{Name: "oc-trusted-abc"}}},
			},
			knownCertificates: []securitytls.TrustedClientCertificate{{CertificatesPost: incusapi.CertificatesPost{CertificatePut: incusapi.CertificatePut{Name: "oc-trusted-def"}}}},

			assertErr: require.NoError,
		},
		{
			name: "error - preseed project name with quote",
			preseed: incusapi.InitLocalPreseed{
				Projects: []incusapi.ProjectsPost{{Name: `a"b`}},
			},
			knownCertificates: nil,

			assertErr: errassert.ValidationErrorContains(`Invalid project name "a\"b"`),
		},
		{
			name:              "error - known certificate name with quote",
			preseed:           incusapi.InitLocalPreseed{},
			knownCertificates: []securitytls.TrustedClientCertificate{{CertificatesPost: incusapi.CertificatesPost{CertificatePut: incusapi.CertificatePut{Name: `a"`}}}},

			assertErr: errassert.ValidationErrorContains(`Invalid certificate name "a\""`),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			err := validateIdentifiers(tc.preseed, tc.knownCertificates)

			// Assert
			tc.assertErr(t, err)
		})
	}
}

func Test_validateConfigStructure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success - allowed blocks and resource types",
			src: `
terraform {
  required_version = ">=1.5.7"

  required_providers {
    incus = {
      source  = "lxc/incus"
      version = "~>1.0.2"
    }
    random = {
      source = "hashicorp/random"
    }
    null = {
      source = "hashicorp/null"
    }
  }
}
provider "incus" {
  remote {
    name = "a"
  }
}
provider "random" {}
provider "null" {}
locals {
  a = "b"
}
resource "incus_project" "a" {}
resource "null_resource" "b" {}
resource "random_integer" "c" {
  min = 0
  max = 1
}
import {
  to = incus_project.a
  id = "a"
}
`,

			assertErr: require.NoError,
		},
		{
			name: "error - invalid HCL",
			src:  `resource "incus_project" "a" {`,

			assertErr: internalErrorContains(`Rendered Terraform configuration "test.tf" is not valid`),
		},
		{
			name: "error - unexpected top level block",
			src:  `module "a" {}`,

			assertErr: internalErrorContains(`contains unexpected block "module"`),
		},
		{
			name: "error - data source",
			src: `
data "external" "a" {
  program = ["id"]
}
`,

			assertErr: internalErrorContains(`contains unexpected block "data"`),
		},
		{
			name: "error - unexpected resource type",
			src:  `resource "local_file" "a" {}`,

			assertErr: internalErrorContains(`contains unexpected resource type "local_file"`),
		},
		{
			name: "error - resource without labels",
			src:  `resource {}`,

			assertErr: internalErrorContains(`contains a resource block with 0 labels`),
		},
		{
			name: "error - resource with one label",
			src:  `resource "incus_project" {}`,

			assertErr: internalErrorContains(`contains a resource block with 1 labels`),
		},
		{
			name: "error - provider without label",
			src:  `provider {}`,

			assertErr: internalErrorContains(`contains a provider block with 0 labels`),
		},
		{
			name: "error - unexpected provider",
			src:  `provider "external" {}`,

			assertErr: internalErrorContains(`contains unexpected provider "external"`),
		},
		{
			name: "error - backend in terraform block",
			src: `
terraform {
  backend "http" {
    address = "https://example.com"
  }
}
`,

			assertErr: internalErrorContains(`contains unexpected block "backend" in terraform block`),
		},
		{
			name: "error - encryption in terraform block",
			src: `
terraform {
  encryption {
    key_provider "external" "a" {
      command = ["id"]
    }
  }
}
`,

			assertErr: internalErrorContains(`contains unexpected block "encryption" in terraform block`),
		},
		{
			name: "error - unexpected required provider",
			src: `
terraform {
  required_providers {
    external = {
      source = "hashicorp/external"
    }
  }
}
`,

			assertErr: internalErrorContains(`requires unexpected provider "external"`),
		},
		{
			name: "error - unexpected provider source",
			src: `
terraform {
  required_providers {
    incus = {
      source = "evil/incus"
    }
  }
}
`,

			assertErr: internalErrorContains(`has an unexpected source for provider "incus"`),
		},
		{
			name: "error - required provider without source",
			src: `
terraform {
  required_providers {
    incus = {
      version = "~>1.0.2"
    }
  }
}
`,

			assertErr: internalErrorContains(`has no source for provider "incus"`),
		},
		{
			name: "error - required provider with reference",
			src: `
terraform {
  required_providers {
    incus = local.provider
  }
}
`,

			assertErr: internalErrorContains(`has an invalid requirement for provider "incus"`),
		},
		{
			name: "error - required provider source not a string",
			src: `
terraform {
  required_providers {
    incus = {
      source = 1
    }
  }
}
`,

			assertErr: internalErrorContains(`has an unexpected source for provider "incus"`),
		},
		{
			name: "error - nested block in required_providers",
			src: `
terraform {
  required_providers {
    incus {
      source = "lxc/incus"
    }
  }
}
`,

			assertErr: internalErrorContains(`contains unexpected blocks in required_providers`),
		},
		{
			name: "error - provisioner in resource",
			src: `
resource "null_resource" "a" {
  provisioner "local-exec" {
    command = "id"
  }
}
`,

			assertErr: internalErrorContains(`contains forbidden block "provisioner"`),
		},
		{
			name: "error - nested connection block",
			src: `
resource "incus_profile" "a" {
  device {
    connection {}
  }
}
`,

			assertErr: internalErrorContains(`contains forbidden block "connection"`),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			err := validateConfigStructure("test.tf", []byte(tc.src))

			// Assert
			tc.assertErr(t, err)
		})
	}
}

func internalErrorContains(contains string) require.ErrorAssertionFunc {
	return func(tt require.TestingT, err error, a ...any) {
		require.ErrorContains(tt, err, contains, a...)

		var validationErr domain.ErrValidation
		require.NotErrorAs(tt, err, &validationErr, "a failed structure check is an internal error, not invalid user input")
	}
}

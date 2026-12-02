package terraform

import (
	"fmt"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	incusapi "github.com/lxc/incus/v7/shared/api"
	"github.com/zclconf/go-cty/cty"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	securitytls "github.com/FuturFusion/operations-center/internal/security/tls"
)

func validateIdentifiers(preseed incusapi.InitLocalPreseed, knownCertificates []securitytls.TrustedClientCertificate) error {
	err := provisioning.ValidatePreseedIdentifiers(preseed)
	if err != nil {
		return err
	}

	for _, certificate := range knownCertificates {
		err = provisioning.ValidateIdentifier("certificate", certificate.Name)
		if err != nil {
			return err
		}
	}

	return nil
}

var allowedTopLevelBlocks = map[string]bool{
	"terraform": true,
	"provider":  true,
	"resource":  true,
	"locals":    true,
	"import":    true,
}

var allowedResourceTypes = map[string]bool{
	"null_resource":  true,
	"random_integer": true,
}

var forbiddenBlocks = map[string]bool{
	"provisioner": true,
	"connection":  true,
}

func validateConfigStructure(filename string, src []byte) error {
	file, diags := hclsyntax.ParseConfig(src, filename, hcl.Pos{Line: 1, Column: 1})
	if diags.HasErrors() {
		return fmt.Errorf("Rendered Terraform configuration %q is not valid: %w", filename, diags)
	}

	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return fmt.Errorf("Rendered Terraform configuration %q has an unexpected body type", filename)
	}

	for _, block := range body.Blocks {
		err := validateTopLevelBlock(filename, block)
		if err != nil {
			return err
		}

		err = validateNoForbiddenBlocks(filename, block.Body)
		if err != nil {
			return err
		}
	}

	return nil
}

func validateTopLevelBlock(filename string, block *hclsyntax.Block) error {
	switch block.Type {
	case "resource":
		if len(block.Labels) != 2 {
			return fmt.Errorf("Rendered Terraform configuration %q contains a resource block with %d labels", filename, len(block.Labels))
		}

		resourceType := block.Labels[0]
		if !strings.HasPrefix(resourceType, "incus_") && !allowedResourceTypes[resourceType] {
			return fmt.Errorf("Rendered Terraform configuration %q contains unexpected resource type %q", filename, resourceType)
		}

	case "provider":
		if len(block.Labels) != 1 {
			return fmt.Errorf("Rendered Terraform configuration %q contains a provider block with %d labels", filename, len(block.Labels))
		}

		_, ok := terraformProviders[block.Labels[0]]
		if !ok {
			return fmt.Errorf("Rendered Terraform configuration %q contains unexpected provider %q", filename, block.Labels[0])
		}

	case "terraform":
		for _, nested := range block.Body.Blocks {
			if nested.Type != "required_providers" {
				return fmt.Errorf("Rendered Terraform configuration %q contains unexpected block %q in terraform block", filename, nested.Type)
			}

			err := validateRequiredProviders(filename, nested.Body)
			if err != nil {
				return err
			}
		}

	default:
		if !allowedTopLevelBlocks[block.Type] {
			return fmt.Errorf("Rendered Terraform configuration %q contains unexpected block %q", filename, block.Type)
		}
	}

	return nil
}

func validateRequiredProviders(filename string, body *hclsyntax.Body) error {
	for name, attr := range body.Attributes {
		provider, ok := terraformProviders[name]
		if !ok {
			return fmt.Errorf("Rendered Terraform configuration %q requires unexpected provider %q", filename, name)
		}

		value, diags := attr.Expr.Value(nil)
		if diags.HasErrors() {
			return fmt.Errorf("Rendered Terraform configuration %q has an invalid requirement for provider %q: %w", filename, name, diags)
		}

		if !value.Type().IsObjectType() || !value.Type().HasAttribute("source") {
			return fmt.Errorf("Rendered Terraform configuration %q has no source for provider %q", filename, name)
		}

		source := value.GetAttr("source")
		if source.Type() != cty.String || source.IsNull() || source.AsString() != provider.source {
			return fmt.Errorf("Rendered Terraform configuration %q has an unexpected source for provider %q", filename, name)
		}
	}

	if len(body.Blocks) > 0 {
		return fmt.Errorf("Rendered Terraform configuration %q contains unexpected blocks in required_providers", filename)
	}

	return nil
}

func validateNoForbiddenBlocks(filename string, body *hclsyntax.Body) error {
	for _, block := range body.Blocks {
		if forbiddenBlocks[block.Type] {
			return fmt.Errorf("Rendered Terraform configuration %q contains forbidden block %q", filename, block.Type)
		}

		err := validateNoForbiddenBlocks(filename, block.Body)
		if err != nil {
			return err
		}
	}

	return nil
}

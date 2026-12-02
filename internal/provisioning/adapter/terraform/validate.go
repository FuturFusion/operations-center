package terraform

import (
	incusapi "github.com/lxc/incus/v7/shared/api"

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

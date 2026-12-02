package cluster

import (
	"fmt"
	"os"

	incustls "github.com/lxc/incus/v7/shared/tls"

	securitytls "github.com/FuturFusion/operations-center/internal/security/tls"
	"github.com/FuturFusion/operations-center/internal/util/file"
)

// loadClientKeypair reads the client keypair from varRoot.
func loadClientKeypair(varRoot *os.Root) (certificatePEM string, keyPEM string, _ error) {
	certificate, err := varRoot.ReadFile(securitytls.ClientCertificateFilename)
	if err != nil {
		return "", "", fmt.Errorf("Failed to read client certificate: %w", err)
	}

	key, err := varRoot.ReadFile(securitytls.ClientKeyFilename)
	if err != nil {
		return "", "", fmt.Errorf("Failed to read client key: %w", err)
	}

	return string(certificate), string(key), nil
}

// writeClientKeypair replaces the client keypair in varRoot.
func writeClientKeypair(varRoot *os.Root, certificatePEM string, keyPEM string) error {
	err := file.WriteFileAtomicIn(varRoot, securitytls.ClientKeyFilename, []byte(keyPEM), 0o600)
	if err != nil {
		return fmt.Errorf("Failed to write client key: %w", err)
	}

	err = file.WriteFileAtomicIn(varRoot, securitytls.ClientCertificateFilename, []byte(certificatePEM), 0o600)
	if err != nil {
		return fmt.Errorf("Failed to write client certificate: %w", err)
	}

	return nil
}

// generateClientKeypair replaces the client keypair in varRoot with a newly generated one.
func generateClientKeypair(varRoot *os.Root) (certificatePEM string, keyPEM string, _ error) {
	certificate, key, err := incustls.GenerateMemCert(true, false)
	if err != nil {
		return "", "", fmt.Errorf("Failed to generate client certificate: %w", err)
	}

	err = writeClientKeypair(varRoot, string(certificate), string(key))
	if err != nil {
		return "", "", err
	}

	return string(certificate), string(key), nil
}

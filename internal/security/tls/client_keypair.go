package tls

import (
	"sync/atomic"

	incustls "github.com/lxc/incus/v7/shared/tls"
)

const (
	// ClientCertificateFilename is the name of the client certificate in the var dir.
	ClientCertificateFilename = "client.crt"

	// ClientKeyFilename is the name of the client key in the var dir.
	ClientKeyFilename = "client.key"
)

// ClientKeypair is the keypair Operations Center connects to the servers it manages with.
type ClientKeypair struct {
	Certificate string
	Key         string

	// Fingerprint of the certificate, empty if it is not valid.
	Fingerprint string
}

// ClientKeypairHolder holds the client keypair, which can be replaced at runtime.
type ClientKeypairHolder struct {
	keypair atomic.Pointer[ClientKeypair]
}

// NewClientKeypairHolder returns a holder of the given client keypair.
func NewClientKeypairHolder(certificatePEM string, keyPEM string) *ClientKeypairHolder {
	h := &ClientKeypairHolder{}
	h.Set(certificatePEM, keyPEM)

	return h
}

// Get returns the current client keypair.
func (h *ClientKeypairHolder) Get() ClientKeypair {
	return *h.keypair.Load()
}

// Set replaces the client keypair.
func (h *ClientKeypairHolder) Set(certificatePEM string, keyPEM string) {
	fingerprint, err := incustls.CertFingerprintStr(certificatePEM)
	if err != nil {
		fingerprint = ""
	}

	h.keypair.Store(&ClientKeypair{
		Certificate: certificatePEM,
		Key:         keyPEM,
		Fingerprint: fingerprint,
	})
}

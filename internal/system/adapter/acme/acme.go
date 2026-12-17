package acme

import (
	"context"
	"fmt"
	"net/url"
	"os"

	"github.com/lxc/incus/v7/shared/tls"

	"github.com/FuturFusion/operations-center/internal/system"
	apisystem "github.com/FuturFusion/operations-center/shared/api/system"
)

type acme struct{}

var _ system.ACMEPort = acme{}

// New returns an adapter, that requests certificates from an ACME server.
// Each request registers a new ACME account in a temporary directory, like
// Incus does. The account is not state, so a leader change loses nothing.
func New() acme {
	return acme{}
}

// RequestCertificate requests a new certificate and key for the configured domain.
func (acme) RequestCertificate(ctx context.Context, cfg apisystem.SecurityACME) (*apisystem.CertificatePost, error) {
	_, err := url.ParseRequestURI(cfg.CAURL)
	if err != nil {
		return nil, fmt.Errorf("Failed to parse CA URL %q: %w", cfg.CAURL, err)
	}

	dir, err := os.MkdirTemp("", "operations-center-acme-*") //nolint:forbidigo // lego needs an absolute path.
	if err != nil {
		return nil, fmt.Errorf("Failed to create ACME directory: %w", err)
	}

	// The directory holds the account key and the certificate key.
	defer func() { _ = os.RemoveAll(dir) }() //nolint:forbidigo // The temporary directory is not inside an os.Root.

	certBytes, keyBytes, err := tls.RunACMEChallenge(ctx, dir, cfg.CAURL, cfg.Domain, cfg.Email, string(cfg.Challenge), cfg.Provider, cfg.Address, "", "", "", cfg.ProviderResolvers, cfg.ProviderEnvironment)
	if err != nil {
		return nil, err
	}

	return &apisystem.CertificatePost{
		Certificate: string(certBytes),
		Key:         string(keyBytes),
	}, nil
}

package system

import "fmt"

// The model name is set explicitly, because the type name collides with a
// type of an imported package.

// Network represents the network config, the part of this member and the part shared by all cluster members.
//
// swagger:model SystemNetworkSettings
type Network struct {
	NetworkLocal  `yaml:",inline"`
	NetworkGlobal `yaml:",inline"`
}

// Settings represents the system settings, the part of this member and the part shared by all cluster members.
//
// swagger:model
type Settings struct {
	SettingsLocal  `yaml:",inline"`
	SettingsGlobal `yaml:",inline"`
}

// NetworkPut represents the user-configurable network config, the part of this member and the part shared by all cluster members.
//
// swagger:model
type NetworkPut struct {
	NetworkLocalPut  `yaml:",inline"`
	NetworkGlobalPut `yaml:",inline"`
}

// SettingsPut represents the user-configurable system settings, the part of this member and the part shared by all cluster members.
//
// swagger:model
type SettingsPut struct {
	SettingsLocalPut  `yaml:",inline"`
	SettingsGlobalPut `yaml:",inline"`
}

// NetworkGlobal represents the system's network configuration.
//
// swagger:model
type NetworkGlobal struct {
	NetworkGlobalPut `yaml:",inline"`
}

// NetworkGlobalPut represents the fields available for an update of the
// system's network configuration.
//
// swagger:model
type NetworkGlobalPut struct {
	// Address of Operations Center which is used by managed servers to connect.
	OperationsCenterAddress string `json:"address" yaml:"address"`
}

// SettingsGlobal represents global system settings.
//
// swagger:model
type SettingsGlobal struct {
	SettingsGlobalPut `yaml:",inline"`
}

// SettingsGlobalPut represents the fields available for an update of the global
// system settings.
//
// swagger:model
type SettingsGlobalPut struct {
	// Server registration scriptlet.
	ServerRegistrationScriptlet string `json:"server_registration_scriptlet" yaml:"server_registration_scriptlet"`
}

// Cluster represents shared cluster membership configuration.
//
// swagger:model SystemCluster
type Cluster struct {
	ClusterPut `yaml:",inline"`
}

// ClusterPut represents user configurable cluster membership configuration.
//
// swagger:model SystemClusterPut
type ClusterPut struct {
	// Time in seconds without a heartbeat, after which a member of the
	// Operations Center cluster counts as offline. The value must be greater
	// than 10. A value of 0 or less means the default of 20.
	// Example: 20
	OfflineThresholdSeconds int `json:"offline_threshold_seconds" yaml:"offline_threshold_seconds"`
}

// The model name is set explicitly, because the type name collides with a
// type of an imported package.

// Security represents the system's security configuration.
//
// swagger:model SystemSecuritySettings
type Security struct {
	SecurityPut `yaml:",inline"`
}

// SecurityPut represents the fields available for an update of the
// system's security configuration.
//
// swagger:model
type SecurityPut struct {
	// OIDC configuration.
	OIDC SecurityOIDC `json:"oidc" yaml:"oidc"`

	// OpenFGA configuration.
	OpenFGA SecurityOpenFGA `json:"openfga" yaml:"openfga"`

	// ACME configuration.
	ACME SecurityACME `json:"acme" yaml:"acme"`

	// An array of SHA256 certificate fingerprints that belong to trusted TLS clients.
	TrustedTLSClientCertFingerprints []string `json:"trusted_tls_client_cert_fingerprints" yaml:"trusted_tls_client_cert_fingerprints"`

	// An array of X509 PEM encoded certificates that belong to trusted TLS clients.
	// The SHA256 fingerprint of each certificate is derived when the configuration
	// is loaded and trusted in addition to `trusted_tls_client_cert_fingerprints`.
	// In contrast to bare fingerprints, these certificates are
	// also passed on to the servers and clusters deployed by Operations Center, if
	// the user did not provide their own set.
	TrustedTLSClientCertificates []string `json:"trusted_tls_client_certificates" yaml:"trusted_tls_client_certificates"`

	// An array of SHA256 certificate fingerprints of metrics only certificates.
	// A metrics only certificate can only read the metrics.
	TrustedTLSMetricsClientCertFingerprints []string `json:"trusted_tls_metrics_client_cert_fingerprints" yaml:"trusted_tls_metrics_client_cert_fingerprints"`

	// An array of X509 PEM encoded metrics only certificates.
	// A metrics only certificate can only read the metrics.
	TrustedTLSMetricsClientCertificates []string `json:"trusted_tls_metrics_client_certificates" yaml:"trusted_tls_metrics_client_certificates"`

	// An array of trusted HTTPS proxy addresses.
	TrustedHTTPSProxies []string `json:"trusted_https_proxies" yaml:"trusted_https_proxies"`
}

// SecurityOIDC is the OIDC related part of the system's security
// configuration.
type SecurityOIDC struct {
	// OIDC Issuer.
	Issuer string `json:"issuer" yaml:"issuer"`

	// Client ID used for communication with the OIDC issuer.
	ClientID string `json:"client_id" yaml:"client_id"`

	// Scopes to be requested.
	Scope string `json:"scopes" yaml:"scopes"`

	// Audience the OIDC tokens should be verified against.
	Audience string `json:"audience" yaml:"audience"`

	// Claim which should be used to identify the user or subject.
	Claim string `json:"claim" yaml:"claim"`
}

// SecurityOpenFGA is the OpenFGA related part of the system's security
// configuration.
type SecurityOpenFGA struct {
	// API token used for communication with the OpenFGA system.
	APIToken string `json:"api_token" yaml:"api_token"`

	// URL of the OpenFGA API.
	APIURL string `json:"api_url" yaml:"api_url"`

	// ID of the OpenFGA store.
	StoreID string `json:"store_id" yaml:"store_id"`
}

// The model name is set explicitly, because the type name collides with a
// type of an imported package.

// ACMEChallengeType represents challenge types for ACME configuration.
//
// Enum: HTTP-01,DNS-01
//
// swagger:model SystemACMEChallengeType
type ACMEChallengeType string

const (
	// ACMEChallengeHTTP is the HTTP ACME challenge type.
	ACMEChallengeHTTP ACMEChallengeType = "HTTP-01"

	// ACMEChallengeDNS is the DNS ACME challenge type.
	ACMEChallengeDNS ACMEChallengeType = "DNS-01"
)

func (a ACMEChallengeType) Validate() error {
	switch a {
	case ACMEChallengeDNS:
	case ACMEChallengeHTTP:
	default:
		return fmt.Errorf("Unknown ACME challenge type %q", a)
	}

	return nil
}

// SecurityACME is the ACME related part of the system's security
// configuration. Operations Center uses ACME to get and renew its TLS
// certificate.
type SecurityACME struct {
	// Agree to ACME terms of service.
	AgreeTOS bool `json:"agree_tos" yaml:"agree_tos"`

	// URL of the CA directory resource of the ACME service.
	CAURL string `json:"ca_url" yaml:"ca_url"`

	// ACME challenge type to use. Empty means HTTP-01.
	Challenge ACMEChallengeType `json:"challenge" yaml:"challenge"`

	// Domain for which the certificate is issued.
	Domain string `json:"domain" yaml:"domain"`

	// Email address used for the account registration.
	Email string `json:"email" yaml:"email"`

	// Address and interface for HTTP server (used by HTTP-01).
	Address string `json:"http_challenge_address" yaml:"http_challenge_address"`

	// Backend provider for the challenge (used by DNS-01).
	Provider string `json:"provider" yaml:"provider"`

	// Environment variables to set during the challenge (used by DNS-01).
	ProviderEnvironment []string `json:"provider_environment" yaml:"provider_environment"`

	// List of DNS resolvers (used by DNS-01).
	ProviderResolvers []string `json:"provider_resolvers" yaml:"provider_resolvers"`
}

// Updates represents the system's updates configuration.
//
// swagger:model
type Updates struct {
	UpdatesPut `yaml:",inline"`
}

// UpdatesPut represents the fields available for an update of the
// system's updates configuration.
//
// swagger:model
type UpdatesPut struct {
	// URL of the update source that Operations Center downloads updates from.
	// Empty means that Operations Center does not download updates, for
	// example in an air-gapped setup.
	Source string `json:"source" yaml:"source"`

	// Root CA certificate used to verify the signature of index.sjson.
	// Example: -----BEGIN CERTIFICATE-----\nMII...\n-----END CERTIFICATE-----
	SignatureVerificationRootCA string `json:"signature_verification_root_ca" yaml:"signature_verification_root_ca"`

	// Filter expression for updates in the expr language
	// (https://expr-lang.org/) on the fields of an update. Operations Center
	// only downloads an update if the filter returns true. An empty value
	// disables the filter, so Operations Center downloads all updates.
	//
	// Default: "stable" in upstream_channels
	//
	// Example: "stable" in upstream_channels
	FilterExpression string `json:"filter_expression" yaml:"filter_expression"`

	// Filter expression for update files in the expr language
	// (https://expr-lang.org/) on the fields of an update file. Operations
	// Center only downloads a file if the filter returns true. An empty value
	// disables the filter, so Operations Center downloads all files.
	//
	// The file filter has the function
	// applies_to_architecture(architecture, expected_architecture...). It
	// returns true if architecture matches one of the expected architectures or
	// if architecture is empty.
	//
	// Default: applies_to_architecture(architecture, "x86_64")
	//
	// Example: architecture == "x86_64"
	FileFilterExpression string `json:"file_filter_expression" yaml:"file_filter_expression"`

	// Update channel that Operations Center assigns to new updates from the
	// update source. Empty means `stable`.
	// Example: stable
	UpdatesDefaultChannel string `json:"updates_default_channel" yaml:"updates_default_channel"`

	// Update channel that Operations Center assigns to new servers, clusters
	// and tokens. Empty means `stable`.
	// Example: stable
	ServerDefaultChannel string `json:"server_default_channel" yaml:"server_default_channel"`

	// Selects how Operations Center authenticates with the update source. If
	// true, Operations Center sends its token in the `token` query parameter.
	// If false, it sends the token in the `X-IncusOS-Authentication` HTTP
	// header.
	ImageServerAuthenticationByQueryParam bool `json:"image_server_authentication_by_query_param" yaml:"image_server_authentication_by_query_param"`
}

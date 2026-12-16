package api

import (
	"maps"
)

// Names of the UEFI secure boot key databases.
const (
	SecureBootDatabaseKEK = "KEK"
	SecureBootDatabaseDB  = "db"
	SecureBootDatabaseDBX = "dbx"
)

// BIOSSecureBootDatabase holds the secure boot certificates and signatures of a
// single secure boot database, that are allowed to stay during the
// initialization of a server.
//
// swagger:model
type BIOSSecureBootDatabase struct {
	// Certificates, keyed by the SHA256 fingerprint of the certificate in
	// lowercase hex notation. A value of `true` keeps the certificate, a value of
	// `false` removes it.
	Certificates map[string]bool `json:"certificates,omitempty" yaml:"certificates,omitempty"`

	// Signatures, keyed by the signature value. A value of `true` keeps the
	// signature, a value of `false` removes it.
	Signatures map[string]bool `json:"signatures,omitempty" yaml:"signatures,omitempty"`
}

func (d BIOSSecureBootDatabase) Clone() BIOSSecureBootDatabase {
	return BIOSSecureBootDatabase{
		Certificates: maps.Clone(d.Certificates),
		Signatures:   maps.Clone(d.Signatures),
	}
}

// BIOSSecureBoot holds the secure boot configuration per secure boot database.
//
// swagger:model
type BIOSSecureBoot struct {
	// Signature database (`db`).
	DB BIOSSecureBootDatabase `json:"db" yaml:"db"`

	// Forbidden signature database (`dbx`).
	DBX BIOSSecureBootDatabase `json:"dbx" yaml:"dbx"`

	// Key exchange key database (`KEK`).
	KEK BIOSSecureBootDatabase `json:"kek" yaml:"kek"`
}

func (s BIOSSecureBoot) Clone() BIOSSecureBoot {
	return BIOSSecureBoot{
		DB:  s.DB.Clone(),
		DBX: s.DBX.Clone(),
		KEK: s.KEK.Clone(),
	}
}

// BIOSProfileResolution is the outcome of the resolution of the BIOS profiles
// for a server. It holds the BIOS attributes and the secure boot configuration
// accumulated from all the BIOS profiles matching the server, which are applied
// to the server before Hypervisor OS is installed on it.
//
// swagger:model
type BIOSProfileResolution struct {
	// Names of the BIOS profiles that contributed to the resolution, in the order
	// that Operations Center applied them.
	// Example: ["dell-poweredge", "dell-poweredge-r7x0"]
	Profiles []string `json:"profiles" yaml:"profiles"`

	// BIOS attribute names and values to apply to the server through the BMC, for
	// example `{"SecureBoot": "Enabled", "TpmSecurity": "On"}`.
	Attributes map[string]any `json:"attributes" yaml:"attributes"`

	// BIOS attribute names and values that Operations Center applies to the server
	// in a second pass, after the attributes in `attributes` are in effect, for
	// example `{"Tpm2Algorithm": "SHA256"}`.
	DeferredAttributes map[string]any `json:"deferred_attributes" yaml:"deferred_attributes"`

	// Secure Boot certificates and signatures that are allowed to stay during the
	// initialization of the server.
	SecureBoot BIOSSecureBoot `json:"secure_boot" yaml:"secure_boot"`

	// Timings of the automated deployment that deviate from the defaults.
	Deployment ServerDeploymentSettings `json:"deployment,omitzero" yaml:"deployment,omitempty"`
}

// BIOSProfileMatch selects the servers a BIOS profile applies to. An empty
// field matches any value, a match without any field set matches every server.
//
// The string fields are regular expressions, which are matched
// case-insensitively against the complete value reported by the BMC.
//
// swagger:model
type BIOSProfileMatch struct {
	// Regular expression for the manufacturer of the server.
	// Example: Lenovo
	Manufacturer string `json:"manufacturer,omitempty" yaml:"manufacturer,omitempty"`

	// Regular expression for the model of the server.
	// Example: ThinkSystem SR6.*
	Model string `json:"model,omitempty" yaml:"model,omitempty"`

	// Regular expression for the manufacturer of the processor.
	// Example: AMD
	ProcessorManufacturer string `json:"processor_manufacturer,omitempty" yaml:"processor_manufacturer,omitempty"`

	// Regular expression for the architecture of the processor.
	// Example: x86
	ProcessorArchitecture string `json:"processor_architecture,omitempty" yaml:"processor_architecture,omitempty"`

	// Regular expression for the instruction set of the processor.
	// Example: x86-64
	ProcessorInstructionSet string `json:"processor_instruction_set,omitempty" yaml:"processor_instruction_set,omitempty"`

	// Number of CPU sockets that the server must have.
	// Example: 2
	CPUSockets *int `json:"cpu_sockets,omitempty" yaml:"cpu_sockets,omitempty"`

	// `true` to match a server with a trusted platform module (TPM), `false` to
	// match a server without one.
	// Example: true
	HasTPM *bool `json:"has_tpm,omitempty" yaml:"has_tpm,omitempty"`

	// Semantic version constraint for the BIOS version of the server.
	// Example: >= 2.1.0
	BIOSVersion string `json:"bios_version,omitempty" yaml:"bios_version,omitempty"`
}

// BIOSProfileSecureBootDatabase holds the secure boot certificates and
// signatures of a single secure boot database as a BIOS profile defines them. A
// value of true keeps the entry, a value of false removes it and a null value
// drops what the BIOS profiles with a lower priority have set for the entry.
//
// swagger:model
type BIOSProfileSecureBootDatabase struct {
	// Certificates, keyed by the SHA256 fingerprint of the certificate in hex
	// notation.
	Certificates map[string]*bool `json:"certificates,omitempty" yaml:"certificates,omitempty"`

	// Signatures, keyed by the signature value.
	Signatures map[string]*bool `json:"signatures,omitempty" yaml:"signatures,omitempty"`
}

// BIOSProfileSecureBoot holds the secure boot configuration of a BIOS profile
// per secure boot database.
//
// swagger:model
type BIOSProfileSecureBoot struct {
	// Signature database (`db`).
	DB BIOSProfileSecureBootDatabase `json:"db" yaml:"db"`

	// Forbidden signature database (`dbx`).
	DBX BIOSProfileSecureBootDatabase `json:"dbx" yaml:"dbx"`

	// Key exchange key database (`KEK`).
	KEK BIOSProfileSecureBootDatabase `json:"kek" yaml:"kek"`
}

// BIOSProfile is a set of BIOS attributes and secure boot allow lists in the
// format of the BIOS profiles shipped with Operations Center.
//
// swagger:model
type BIOSProfile struct {
	// Name of the BIOS profile.
	// Example: lenovo-thinksystem
	Name string `json:"name" yaml:"name"`

	// Description of the BIOS profile.
	// Example: Lenovo ThinkSystem
	Description string `json:"description" yaml:"description"`

	// Conditions that select the servers that the BIOS profile applies to.
	Match []BIOSProfileMatch `json:"match" yaml:"match"`

	// Priority of the BIOS profile among the BIOS profiles that match a server. A
	// BIOS profile with a higher priority overwrites what a BIOS profile with a
	// lower priority has set.
	// Example: 2000
	Priority int `json:"priority" yaml:"priority"`

	// BIOS attribute names and values to apply to the server through the BMC, for
	// example `{"SecureBoot": "Enabled", "TpmSecurity": "On"}`.
	Attributes map[string]any `json:"attributes,omitempty" yaml:"attributes,omitempty"`

	// BIOS attribute names and values that Operations Center applies to the server
	// in a second pass, after the attributes in `attributes` are in effect, for
	// example `{"Tpm2Algorithm": "SHA256"}`.
	DeferredAttributes map[string]any `json:"deferred_attributes,omitempty" yaml:"deferred_attributes,omitempty"`

	// Secure Boot certificates and signatures that are allowed to stay during the
	// initialization of the server.
	SecureBoot BIOSProfileSecureBoot `json:"secure_boot" yaml:"secure_boot"`

	// Timings of the automated deployment that deviate from the defaults for the
	// servers that the BIOS profile applies to.
	Deployment ServerDeploymentSettings `json:"deployment,omitzero" yaml:"deployment,omitempty"`
}

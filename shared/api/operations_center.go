package api

const (
	APIVersion string = "1.0"
	APIStatus  string = "devel"
)

// ServerUntrusted represents a server configuration for an untrusted client
//
// swagger:model
type ServerUntrusted struct {
	// Support status of the current API (one of `devel`, `stable` or `deprecated`)
	// Read only: true
	// Example: devel
	APIStatus string `json:"api_status" yaml:"api_status"`

	// API version number
	// Read only: true
	// Example: 1.0
	APIVersion string `json:"api_version" yaml:"api_version"`

	// Authentication protocol of a trusted client (one of `tls`, `oidc` or `unix`), `untrusted` otherwise.
	// A metrics only certificate also reports `tls`, even though it can only read the metrics.
	// Read only: true
	// Example: untrusted
	Auth string `json:"auth" yaml:"auth"`

	// List of supported authentication methods. It contains `oidc` only if OIDC
	// is configured.
	// Read only: true
	// Example: ["oidc","tls"]
	AuthMethods []string `json:"auth_methods" yaml:"auth_methods"`

	// The current API user identifier
	// Read only: true
	// Example: user@example.com
	AuthUserName string `json:"auth_user_name" yaml:"auth_user_name"`

	// Server version number
	// Read only: true
	// Example: 1.0.0
	ServerVersion string `json:"server_version" yaml:"server_version"`
}

// ServerEnvironment represents the read-only environment of the server answering the request.
//
// swagger:model
type ServerEnvironment struct {
	// Whether the server is a member of an Operations Center cluster
	// Read only: true
	// Example: true
	ServerClustered bool `json:"server_clustered" yaml:"server_clustered"`

	// Name of the cluster member answering the request, `operations-center` if not clustered.
	// A member reports its cluster address, if its name is not known yet.
	// Read only: true
	// Example: oc01
	ServerName string `json:"server_name" yaml:"server_name"`

	// Cluster address of the member answering the request, empty if not clustered
	// Read only: true
	// Example: 192.0.2.11:8443
	ServerAddress string `json:"server_address" yaml:"server_address"`

	// Primary applications that this Operations Center can deploy. The list
	// depends on the operating system of Operations Center. On Hypervisor OS, it
	// does not contain `incus`. The first one is the default.
	// Read only: true
	// Example: ["incus-lts-7.0", "migration-manager", "operations-center"]
	DeployableApplications []string `json:"deployable_applications" yaml:"deployable_applications"`
}

// ServerTrusted represents a server configuration for a trusted client
//
// swagger:model
type ServerTrusted struct {
	ServerUntrusted `yaml:",inline"`

	// Environment of the server, only returned to trusted clients
	// Read only: true
	Environment *ServerEnvironment `json:"environment,omitempty" yaml:"environment,omitempty"`
}

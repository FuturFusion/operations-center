package system

// NetworkLocal represents the network configuration of this member.
//
// swagger:model
type NetworkLocal struct {
	NetworkLocalPut `yaml:",inline"`
}

// NetworkLocalPut represents the fields available for an update of the
// network configuration of this member.
//
// swagger:model
type NetworkLocalPut struct {
	// Address and port to bind the REST API to.
	RestServerAddress string `json:"rest_server_address" yaml:"rest_server_address"`

	// Address and port of this member for the communication within the
	// Operations Center cluster. Enabling or joining a cluster uses it if the
	// request has no address. It cannot be changed while the member is in a
	// cluster.
	ClusterAddress string `json:"cluster_address" yaml:"cluster_address"`
}

// SettingsLocal represents the system settings of this member.
//
// swagger:model
type SettingsLocal struct {
	SettingsLocalPut `yaml:",inline"`
}

// SettingsLocalPut represents the fields available for an update of the
// system settings of this member.
//
// swagger:model
type SettingsLocalPut struct {
	// Log level of Operations Center. Empty means `WARN`.
	// Enum: ["","TRACE","DEBUG","INFO","WARN","ERROR"]
	LogLevel string `json:"log_level" yaml:"log_level"`

	// Log levels per component. They override `log_level`. The keys are component
	// names. A level of a component also applies to all of its children.
	// Example: {"provisioning": "DEBUG"}
	LogLevels map[string]string `json:"log_levels" yaml:"log_levels"`

	// Enable the pprof debug endpoints under `/internal/debug/pprof`.
	// Example: false
	PprofEnabled bool `json:"pprof_enabled" yaml:"pprof_enabled"`

	// Enable the metrics endpoint `/1.0/metrics`.
	// Example: true
	MetricsEnabled bool `json:"metrics_enabled" yaml:"metrics_enabled"`

	// Components that expose metrics. Enabling a component also enables all of its
	// children.
	// Example: ["runtime"]
	MetricsComponents []string `json:"metrics_components" yaml:"metrics_components"`
}

// BackupPost represents the options for the creation of a system backup.
//
// swagger:model
type BackupPost struct {
	// Complete includes the images and the cached update files in the backup.
	// Example: false
	Complete bool `json:"complete" yaml:"complete"`

	// WithImages includes the images in the backup.
	// Example: false
	WithImages bool `json:"with_images" yaml:"with_images"`

	// WithUpdates includes the cached update files in the backup.
	// Example: false
	WithUpdates bool `json:"with_updates" yaml:"with_updates"`
}

package api

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net/url"
	"time"

	incusapi "github.com/lxc/incus/v7/shared/api"
)

// ClusterStatus is the status of a cluster from the point of view of
// Operations Center.
type ClusterStatus string

const (
	ClusterStatusUnknown ClusterStatus = "unknown"
	ClusterStatusPending ClusterStatus = "pending"
	ClusterStatusReady   ClusterStatus = "ready"
)

var ClusterStatuses = map[ClusterStatus]struct{}{
	ClusterStatusUnknown: {},
	ClusterStatusPending: {},
	ClusterStatusReady:   {},
}

func (s ClusterStatus) String() string {
	return string(s)
}

// MarshalText implements the encoding.TextMarshaler interface.
func (s ClusterStatus) MarshalText() ([]byte, error) {
	return []byte(s), nil
}

// UnmarshalText implements the encoding.TextUnmarshaler interface.
func (s *ClusterStatus) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		*s = ClusterStatusUnknown
		return nil
	}

	_, ok := ClusterStatuses[ClusterStatus(text)]
	if !ok {
		return fmt.Errorf("%q is not a valid server status", string(text))
	}

	*s = ClusterStatus(text)

	return nil
}

// Value implements the sql driver.Valuer interface.
func (s ClusterStatus) Value() (driver.Value, error) {
	return string(s), nil
}

// Scan implements the sql.Scanner interface.
func (s *ClusterStatus) Scan(value any) error {
	if value == nil {
		return fmt.Errorf("null is not a valid cluster status")
	}

	switch v := value.(type) {
	case string:
		return s.UnmarshalText([]byte(v))

	case []byte:
		return s.UnmarshalText(v)

	default:
		return fmt.Errorf("type %T is not supported for cluster status", value)
	}
}

type ClusterDeleteMode string

const (
	ClusterDeleteModeNormal       ClusterDeleteMode = "normal"
	ClusterDeleteModeForce        ClusterDeleteMode = "force"
	ClusterDeleteModeFactoryReset ClusterDeleteMode = "factory-reset"
)

var ClusterDeleteModes = map[ClusterDeleteMode]struct{}{
	ClusterDeleteModeNormal:       {},
	ClusterDeleteModeForce:        {},
	ClusterDeleteModeFactoryReset: {},
}

func (s ClusterDeleteMode) String() string {
	return string(s)
}

type ClusterUpdateInProgressStatus struct {
	// Kind of the cluster wide operation that is in progress. Empty means that
	// no operation is in progress. `error` means that the operation failed
	// permanently, see `error`.
	InProgress ClusterUpdateInProgress `json:"in_progress" yaml:"in_progress"`

	// Error description, if the cluster update failed permanently.
	Error string `json:"error" yaml:"error"`

	// Progress information for the user in plain text.
	// Example: [3/20] Evacuating server xyz
	StatusDescription *string `json:"status_description,omitempty" yaml:"status_description"`

	// Names of the servers that still need a reboot as part of the ongoing
	// operation. Operations Center removes a server from the list as soon as it
	// triggers its reboot. This field is read only and calculated.
	PendingReboot []string `json:"pending_reboot" yaml:"pending_reboot"`

	// Names of the applications that the ongoing update is restricted to. If
	// empty, the update is not restricted to applications.
	// Example: ["incus"]
	Applications []string `json:"applications,omitempty" yaml:"applications,omitempty"`

	// True if the ongoing update is restricted to the operating system. The
	// installed applications stay on their version.
	OSOnly bool `json:"os_only,omitempty" yaml:"os_only,omitempty"`

	// Time of the last update of this information in RFC3339 format.
	// Example: 2024-11-12T16:15:00Z
	LastUpdated time.Time `json:"last_updated" yaml:"last_updated"`
}

// ClusterUpdateInProgress is the kind of the cluster wide operation that is in progress.
//
// Enum: ["","applying updates","applying updates with reboot","restarting servers","rolling reboot","error"]
//
// Empty means that no operation is in progress.
type ClusterUpdateInProgress string

const (
	ClusterUpdateInProgressInactive              ClusterUpdateInProgress = ""
	ClusterUpdateInProgressApplyUpdate           ClusterUpdateInProgress = "applying updates"
	ClusterUpdateInProgressApplyUpdateWithReboot ClusterUpdateInProgress = "applying updates with reboot"
	ClusterUpdateInProgressRollingRestart        ClusterUpdateInProgress = "restarting servers"
	ClusterUpdateInProgressRollingReboot         ClusterUpdateInProgress = "rolling reboot"
	ClusterUpdateInProgressError                 ClusterUpdateInProgress = "error"
)

// ClusterUpdatesInProgress are the known values except ClusterUpdateInProgressInactive.
var ClusterUpdatesInProgress = map[ClusterUpdateInProgress]struct{}{
	ClusterUpdateInProgressApplyUpdate:           {},
	ClusterUpdateInProgressApplyUpdateWithReboot: {},
	ClusterUpdateInProgressRollingRestart:        {},
	ClusterUpdateInProgressRollingReboot:         {},
	ClusterUpdateInProgressError:                 {},
}

// ClusterUpdateStatus contains the update status of each server of the cluster
// as well as an aggregated cluster update status.
type ClusterUpdateStatus struct {
	// Names of the servers of the cluster that need an update. If empty, all
	// servers are up to date.
	NeedsUpdate []string `json:"needs_update,omitempty" yaml:"needs_update"`

	// Names of the servers of the cluster that need a reboot. If empty, no
	// server needs a reboot.
	NeedsReboot []string `json:"needs_reboot,omitempty" yaml:"needs_reboot"`

	// Names of the servers of the cluster that are in maintenance, for example
	// because they are evacuated. If empty, no server is in maintenance.
	InMaintenance []string `json:"in_maintenance,omitempty" yaml:"in_maintenance"`

	// Status of an ongoing cluster wide update, if any.
	InProgressStatus ClusterUpdateInProgressStatus `json:"in_progress_status" yaml:"in_progress_status"`
}

// Value implements the sql driver.Valuer interface.
func (c ClusterUpdateStatus) Value() (driver.Value, error) {
	// Don't persist calculated fields in the DB.
	clusterUpdateStatus := c

	clusterUpdateStatus.NeedsUpdate = nil
	clusterUpdateStatus.NeedsReboot = nil
	clusterUpdateStatus.InMaintenance = nil
	clusterUpdateStatus.InProgressStatus.StatusDescription = nil
	clusterUpdateStatus.InProgressStatus.PendingReboot = nil

	return json.Marshal(clusterUpdateStatus)
}

// Scan implements the sql.Scanner interface.
func (c *ClusterUpdateStatus) Scan(value any) error {
	if value == nil {
		return fmt.Errorf("null is not a valid cluster update in progress status")
	}

	switch v := value.(type) {
	case string:
		if len(v) == 0 {
			*c = ClusterUpdateStatus{}
			return nil
		}

		return json.Unmarshal([]byte(v), c)

	case []byte:
		if len(v) == 0 {
			*c = ClusterUpdateStatus{}
			return nil
		}

		return json.Unmarshal(v, c)

	default:
		return fmt.Errorf("type %T is not supported for cluster update in progress status", value)
	}
}

type ClusterConfigRollingRestart struct {
	// Time to wait between the restore of a server and the evacuation of the
	// next server, as a duration string, for example `15m`. Empty means 1
	// minute. Set it if `restore_mode` is empty. This gives the cluster enough
	// time to move the evacuated instances back to their original server.
	PostRestoreDelay string `json:"post_restore_delay" yaml:"post_restore_delay"`

	// Mode of the Incus restore operation. Empty (the default) moves the
	// evacuated instances back to the server. `skip` does not move the
	// evacuated instances back.
	// Example: skip
	RestoreMode string `json:"restore_mode" yaml:"restore_mode"`
}

// ClusterConfig contains cluster wide configuration used by Operations Center
// when interacting with the cluster.
type ClusterConfig struct {
	RollingRestart ClusterConfigRollingRestart `json:"rolling_restart" yaml:"rolling_restart"`
}

func (c ClusterConfig) Value() (driver.Value, error) {
	return json.Marshal(c)
}

func (c *ClusterConfig) Scan(value any) error {
	if value == nil {
		return fmt.Errorf("null is not a valid cluster config")
	}

	switch v := value.(type) {
	case string:
		if len(v) == 0 {
			*c = ClusterConfig{}
			return nil
		}

		return json.Unmarshal([]byte(v), c)

	case []byte:
		if len(v) == 0 {
			*c = ClusterConfig{}
			return nil
		}

		return json.Unmarshal(v, c)

	default:
		return fmt.Errorf("type %T is not supported for cluster config", value)
	}
}

// ClusterPut defines the updatable part of a cluster of servers running
// Hypervisor OS.
//
// swagger:model
type ClusterPut struct {
	// URL, hostname or IP address that users use to reach the cluster, for
	// example the address of a load balancer in front of the cluster.
	// Operations Center shows this value, but it does not use it to connect.
	// Operations Center connects to the `connection_url` of each server of the
	// cluster.
	// Example: https://incus.local:6443
	ConnectionURL string `json:"connection_url" yaml:"connection_url"`

	// Update channel that the cluster follows.
	// Example: stable
	Channel string `json:"channel" yaml:"channel"`

	// Description of the cluster.
	// Example: Lab cluster with limited resources.
	Description string `json:"description" yaml:"description"`

	// Properties of the cluster as key/value pairs.
	// Example (in YAML notation for readability):
	//   properties:
	//     env: lab
	Properties ConfigMap `json:"properties" yaml:"properties"`

	// Configuration that Operations Center uses when it interacts with the
	// cluster, for example the delays during the evacuation and the restore of the
	// servers of the cluster.
	Config ClusterConfig `json:"config" yaml:"config"`
}

// Cluster defines a cluster of servers running Hypervisor OS.
//
// swagger:model
type Cluster struct {
	ClusterPut `yaml:",inline"`

	// Name of the cluster.
	// Example: MyCluster
	Name string `json:"name" yaml:"name"`

	// Certificate of the cluster endpoint in PEM encoded format.
	// Example:
	//	-----BEGIN CERTIFICATE-----
	//	...
	//	-----END CERTIFICATE-----
	Certificate string `json:"certificate" yaml:"certificate"`

	// Fingerprint in SHA256 format of the certificate.
	// Example: fd200419b271f1dc2a5591b693cc5774b7f234e1ff8c6b78ad703b6888fe2b69
	Fingerprint string `json:"fingerprint" yaml:"fingerprint"`

	// Status of the cluster from the point of view of Operations Center.
	// Enum: unknown,pending,ready
	// Example: pending
	Status ClusterStatus `json:"status" yaml:"status"`

	// Aggregated update state of the cluster. It is the lowest state of all
	// servers of the cluster. It also contains details about an ongoing cluster
	// wide update, if any.
	UpdateStatus ClusterUpdateStatus `json:"update_status" yaml:"update_status"`

	// Time of the last update of this information in RFC3339 format.
	// Example: 2024-11-12T16:15:00Z
	LastUpdated time.Time `json:"last_updated" yaml:"last_updated"`
}

// ClusterPost represents the fields available for a new cluster of servers running Hypervisor OS.
//
// swagger:model
type ClusterPost struct {
	Cluster `yaml:",inline"`

	// Names of the servers that belong to the cluster.
	// Example: ["server1", "server2"]
	ServerNames []string `json:"server_names" yaml:"server_names"`

	// Expected type of the servers. Creating the cluster fails if the servers do
	// not all have this type.
	// Enum: unknown,incus,incus-lts-7.0,migration-manager,operations-center
	ServerType ServerType `json:"server_type" yaml:"server_type"`

	// Configuration of each Hypervisor OS service that Operations Center
	// configures on the servers. Operations Center passes the settings to
	// Hypervisor OS without changes. For the available settings, see the
	// service API definitions in
	// https://github.com/lxc/incus-os/tree/main/incus-osd/api.
	ServicesConfig map[string]any `json:"services_config" yaml:"services_config"`

	// Seed configuration of the application. Operations Center applies it after
	// it creates the cluster. The content depends on the application.
	ApplicationSeedConfig map[string]any `json:"application_seed_config" yaml:"application_seed_config"`

	// Name of a cluster template to create the cluster from. If it is not empty,
	// Operations Center uses the cluster template and ignores
	// `services_config` and `application_seed_config`. If the cluster template
	// does not exist, the request fails.
	ClusterTemplate string `json:"cluster_template" yaml:"cluster_template"`

	// Values for the variables of the cluster template.
	ClusterTemplateVariableValues ConfigMap `json:"cluster_template_variable_values" yaml:"cluster_template_variable_values"`
}

// ClusterCertificatePut represents the certificate and key pair for all cluster members.
//
// swagger:model
type ClusterCertificatePut struct {
	// The new certificate (X509 PEM encoded) for the cluster.
	// Example: X509 PEM certificate
	ClusterCertificate string `json:"cluster_certificate" yaml:"cluster_certificate"`

	// The new PEM encoded private key for the cluster.
	// Example: PEM private key
	ClusterCertificateKey string `json:"cluster_certificate_key" yaml:"cluster_certificate_key"`
}

// ClusterBulkUpdateAction is the action of a bulk update of a cluster.
//
// Enum: add_network_interface_vlan_tags,remove_network_interface_vlan_tags,update_system_logging,update_system_kernel,add_application,add_iscsi_storage_target,remove_iscsi_storage_target,add_multipath_storage_target,remove_multipath_storage_target,add_nvme_storage_target,remove_nvme_storage_target,update_lvm_config
//
// The cluster reference in the documentation describes the arguments of each
// action.
type ClusterBulkUpdateAction string

const (
	ClusterBulkUpdateActionInvalid                        ClusterBulkUpdateAction = ""
	ClusterBulkUpdateActionAddNetworkInterfaceVLANTags    ClusterBulkUpdateAction = "add_network_interface_vlan_tags"
	ClusterBulkUpdateActionRemoveNetworkInterfaceVLANTags ClusterBulkUpdateAction = "remove_network_interface_vlan_tags"
	ClusterBulkUpdateActionUpdateSystemLogging            ClusterBulkUpdateAction = "update_system_logging"
	ClusterBulkUpdateActionUpdateSystemKernel             ClusterBulkUpdateAction = "update_system_kernel"
	ClusterBulkUpdateActionAddApplication                 ClusterBulkUpdateAction = "add_application"
	ClusterBulkUpdateActionAddISCSIStorageTarget          ClusterBulkUpdateAction = "add_iscsi_storage_target"
	ClusterBulkUpdateActionRemoveISCSIStorageTarget       ClusterBulkUpdateAction = "remove_iscsi_storage_target"
	ClusterBulkUpdateActionAddMultipathStorageTarget      ClusterBulkUpdateAction = "add_multipath_storage_target"
	ClusterBulkUpdateActionRemoveMultipathStorageTarget   ClusterBulkUpdateAction = "remove_multipath_storage_target"
	ClusterBulkUpdateActionAddNVMEStorageTarget           ClusterBulkUpdateAction = "add_nvme_storage_target"
	ClusterBulkUpdateActionRemoveNVMEStorageTarget        ClusterBulkUpdateAction = "remove_nvme_storage_target"
	ClusterBulkUpdateActionUpdateLVMConfig                ClusterBulkUpdateAction = "update_lvm_config"
)

// ClusterBulkUpdateLVMConfig holds the arguments of the bulk update action
// update_lvm_config. It only contains the LVM settings that Hypervisor OS
// applies without a restart of the LVM service.
type ClusterBulkUpdateLVMConfig struct {
	// If true, LVM does not send discard (TRIM) requests for the space it frees
	// on the physical volumes. Use it on storage arrays where discards are slow
	// or not supported. Required.
	// Example: true
	SkipDiscards *bool `json:"skip_discards" yaml:"skip_discards"`
}

// ClusterAddServersPost represents a cluster add servers request containing
// the names of the servers to be added to the cluster.
//
// swagger:model
type ClusterAddServersPost struct {
	// Names of the servers to be added to the cluster.
	// Example: ["server1", "server2"]
	ServerNames []string `json:"server_names" yaml:"server_names"`

	// If set to true, the post join operations (namely the creation of the local storage volumes for backups,
	// images and logs) are skipped.
	SkipPostJoinOperations bool `json:"skip_post_join_operations" yaml:"skip_post_join_operations"`

	// If set to true, the Hypervisor OS services configuration (LVM, iSCSI, multipath, NVMe, Ceph, LINSTOR,
	// OVN) is copied from an existing member of the cluster to the servers to be added, before they join the
	// cluster. Member dependent addresses, such as the LINSTOR listen address and the OVN tunnel address, are
	// adapted for each added server.
	CopyServicesConfig bool `json:"copy_services_config" yaml:"copy_services_config"`
}

// ClusterRemoveServersPost represents a remove server from a cluster request
// containing the name of the server to be removed from the cluster.
//
// swagger:model
type ClusterRemoveServersPost struct {
	// Names of the servers to remove from the cluster.
	// Example: ["server1"]
	ServerNames []string `json:"server_names" yaml:"server_names"`

	// If set to true, the servers are removed from the cluster even if they are unreachable
	// or not evacuated. Local instances and custom storage volumes of the removed servers
	// are lost and the removed servers are not factory reset. Operations Center keeps the
	// server records, but the servers are no longer part of the cluster.
	// Example: false
	Force bool `json:"force" yaml:"force"`
}

type ClusterMemberConfigKey = incusapi.ClusterMemberConfigKey

// ClusterBulkUpdatePost represents a cluster bulk update request containing
// the action and its arguments.
//
// swagger:model
type ClusterBulkUpdatePost struct {
	// Action to run on all servers of the cluster.
	Action ClusterBulkUpdateAction `json:"action" yaml:"action"`

	// Arguments of the action. This field is required. The structure depends on
	// the action. See the bulk operations in the cluster reference of the
	// documentation for the arguments of each action.
	Arguments *json.RawMessage `json:"arguments" yaml:"arguments"`
}

// ClusterUpdatePost represents a cluster update request.
//
// swagger:model
type ClusterUpdatePost struct {
	// Reboot the servers one after the other after the update. If it is `false`,
	// Operations Center only applies the updates. An update of the operating
	// system then needs a reboot later.
	Reboot bool `json:"reboot" yaml:"reboot"`

	// Restrict the update to these applications and leave the operating system as
	// it is. Each application must be installed on at least one server. Operations
	// Center skips the servers without it. If it is empty, the update is not
	// restricted to applications. It cannot be combined with `reboot` or `os_only`
	// set to `true`.
	// Example: ["incus"]
	Applications []string `json:"applications" yaml:"applications"`

	// Restrict the update to the operating system and leave the installed
	// applications at their current version. It cannot be combined with
	// `applications`.
	OSOnly bool `json:"os_only" yaml:"os_only"`
}

// ClusterFilter holds the query parameters to filter the list of clusters.
type ClusterFilter struct {
	Expression *string
}

// AppendToURLValues adds the fields of the filter that are not empty to query.
// It returns query.
func (f ClusterFilter) AppendToURLValues(query url.Values) url.Values {
	if f.Expression != nil {
		query.Add("filter", *f.Expression)
	}

	return query
}

// ClusterFilterFromURLValues reads the filter from the query parameters.
func ClusterFilterFromURLValues(query url.Values) ClusterFilter {
	var filter ClusterFilter

	if query.Get("filter") != "" {
		filter.Expression = new(query.Get("filter"))
	}

	return filter
}

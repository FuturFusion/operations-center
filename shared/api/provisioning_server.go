package api

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus-os/incus-osd/api/images"
	incusapi "github.com/lxc/incus/v7/shared/api"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/util/ptr"
)

// ServerType is the primary application that runs on a server.
type ServerType string

const ServerNameOperationsCenter = "operations-center"

const (
	ServerTypeUnknown          ServerType = "unknown"
	ServerTypeIncus            ServerType = "incus"
	ServerTypeIncusLTS70       ServerType = "incus-lts-7.0"
	ServerTypeMigrationManager ServerType = "migration-manager"
	ServerTypeOperationsCenter ServerType = "operations-center"
)

var serverTypes = map[ServerType]struct{}{
	ServerTypeUnknown:          {},
	ServerTypeIncus:            {},
	ServerTypeIncusLTS70:       {},
	ServerTypeMigrationManager: {},
	ServerTypeOperationsCenter: {},
}

func (s ServerType) String() string {
	return string(s)
}

// IsIncus reports whether the server type is one of the Incus kinds.
func (s ServerType) IsIncus() bool {
	return s == ServerTypeIncus || s == ServerTypeIncusLTS70
}

// MarshalText implements the encoding.TextMarshaler interface.
func (s ServerType) MarshalText() ([]byte, error) {
	return []byte(s), nil
}

// UnmarshalText implements the encoding.TextUnmarshaler interface.
func (s *ServerType) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		*s = ServerTypeUnknown
		return nil
	}

	_, ok := serverTypes[ServerType(text)]
	if !ok {
		return fmt.Errorf("%q is not a valid server type", string(text))
	}

	*s = ServerType(text)

	return nil
}

// Value implements the sql driver.Valuer interface.
func (s ServerType) Value() (driver.Value, error) {
	return string(s), nil
}

// Scan implements the sql.Scanner interface.
func (s *ServerType) Scan(value any) error {
	if value == nil {
		return fmt.Errorf("null is not a valid server type")
	}

	switch v := value.(type) {
	case string:
		return s.UnmarshalText([]byte(v))

	case []byte:
		return s.UnmarshalText(v)

	default:
		return fmt.Errorf("type %T is not supported for server type", value)
	}
}

// ServerStatus is the status of a server from the point of view of Operations Center.
type ServerStatus string

const (
	ServerStatusUnknown      ServerStatus = "unknown"
	ServerStatusUnregistered ServerStatus = "unregistered"
	ServerStatusDeploying    ServerStatus = "deploying"
	ServerStatusPending      ServerStatus = "pending"
	ServerStatusReady        ServerStatus = "ready"
	ServerStatusOffline      ServerStatus = "offline"
)

var serverStatuses = map[ServerStatus]struct{}{
	ServerStatusUnknown:      {},
	ServerStatusUnregistered: {},
	ServerStatusDeploying:    {},
	ServerStatusPending:      {},
	ServerStatusReady:        {},
	ServerStatusOffline:      {},
}

func (s ServerStatus) String() string {
	return string(s)
}

// MarshalText implements the encoding.TextMarshaler interface.
func (s ServerStatus) MarshalText() ([]byte, error) {
	return []byte(s), nil
}

// UnmarshalText implements the encoding.TextUnmarshaler interface.
func (s *ServerStatus) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		*s = ServerStatusUnknown
		return nil
	}

	_, ok := serverStatuses[ServerStatus(text)]
	if !ok {
		return fmt.Errorf("%q is not a valid server status", string(text))
	}

	*s = ServerStatus(text)

	return nil
}

// Value implements the sql driver.Valuer interface.
func (s ServerStatus) Value() (driver.Value, error) {
	return string(s), nil
}

// Scan implements the sql.Scanner interface.
func (s *ServerStatus) Scan(value any) error {
	if value == nil {
		return fmt.Errorf("null is not a valid server status")
	}

	switch v := value.(type) {
	case string:
		return s.UnmarshalText([]byte(v))

	case []byte:
		return s.UnmarshalText(v)

	default:
		return fmt.Errorf("type %T is not supported for server status", value)
	}
}

// ServerStatusDetail gives additional information about the status of a server.
type ServerStatusDetail string

const (
	ServerStatusDetailNone ServerStatusDetail = ""

	ServerStatusDetailUnregisteredDeploymentFailed   ServerStatusDetail = "deployment failed"
	ServerStatusDetailUnregisteredDeploymentCanceled ServerStatusDetail = "deployment canceled"

	ServerStatusDetailDeployingPreparing       ServerStatusDetail = "preparing"
	ServerStatusDetailDeployingConfiguringBIOS ServerStatusDetail = "configuring BIOS"
	ServerStatusDetailDeployingAttachingMedia  ServerStatusDetail = "attaching installation media"
	ServerStatusDetailDeployingInstalling      ServerStatusDetail = "installing"
	ServerStatusDetailDeployingFinalizing      ServerStatusDetail = "finalizing"
	ServerStatusDetailDeployingCanceling       ServerStatusDetail = "canceling"

	ServerStatusDetailPendingRegistering   ServerStatusDetail = "registering"
	ServerStatusDetailPendingReconfiguring ServerStatusDetail = "re-configuring"

	ServerStatusDetailReadyUpdatingOS          ServerStatusDetail = "updating"
	ServerStatusDetailReadyUpdatingApplication ServerStatusDetail = "updating application"
	ServerStatusDetailReadyEvacuating          ServerStatusDetail = "evacuating"
	ServerStatusDetailReadyRestoring           ServerStatusDetail = "restoring"

	ServerStatusDetailOfflineRebooting    ServerStatusDetail = "rebooting"
	ServerStatusDetailOfflineShutdown     ServerStatusDetail = "shut down"
	ServerStatusDetailOfflineUnresponsive ServerStatusDetail = "unresponsive"
)

var serverStatusDetails = map[ServerStatusDetail]struct{}{
	ServerStatusDetailNone:                           {},
	ServerStatusDetailUnregisteredDeploymentFailed:   {},
	ServerStatusDetailUnregisteredDeploymentCanceled: {},
	ServerStatusDetailDeployingPreparing:             {},
	ServerStatusDetailDeployingConfiguringBIOS:       {},
	ServerStatusDetailDeployingAttachingMedia:        {},
	ServerStatusDetailDeployingInstalling:            {},
	ServerStatusDetailDeployingFinalizing:            {},
	ServerStatusDetailDeployingCanceling:             {},
	ServerStatusDetailPendingRegistering:             {},
	ServerStatusDetailPendingReconfiguring:           {},
	ServerStatusDetailReadyUpdatingOS:                {},
	ServerStatusDetailReadyUpdatingApplication:       {},
	ServerStatusDetailReadyEvacuating:                {},
	ServerStatusDetailReadyRestoring:                 {},
	ServerStatusDetailOfflineRebooting:               {},
	ServerStatusDetailOfflineShutdown:                {},
	ServerStatusDetailOfflineUnresponsive:            {},
}

// serverStatusDetailsBritish maps the British spelling, which is still
// accepted as input for backward compatibility, to the American spelling.
var serverStatusDetailsBritish = map[ServerStatusDetail]ServerStatusDetail{
	"deployment cancelled": ServerStatusDetailUnregisteredDeploymentCanceled,
	"cancelling":           ServerStatusDetailDeployingCanceling,
}

func (s ServerStatusDetail) String() string {
	return string(s)
}

// MarshalText implements the encoding.TextMarshaler interface.
func (s ServerStatusDetail) MarshalText() ([]byte, error) {
	return []byte(s), nil
}

// UnmarshalText implements the encoding.TextUnmarshaler interface.
func (s *ServerStatusDetail) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		*s = ServerStatusDetailNone
		return nil
	}

	detail := ServerStatusDetail(text)
	american, ok := serverStatusDetailsBritish[detail]
	if ok {
		detail = american
	}

	_, ok = serverStatusDetails[detail]
	if !ok {
		return fmt.Errorf("%q is not a valid server status", string(text))
	}

	*s = detail

	return nil
}

// Value implements the sql driver.Valuer interface.
func (s ServerStatusDetail) Value() (driver.Value, error) {
	return string(s), nil
}

// Scan implements the sql.Scanner interface.
func (s *ServerStatusDetail) Scan(value any) error {
	if value == nil {
		return fmt.Errorf("null is not a valid server status detail")
	}

	switch v := value.(type) {
	case string:
		return s.UnmarshalText([]byte(v))

	case []byte:
		return s.UnmarshalText(v)

	default:
		return fmt.Errorf("type %T is not supported for server status detail", value)
	}
}

type HardwareData struct {
	incusapi.Resources
}

// Value implements the sql driver.Valuer interface.
func (h HardwareData) Value() (driver.Value, error) {
	return json.Marshal(h)
}

// Scan implements the sql.Scanner interface.
func (h *HardwareData) Scan(value any) error {
	if value == nil {
		return fmt.Errorf("null is not a valid hardware data")
	}

	switch v := value.(type) {
	case string:
		if len(v) == 0 {
			*h = HardwareData{}
			return nil
		}

		return json.Unmarshal([]byte(v), h)

	case []byte:
		if len(v) == 0 {
			*h = HardwareData{}
			return nil
		}

		return json.Unmarshal(v, h)

	default:
		return fmt.Errorf("type %T is not supported for hardware data", value)
	}
}

type OSData struct {
	// Network data of the operating system of the server, in the same form as the
	// IncusOS network API returns it.
	Network incusosapi.SystemNetwork `json:"network" yaml:"network"`

	// Security data of the operating system of the server, in the same form as the
	// IncusOS security API returns it.
	Security incusosapi.SystemSecurity `json:"security" yaml:"security"`

	// Storage data of the operating system of the server, in the same form as the
	// IncusOS storage API returns it.
	Storage incusosapi.SystemStorage `json:"storage" yaml:"storage"`
}

// Value implements the sql driver.Valuer interface.
func (h OSData) Value() (driver.Value, error) {
	return json.Marshal(h)
}

// Scan implements the sql.Scanner interface.
func (h *OSData) Scan(value any) error {
	if value == nil {
		return fmt.Errorf("null is not a valid OS data")
	}

	switch v := value.(type) {
	case string:
		if len(v) == 0 {
			*h = OSData{}
			return nil
		}

		return json.Unmarshal([]byte(v), h)

	case []byte:
		if len(v) == 0 {
			*h = OSData{}
			return nil
		}

		return json.Unmarshal(v, h)

	default:
		return fmt.Errorf("type %T is not supported for OS data", value)
	}
}

// ServerVersionData defines the version information for a server including
// the OS and all its applications.
//
// swagger:model
type ServerVersionData struct {
	// Version information for the operating system.
	OS OSVersionData `json:"os" yaml:"os"`

	// Version information for the installed applications.
	Applications []ApplicationVersionData `json:"applications" yaml:"applications"`

	// The channel the server follows for updates.
	UpdateChannel string `json:"update_channel" yaml:"update_channel"`

	// True if an update is available for the operating system or for any of the
	// applications. Operations Center calculates this value.
	NeedsUpdate *bool `json:"needs_update,omitempty" yaml:"needs_update"`

	// True if the server needs a reboot. Operations Center takes this value from
	// `os.needs_reboot`.
	NeedsReboot *bool `json:"needs_reboot,omitempty" yaml:"needs_reboot"`

	// Maintenance state of the server. Operations Center takes this value from
	// the Incus application. The values are: 0 not in maintenance, 1 evacuating,
	// 2 evacuated, 3 restoring.
	InMaintenance *InMaintenanceState `json:"in_maintenance,omitempty" yaml:"in_maintenance"`
}

// InMaintenanceState is the maintenance state of a server or an application.
//
// Enum: 0,1,2,3
//
// The values are: 0 not in maintenance, 1 evacuating, 2 evacuated, 3 restoring.
type InMaintenanceState int

const (
	NotInMaintenance        InMaintenanceState = 0
	InMaintenanceEvacuating InMaintenanceState = 1
	InMaintenanceEvacuated  InMaintenanceState = 2
	InMaintenanceRestoring  InMaintenanceState = 3
)

func (m *InMaintenanceState) String() string {
	if m == nil {
		return "not in maintenance"
	}

	switch *m {
	case NotInMaintenance:
		return "not in maintenance"

	case InMaintenanceEvacuating:
		return "evacuating"

	case InMaintenanceEvacuated:
		return "evacuated"

	case InMaintenanceRestoring:
		return "restoring"

	default:
		return "not in maintenance"
	}
}

// OSVersionData defines a single version information for the OS.
//
// swagger:model
type OSVersionData struct {
	// Name of the software component.
	// Example: IncusOS
	Name string `json:"name" yaml:"name"`

	// Version string.
	// Example: 202512250102
	Version string `json:"version" yaml:"version"`

	// Version that becomes active with the next reboot. If it differs from
	// `version`, the server has applied an update, but it has not rebooted yet.
	// Example: 202512250102
	VersionNext string `json:"version_next" yaml:"version_next"`

	// Most recent version of the operating system in the update channel of the
	// server.
	AvailableVersion *string `json:"available_version,omitempty" yaml:"available_version,omitempty"`

	// True if the server reports that it needs a reboot. Currently, a server
	// reports this only if `version_next` differs from `version`. Later
	// versions might report other reasons.
	NeedsReboot bool `json:"needs_reboot" yaml:"needs_reboot"`

	// True if `available_version` is newer than `version_next`. If
	// `version_next` is empty, Operations Center compares with `version`.
	NeedsUpdate *bool `json:"needs_update,omitempty" yaml:"needs_update,omitempty"`
}

// ApplicationVersionData defines a single version information for an application.
//
// swagger:model
type ApplicationVersionData struct {
	// Name of the software component.
	// Example: IncusOS
	Name string `json:"name" yaml:"name"`

	// Version string.
	// Example: 202512250102
	Version string `json:"version" yaml:"version"`

	// Version of the application in a form for humans.
	// Example: 7.0.0 [202511041800]
	FriendlyVersion string `json:"friendly_version,omitzero" yaml:"friendly_version"`

	// Most recent version of the application in the update channel of the
	// server.
	AvailableVersion *string `json:"available_version,omitempty" yaml:"available_version,omitempty"`

	// True if `available_version` is newer than `version`.
	NeedsUpdate *bool `json:"needs_update,omitempty" yaml:"needs_update,omitempty"`

	// Maintenance state of the application, for example for Incus after an
	// evacuation. The values are: 0 not in maintenance, 1 evacuating,
	// 2 evacuated, 3 restoring.
	InMaintenance InMaintenanceState `json:"in_maintenance" yaml:"in_maintenance"`
}

// Value implements the sql driver.Valuer interface.
func (s ServerVersionData) Value() (driver.Value, error) {
	// Don't persist calculated fields in the DB.
	serverVersion := s

	serverVersion.NeedsUpdate = nil
	serverVersion.NeedsReboot = nil
	serverVersion.InMaintenance = nil
	serverVersion.OS.AvailableVersion = nil
	serverVersion.OS.NeedsUpdate = nil
	for i := range serverVersion.Applications {
		serverVersion.Applications[i].AvailableVersion = nil
		serverVersion.Applications[i].NeedsUpdate = nil
	}

	return json.Marshal(serverVersion)
}

// Scan implements the sql.Scanner interface.
func (s *ServerVersionData) Scan(value any) error {
	if value == nil {
		return fmt.Errorf("null is not a valid server version data")
	}

	switch v := value.(type) {
	case string:
		if len(v) == 0 {
			*s = ServerVersionData{}
			return nil
		}

		return json.Unmarshal([]byte(v), s)

	case []byte:
		if len(v) == 0 {
			*s = ServerVersionData{}
			return nil
		}

		return json.Unmarshal(v, s)

	default:
		return fmt.Errorf("type %T is not supported for server version data", value)
	}
}

// Compute the calculated fields of the ServerVersionData. The argument is
// expected to be a lookup map for the most recent available version
// for each component.
func (s *ServerVersionData) Compute(osName string, latestAvailableVersions map[string]string) {
	// Init calculated fields with default values, if no value is currently set.
	s.NeedsReboot = new(false)
	s.InMaintenance = new(NotInMaintenance)
	s.NeedsUpdate = new(false)
	s.OS.NeedsUpdate = new(false)
	for i := range s.Applications {
		s.Applications[i].NeedsUpdate = new(false)
	}

	// NeedsReboot is true, if OS.NeedsReboot is true.
	s.NeedsReboot = &s.OS.NeedsReboot

	// InMaintenance is the InMaintenance state of Incus.
	for _, application := range s.Applications {
		if domain.IsApplicationNameIncusKind(application.Name) {
			s.InMaintenance = &application.InMaintenance
			break
		}
	}

	// Set OS AvailableVersion and NeedUpdate.
	osLatestAvailableVersion, ok := latestAvailableVersions[osName]
	if ok {
		s.OS.AvailableVersion = &osLatestAvailableVersion

		currentOrPendingVersion := s.OS.Version
		if s.OS.VersionNext != "" {
			currentOrPendingVersion = s.OS.VersionNext
		}

		s.OS.NeedsUpdate = new(availableVersionGreaterThan(currentOrPendingVersion, osLatestAvailableVersion))
	}

	// Set per application AvailableVersion and NeedsUpdate.
	for i := range s.Applications {
		appLatestAvailableVersion, ok := latestAvailableVersions[s.Applications[i].Name]
		if ok {
			s.Applications[i].AvailableVersion = &appLatestAvailableVersion
			s.Applications[i].NeedsUpdate = new(availableVersionGreaterThan(s.Applications[i].Version, appLatestAvailableVersion))
		}
	}

	// NeedsUpdate is true, if OS.VersionNext != OS.AvailableVersion or for any application Version != AvailableVersion.
	s.NeedsUpdate = s.OS.NeedsUpdate
	if !*s.NeedsUpdate {
		for _, app := range s.Applications {
			if !*app.NeedsUpdate {
				continue
			}

			s.NeedsUpdate = app.NeedsUpdate

			break
		}
	}
}

func availableVersionGreaterThan(currentVersion string, availableVersion string) bool {
	current, err := strconv.ParseInt(currentVersion, 16, 64)
	if err != nil {
		current = math.MinInt // invalid versions are moved to the end.
	}

	available, err := strconv.ParseInt(availableVersion, 16, 64)
	if err != nil {
		available = math.MinInt // invalid versions are moved to the end.
	}

	return available > current
}

// BMCConfig defines how Operations Center connects to the BMC of a server.
type BMCConfig struct {
	// API type of the BMC. Operations Center uses it to select the adapter
	// that talks to the BMC. Empty means that the server has no BMC.
	APIType BMCAPIType `json:"api_type" yaml:"api_type"`

	// Base URL of the BMC.
	Endpoint string `json:"endpoint" yaml:"endpoint"`

	// PEM encoded certificate of the BMC. Operations Center trusts this
	// certificate for the TLS connection to the BMC.
	Certificate string `json:"certificate" yaml:"certificate"`

	// If true and `certificate` is empty, Operations Center accepts the
	// certificate that the BMC presents during the connection test and stores
	// it in `certificate`. Operations Center then sets `auto_pin_certificate`
	// to false. Otherwise, a certificate that is not trusted causes an error in
	// the connection test.
	AutoPinCertificate bool `json:"auto_pin_certificate" yaml:"auto_pin_certificate"`

	// Username to authenticate with the BMC.
	Username string `json:"username" yaml:"username"`

	// Password to authenticate with the BMC. For a caller that cannot change
	// servers, the response contains `[REDACTED]` instead of the password.
	Password string `json:"password" yaml:"password"`
}

// Redacted returns a copy of c with the password replaced by [Redacted].
func (c BMCConfig) Redacted() BMCConfig {
	c.Password = redactString(c.Password)

	return c
}

func (c BMCConfig) HasBMC() bool {
	return c.APIType != BMCAPITypeNone
}

// BMCAPIType is the type of the API of a BMC.
//
// Enum: ["","redfish-v1-generic"]
//
// Empty means that the server has no BMC.
type BMCAPIType string

const (
	BMCAPITypeNone             BMCAPIType = ""
	BMCAPITypeRedfishV1Generic BMCAPIType = "redfish-v1-generic"
)

var BMCAPITypes = map[BMCAPIType]struct{}{
	BMCAPITypeNone:             {},
	BMCAPITypeRedfishV1Generic: {},
}

func (s BMCAPIType) String() string {
	return string(s)
}

// BMCData defines the data, that have been collected from the BMC.
//
// swagger:model
type BMCData struct {
	// Name of the protocol that Operations Center uses to talk to the BMC.
	// Example: Redfish
	BMCProtocol string `json:"bmc_protocol" yaml:"bmc_protocol"`

	// Protocol version that the BMC reports.
	// Example: 1.16.0
	BMCProtocolVersion string `json:"bmc_protocol_version" yaml:"bmc_protocol_version"`

	// Vendor name that the BMC reports.
	// Example: Dell
	BMCVendor string `json:"bmc_vendor" yaml:"bmc_vendor"`

	// Model name that the BMC manager reports.
	// Example: 17G Monolithic
	BMCModel string `json:"bmc_model" yaml:"bmc_model"`

	// Firmware version of the BMC manager.
	// Example: 1.30.20.10
	BMCFirmwareVersion string `json:"bmc_firmware_version" yaml:"bmc_firmware_version"`

	// Service identification of the BMC manager.
	// Example: XXXXXXX
	BMCServiceIdentification string `json:"bmc_service_identification" yaml:"bmc_service_identification"`

	// Manufacturer that the BMC reports for the server.
	// Example: Dell Inc.
	ServerManufacturer string `json:"server_manufacturer" yaml:"server_manufacturer"`

	// Model of the server.
	// Example: PowerEdge R770
	ServerModel string `json:"server_model" yaml:"server_model"`

	// Sub-model or configuration of the server.
	ServerSubModel string `json:"server_sub_model" yaml:"server_sub_model"`

	// Unique system UUID of the server. It is usually derived from the hardware,
	// for example from the mainboard.
	// Example: e9de436e-b94e-4aef-8563-883aec84096e
	ServerUUID string `json:"system_uuid" yaml:"system_uuid"`

	// Asset tag of the server.
	// Example: XXXXXXX
	ServerAssetTag string `json:"server_asset_tag" yaml:"server_asset_tag"`

	// Host name that the BMC reports for the server.
	ServerHostName string `json:"server_host_name" yaml:"server_host_name"`

	// Stock keeping unit (SKU) of the server.
	ServerSKU string `json:"server_sku" yaml:"server_sku"`

	// Serial number of the server.
	ServerSerialNumber string `json:"server_serial_number" yaml:"server_serial_number"`

	// Version of the BIOS.
	// Example: 1.7.5
	ServerBIOSVersion string `json:"server_bios_version" yaml:"server_bios_version"`

	// BIOS settings that the BMC reports.
	ServerBIOSAttributes map[string]any `json:"server_bios_attributes" yaml:"server_bios_attributes"`

	// Manufacturer that the BMC reports for the first CPU.
	// Example: Intel
	ServerProcessorManufacturer string `json:"server_processor_manufacturer" yaml:"server_processor_manufacturer"`

	// Architecture that the BMC reports for the first CPU.
	// Example: x86
	ServerProcessorArchitecture string `json:"server_processor_architecture" yaml:"server_processor_architecture"`

	// Instruction set that the BMC reports for the first CPU.
	// Example: x86-64
	ServerProcessorInstructionSet string `json:"server_processor_instruction_set" yaml:"server_processor_instruction_set"`

	// Number of physical CPUs that the BMC reports for the server. It is 0 if
	// the BMC does not report the number of CPUs.
	// Example: 2
	ServerCPUSockets int `json:"server_cpu_sockets" yaml:"server_cpu_sockets"`

	// True if the server has a trusted platform module (TPM).
	// Example: true
	ServerHasTPM bool `json:"server_has_tpm" yaml:"server_has_tpm"`

	// Power state that the BMC reports for the server.
	// Example: On
	ServerPowerState string `json:"server_power_state" yaml:"server_power_state"`

	// True if the location indicator LED is on.
	// Example: false
	ServerLocationIndicatorActive bool `json:"server_location_indicator_active" yaml:"server_location_indicator_active"`

	// Overall health status that the BMC reports for the server.
	// Example: Warning
	ServerHealthStatus string `json:"server_health_status" yaml:"server_health_status"`

	// Time when the server last came out of reset, as the BMC reports it. It is
	// the zero time if the BMC does not report it.
	// Example: 2024-11-12T16:15:00Z
	ServerLastResetTime time.Time `json:"server_last_reset_time" yaml:"server_last_reset_time"`

	// Last boot progress state that the BMC reports.
	ServerBootProgress BMCBootProgress `json:"server_boot_progress" yaml:"server_boot_progress"`

	// UEFI Secure Boot mode that the BMC reports. It is empty if the BMC does
	// not report it. Possible values: SetupMode, UserMode, AuditMode,
	// DeployedMode.
	// Example: UserMode
	ServerSecureBootMode string `json:"server_secure_boot_mode" yaml:"server_secure_boot_mode"`

	// All virtual media slots, for example CD, DVD, floppy or USB, that the BMC
	// system or manager reports. The key is `<service>:<id>`, for example
	// `system:1`.
	VirtualMedia map[string]BMCVirtualMedia `json:"virtual_media" yaml:"virtual_media"`

	// Time of the last update of this information in RFC3339 format.
	// Example: 2024-11-12T16:15:00Z
	LastUpdated time.Time `json:"last_updated" yaml:"last_updated"`

	// Parts of the BMC data that Operations Center could not collect in the
	// last round. The key is the part, the value is the reason. The fields of a
	// listed part hold the last known values, not the current state. The parts
	// are: system, manager, processor, trusted_modules, server_bios_attributes
	// and virtual_media.
	Unavailable map[BMCDataPart]string `json:"unavailable,omitempty" yaml:"unavailable,omitempty"`
}

// Redacted returns a copy of d with the secrets replaced by [Redacted]. The
// image of a virtual media can be the installation media URL. This URL
// contains the token.
func (d BMCData) Redacted() BMCData {
	if d.VirtualMedia == nil {
		return d
	}

	virtualMedia := make(map[string]BMCVirtualMedia, len(d.VirtualMedia))
	for id, media := range d.VirtualMedia {
		media.Image = redactString(media.Image)
		virtualMedia[id] = media
	}

	d.VirtualMedia = virtualMedia

	return d
}

// serverInstructionSetArchitectures maps the instruction set, that a BMC reports
// for a processor, to the architecture of the images IncusOS provides for it.
var serverInstructionSetArchitectures = map[string]images.UpdateFileArchitecture{
	"x86-64":  images.UpdateFileArchitecture64BitX86,
	"arm-a64": images.UpdateFileArchitecture64BitARM,
}

// serverProcessorArchitectures maps the architecture, that a BMC reports for a
// processor, to the architecture of the images IncusOS provides for it. It is
// only consulted for a BMC, that does not report an instruction set at all,
// since IncusOS provides 64 bit images only anyway.
var serverProcessorArchitectures = map[string]images.UpdateFileArchitecture{
	"x86": images.UpdateFileArchitecture64BitX86,
	"arm": images.UpdateFileArchitecture64BitARM,
}

// ServerArchitecture reports the CPU architecture of the server, derived from
// what the BMC reports about its first processor.
//
// It returns an error for a server, whose architecture is not one IncusOS
// provides images for, and for a BMC, that reports nothing to go by.
func (d BMCData) ServerArchitecture() (images.UpdateFileArchitecture, error) {
	instructionSet := normalizeBMCValue(d.ServerProcessorInstructionSet)
	if instructionSet != "" {
		architecture, ok := serverInstructionSetArchitectures[instructionSet]
		if !ok {
			return images.UpdateFileArchitectureUndefined, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "The BMC reports the processor instruction set %q, which IncusOS does not provide images for", d.ServerProcessorInstructionSet).
				WithDetail("instruction_set", d.ServerProcessorInstructionSet)
		}

		return architecture, nil
	}

	processorArchitecture := normalizeBMCValue(d.ServerProcessorArchitecture)
	if processorArchitecture != "" {
		architecture, ok := serverProcessorArchitectures[processorArchitecture]
		if !ok {
			return images.UpdateFileArchitectureUndefined, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "The BMC reports the processor architecture %q, which IncusOS does not provide images for", d.ServerProcessorArchitecture).
				WithDetail("processor_architecture", d.ServerProcessorArchitecture)
		}

		return architecture, nil
	}

	return images.UpdateFileArchitectureUndefined, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "The BMC reports neither a processor architecture nor an instruction set")
}

// normalizeBMCValue folds what a BMC reports into the form the lookups above are
// keyed by, the way the BIOS profiles match these very fields.
func normalizeBMCValue(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

// ServerPost defines a new server running Hypervisor OS.
//
// swagger:model
type ServerPost struct {
	ServerPut `yaml:",inline"`

	// Name of the server.
	// Example: incus.local
	Name string `json:"name" yaml:"name"`

	// URL, hostname or IP address of the server endpoint used by Operations
	// Center for its communication.
	// Example: https://incus.local:6443
	ConnectionURL string `json:"connection_url" yaml:"connection_url"`

	// Unique system UUID of the server. It is usually derived from the
	// hardware, for example from the mainboard.
	// Example: e9de436e-b94e-4aef-8563-883aec84096e
	SystemUUID string `json:"system_uuid" yaml:"system_uuid"`

	// Unique machine ID of the server. It can be the same as `system_uuid`,
	// but it can also be a different value. It is a 128-bit value, encoded as
	// hex characters without delimiters.
	// Example: e9de436eb94e4aef8563883aec84096e
	MachineID string `json:"machine_id" yaml:"machine_id"`
}

// ServerPut defines the updatable part of a server running Hypervisor OS.
//
// swagger:model
type ServerPut struct {
	// Public URL, hostname or IP address of the server endpoint for the
	// communication of users with the server. Only required if it differs from
	// `connection_url`, for example because the server is behind a reverse proxy.
	// Example: https://incus.local:6443
	PublicConnectionURL string `json:"public_connection_url" yaml:"public_connection_url"`

	// Update channel that the server follows.
	// Example: stable
	Channel string `json:"channel" yaml:"channel"`

	// Description of the server.
	// Example: Lab server with limited resources.
	Description string `json:"description" yaml:"description"`

	// Properties of the server as key/value pairs.
	// Example (in YAML notation for readability):
	//   properties:
	//     arch: x86_64
	//     os: linux
	Properties ConfigMap `json:"properties" yaml:"properties"`

	// Configuration of the connection to the BMC of the server.
	BMCConfig BMCConfig `json:"bmc_config" yaml:"bmc_config"`
}

// Server defines a server running Hypervisor OS.
//
// swagger:model
type Server struct {
	ServerPost `yaml:",inline"`

	// Certificate of the server endpoint in PEM encoded format.
	// Example:
	//	-----BEGIN CERTIFICATE-----
	//	...
	//	-----END CERTIFICATE-----
	Certificate string `json:"certificate" yaml:"certificate"`

	// Fingerprint in SHA256 format of the certificate.
	// Example: fd200419b271f1dc2a5591b693cc5774b7f234e1ff8c6b78ad703b6888fe2b69
	Fingerprint string `json:"fingerprint" yaml:"fingerprint"`

	// Name of the cluster that the server belongs to. Empty if the server does not
	// belong to a cluster.
	// Example: one
	Cluster string `json:"cluster" yaml:"cluster"`

	// Type of the server. This is the primary application that runs on the
	// server. Operations Center reports `unknown` if it does not know the type.
	// Enum: unknown,incus,incus-lts-7.0,migration-manager,operations-center
	// Example: incus
	Type ServerType `json:"server_type" yaml:"server_type"`

	// Version information of the operating system and the applications of the
	// server.
	VersionData ServerVersionData `json:"version_data" yaml:"version_data"`

	// Status of the server from the point of view of Operations Center.
	// Enum: unknown,unregistered,deploying,pending,ready,offline
	// Example: pending
	Status ServerStatus `json:"server_status" yaml:"server_status"`

	// Additional information about the server status. Empty means that there is
	// no additional information.
	// Enum: ["","deployment failed","deployment canceled","preparing","configuring BIOS","attaching installation media","installing","finalizing","canceling","registering","re-configuring","updating","updating application","evacuating","restoring","rebooting","shut down","unresponsive"]
	// Example: rebooting
	StatusDetail ServerStatusDetail `json:"server_status_detail" yaml:"server_status_detail"`

	// Time of the last update of this information in RFC3339 format.
	// Example: 2024-11-12T16:15:00Z
	LastUpdated time.Time `json:"last_updated" yaml:"last_updated"`

	// Time of the last connection between the server and Operations Center in
	// RFC3339 format. Any kind of connection counts.
	// Example: 2024-11-12T16:15:00Z
	LastSeen time.Time `json:"last_seen" yaml:"last_seen"`

	// True if the system state of the server is trusted. Operations Center
	// takes this value from the security data of the server in `os_data`.
	SystemStateIsTrusted bool `json:"system_state_is_trusted" yaml:"system_state_is_trusted"`

	// DeploymentState holds the state of the automated deployment of the
	// server. It is empty if no deployment was requested for the server.
	// The field deployment of ServerFull holds the full deployment status.
	// Example: wait-install
	DeploymentState ServerDeploymentState `json:"deployment_state" yaml:"deployment_state"`
}

// Redacted returns a copy of s with the secrets replaced by [Redacted].
func (s Server) Redacted() Server {
	s.BMCConfig = s.BMCConfig.Redacted()

	return s
}

// ServerFull is a server with its hardware, OS, BMC and deployment data.
//
// swagger:model
type ServerFull struct {
	Server `yaml:",inline"`

	// Hardware data of the server, in the same form as the resources API of
	// Incus returns it.
	HardwareData HardwareData `json:"hardware_data" yaml:"hardware_data"`

	// Configuration data of the operating system of the server.
	OSData OSData `json:"os_data" yaml:"os_data"`

	// Data that Operations Center collects from the BMC.
	BMCData BMCData `json:"bmc_data" yaml:"bmc_data"`

	// Progress of the automated deployment of the server. Set only if a deployment
	// was requested for the server. Read only.
	Deployment *ServerDeploymentStatus `json:"deployment,omitempty" yaml:"deployment,omitempty"`
}

// Redacted returns a copy of s with the secrets replaced by [Redacted].
func (s ServerFull) Redacted() ServerFull {
	s.Server = s.Server.Redacted()
	s.OSData = s.OSData.Redacted()
	s.BMCData = s.BMCData.Redacted()

	if s.Deployment != nil {
		deployment := s.Deployment.Redacted()
		s.Deployment = &deployment
	}

	return s
}

func (s Server) State() string {
	statusDetail := s.StatusDetail.String()
	if statusDetail != "" {
		statusDetail = " (" + statusDetail + ")"
	}

	return s.Status.String() + statusDetail
}

type ServerUpdateState string

const (
	ServerUpdateStateUndefined                   ServerUpdateState = "undefined"                       // Returned for undefined states
	ServerUpdateStateUpToDate                    ServerUpdateState = "up to date"                      // ServerStatusReady, NeedsUpdate: false, NeedsReboot: false, InMaintenance: NotInMaintenance
	ServerUpdateStateUpdatePending               ServerUpdateState = "update pending"                  // ServerStatusReady, NeedsUpdate: true
	ServerUpdateStateUpdating                    ServerUpdateState = "updating"                        // ServerStatusReady, ServerStatusDetailReadyUpdatingOS or ServerStatusDetailReadyUpdatingApplication
	ServerUpdateStateEvacuationPending           ServerUpdateState = "evacuation pending"              // ServerStatusReady, NeedsUpdate: false, NeedsReboot: true, IsIncusCluster: true, InMaintenance: NotInMaintenance
	ServerUpdateStateEvacuating                  ServerUpdateState = "evacuating"                      // ServerStatusReady, NeedsUpdate: false, InMaintenance: InMaintenanceEvacuating
	ServerUpdateStateInMaintenanceRebootPending  ServerUpdateState = "in maintenance, reboot pending"  // ServerStatusReady, NeedsUpdate: false, NeedsReboot: true, InMaintenance: InMaintenanceEvacuated
	ServerUpdateStateInMaintenanceRebooting      ServerUpdateState = "in maintenance, rebooting"       // ServerStatusOffline, ServerStatusDetailOfflineRebooting, InMaintenance: InMaintenanceEvacuated
	ServerUpdateStateInMaintenanceRestorePending ServerUpdateState = "in maintenance, restore pending" // ServerStatusReady, NeedsUpdate: false, InMaintenance: InMaintenanceEvacuated
	ServerUpdateStateInMaintenanceRestoring      ServerUpdateState = "restoring"                       // ServerStatusReady, ServerStatusDetailReadyRestoring, NeedsUpdate: false, InMaintenance: InMaintenanceRestoring or InMaintenanceEvacuated
	ServerUpdateStateInMaintenancePostRestore    ServerUpdateState = "post restore"                    // ServerStatusReady, ServerStatusDetailReadyRestoring, NeedsUpdate: false, InMaintenance: NotInMaintenance
	ServerUpdateStateRebootPending               ServerUpdateState = "reboot pending"                  // ServerStatusReady, NeedsUpdate: false, NeedsReboot: true, IsIncusCluster: false, InMaintenance: NotInMaintenance
	ServerUpdateStateRebooting                   ServerUpdateState = "rebooting"                       // ServerStatusOffline, ServerStatusDetailOfflineRebooting
)

func (s ServerUpdateState) String() string {
	return string(s)
}

func (s Server) UpdateState() ServerUpdateState {
	switch s.Status {
	case ServerStatusUnknown, ServerStatusUnregistered, ServerStatusDeploying, ServerStatusPending:
		return ServerUpdateStateUndefined

	case ServerStatusOffline:
		// Offline is only defined as update state for explicitly triggered reboots.
		if s.StatusDetail == ServerStatusDetailOfflineRebooting {
			if ptr.From(s.VersionData.InMaintenance) == InMaintenanceEvacuated {
				return ServerUpdateStateInMaintenanceRebooting
			}

			return ServerUpdateStateRebooting
		}
	}

	// Handle ServerStatusReady states.
	// Offline states, that are not tackled above are treated the same as their
	// respective ready counter-parts.
	switch s.StatusDetail {
	case ServerStatusDetailReadyUpdatingOS:
		return ServerUpdateStateUpdating

	case ServerStatusDetailReadyUpdatingApplication:
		return ServerUpdateStateUpdating
	}

	if !ptr.From(s.VersionData.NeedsUpdate) &&
		!ptr.From(s.VersionData.NeedsReboot) &&
		ptr.From(s.VersionData.InMaintenance) == NotInMaintenance &&
		((s.Status == ServerStatusReady && s.StatusDetail == ServerStatusDetailNone) || s.Status == ServerStatusOffline) {
		return ServerUpdateStateUpToDate
	}

	if ptr.From(s.VersionData.NeedsUpdate) {
		return ServerUpdateStateUpdatePending
	}

	switch ptr.From(s.VersionData.InMaintenance) {
	case InMaintenanceEvacuating:
		return ServerUpdateStateEvacuating

	case InMaintenanceRestoring:
		return ServerUpdateStateInMaintenanceRestoring
	}

	if s.StatusDetail == ServerStatusDetailReadyRestoring {
		if ptr.From(s.VersionData.InMaintenance) == NotInMaintenance {
			return ServerUpdateStateInMaintenancePostRestore
		}

		return ServerUpdateStateInMaintenanceRestoring
	}

	if ptr.From(s.VersionData.NeedsReboot) {
		isClusteredIncus := false
		if s.Cluster != "" {
			for _, app := range s.VersionData.Applications {
				if domain.IsApplicationNameIncusKind(app.Name) {
					isClusteredIncus = true
					break
				}
			}
		}

		if !isClusteredIncus {
			if ptr.From(s.VersionData.InMaintenance) == NotInMaintenance {
				return ServerUpdateStateRebootPending
			}

			return ServerUpdateStateUndefined
		}

		switch ptr.From(s.VersionData.InMaintenance) {
		case NotInMaintenance:
			return ServerUpdateStateEvacuationPending

		case InMaintenanceEvacuated:
			return ServerUpdateStateInMaintenanceRebootPending
		}

		return ServerUpdateStateUndefined
	}

	if ptr.From(s.VersionData.InMaintenance) == InMaintenanceEvacuated {
		return ServerUpdateStateInMaintenanceRestorePending
	}

	return ServerUpdateStateUndefined
}

type ServerAction string

const (
	ServerActionNone     ServerAction = ""
	ServerActionUpdate   ServerAction = "update"
	ServerActionEvacuate ServerAction = "evacuate"
	ServerActionReboot   ServerAction = "reboot"
	ServerActionRestore  ServerAction = "restore"
)

func (s Server) RecommendedAction() ServerAction {
	// Don't recommend an action, if the server is not ready.
	if s.Status != ServerStatusReady {
		return ServerActionNone
	}

	// Already an update in progress, don't trigger another action.
	if s.StatusDetail == ServerStatusDetailReadyUpdatingOS || s.StatusDetail == ServerStatusDetailReadyUpdatingApplication {
		return ServerActionNone
	}

	// Updates can be triggered whenever an update is pending.
	if ptr.From(s.VersionData.NeedsUpdate) {
		return ServerActionUpdate
	}

	// For clustered Incus, the system should be evacuated before reboot.
	// All other systems can be rebooted directly.
	if ptr.From(s.VersionData.NeedsReboot) {
		isClusteredIncus := false
		if s.Cluster != "" {
			for _, app := range s.VersionData.Applications {
				if domain.IsApplicationNameIncusKind(app.Name) {
					isClusteredIncus = true
					break
				}
			}
		}

		if !isClusteredIncus && ptr.From(s.VersionData.InMaintenance) == NotInMaintenance {
			return ServerActionReboot
		}

		switch ptr.From(s.VersionData.InMaintenance) {
		case NotInMaintenance:
			return ServerActionEvacuate

		case InMaintenanceEvacuated:
			return ServerActionReboot

		default:
			return ServerActionNone
		}
	}

	if ptr.From(s.VersionData.InMaintenance) == InMaintenanceEvacuated {
		return ServerActionRestore
	}

	return ServerActionNone
}

// ServerSelfUpdateCause is the event on a server that triggers a self update.
//
// Enum: ["","network-config-changed","system-is-ready","os-update-applied","application-update-applied","network-interface-state-changed","storage-config-changed","system-reboot-triggered","system-shutdown-triggered","secure-boot-update-applied","suspend-triggered"]
//
// Empty means network-config-changed.
type ServerSelfUpdateCause string

const (
	ServerSelfUpdateCauseDefault                      ServerSelfUpdateCause = "" // Empty string is treated as network config changed for backwards compatibility reasons.
	ServerSelfUpdateCauseNetworkConfigChanged         ServerSelfUpdateCause = "network-config-changed"
	ServerSelfUpdateCauseSystemIsReady                ServerSelfUpdateCause = "system-is-ready"
	ServerSelfUpdateCauseOSUpdateApplied              ServerSelfUpdateCause = "os-update-applied"
	ServerSelfUpdateCauseApplicationUpdateApplied     ServerSelfUpdateCause = "application-update-applied"
	ServerSelfUpdateCauseNetworkInterfaceStateChanged ServerSelfUpdateCause = "network-interface-state-changed"
	ServerSelfUpdateCauseStorageConfigChanged         ServerSelfUpdateCause = "storage-config-changed"
	ServerSelfUpdateCauseSystemRebootTriggered        ServerSelfUpdateCause = "system-reboot-triggered"
	ServerSelfUpdateCauseShutdownTriggered            ServerSelfUpdateCause = "system-shutdown-triggered"
	ServerSelfUpdateCauseSecureBootUpdateApplied      ServerSelfUpdateCause = "secure-boot-update-applied"
	ServerSelfUpdateCauseSuspendTriggered             ServerSelfUpdateCause = "suspend-triggered"
)

// ServerSelfUpdate defines a self update request of a server.
//
// swagger:model
type ServerSelfUpdate struct {
	// URL, hostname or IP address of the server endpoint.
	// Example: https://incus.local:6443
	ConnectionURL string `json:"connection_url" yaml:"connection_url"`

	// Event on the server that triggered the self update. Empty means
	// `network-config-changed`, for backward compatibility. Operations Center
	// ignores unknown values.
	// Example: network-config-changed
	Cause ServerSelfUpdateCause `json:"cause" yaml:"cause"`
}

// ServerRegistrationResponse defines the response to a successful server registration.
//
// swagger:model
type ServerRegistrationResponse struct {
	// Certificate in PEM format that Operations Center uses to connect to
	// servers and clusters.
	ClientCertificate string `json:"certificate" yaml:"certificate"`
}

// ServerSystemNetwork is a type alias to hold the system network configuration from IncusOS.
type ServerSystemNetwork = incusosapi.SystemNetwork

// ServerSystemNetworkVLAN is a type alias to hold the system network vlan configuration from IncusOS.
type ServerSystemNetworkVLAN = incusosapi.SystemNetworkVLAN

// ServerSystemStorage is a type alias to hold the system network configuration from IncusOS.
type ServerSystemStorage = incusosapi.SystemStorage

// ServerSystemProvider is a type alias to hold the system provider configuration from IncusOS.
type ServerSystemProvider = incusosapi.SystemProvider

// ServerSystemUpdate is a type alias to hold the system update configuration from IncusOS.
type ServerSystemUpdate = incusosapi.SystemUpdate

// ServerSystemKernel is a type alias to hold the system kernel configuration from IncusOS.
type ServerSystemKernel = incusosapi.SystemKernel

// ServerSystemLogging is a type alias to hold the system logging configuration from IncusOS.
type ServerSystemLogging = incusosapi.SystemLogging

// ServerSystemSecurity is a type alias to hold the system security configuration from IncusOS.
type ServerSystemSecurity = incusosapi.SystemSecurity

// ServerUpdatePost defines the update trigger information for an update request
// for a server, either for the OS, optionally restricted to it, or for
// individual applications.
//
// swagger:model
type ServerUpdatePost struct {
	// Update trigger information for the installed applications.
	Applications []ServerUpdateApplication `json:"applications" yaml:"applications"`

	// Update trigger information for the operating system.
	OS ServerUpdateApplication `json:"os" yaml:"os"`

	// If true, the update is restricted to the operating system. The installed
	// applications stay on their version.
	OSOnly bool `json:"os_only" yaml:"os_only"`
}

// ServerUpdateApplication defines the update trigger information for a single
// application in an update request. It is used for the applications and for
// the operating system.
//
// swagger:model
type ServerUpdateApplication struct {
	// Name of the software component.
	// Example: IncusOS
	Name string `json:"name" yaml:"name"`

	// If true, Operations Center triggers an update for this application.
	TriggerUpdate bool `json:"trigger_update" yaml:"trigger_update"`
}

// ServerFilter holds the query parameters to filter the list of servers.
type ServerFilter struct {
	Cluster    *string
	Status     *ServerStatus
	Expression *string
}

// AppendToURLValues adds the fields of the filter that are not empty to query.
// It returns query.
func (f ServerFilter) AppendToURLValues(query url.Values) url.Values {
	if f.Cluster != nil {
		query.Add("cluster", *f.Cluster)
	}

	if f.Status != nil {
		query.Add("status", f.Status.String())
	}

	if f.Expression != nil {
		query.Add("filter", *f.Expression)
	}

	return query
}

// ServerFilterFromURLValues reads the filter from the query parameters.
// It returns a validation error if the status is invalid.
func ServerFilterFromURLValues(query url.Values) (ServerFilter, error) {
	var filter ServerFilter

	if query.Get("cluster") != "" {
		filter.Cluster = new(query.Get("cluster"))
	}

	if query.Get("status") != "" {
		var status ServerStatus
		err := status.UnmarshalText([]byte(query.Get("status")))
		if err != nil {
			return ServerFilter{}, domain.NewValidationErrf("Invalid value %q for query parameter %q", query.Get("status"), "status")
		}

		filter.Status = &status
	}

	if query.Get("filter") != "" {
		filter.Expression = new(query.Get("filter"))
	}

	return filter, nil
}

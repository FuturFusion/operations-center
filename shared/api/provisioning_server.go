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

type ServerStatusDetail string

const (
	ServerStatusDetailNone ServerStatusDetail = ""

	ServerStatusDetailUnregisteredDeploymentFailed    ServerStatusDetail = "deployment failed"
	ServerStatusDetailUnregisteredDeploymentCancelled ServerStatusDetail = "deployment cancelled"

	ServerStatusDetailDeployingPreparing       ServerStatusDetail = "preparing"
	ServerStatusDetailDeployingConfiguringBIOS ServerStatusDetail = "configuring BIOS"
	ServerStatusDetailDeployingAttachingMedia  ServerStatusDetail = "attaching installation media"
	ServerStatusDetailDeployingInstalling      ServerStatusDetail = "installing"
	ServerStatusDetailDeployingFinalizing      ServerStatusDetail = "finalizing"
	ServerStatusDetailDeployingCancelling      ServerStatusDetail = "cancelling"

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
	ServerStatusDetailNone:                            {},
	ServerStatusDetailUnregisteredDeploymentFailed:    {},
	ServerStatusDetailUnregisteredDeploymentCancelled: {},
	ServerStatusDetailDeployingPreparing:              {},
	ServerStatusDetailDeployingConfiguringBIOS:        {},
	ServerStatusDetailDeployingAttachingMedia:         {},
	ServerStatusDetailDeployingInstalling:             {},
	ServerStatusDetailDeployingFinalizing:             {},
	ServerStatusDetailDeployingCancelling:             {},
	ServerStatusDetailPendingRegistering:              {},
	ServerStatusDetailPendingReconfiguring:            {},
	ServerStatusDetailReadyUpdatingOS:                 {},
	ServerStatusDetailReadyUpdatingApplication:        {},
	ServerStatusDetailReadyEvacuating:                 {},
	ServerStatusDetailReadyRestoring:                  {},
	ServerStatusDetailOfflineRebooting:                {},
	ServerStatusDetailOfflineShutdown:                 {},
	ServerStatusDetailOfflineUnresponsive:             {},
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

	_, ok := serverStatusDetails[ServerStatusDetail(text)]
	if !ok {
		return fmt.Errorf("%q is not a valid server status", string(text))
	}

	*s = ServerStatusDetail(text)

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
	// Network contains the network data of the server OS, in the same form as presented by IncusOS in the network API.
	Network incusosapi.SystemNetwork `json:"network" yaml:"network"`

	// Security contains the security data of the server OS, in the same form as presented by IncusOS in the security API.
	Security incusosapi.SystemSecurity `json:"security" yaml:"security"`

	// Storage contains the storage data of the server OS, in the same form as presented by IncusOS in the storage API.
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
	// OS holds the version information for the operating system.
	OS OSVersionData `json:"os" yaml:"os"`

	// Applications holds the version information for the installed applications.
	Applications []ApplicationVersionData `json:"applications" yaml:"applications"`

	// The channel the system is following for updates.
	UpdateChannel string `json:"update_channel" yaml:"update_channel"`

	// NeedsUpdate is the aggregated state over OS and all applications indicating
	// if there is any component, where an update is available.
	NeedsUpdate *bool `json:"needs_update,omitempty" yaml:"needs_update"`

	// NeedsReboot is the aggregated state over OS and all applications indicating
	// if there is any component, where a reboot is required.
	NeedsReboot *bool `json:"needs_reboot,omitempty" yaml:"needs_reboot"`

	// InMaintenance is the aggreaged state over OS and all applications indicating
	// if there is any component currently in maintenance state.
	InMaintenance *InMaintenanceState `json:"in_maintenance,omitempty" yaml:"in_maintenance"`
}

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

	// Next Version string. If this version is different from "version",
	// an update is available and applied on the system, but the system has
	// not yet been rebooted, so the new update is not yet active.
	// Example: 202512250102
	VersionNext string `json:"version_next" yaml:"version_next"`

	// AvailableVersion is the most recent version available for the OS in the
	// update channel assigned to the respective system.
	AvailableVersion *string `json:"available_version,omitempty" yaml:"available_version,omitempty"`

	// NeedsReboot is the "needs_reboot" state reported by the server. Currently
	// this is only expected to be "true", if "version_next" is different than
	// "version", but in the future, there might be other reasons for a server
	// to report, that a reboot is required.
	NeedsReboot bool `json:"needs_reboot" yaml:"needs_reboot"`

	// NeedsUpdate is true, if the OS needs to be updated
	// (available_version > version_next).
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

	// FriendlyVersion holds the friendly version of the application.
	// Example: 7.0.0 [202511041800]
	FriendlyVersion string `json:"friendly_version,omitzero" yaml:"friendly_version"`

	// AvailableVersion is the most recent version available for this application
	// in the update channel assigned to the respective system.
	AvailableVersion *string `json:"available_version,omitempty" yaml:"available_version,omitempty"`

	// NeedsUpdate is true, if this application needs to be updated
	// (available_version > version).
	NeedsUpdate *bool `json:"needs_update,omitempty" yaml:"needs_update,omitempty"`

	// InMaintenance is the application state indicating if the application
	// is in maintenance mode (e.g. for Incus, if it has been evacuated).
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

type BMCConfig struct {
	// APIType specifies the BMC API type of the server, which is used to
	// determine the correct BMC adapter to talk to the server.
	APIType BMCAPIType `json:"api_type" yaml:"api_type"`

	// Endpoint holds the base URL of the bmc of the server.
	Endpoint string `json:"endpoint" yaml:"endpoint"`

	// Certificate holds the PEM encoded certificate of the BMC used to establish
	// trust for the TLS connection.
	Certificate string `json:"certificate" yaml:"certificate"`

	// AutoPinCertificate defines, if the certificate presented by the BMC should be
	// accepted on the first connection test. If set to true and Certificate is
	// empty, the certificate presented by the BMC during the connection test is
	// persisted in the Certificate property. If a certificate is provided in the
	// Certificate property or if AutoPinCertificate is set to false, any not trusted
	// Certificate presented by the BMC will cause an error during the connection
	// test.
	AutoPinCertificate bool `json:"auto_pin_certificate" yaml:"auto_pin_certificate"`

	// Username holds the username used to authenticate with the bmc of the server.
	Username string `json:"username" yaml:"username"`

	// Password holds the password used to authenticate with the bmc of the server.
	// For a caller that can not change servers, the response contains
	// `[REDACTED]` instead of the password.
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
	// BMCProtocol holds the protocol name, that is used to interact with the BMC.
	// Example: Redfish
	BMCProtocol string `json:"bmc_protocol" yaml:"bmc_protocol"`

	// BMCProtocolVersion holds the protocol version reported by the BMC.
	// Example: 1.16.0
	BMCProtocolVersion string `json:"bmc_protocol_version" yaml:"bmc_protocol_version"`

	// BMCVendor holds the vendor name reported by the BMC.
	// Example: Dell
	BMCVendor string `json:"bmc_vendor" yaml:"bmc_vendor"`

	// BMCModel holds the model name reported by the BMC manager.
	// Example: 17G Monolithic
	BMCModel string `json:"bmc_model" yaml:"bmc_model"`

	// BMCFirmwareVersion holds the firmware version of the BMC manager.
	// Example: 1.30.20.10
	BMCFirmwareVersion string `json:"bmc_firmware_version" yaml:"bmc_firmware_version"`

	// BMCServiceIdentification holds the service identification of the BMC manager.
	// Example: XXXXXXX
	BMCServiceIdentification string `json:"bmc_service_identification" yaml:"bmc_service_identification"`

	// ServerManufacturer holds the manufacturer reported for the system.
	// Example: Dell Inc.
	ServerManufacturer string `json:"server_manufacturer" yaml:"server_manufacturer"`

	// ServerModel holds the model of the system.
	// Example: PowerEdge R770
	ServerModel string `json:"server_model" yaml:"server_model"`

	// ServerSubModel holds information about the sub-model or configuration of the system.
	ServerSubModel string `json:"server_sub_model" yaml:"server_sub_model"`

	// ServerUUID is the unique system UUID typically derived from hardware, e.g. mainboard.
	// Example: e9de436e-b94e-4aef-8563-883aec84096e
	ServerUUID string `json:"system_uuid" yaml:"system_uuid"`

	// ServerAssetTag holds the asset tag of the system.
	// Example: XXXXXXX
	ServerAssetTag string `json:"server_asset_tag" yaml:"server_asset_tag"`

	// ServerHostName hold the host name as reported by the BMC for the server.
	ServerHostName string `json:"server_host_name" yaml:"server_host_name"`

	// ServerSKU holds the Stock Keeping Unit (SKU) for the server.
	ServerSKU string `json:"server_sku" yaml:"server_sku"`

	// ServerSerialNumber holds the serial number of the server.
	ServerSerialNumber string `json:"server_serial_number" yaml:"server_serial_number"`

	// ServerBIOSVersion holds the version of the BIOS.
	// Example: 1.7.5
	ServerBIOSVersion string `json:"server_bios_version" yaml:"server_bios_version"`

	// ServerBIOSAttributes holds the BIOS settings/attributes as reported by the BMC.
	ServerBIOSAttributes map[string]any `json:"server_bios_attributes" yaml:"server_bios_attributes"`

	// ServerProcessorManufacturer holds the manufacturer reported for the first CPU.
	// Example: Intel
	ServerProcessorManufacturer string `json:"server_processor_manufacturer" yaml:"server_processor_manufacturer"`

	// ServerProcessorArchitecture holds the architecture reported for the first CPU.
	// Example: x86
	ServerProcessorArchitecture string `json:"server_processor_architecture" yaml:"server_processor_architecture"`

	// ServerProcessorInstructionSet holds the instruction set reported for the first CPU.
	// Example: x86-64
	ServerProcessorInstructionSet string `json:"server_processor_instruction_set" yaml:"server_processor_instruction_set"`

	// ServerCPUSockets holds the number of physical CPUs reported for the server.
	// It is 0, if the BMC does not report the number of CPUs.
	// Example: 2
	ServerCPUSockets int `json:"server_cpu_sockets" yaml:"server_cpu_sockets"`

	// ServerHasTPM reports, if a trusted platform module is present in the server.
	// Example: true
	ServerHasTPM bool `json:"server_has_tpm" yaml:"server_has_tpm"`

	// ServerPowerState holds the power state reported for the server.
	// Example: On
	ServerPowerState string `json:"server_power_state" yaml:"server_power_state"`

	// ServerLocationIndicatorActive reports, if the location indicator LED is active.
	// Example: false
	ServerLocationIndicatorActive bool `json:"server_location_indicator_active" yaml:"server_location_indicator_active"`

	// ServerHealthStatus holds the reported overall health status for the server.
	// Example: Warning
	ServerHealthStatus string `json:"server_health_status" yaml:"server_health_status"`

	// ServerLastResetTime holds the time the system last came out of reset, as
	// reported by the BMC. Zero if the BMC does not report it.
	// Example: 2024-11-12T16:15:00Z
	ServerLastResetTime time.Time `json:"server_last_reset_time" yaml:"server_last_reset_time"`

	// ServerBootProgress holds the last boot progress state reported by the BMC.
	ServerBootProgress BMCBootProgress `json:"server_boot_progress" yaml:"server_boot_progress"`

	// ServerSecureBootMode holds the UEFI secure boot mode reported by the BMC.
	// It is empty, if the BMC does not report it. Possible values: SetupMode,
	// UserMode, AuditMode, DeployedMode.
	// Example: UserMode
	ServerSecureBootMode string `json:"server_secure_boot_mode" yaml:"server_secure_boot_mode"`

	// VirtualMedia holds all virtual media slots (e.g. CD, DVD, floppy, USB)
	// reported by the BMC system or manager, keyed by "<service>:<id>" (e.g. "system:1").
	VirtualMedia map[string]BMCVirtualMedia `json:"virtual_media" yaml:"virtual_media"`

	// LastUpdated is the time, when this information has been updated for the last time in RFC3339 format.
	// Example: 2024-11-12T16:15:00Z
	LastUpdated time.Time `json:"last_updated" yaml:"last_updated"`

	// Unavailable names the parts, that could not be collected in the round, that
	// produced this data, mapped to why. Every field belonging to a part listed
	// here holds what was last observed of it rather than what is the case now,
	// so it must not be read as a current observation: a BMC, that could not be
	// asked, is not a BMC, that answered "nothing".
	Unavailable map[BMCDataPart]string `json:"unavailable,omitempty" yaml:"unavailable,omitempty"`
}

// Redacted returns a copy of d with the secrets replaced by [Redacted]. The
// image of a virtual media can be the installation media URL, which contains
// the token.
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

	// SystemUUID is the unique system UUID typically derived from hardware, e.g. mainboard.
	// Example: e9de436e-b94e-4aef-8563-883aec84096e
	SystemUUID string `json:"system_uuid" yaml:"system_uuid"`

	// MachineID is the unique machine ID of the server, this might be the same as
	// the SystemUUID, but it can also be a distinct value. It is defined as
	// a 128-bit value encoded as hex characters without any delimiters.
	// Example: e9de436eb94e4aef8563883aec84096e
	MachineID string `json:"machine_id" yaml:"machine_id"`
}

// ServerPut defines the updateable part of a server running Hypervisor OS.
//
// swagger:model
type ServerPut struct {
	// Public URL, hostname or IP address of the server endpoint for user facing
	// communication with the server. Only required, if it differs from
	// connection_url, e.g. because the server is behind a reverse proxy.
	// Example: https://incus.local:6443
	PublicConnectionURL string `json:"public_connection_url" yaml:"public_connection_url"`

	// Channel the server is following for updates.
	// Example: stable
	Channel string `json:"channel" yaml:"channel"`

	// Description of the server.
	// Example: Lab server with limited resources.
	Description string `json:"description" yaml:"description"`

	// Properties contains properties of the server as key/value pairs.
	// Example (in YAML notation for readability):
	//   properties:
	//     arch: x86_64
	//     os: linux
	Properties ConfigMap `json:"properties" yaml:"properties"`

	// BMCConfig holds the BMC related configuration.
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

	// The cluster the server is part of.
	// Example: one
	Cluster string `json:"cluster" yaml:"cluster"`

	// Type defines the type of the server, which is normally one of "incus", "migration-manager", "operations-center".
	// Example: incus
	Type ServerType `json:"server_type" yaml:"server_type"`

	// HardwareData contains the hardware data of the server, in the same form as presented by Incus in the resource API.
	HardwareData HardwareData `json:"hardware_data" yaml:"hardware_data"`

	// OSData contains the configuration data of the operating system, e.g. incus-os.
	OSData OSData `json:"os_data" yaml:"os_data"`

	// VersionData contains information about the servers version.
	VersionData ServerVersionData `json:"version_data" yaml:"version_data"`

	// BMCData contains the data, that is collected from the BMC.
	BMCData BMCData `json:"bmc_data" yaml:"bmc_data"`

	// Status contains the status the server is currently in from the point of view of Operations Center.
	// Possible values for status are: pending, ready
	// Example: pending
	Status ServerStatus `json:"server_status" yaml:"server_status"`

	// StatusDetail contains the secondary status, which gives additional details
	// on the server status.
	// Example: rebooting
	StatusDetail ServerStatusDetail `json:"server_status_detail" yaml:"server_status_detail"`

	// Deployment reports the progress of the automated deployment of the server.
	// It is only set, if a deployment has been requested for the server, and is
	// read only.
	Deployment *ServerDeploymentStatus `json:"deployment,omitempty" yaml:"deployment,omitempty"`

	// LastUpdated is the time, when this information has been updated for the last time in RFC3339 format.
	// Example: 2024-11-12T16:15:00Z
	LastUpdated time.Time `json:"last_updated" yaml:"last_updated"`

	// LastSeen is the time, when this server has been seen for the last time
	// by any sort of connection between the server and operations center
	// in RFC3339 format.
	// Example: 2024-11-12T16:15:00Z
	LastSeen time.Time `json:"last_seen" yaml:"last_seen"`

	// SystemStateIsTrusted is extracted from the OSData. The system state is
	// trusted, if this value is set to true. Otherwise the system state is not
	// trusted.
	SystemStateIsTrusted bool `json:"system_state_is_trusted" yaml:"system_state_is_trusted"`
}

// Redacted returns a copy of s with the secrets replaced by [Redacted].
func (s Server) Redacted() Server {
	s.BMCConfig = s.BMCConfig.Redacted()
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
	// Offline states, that are not tackled above are threated the same as their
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

	// Already an update in progress, don't trigger an other action.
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

type ServerSelfUpdateCause string

const (
	ServerSelfUpdateCauseDefault                      ServerSelfUpdateCause = "" // Empty string is threated as network config changed for backwards compatibility reasons.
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

	// Cause holds the identifier of the source event, which triggered the self update.
	// Example: network-config-changed
	Cause ServerSelfUpdateCause `json:"cause" yaml:"cause"`
}

// ServerRegistrationResponse defines the response to a successful server registration.
//
// swagger:model
type ServerRegistrationResponse struct {
	// ClientCertificate is the certificate in PEM format used by Operations Center
	// when connecting to servers or clusters.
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
	// Applications holds the update trigger information for the installed
	// applications.
	Applications []ServerUpdateApplication `json:"applications" yaml:"applications"`

	// OS holds the update trigger information for the operating system.
	OS ServerUpdateApplication `json:"os" yaml:"os"`

	// OSOnly restricts the update to the operating system and leaves the
	// installed applications on the version they are on.
	OSOnly bool `json:"os_only" yaml:"os_only"`
}

// ServerUpdateApplication defines the update trigger information for a single
// application in an update request. This is used for both, applications as well
// as the operations system.
//
// swagger:model
type ServerUpdateApplication struct {
	// Name of the software component.
	// Example: IncusOS
	Name string `json:"name" yaml:"name"`

	// TriggerUpdate triggers an update for the given application, if the provided
	// value is set to true.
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

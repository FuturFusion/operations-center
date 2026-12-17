package api

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// BMCLogEvent defines a log event from the BMC.
//
// swagger:model
type BMCLogEvent struct {
	// Entry code of the log entry if `entry_type` is `SEL`.
	// Example: Informational
	EntryCode string `json:"entry_code" yaml:"entry_code"`

	// Message of the log event.
	// Example: This is a test log event.
	Message string `json:"message" yaml:"message"`

	// Severity of the log event.
	// Enum: OK,Warning,Critical
	// Example: OK
	Severity string `json:"severity" yaml:"severity"`

	// Timestamp of the log event in RFC3339 format.
	// Example: 2026-07-30T08:04:00Z
	Timestamp time.Time `json:"timestamp" yaml:"timestamp"`

	// Type of the log entry. Possible values include `SEL`, `Event`, `CXL` and
	// `Oem`, but the BMC can report other values.
	// Example: SEL
	EntryType string `json:"entry_type" yaml:"entry_type"`
}

// BMCDump holds the raw responses of the BMC (e.g. Redfish API), keyed by the
// endpoint name or path they were retrieved from.
//
// swagger:model
type BMCDump map[string]BMCDumpEntry

// BMCDumpEntry is the result of a single request against the BMC API.
//
// swagger:model
type BMCDumpEntry struct {
	// Raw JSON response of the BMC.
	Response json.RawMessage `json:"response,omitempty" yaml:"response,omitempty"`

	// Error details if the request failed.
	Error *BMCDumpError `json:"error,omitempty" yaml:"error,omitempty"`

	// Methods that the BMC reports as allowed for this endpoint in the `Allow`
	// response header.
	Allow string `json:"allow,omitempty" yaml:"allow,omitempty"`

	// Additional request and response details, for example HTTP headers. Only for
	// human inspection, the format is not defined. Set only if tracing is
	// requested.
	Trace string `json:"trace,omitempty" yaml:"trace,omitempty"`
}

// BMCDumpError describes a failed request against the BMC API.
//
// swagger:model
type BMCDumpError struct {
	// Human readable error message.
	Message string `json:"message" yaml:"message"`

	// Error as reported by the API.
	Error string `json:"error" yaml:"error"`

	// Error code, if any.
	Code string `json:"code,omitempty" yaml:"code,omitempty"`

	// HTTP status code, if applicable.
	StatusCode int `json:"status_code,omitempty" yaml:"status_code,omitempty"`
}

// BMCVirtualMedia defines a single virtual media slot exposed by the BMC
// (system or manager), e.g. CD, DVD, floppy, or USB.
//
// swagger:model
type BMCVirtualMedia struct {
	// Unique ID of the virtual media device among all virtual media devices of the
	// BMC. It combines the service, for example `system`, and the ID that the BMC
	// reports.
	// Example: system:1
	ID string `json:"id" yaml:"id"`

	// True if a media is inserted into this virtual media device.
	Inserted bool `json:"inserted" yaml:"inserted"`

	// URI of the media attached to the virtual media device.
	// For a caller that cannot change servers, the response contains
	// `[REDACTED]` instead of the URI.
	Image string `json:"image" yaml:"image"`

	// Name of the inserted media image.
	ImageName string `json:"image_name" yaml:"image_name"`

	// Connection method of the virtual media device, for example `URI` or
	// `Applet`.
	ConnectedVia string `json:"connected_via" yaml:"connected_via"`

	// Health status of the virtual media device as reported by the BMC.
	Status string `json:"status" yaml:"status"`

	// Media types that the virtual media device supports.
	MediaTypes []string `json:"media_types" yaml:"media_types"`

	// Method of the image transfer.
	TransferMethod string `json:"transfer_method" yaml:"transfer_method"`

	// Network protocol that the virtual media device uses with the image URI.
	TransferProtocolType string `json:"transfer_protocol_type" yaml:"transfer_protocol_type"`

	// True if the virtual media device prevents writes to the media.
	WriteProtected bool `json:"write_protected" yaml:"write_protected"`
}

// BMCBootProgress defines the last boot progress state reported by the BMC.
//
// swagger:model
type BMCBootProgress struct {
	// Last boot progress state, for example `OSRunning` or
	// `SystemHardwareInitializationComplete`. Empty if the BMC does not report it.
	// Example: OSRunning
	LastState string `json:"last_state" yaml:"last_state"`

	// Time when the server reached the last boot progress state.
	// Example: 2024-11-12T16:15:00Z
	LastStateTime time.Time `json:"last_state_time" yaml:"last_state_time"`

	// Duration of the last boot in seconds.
	// Example: 315.5
	LastBootTimeSeconds float64 `json:"last_boot_time_seconds" yaml:"last_boot_time_seconds"`

	// Vendor specific boot progress state. Set only if `last_state` is `OEM`.
	OEMLastState string `json:"oem_last_state" yaml:"oem_last_state"`
}

// BMCRebootState is the outcome of the attempt to tell, if a server has
// rebooted, see BMCHasRebootedSince.
type BMCRebootState string

const (
	// BMCRebootStateUnknown means the BMC does not report any of the properties
	// required to tell, if the server has rebooted.
	BMCRebootStateUnknown BMCRebootState = "unknown"

	// BMCRebootStateNotRebooted means the BMC does report the properties and
	// they indicate, that the server has not rebooted.
	BMCRebootStateNotRebooted BMCRebootState = "not-rebooted"

	// BMCRebootStateRebooted means the server has rebooted.
	BMCRebootStateRebooted BMCRebootState = "rebooted"
)

func (s BMCRebootState) String() string {
	return string(s)
}

// BMCDataPart names a part of the BMC data, that is collected as a unit and can
// fail as a unit. A BMC, that turns a part down, reports nothing about any of
// its fields, which is why the part has to be named: what those fields hold is
// then what was last observed, not what is the case now. See BMCData.Unavailable
// and BMCData.CarryOver.
type BMCDataPart string

const (
	// BMCDataPartSystem covers everything read off the computer system of the
	// BMC, e.g. the power state, the model and the boot progress.
	BMCDataPartSystem BMCDataPart = "system"

	// BMCDataPartManager covers everything read off the manager of the BMC.
	BMCDataPartManager BMCDataPart = "manager"

	// BMCDataPartProcessor covers what the BMC reports about the first CPU.
	BMCDataPartProcessor BMCDataPart = "processor"

	// BMCDataPartTrustedModules covers, whether a trusted platform module is
	// present in the server.
	BMCDataPartTrustedModules BMCDataPart = "trusted_modules"

	// BMCDataPartBIOSAttributes covers the BIOS settings reported by the BMC.
	BMCDataPartBIOSAttributes BMCDataPart = "server_bios_attributes"

	// BMCDataPartVirtualMedia covers the virtual media devices of the system and
	// of the manager.
	BMCDataPartVirtualMedia BMCDataPart = "virtual_media"
)

// BMCDataParts holds every part of the BMC data, in the order they are
// collected.
var BMCDataParts = []BMCDataPart{
	BMCDataPartSystem,
	BMCDataPartManager,
	BMCDataPartProcessor,
	BMCDataPartTrustedModules,
	BMCDataPartBIOSAttributes,
	BMCDataPartVirtualMedia,
}

func (p BMCDataPart) String() string {
	return string(p)
}

// Missing returns the given parts, that could not be collected, in the order of
// BMCDataParts. It is what a caller, which reads a field of a part, asks before
// making a decision on that field.
func (d BMCData) Missing(parts ...BMCDataPart) []BMCDataPart {
	if len(d.Unavailable) == 0 {
		return nil
	}

	var missing []BMCDataPart

	for _, part := range BMCDataParts {
		if !slices.Contains(parts, part) {
			continue
		}

		_, unavailable := d.Unavailable[part]
		if unavailable {
			missing = append(missing, part)
		}
	}

	return missing
}

// CarryOver returns the data with every part, that could not be collected this
// round, taken from previous instead. The part stays named in Unavailable, so a
// caller still knows, it is looking at what was observed before rather than at
// what is the case now.
func (d BMCData) CarryOver(previous BMCData) BMCData {
	for part := range d.Unavailable {
		switch part {
		case BMCDataPartSystem:
			d.ServerManufacturer = previous.ServerManufacturer
			d.ServerModel = previous.ServerModel
			d.ServerSubModel = previous.ServerSubModel
			d.ServerUUID = previous.ServerUUID
			d.ServerAssetTag = previous.ServerAssetTag
			d.ServerHostName = previous.ServerHostName
			d.ServerSKU = previous.ServerSKU
			d.ServerSerialNumber = previous.ServerSerialNumber
			d.ServerBIOSVersion = previous.ServerBIOSVersion
			d.ServerPowerState = previous.ServerPowerState
			d.ServerHealthStatus = previous.ServerHealthStatus
			d.ServerLocationIndicatorActive = previous.ServerLocationIndicatorActive
			d.ServerLastResetTime = previous.ServerLastResetTime
			d.ServerBootProgress = previous.ServerBootProgress
			d.ServerCPUSockets = previous.ServerCPUSockets

		case BMCDataPartManager:
			d.BMCModel = previous.BMCModel
			d.BMCFirmwareVersion = previous.BMCFirmwareVersion
			d.BMCServiceIdentification = previous.BMCServiceIdentification

		case BMCDataPartProcessor:
			d.ServerProcessorManufacturer = previous.ServerProcessorManufacturer
			d.ServerProcessorArchitecture = previous.ServerProcessorArchitecture
			d.ServerProcessorInstructionSet = previous.ServerProcessorInstructionSet

		case BMCDataPartTrustedModules:
			d.ServerHasTPM = previous.ServerHasTPM

		case BMCDataPartBIOSAttributes:
			d.ServerBIOSAttributes = previous.ServerBIOSAttributes

		case BMCDataPartVirtualMedia:
			d.VirtualMedia = previous.VirtualMedia
		}
	}

	return d
}

// DescribeMissing renders the given parts along with the reason the BMC gave for
// each of them, so an operator sees, what could not be asked and why.
func (d BMCData) DescribeMissing(parts ...BMCDataPart) string {
	descriptions := make([]string, 0, len(parts))

	for _, part := range parts {
		reason, unavailable := d.Unavailable[part]
		if !unavailable {
			continue
		}

		descriptions = append(descriptions, fmt.Sprintf("%s (%s)", part, reason))
	}

	if len(descriptions) == 0 {
		return "nothing"
	}

	return strings.Join(descriptions, ", ")
}

// bmcBootProgressOrder holds the boot progress states in the order, in which
// they are reached during a boot. States not part of this list (e.g. "None" or
// "OEM") carry no ordering information.
var bmcBootProgressOrder = []string{
	"PrimaryProcessorInitializationStarted",
	"BusInitializationStarted",
	"MemoryInitializationStarted",
	"SecondaryProcessorInitializationStarted",
	"PCIResourceConfigStarted",
	"SystemHardwareInitializationComplete",
	"SetupEntered",
	"OSBootStarted",
	"OSRunning",
}

// bmcBootProgressLateState is the first of the boot progress states, which are
// only reached once the firmware handed over to the operating system.
const bmcBootProgressLateState = "OSBootStarted"

// BMCBootProgressHandedOverToOS reports, if a boot progress state is one, that
// is only reached once the firmware handed over to the operating system. A state
// carrying no ordering information is not one of them.
func BMCBootProgressHandedOverToOS(state string) bool {
	index := slices.Index(bmcBootProgressOrder, state)
	lateIndex := slices.Index(bmcBootProgressOrder, bmcBootProgressLateState)

	return index >= 0 && index >= lateIndex
}

// BMCBootProgressBeforeOS reports, if a boot progress state is one, that is
// passed before the firmware hands over to the operating system. A state
// carrying no ordering information is not one of them.
func BMCBootProgressBeforeOS(state string) bool {
	index := slices.Index(bmcBootProgressOrder, state)
	lateIndex := slices.Index(bmcBootProgressOrder, bmcBootProgressLateState)

	return index >= 0 && index < lateIndex
}

// BMCHasRebootedSince reports, if the server has rebooted since the given time,
// by comparing a previous BMC data snapshot with the current one. Since neither
// of the required properties is supported by every BMC, the outcome is
// tri-state and callers need to handle BMCRebootStateUnknown by falling back to
// another signal.
func BMCHasRebootedSince(previous BMCData, current BMCData, since time.Time) BMCRebootState {
	state := BMCRebootStateUnknown

	// A last reset time moving backwards indicates a BMC clock reset, which
	// renders the property useless for the comparison.
	lastResetTimeIsSane := previous.ServerLastResetTime.IsZero() || !current.ServerLastResetTime.Before(previous.ServerLastResetTime)

	if !current.ServerLastResetTime.IsZero() && lastResetTimeIsSane {
		// The BMC clock is not necessarily in sync with our own, so a last
		// reset time after since only proves a reboot, if it also advanced
		// compared to the previous snapshot. Otherwise both snapshots just
		// describe the same reset, reported by a BMC clock running ahead.
		if current.ServerLastResetTime.After(since) && current.ServerLastResetTime.After(previous.ServerLastResetTime) {
			return BMCRebootStateRebooted
		}

		state = BMCRebootStateNotRebooted
	}

	previousProgress := previous.ServerBootProgress
	currentProgress := current.ServerBootProgress

	if bootProgressHasRegressed(previousProgress.LastState, currentProgress.LastState) {
		return BMCRebootStateRebooted
	}

	// Without the time of the last boot progress state, the absence of a
	// regression does not tell, if the server has rebooted. The same applies
	// to a last state time moving backwards, which indicates a BMC clock
	// reset and renders the property useless for the comparison. In both
	// cases, the state derived from the last reset time is kept.
	if currentProgress.LastStateTime.IsZero() || currentProgress.LastStateTime.Before(previousProgress.LastStateTime) {
		return state
	}

	// A boot progress state, that has been entered after the snapshot, only
	// proves a reboot, if the server did not simply move on within the boot it
	// was already in.
	if !currentProgress.LastStateTime.Before(since) &&
		currentProgress.LastStateTime.After(previousProgress.LastStateTime) &&
		bootProgressProvesReboot(previousProgress.LastState, currentProgress.LastState) {
		return BMCRebootStateRebooted
	}

	return BMCRebootStateNotRebooted
}

// bootProgressProvesReboot reports, if entering currentState after previousState
// can only be explained by the server having started over. A step forward is
// what the same boot progressing looks like, and a state, that can not be placed
// in the order of a boot, proves nothing either.
func bootProgressProvesReboot(previousState string, currentState string) bool {
	previousIndex := slices.Index(bmcBootProgressOrder, previousState)
	currentIndex := slices.Index(bmcBootProgressOrder, currentState)

	if previousIndex < 0 || currentIndex < 0 {
		return false
	}

	return currentIndex <= previousIndex
}

// bootProgressHasRegressed reports, if the boot progress fell back from a state
// only reached at the end of a boot to an earlier one, which is only possible
// if the server has rebooted in between.
func bootProgressHasRegressed(previousState string, currentState string) bool {
	previousIndex := slices.Index(bmcBootProgressOrder, previousState)
	currentIndex := slices.Index(bmcBootProgressOrder, currentState)
	lateIndex := slices.Index(bmcBootProgressOrder, bmcBootProgressLateState)

	if previousIndex < lateIndex || currentIndex < 0 {
		return false
	}

	return currentIndex < previousIndex
}

// ServerBMCApplyBIOSAttributesPost represents a request to apply a set of
// BIOS attributes to a server via its BMC.
//
// swagger:model
type ServerBMCApplyBIOSAttributesPost struct {
	// BIOS attribute names and values to apply to the server through the BMC. The
	// attribute names and the value types depend on the vendor of the BMC and the
	// BIOS.
	Attributes map[string]any `json:"attributes" yaml:"attributes"`
}

// ServerBMCLocatePost represents a request to change the state of
// the location indicator LED of a server via its BMC.
//
// swagger:model
type ServerBMCLocatePost struct {
	// True to turn the location indicator LED on, false to turn it off.
	// Example: true
	Active bool `json:"active" yaml:"active"`
}

// BIOSAttribute describes a single BIOS attribute known to the BMC.
//
// swagger:model
type BIOSAttribute struct {
	// Name of the BIOS attribute.
	// Example: NumaNodesPerSocket
	Name string `json:"name" yaml:"name"`

	// Current value of the BIOS attribute on the server.
	// Example: 4
	CurrentValue any `json:"current_value" yaml:"current_value"`

	// Type of the BIOS attribute, for example `Enumeration`, `String`, `Integer`,
	// `Boolean` or `Password`.
	// Example: Enumeration
	Type string `json:"type" yaml:"type"`

	// Lower limit of an `Integer` attribute, if the BMC declares it.
	// Example: 0
	LowerBound *int64 `json:"lower_bound,omitempty" yaml:"lower_bound,omitempty"`

	// Upper limit of an `Integer` attribute, if the BMC declares it.
	// Example: 20
	UpperBound *int64 `json:"upper_bound,omitempty" yaml:"upper_bound,omitempty"`

	// Minimum length in characters of a `String` attribute, if the BMC declares
	// it.
	// Example: 4
	MinLength *int64 `json:"min_length,omitempty" yaml:"min_length,omitempty"`

	// Maximum length in characters of a `String` attribute, if the BMC declares
	// it.
	// Example: 20
	MaxLength *int64 `json:"max_length,omitempty" yaml:"max_length,omitempty"`

	// Values that the BMC accepts for the BIOS attribute. Empty if the attribute
	// is not an enumeration.
	// Example: ["UserMode", "SetupMode"]
	AcceptableValues []string `json:"acceptable_values" yaml:"acceptable_values"`
}

// ServerBMCAttachMedia defines the request to attach installation media to a
// server via its BMC.
//
// swagger:model
type ServerBMCAttachMedia struct {
	// UUID of the provisioning token that owns the token seed in `seed`.
	// Example: 8f6c3d1a-2b4e-4c9a-9f7d-1a2b3c4d5e6f
	TokenUUID string `json:"token_uuid" yaml:"token_uuid"`

	// Name of the token seed that Operations Center uses to generate the
	// installation media. The token seed must be public.
	// Example: default
	Seed string `json:"seed" yaml:"seed"`

	// Type of the image to generate.
	// Enum: iso,raw
	// Example: iso
	Type string `json:"type" yaml:"type"`

	// CPU architecture of the image to generate.
	// Enum: x86_64,aarch64
	// Example: x86_64
	Architecture string `json:"architecture" yaml:"architecture"`

	// Update channel that Operations Center takes the most recent update from to
	// generate the image. Optional. If it is empty, Operations Center uses the
	// default update channel.
	// Example: stable
	Channel string `json:"channel" yaml:"channel"`

	// ID of the virtual media device that the media is attached to, in the
	// `<service>:<bmc-id>` notation, for example `system:1` or `manager:2`. The
	// BMC data of the server lists the virtual media devices.
	// Example: system:1
	VirtualMediaID string `json:"virtual_media_id" yaml:"virtual_media_id"`

	// Also register the virtual media device as the boot device for the next boot
	// of the server. Detaching the media restores the default boot configuration
	// of the server.
	// Example: true
	SetBootDevice bool `json:"set_boot_device" yaml:"set_boot_device"`
}

// ServerBMCDetachMedia defines the request to detach installation media from a
// server via its BMC.
//
// swagger:model
type ServerBMCDetachMedia struct {
	// ID of the virtual media device that the media is detached from, in the
	// `<service>:<bmc-id>` notation, for example `system:1` or `manager:2`. The
	// BMC data of the server lists the virtual media devices.
	// Example: system:1
	VirtualMediaID string `json:"virtual_media_id" yaml:"virtual_media_id"`
}

// BMCTaskState describes the state of a task started via the BMC.
type BMCTaskState string

const (
	BMCTaskStateUnknown   BMCTaskState = "unknown"
	BMCTaskStateRunning   BMCTaskState = "running"
	BMCTaskStateCompleted BMCTaskState = "completed"
)

var bmcTaskStates = map[BMCTaskState]struct{}{
	BMCTaskStateUnknown:   {},
	BMCTaskStateRunning:   {},
	BMCTaskStateCompleted: {},
}

func (s BMCTaskState) String() string {
	return string(s)
}

func (s BMCTaskState) MarshalText() ([]byte, error) {
	return []byte(s), nil
}

func (s *BMCTaskState) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		*s = BMCTaskStateUnknown
		return nil
	}

	_, ok := bmcTaskStates[BMCTaskState(text)]
	if !ok {
		return fmt.Errorf("%q is not a valid BMC task state", string(text))
	}

	*s = BMCTaskState(text)

	return nil
}

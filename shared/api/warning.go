package api

import (
	"time"

	"github.com/google/uuid"
)

// WarningStatus is the acknowledgment status of a warning.
//
// Enum: ["new","acknowledged"]
//
// The status `new` is set again if the problem occurs again.
type WarningStatus string

const (
	WarningStatusNew          WarningStatus = "new"
	WarningStatusAcknowledged WarningStatus = "acknowledged"
)

// WarningStatuses contains the valid statuses of a warning.
var WarningStatuses = map[WarningStatus]struct{}{
	WarningStatusNew:          {},
	WarningStatusAcknowledged: {},
}

// WarningType represents a warning message group.
type WarningType string

const (
	// WarningTypeUnreachable indicates a server is unreachable.
	WarningTypeUnreachable WarningType = "Server unreachable"

	// WarningTypeClusterRollingUpdateNextAction indicates a warning during
	// evaluation of the next rolling cluster update action.
	WarningTypeClusterRollingUpdateNextAction WarningType = "Cluster update next action failed"

	// WarningTypeUpdateRefreshFailed indicates a warning happening during the
	// refresh of the updates.
	WarningTypeUpdateRefreshFailed WarningType = "Update refresh failed"

	// WarningTypeACMECertificateUpdateFailed indicates a warning happening during
	// the ACME certificate udpate.
	WarningTypeACMECertificateUpdateFailed WarningType = "ACME certificate update failed"

	// WarningTypeCertificateExpiration indicates that a certificate is soon to
	// expire.
	WarningTypeCertificateExpiration WarningType = "Certificate expiration"

	// WarningTypeCertificateInvalid indicates a warning happening during
	// validity check of certificates.
	WarningTypeCertificateInvalid WarningType = "Certificate invalid"

	// WarningTypeClusterInventoryResyncFailed indicates a warning during resync
	// of a cluster's inventory.
	WarningTypeClusterInventoryResyncFailed WarningType = "Inventory resync failed"

	// WarningTypeUpdateChannelMismatch indicates a warning where the update
	// channel reported by a server does not match the expected update channel
	// defined in Operations Center.
	WarningTypeUpdateChannelMismatch WarningType = "Update channel mismatch"

	// WarningTypeServerRegistrationScriptletFailed indicates a warning during
	// server registration where the registration scriptlet failed.
	WarningTypeServerRegistrationScriptletFailed WarningType = "Server registration scriptlet failed"

	// WarningTypeVersionDatailsMissing indicates a warning where version details
	// for a given update (OS or application) is missing.
	WarningTypeVersionDatailsMissing WarningType = "Update version details missing"

	// WarningTypeManagementAddressMissing indicates a warning where the network
	// interface with the "management" role of a server does not report an IP
	// address.
	WarningTypeManagementAddressMissing WarningType = "Management address missing"

	// WarningTypeServerLifecycleOperationFailed indicates a warning where a
	// lifecycle operation on a server, for example an evacuation or a restore,
	// failed after it has been triggered, or its result is unknown.
	WarningTypeServerLifecycleOperationFailed WarningType = "Server lifecycle operation failed"

	// WarningTypeServerCertificateSyncFailed indicates a warning where Operations
	// Center failed to update its server certificate on a server.
	WarningTypeServerCertificateSyncFailed WarningType = "Server certificate sync failed"

	// WarningTypeLeaderHandoverIncomplete indicates a warning where a new cluster
	// leader started a leader task, while another member still ran it.
	WarningTypeLeaderHandoverIncomplete WarningType = "Leader handover incomplete"
)

// WarningScope represents a scope for a warning.
type WarningScope struct {
	// Action scope of the warning.
	// Example: sync
	Scope string `json:"scope" yaml:"scope"`

	// Entity the warning relates to.
	// Example: source
	EntityType string `json:"entity_type" yaml:"entity_type"`

	// Name of the entity.
	// Example: mySource
	Entity string `json:"entity" yaml:"entity"`
}

// WarningPut represents configurable properties of a warning.
//
// swagger:model
type WarningPut struct {
	// Current acknowledgment status of the warning.
	// Example: new
	Status WarningStatus `json:"status" yaml:"status"`
}

// Warning represents a record of a warning.
//
// swagger:model
type Warning struct {
	WarningPut `yaml:",inline"`

	// Unique identifier of the warning.
	// Example: a2095069-a527-4b2a-ab23-1739325dcac7
	UUID uuid.UUID `json:"uuid" yaml:"uuid"`

	// Scope of the warning.
	Scope WarningScope `json:"scope" yaml:"scope"`

	// Type of the warning.
	// Example: Networks not imported
	Type WarningType `json:"type" yaml:"type"`

	// First time the warning occurred for the first time, that is, the timestamp
	// when the respective warning has been seen or observed by Operations Center
	// for the first time. RFC3339 format.
	// Example: 2025-01-01T01:00:00Z
	FirstOccurrence time.Time `json:"first_occurrence" yaml:"first_occurrence"`

	// Most recent time the warning occurred, that is, the timestamp when the
	// respective warning has been seen or observed by Operations Center for the
	// last time. RFC3339 format.
	// Example: 2025-01-01T01:00:00Z
	LastOccurrence time.Time `json:"last_occurrence" yaml:"last_occurrence"`

	// Time of the last update of this information in RFC3339 format.
	// Example: 2024-11-12T16:15:00Z
	LastUpdated time.Time `json:"last_updated" yaml:"last_updated"`

	// Messages associated with the warning type.
	// Example: ["message one", "message two"]
	Messages []string `json:"messages" yaml:"messages"`

	// Number of times the warning has been seen.
	// Example: 10
	Count int `json:"count" yaml:"count"`
}

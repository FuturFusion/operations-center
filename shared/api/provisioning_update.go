package api

import (
	"database/sql/driver"
	"fmt"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/lxc/incus-os/incus-osd/api/images"

	"github.com/FuturFusion/operations-center/internal/domain"
)

// UpdateStatus is the status of an update in Operations Center.
type UpdateStatus string

const (
	UpdateStatusUnknown UpdateStatus = "unknown"
	UpdateStatusPending UpdateStatus = "pending"
	UpdateStatusReady   UpdateStatus = "ready"
)

var updateStatuses = map[UpdateStatus]struct{}{
	UpdateStatusUnknown: {},
	UpdateStatusPending: {},
	UpdateStatusReady:   {},
}

func (s UpdateStatus) String() string {
	return string(s)
}

// MarshalText implements the encoding.TextMarshaler interface.
func (s UpdateStatus) MarshalText() ([]byte, error) {
	return []byte(s), nil
}

// UnmarshalText implements the encoding.TextUnmarshaler interface.
func (s *UpdateStatus) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		*s = UpdateStatusUnknown
		return nil
	}

	_, ok := updateStatuses[UpdateStatus(text)]
	if !ok {
		return fmt.Errorf("%q is not a valid update status", string(text))
	}

	*s = UpdateStatus(text)

	return nil
}

// Value implements the sql driver.Valuer interface.
func (s UpdateStatus) Value() (driver.Value, error) {
	return string(s), nil
}

// Scan implements the sql.Scanner interface.
func (s *UpdateStatus) Scan(value any) error {
	if value == nil {
		return fmt.Errorf("null is not a valid update status")
	}

	switch v := value.(type) {
	case string:
		return s.UnmarshalText([]byte(v))

	case []byte:
		return s.UnmarshalText(v)

	default:
		return fmt.Errorf("type %T is not supported for update status", value)
	}
}

// UpdatePut defines the updatable part of an update.
//
// swagger:model
type UpdatePut struct {
	// Names of the update channels that the update is assigned to.
	// Example: ["stable"]
	Channels []string `json:"channels" yaml:"channels"`
}

// UpdateDownloadPost defines the update to download from the update source.
//
// swagger:model
type UpdateDownloadPost struct {
	// Version of the update.
	// Example: 202610272234
	Version string `json:"version" yaml:"version"`

	// Channels holds the name of the channels the update is assigned to.
	// Without channels, the update is assigned to the default channel.
	// Example: ["legacy"]
	Channels []string `json:"channels" yaml:"channels"`
}

// Update defines an update.
//
// swagger:model
type Update struct {
	UpdatePut `yaml:",inline"`

	// UUID of the update.
	UUID uuid.UUID `json:"uuid" yaml:"uuid"`

	// Version of the update as an opaque string.
	// Example: 202501311418
	Version string `json:"version" yaml:"version"`

	// Date when the update was published, in RFC3339 format.
	// Example: 2025-02-12T09:59:00Z
	PublishedAt time.Time `json:"published_at" yaml:"published_at"`

	// Severity of the update.
	// Enum: none,low,medium,high,critical
	// Example: none
	Severity images.UpdateSeverity `json:"severity" yaml:"severity"`

	// Origin of the update.
	// Example: linuxcontainers.org
	Origin string `json:"origin" yaml:"origin"`

	// Path of the update files, relative to the URL of the update source.
	// Example: releases/download/202501311418/
	URL string `json:"url" yaml:"url"`

	// Names of the upstream channels of the update source that the update is
	// part of.
	// Example: ["stable"]
	UpstreamChannels []string `json:"upstream_channels" yaml:"upstream_channels"`

	// Status of the update.
	// Enum: unknown,pending,ready
	// Example: ready
	Status UpdateStatus `json:"update_status" yaml:"update_status"`
}

// UpdateFile defines an update file.
//
// swagger:model
type UpdateFile struct {
	// Filename of the file.
	// Example: IncusOS_202501311418.efi.gz
	Filename string `json:"filename" yaml:"filename"`

	// Size of the file in bytes.
	// Example: 54300000
	Size int `json:"size" yaml:"size"`

	// SHA256 checksum of the file in hex encoding (64 ASCII characters in the alphabet [0-9A-Fa-f]).
	// Example: 11465a836ce54a8f293ac9234aa51050094cfbb8906c1a10ab9487dd92088643
	Sha256 string `json:"sha256"`

	// Component that the file provides.
	// Enum: os,debug,gpu-support,incus,incus-ceph,incus-linstor,migration-manager,openfga,operations-center
	// Example: os
	Component images.UpdateFileComponent `json:"component" yaml:"component"`

	// Type of the file.
	// Enum: image-raw,image-iso,image-manifest,changelog,update-efi,update-usr,update-usr-verity,update-usr-verity-signature,update-secureboot,application
	// Example: image-raw
	Type images.UpdateFileType `json:"type" yaml:"type"`

	// Architecture of the file. Empty means that the file applies to all
	// architectures.
	// Enum: ["","x86_64","aarch64"]
	// Example: x86_64
	Architecture images.UpdateFileArchitecture `json:"architecture" yaml:"architecture"`
}

// UpdateChangelog defines a changelog for an update.
//
// swagger:model
type UpdateChangelog = images.Changelog

// UpdateChangelogs represents a series of changelogs, e.g. for all the updates of a channel.
//
// swagger:model
type UpdateChangelogs []UpdateChangelog

// UpdateFilter holds the query parameters to filter the list of updates.
type UpdateFilter struct {
	// UpstreamChannel is the channel of the update source.
	// Query parameter: "channel".
	UpstreamChannel *string

	// Channel is the update channel in Operations Center.
	// Query parameter: "update_channel".
	Channel *string

	Origin *string
	Status *UpdateStatus
}

// AppendToURLValues adds the fields of the filter that are not empty to query.
// It returns query.
func (f UpdateFilter) AppendToURLValues(query url.Values) url.Values {
	if f.UpstreamChannel != nil {
		query.Add("channel", *f.UpstreamChannel)
	}

	if f.Channel != nil {
		query.Add("update_channel", *f.Channel)
	}

	if f.Origin != nil {
		query.Add("origin", *f.Origin)
	}

	if f.Status != nil {
		query.Add("status", f.Status.String())
	}

	return query
}

// UpdateFilterFromURLValues reads the filter from the query parameters.
// It returns a validation error if the status is invalid.
func UpdateFilterFromURLValues(query url.Values) (UpdateFilter, error) {
	var filter UpdateFilter

	if query.Get("channel") != "" {
		filter.UpstreamChannel = new(query.Get("channel"))
	}

	if query.Get("update_channel") != "" {
		filter.Channel = new(query.Get("update_channel"))
	}

	if query.Get("origin") != "" {
		filter.Origin = new(query.Get("origin"))
	}

	if query.Get("status") != "" {
		var status UpdateStatus
		err := status.UnmarshalText([]byte(query.Get("status")))
		if err != nil {
			return UpdateFilter{}, domain.NewValidationErrf("Invalid value %q for query parameter %q", query.Get("status"), "status")
		}

		filter.Status = &status
	}

	return filter, nil
}

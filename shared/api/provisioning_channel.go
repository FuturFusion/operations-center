package api

import (
	"time"
)

// ChannelPut represents the fields available for update for a channel.
//
// swagger:model
type ChannelPut struct {
	// Description of the channel.
	// Example: stable channel, used for production.
	Description string `json:"description" yaml:"description"`
}

// ChannelPost represents the fields available when creating a channel.
//
// swagger:model
type ChannelPost struct {
	ChannelPut `yaml:",inline"`

	// Name of the channel. The name of a new channel must start with an ASCII
	// letter or a digit, must only contain ASCII letters, digits, ".", "_" and
	// "-" and must not be longer than 63 characters. The name "create" is
	// reserved, regardless of the letter case. Existing channels might not
	// follow these rules.
	// Example: stable
	Name string `json:"name" yaml:"name"`
}

// Channel defines a channel.
//
// swagger:model
type Channel struct {
	ChannelPost `yaml:",inline"`

	// Time of the last update of this information in RFC3339 format.
	// Example: 2024-11-12T16:15:00Z
	LastUpdated time.Time `json:"last_updated" yaml:"last_updated"`
}

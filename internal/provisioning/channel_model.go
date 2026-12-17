package provisioning

import (
	"regexp"
	"strings"
	"time"

	"github.com/FuturFusion/operations-center/internal/domain"
)

//
//generate-expr: Channel

type Channel struct {
	ID          int64     `json:"-"`
	Name        string    `json:"name" db:"primary=yes"`
	Description string    `json:"description"`
	LastUpdated time.Time `json:"-" expr:"last_updated" db:"update_timestamp"`
}

type ChannelFilter struct {
	ID   *int
	Name *string
}

type ChannelUpdate struct {
	ChannelID int `db:"primary=yes"`
	UpdateID  int `db:"primary=yes"`
}

type ChannelUpdateFilter struct {
	ChannelID *int
	UpdateID  *int
}

// The name is part of the URL.
var channelNameRegexp = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// channelNameReserved collides with the create route of the UI, which ignores
// the case.
const channelNameReserved = "create"

func (u Channel) Validate() error {
	if u.Name == "" {
		return domain.NewValidationErrf("Invalid channel, validation of name failed: name must not be empty")
	}

	return nil
}

// ValidateCreate validates a new channel. In addition to Validate, it
// restricts the name. Existing channels might not follow these rules.
func (u Channel) ValidateCreate() error {
	err := u.Validate()
	if err != nil {
		return err
	}

	if !channelNameRegexp.MatchString(u.Name) {
		return domain.NewValidationErrf("Invalid channel, validation of name failed: name must start with a letter or a digit, must only contain letters, digits, %q, %q and %q and must not be longer than 63 characters", ".", "_", "-")
	}

	if strings.EqualFold(u.Name, channelNameReserved) {
		return domain.NewValidationErrf("Invalid channel, validation of name failed: name %q is reserved", channelNameReserved)
	}

	return nil
}

type Channels []Channel

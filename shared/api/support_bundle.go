package api

import (
	"fmt"
)

// SupportBundleType is the type of the resource of a support bundle.
type SupportBundleType string

const (
	SupportBundleTypeCluster  SupportBundleType = "cluster"
	SupportBundleTypeProject  SupportBundleType = "project"
	SupportBundleTypeInstance SupportBundleType = "instance"
	SupportBundleTypeServer   SupportBundleType = "server"
)

var SupportBundleTypes = map[SupportBundleType]struct{}{
	SupportBundleTypeCluster:  {},
	SupportBundleTypeProject:  {},
	SupportBundleTypeInstance: {},
	SupportBundleTypeServer:   {},
}

func (t SupportBundleType) String() string {
	return string(t)
}

// MarshalText implements the encoding.TextMarshaler interface.
func (t SupportBundleType) MarshalText() ([]byte, error) {
	return []byte(t), nil
}

// UnmarshalText implements the encoding.TextUnmarshaler interface.
func (t *SupportBundleType) UnmarshalText(text []byte) error {
	_, ok := SupportBundleTypes[SupportBundleType(text)]
	if !ok {
		return fmt.Errorf("%q is not a valid support bundle type", string(text))
	}

	*t = SupportBundleType(text)

	return nil
}

// SupportBundlePost selects the resource of a support bundle.
//
// swagger:model
type SupportBundlePost struct {
	// Type of the resource.
	// Enum: cluster,project,instance,server
	// Example: instance
	Type SupportBundleType `json:"type" yaml:"type"`

	// Name of the cluster. Required for the types `cluster`, `project` and
	// `instance`.
	// Example: cluster01
	Cluster string `json:"cluster,omitempty" yaml:"cluster,omitempty"`

	// Name of the project. Required for the types `project` and `instance`.
	// Example: default
	Project string `json:"project,omitempty" yaml:"project,omitempty"`

	// Name of the instance. Required for the type `instance`.
	// Example: c1
	Name string `json:"name,omitempty" yaml:"name,omitempty"`

	// Name of the server. Required for the type `server`.
	// Example: server01
	Server string `json:"server,omitempty" yaml:"server,omitempty"`
}

package provisioning

import (
	"fmt"

	"github.com/FuturFusion/operations-center/shared/api"
)

// Statistics holds the number of provisioning entities by their state.
type Statistics struct {
	Servers              map[ServerStatisticsKey]int
	ServersNeedingReboot int
	Clusters             map[api.ClusterStatus]int
	ClusterOperations    map[api.ClusterUpdateInProgress]int
	Tokens               map[TokenStatus]int
	Updates              map[api.UpdateStatus]int
	ChannelUpdates       map[ChannelUpdateStatisticsKey]int
	Channels             int
	TokenSeeds           int
	ClusterTemplates     int
	ClusterArtifacts     int
}

// ServerStatisticsKey groups the servers of the statistics.
type ServerStatisticsKey struct {
	Type   api.ServerType
	Status api.ServerStatus
}

// MarshalText implements the encoding.TextMarshaler interface.
func (k ServerStatisticsKey) MarshalText() ([]byte, error) {
	return fmt.Appendf(nil, "%s/%s", k.Type, k.Status), nil
}

// ChannelUpdateStatisticsKey groups the updates assigned to channels of the statistics.
type ChannelUpdateStatisticsKey struct {
	Channel string
	Status  api.UpdateStatus
}

// MarshalText implements the encoding.TextMarshaler interface.
func (k ChannelUpdateStatisticsKey) MarshalText() ([]byte, error) {
	return fmt.Appendf(nil, "%s/%s", k.Channel, k.Status), nil
}

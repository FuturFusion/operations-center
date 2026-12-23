package inventory

import (
	"fmt"
)

// Statistics holds the number of inventory objects by cluster and type.
type Statistics map[StatisticsKey]int

// StatisticsKey groups the inventory objects of the statistics.
type StatisticsKey struct {
	Cluster string

	// Type is the kind of the inventory object, for example "network_acl".
	Type string
}

// MarshalText implements the encoding.TextMarshaler interface.
func (k StatisticsKey) MarshalText() ([]byte, error) {
	return fmt.Appendf(nil, "%s/%s", k.Cluster, k.Type), nil
}

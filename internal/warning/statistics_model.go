package warning

import (
	"fmt"

	"github.com/FuturFusion/operations-center/shared/api"
)

// Statistics holds the number of warnings by type and status.
type Statistics map[StatisticsKey]int

// StatisticsKey groups the warnings of the statistics.
type StatisticsKey struct {
	Type   api.WarningType
	Status api.WarningStatus
}

// MarshalText implements the encoding.TextMarshaler interface.
func (k StatisticsKey) MarshalText() ([]byte, error) {
	return fmt.Appendf(nil, "%s/%s", k.Type, k.Status), nil
}

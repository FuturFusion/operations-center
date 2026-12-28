package warning

import (
	"github.com/FuturFusion/operations-center/shared/api"
)

// Statistics holds the number of warnings by type and status.
type Statistics map[StatisticsKey]int

// StatisticsKey groups the warnings of the statistics.
type StatisticsKey struct {
	Type   api.WarningType
	Status api.WarningStatus
}

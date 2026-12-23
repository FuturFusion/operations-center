package inventory

// Statistics holds the number of inventory objects by cluster and type.
type Statistics map[StatisticsKey]int

// StatisticsKey groups the inventory objects of the statistics.
type StatisticsKey struct {
	Cluster string

	// Type is the kind of the inventory object, for example "network_acl".
	Type string
}

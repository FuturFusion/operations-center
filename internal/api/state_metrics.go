package api

import (
	"context"
	"fmt"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	clusterEntities "github.com/FuturFusion/operations-center/internal/cluster/repo/sqlite/entities"
	"github.com/FuturFusion/operations-center/internal/image"
	"github.com/FuturFusion/operations-center/internal/inventory"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/metrics"
	"github.com/FuturFusion/operations-center/internal/warning"
	"github.com/FuturFusion/operations-center/shared/api"
)

// stateCollectTimeout limits the time a scrape waits for the state of a
// component. Waiting for the lock of the global database ignores it.
const stateCollectTimeout = 5 * time.Second

var (
	componentStateImage        = metrics.RegisterComponent("state.image")
	componentStateInventory    = metrics.RegisterComponent("state.inventory")
	componentStateProvisioning = metrics.RegisterComponent("state.provisioning")
	componentStateSystem       = metrics.RegisterComponent("state.system")
	componentStateWarning      = metrics.RegisterComponent("state.warning")
)

// stateCollector exposes gauges about the content of the global database. All
// members share the database, so only the leader exposes them.
type stateCollector struct {
	descs    []*prometheus.Desc
	isLeader func(ctx context.Context) (bool, error)
	collect  func(ctx context.Context) ([]prometheus.Metric, error)
}

// Describe implements prometheus.Collector.
func (s stateCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, desc := range s.descs {
		ch <- desc
	}
}

// Collect implements prometheus.Collector. An error reaches the metrics
// handler, which logs and counts it and still serves the other metrics.
func (s stateCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(logger.ContextWithComponent(context.Background(), componentAPI), stateCollectTimeout)
	defer cancel()

	isLeader, err := s.isLeader(ctx)
	if err != nil {
		ch <- prometheus.NewInvalidMetric(s.descs[0], fmt.Errorf("Failed to check for cluster leadership: %w", err))
		return
	}

	if !isLeader {
		return
	}

	collected, err := s.collect(ctx)
	if err != nil {
		ch <- prometheus.NewInvalidMetric(s.descs[0], err)
		return
	}

	for _, metric := range collected {
		ch <- metric
	}
}

func stateDesc(name string, help string, labels ...string) *prometheus.Desc {
	return prometheus.NewDesc(prometheus.BuildFQName(metrics.Namespace, "", name), help, labels, nil)
}

func stateGauge(desc *prometheus.Desc, value int, labelValues ...string) prometheus.Metric {
	metric, err := prometheus.NewConstMetric(desc, prometheus.GaugeValue, float64(value), labelValues...)
	if err != nil {
		return prometheus.NewInvalidMetric(desc, err)
	}

	return metric
}

func newProvisioningStateCollector(isLeader func(ctx context.Context) (bool, error), statisticsSvc provisioning.StatisticsService) stateCollector {
	servers := stateDesc("servers", "Number of servers.", "type", "status")
	serversNeedingReboot := stateDesc("servers_needing_reboot", "Number of servers that need a reboot.")
	clusters := stateDesc("clusters", "Number of clusters.", "status")
	clusterOperations := stateDesc("cluster_operations", "Number of clusters with a running or failed cluster wide operation.", "operation")
	tokens := stateDesc("tokens", "Number of provisioning tokens.", "status")
	updates := stateDesc("updates", "Number of updates.", "status")
	channelUpdates := stateDesc("channel_updates", "Number of updates assigned to a channel.", "channel", "status")
	channels := stateDesc("channels", "Number of channels.")
	tokenSeeds := stateDesc("token_seeds", "Number of token seeds.")
	clusterTemplates := stateDesc("cluster_templates", "Number of cluster templates.")
	clusterArtifacts := stateDesc("cluster_artifacts", "Number of cluster artifacts.")

	return stateCollector{
		descs: []*prometheus.Desc{
			servers, serversNeedingReboot, clusters, clusterOperations, tokens, updates,
			channelUpdates, channels, tokenSeeds, clusterTemplates, clusterArtifacts,
		},
		isLeader: isLeader,
		collect: func(ctx context.Context) ([]prometheus.Metric, error) {
			statistics, err := statisticsSvc.Get(ctx)
			if err != nil {
				return nil, err
			}

			collected := []prometheus.Metric{
				stateGauge(serversNeedingReboot, statistics.ServersNeedingReboot),
				stateGauge(channels, statistics.Channels),
				stateGauge(tokenSeeds, statistics.TokenSeeds),
				stateGauge(clusterTemplates, statistics.ClusterTemplates),
				stateGauge(clusterArtifacts, statistics.ClusterArtifacts),
			}

			for key, count := range statistics.Servers {
				collected = append(collected, stateGauge(servers, count, string(key.Type), string(key.Status)))
			}

			for status, count := range statistics.Clusters {
				collected = append(collected, stateGauge(clusters, count, string(status)))
			}

			for operation, count := range statistics.ClusterOperations {
				collected = append(collected, stateGauge(clusterOperations, count, string(operation)))
			}

			for status, count := range statistics.Tokens {
				collected = append(collected, stateGauge(tokens, count, string(status)))
			}

			for status, count := range statistics.Updates {
				collected = append(collected, stateGauge(updates, count, string(status)))
			}

			for key, count := range statistics.ChannelUpdates {
				collected = append(collected, stateGauge(channelUpdates, count, key.Channel, string(key.Status)))
			}

			return collected, nil
		},
	}
}

func newInventoryStateCollector(isLeader func(ctx context.Context) (bool, error), statisticsSvc inventory.StatisticsService) stateCollector {
	resources := stateDesc("inventory_resources", "Number of inventory objects.", "cluster", "type")

	return stateCollector{
		descs:    []*prometheus.Desc{resources},
		isLeader: isLeader,
		collect: func(ctx context.Context) ([]prometheus.Metric, error) {
			statistics, err := statisticsSvc.Get(ctx)
			if err != nil {
				return nil, err
			}

			collected := make([]prometheus.Metric, 0, len(statistics))
			for key, count := range statistics {
				collected = append(collected, stateGauge(resources, count, key.Cluster, key.Type))
			}

			return collected, nil
		},
	}
}

func newImageStateCollector(isLeader func(ctx context.Context) (bool, error), statisticsSvc image.StatisticsService) stateCollector {
	images := stateDesc("images", "Number of stored Incus images.", "source")
	sources := stateDesc("image_sources", "Number of Incus image sources.")

	return stateCollector{
		descs:    []*prometheus.Desc{images, sources},
		isLeader: isLeader,
		collect: func(ctx context.Context) ([]prometheus.Metric, error) {
			statistics, err := statisticsSvc.Get(ctx)
			if err != nil {
				return nil, err
			}

			collected := []prometheus.Metric{stateGauge(sources, statistics.Sources)}
			for source, count := range statistics.Images {
				collected = append(collected, stateGauge(images, count, source))
			}

			return collected, nil
		},
	}
}

func newWarningStateCollector(isLeader func(ctx context.Context) (bool, error), statisticsSvc warning.StatisticsService) stateCollector {
	warnings := stateDesc("warnings", "Number of warnings.", "type", "status")

	return stateCollector{
		descs:    []*prometheus.Desc{warnings},
		isLeader: isLeader,
		collect: func(ctx context.Context) ([]prometheus.Metric, error) {
			statistics, err := statisticsSvc.Get(ctx)
			if err != nil {
				return nil, err
			}

			collected := make([]prometheus.Metric, 0, len(statistics))
			for key, count := range statistics {
				collected = append(collected, stateGauge(warnings, count, string(key.Type), string(key.Status)))
			}

			return collected, nil
		},
	}
}

// stateMembership is the part of the membership service the system state needs.
type stateMembership interface {
	GetMembers(ctx context.Context) ([]api.ClusterMember, error)
	GetTokens(ctx context.Context) (clusterEntities.ClusterJoinTokens, error)
}

func newSystemStateCollector(isLeader func(ctx context.Context) (bool, error), membershipSvc stateMembership, countFileSets func(ctx context.Context, memberName string) (int, error)) stateCollector {
	members := stateDesc("members", "Number of members of the Operations Center cluster.", "status")
	memberFileSets := stateDesc("member_file_sets", "Number of file sets that only this member of the Operations Center cluster stores.", "member")
	joinTokens := stateDesc("join_tokens", "Number of valid join tokens of the Operations Center cluster.")

	return stateCollector{
		descs:    []*prometheus.Desc{members, memberFileSets, joinTokens},
		isLeader: isLeader,
		collect: func(ctx context.Context) ([]prometheus.Metric, error) {
			clusterMembers, err := membershipSvc.GetMembers(ctx)
			if err != nil {
				return nil, fmt.Errorf("Failed to get the cluster members: %w", err)
			}

			tokens, err := membershipSvc.GetTokens(ctx)
			if err != nil {
				return nil, fmt.Errorf("Failed to get the join tokens: %w", err)
			}

			// Expired join tokens are not part of tokens.
			collected := []prometheus.Metric{stateGauge(joinTokens, len(tokens))}

			memberCounts := map[string]int{"online": 0, "offline": 0}
			for _, member := range clusterMembers {
				status := "online"
				if member.Offline {
					status = "offline"
				}

				memberCounts[status]++

				fileSets, err := countFileSets(ctx, member.Name)
				if err != nil {
					return nil, fmt.Errorf("Failed to count the file sets of cluster member %q: %w", member.Name, err)
				}

				collected = append(collected, stateGauge(memberFileSets, fileSets, member.Name))
			}

			for status, count := range memberCounts {
				collected = append(collected, stateGauge(members, count, status))
			}

			return collected, nil
		},
	}
}

// registerStateCollectors registers the collectors and returns a function,
// which removes them. The registry outlives the daemon.
func registerStateCollectors(registerer prometheus.Registerer, collectors map[*metrics.Component]stateCollector) (unregister func(context.Context) error, _ error) {
	registered := make([]prometheus.Collector, 0, len(collectors))
	unregister = func(context.Context) error {
		for _, collector := range registered {
			registerer.Unregister(collector)
		}

		return nil
	}

	for component, collector := range collectors {
		gated := metrics.GatedCollector(component, collector)

		err := registerer.Register(gated)
		if err != nil {
			_ = unregister(context.Background())

			return nil, fmt.Errorf("Failed to register the metrics of component %q: %w", component.Name(), err)
		}

		registered = append(registered, gated)
	}

	return unregister, nil
}

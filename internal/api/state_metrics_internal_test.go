package api

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"

	clusterEntities "github.com/FuturFusion/operations-center/internal/cluster/repo/sqlite/entities"
	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	hostenv "github.com/FuturFusion/operations-center/internal/environment"
	"github.com/FuturFusion/operations-center/internal/environment/mock"
	"github.com/FuturFusion/operations-center/internal/image"
	imageMock "github.com/FuturFusion/operations-center/internal/image/mock"
	"github.com/FuturFusion/operations-center/internal/inventory"
	inventoryMock "github.com/FuturFusion/operations-center/internal/inventory/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	provisioningMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/util/metrics"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/warning"
	warningMock "github.com/FuturFusion/operations-center/internal/warning/mock"
	"github.com/FuturFusion/operations-center/shared/api"
)

type stateMembershipStub struct {
	members    []api.ClusterMember
	membersErr error
	tokens     clusterEntities.ClusterJoinTokens
	tokensErr  error
}

func (s stateMembershipStub) GetMembers(context.Context) ([]api.ClusterMember, error) {
	return s.members, s.membersErr
}

func (s stateMembershipStub) GetTokens(context.Context) (clusterEntities.ClusterJoinTokens, error) {
	return s.tokens, s.tokensErr
}

func Test_stateCollector(t *testing.T) {
	t.Parallel()

	leader := func(context.Context) (bool, error) { return true, nil }
	follower := func(context.Context) (bool, error) { return false, nil }
	unknownLeader := func(context.Context) (bool, error) { return false, boom.Error }
	fileSets := func(_ context.Context, memberName string) (int, error) { return len(memberName), nil }
	fileSetsErr := func(context.Context, string) (int, error) { return 0, boom.Error }

	imageSvc := &imageMock.StatisticsServiceMock{
		GetFunc: func(context.Context) (image.Statistics, error) {
			return image.Statistics{Images: map[string]int{"linuxcontainers": 2, "": 1}, Sources: 3}, nil
		},
	}

	membership := stateMembershipStub{
		members: []api.ClusterMember{{Name: "m1"}, {Name: "m02"}, {Name: "m003", Offline: true}},
		tokens: clusterEntities.ClusterJoinTokens{
			{ServerName: "m4", ExpirationDate: time.Now().Add(time.Hour)},
			{ServerName: "m5", ExpirationDate: time.Now().Add(time.Hour)},
		},
	}

	tests := []struct {
		name      string
		collector stateCollector

		assertErr require.ErrorAssertionFunc
		want      []string
	}{
		{
			name: "success - provisioning",
			collector: newProvisioningStateCollector(leader, &provisioningMock.StatisticsServiceMock{
				GetFunc: func(context.Context) (provisioning.Statistics, error) {
					return provisioning.Statistics{
						Servers:              map[provisioning.ServerStatisticsKey]int{{Type: api.ServerTypeIncus, Status: api.ServerStatusReady}: 1},
						ServersNeedingReboot: 2,
						Clusters:             map[api.ClusterStatus]int{api.ClusterStatusReady: 3},
						ClusterOperations:    map[api.ClusterUpdateInProgress]int{api.ClusterUpdateInProgressRollingReboot: 4},
						Tokens:               map[provisioning.TokenStatus]int{provisioning.TokenStatusUsedUp: 5},
						Updates:              map[api.UpdateStatus]int{api.UpdateStatusReady: 6},
						ChannelUpdates:       map[provisioning.ChannelUpdateStatisticsKey]int{{Channel: "stable", Status: api.UpdateStatusReady}: 7},
						Channels:             8,
						TokenSeeds:           9,
						ClusterTemplates:     10,
						ClusterArtifacts:     11,
					}, nil
				},
			}),

			assertErr: require.NoError,
			want: []string{
				`operations_center_channel_updates{channel="stable",status="ready"} 7`,
				`operations_center_channels{} 8`,
				`operations_center_cluster_artifacts{} 11`,
				`operations_center_cluster_operations{operation="rolling reboot"} 4`,
				`operations_center_cluster_templates{} 10`,
				`operations_center_clusters{status="ready"} 3`,
				`operations_center_servers{status="ready",type="incus"} 1`,
				`operations_center_servers_needing_reboot{} 2`,
				`operations_center_token_seeds{} 9`,
				`operations_center_tokens{status="used_up"} 5`,
				`operations_center_updates{status="ready"} 6`,
			},
		},
		{
			name: "success - inventory",
			collector: newInventoryStateCollector(leader, &inventoryMock.StatisticsServiceMock{
				GetFunc: func(context.Context) (inventory.Statistics, error) {
					return inventory.Statistics{{Cluster: "one", Type: "instance"}: 3}, nil
				},
			}),

			assertErr: require.NoError,
			want:      []string{`operations_center_inventory_resources{cluster="one",type="instance"} 3`},
		},
		{
			name:      "success - image",
			collector: newImageStateCollector(leader, imageSvc),

			assertErr: require.NoError,
			want: []string{
				`operations_center_image_sources{} 3`,
				`operations_center_images{source=""} 1`,
				`operations_center_images{source="linuxcontainers"} 2`,
			},
		},
		{
			name: "success - warning",
			collector: newWarningStateCollector(leader, &warningMock.StatisticsServiceMock{
				GetFunc: func(context.Context) (warning.Statistics, error) {
					return warning.Statistics{{Type: api.WarningTypeUnreachable, Status: api.WarningStatusNew}: 2}, nil
				},
			}),

			assertErr: require.NoError,
			want:      []string{`operations_center_warnings{status="new",type="Server unreachable"} 2`},
		},
		{
			name:      "success - system",
			collector: newSystemStateCollector(leader, membership, fileSets),

			assertErr: require.NoError,
			want: []string{
				`operations_center_join_tokens{} 2`,
				`operations_center_member_file_sets{member="m003"} 4`,
				`operations_center_member_file_sets{member="m02"} 3`,
				`operations_center_member_file_sets{member="m1"} 2`,
				`operations_center_members{status="offline"} 1`,
				`operations_center_members{status="online"} 2`,
			},
		},
		{
			name:      "success - a follower exposes nothing",
			collector: newImageStateCollector(follower, imageSvc),

			assertErr: require.NoError,
			want:      nil,
		},
		{
			name:      "error - leadership unknown",
			collector: newImageStateCollector(unknownLeader, imageSvc),

			assertErr: boom.ErrorIs,
			want:      nil,
		},
		{
			name: "error - provisioning",
			collector: newProvisioningStateCollector(leader, &provisioningMock.StatisticsServiceMock{
				GetFunc: func(context.Context) (provisioning.Statistics, error) { return provisioning.Statistics{}, boom.Error },
			}),

			assertErr: boom.ErrorIs,
			want:      nil,
		},
		{
			name: "error - inventory",
			collector: newInventoryStateCollector(leader, &inventoryMock.StatisticsServiceMock{
				GetFunc: func(context.Context) (inventory.Statistics, error) { return nil, boom.Error },
			}),

			assertErr: boom.ErrorIs,
			want:      nil,
		},
		{
			name: "error - image",
			collector: newImageStateCollector(leader, &imageMock.StatisticsServiceMock{
				GetFunc: func(context.Context) (image.Statistics, error) { return image.Statistics{}, boom.Error },
			}),

			assertErr: boom.ErrorIs,
			want:      nil,
		},
		{
			name: "error - warning",
			collector: newWarningStateCollector(leader, &warningMock.StatisticsServiceMock{
				GetFunc: func(context.Context) (warning.Statistics, error) { return nil, boom.Error },
			}),

			assertErr: boom.ErrorIs,
			want:      nil,
		},
		{
			name:      "error - members",
			collector: newSystemStateCollector(leader, stateMembershipStub{membersErr: boom.Error}, fileSets),

			assertErr: boom.ErrorIs,
			want:      nil,
		},
		{
			name:      "error - join tokens",
			collector: newSystemStateCollector(leader, stateMembershipStub{tokensErr: boom.Error}, fileSets),

			assertErr: boom.ErrorIs,
			want:      nil,
		},
		{
			name:      "error - file sets",
			collector: newSystemStateCollector(leader, membership, fileSetsErr),

			assertErr: boom.ErrorIs,
			want:      nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			registry := prometheus.NewPedanticRegistry()
			require.NoError(t, registry.Register(tc.collector))

			// Run test
			families, err := registry.Gather()

			// Assert
			tc.assertErr(t, err)

			var got []string
			for _, family := range families {
				for _, metric := range family.GetMetric() {
					labels := make([]string, 0, len(metric.GetLabel()))
					for _, label := range metric.GetLabel() {
						labels = append(labels, fmt.Sprintf("%s=%q", label.GetName(), label.GetValue()))
					}

					got = append(got, fmt.Sprintf("%s{%s} %g", family.GetName(), strings.Join(labels, ","), metric.GetGauge().GetValue()))
				}
			}

			require.Equal(t, tc.want, got)

			problems, err := testutil.CollectAndLint(tc.collector)
			tc.assertErr(t, err)
			require.Empty(t, problems, "the metrics follow the naming rules")
		})
	}
}

func Test_stateCollector_timeout(t *testing.T) {
	t.Parallel()

	// Setup
	var leaderDeadline, collectDeadline time.Time

	collector := stateCollector{
		descs: []*prometheus.Desc{stateDesc("test", "Test.")},
		isLeader: func(ctx context.Context) (bool, error) {
			leaderDeadline, _ = ctx.Deadline()
			return true, nil
		},
		collect: func(ctx context.Context) ([]prometheus.Metric, error) {
			collectDeadline, _ = ctx.Deadline()
			return nil, nil
		},
	}

	want := time.Now().Add(stateCollectTimeout)

	// Run test
	count := testutil.CollectAndCount(collector)

	// Assert
	require.Equal(t, 0, count)
	require.WithinDuration(t, want, leaderDeadline, time.Second, "the leadership check needs a deadline")
	require.WithinDuration(t, want, collectDeadline, time.Second, "the collection needs a deadline")
}

func Test_stateMetrics_daemon(t *testing.T) {
	// Setup
	tmpDir := t.TempDir()

	env := &mock.EnvironmentMock{
		OSFunc:                 func() hostenv.OS { return hostenv.OSOther },
		HasIncusOSStateDirFunc: func() bool { return false },
		GetUnixSocketFunc:      func() string { return filepath.Join(tmpDir, "unix.socket") },
		VarDirFunc:             func() string { return tmpDir },
		CacheDirFunc:           func() string { return tmpDir },
		UsrShareDirFunc:        func() string { return tmpDir },
		GetTokenFunc:           func(ctx context.Context) (string, error) { return "", nil },
		ClusteredFunc:          func() bool { return false },
	}

	config.InitTest(t, env, nil, config.InternalConfig{
		IsBackgroundTasksDisabled: true,
		SourcePollSkipFirst:       true,
	})

	metrics.SetEnabledComponents([]string{"state"})
	t.Cleanup(func() { metrics.SetEnabledComponents(nil) })

	d := NewDaemon(t.Context(), env)
	stop := sync.OnceValue(func() error { return d.Stop(context.Background()) })

	t.Cleanup(func() { _ = stop() })

	require.NoError(t, d.Start(t.Context()))

	// Inventory objects and warnings have no series without entities.
	for _, stmt := range []string{
		`INSERT INTO clusters (uuid, name, connection_url, status, last_updated, channel_id) SELECT 'a', 'one', 'https://one', 'ready', '2026-01-01', id FROM channels LIMIT 1`,
		`INSERT INTO network_zones (uuid, cluster_id, project_name, name, object, last_updated) SELECT 'a', id, 'default', 'zone', '{}', '2026-01-01' FROM clusters`,
		`INSERT INTO warnings (uuid, type, scope, entity_type, entity, status, messages, count, first_occurrence, last_occurrence, last_updated) VALUES ('a', 'Server unreachable', 's', 'server', 'one', 'new', '[]', 1, '2026-01-01', '2026-01-01', '2026-01-01')`,
	} {
		_, err := d.GlobalDBTest(t).ExecContext(t.Context(), stmt)
		require.NoError(t, err, stmt)
	}

	stateMetrics := []string{
		"operations_center_servers",
		"operations_center_channels",
		"operations_center_image_sources",
		"operations_center_inventory_resources",
		"operations_center_warnings",
	}

	wantComponents := map[string][]string{
		"state.provisioning": {
			"operations_center_channels",
			"operations_center_cluster_artifacts",
			"operations_center_cluster_operations",
			"operations_center_cluster_templates",
			"operations_center_clusters",
			"operations_center_servers",
			"operations_center_servers_needing_reboot",
			"operations_center_token_seeds",
			"operations_center_tokens",
		},
		"state.inventory": {"operations_center_inventory_resources"},
		"state.image":     {"operations_center_image_sources"},
		"state.warning":   {"operations_center_warnings"},
		"state.system":    {},
	}

	// Run test
	gotComponents := make(map[string][]string, len(wantComponents))
	for component := range wantComponents {
		metrics.SetEnabledComponents([]string{component})
		gotComponents[component] = gatherNames(t, metrics.Gatherer())
	}

	metrics.SetEnabledComponents([]string{"state"})

	running, runningErr := testutil.GatherAndCount(metrics.Gatherer(), stateMetrics...)
	members, membersErr := testutil.GatherAndCount(metrics.Gatherer(), "operations_center_members")
	stopErr := stop()
	stopped, stoppedErr := testutil.GatherAndCount(metrics.Gatherer(), stateMetrics...)

	// Assert
	require.Equal(t, wantComponents, gotComponents, "every component exposes only its own metrics")
	require.NoError(t, runningErr, "every query needs to work with the global database")
	require.Equal(t, len(api.ServerTypes)*len(api.ServerStatuses)+4, running, "every state component needs to be registered")
	require.NoError(t, membersErr)
	require.Equal(t, 0, members, "a standalone Operations Center has no members")
	require.NoError(t, stopErr)
	require.NoError(t, stoppedErr)
	require.Equal(t, 0, stopped, "a stopped daemon exposes no state")
}

// failingRegisterer fails the registration number failAt.
type failingRegisterer struct {
	*prometheus.Registry

	calls  int
	failAt int
}

func (f *failingRegisterer) Register(collector prometheus.Collector) error {
	f.calls++
	if f.calls == f.failAt {
		return boom.Error
	}

	return f.Registry.Register(collector)
}

func gatherNames(t *testing.T, gatherer prometheus.Gatherer) []string {
	t.Helper()

	families, err := gatherer.Gather()
	require.NoError(t, err)

	names := make([]string, 0, len(families))
	for _, family := range families {
		names = append(names, family.GetName())
	}

	return names
}

func testStateCollectors() map[*metrics.Component]stateCollector {
	leader := func(context.Context) (bool, error) { return true, nil }

	return map[*metrics.Component]stateCollector{
		metrics.RegisterComponent("test.image"): newImageStateCollector(leader, &imageMock.StatisticsServiceMock{
			GetFunc: func(context.Context) (image.Statistics, error) { return image.Statistics{Sources: 1}, nil },
		}),
		metrics.RegisterComponent("test.warning"): newWarningStateCollector(leader, &warningMock.StatisticsServiceMock{
			GetFunc: func(context.Context) (warning.Statistics, error) {
				return warning.Statistics{{Type: api.WarningTypeUnreachable, Status: api.WarningStatusNew}: 1}, nil
			},
		}),
	}
}

func Test_registerStateCollectors(t *testing.T) {
	// Setup
	collectors := testStateCollectors()
	registry := prometheus.NewRegistry()

	metrics.SetEnabledComponents([]string{"test"})
	t.Cleanup(func() { metrics.SetEnabledComponents(nil) })

	// Run test
	unregister, err := registerStateCollectors(registry, collectors)
	require.NoError(t, err)

	enabled := gatherNames(t, registry)

	metrics.SetEnabledComponents(nil)

	disabled := gatherNames(t, registry)

	_, duplicateErr := registerStateCollectors(registry, collectors)
	unregisterErr := unregister(t.Context())
	_, againErr := registerStateCollectors(registry, collectors)

	// Assert
	require.Equal(t, []string{"operations_center_image_sources", "operations_center_warnings"}, enabled)
	require.Empty(t, disabled, "a disabled component exposes no metrics")
	require.ErrorAs(t, duplicateErr, &prometheus.AlreadyRegisteredError{}, "a second registration needs to fail")
	require.NoError(t, unregisterErr)
	require.NoError(t, againErr, "a restarted daemon can register the collectors again")
}

func Test_registerStateCollectors_rollback(t *testing.T) {
	// Setup
	collectors := testStateCollectors()
	registerer := &failingRegisterer{Registry: prometheus.NewRegistry(), calls: 0, failAt: len(collectors)}

	metrics.SetEnabledComponents([]string{"test"})
	t.Cleanup(func() { metrics.SetEnabledComponents(nil) })

	// Run test
	unregister, err := registerStateCollectors(registerer, collectors)
	remaining := gatherNames(t, registerer)

	// Assert
	boom.ErrorIs(t, err)
	require.Nil(t, unregister)
	require.Equal(t, len(collectors), registerer.calls, "the last registration needs to fail")
	require.Empty(t, remaining, "a failed registration leaves no collectors behind")
}

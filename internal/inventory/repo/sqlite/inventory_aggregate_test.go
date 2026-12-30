package sqlite_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/inventory"
	inventorySqlite "github.com/FuturFusion/operations-center/internal/inventory/repo/sqlite"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/sqlite/entities"
	"github.com/FuturFusion/operations-center/internal/sql/cowsql/cowsqltest"
	"github.com/FuturFusion/operations-center/internal/sql/dbschema/seed"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/expropts"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
)

func TestInventoryAggregateDatabaseActions(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// Create a new temporary database.
	db, err := cowsqltest.Open(t)
	require.NoError(t, err)

	t.Cleanup(func() {
		err = db.Close()
		require.NoError(t, err)
	})

	tx := transaction.Enable(db)
	stmts, err := entities.PrepareStmts(tx.(transaction.Preparer), false)
	require.NoError(t, err)

	ctx = entities.WithPreparedStmts(ctx, stmts)

	err = seed.DB(ctx, db.DB, seed.Config{})
	require.NoError(t, err)

	aggregateRepo := inventorySqlite.NewInventoryAggregate(db)

	aggregates, err := aggregateRepo.GetAllWithFilter(ctx, inventory.InventoryAggregateFilter{
		Clusters: []string{"cluster-00000001"},
	})
	require.NoError(t, err)

	require.Len(t, aggregates, 1)

	aggregate := aggregates[0]

	require.Equal(t, "cluster-00000001", aggregate.Cluster)
	require.NotEmpty(t, aggregate.Servers)
	require.NotEmpty(t, aggregate.Images)
	require.NotEmpty(t, aggregate.Instances)
	require.NotEmpty(t, aggregate.Networks)
	require.NotEmpty(t, aggregate.NetworkACLs)
	require.NotEmpty(t, aggregate.NetworkAddressSets)
	require.NotEmpty(t, aggregate.NetworkForwards)
	require.NotEmpty(t, aggregate.NetworkIntegrations)
	require.NotEmpty(t, aggregate.NetworkLoadBalancers)
	require.NotEmpty(t, aggregate.NetworkPeers)
	require.NotEmpty(t, aggregate.NetworkZones)
	require.NotEmpty(t, aggregate.Profiles)
	require.NotEmpty(t, aggregate.Projects)
	require.NotEmpty(t, aggregate.StorageBuckets)
	require.NotEmpty(t, aggregate.StoragePools)
	require.NotEmpty(t, aggregate.StorageVolumes)

	wantInstanceUUIDs, err := inventorySqlite.NewInstance(db).GetAllUUIDsWithFilter(ctx, inventory.InstanceFilter{
		Cluster: new("cluster-00000001"),
	})
	require.NoError(t, err)

	gotInstanceUUIDs := make([]uuid.UUID, 0, len(aggregate.Instances))
	for _, instance := range aggregate.Instances {
		gotInstanceUUIDs = append(gotInstanceUUIDs, instance.UUID)
	}

	require.ElementsMatch(t, wantInstanceUUIDs, gotInstanceUUIDs, "instance UUIDs match the per kind repository")

	wantNetworkAddressSets, err := inventorySqlite.NewNetworkAddressSet(db).GetAllWithFilter(ctx, inventory.NetworkAddressSetFilter{
		Cluster: new("cluster-00000001"),
	})
	require.NoError(t, err)

	// The aggregate does not contain the database ID and the time of the last update.
	for i := range wantNetworkAddressSets {
		wantNetworkAddressSets[i].ID = 0
		wantNetworkAddressSets[i].LastUpdated = time.Time{}
	}

	require.ElementsMatch(t, wantNetworkAddressSets, aggregate.NetworkAddressSets, "network address sets match the per kind repository")

	wantNetworkForwards, err := inventorySqlite.NewNetworkForward(db).GetAllWithFilter(ctx, inventory.NetworkForwardFilter{
		Cluster: new("cluster-00000001"),
	})
	require.NoError(t, err)

	for i := range wantNetworkForwards {
		wantNetworkForwards[i].ID = 0
		wantNetworkForwards[i].LastUpdated = time.Time{}
	}

	require.ElementsMatch(t, wantNetworkForwards, aggregate.NetworkForwards, "network forwards match the per kind repository")

	wantNetworkLoadBalancers, err := inventorySqlite.NewNetworkLoadBalancer(db).GetAllWithFilter(ctx, inventory.NetworkLoadBalancerFilter{
		Cluster: new("cluster-00000001"),
	})
	require.NoError(t, err)

	for i := range wantNetworkLoadBalancers {
		wantNetworkLoadBalancers[i].ID = 0
		wantNetworkLoadBalancers[i].LastUpdated = time.Time{}
	}

	require.ElementsMatch(t, wantNetworkLoadBalancers, aggregate.NetworkLoadBalancers, "network load balancers match the per kind repository")

	wantNetworkPeers, err := inventorySqlite.NewNetworkPeer(db).GetAllWithFilter(ctx, inventory.NetworkPeerFilter{
		Cluster: new("cluster-00000001"),
	})
	require.NoError(t, err)

	for i := range wantNetworkPeers {
		wantNetworkPeers[i].ID = 0
		wantNetworkPeers[i].LastUpdated = time.Time{}
	}

	require.ElementsMatch(t, wantNetworkPeers, aggregate.NetworkPeers, "network peers match the per kind repository")

	for _, item := range aggregate.Images {
		require.NotEqual(t, uuid.Nil, item.UUID, "image %q has a UUID", item.Name)
	}

	for _, item := range aggregate.Instances {
		require.NotEqual(t, uuid.Nil, item.UUID, "instance %q has a UUID", item.Name)
	}

	for _, item := range aggregate.Networks {
		require.NotEqual(t, uuid.Nil, item.UUID, "network %q has a UUID", item.Name)
	}

	for _, item := range aggregate.NetworkACLs {
		require.NotEqual(t, uuid.Nil, item.UUID, "network ACL %q has a UUID", item.Name)
	}

	for _, item := range aggregate.NetworkAddressSets {
		require.NotEqual(t, uuid.Nil, item.UUID, "network address set %q has a UUID", item.Name)
	}

	for _, item := range aggregate.NetworkForwards {
		require.NotEqual(t, uuid.Nil, item.UUID, "network forward %q has a UUID", item.Name)
	}

	for _, item := range aggregate.NetworkIntegrations {
		require.NotEqual(t, uuid.Nil, item.UUID, "network integration %q has a UUID", item.Name)
	}

	for _, item := range aggregate.NetworkLoadBalancers {
		require.NotEqual(t, uuid.Nil, item.UUID, "network load balancer %q has a UUID", item.Name)
	}

	for _, item := range aggregate.NetworkPeers {
		require.NotEqual(t, uuid.Nil, item.UUID, "network peer %q has a UUID", item.Name)
	}

	for _, item := range aggregate.NetworkZones {
		require.NotEqual(t, uuid.Nil, item.UUID, "network zone %q has a UUID", item.Name)
	}

	for _, item := range aggregate.Profiles {
		require.NotEqual(t, uuid.Nil, item.UUID, "profile %q has a UUID", item.Name)
	}

	for _, item := range aggregate.Projects {
		require.NotEqual(t, uuid.Nil, item.UUID, "project %q has a UUID", item.Name)
	}

	for _, item := range aggregate.StorageBuckets {
		require.NotEqual(t, uuid.Nil, item.UUID, "storage bucket %q has a UUID", item.Name)
	}

	for _, item := range aggregate.StoragePools {
		require.NotEqual(t, uuid.Nil, item.UUID, "storage pool %q has a UUID", item.Name)
	}

	for _, item := range aggregate.StorageVolumes {
		require.NotEqual(t, uuid.Nil, item.UUID, "storage volume %q has a UUID", item.Name)
	}
}

func TestInventoryAggregate_GetAllWithFilter_invalidExpression(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		expression string

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:       "error - non bool expression",
			expression: `"string"`,

			assertErr: errassert.ValidationErrorContains("Failed to compile filter expression"),
		},
		{
			name:       "error - too long",
			expression: strings.Repeat("(", 500_000),

			assertErr: errassert.ValidationErrorContains("Expression is too long"),
		},
		{
			name:       "error - nested too deeply",
			expression: strings.Repeat("(", expropts.MaxExpressionNestingDepth+1) + "true" + strings.Repeat(")", expropts.MaxExpressionNestingDepth+1),

			assertErr: errassert.ValidationErrorContains("Expression is nested too deeply"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			aggregateRepo := inventorySqlite.NewInventoryAggregate(nil)

			// Run test
			aggregates, err := aggregateRepo.GetAllWithFilter(context.Background(), inventory.InventoryAggregateFilter{
				Expression: &tc.expression,
			})

			// Assert
			tc.assertErr(t, err)
			require.Nil(t, aggregates, "no aggregates are returned for an invalid expression")
		})
	}
}

func TestInventoryAggregate_GetAllWithFilter_secrets(t *testing.T) {
	t.Parallel()

	// Setup
	ctx := context.Background()

	db, err := cowsqltest.Open(t)
	require.NoError(t, err)

	t.Cleanup(func() {
		err = db.Close()
		require.NoError(t, err)
	})

	tx := transaction.Enable(db)
	stmts, err := entities.PrepareStmts(tx.(transaction.Preparer), false)
	require.NoError(t, err)

	ctx = entities.WithPreparedStmts(ctx, stmts)

	err = seed.DB(ctx, db.DB, seed.Config{})
	require.NoError(t, err)

	instanceRepo := inventorySqlite.NewInstance(db)
	instances, err := instanceRepo.GetAllWithFilter(ctx, inventory.InstanceFilter{Cluster: new("cluster-00000001")})
	require.NoError(t, err)
	require.NotEmpty(t, instances)

	instance := instances[0]
	instance.Object.Config = map[string]string{"user.password": "s3cr3t", "limits.cpu": "2"}
	_, err = instanceRepo.UpdateByUUID(ctx, instance)
	require.NoError(t, err)

	aggregateRepo := inventorySqlite.NewInventoryAggregate(db)

	tests := []struct {
		name       string
		expression string

		wantInstances int
	}{
		{
			name:       "public value",
			expression: `kind == "instance" && name == "` + instance.Name + `" && object.config["limits.cpu"] == "2"`,

			wantInstances: 1,
		},
		{
			name:       "secret value",
			expression: `kind == "instance" && object.config["user.password"] == "s3cr3t"`,

			wantInstances: 0,
		},
		{
			name:       "secret value in JSON",
			expression: `kind == "instance" && toJSON(object) contains "s3cr3t"`,

			wantInstances: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			aggregates, err := aggregateRepo.GetAllWithFilter(ctx, inventory.InventoryAggregateFilter{
				Clusters:   []string{"cluster-00000001"},
				Expression: &tc.expression,
			})

			// Assert
			require.NoError(t, err)

			count := 0
			for _, aggregate := range aggregates {
				count += len(aggregate.Instances)
			}

			require.Equal(t, tc.wantInstances, count, "The filter does not see the secret")
		})
	}
}

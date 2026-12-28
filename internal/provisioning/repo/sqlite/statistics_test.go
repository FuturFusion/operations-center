package sqlite_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/sqlite"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/sqlite/entities"
	"github.com/FuturFusion/operations-center/internal/sql/cowsql/cowsqltest"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/testing/uuidgen"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestStatistics_Get(t *testing.T) {
	t.Parallel()

	// Setup
	now := time.Now().UTC()

	db, err := cowsqltest.Open(t)
	require.NoError(t, err)

	t.Cleanup(func() {
		require.NoError(t, db.Close())
	})

	tx := transaction.Enable(db)
	stmts, err := entities.PrepareStmts(tx.(transaction.Preparer), false)
	require.NoError(t, err)

	ctx := entities.WithPreparedStmts(t.Context(), stmts)

	clusterRepo := sqlite.NewCluster(tx)
	for name, cluster := range map[string]provisioning.Cluster{
		"idle":      {Status: api.ClusterStatusReady},
		"rebooting": {Status: api.ClusterStatusReady, UpdateStatus: api.ClusterUpdateStatus{InProgressStatus: api.ClusterUpdateInProgressStatus{InProgress: api.ClusterUpdateInProgressRollingReboot}}},
		"legacy":    {Status: api.ClusterStatusReady},
		"unknown":   {Status: api.ClusterStatusUnknown},
		"failed":    {Status: api.ClusterStatusPending, UpdateStatus: api.ClusterUpdateStatus{InProgressStatus: api.ClusterUpdateInProgressStatus{InProgress: api.ClusterUpdateInProgressError}}},
	} {
		cluster.Name = name
		cluster.ConnectionURL = "https://" + name
		cluster.Certificate = &name
		cluster.Channel = "stable"
		cluster.LastUpdated = now

		_, err = clusterRepo.Create(ctx, cluster)
		require.NoError(t, err)
	}

	serverRepo := sqlite.NewServer(tx)
	for name, server := range map[string]provisioning.Server{
		"one":   {Type: api.ServerTypeIncus, Status: api.ServerStatusReady},
		"two":   {Type: api.ServerTypeIncus, Status: api.ServerStatusReady, VersionData: api.ServerVersionData{OS: api.OSVersionData{NeedsReboot: true}}},
		"three": {Type: api.ServerTypeOperationsCenter, Status: api.ServerStatusOffline},
		"four":  {Type: "", Status: api.ServerStatusUnregistered},
		"five":  {Type: "", Status: api.ServerStatusUnregistered},
		"six":   {Type: api.ServerTypeUnknown, Status: api.ServerStatusUnregistered},
	} {
		server.Name = name
		server.ConnectionURL = "https://" + name
		server.Certificate = &name
		server.Channel = "stable"
		server.LastUpdated = now
		server.LastSeen = now

		_, err = serverRepo.Create(ctx, server)
		require.NoError(t, err)
	}

	// Rows from before these columns existed hold an empty string.
	_, err = db.ExecContext(ctx, `UPDATE servers SET version_data = '' WHERE name = 'one'`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE clusters SET update_status = '' WHERE name = 'idle'`)
	require.NoError(t, err)

	_, err = db.ExecContext(ctx, `UPDATE clusters SET status = '' WHERE name = 'legacy'`)
	require.NoError(t, err)

	tokenRepo := sqlite.NewToken(tx)
	for pattern, token := range map[string]provisioning.Token{
		"1": {UsesRemaining: 1, ExpireAt: now.Add(time.Hour)},
		"2": {UsesRemaining: 1, ExpireAt: provisioning.ExpireAtInfinity},
		"3": {UsesRemaining: 0, ExpireAt: now.Add(time.Hour)},
		"4": {UsesRemaining: 1, ExpireAt: now.Add(-time.Hour)},
		"5": {UsesRemaining: 0, ExpireAt: now.Add(-time.Hour)},
	} {
		token.UUID = uuidgen.FromPattern(t, pattern)
		token.Channel = "stable"

		_, err = tokenRepo.Create(ctx, token)
		require.NoError(t, err)
	}

	for _, stmt := range []string{
		`INSERT INTO tokens_seeds (token_id, name, description, public, seeds, last_updated) SELECT id, 'seed', '', 0, '{}', '2026-01-01' FROM tokens LIMIT 2`,
		`INSERT INTO cluster_members (id, name, description, address, schema) VALUES (100, 'm', '', 'm:8443', 1)`,
		`INSERT INTO cluster_templates (name, description, service_config_template, application_config_template, variables, last_updated) VALUES ('template', '', '', '', '{}', '2026-01-01')`,
		`INSERT INTO cluster_artifacts (cluster_id, name, description, properties, files, last_updated, member_id) SELECT id, 'artifact', '', '{}', '[]', '2026-01-01', 100 FROM clusters`,
		`INSERT INTO channels (name, description) VALUES ('testing', '')`,
		`INSERT INTO updates (uuid, origin, version, published_at, severity, upstream_channels, files, status, member_id) VALUES
			('a', '', '1', '2026-01-01', 'none', '', '[]', 'ready', 100),
			('b', '', '2', '2026-01-01', 'none', '', '[]', 'ready', 100),
			('c', '', '3', '2026-01-01', 'none', '', '[]', 'pending', 100),
			('d', '', '4', '2026-01-01', 'none', '', '[]', '', 100),
			('e', '', '5', '2026-01-01', 'none', '', '[]', 'unknown', 100)`,
		// Update a is in both channels, b, d and e in one, c in none.
		`INSERT INTO channels_updates (channel_id, update_id) SELECT channels.id, updates.id FROM channels, updates WHERE updates.uuid = 'a' OR (updates.uuid IN ('b', 'd', 'e') AND channels.name = 'stable')`,
	} {
		_, err = db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}

	// Run test
	got, err := sqlite.NewStatistics(tx).Get(ctx, now)

	// Assert
	require.NoError(t, err)
	require.Equal(t, provisioning.Statistics{
		Servers: map[provisioning.ServerStatisticsKey]int{
			{Type: api.ServerTypeIncus, Status: api.ServerStatusReady}:              2,
			{Type: api.ServerTypeOperationsCenter, Status: api.ServerStatusOffline}: 1,
			{Type: api.ServerTypeUnknown, Status: api.ServerStatusUnregistered}:     3,
		},
		ServersNeedingReboot: 1,
		Clusters: map[api.ClusterStatus]int{
			api.ClusterStatusReady:   2,
			api.ClusterStatusPending: 1,
			api.ClusterStatusUnknown: 2,
		},
		ClusterOperations: map[api.ClusterUpdateInProgress]int{
			api.ClusterUpdateInProgressRollingReboot: 1,
			api.ClusterUpdateInProgressError:         1,
		},
		Tokens: map[provisioning.TokenStatus]int{
			provisioning.TokenStatusValid:   2,
			provisioning.TokenStatusUsedUp:  1,
			provisioning.TokenStatusExpired: 2,
		},
		Updates: map[api.UpdateStatus]int{
			api.UpdateStatusReady:   2,
			api.UpdateStatusPending: 1,
			api.UpdateStatusUnknown: 2,
		},
		ChannelUpdates: map[provisioning.ChannelUpdateStatisticsKey]int{
			{Channel: "stable", Status: api.UpdateStatusReady}:   2,
			{Channel: "stable", Status: api.UpdateStatusUnknown}: 2,
			{Channel: "testing", Status: api.UpdateStatusReady}:  1,
		},
		Channels:         2,
		TokenSeeds:       2,
		ClusterTemplates: 1,
		ClusterArtifacts: 5,
	}, got)
}

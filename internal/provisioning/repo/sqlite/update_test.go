package sqlite_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lxc/incus-os/incus-osd/api/images"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	provisioningChannel "github.com/FuturFusion/operations-center/internal/provisioning/channel"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/sqlite"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/sqlite/entities"
	"github.com/FuturFusion/operations-center/internal/sql/cowsql/cowsqltest"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestUpdateDatabaseActions(t *testing.T) {
	t.Parallel()

	updateA := provisioning.Update{
		UUID:             uuid.MustParse(`e399698d-db42-53f6-97d7-1ad04dac34ba`),
		Version:          "202505110348",
		PublishedAt:      time.Date(2025, 5, 11, 4, 16, 36, 0, time.UTC),
		Severity:         images.UpdateSeverityNone,
		Origin:           "linuxcontainers.org",
		Channels:         []string{},
		UpstreamChannels: []string{"daily"},
		Status:           api.UpdateStatusReady,
		URL:              "/217816150",
		MemberID:         1,
		Files: provisioning.UpdateFiles{
			{
				Filename:  "debug.raw.gz",
				Size:      17884312,
				Component: images.UpdateFileComponentDebug,
			},
			{
				Filename:  "incus.raw.gz",
				Size:      219898968,
				Component: images.UpdateFileComponentIncus,
			},
		},
	}

	updateB := provisioning.Update{
		UUID:             uuid.MustParse(`d3a52570-df97-56bc-a849-0d634c945b8c`),
		Version:          "202505110031",
		PublishedAt:      time.Date(2025, 5, 11, 0, 56, 27, 0, time.UTC),
		Severity:         images.UpdateSeverityNone,
		Origin:           "alternative.org",
		Channels:         []string{},
		UpstreamChannels: []string{"stable", "daily"},
		Status:           api.UpdateStatusReady,
		URL:              "/217808146",
		MemberID:         1,
		Files: provisioning.UpdateFiles{
			{
				Filename:  "debug.raw.gz",
				Size:      17884331,
				Component: images.UpdateFileComponentDebug,
			},
			{
				Filename:  "incus.raw.gz",
				Size:      219903825,
				Component: images.UpdateFileComponentIncus,
			},
		},
	}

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

	cannelSvc := provisioningChannel.New(sqlite.NewChannel(tx), nil)

	update := sqlite.NewUpdate(tx)

	// Add update
	err = update.Upsert(ctx, updateA)
	require.NoError(t, err)
	err = update.Upsert(ctx, updateB)
	require.NoError(t, err)

	// Ensure we have two entries
	updates, err := update.GetAll(ctx)
	require.NoError(t, err)
	require.Len(t, updates, 2)

	// The member storing the files is only changed by the mover, an upsert carrying the old member keeps the new one.
	_, err = db.ExecContext(ctx, `INSERT INTO cluster_members (id, name, description, address, schema) VALUES (2, 'm2', '', '192.0.2.2:8443', 1)`)
	require.NoError(t, err)

	movedUpdateB, err := update.GetByUUID(ctx, updateB.UUID)
	require.NoError(t, err)
	require.Equal(t, int64(1), movedUpdateB.MemberID)

	units, err := update.GetUnitsByTarget(ctx, 2)
	require.NoError(t, err)
	require.Empty(t, units, "member 2 stores no update before the move")

	err = update.SetUnitTarget(ctx, domain.FileUnit{ID: int64(movedUpdateB.ID)}, 2)
	require.NoError(t, err)

	units, err = update.GetUnitsByTarget(ctx, 2)
	require.NoError(t, err)
	require.Equal(t, []domain.FileUnit{{ID: int64(movedUpdateB.ID), Store: memberfiles.StoreUpdates, Name: updateB.UUID.String()}}, units, "member 2 stores the moved ready update")

	err = update.Upsert(ctx, updateB)
	require.NoError(t, err)

	movedUpdateB, err = update.GetByUUID(ctx, updateB.UUID)
	require.NoError(t, err)
	require.Equal(t, int64(2), movedUpdateB.MemberID)

	updateIDs, err := update.GetAllUUIDs(ctx)
	require.NoError(t, err)
	require.Len(t, updateIDs, 2)
	require.ElementsMatch(t, []uuid.UUID{uuid.MustParse("e399698d-db42-53f6-97d7-1ad04dac34ba"), uuid.MustParse("d3a52570-df97-56bc-a849-0d634c945b8c")}, updateIDs)

	// Ensure we have one entry with filter
	updates, err = update.GetAllWithFilter(ctx, provisioning.UpdateFilter{
		Origin: new("linuxcontainers.org"),
	})
	require.NoError(t, err)
	require.Len(t, updates, 1)

	updateIDs, err = update.GetAllUUIDsWithFilter(ctx, provisioning.UpdateFilter{
		Origin: new("alternative.org"),
	})
	require.NoError(t, err)
	require.Len(t, updateIDs, 1)
	require.ElementsMatch(t, []uuid.UUID{uuid.MustParse("d3a52570-df97-56bc-a849-0d634c945b8c")}, updateIDs)

	// Should get back updateA and updateB unchanged.
	dbUpdateA, err := update.GetByUUID(ctx, updateA.UUID)
	require.NoError(t, err)
	updateA.ID = dbUpdateA.ID
	updateA.LastUpdated = dbUpdateA.LastUpdated
	require.Equal(t, updateA, *dbUpdateA)

	// Upsert existing entry
	updateA.Severity = images.UpdateSeverityCritical
	err = update.Upsert(ctx, updateA)
	require.NoError(t, err)

	// Should get back updatedA changed.
	dbUpdateA, err = update.GetByUUID(ctx, updateA.UUID)
	updateA.LastUpdated = dbUpdateA.LastUpdated
	require.NoError(t, err)
	require.Equal(t, updateA, *dbUpdateA)

	// Delete a update.
	err = update.DeleteByUUID(ctx, updateA.UUID)
	require.NoError(t, err)
	_, err = update.GetByUUID(ctx, updateA.UUID)
	require.ErrorIs(t, err, domain.ErrNotFound)

	// Should have one updates remaining.
	updates, err = update.GetAll(ctx)
	require.NoError(t, err)
	require.Len(t, updates, 1)

	// Can't delete a update that doesn't exist.
	err = update.DeleteByUUID(ctx, uuid.MustParse(`66307d51-c379-4fb3-be5d-5c4c24ba7b21`))
	require.ErrorIs(t, err, domain.ErrNotFound)

	channel, err := cannelSvc.Create(ctx, provisioning.Channel{
		Name: "test-channel",
	})
	require.NoError(t, err)

	err = update.AssignChannels(ctx, updateB.UUID, []string{channel.Name})
	require.NoError(t, err)

	dbUpdateB, err := update.GetByUUID(ctx, updateB.UUID)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"test-channel"}, dbUpdateB.Channels)

	updates, err = update.GetUpdatesByAssignedChannelName(ctx, "test-channel")
	require.NoError(t, err)
	require.Len(t, updates, 1)
	require.ElementsMatch(t, []string{"test-channel"}, updates[0].Channels)

	updates, err = update.GetAll(ctx)
	require.NoError(t, err)
	require.Len(t, updates, 1)
	require.ElementsMatch(t, []string{"test-channel"}, updates[0].Channels)

	updates, err = update.GetAllWithFilter(ctx, provisioning.UpdateFilter{
		Origin: new("alternative.org"),
	})
	require.NoError(t, err)
	require.Len(t, updates, 1)
	require.ElementsMatch(t, []string{"test-channel"}, updates[0].Channels)
}

func TestUpdateDatabaseActions_DeletePendingUnitsByTarget(t *testing.T) {
	t.Parallel()

	newUpdate := func(id string, status api.UpdateStatus, memberID int64) provisioning.Update {
		return provisioning.Update{
			UUID:             uuid.MustParse(id),
			Version:          "1",
			PublishedAt:      time.Date(2025, 5, 11, 4, 16, 36, 0, time.UTC),
			Severity:         images.UpdateSeverityNone,
			Origin:           "linuxcontainers.org",
			Channels:         []string{},
			UpstreamChannels: []string{"stable"},
			Status:           status,
			URL:              "/1",
			MemberID:         memberID,
		}
	}

	localPending := newUpdate(`00000000-0000-0000-0000-000000000001`, api.UpdateStatusPending, 1)
	remotePending := newUpdate(`00000000-0000-0000-0000-000000000002`, api.UpdateStatusPending, 2)
	remoteReady := newUpdate(`00000000-0000-0000-0000-000000000003`, api.UpdateStatusReady, 2)

	tests := []struct {
		name     string
		memberID int64

		wantDropped   []string
		wantRemaining []uuid.UUID
	}{
		{
			name:     "the pending updates of the member are deleted",
			memberID: 2,

			wantDropped:   []string{remotePending.UUID.String()},
			wantRemaining: []uuid.UUID{localPending.UUID, remoteReady.UUID},
		},
		{
			name:     "a member without pending updates keeps all updates",
			memberID: 3,

			wantDropped:   nil,
			wantRemaining: []uuid.UUID{localPending.UUID, remotePending.UUID, remoteReady.UUID},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			db, err := cowsqltest.Open(t)
			require.NoError(t, err)

			t.Cleanup(func() {
				err = db.Close()
				require.NoError(t, err)
			})

			tx := transaction.Enable(db)
			stmts, err := entities.PrepareStmts(tx.(transaction.Preparer), false)
			require.NoError(t, err)

			ctx := entities.WithPreparedStmts(t.Context(), stmts)

			_, err = db.ExecContext(ctx, `INSERT INTO cluster_members (id, name, description, address, schema) VALUES (2, 'm2', '', '192.0.2.2:8443', 1), (3, 'm3', '', '192.0.2.3:8443', 1)`)
			require.NoError(t, err)

			update := sqlite.NewUpdate(tx)
			for _, u := range []provisioning.Update{localPending, remotePending, remoteReady} {
				err = update.Upsert(ctx, u)
				require.NoError(t, err)
			}

			// Run test
			dropped, err := update.DeletePendingUnitsByTarget(ctx, tc.memberID)

			// Assert
			require.NoError(t, err, "the error of the deletion")

			var droppedNames []string
			for _, unit := range dropped {
				require.Equal(t, memberfiles.StoreUpdates, unit.Store, "the store of the dropped unit")
				droppedNames = append(droppedNames, unit.Name)
			}

			require.Equal(t, tc.wantDropped, droppedNames, "the files of the deleted updates")

			remaining, err := update.GetAllUUIDs(ctx)
			require.NoError(t, err)
			require.ElementsMatch(t, tc.wantRemaining, remaining, "the updates kept in the repository")
		})
	}
}

func TestUpdateDatabaseActions_memberRemoval(t *testing.T) {
	t.Parallel()

	// Setup
	db, err := cowsqltest.Open(t)
	require.NoError(t, err)

	t.Cleanup(func() {
		err = db.Close()
		require.NoError(t, err)
	})

	tx := transaction.Enable(db)
	stmts, err := entities.PrepareStmts(tx.(transaction.Preparer), false)
	require.NoError(t, err)

	ctx := entities.WithPreparedStmts(t.Context(), stmts)

	_, err = db.ExecContext(ctx, `INSERT INTO cluster_members (id, name, description, address, schema) VALUES (2, 'm2', '', '192.0.2.2:8443', 1)`)
	require.NoError(t, err)

	update := sqlite.NewUpdate(tx)
	err = update.Upsert(ctx, provisioning.Update{
		UUID:             uuid.MustParse(`00000000-0000-0000-0000-000000000001`),
		Version:          "1",
		PublishedAt:      time.Date(2025, 5, 11, 4, 16, 36, 0, time.UTC),
		Severity:         images.UpdateSeverityNone,
		Origin:           "linuxcontainers.org",
		Channels:         []string{},
		UpstreamChannels: []string{"stable"},
		Status:           api.UpdateStatusPending,
		URL:              "/1",
		MemberID:         2,
	})
	require.NoError(t, err)

	// Run test
	_, err = db.ExecContext(ctx, `DELETE FROM cluster_members WHERE id = 2`)
	require.NoError(t, err)

	// Assert
	remaining, err := update.GetAllUUIDs(ctx)
	require.NoError(t, err)
	require.Empty(t, remaining, "the removal of a member deletes its updates, so the next refresh downloads its pending updates again")
}

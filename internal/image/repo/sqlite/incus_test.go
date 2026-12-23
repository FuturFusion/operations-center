package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/image"
	"github.com/FuturFusion/operations-center/internal/image/repo/sqlite"
	"github.com/FuturFusion/operations-center/internal/image/repo/sqlite/entities"
	"github.com/FuturFusion/operations-center/internal/sql/cowsql/cowsqltest"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
)

func TestIncusImageDatabaseActions(t *testing.T) {
	t.Parallel()

	incusImageA := image.IncusImage{
		Name:            "almalinux:10:amd64:default",
		OperatingSystem: "almalinux",
		Release:         "10",
		Architecture:    "amd64",
		Variant:         "default",
		Description:     "almalinux 10 (default) (amd64)",
		MemberID:        1,
	}

	incusImageB := image.IncusImage{
		Name:            "almalinux:10:amd64:cloud",
		OperatingSystem: "almalinux",
		Release:         "10",
		Architecture:    "amd64",
		Variant:         "cloud",
		Description:     "almalinux 10 (cloud) (amd64)",
		MemberID:        1,
	}

	incusImageC := image.IncusImage{
		Name:            "rocky:10:amd64:cloud",
		OperatingSystem: "rocky",
		Release:         "10",
		Architecture:    "amd64",
		Variant:         "cloud",
		Description:     "rocky 10 (cloud) (amd64)",
		MemberID:        1,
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

	// update := sqlite.NewUpdate(tx)
	incusImage := sqlite.NewIncusImage(tx)

	// Add incusImage
	_, err = incusImage.Create(ctx, incusImageA)
	require.NoError(t, err)
	_, err = incusImage.Create(ctx, incusImageB)
	require.NoError(t, err)

	// Ensure we have two entries
	incusImages, err := incusImage.GetAll(ctx)
	require.NoError(t, err)
	require.Len(t, incusImages, 2)

	incusImages, err = incusImage.GetAllWithFilter(ctx, image.IncusImageFilter{
		Name: new("almalinux:10:amd64:default"),
	})
	require.NoError(t, err)
	require.Len(t, incusImages, 1)

	incusImageIDs, err := incusImage.GetAllNames(ctx)
	require.NoError(t, err)
	require.Len(t, incusImageIDs, 2)
	require.ElementsMatch(t, []string{"almalinux:10:amd64:default", "almalinux:10:amd64:cloud"}, incusImageIDs)

	dbIncusImageAExists, err := incusImage.ExistsByName(ctx, incusImageA.Name)
	require.NoError(t, err)
	require.True(t, dbIncusImageAExists)

	// Should get back incusImageA unchanged.
	dbIncusImageA, err := incusImage.GetByName(ctx, incusImageA.Name)
	require.NoError(t, err)
	incusImageA.ID = dbIncusImageA.ID
	incusImageA.LastUpdated = dbIncusImageA.LastUpdated
	require.Equal(t, incusImageA, *dbIncusImageA)

	dbIncusImageB, err := incusImage.GetByName(ctx, incusImageB.Name)
	require.NoError(t, err)
	incusImageB.ID = dbIncusImageB.ID
	incusImageB.LastUpdated = dbIncusImageB.LastUpdated
	require.Equal(t, incusImageB, *dbIncusImageB)

	// Test updating a incusImage.
	incusImageB.Description = "description (updated)"
	err = incusImage.Update(ctx, incusImageB)
	require.NoError(t, err)
	dbIncusImageB, err = incusImage.GetByName(ctx, incusImageB.Name)
	require.NoError(t, err)
	incusImageB.ID = dbIncusImageB.ID
	incusImageB.LastUpdated = dbIncusImageB.LastUpdated
	require.Equal(t, incusImageB, *dbIncusImageB)

	// Delete a incusImage.
	err = incusImage.DeleteByName(ctx, incusImageA.Name)
	require.NoError(t, err)
	_, err = incusImage.GetByName(ctx, incusImageA.Name)
	require.ErrorIs(t, err, domain.ErrNotFound)

	// Should have one incusImages remaining.
	incusImages, err = incusImage.GetAll(ctx)
	require.NoError(t, err)
	require.Len(t, incusImages, 1)

	err = incusImage.Upsert(ctx, incusImageC)
	require.NoError(t, err)

	// The member storing the files is only changed by the mover, an upsert carrying the old member keeps the new one.
	_, err = db.ExecContext(ctx, `INSERT INTO cluster_members (id, name, description, address, schema) VALUES (2, 'm2', '', '192.0.2.2:8443', 1)`)
	require.NoError(t, err)

	dbIncusImageC, err := incusImage.GetByName(ctx, incusImageC.Name)
	require.NoError(t, err)
	require.Equal(t, int64(1), dbIncusImageC.MemberID)

	units, err := incusImage.GetUnitsByTarget(ctx, 2)
	require.NoError(t, err)
	require.Empty(t, units, "member 2 stores no image before the move")

	err = incusImage.SetUnitTarget(ctx, domain.FileUnit{ID: dbIncusImageC.ID}, 2)
	require.NoError(t, err)

	units, err = incusImage.GetUnitsByTarget(ctx, 2)
	require.NoError(t, err)
	require.Equal(t, []domain.FileUnit{{ID: dbIncusImageC.ID, Store: memberfiles.StoreImages, Name: filepath.ToSlash(incusImageC.FilePath())}}, units, "member 2 stores the moved image")

	incusImageC.Description = "description (updated)"
	err = incusImage.Upsert(ctx, incusImageC)
	require.NoError(t, err)

	dbIncusImageC, err = incusImage.GetByName(ctx, incusImageC.Name)
	require.NoError(t, err)
	require.Equal(t, int64(2), dbIncusImageC.MemberID)
	require.Equal(t, "description (updated)", dbIncusImageC.Description)

	// Can't delete a incusImage that doesn't exist.
	err = incusImage.DeleteByName(ctx, "three")
	require.ErrorIs(t, err, domain.ErrNotFound)

	// Can't update a incusImage that doesn't exist.
	err = incusImage.Update(ctx, incusImageA)
	require.ErrorIs(t, err, domain.ErrNotFound)

	// Can't add a duplicate incusImage.
	_, err = incusImage.Create(ctx, incusImageB)
	require.ErrorIs(t, err, domain.ErrConstraintViolation)
}

package localartifact_test

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dsnet/golib/memfile"
	"github.com/google/uuid"
	"github.com/maniartech/signals"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/lifecycle"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/localartifact"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/localartifact/entities"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/sqlite"
	clusterEntities "github.com/FuturFusion/operations-center/internal/provisioning/repo/sqlite/entities"
	"github.com/FuturFusion/operations-center/internal/sql/cowsql/cowsqltest"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/iox"
	"github.com/FuturFusion/operations-center/internal/util/testing/fsroot"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestLocalArtifact_renameAndDelete(t *testing.T) {
	tx, cluster, sourcePath := setupArtifactTest(t)

	oldClusterUpdateSignal := lifecycle.ClusterUpdateSignal
	lifecycle.ClusterUpdateSignal = signals.NewSync[lifecycle.ClusterUpdateMessage]()
	t.Cleanup(func() {
		lifecycle.ClusterUpdateSignal = oldClusterUpdateSignal
	})

	storageDir := t.TempDir()
	artifactRepo := localartifact.New(tx, fsroot.Open(t, storageDir), standalone)

	_, err := artifactRepo.CreateClusterArtifactFromPath(t.Context(), provisioning.ClusterArtifact{Cluster: "clusterOne", Name: "one"}, sourcePath, nil)
	require.NoError(t, err)

	dbCluster, err := cluster.GetByName(t.Context(), "clusterOne")
	require.NoError(t, err)

	clusterDir := filepath.Join(storageDir, dbCluster.UUID.String())
	require.FileExists(t, filepath.Join(clusterDir, "one", "one.txt"))

	// A rename does not touch the files.
	err = cluster.Rename(t.Context(), "clusterOne", "clusterTwo")
	require.NoError(t, err)

	artifact, err := artifactRepo.GetClusterArtifactByName(t.Context(), "clusterTwo", "one")
	require.NoError(t, err)

	r, err := artifact.Files[0].Open()
	require.NoError(t, err)
	require.NoError(t, r.Close())

	err = cluster.DeleteByName(t.Context(), "clusterTwo")
	require.NoError(t, err)

	lifecycle.ClusterUpdateSignal.Emit(t.Context(), lifecycle.ClusterUpdateMessage{
		Operation: lifecycle.ClusterUpdateOperationDelete,
		Name:      "clusterTwo",
		UUID:      dbCluster.UUID,
	})

	require.NoDirExists(t, clusterDir)
}

func TestLocalArtifact_createExisting(t *testing.T) {
	tx, cluster, sourcePath := setupArtifactTest(t)

	storageDir := t.TempDir()
	artifactRepo := localartifact.New(tx, fsroot.Open(t, storageDir), standalone)

	_, err := artifactRepo.CreateClusterArtifactFromPath(t.Context(), provisioning.ClusterArtifact{Cluster: "clusterOne", Name: "one"}, sourcePath, nil)
	require.NoError(t, err)

	dbCluster, err := cluster.GetByName(t.Context(), "clusterOne")
	require.NoError(t, err)

	filename := filepath.Join(storageDir, dbCluster.UUID.String(), "one", "one.txt")
	want, err := os.ReadFile(filename)
	require.NoError(t, err)

	otherPath := t.TempDir()
	err = os.WriteFile(filepath.Join(otherPath, "one.txt"), []byte("other"), 0o600)
	require.NoError(t, err)

	// An artifact of the same name is refused without touching the files of the existing one.
	_, err = artifactRepo.CreateClusterArtifactFromPath(t.Context(), provisioning.ClusterArtifact{Cluster: "clusterOne", Name: "one"}, otherPath, nil)
	require.Error(t, err)

	got, err := os.ReadFile(filename)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestLocalArtifact_unitTarget(t *testing.T) {
	// Setup
	tx, cluster, sourcePath := setupArtifactTest(t)
	artifactRepo := localartifact.New(tx, fsroot.Open(t, t.TempDir()), standalone)

	id, err := artifactRepo.CreateClusterArtifactFromPath(t.Context(), provisioning.ClusterArtifact{Cluster: "clusterOne", Name: "one"}, sourcePath, nil)
	require.NoError(t, err)

	otherID, err := artifactRepo.CreateClusterArtifactFromPath(t.Context(), provisioning.ClusterArtifact{Cluster: "clusterOne", Name: "two"}, sourcePath, nil)
	require.NoError(t, err)

	dbCluster, err := cluster.GetByName(t.Context(), "clusterOne")
	require.NoError(t, err)

	_, err = tx.ExecContext(t.Context(), `INSERT INTO cluster_members (id, name, description, address, schema) VALUES (2, 'm2', '', '192.0.2.2:8443', 1)`)
	require.NoError(t, err)

	unit := domain.FileUnit{ID: id, Store: memberfiles.StoreArtifacts, Name: dbCluster.UUID.String() + "/one"}
	other := domain.FileUnit{ID: otherID, Store: memberfiles.StoreArtifacts, Name: dbCluster.UUID.String() + "/two"}

	// Run test
	before, err := artifactRepo.GetUnitsByTarget(t.Context(), 2)
	require.NoError(t, err)

	err = artifactRepo.SetUnitTarget(t.Context(), unit, 2)
	require.NoError(t, err)

	after, err := artifactRepo.GetUnitsByTarget(t.Context(), 2)
	require.NoError(t, err)

	remaining, err := artifactRepo.GetUnitsByTarget(t.Context(), 1)
	require.NoError(t, err)

	// Assert
	require.Empty(t, before, "member 2 stores no artifact before the move")
	require.Equal(t, []domain.FileUnit{other}, remaining, "member 1 keeps the other artifact")
	require.Equal(t, []domain.FileUnit{unit}, after, "member 2 stores the moved artifact")
}

func TestLocalArtifact_invalidName(t *testing.T) {
	tx, _, sourcePath := setupArtifactTest(t)

	parentDir := t.TempDir()
	storageDir := filepath.Join(parentDir, "artifacts")
	err := os.Mkdir(storageDir, 0o700)
	require.NoError(t, err)

	artifactRepo := localartifact.New(tx, fsroot.Open(t, storageDir), standalone)

	// A name, which is not a single file name, could leave the storage directory.
	for _, name := range []string{"..", "../escape", "sub/dir"} {
		_, err = artifactRepo.CreateClusterArtifactFromPath(t.Context(), provisioning.ClusterArtifact{Cluster: "clusterOne", Name: name}, sourcePath, nil)
		require.Error(t, err, name)
	}

	entries, err := os.ReadDir(parentDir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "nothing outside of the storage directory must be touched")
}

func TestLocalArtifact_MigrateNameLayout(t *testing.T) {
	tx, cluster, sourcePath := setupArtifactTest(t)

	storageDir := t.TempDir()
	artifactRepo := localartifact.New(tx, fsroot.Open(t, storageDir), standalone)

	_, err := artifactRepo.CreateClusterArtifactFromPath(t.Context(), provisioning.ClusterArtifact{Cluster: "clusterOne", Name: "one"}, sourcePath, nil)
	require.NoError(t, err)

	dbCluster, err := cluster.GetByName(t.Context(), "clusterOne")
	require.NoError(t, err)

	// Move the files to the directory named by the cluster.
	err = os.Rename(filepath.Join(storageDir, dbCluster.UUID.String()), filepath.Join(storageDir, "clusterOne"))
	require.NoError(t, err)

	err = artifactRepo.MigrateNameLayout(t.Context())
	require.NoError(t, err)

	require.FileExists(t, filepath.Join(storageDir, dbCluster.UUID.String(), "one", "one.txt"))
	require.NoDirExists(t, filepath.Join(storageDir, "clusterOne"))
}

func TestLocalArtifact_Prune(t *testing.T) {
	tx, cluster, sourcePath := setupArtifactTest(t)

	storageDir := t.TempDir()
	artifactRepo := localartifact.New(tx, fsroot.Open(t, storageDir), standalone)

	_, err := artifactRepo.CreateClusterArtifactFromPath(t.Context(), provisioning.ClusterArtifact{Cluster: "clusterOne", Name: "one"}, sourcePath, nil)
	require.NoError(t, err)

	dbCluster, err := cluster.GetByName(t.Context(), "clusterOne")
	require.NoError(t, err)

	// Files of an artifact of a deleted cluster.
	unknownFile := filepath.Join(storageDir, uuid.NewString(), "one", "one.txt")
	err = os.MkdirAll(filepath.Dir(unknownFile), 0o700)
	require.NoError(t, err)
	err = os.WriteFile(unknownFile, []byte(`one`), 0o600)
	require.NoError(t, err)

	old := time.Now().Add(-time.Hour)
	for _, name := range []string{unknownFile, filepath.Dir(unknownFile), filepath.Dir(filepath.Dir(unknownFile))} {
		err = os.Chtimes(name, old, old)
		require.NoError(t, err)
	}

	err = artifactRepo.Prune(t.Context())
	require.NoError(t, err)

	require.FileExists(t, filepath.Join(storageDir, dbCluster.UUID.String(), "one", "one.txt"))
	require.NoDirExists(t, filepath.Dir(filepath.Dir(unknownFile)))
}

// standalone resolves no other cluster members.
var standalone = memberfiles.NewTargets(func() memberfiles.Cluster { return nil })

// setupArtifactTest returns a database with the cluster "clusterOne" and a
// source directory with the files "one.txt" and "two.txt".
func setupArtifactTest(t *testing.T) (transaction.DBTX, provisioning.ClusterRepo, string) {
	t.Helper()

	tmpDir := t.TempDir()

	sourcePath := filepath.Join(tmpDir, "source")
	err := os.Mkdir(sourcePath, 0o700)
	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(sourcePath, "one.txt"), []byte(`one`), 0o600)
	require.NoError(t, err)
	err = os.WriteFile(filepath.Join(sourcePath, "two.txt"), []byte(`two with more content`), 0o600)
	require.NoError(t, err)

	db, err := cowsqltest.Open(t)
	require.NoError(t, err)

	t.Cleanup(func() {
		err = db.Close()
		require.NoError(t, err)
	})

	tx := transaction.Enable(db)
	clusterEntities.PreparedStmts, err = clusterEntities.PrepareStmts(tx.(transaction.Preparer), false)
	require.NoError(t, err)
	entities.PreparedStmts, err = entities.PrepareStmts(tx.(transaction.Preparer), false)
	require.NoError(t, err)

	cluster := sqlite.NewCluster(tx)

	_, err = cluster.Create(t.Context(), provisioning.Cluster{
		Name:    "clusterOne",
		Channel: "stable",
	})
	require.NoError(t, err)

	return tx, cluster, sourcePath
}

func TestLocalArtifactDatabaseActions(t *testing.T) {
	t.Parallel()

	clusterA := provisioning.Cluster{
		Name:    "clusterOne",
		Channel: "stable",
	}

	artifactOne := provisioning.ClusterArtifact{
		Cluster:     "clusterOne",
		Name:        "one",
		Description: "Some description",
		Properties: api.ConfigMap{
			"key": "value",
		},
	}

	artifactTwo := provisioning.ClusterArtifact{
		Cluster:     "clusterOne",
		Name:        "two",
		Description: "Some description about a file",
		Properties: api.ConfigMap{
			"key": "value",
		},
	}

	ctx := context.Background()

	// Create a new temporary directory.
	tmpDir := t.TempDir()

	// Seed source directory for artifact creation from path
	sourcePath := filepath.Join(tmpDir, "source")
	err := os.Mkdir(sourcePath, 0o700)
	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(sourcePath, "one.txt"), []byte(`one`), 0o600)
	require.NoError(t, err)
	err = os.WriteFile(filepath.Join(sourcePath, "two.txt"), []byte(`two with more content`), 0o600)
	require.NoError(t, err)
	err = os.WriteFile(filepath.Join(sourcePath, ".terraform.lock.hcl"), []byte(`ignored`), 0o600)
	require.NoError(t, err)
	// Create directory, should be skipped
	err = os.Mkdir(filepath.Join(sourcePath, "dir"), 0o700)
	require.NoError(t, err)

	// Setup DB
	db, err := cowsqltest.Open(t)
	require.NoError(t, err)

	t.Cleanup(func() {
		err = db.Close()
		require.NoError(t, err)
	})

	tx := transaction.Enable(db)
	clusterStmts, err := clusterEntities.PrepareStmts(tx.(transaction.Preparer), false)
	require.NoError(t, err)

	artifactStmts, err := entities.PrepareStmts(tx.(transaction.Preparer), false)
	require.NoError(t, err)

	ctx = clusterEntities.WithPreparedStmts(ctx, clusterStmts)
	ctx = entities.WithPreparedStmts(ctx, artifactStmts)

	cluster := sqlite.NewCluster(tx)

	// Add cluster
	_, err = cluster.Create(ctx, clusterA)
	require.NoError(t, err)

	// Add cluster artifact from path
	artifactsDir := filepath.Join(tmpDir, "artifacts")
	err = os.Mkdir(artifactsDir, 0o700)
	require.NoError(t, err)

	artifactRepo := localartifact.New(tx, fsroot.Open(t, artifactsDir), standalone)

	// Create artifact from directory
	_, err = artifactRepo.CreateClusterArtifactFromPath(ctx, artifactOne, sourcePath, []string{".terraform.lock.hcl"})
	require.NoError(t, err)

	// Create artifact from file
	_, err = artifactRepo.CreateClusterArtifactFromPath(ctx, artifactTwo, filepath.Join(sourcePath, "one.txt"), []string{})
	require.NoError(t, err)

	artifacts, err := artifactRepo.GetClusterArtifactAll(ctx, "clusterOne")
	require.NoError(t, err)
	require.Len(t, artifacts, 2)

	assertArtifactOne(t, &artifacts[0])

	names, err := artifactRepo.GetClusterArtifactAllNames(ctx, "clusterOne")
	require.NoError(t, err)
	require.Len(t, names, 2)

	artifact, err := artifactRepo.GetClusterArtifactByName(ctx, "clusterOne", "one")
	require.NoError(t, err)

	assertArtifactOne(t, artifact)

	zipArchiveType, ok := provisioning.ClusterArtifactArchiveTypes[provisioning.ClusterArtifactArchiveTypeExtZip]
	require.True(t, ok)

	rc, size, err := artifactRepo.GetClusterArtifactArchiveByName(ctx, "clusterOne", "one", zipArchiveType)
	require.NoError(t, err)
	require.Positive(t, size, 0) // we don't know the exact size of the zip archive, but it is required to be none 0.

	buf := bytes.Buffer{}
	n, err := iox.SafeCopy(&buf, rc)
	require.NoError(t, err)
	require.Equal(t, int64(size), n)

	zipFile := memfile.New(buf.Bytes())

	zr, err := zip.NewReader(zipFile, int64(size))
	require.NoError(t, err)

	expectedFilesFound := map[string]bool{
		"one.txt": false,
		"two.txt": false,
	}

	for _, f := range zr.File {
		found, ok := expectedFilesFound[f.Name]
		require.True(t, ok, "unexpected file %q found in zip archive", f.Name)
		require.False(t, found, "file %q has already been seen", f.Name)

		expectedFilesFound[f.Name] = true
	}

	for filename, found := range expectedFilesFound {
		require.True(t, found, "file %q not found in zip archive", filename)
	}
}

func assertArtifactOne(t *testing.T, artifact *provisioning.ClusterArtifact) {
	t.Helper()

	require.Equal(t, "clusterOne", artifact.Cluster)
	require.Equal(t, "one", artifact.Name)
	require.Equal(t, "Some description", artifact.Description)
	require.Equal(t, api.ConfigMap{
		"key": "value",
	}, artifact.Properties)

	require.Len(t, artifact.Files, 2)
	require.Equal(t, "one.txt", artifact.Files[0].Name)
	require.Equal(t, "text/plain; charset=utf-8", artifact.Files[0].MimeType)
	require.Equal(t, int64(3), artifact.Files[0].Size)

	require.Equal(t, "two.txt", artifact.Files[1].Name)
	require.Equal(t, "text/plain; charset=utf-8", artifact.Files[1].MimeType)
	require.Equal(t, int64(21), artifact.Files[1].Size)

	r, err := artifact.Files[0].Open()
	require.NoError(t, err)

	data, err := io.ReadAll(r)
	require.NoError(t, err)

	require.Equal(t, []byte(`one`), data)
}

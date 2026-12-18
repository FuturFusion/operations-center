package localfs

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/system"
	repoMock "github.com/FuturFusion/operations-center/internal/system/repo/mock"
	"github.com/FuturFusion/operations-center/internal/util/testing/certs"
	"github.com/FuturFusion/operations-center/internal/util/testing/fsroot"
)

// usageWithAvailable reports a file system of 1 GiB with the given space available.
func usageWithAvailable(available uint64) usageFunc {
	return func() (domain.UsageInformation, error) {
		return domain.UsageInformation{
			TotalSpaceBytes:     1 << 30,
			AvailableSpaceBytes: available,
		}, nil
	}
}

func writeStateFiles(t *testing.T, dir string, content string) {
	t.Helper()

	for _, name := range []string{"config.yml", "server.crt", "server.key", "client.crt", "client.key", "local.db"} {
		err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600)
		require.NoError(t, err)
	}

	for _, name := range []string{"artifacts/a/file", "images/i/file", "updates/u/file"} {
		err := os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o700)
		require.NoError(t, err)

		err = os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600)
		require.NoError(t, err)
	}
}

func TestBackup_WriteAndExtract(t *testing.T) {
	t.Parallel()

	varDir := t.TempDir()
	writeStateFiles(t, varDir, "state")

	snapshotDir := t.TempDir()
	writeStateFiles(t, snapshotDir, "snapshot")

	buf := &bytes.Buffer{}
	err := writeBackup(t.Context(), buf, fsroot.Open(t, varDir), fsroot.Open(t, snapshotDir), system.BackupOptions{}, remoteFiles{})
	require.NoError(t, err)

	extractDir := t.TempDir()
	err = extractBackup(t.Context(), buf, fsroot.Open(t, extractDir), usageWithAvailable(1<<30))
	require.NoError(t, err)

	requireFileContent(t, filepath.Join(extractDir, "artifacts", "a", "file"), "state")
	requireFileContent(t, filepath.Join(extractDir, "server.crt"), "snapshot")
	require.NoDirExists(t, filepath.Join(extractDir, "images"))
	require.NoDirExists(t, filepath.Join(extractDir, "updates"))
	require.NoFileExists(t, filepath.Join(extractDir, backupManifestFilename))

	content, err := os.ReadFile(filepath.Join(extractDir, "local.db"))
	require.NoError(t, err)
	require.Equal(t, "snapshot", string(content))

	info, err := os.Stat(filepath.Join(extractDir, "server.key"))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestBackup_RequiredEntryChanged(t *testing.T) {
	t.Parallel()

	// A required entry is missing.
	varDir := t.TempDir()
	writeStateFiles(t, varDir, "state")
	require.NoError(t, os.Remove(filepath.Join(varDir, "server.crt")))

	err := writeBackup(t.Context(), io.Discard, fsroot.Open(t, varDir), fsroot.Open(t, varDir), system.BackupOptions{}, remoteFiles{})
	require.ErrorIs(t, err, fs.ErrNotExist)

	// The certificate has been renewed between reading it and reading its key.
	certPEM, keyPEM := certs.GenerateForDomain(t, "localhost", time.Now(), time.Now().Add(time.Hour))
	_, renewedKeyPEM := certs.GenerateForDomain(t, "localhost", time.Now(), time.Now().Add(time.Hour))
	requireWriteFile(t, filepath.Join(varDir, "server.crt"), certPEM)
	requireWriteFile(t, filepath.Join(varDir, "server.key"), renewedKeyPEM)
	requireWriteFile(t, filepath.Join(varDir, "client.crt"), certPEM)
	requireWriteFile(t, filepath.Join(varDir, "client.key"), keyPEM)

	_, err = NewBackup(fsroot.Open(t, varDir)).Create(t.Context(), system.BackupOptions{}, nil, nil)
	require.ErrorIs(t, err, domain.ErrUnavailable)

	entries, err := os.ReadDir(filepath.Join(varDir, backupDirName))
	require.NoError(t, err)
	require.Empty(t, entries, "the snapshot is removed")
}

func TestBackup_WriteOptionalEntries(t *testing.T) {
	t.Parallel()

	varDir := t.TempDir()
	writeStateFiles(t, varDir, "state")

	buf := &bytes.Buffer{}
	err := writeBackup(t.Context(), buf, fsroot.Open(t, varDir), fsroot.Open(t, varDir), system.BackupOptions{Images: true}, remoteFiles{})
	require.NoError(t, err)

	extractDir := t.TempDir()
	err = extractBackup(t.Context(), buf, fsroot.Open(t, extractDir), usageWithAvailable(1<<30))
	require.NoError(t, err)

	require.FileExists(t, filepath.Join(extractDir, "images", "i", "file"))
	require.NoDirExists(t, filepath.Join(extractDir, "updates"))
}

func TestBackup_SnapshotClusterCertificate(t *testing.T) {
	t.Parallel()

	varDir := t.TempDir()
	certPEM, keyPEM := certs.GenerateForDomain(t, "localhost", time.Now(), time.Now().Add(time.Hour))
	clusterCertPEM, clusterKeyPEM := certs.GenerateForDomain(t, "cluster", time.Now(), time.Now().Add(time.Hour))
	for name, content := range map[string]string{"server.crt": certPEM, "server.key": keyPEM, "client.crt": certPEM, "client.key": keyPEM, "cluster.crt": clusterCertPEM} {
		requireWriteFile(t, filepath.Join(varDir, name), content)
	}

	err := snapshotKeyPairs(fsroot.Open(t, varDir), fsroot.Open(t, t.TempDir()))
	require.Error(t, err, "Expect an error for a cluster certificate without key")

	requireWriteFile(t, filepath.Join(varDir, "cluster.key"), clusterKeyPEM)

	snapshotDir := t.TempDir()
	err = snapshotKeyPairs(fsroot.Open(t, varDir), fsroot.Open(t, snapshotDir))
	require.NoError(t, err)

	// The restored server presents the certificate, which the managed servers pinned.
	for name, want := range map[string]string{"server.crt": clusterCertPEM, "server.key": clusterKeyPEM, "client.crt": certPEM, "client.key": keyPEM} {
		requireFileContent(t, filepath.Join(snapshotDir, name), want)
	}

	require.NoFileExists(t, filepath.Join(snapshotDir, "cluster.crt"))
}

func TestBackup_WriteMemberFiles(t *testing.T) {
	t.Parallel()

	varDir := t.TempDir()
	writeStateFiles(t, varDir, "state")

	// A long name does not fit the format of a received header.
	long := strings.Repeat("l", 120)

	// "moved" has been moved to this member meanwhile.
	require.NoError(t, os.MkdirAll(filepath.Join(varDir, "artifacts", "moved"), 0o700))
	requireWriteFile(t, filepath.Join(varDir, "artifacts", "moved", "file"), "local moved")

	// Another member stores "a", the copy left on this member is replaced, "b/c" and a long name. "gone" has been removed meanwhile.
	memberFiles := &repoMock.MemberFilesRepoMock{
		OpenFunc: func(ctx context.Context, files system.MemberFiles) (io.ReadCloser, error) {
			if files.Name == "gone" || files.Name == "moved" {
				return nil, domain.NewErrorf(domain.ErrNotFound, "", "File not found")
			}

			buf := &bytes.Buffer{}
			tw := tar.NewWriter(buf)
			content := "remote " + files.Name

			err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "file", Mode: 0o600, Size: int64(len(content))})
			require.NoError(t, err)

			_, err = tw.Write([]byte(content))
			require.NoError(t, err)
			require.NoError(t, tw.Close())

			return io.NopCloser(buf), nil
		},
	}

	remote := remoteFiles{
		sets: []system.MemberFiles{
			{Store: "artifacts", Name: "a", MemberName: "m2"},
			{Store: "artifacts", Name: "b/c", MemberName: "m2"},
			{Store: "artifacts", Name: "gone", MemberName: "m2"},
			{Store: "artifacts", Name: "moved", MemberName: "m2"},
			{Store: "artifacts", Name: long, MemberName: "m2"},
		},
		repo: memberFiles,
	}

	buf := &bytes.Buffer{}
	err := writeBackup(t.Context(), buf, fsroot.Open(t, varDir), fsroot.Open(t, varDir), system.BackupOptions{}, remote)
	require.NoError(t, err)

	// A duplicate entry would fail the extraction.
	extractDir := t.TempDir()
	err = extractBackup(t.Context(), buf, fsroot.Open(t, extractDir), usageWithAvailable(1<<30))
	require.NoError(t, err)

	require.NoDirExists(t, filepath.Join(extractDir, "artifacts", "gone"))

	for name, want := range map[string]string{"a": "remote a", "b/c": "remote b/c", long: "remote " + long, "moved": "local moved"} {
		content, err := os.ReadFile(filepath.Join(extractDir, "artifacts", filepath.FromSlash(name), "file"))
		require.NoError(t, err)
		require.Equal(t, want, string(content))
	}
}

// archiveWith returns a backup archive with manifest, if not nil, and the files names.
func archiveWith(t *testing.T, manifest *backupManifest, names ...string) []byte {
	t.Helper()

	buf := &bytes.Buffer{}
	gzw := gzip.NewWriter(buf)
	tw := tar.NewWriter(gzw)

	if manifest != nil {
		err := writeManifest(tw, *manifest)
		require.NoError(t, err)
	}

	for _, name := range names {
		err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: 1, Typeflag: tar.TypeReg})
		require.NoError(t, err)

		_, err = tw.Write([]byte("x"))
		require.NoError(t, err)
	}

	require.NoError(t, tw.Close())
	require.NoError(t, gzw.Close())

	return buf.Bytes()
}

// validArchive returns a backup of a var dir with state files.
func validArchive(t *testing.T) []byte {
	t.Helper()

	varDir := t.TempDir()
	writeStateFiles(t, varDir, "state")

	buf := &bytes.Buffer{}
	err := writeBackup(t.Context(), buf, fsroot.Open(t, varDir), fsroot.Open(t, varDir), system.BackupOptions{}, remoteFiles{})
	require.NoError(t, err)

	return buf.Bytes()
}

func TestBackup_ExtractRejects(t *testing.T) {
	t.Parallel()

	supported := &backupManifest{FormatVersion: backupFormatVersion}

	tests := []struct {
		name      string
		archive   func(t *testing.T) []byte
		available uint64

		assertErr require.ErrorAssertionFunc
		// An unsupported manifest is rejected, before anything is extracted.
		wantNothingExtracted bool
	}{
		{
			name:      "path escaping the var dir",
			archive:   func(t *testing.T) []byte { t.Helper(); return archiveWith(t, supported, "../escape") },
			assertErr: require.Error,
		},
		{
			name:      "path escaping through a known entry",
			archive:   func(t *testing.T) []byte { t.Helper(); return archiveWith(t, supported, "artifacts/../../escape") },
			assertErr: require.Error,
		},
		{
			name:      "unknown entry",
			archive:   func(t *testing.T) []byte { t.Helper(); return archiveWith(t, supported, "unknown.txt") },
			assertErr: require.Error,
		},
		{
			name:      "entry never archived",
			archive:   func(t *testing.T) []byte { t.Helper(); return archiveWith(t, supported, "database/global/db.bin") },
			assertErr: require.Error,
		},
		{
			name:      "file in place of a directory",
			archive:   func(t *testing.T) []byte { t.Helper(); return archiveWith(t, supported, "artifacts") },
			assertErr: errorIsInvalidArgument,
		},
		{
			name:      "directory in place of a file",
			archive:   func(t *testing.T) []byte { t.Helper(); return archiveWith(t, supported, "server.crt/file") },
			assertErr: errorIsInvalidArgument,
		},
		{
			name: "duplicate entry",
			archive: func(t *testing.T) []byte {
				t.Helper()
				return archiveWith(t, supported, "artifacts/a", "artifacts/a")
			},
			assertErr: errorIsInvalidArgument,
		},
		{
			name:                 "no manifest",
			archive:              func(t *testing.T) []byte { t.Helper(); return archiveWith(t, nil, "config.yml") },
			assertErr:            errorIsInvalidArgument,
			wantNothingExtracted: true,
		},
		{
			name:                 "format version missing",
			archive:              func(t *testing.T) []byte { t.Helper(); return archiveWith(t, &backupManifest{}, "config.yml") },
			assertErr:            errorIsInvalidArgument,
			wantNothingExtracted: true,
		},
		{
			name: "format version newer",
			archive: func(t *testing.T) []byte {
				t.Helper()
				return archiveWith(t, &backupManifest{FormatVersion: backupFormatVersion + 1}, "config.yml")
			},
			assertErr:            errorIsInvalidArgument,
			wantNothingExtracted: true,
		},
		{
			name: "corrupt gzip checksum",
			archive: func(t *testing.T) []byte {
				t.Helper()

				archive := validArchive(t)
				archive[len(archive)-8] ^= 0xff

				return archive
			},
			assertErr: require.Error,
		},
		{
			name:    "less than 10% of the space available",
			archive: validArchive,
			// The test file system has 1 GiB in total.
			available: 1 << 20,
			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrConstraintViolation, a...)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			available := tc.available
			if available == 0 {
				available = 1 << 30
			}

			extractDir := t.TempDir()
			err := extractBackup(t.Context(), bytes.NewReader(tc.archive(t)), fsroot.Open(t, extractDir), usageWithAvailable(available))
			tc.assertErr(t, err)

			if tc.wantNothingExtracted {
				require.NoFileExists(t, filepath.Join(extractDir, "config.yml"))
			}
		})
	}
}

func errorIsInvalidArgument(tt require.TestingT, err error, a ...any) {
	require.ErrorIs(tt, err, domain.ErrInvalidArgument, a...)
}

func TestBackup_ApplyRestore(t *testing.T) {
	t.Parallel()

	varDir := t.TempDir()
	writeStateFiles(t, varDir, "old")

	err := os.WriteFile(filepath.Join(varDir, "local.db-journal"), []byte("old"), 0o600)
	require.NoError(t, err)

	err = os.MkdirAll(filepath.Join(varDir, "database", "global"), 0o700)
	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(varDir, "database", "global", "file"), []byte("old"), 0o600)
	require.NoError(t, err)

	stagedDir := filepath.Join(varDir, restoreDirName, "staged")
	err = os.MkdirAll(stagedDir, 0o700)
	require.NoError(t, err)

	writeStateFiles(t, stagedDir, "new")
	err = os.RemoveAll(filepath.Join(stagedDir, "images"))
	require.NoError(t, err)

	err = os.RemoveAll(filepath.Join(stagedDir, "updates"))
	require.NoError(t, err)

	// Apply the staged restore.
	err = NewBackup(fsroot.Open(t, varDir)).ApplyRestore()
	require.NoError(t, err)

	require.True(t, NewBackup(fsroot.Open(t, varDir)).IsRestoreApplied(t.Context()))
	requireFileContent(t, filepath.Join(varDir, "server.crt"), "new")
	require.NoFileExists(t, filepath.Join(varDir, "local.db-journal"))

	// The local configuration is kept, the database is rebuilt from the snapshot.
	requireFileContent(t, filepath.Join(varDir, "config.yml"), "old")
	require.NoDirExists(t, filepath.Join(varDir, "database"))

	// The updates are kept, since the backup does not include them.
	requireFileContent(t, filepath.Join(varDir, "updates", "u", "file"), "old")

	// The images are removed, the database of a backup without images does not know them.
	require.NoDirExists(t, filepath.Join(varDir, "images"))

	// A new restore is refused, it would remove the state needed to roll back.
	_, err = NewBackup(fsroot.Open(t, varDir)).Extract(t.Context(), strings.NewReader(""))
	require.ErrorIs(t, err, domain.ErrOperationNotPermitted)

	// The daemon did not start successfully, roll back.
	err = NewBackup(fsroot.Open(t, varDir)).ApplyRestore()
	require.ErrorIs(t, err, system.ErrRestoreRolledBack)

	require.False(t, NewBackup(fsroot.Open(t, varDir)).IsRestoreApplied(t.Context()))
	requireFileContent(t, filepath.Join(varDir, "server.crt"), "old")
	requireFileContent(t, filepath.Join(varDir, "local.db-journal"), "old")
	requireFileContent(t, filepath.Join(varDir, "database", "global", "file"), "old")
	requireFileContent(t, filepath.Join(varDir, "images", "i", "file"), "old")
	requireFileContent(t, filepath.Join(varDir, "updates", "u", "file"), "old")
	require.NoDirExists(t, filepath.Join(varDir, restoreDirName))

	// Nothing staged, nothing to do.
	err = NewBackup(fsroot.Open(t, varDir)).ApplyRestore()
	require.NoError(t, err)
	requireFileContent(t, filepath.Join(varDir, "server.crt"), "old")
}

func TestBackup_ApplyRestoreDiscardedWhenClustered(t *testing.T) {
	t.Parallel()

	varDir := t.TempDir()
	writeStateFiles(t, varDir, "old")
	requireWriteFile(t, filepath.Join(varDir, "cluster.crt"), "cluster")

	stagedDir := filepath.Join(varDir, restoreDirName, "staged")
	err := os.MkdirAll(stagedDir, 0o700)
	require.NoError(t, err)

	writeStateFiles(t, stagedDir, "new")

	// Clustering has been enabled after the restore has been staged.
	err = NewBackup(fsroot.Open(t, varDir)).ApplyRestore()
	require.ErrorIs(t, err, system.ErrRestoreRolledBack)

	requireFileContent(t, filepath.Join(varDir, "server.crt"), "old")
	require.NoDirExists(t, filepath.Join(varDir, restoreDirName))
}

func TestBackup_ApplyRestoreRollbackRetried(t *testing.T) {
	t.Parallel()

	varDir := t.TempDir()
	writeStateFiles(t, varDir, "old")

	stagedDir := filepath.Join(varDir, restoreDirName, "staged")
	err := os.MkdirAll(stagedDir, 0o700)
	require.NoError(t, err)

	writeStateFiles(t, stagedDir, "new")

	err = NewBackup(fsroot.Open(t, varDir)).ApplyRestore()
	require.NoError(t, err)

	// A roll back, which has been interrupted after putting back the first entry.
	err = os.Remove(filepath.Join(varDir, "server.crt"))
	require.NoError(t, err)

	err = os.Rename(filepath.Join(varDir, restoreDirName, "previous", "server.crt"), filepath.Join(varDir, "server.crt"))
	require.NoError(t, err)

	err = NewBackup(fsroot.Open(t, varDir)).ApplyRestore()
	require.ErrorIs(t, err, system.ErrRestoreRolledBack)

	requireFileContent(t, filepath.Join(varDir, "server.crt"), "old")
	requireFileContent(t, filepath.Join(varDir, "updates", "u", "file"), "old")
	require.NoDirExists(t, filepath.Join(varDir, restoreDirName))
}

func TestBackup_CompleteRestore(t *testing.T) {
	t.Parallel()

	varDir := t.TempDir()
	writeStateFiles(t, varDir, "old")

	stagedDir := filepath.Join(varDir, restoreDirName, "staged")
	err := os.MkdirAll(stagedDir, 0o700)
	require.NoError(t, err)

	writeStateFiles(t, stagedDir, "new")

	err = NewBackup(fsroot.Open(t, varDir)).ApplyRestore()
	require.NoError(t, err)

	// The start imported the database snapshot.
	err = os.Rename(filepath.Join(varDir, "local.db"), filepath.Join(varDir, "local.db.migrated"))
	require.NoError(t, err)

	err = NewBackup(fsroot.Open(t, varDir)).CompleteRestore(t.Context())
	require.NoError(t, err)

	require.False(t, NewBackup(fsroot.Open(t, varDir)).IsRestoreApplied(t.Context()))
	require.NoDirExists(t, filepath.Join(varDir, restoreDirName))
	require.NoFileExists(t, filepath.Join(varDir, "local.db.migrated"))

	// A restart after the completed restore keeps the restored state.
	err = NewBackup(fsroot.Open(t, varDir)).ApplyRestore()
	require.NoError(t, err)
	requireFileContent(t, filepath.Join(varDir, "server.crt"), "new")
	requireFileContent(t, filepath.Join(varDir, "updates", "u", "file"), "new")
}

func TestBackup_CreateExtractStage(t *testing.T) {
	t.Parallel()

	// Setup
	sourceDir := t.TempDir()
	writeStateFiles(t, sourceDir, "source")

	// Extract accepts valid key pairs only.
	certPEM, keyPEM := certs.GenerateForDomain(t, "localhost", time.Now(), time.Now().Add(time.Hour))
	for _, name := range []string{"server", "client"} {
		requireWriteFile(t, filepath.Join(sourceDir, name+".crt"), certPEM)
		requireWriteFile(t, filepath.Join(sourceDir, name+".key"), keyPEM)
	}

	source := NewBackup(fsroot.Open(t, sourceDir))
	source.usage = usageWithAvailable(1 << 30)

	targetDir := t.TempDir()
	writeStateFiles(t, targetDir, "target")
	err := os.MkdirAll(filepath.Join(targetDir, "database"), 0o700)
	require.NoError(t, err)

	requireWriteFile(t, filepath.Join(targetDir, "database", "file"), "target")

	target := NewBackup(fsroot.Open(t, targetDir))
	target.usage = usageWithAvailable(1 << 30)

	snapshotDatabase := func(ctx context.Context, dir string) error {
		require.True(t, filepath.IsAbs(dir), "sqlite requires an absolute path for the snapshot")
		return os.WriteFile(filepath.Join(dir, databaseFilename), []byte("snapshot"), 0o600)
	}

	// Run test
	rc, err := source.Create(t.Context(), system.BackupOptions{}, snapshotDatabase, nil)
	require.NoError(t, err)

	archive, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())

	// Leftovers of a completed restore, whose clean up failed.
	err = os.MkdirAll(filepath.Join(targetDir, restoreDirName, "previous", "database"), 0o700)
	require.NoError(t, err)

	requireWriteFile(t, filepath.Join(targetDir, restoreDirName, "previous", "database", "file"), "leftover")

	pendingDir, err := target.Extract(t.Context(), bytes.NewReader(archive))
	require.NoError(t, err)

	err = target.Stage(t.Context())
	require.NoError(t, err)

	err = target.ApplyRestore()
	require.NoError(t, err)

	// Assert
	backupEntries, err := os.ReadDir(filepath.Join(sourceDir, backupDirName))
	require.NoError(t, err)
	require.Empty(t, backupEntries, "the database snapshot is removed on close")

	require.Equal(t, filepath.Join(targetDir, restoreDirName, "pending"), pendingDir, "the extracted backup is returned as absolute path")
	require.True(t, target.IsRestoreApplied(t.Context()))
	requireFileContent(t, filepath.Join(targetDir, "server.crt"), certPEM)
	requireFileContent(t, filepath.Join(targetDir, "config.yml"), "target")
	requireFileContent(t, filepath.Join(targetDir, databaseFilename), "snapshot")
	requireFileContent(t, filepath.Join(targetDir, "artifacts", "a", "file"), "source")
	requireFileContent(t, filepath.Join(targetDir, "updates", "u", "file"), "target")

	err = target.CompleteRestore(t.Context())
	require.NoError(t, err)
	require.NoDirExists(t, filepath.Join(targetDir, restoreDirName))
}

func TestBackup_Discard(t *testing.T) {
	t.Parallel()

	// Setup
	varDir := t.TempDir()
	err := os.MkdirAll(filepath.Join(varDir, restoreDirName, "pending"), 0o700)
	require.NoError(t, err)

	// Run test
	err = NewBackup(fsroot.Open(t, varDir)).Discard(t.Context())

	// Assert
	require.NoError(t, err)
	require.NoDirExists(t, filepath.Join(varDir, restoreDirName))
}

func TestBackup_ApplyRestoreRejectsUnexpectedMarkerEntries(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		marker restoreMarker
	}{
		{
			name:   "replaced entry outside of the var dir",
			marker: restoreMarker{Replaced: []string{"../outside"}},
		},
		{
			name:   "replaced entry not part of a backup",
			marker: restoreMarker{Replaced: []string{"other"}},
		},
		{
			name:   "previous entry not part of a backup",
			marker: restoreMarker{Replaced: []string{"config.yml"}, Previous: []string{"other"}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			parentDir := t.TempDir()
			requireWriteFile(t, filepath.Join(parentDir, "outside"), "outside")

			varDir := filepath.Join(parentDir, "var")
			require.NoError(t, os.Mkdir(varDir, 0o700))
			writeStateFiles(t, varDir, "current")
			requireWriteFile(t, filepath.Join(varDir, "other"), "other")

			varRoot := fsroot.Open(t, varDir)
			require.NoError(t, varRoot.MkdirAll(restoreDirName, 0o700))
			require.NoError(t, writeRestoreMarker(varRoot, filepath.Join(restoreDirName, restoreAppliedMarker), tc.marker))

			// Run test
			err := NewBackup(varRoot).ApplyRestore()

			// Assert
			require.ErrorContains(t, err, "contains unexpected entry")
			requireFileContent(t, filepath.Join(parentDir, "outside"), "outside")
			requireFileContent(t, filepath.Join(varDir, "other"), "other")
			requireFileContent(t, filepath.Join(varDir, "config.yml"), "current")
		})
	}
}

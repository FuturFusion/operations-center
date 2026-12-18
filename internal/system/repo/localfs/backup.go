package localfs

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/lxc/incus/v7/shared/revert"
	"go.yaml.in/yaml/v4"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/system"
	"github.com/FuturFusion/operations-center/internal/util/file"
	"github.com/FuturFusion/operations-center/internal/util/iox"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/version"
	"github.com/FuturFusion/operations-center/shared/api"
)

// databaseFilename is the name of the database snapshot in a backup. In the var dir, the next start imports it into the global database.
const databaseFilename = "local.db"

// databaseDirName holds the global and the local database of this member.
const databaseDirName = "database"

// backupDirName holds the database snapshots of backups in progress.
const backupDirName = ".backup"

// restoreDirName holds a staged restore, it must be on the var dir file system.
const restoreDirName = ".restore"

// restoreAppliedMarker marks a restore, which is in place but not yet completed.
const restoreAppliedMarker = "applied"

// backupManifestFilename is the name of the manifest, the first entry of a backup archive.
const backupManifestFilename = "backup.yaml"

// backupFormatVersion is raised, if older versions can not restore the backup anymore.
const backupFormatVersion = 1

// backupManifestMaxSize limits the size of the manifest read from a backup.
const backupManifestMaxSize = 1 << 20

// backupManifest describes a backup, only the format version decides, if it is accepted.
type backupManifest struct {
	FormatVersion int       `yaml:"format_version"`
	Version       string    `yaml:"operations_center_version"`
	CreatedAt     time.Time `yaml:"created_at"`
	WithImages    bool      `yaml:"with_images"`
	WithUpdates   bool      `yaml:"with_updates"`
}

// usageFunc returns the space usage of the file system a backup is extracted to.
type usageFunc func() (domain.UsageInformation, error)

type backup struct {
	varRoot *os.Root
	usage   usageFunc
}

var _ system.BackupRepo = backup{}

// NewBackup returns a backup repo for the state of Operations Center in varRoot.
func NewBackup(varRoot *os.Root) backup {
	return backup{
		varRoot: varRoot,
		usage: func() (domain.UsageInformation, error) {
			return file.UsageInformationForPath(varRoot.Name())
		},
	}
}

func (b backup) Create(ctx context.Context, options system.BackupOptions, snapshotDatabase func(ctx context.Context, dir string) error, memberFiles system.MemberFilesRepo) (io.ReadCloser, error) {
	err := b.varRoot.MkdirAll(backupDirName, 0o700)
	if err != nil {
		return nil, err
	}

	snapshotDir, err := file.MkdirTempIn(b.varRoot, backupDirName, "")
	if err != nil {
		return nil, err
	}

	reverter := revert.New()
	defer reverter.Fail()

	reverter.Add(func() {
		err := b.varRoot.RemoveAll(snapshotDir)
		if err != nil {
			slog.WarnContext(ctx, "Failed to remove database snapshot after unsuccessful backup", slog.String("directory", snapshotDir), logger.Err(err))
		}
	})

	snapshotRoot, err := b.varRoot.OpenRoot(snapshotDir)
	if err != nil {
		return nil, err
	}

	reverter.Add(func() {
		_ = snapshotRoot.Close()
	})

	// Checked upfront, errors can not be reported once the archive is streamed.
	err = snapshotKeyPairs(b.varRoot, snapshotRoot)
	if err != nil {
		return nil, err
	}

	// SQLite writes the database snapshot and needs a real path.
	err = snapshotDatabase(ctx, filepath.Join(b.varRoot.Name(), snapshotDir))
	if err != nil {
		return nil, err
	}

	// Listed after the snapshot, so the files of all its records are included.
	remote := remoteFiles{repo: memberFiles}
	if memberFiles != nil {
		remote.sets, err = memberFiles.GetRemote(ctx, includedStores(options))
		if err != nil {
			return nil, err
		}
	}

	pr, pw := io.Pipe()
	done := make(chan struct{})

	go func() {
		defer close(done)

		_ = pw.CloseWithError(writeBackup(ctx, pw, b.varRoot, snapshotRoot, options, remote))
	}()

	reverter.Success()

	return &backupReader{
		PipeReader:   pr,
		done:         done,
		varRoot:      b.varRoot,
		snapshotDir:  snapshotDir,
		snapshotRoot: snapshotRoot,
	}, nil
}

// snapshotKeyPairs copies the key pairs to snapshotRoot, so a renewal during the backup can not mix old and new.
// A cluster member copies the cluster key pair as the server key pair.
func snapshotKeyPairs(varRoot *os.Root, snapshotRoot *os.Root) error {
	// Only a missing cluster certificate means not clustered, a missing key is an error.
	_, err := varRoot.Stat(config.ClusterCertificateFilename)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("Failed to access %q for backup: %w", config.ClusterCertificateFilename, err)
	}

	clustered := err == nil

	for _, pair := range keyPairs {
		for _, name := range pair {
			source := name
			if clustered && clusterSources[name] != "" {
				source = clusterSources[name]
			}

			content, err := varRoot.ReadFile(source)
			if err != nil {
				return fmt.Errorf("Failed to access %q for backup: %w", source, err)
			}

			err = snapshotRoot.WriteFile(name, content, 0o600)
			if err != nil {
				return err
			}
		}

		err := checkKeyPair(snapshotRoot, pair)
		if err != nil {
			return domain.NewErrorf(domain.ErrUnavailable, "", "Key pair %q changed during the backup", pair[0]).
				WithCause(err).
				WithHintf("Retry the backup.")
		}
	}

	return nil
}

// backupReader streams a backup and removes the database snapshot on Close.
type backupReader struct {
	*io.PipeReader

	done         chan struct{}
	varRoot      *os.Root
	snapshotDir  string
	snapshotRoot *os.Root
}

func (b *backupReader) Close() error {
	_ = b.PipeReader.Close()
	<-b.done

	return errors.Join(b.snapshotRoot.Close(), b.varRoot.RemoveAll(b.snapshotDir))
}

// Extract extracts the backup. It returns the absolute path of the directory
// holding the extracted backup.
func (b backup) Extract(ctx context.Context, archive io.Reader) (_ string, err error) {
	restoreDir := restoreDirName
	pendingDir := filepath.Join(restoreDir, "pending")

	// The state replaced by an applied restore is needed to roll it back.
	if b.IsRestoreApplied(ctx) {
		return "", domain.NewErrorf(domain.ErrOperationNotPermitted, "", "A restore is already in progress")
	}

	// Leftovers of a previous upload, which has been interrupted.
	err = b.varRoot.RemoveAll(pendingDir)
	if err != nil {
		return "", err
	}

	// Leftovers of a completed restore, they would make applying this restore fail.
	err = b.varRoot.RemoveAll(filepath.Join(restoreDir, "previous"))
	if err != nil {
		return "", err
	}

	err = b.varRoot.MkdirAll(pendingDir, 0o700)
	if err != nil {
		return "", err
	}

	reverter := revert.New()
	defer reverter.Fail()

	reverter.Add(func() {
		discardErr := b.Discard(ctx)
		if discardErr != nil {
			slog.WarnContext(ctx, "Failed to remove restore directory after unsuccessful extraction", slog.String("directory", restoreDir), logger.Err(discardErr))
		}
	})

	pendingRoot, err := b.varRoot.OpenRoot(pendingDir)
	if err != nil {
		return "", err
	}

	defer pendingRoot.Close()

	err = extractBackup(ctx, archive, pendingRoot, b.usage)
	if err != nil {
		return "", err
	}

	for _, entry := range backupEntries {
		if !entry.required {
			continue
		}

		_, err = pendingRoot.Stat(entry.name)
		if err != nil {
			return "", invalidBackupErr(err, "Backup is missing %q", entry.name)
		}
	}

	err = validateKeyPairs(pendingRoot)
	if err != nil {
		return "", err
	}

	reverter.Success()

	return filepath.Join(b.varRoot.Name(), pendingDir), nil
}

func (b backup) Stage(_ context.Context) error {
	// The staged restore is moved in place by the next start.
	err := b.varRoot.Rename(filepath.Join(restoreDirName, "pending"), filepath.Join(restoreDirName, "staged"))
	if err != nil {
		return fmt.Errorf("Failed to stage the restore in %q: %w", b.varRoot.Name(), err)
	}

	return nil
}

func (b backup) Discard(_ context.Context) error {
	err := b.varRoot.RemoveAll(restoreDirName)
	if err != nil {
		return fmt.Errorf("Failed to discard the restore in %q: %w", b.varRoot.Name(), err)
	}

	return nil
}

type backupEntry struct {
	name string

	// required entries are archived from the snapshot dir, where Create puts them first.
	required bool

	// included reports, if an optional entry is part of a backup.
	included func(options system.BackupOptions) bool

	// keptIfAbsent keeps the entry present on the system, if the backup does not include it.
	keptIfAbsent bool

	// notRestored is archived for reference only, the entry on the system is kept.
	notRestored bool

	// notArchived is replaced by a restore without being part of the backup.
	notArchived bool

	// isDir marks a directory, all other entries are regular files.
	isDir bool
}

// backupEntries holds the var dir entries making up the state of Operations Center.
var backupEntries = []backupEntry{
	{name: config.ConfigFilename, notRestored: true},
	{name: config.ServerCertificateFilename, required: true},
	{name: config.ServerKeyFilename, required: true},
	{name: config.ClientCertificateFilename, required: true},
	{name: config.ClientKeyFilename, required: true},
	{name: databaseFilename, required: true},
	{name: databaseDirName, notArchived: true},
	{name: "artifacts", isDir: true},
	{name: "images", included: func(options system.BackupOptions) bool { return options.Images }, isDir: true},
	{name: "updates", included: func(options system.BackupOptions) bool { return options.Updates }, keptIfAbsent: true, isDir: true},
}

func backupEntryNames() []string {
	names := make([]string, 0, len(backupEntries))
	for _, entry := range backupEntries {
		names = append(names, entry.name)
	}

	return names
}

// remoteFiles are the file sets of the stores in a backup, which the other cluster members store.
type remoteFiles struct {
	sets []system.MemberFiles
	repo system.MemberFilesRepo
}

// includedStores returns the stores, which are part of a backup with options.
func includedStores(options system.BackupOptions) []string {
	var stores []string
	for _, entry := range backupEntries {
		if entry.isDir && !entry.notArchived && (entry.included == nil || entry.included(options)) {
			stores = append(stores, entry.name)
		}
	}

	return stores
}

// writeBackup writes the backup as gzip compressed tar archive to w. The
// database is read from snapshotRoot, everything else from varRoot
// or, if stored on another cluster member, from remote.
func writeBackup(ctx context.Context, w io.Writer, varRoot *os.Root, snapshotRoot *os.Root, options system.BackupOptions, remote remoteFiles) (err error) {
	gzw := gzip.NewWriter(w)
	tw := tar.NewWriter(gzw)

	err = writeManifest(tw, backupManifest{
		FormatVersion: backupFormatVersion,
		Version:       version.Version,
		CreatedAt:     time.Now().UTC().Truncate(time.Second),
		WithImages:    options.Images,
		WithUpdates:   options.Updates,
	})
	if err != nil {
		return err
	}

	for _, entry := range backupEntries {
		if entry.notArchived || (entry.included != nil && !entry.included(options)) {
			continue
		}

		root := varRoot
		if entry.required {
			root = snapshotRoot
		}

		// A copy left behind on this member of a file set stored on another member is replaced by the stored one.
		skip := map[string]bool{}
		for _, set := range remote.sets {
			if set.Store == entry.name {
				skip[path.Join(set.Store, set.Name)] = true
			}
		}

		err = addToArchive(tw, root, entry.name, entry.required, skip)
		if err != nil {
			return err
		}

		for _, set := range remote.sets {
			if set.Store != entry.name {
				continue
			}

			err = addMemberFiles(ctx, tw, remote.repo, set)
			// Moved to this member meanwhile, the copy skipped above is the stored one.
			if errors.Is(err, domain.ErrNotFound) {
				err = addToArchive(tw, varRoot, path.Join(set.Store, set.Name), false, nil)
			}

			if err != nil {
				return err
			}
		}
	}

	err = tw.Close()
	if err != nil {
		return fmt.Errorf("Failed to finish backup archive: %w", err)
	}

	err = gzw.Close()
	if err != nil {
		return fmt.Errorf("Failed to finish backup compression: %w", err)
	}

	return nil
}

// addMemberFiles adds the files of set, read from the cluster member storing them, to the archive.
func addMemberFiles(ctx context.Context, tw *tar.Writer, repo system.MemberFilesRepo, set system.MemberFiles) error {
	rc, err := repo.Open(ctx, set)
	// Removed or moved meanwhile, the caller looks for the files on this member.
	if errors.Is(err, domain.ErrNotFound) {
		return err
	}

	if err != nil {
		return fmt.Errorf("Failed to read %q of store %q from cluster member %q: %w", set.Name, set.Store, set.MemberName, err)
	}

	defer rc.Close()

	tr := tar.NewReader(rc)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("Failed to read %q of store %q from cluster member %q: %w", set.Name, set.Store, set.MemberName, err)
		}

		// The directories are created on extraction, writing them could duplicate the ones of this member.
		if header.Typeflag != tar.TypeReg {
			continue
		}

		name := path.Clean(header.Name)
		if !filepath.IsLocal(name) {
			//domain-errors:internal Cluster members only send the files of their stores.
			return fmt.Errorf("Invalid file name %q in %q of store %q from cluster member %q", header.Name, set.Name, set.Store, set.MemberName)
		}

		// A new header, the format of the received one might not fit the longer name.
		name = path.Join(set.Store, set.Name, name)

		err = tw.WriteHeader(&tar.Header{
			Typeflag: tar.TypeReg,
			Name:     name,
			Size:     header.Size,
			Mode:     0o600,
			ModTime:  header.ModTime,
		})
		if err != nil {
			return err
		}

		_, err = io.CopyN(tw, tr, header.Size)
		if err != nil {
			return fmt.Errorf("Failed to add %q to archive: %w", name, err)
		}
	}
}

// writeManifest writes the manifest to the archive, it has to be the first entry.
func writeManifest(tw *tar.Writer, manifest backupManifest) error {
	content, err := yaml.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("Failed to create backup manifest: %w", err)
	}

	err = tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg,
		Name:     backupManifestFilename,
		Mode:     0o600,
		Size:     int64(len(content)),
		ModTime:  manifest.CreatedAt,
	})
	if err != nil {
		return fmt.Errorf("Failed to write archive header for %q: %w", backupManifestFilename, err)
	}

	_, err = tw.Write(content)
	if err != nil {
		return fmt.Errorf("Failed to add %q to archive: %w", backupManifestFilename, err)
	}

	return nil
}

// readManifest reads the manifest from the first entry of the archive and rejects unsupported backups.
func readManifest(tr *tar.Reader) (backupManifest, error) {
	header, err := tr.Next()
	if err != nil && !errors.Is(err, io.EOF) {
		return backupManifest{}, invalidBackupErr(err, "Failed to read backup archive")
	}

	if err != nil || header.Typeflag != tar.TypeReg || path.Clean(header.Name) != backupManifestFilename {
		return backupManifest{}, invalidBackupErr(nil, "Backup has no manifest")
	}

	if header.Size > backupManifestMaxSize {
		return backupManifest{}, invalidBackupErr(nil, "Backup manifest is too large")
	}

	content, err := io.ReadAll(tr)
	if err != nil {
		return backupManifest{}, invalidBackupErr(err, "Failed to read backup manifest")
	}

	var manifest backupManifest

	err = yaml.Unmarshal(content, &manifest)
	if err != nil || manifest.FormatVersion < 1 {
		return backupManifest{}, invalidBackupErr(err, "Backup has an invalid manifest")
	}

	if manifest.FormatVersion > backupFormatVersion {
		return backupManifest{}, domain.NewErrorf(domain.ErrInvalidArgument, "", "Backup format version %d is not supported, the latest supported version is %d", manifest.FormatVersion, backupFormatVersion).
			WithHintf("Update Operations Center before restoring this backup.")
	}

	return manifest, nil
}

// addToArchive adds the entry name of root to the archive, without the paths in skip.
func addToArchive(tw *tar.Writer, root *os.Root, name string, required bool, skip map[string]bool) error {
	return fs.WalkDir(root.FS(), name, func(filename string, dirEntry fs.DirEntry, err error) error {
		// Optional entries do not exist. Files and directories of the stores can be removed while the backup is streamed.
		if errors.Is(err, fs.ErrNotExist) && !required {
			return nil
		}

		if err != nil {
			return err
		}

		if skip[filename] {
			if dirEntry.IsDir() {
				return fs.SkipDir
			}

			return nil
		}

		if dirEntry.IsDir() {
			info, err := dirEntry.Info()
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}

			if err != nil {
				return err
			}

			return writeArchiveHeader(tw, info, filename+"/")
		}

		// Checked before opening, opening a FIFO blocks and a symlink would be followed.
		if !dirEntry.Type().IsRegular() {
			//domain-errors:internal Only Operations Center writes to its var dir.
			return fmt.Errorf("Unsupported file type of %q in backup", filename)
		}

		f, err := root.Open(filename)
		if errors.Is(err, fs.ErrNotExist) && !required {
			return nil
		}

		if err != nil {
			return err
		}

		defer f.Close()

		// The header describes the opened file, even if the path has been replaced meanwhile.
		info, err := f.Stat()
		if err != nil {
			return err
		}

		if !info.Mode().IsRegular() {
			//domain-errors:internal Only Operations Center writes to its var dir.
			return fmt.Errorf("Unsupported file type of %q in backup", filename)
		}

		err = writeArchiveHeader(tw, info, filename)
		if err != nil {
			return err
		}

		// Only the size in the header is copied, the file might grow meanwhile.
		_, err = io.CopyN(tw, f, info.Size())
		if err != nil {
			return fmt.Errorf("Failed to add %q to archive: %w", filename, err)
		}

		return nil
	})
}

// writeArchiveHeader writes the header of the file described by info as name.
func writeArchiveHeader(tw *tar.Writer, info fs.FileInfo, name string) error {
	header, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return fmt.Errorf("Failed to create archive header for %q: %w", name, err)
	}

	header.Name = name

	err = tw.WriteHeader(header)
	if err != nil {
		return fmt.Errorf("Failed to write archive header for %q: %w", name, err)
	}

	return nil
}

// extractBackup extracts the known backup entries from r to root.
func extractBackup(ctx context.Context, r io.Reader, root *os.Root, usage usageFunc) error {
	gzr, err := gzip.NewReader(r)
	if err != nil {
		return invalidBackupErr(err, "Backup is not a gzip compressed archive")
	}

	defer func() {
		err := gzr.Close()
		if err != nil {
			slog.WarnContext(ctx, "Failed to close backup archive", logger.Err(err))
		}
	}()

	knownEntries := make(map[string]backupEntry, len(backupEntries))
	for _, entry := range backupEntries {
		if !entry.notArchived {
			knownEntries[entry.name] = entry
		}
	}

	tr := tar.NewReader(gzr)

	// Unsupported backups are rejected, before anything is extracted.
	_, err = readManifest(tr)
	if err != nil {
		return err
	}

	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			// Read up to the end, the checksum of the archive is only verified there.
			_, err = io.Copy(io.Discard, gzr)
			if err != nil {
				return invalidBackupErr(err, "Backup archive is corrupt")
			}

			return nil
		}

		if err != nil {
			return invalidBackupErr(err, "Failed to read backup archive")
		}

		name := path.Clean(header.Name)
		if !filepath.IsLocal(name) {
			return invalidBackupErr(nil, "Backup contains invalid path %q", header.Name)
		}

		topLevel, _, _ := strings.Cut(name, "/")
		entry, ok := knownEntries[topLevel]
		if !ok {
			return invalidBackupErr(nil, "Backup contains unexpected entry %q", header.Name)
		}

		// A directory in place of a file, or the reverse, would only fail the next start.
		isDir := name != topLevel || header.Typeflag == tar.TypeDir
		if isDir != entry.isDir {
			return invalidBackupErr(nil, "Backup entry %q has the wrong type", header.Name)
		}

		filename := filepath.FromSlash(name)
		mode := header.FileInfo().Mode().Perm()

		switch header.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(filename, mode|0o700)
			if err != nil {
				return conflictingEntryErr(err, header.Name)
			}

		case tar.TypeReg:
			err = root.MkdirAll(filepath.Dir(filename), 0o700)
			if err != nil {
				return conflictingEntryErr(err, header.Name)
			}

			// The size of a backup is not known upfront, so each file is checked.
			err = checkSpaceAvailable(usage, header.Size)
			if err != nil {
				return err
			}

			err = extractFile(tr, root, filename, mode)
			if err != nil {
				return err
			}

		default:
			return invalidBackupErr(nil, "Backup entry %q has an unsupported type", header.Name)
		}
	}
}

// keyPairs holds the certificate and key file names of the key pairs in a backup.
var keyPairs = [][2]string{
	{config.ServerCertificateFilename, config.ServerKeyFilename},
	{config.ClientCertificateFilename, config.ClientKeyFilename},
}

// clusterSources are archived in place of the server key pair by a cluster member, so the restored server presents the certificate pinned by the managed servers.
var clusterSources = map[string]string{
	config.ServerCertificateFilename: config.ClusterCertificateFilename,
	config.ServerKeyFilename:         config.ClusterKeyFilename,
}

// validateKeyPairs verifies the certificates and keys of the backup in root, so Operations Center can start with them.
func validateKeyPairs(root *os.Root) error {
	for _, pair := range keyPairs {
		err := checkKeyPair(root, pair)
		if err != nil {
			return invalidBackupErr(err, "Backup contains an invalid key pair in %q", pair[0])
		}
	}

	return nil
}

// checkKeyPair verifies, that the certificate and the key of pair in root belong together.
func checkKeyPair(root *os.Root, pair [2]string) error {
	certPEM, err := root.ReadFile(pair[0])
	if err != nil {
		return err
	}

	keyPEM, err := root.ReadFile(pair[1])
	if err != nil {
		return err
	}

	_, err = tls.X509KeyPair(certPEM, keyPEM)

	return err
}

// invalidBackupErr reports a backup, which can not be restored.
func invalidBackupErr(cause error, format string, a ...any) error {
	return domain.NewErrorf(domain.ErrInvalidArgument, "", format, a...).
		WithCause(cause).
		WithHintf("Provide a backup created by Operations Center.")
}

// checkSpaceAvailable ensures, that 10% of the total space is kept free after writing required bytes.
func checkSpaceAvailable(usage usageFunc, required int64) error {
	ui, err := usage()
	if err != nil {
		return fmt.Errorf("Failed to get usage information: %w", err)
	}

	if ui.TotalSpaceBytes < 1 {
		//domain-errors:internal Programmer error, the file system reports nonsense.
		return fmt.Errorf("File system reported an invalid total space: %d", ui.TotalSpaceBytes)
	}

	if (float64(ui.AvailableSpaceBytes)-float64(required))/float64(ui.TotalSpaceBytes) < 0.1 {
		return domain.NewErrorf(domain.ErrConstraintViolation, api.ErrorReasonInsufficientStorage, "Not enough space available to restore the backup, %d bytes are required, %d bytes are available and 10%% of the total space is kept free", required, ui.AvailableSpaceBytes).
			WithHintf("Free space in the data directory of Operations Center, e.g. by removing updates which are no longer needed.").
			WithDetail("required_bytes", strconv.FormatInt(required, 10)).
			WithDetail("available_bytes", strconv.FormatUint(ui.AvailableSpaceBytes, 10))
	}

	return nil
}

// conflictingEntryErr reports an entry, which exists already in the backup, as invalid backup.
func conflictingEntryErr(err error, name string) error {
	if errors.Is(err, fs.ErrExist) || errors.Is(err, syscall.ENOTDIR) {
		return invalidBackupErr(err, "Backup contains a duplicate or conflicting entry %q", name)
	}

	return err
}

func extractFile(r io.Reader, root *os.Root, filename string, mode fs.FileMode) error {
	f, err := root.OpenFile(filename, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return conflictingEntryErr(err, filepath.ToSlash(filename))
	}

	defer f.Close()

	src := &trackingReader{Reader: r}

	_, err = iox.SafeCopy(f, src)
	if src.err != nil {
		return invalidBackupErr(src.err, "Failed to extract %q from backup", filepath.Base(filename))
	}

	if err != nil {
		return fmt.Errorf("Failed to write %q: %w", filename, err)
	}

	return f.Close()
}

// trackingReader records read errors to tell them apart from write errors.
type trackingReader struct {
	io.Reader

	err error
}

func (t *trackingReader) Read(p []byte) (int, error) {
	n, err := t.Reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		t.err = err
	}

	return n, err
}

// databaseAuxiliaryFilenames are the files SQLite keeps next to the database and the imported database.
var databaseAuxiliaryFilenames = []string{databaseFilename + "-journal", databaseFilename + "-wal", databaseFilename + "-shm", databaseFilename + ".migrated"}

// replacedEntryNames returns the entries replaced by the restore staged in stagedDir.
func replacedEntryNames(root *os.Root, stagedDir string) []string {
	names := make([]string, 0, len(backupEntries)+len(databaseAuxiliaryFilenames))
	for _, entry := range backupEntries {
		if entry.notRestored || (entry.keptIfAbsent && !file.PathExistsIn(root, filepath.Join(stagedDir, entry.name))) {
			continue
		}

		names = append(names, entry.name)
	}

	return append(names, databaseAuxiliaryFilenames...)
}

// ApplyRestore applies or rolls back a staged restore, it must run before the var dir is read.
func (b backup) ApplyRestore() (err error) {
	root := b.varRoot

	err = root.RemoveAll(backupDirName)
	if err != nil {
		return err
	}

	restoreDir := restoreDirName
	stagedDir := filepath.Join(restoreDir, "staged")
	previousDir := filepath.Join(restoreDir, "previous")
	markerFile := filepath.Join(restoreDir, restoreAppliedMarker)

	if file.PathExistsIn(root, markerFile) {
		var marker restoreMarker
		marker, err = readRestoreMarker(root, markerFile)
		if err != nil {
			return err
		}

		err = rollbackRestore(root, previousDir, marker)
		if err != nil {
			return fmt.Errorf("Failed to roll back restore, which did not complete: %w", err)
		}

		err = root.RemoveAll(restoreDir)
		if err != nil {
			return err
		}

		return system.ErrRestoreRolledBack
	}

	if !file.PathExistsIn(root, stagedDir) {
		// Clean up leftovers of an interrupted upload.
		return root.RemoveAll(restoreDir)
	}

	// The database directory belongs to a cluster, which has been enabled or joined after the restore has been staged.
	if file.PathExistsIn(root, config.ClusterCertificateFilename) {
		err = root.RemoveAll(restoreDir)
		if err != nil {
			return err
		}

		return fmt.Errorf("%w: Operations Center has been clustered since the restore has been staged", system.ErrRestoreRolledBack)
	}

	err = root.MkdirAll(previousDir, 0o700)
	if err != nil {
		return err
	}

	names := replacedEntryNames(root, stagedDir)

	// Move the current state out of the way, this is safe to repeat.
	for _, name := range names {
		if !file.PathExistsIn(root, name) {
			continue
		}

		err = root.Rename(name, filepath.Join(previousDir, name))
		if err != nil {
			return err
		}
	}

	marker := restoreMarker{Replaced: names}
	for _, name := range names {
		if file.PathExistsIn(root, filepath.Join(previousDir, name)) {
			marker.Previous = append(marker.Previous, name)
		}
	}

	// From here on, previousDir holds the replaced state, the marker records its entries.
	err = writeRestoreMarker(root, markerFile, marker)
	if err != nil {
		return err
	}

	reverter := revert.New()
	defer reverter.Fail()

	reverter.Add(func() {
		revertErr := rollbackRestore(root, previousDir, marker)
		if revertErr == nil {
			revertErr = root.RemoveAll(restoreDir)
		}

		if revertErr != nil {
			err = errors.Join(err, fmt.Errorf("Failed to roll back restore: %w", revertErr))
			return
		}

		// The start can continue with the state from before the restore.
		err = fmt.Errorf("%w: %w", system.ErrRestoreRolledBack, err)
	})

	for _, name := range names {
		if !file.PathExistsIn(root, filepath.Join(stagedDir, name)) {
			continue
		}

		err = root.Rename(filepath.Join(stagedDir, name), name)
		if err != nil {
			return err
		}
	}

	err = root.RemoveAll(stagedDir)
	if err != nil {
		return err
	}

	reverter.Success()

	return nil
}

// restoreMarker records the entries of the var dir affected by an applied restore.
type restoreMarker struct {
	// Replaced holds the entries replaced by the restore.
	Replaced []string `json:"replaced"`

	// Previous holds the replaced entries, which existed before and have been moved to the previous dir.
	Previous []string `json:"previous"`
}

func readRestoreMarker(root *os.Root, filename string) (restoreMarker, error) {
	content, err := root.ReadFile(filename)
	if err != nil {
		return restoreMarker{}, err
	}

	var marker restoreMarker

	err = json.Unmarshal(content, &marker)
	if err != nil {
		return restoreMarker{}, fmt.Errorf("Failed to read restore marker %q: %w", filename, err)
	}

	// The names are used as paths in the var dir. Only accept known entries.
	knownNames := append(backupEntryNames(), databaseAuxiliaryFilenames...)
	for _, name := range slices.Concat(marker.Replaced, marker.Previous) {
		if !slices.Contains(knownNames, name) {
			return restoreMarker{}, fmt.Errorf("Restore marker %q contains unexpected entry %q", filename, name)
		}
	}

	return marker, nil
}

func writeRestoreMarker(root *os.Root, filename string, marker restoreMarker) error {
	content, err := json.Marshal(marker)
	if err != nil {
		return err
	}

	return file.WriteFileAtomicIn(root, filename, content, 0o600)
}

// rollbackRestore replaces the entries in root with the ones in previousDir. It is safe to repeat.
func rollbackRestore(root *os.Root, previousDir string, marker restoreMarker) error {
	for _, name := range marker.Replaced {
		// Already put back by a roll back, which has been interrupted.
		if slices.Contains(marker.Previous, name) && !file.PathExistsIn(root, filepath.Join(previousDir, name)) {
			continue
		}

		err := root.RemoveAll(name)
		if err != nil {
			return err
		}

		if !file.PathExistsIn(root, filepath.Join(previousDir, name)) {
			continue
		}

		err = root.Rename(filepath.Join(previousDir, name), name)
		if err != nil {
			return err
		}
	}

	return nil
}

func (b backup) IsRestoreApplied(_ context.Context) bool {
	return file.PathExistsIn(b.varRoot, filepath.Join(restoreDirName, restoreAppliedMarker))
}

func (b backup) CompleteRestore(ctx context.Context) error {
	restoreDir := restoreDirName

	// Removing the marker first makes the restore final, even if the cleanup is interrupted.
	err := b.varRoot.Remove(filepath.Join(restoreDir, restoreAppliedMarker))
	if err != nil {
		return err
	}

	// The next start or upload removes the leftovers, so they do not fail this start.
	errs := []error{b.varRoot.RemoveAll(filepath.Join(restoreDir, "previous"))}

	// The database snapshot has been imported into the global database.
	err = b.varRoot.Remove(databaseFilename + ".migrated")
	if !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, err)
	}

	// The directory is kept, if a new upload has started in the meantime.
	err = b.varRoot.Remove(restoreDir)
	if !errors.Is(err, syscall.ENOTEMPTY) {
		errs = append(errs, err)
	}

	err = errors.Join(errs...)
	if err != nil {
		slog.WarnContext(ctx, "Failed to clean up after the restore", logger.Err(err))
	}

	return nil
}

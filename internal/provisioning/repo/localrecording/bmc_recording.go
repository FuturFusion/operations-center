package localrecording

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/util/file"
	"github.com/FuturFusion/operations-center/internal/util/iox"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/version"
	"github.com/FuturFusion/operations-center/shared/api"
)

const (
	manifestFilename  = "manifest.json"
	exchangesFilename = "exchanges.jsonl"
)

type bmcRecording struct {
	root *os.Root
	now  func() time.Time

	// operationsCenterAddress returns the current address of Operations Center.
	operationsCenterAddress func() string
}

var _ provisioning.BMCRecordingRepo = &bmcRecording{}

// Option configures the BMC recording repository.
type Option func(r *bmcRecording)

// WithNow sets the clock used for the end of a recording without a finish time.
func WithNow(now func() time.Time) Option {
	return func(r *bmcRecording) {
		r.now = now
	}
}

// WithOperationsCenterAddress sets the source of the address that is stored in
// a new recording. The anonymization needs it if the address changes later.
func WithOperationsCenterAddress(address func() string) Option {
	return func(r *bmcRecording) {
		r.operationsCenterAddress = address
	}
}

// New returns a BMC recording repository that stores the recordings in root.
func New(root *os.Root, opts ...Option) *bmcRecording {
	r := &bmcRecording{
		root: root,
		now:  time.Now,

		operationsCenterAddress: func() string { return "" },
	}

	for _, opt := range opts {
		opt(r)
	}

	return r
}

// serverDir returns the directory of the server relative to the root. A server
// that is not stored has no ID. Such servers must not share a directory.
func serverDir(serverID int64) (string, error) {
	if serverID <= 0 {
		return "", domain.NewValidationErrf("Invalid server ID %d for BMC recording", serverID)
	}

	return strconv.FormatInt(serverID, 10), nil
}

// recordingDir returns the directory of the recording relative to the root.
func recordingDir(serverID int64, id string) (string, error) {
	dir, err := serverDir(serverID)
	if err != nil {
		return "", err
	}

	err = provisioning.ValidateBMCRecordingID(id)
	if err != nil {
		return "", err
	}

	return filepath.Join(dir, id), nil
}

func errRecordingNotFound(id string) error {
	return domain.NewErrorf(domain.ErrNotFound, "", "BMC recording %q not found", id)
}

func (r bmcRecording) Open(ctx context.Context, server provisioning.Server, deployment provisioning.ServerDeployment) (provisioning.BMCRecordingSession, error) {
	id := provisioning.BMCRecordingID(deployment.StartedAt)

	// The session is known by the ID of the deployment, so it must match the
	// directory.
	if deployment.BMCRecording != nil && deployment.BMCRecording.ID != id {
		return nil, fmt.Errorf("BMC recording %q of server %q does not match the deployment, started at %s", deployment.BMCRecording.ID, server.Name, deployment.StartedAt.Format(time.RFC3339Nano))
	}

	dir, err := recordingDir(server.ID, id)
	if err != nil {
		return nil, err
	}

	err = r.root.MkdirAll(dir, 0o700)
	if err != nil {
		return nil, fmt.Errorf("Failed to create directory for BMC recording %q: %w", dir, err)
	}

	manifest, err := r.readManifest(dir)
	if errors.Is(err, fs.ErrNotExist) {
		manifest = api.BMCRecordingManifest{
			FormatVersion:           api.BMCRecordingFormatVersion,
			Server:                  server.Name,
			RecordingID:             id,
			Status:                  api.BMCRecordingStatusRecording,
			OperationsCenterVersion: version.Version,
			StartedAt:               deployment.StartedAt,
			Request:                 deployment.Request.ToAPI(),
			BMCData:                 server.BMCData,
			BMCEndpoint:             server.BMCConfig.Endpoint,
			OperationsCenterAddress: r.operationsCenterAddress(),
			MediaURLs:               mediaURLs(deployment),
		}

		err = writeManifest(r.root, dir, manifest)
	}

	if err != nil {
		return nil, err
	}

	// The ID has a precision of one second. Two deployments started in the
	// same second must not share a recording.
	if !manifest.StartedAt.Equal(deployment.StartedAt) {
		return nil, fmt.Errorf("BMC recording %q of server %q belongs to another deployment, started at %s", id, server.Name, manifest.StartedAt.Format(time.RFC3339Nano))
	}

	if manifest.Status != api.BMCRecordingStatusRecording {
		//domain-errors:internal The service only logs this error.
		return nil, fmt.Errorf("BMC recording %q of server %q has already ended", id, server.Name)
	}

	exchangesPath := filepath.Join(dir, exchangesFilename)

	stats, damaged, err := recoverExchanges(ctx, r.root, exchangesPath)
	if err != nil {
		return nil, err
	}

	if damaged {
		//domain-errors:internal The service only logs this error.
		damagedErr := fmt.Errorf("BMC recording %q of server %q is damaged", id, server.Name)

		return nil, errors.Join(damagedErr, writeManifest(r.root, dir, interruptedManifest(manifest, stats, provisioning.BMCRecordingReasonDamaged)))
	}

	f, err := r.root.OpenFile(exchangesPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("Failed to open BMC recording exchanges %q: %w", exchangesPath, err)
	}

	r.prune(ctx, server.ID, id)

	return &session{
		root:     r.root,
		file:     f,
		dir:      dir,
		manifest: manifest,
		stats:    stats,
		now:      r.now,
	}, nil
}

// recoverExchanges continues the counts of an existing recording. A last line
// without newline is left by a crash while writing. It is cut off. A line that
// is no valid exchange is kept, so the lines after it are not lost. Both cases
// are reported as damaged.
func recoverExchanges(ctx context.Context, root *os.Root, path string) (_ provisioning.BMCRecordingStats, damaged bool, _ error) {
	stats := provisioning.BMCRecordingStats{}

	f, err := root.OpenFile(path, os.O_RDWR, 0o600)
	if errors.Is(err, fs.ErrNotExist) {
		return stats, false, nil
	}

	if err != nil {
		return stats, false, fmt.Errorf("Failed to open BMC recording exchanges %q: %w", path, err)
	}

	defer f.Close()

	// A line has no upper bound, since JSON escaping can grow a body by a
	// large factor, so a bufio.Scanner with a fixed buffer is not used.
	reader := bufio.NewReader(f)

	var complete int64

	for {
		line, err := reader.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			damaged = damaged || len(line) > 0
			break
		}

		if err != nil {
			return stats, false, fmt.Errorf("Failed to read BMC recording exchanges %q: %w", path, err)
		}

		complete += int64(len(line))

		var exchange struct {
			RequestTruncated  bool `json:"request_truncated"`
			ResponseTruncated bool `json:"response_truncated"`
		}

		err = json.Unmarshal(line, &exchange)
		if err != nil {
			damaged = true

			slog.WarnContext(ctx, "Skipping invalid line in BMC recording exchanges", slog.String("path", path), slog.Int64("offset", complete-int64(len(line))), logger.Err(err))
			continue
		}

		stats.Exchanges++

		if exchange.RequestTruncated || exchange.ResponseTruncated {
			stats.TruncatedExchanges++
		}
	}

	stats.Bytes = complete

	err = f.Truncate(complete)
	if err != nil {
		return stats, damaged, fmt.Errorf("Failed to cut partial line from BMC recording exchanges %q: %w", path, err)
	}

	return stats, damaged, nil
}

func interruptedManifest(manifest api.BMCRecordingManifest, stats provisioning.BMCRecordingStats, reason string) api.BMCRecordingManifest {
	manifest.Status = api.BMCRecordingStatusIncomplete
	manifest.IncompleteReason = reason
	manifest.Exchanges = stats.Exchanges
	manifest.Bytes = stats.Bytes
	manifest.TruncatedExchanges = stats.TruncatedExchanges

	return manifest
}

// InterruptAll continues after an error, since a recording that can not be
// marked must not keep the others from being marked.
func (r bmcRecording) InterruptAll(ctx context.Context, reason string) error {
	serverIDs, err := r.GetServerIDs(ctx)
	if err != nil {
		return err
	}

	var errs []error
	for _, serverID := range serverIDs {
		manifests, err := r.GetAll(ctx, serverID)
		if err != nil {
			errs = append(errs, err)
			continue
		}

		for _, manifest := range manifests {
			if manifest.Status != api.BMCRecordingStatusRecording {
				continue
			}

			errs = append(errs, r.interrupt(ctx, serverID, manifest, reason))
		}
	}

	return errors.Join(errs...)
}

func (r bmcRecording) interrupt(ctx context.Context, serverID int64, manifest api.BMCRecordingManifest, reason string) error {
	dir, err := recordingDir(serverID, manifest.RecordingID)
	if err != nil {
		return err
	}

	// The reason is more important than the counts.
	stats, _, err := recoverExchanges(ctx, r.root, filepath.Join(dir, exchangesFilename))
	if err != nil {
		slog.WarnContext(ctx, "Failed to count the exchanges of BMC recording", slog.String("dir", dir), logger.Err(err))
	}

	return writeManifest(r.root, dir, interruptedManifest(manifest, stats, reason))
}

// prune removes the oldest recordings of the server beyond the limit. The
// recording just opened is kept in any case.
func (r bmcRecording) prune(ctx context.Context, serverID int64, keepID string) {
	ids, err := r.GetIDs(ctx, serverID)
	if err != nil {
		slog.WarnContext(ctx, "Failed to list BMC recordings for pruning", slog.Int64("server_id", serverID), logger.Err(err))
		return
	}

	excess := len(ids) - config.BMCRecordingsPerServer
	for _, id := range ids {
		if excess <= 0 {
			break
		}

		if id == keepID {
			continue
		}

		err = r.DeleteByID(ctx, serverID, id)
		if err != nil {
			slog.WarnContext(ctx, "Failed to prune BMC recording", slog.Int64("server_id", serverID), slog.String("id", id), logger.Err(err))
		}

		excess--
	}
}

func (r bmcRecording) GetServerIDs(ctx context.Context) ([]int64, error) {
	entries, err := fs.ReadDir(r.root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("Failed to read BMC recordings: %w", err)
	}

	serverIDs := make([]int64, 0, len(entries))
	for _, entry := range entries {
		serverID, err := strconv.ParseInt(entry.Name(), 10, 64)
		if err != nil || !entry.IsDir() {
			continue
		}

		dir, err := serverDir(serverID)
		if err != nil || dir != entry.Name() {
			continue
		}

		serverIDs = append(serverIDs, serverID)
	}

	return serverIDs, nil
}

func (r bmcRecording) GetIDs(ctx context.Context, serverID int64) ([]string, error) {
	dir, err := serverDir(serverID)
	if err != nil {
		return nil, err
	}

	entries, err := fs.ReadDir(r.root.FS(), dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("Failed to read BMC recordings of server ID %d: %w", serverID, err)
	}

	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || provisioning.ValidateBMCRecordingID(entry.Name()) != nil {
			continue
		}

		ids = append(ids, entry.Name())
	}

	// The ID is a UTC time stamp, so the order by name is the order by time.
	slices.Sort(ids)

	return ids, nil
}

func (r bmcRecording) GetAll(ctx context.Context, serverID int64) ([]api.BMCRecordingManifest, error) {
	ids, err := r.GetIDs(ctx, serverID)
	if err != nil {
		return nil, err
	}

	manifests := make([]api.BMCRecordingManifest, 0, len(ids))
	for _, id := range slices.Backward(ids) {
		manifest, err := r.GetByID(ctx, serverID, id)
		if err != nil {
			// The recording can be deleted after its ID was read.
			if !file.PathExistsIn(r.root, filepath.Join(strconv.FormatInt(serverID, 10), id)) {
				continue
			}

			slog.WarnContext(ctx, "Failed to read the manifest of BMC recording", slog.Int64("server_id", serverID), slog.String("id", id), logger.Err(err))

			manifest, err = unreadableManifest(id)
			if err != nil {
				return nil, err
			}
		}

		manifests = append(manifests, *manifest)
	}

	return manifests, nil
}

// unreadableManifest stands in for a manifest that can not be read. It is never stored.
func unreadableManifest(id string) (*api.BMCRecordingManifest, error) {
	startedAt, err := provisioning.BMCRecordingStartedAt(id)
	if err != nil {
		return nil, err
	}

	return &api.BMCRecordingManifest{
		FormatVersion:    api.BMCRecordingFormatVersion,
		RecordingID:      id,
		Status:           api.BMCRecordingStatusIncomplete,
		IncompleteReason: provisioning.BMCRecordingReasonUnreadable,
		StartedAt:        startedAt,
	}, nil
}

func (r bmcRecording) GetByID(ctx context.Context, serverID int64, id string) (*api.BMCRecordingManifest, error) {
	dir, err := recordingDir(serverID, id)
	if err != nil {
		return nil, err
	}

	manifest, err := r.readManifest(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errRecordingNotFound(id)
	}

	if err != nil {
		return nil, err
	}

	return &manifest, nil
}

func (r bmcRecording) GetFile(ctx context.Context, serverID int64, manifest api.BMCRecordingManifest, filename string) (_ io.ReadCloser, size int64, _ error) {
	dir, err := recordingDir(serverID, manifest.RecordingID)
	if err != nil {
		return nil, 0, err
	}

	if filename != manifestFilename && filename != exchangesFilename {
		return nil, 0, domain.NewValidationErrf("Invalid BMC recording file %q, allowed are %q and %q", filename, manifestFilename, exchangesFilename)
	}

	if !file.PathExistsIn(r.root, dir) {
		return nil, 0, errRecordingNotFound(manifest.RecordingID)
	}

	if filename == manifestFilename {
		content, err := encodeManifest(manifest)
		if err != nil {
			return nil, 0, err
		}

		return io.NopCloser(bytes.NewReader(content)), int64(len(content)), nil
	}

	// A recording that is in progress grows while it is read. The snapshot
	// keeps the size and the content in agreement.
	exchanges, err := openSnapshot(r.root, filepath.Join(dir, filename))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, errRecordingNotFound(manifest.RecordingID)
	}

	if err != nil {
		return nil, 0, err
	}

	return exchanges, exchanges.Size(), nil
}

func (r bmcRecording) GetArchive(ctx context.Context, serverID int64, manifest api.BMCRecordingManifest, rewrite *provisioning.BMCRecordingRewrite) (_ io.ReadCloser, size int, _ error) {
	dir, err := recordingDir(serverID, manifest.RecordingID)
	if err != nil {
		return nil, 0, err
	}

	if !file.PathExistsIn(r.root, dir) {
		return nil, 0, errRecordingNotFound(manifest.RecordingID)
	}

	manifestContent, err := encodeManifest(manifest)
	if err != nil {
		return nil, 0, err
	}

	exchanges, err := openSnapshot(r.root, filepath.Join(dir, exchangesFilename))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, errRecordingNotFound(manifest.RecordingID)
	}

	if err != nil {
		return nil, 0, err
	}

	defer func() { _ = exchanges.Close() }()

	files := []io.ReadSeeker{bytes.NewReader(manifestContent), exchanges}

	// A value is only replaced in every line if it is known before the first
	// line is written. Both passes read the same snapshot of the files, so a
	// line that is appended in between is not written without being learned.
	if rewrite != nil {
		for _, source := range files {
			err = forEachLine(source, func(content string, _ string) error {
				rewrite.Learn(content)
				return nil
			})
			if err != nil {
				return nil, 0, err
			}

			_, err = source.Seek(0, io.SeekStart)
			if err != nil {
				return nil, 0, fmt.Errorf("Failed to rewind BMC recording file: %w", err)
			}
		}
	}

	// The size of a recording has no fixed limit. It is mostly bound by the
	// length of the deployment, so the archive is built in memory.
	buf := new(bytes.Buffer)
	zipWriter := zip.NewWriter(buf)

	for i, filename := range []string{manifestFilename, exchangesFilename} {
		err = addToArchive(zipWriter, filename, files[i], rewrite)
		if err != nil {
			return nil, 0, err
		}
	}

	err = zipWriter.Close()
	if err != nil {
		return nil, 0, fmt.Errorf("Failed to close zip archive: %w", err)
	}

	return io.NopCloser(buf), buf.Len(), nil
}

// snapshot is an open file that is read up to its size at the time it was
// opened. The exchanges are only appended to.
type snapshot struct {
	*io.SectionReader
	file *os.File
}

func (s *snapshot) Close() error {
	return s.file.Close()
}

func openSnapshot(root *os.Root, path string) (*snapshot, error) {
	f, err := root.Open(path)
	if err != nil {
		return nil, fmt.Errorf("Failed to open BMC recording file %q: %w", path, err)
	}

	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("Failed to get size of BMC recording file %q: %w", path, err)
	}

	return &snapshot{SectionReader: io.NewSectionReader(f, 0, info.Size()), file: f}, nil
}

func addToArchive(zipWriter *zip.Writer, filename string, source io.Reader, rewrite *provisioning.BMCRecordingRewrite) error {
	target, err := zipWriter.Create(filename)
	if err != nil {
		return fmt.Errorf("Failed to create %q in zip file: %w", filename, err)
	}

	if rewrite == nil {
		_, err = iox.SafeCopy(target, source)
		if err != nil {
			return fmt.Errorf("Failed to copy BMC recording file %q to zip archive: %w", filename, err)
		}

		return nil
	}

	return forEachLine(source, func(content string, newline string) error {
		_, err := io.WriteString(target, rewrite.Apply(content)+newline)
		if err != nil {
			return fmt.Errorf("Failed to write BMC recording file %q to zip archive: %w", filename, err)
		}

		return nil
	})
}

// forEachLine calls fn with every line without its newline. The newline is
// empty for a last line without newline.
func forEachLine(source io.Reader, fn func(content string, newline string) error) error {
	reader := bufio.NewReader(source)
	for {
		line, readErr := reader.ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return fmt.Errorf("Failed to read BMC recording file: %w", readErr)
		}

		content, newline := line, ""
		if len(line) > 0 && line[len(line)-1] == '\n' {
			content, newline = line[:len(line)-1], "\n"
		}

		if line != "" {
			err := fn(content, newline)
			if err != nil {
				return err
			}
		}

		if readErr != nil {
			return nil
		}
	}
}

func (r bmcRecording) DeleteByID(ctx context.Context, serverID int64, id string) error {
	dir, err := recordingDir(serverID, id)
	if err != nil {
		return err
	}

	err = r.root.RemoveAll(dir)
	if err != nil {
		return fmt.Errorf("Failed to delete BMC recording %q of server ID %d: %w", id, serverID, err)
	}

	return nil
}

func (r bmcRecording) DeleteAll(ctx context.Context, serverID int64) error {
	dir, err := serverDir(serverID)
	if err != nil {
		return err
	}

	err = r.root.RemoveAll(dir)
	if err != nil {
		return fmt.Errorf("Failed to delete BMC recordings of server ID %d: %w", serverID, err)
	}

	return nil
}

func (r bmcRecording) readManifest(dir string) (api.BMCRecordingManifest, error) {
	var manifest api.BMCRecordingManifest

	content, err := r.root.ReadFile(filepath.Join(dir, manifestFilename))
	if err != nil {
		return manifest, fmt.Errorf("Failed to read BMC recording manifest: %w", err)
	}

	err = json.Unmarshal(content, &manifest)
	if err != nil {
		return manifest, fmt.Errorf("Failed to parse BMC recording manifest: %w", err)
	}

	if manifest.FormatVersion > api.BMCRecordingFormatVersion {
		return manifest, fmt.Errorf("BMC recording format version %d is newer than the supported version %d", manifest.FormatVersion, api.BMCRecordingFormatVersion)
	}

	err = provisioning.ValidateBMCRecordingManifest(manifest)
	if err != nil {
		return manifest, fmt.Errorf("Invalid BMC recording manifest: %w", err)
	}

	return manifest, nil
}

func encodeManifest(manifest api.BMCRecordingManifest) ([]byte, error) {
	content, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("Failed to encode BMC recording manifest: %w", err)
	}

	return append(content, '\n'), nil
}

func writeManifest(root *os.Root, dir string, manifest api.BMCRecordingManifest) error {
	err := provisioning.ValidateBMCRecordingManifest(manifest)
	if err != nil {
		return fmt.Errorf("Invalid BMC recording manifest: %w", err)
	}

	content, err := encodeManifest(manifest)
	if err != nil {
		return err
	}

	err = file.WriteFileAtomicIn(root, filepath.Join(dir, manifestFilename), content, 0o600)
	if err != nil {
		return fmt.Errorf("Failed to write BMC recording manifest: %w", err)
	}

	return nil
}

func mediaURLs(deployment provisioning.ServerDeployment) []string {
	var urls []string
	for _, url := range []string{deployment.MediaURL, deployment.SecureBootMediaURL} {
		if url != "" {
			urls = append(urls, url)
		}
	}

	return urls
}

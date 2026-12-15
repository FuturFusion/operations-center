// Package securebootmedia generates the secure boot enrollment media, a minimal
// bootable image, that enrolls the UEFI key databases of a server, whose BMC can
// not modify them itself via Redfish API.
//
// The image holds nothing but an unsigned boot loader and the key database
// updates it enrolls. It therefore only ever boots on a server, whose secure
// boot is in setup mode, where the enrollment happens, or disabled, where it
// does nothing at all.
package securebootmedia

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lxc/incus-os/incus-osd/api/images"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/mediarecord"
	"github.com/FuturFusion/operations-center/internal/util/file"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/shared/api"
)

const partialExt = ".partial"

var mediaIDRegexp = regexp.MustCompile(`^[A-Za-z0-9_-]{12}$`)

var errCacheMiss = errors.New("Secure boot enrollment media is not cached")

// requiredTools are the external tools the generation shells out to.
var requiredTools = []string{"cert-to-efi-sig-list", "sign-efi-sig-list", "mkfs.vfat", "mcopy", "systemd-repart"}

// Media generates the secure boot enrollment media and stores it in a root.
type Media struct {
	root          *os.Root
	bootLoaderDir string

	// records tells which cluster member stores an image and until when.
	records mediarecord.Records

	runTool       func(ctx context.Context, name string, args ...string) error
	lookPath      func(name string) (string, error)
	newSigningKey func() (*rsa.PrivateKey, error)

	mu sync.Mutex

	// generating holds a channel per image being generated, which is closed as soon as it is done.
	generating map[string]chan struct{}
}

// mediaConfig is the config recorded with an image.
type mediaConfig struct {
	ImageType    api.ImageType                 `json:"image_type"`
	Architecture images.UpdateFileArchitecture `json:"architecture"`
}

var _ provisioning.SecureBootMediaPort = &Media{}

type Option func(m *Media)

// New returns the generator, storing the generated media in root and recording it in records.
func New(root *os.Root, records mediarecord.Records, opts ...Option) *Media {
	media := &Media{
		root:          root,
		bootLoaderDir: bootLoaderDir,
		records:       records,
		generating:    map[string]chan struct{}{},
		runTool:       runTool,
		lookPath:      exec.LookPath,
		newSigningKey: func() (*rsa.PrivateKey, error) {
			return rsa.GenerateKey(rand.Reader, 2048)
		},
	}

	for _, opt := range opts {
		opt(media)
	}

	return media
}

// bootLoader names the boot loader an architecture boots: the binary shipped by
// the systemd-boot-efi package and the removable media boot path it has to be
// installed as.
type bootLoader struct {
	binary   string
	bootPath string
}

var bootLoaders = map[images.UpdateFileArchitecture]bootLoader{
	images.UpdateFileArchitecture64BitX86: {binary: "systemd-bootx64.efi", bootPath: "BOOTX64.EFI"},
	// images.UpdateFileArchitecture64BitARM: {binary: "systemd-bootaa64.efi", bootPath: "BOOTAA64.EFI"},
}

const bootLoaderDir = "/usr/lib/systemd/boot/efi"

// bootLoaderForArchitecture returns the boot loader of an architecture.
func bootLoaderForArchitecture(architecture images.UpdateFileArchitecture) (bootLoader, error) {
	loader, ok := bootLoaders[architecture]
	if !ok {
		return bootLoader{}, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Generating the secure boot enrollment media is not supported for the architecture %q", architecture).
			WithDetail("architecture", string(architecture))
	}

	return loader, nil
}

// CheckSupported reports, whether the enrollment media can be generated at all:
// the image type and the architecture are known, the boot loader is installed
// and the external tools the generation shells out to are available.
func (m *Media) CheckSupported(_ context.Context, imageType api.ImageType, architecture images.UpdateFileArchitecture) error {
	_, err := blockSizeForImageType(imageType)
	if err != nil {
		return err
	}

	loader, err := bootLoaderForArchitecture(architecture)
	if err != nil {
		return err
	}

	source := filepath.Join(m.bootLoaderDir, loader.binary)

	_, err = os.Stat(source) //nolint:forbidigo // Fixed system directory.
	if err != nil {
		if os.IsNotExist(err) {
			return errBootLoaderNotInstalled(source)
		}

		return fmt.Errorf("Failed to read the boot loader %q: %w", source, err)
	}

	for _, tool := range requiredTools {
		_, err := m.lookPath(tool)
		if err == nil {
			continue
		}

		if errors.Is(err, exec.ErrNotFound) {
			return errToolNotInstalled(tool)
		}

		return fmt.Errorf("Failed to look up %q: %w", tool, err)
	}

	return nil
}

// Generate stores the enrollment media for the certificates, unless it is stored
// already, and returns the ID addressing it.
//
// The call blocks until the image is stored. Concurrent calls for the same
// certificates generate it only once.
func (m *Media) Generate(ctx context.Context, imageType api.ImageType, architecture images.UpdateFileArchitecture, certificates provisioning.SecureBootCertificates) (string, error) {
	_, err := blockSizeForImageType(imageType)
	if err != nil {
		return "", err
	}

	loader, err := bootLoaderForArchitecture(architecture)
	if err != nil {
		return "", err
	}

	if certificates.IsEmpty() {
		return "", domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Generating the secure boot enrollment media is not possible, there are no certificates to enroll")
	}

	if certificates.PK == "" {
		return "", domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Generating the secure boot enrollment media is not possible, the platform key is missing")
	}

	id := MediaID(imageType, architecture, certificates)

	for {
		record, holder, err := m.records.Holder(ctx, id)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return "", err
		}

		// The images of the same ID differ, since each is signed by its own key, so only the recorded one is used.
		if err == nil && !holder.Local {
			// The member might only be restarting, so a deployment tries again.
			if holder.Offline {
				return "", domain.NewRetryableErr(domain.NewErrorf(domain.ErrUnavailable, "", "The secure boot enrollment media %q is stored by the cluster member %q, which is offline", id, holder.Name).
					WithHintf("Bring the cluster member back online.").
					WithDetail("id", id).
					WithDetail("member", holder.Name))
			}

			return id, m.records.Renew(ctx, *record)
		}

		_, statErr := m.root.Stat(m.filename(imageType, id))
		if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
			return "", fmt.Errorf("Failed to look for the cached secure boot enrollment media %q: %w", id, statErr)
		}

		if statErr == nil {
			if err == nil {
				return id, m.records.Renew(ctx, *record)
			}

			return id, m.records.Record(ctx, id, mediaConfig{ImageType: imageType, Architecture: architecture})
		}

		wait, release := m.acquire(id)
		if release == nil {
			// The very same image is already being generated, wait for it
			// instead of generating it a second time.
			select {
			case <-ctx.Done():
				return "", ctx.Err()

			case <-wait:
			}

			continue
		}

		err = func() error {
			defer release()

			err := m.generate(ctx, imageType, id, loader, certificates)
			if err != nil {
				return err
			}

			return m.records.Record(ctx, id, mediaConfig{ImageType: imageType, Architecture: architecture})
		}()
		if err != nil {
			return "", err
		}

		return id, nil
	}
}

// Holder returns the ID of the cluster member storing the enrollment media of an image type addressed by id.
func (m *Media) Holder(ctx context.Context, imageType api.ImageType, id string) (int64, error) {
	if !mediaIDRegexp.MatchString(id) || !imageType.IsValid() {
		return 0, errNotAvailable(id)
	}

	record, _, err := m.records.Holder(ctx, id)
	if errors.Is(err, domain.ErrNotFound) {
		return 0, errNotAvailable(id)
	}

	if err != nil {
		return 0, err
	}

	return record.MemberID, nil
}

// Open returns the already generated enrollment media of an image type
// addressed by id. An image being generated right now is waited for.
func (m *Media) Open(ctx context.Context, imageType api.ImageType, id string) (*provisioning.SecureBootMediaImage, error) {
	if !mediaIDRegexp.MatchString(id) || !imageType.IsValid() {
		return nil, errNotAvailable(id)
	}

	for {
		image, err := m.open(ctx, imageType, id)
		if err == nil {
			return image, nil
		}

		if !errors.Is(err, errCacheMiss) {
			return nil, err
		}

		wait := m.generatingNow(id)
		if wait == nil {
			return nil, errNotAvailable(id)
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()

		case <-wait:
		}
	}
}

// Prune cleans up the media stored by this member:
//   - A media with a valid record of this member is kept. Its lease is extended if it is in inUse.
//   - A media with a valid record of another member is deleted. This also applies to a media in inUse.
//   - A media in inUse without a valid record is kept and recorded for this member.
//   - A media that was never recorded is kept and recorded for this member if it was read within ttl.
//   - Any other media is deleted unless it is being generated right now.
//   - Unfinished generations older than ttl are deleted.
func (m *Media) Prune(ctx context.Context, ttl time.Duration, inUse []string) error {
	records, err := m.records.Local(ctx)
	if err != nil {
		return err
	}

	all, err := m.records.All(ctx)
	if err != nil {
		return err
	}

	// Media recorded for any member, also with an ended lease.
	recordedAnywhere := map[string]bool{}
	for _, record := range all {
		recordedAnywhere[record.Name] = true
	}

	var errs []error

	kept := map[string]bool{}
	for _, record := range records {
		switch {
		case slices.Contains(inUse, record.Name):
			err = m.records.Renew(ctx, record)
			if err != nil {
				errs = append(errs, err)
			}

		case m.records.Expired(record) && m.generatingNow(record.Name) == nil:
			err = m.records.Delete(ctx, record.Name)
			if err != nil {
				errs = append(errs, err)
			}

			continue
		}

		kept[record.Name] = true
	}

	dirEntries, err := fs.ReadDir(m.root.FS(), ".")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return errors.Join(errs...)
		}

		return errors.Join(append(errs, fmt.Errorf("Failed to read the secure boot enrollment media directory %q: %w", m.root.Name(), err))...)
	}

	for _, dirEntry := range dirEntries {
		if dirEntry.IsDir() {
			continue
		}

		filename := dirEntry.Name()

		fileInfo, err := dirEntry.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}

			errs = append(errs, err)
			continue
		}

		id, isMedia := mediaIDFromFilename(filename)

		switch {
		case strings.HasSuffix(filename, partialExt):
			if time.Since(fileInfo.ModTime()) < ttl {
				continue
			}

		case isMedia:
			if kept[id] || m.generatingNow(id) != nil {
				continue
			}

			_, holder, err := m.records.Holder(ctx, id)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				errs = append(errs, err)
				continue
			}

			// Requests go to the member in the record. A copy on any other member is never served.
			recordedForOther := err == nil && !holder.Local

			// A BMC might be reading a media in use. A new copy would differ from it.
			// A recent media that was never recorded is kept too. It may be older than the records.
			if !recordedForOther && (slices.Contains(inUse, id) || (!recordedAnywhere[id] && time.Since(fileInfo.ModTime()) < ttl)) {
				errs = append(errs, m.recordUnrecorded(ctx, id, filename))
				continue
			}

		default:
			// Not something the generator has written, leave it alone.
			continue
		}

		err = m.root.Remove(filename)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}

		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
	}

	return errors.Join(errs...)
}

// generate builds the image and stores it under the name it is addressed by.
func (m *Media) generate(ctx context.Context, imageType api.ImageType, id string, loader bootLoader, certificates provisioning.SecureBootCertificates) (err error) {
	workDir, err := os.MkdirTemp("", "operations-center-secure-boot-media-*") //nolint:forbidigo // The work dir is passed to external tools, which need absolute paths.
	if err != nil {
		return fmt.Errorf("Failed to create the working directory for the secure boot enrollment media: %w", err)
	}

	defer func() {
		err = errors.Join(err, os.RemoveAll(workDir)) //nolint:forbidigo // The work dir is passed to external tools, which need absolute paths.
	}()

	espFile, err := m.buildESP(ctx, workDir, loader, certificates)
	if err != nil {
		return err
	}

	imageFile, err := m.buildImage(ctx, workDir, imageType, id, espFile)
	if err != nil {
		return err
	}

	image, err := os.Open(imageFile) //nolint:forbidigo // The work dir is passed to external tools, which need absolute paths.
	if err != nil {
		return fmt.Errorf("Failed to open the secure boot enrollment media: %w", err)
	}

	defer func() { _ = image.Close() }()

	return m.write(imageType, id, func(w io.Writer) error {
		_, err := io.Copy(w, image)
		if err != nil {
			return fmt.Errorf("Failed to store the secure boot enrollment media: %w", err)
		}

		return nil
	})
}

// write stores the image, going through a partial file, so an interrupted
// generation never leaves a truncated image behind.
func (m *Media) write(imageType api.ImageType, id string, body func(io.Writer) error) (err error) {
	partial, partialName, err := file.CreateTempIn(m.root, ".", id+".*"+partialExt)
	if err != nil {
		return fmt.Errorf("Failed to create the partial file for the secure boot enrollment media %q: %w", id, err)
	}

	closePartial := sync.OnceValue(partial.Close)

	defer func() {
		if err == nil {
			return
		}

		err = errors.Join(err, closePartial())

		if partialName != "" {
			err = errors.Join(err, m.root.Remove(partialName))
		}
	}()

	err = body(partial)
	if err != nil {
		return err
	}

	err = closePartial()
	if err != nil {
		return fmt.Errorf("Failed to close the partial file for the secure boot enrollment media %q: %w", id, err)
	}

	err = m.root.Rename(partialName, m.filename(imageType, id))
	if err != nil {
		return fmt.Errorf("Failed to move the secure boot enrollment media %q into place: %w", id, err)
	}

	partialName = ""

	return nil
}

// open returns the stored image, or reports errCacheMiss, if it is not stored.
func (m *Media) open(ctx context.Context, imageType api.ImageType, id string) (*provisioning.SecureBootMediaImage, error) {
	imageFile, err := m.root.Open(m.filename(imageType, id))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errCacheMiss
		}

		return nil, fmt.Errorf("Failed to open the secure boot enrollment media %q: %w", id, err)
	}

	fileInfo, err := imageFile.Stat()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("Failed to stat the secure boot enrollment media %q: %w", id, err), imageFile.Close())
	}

	m.renew(ctx, id)

	return &provisioning.SecureBootMediaImage{
		Content:  imageFile,
		Filename: id + imageType.FileExt(),
		Size:     fileInfo.Size(),
		ModTime:  fileInfo.ModTime(),
	}, nil
}

// acquire either returns a channel to wait on, because another caller is
// generating the image already, or a function to release the generation with,
// because the caller has taken it over.
func (m *Media) acquire(id string) (wait <-chan struct{}, release func()) {
	m.mu.Lock()
	defer m.mu.Unlock()

	generating, ok := m.generating[id]
	if ok {
		return generating, nil
	}

	generating = make(chan struct{})
	m.generating[id] = generating

	return nil, func() {
		m.mu.Lock()
		defer m.mu.Unlock()

		delete(m.generating, id)
		close(generating)
	}
}

// generatingNow returns a channel closed as soon as the image is done being
// generated, or nil, if nobody is generating it.
func (m *Media) generatingNow(id string) <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.generating[id]
}

// recordUnrecorded records a media stored by this member if it has no valid record. A record whose lease ended is taken over.
func (m *Media) recordUnrecorded(ctx context.Context, id string, filename string) error {
	_, _, err := m.records.Holder(ctx, id)
	if err == nil || !errors.Is(err, domain.ErrNotFound) {
		return err
	}

	imageType, _ := api.ImageTypeForFileExt(filepath.Ext(filename))

	return m.records.Record(ctx, id, mediaConfig{ImageType: imageType})
}

// renew extends the lease of an image read from this member.
func (m *Media) renew(ctx context.Context, id string) {
	err := m.records.RenewLocal(ctx, id)
	if err != nil {
		slog.WarnContext(ctx, "Failed to extend the lease of the secure boot enrollment media", slog.String("id", id), logger.Err(err))
	}
}

// errNotAvailable reports the enrollment media addressed by id as not available.
func errNotAvailable(id string) error {
	return domain.NewErrorf(domain.ErrNotFound, "", "No secure boot enrollment media %q is available", id).
		WithDetail("id", id)
}

// filename returns the name of the stored image relative to the root.
func (m *Media) filename(imageType api.ImageType, id string) string {
	return id + imageType.FileExt()
}

// mediaIDFromFilename returns the ID of the image a stored file holds and
// reports, whether the file is one the generator has written at all.
func mediaIDFromFilename(filename string) (string, bool) {
	extension := filepath.Ext(filename)

	_, ok := api.ImageTypeForFileExt(extension)
	if !ok {
		return "", false
	}

	id := strings.TrimSuffix(filename, extension)
	if !mediaIDRegexp.MatchString(id) {
		return "", false
	}

	return id, true
}

// runTool executes one of the external tools the generation needs, reporting
// what it printed, so a failure names what went wrong.
func runTool(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)

	// The tools write timestamps into what they produce, so the timezone has to
	// be pinned to keep the generated image reproducible.
	cmd.Env = append(os.Environ(), "TZ=UTC")

	output, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}

	if errors.Is(err, exec.ErrNotFound) {
		return errToolNotInstalled(name)
	}

	message := strings.TrimSpace(string(output))
	if message == "" {
		return fmt.Errorf("Failed to run %q: %w", name, err)
	}

	return fmt.Errorf("Failed to run %q: %w: %s", name, err, message)
}

// errToolNotInstalled reports an external tool the generation needs as missing.
func errToolNotInstalled(name string) error {
	return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Generating the secure boot enrollment media is not supported, %q is not installed", name).
		WithDetail("tool", name)
}

// errBootLoaderNotInstalled reports the boot loader the media boots as missing.
func errBootLoaderNotInstalled(source string) error {
	return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Generating the secure boot enrollment media is not supported, the boot loader %q is not installed, it is provided by the systemd-boot-efi package", source).
		WithDetail("boot_loader", source)
}

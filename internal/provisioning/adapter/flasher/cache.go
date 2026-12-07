package flasher

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/mediarecord"
	"github.com/FuturFusion/operations-center/internal/util/file"
	"github.com/FuturFusion/operations-center/internal/util/iox"
	"github.com/FuturFusion/operations-center/shared/api"
)

const (
	cacheImageExt       = ".img"
	cachePartialExt     = ".partial"
	cacheFreeSpaceRatio = 0.1
)

const (
	cachePublicDir  = "public"
	cachePrivateDir = "private"
)

const seedImageSizeUpperBound = 6 * 1024 * 1024 * 1024 // bytes, ~double the current size

// cacheUsageFunc reports the space situation of the file system holding the
// cache.
type cacheUsageFunc = func() (domain.UsageInformation, error)

// WithCacheUsage replaces how the seed image cache determines the space
// situation of its file system. Without it, the cache queries the file system.
func WithCacheUsage(usage func() (domain.UsageInformation, error)) Option {
	return func(f *Flasher) {
		f.cacheUsage = usage
	}
}

var errCacheMiss = errors.New("Seed image is not cached")

var cacheIDRegexp = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// imageCache stores completely generated, decompressed seed images as files.
type imageCache struct {
	root *os.Root

	// records tells which cluster member stores an image of a public token seed and until when, nil if not recorded.
	records *mediarecord.Records

	// usage reports the space situation of the filesystem holding the cache.
	usage cacheUsageFunc

	// beforeAcquire is called before the generation of an image is acquired. It
	// is only set by tests, to drive the window between the cache miss and the
	// generation being acquired.
	beforeAcquire func()

	mu      sync.Mutex
	entries map[string]*cacheEntry

	// generations counts per cache prefix, how often the images have been
	// removed on request.
	generations map[string]uint64
}

// seedImageConfig is the config recorded with an image of a public token seed.
type seedImageConfig struct {
	CacheID       string `json:"cache_id"`
	FingerprintID string `json:"fingerprint_id"`
}

type cacheEntry struct {
	// generating is non nil while a caller is generating the image and is closed
	// as soon as it is done, successfully or not.
	generating chan struct{}

	// lastAccess is the time the image has been handed out for the last time.
	// It is zero for an entry, which has not been accessed since the last
	// restart, in which case the modification time of the file is used instead.
	lastAccess time.Time
}

func newImageCache(root *os.Root) *imageCache {
	cache := &imageCache{
		root:          root,
		entries:       map[string]*cacheEntry{},
		generations:   map[string]uint64{},
		beforeAcquire: func() {},
	}

	cache.usage = cache.usageInformation

	return cache
}

func (c *imageCache) usageInformation() (domain.UsageInformation, error) {
	return file.UsageInformationForPath(c.root.Name())
}

// SeedImageFingerprintID returns the ID of the image generated from fingerprint
// and the given seed configuration, without generating anything.
//
// It lets a caller name an image before it exists, so that the address an image
// is served under can be handed out while it is still being generated.
func (f *Flasher) SeedImageFingerprintID(ctx context.Context, fingerprint string, id uuid.UUID, seedConfig provisioning.TokenImageSeedConfigs) (string, error) {
	_, tarball, err := f.seedTarball(ctx, id, seedConfig)
	if err != nil {
		return "", err
	}

	return seedImageFingerprintID(fingerprint, tarball), nil
}

// seedImageFingerprintID folds what the flasher itself seeds into every image
// into the fingerprint of the caller.
func seedImageFingerprintID(fingerprint string, tarball []byte) string {
	tarballSum := sha256.Sum256(tarball)

	return provisioning.SeedImageFingerprintID(fingerprint + "\x00" + base64.RawURLEncoding.EncodeToString(tarballSum[:]))
}

// SeedImageCacheGeneration returns the current generation of the cached images
// with a cache ID starting with cachePrefix. RemoveSeededImages starts a new
// generation.
//
// A caller reads the generation before it reads the token seed and passes it to
// GenerateSeededImage. This stops a generation on this member early, if the
// token seed changed in the meantime. It is not an access check: other members
// do not see the generation. The image revision in the cache ID and the check
// in the database decide about the access.
func (f *Flasher) SeedImageCacheGeneration(_ context.Context, cachePrefix string) uint64 {
	if f.cache == nil {
		return 0
	}

	return f.cache.generation(cachePrefix)
}

// GenerateSeededImage stores the seeded image for cacheID in the cache, unless
// it is stored already, and returns it as a seekable stream.
//
// generation is the value of SeedImageCacheGeneration read before the token
// seed. The call fails, if the images have been removed since then.
//
// public tells whether the image may be served to a request naming it, which is
// only true for an image generated for a public token seed. An image generated
// for any other token seed is kept apart, so that it can never be reached
// without the request having been authorized for it.
//
// The call blocks until the image is stored. Concurrent calls for the same
// image generate it only once. source is closed in all cases.
func (f *Flasher) GenerateSeededImage(ctx context.Context, cacheID string, generation uint64, fingerprint string, id uuid.UUID, seedConfig provisioning.TokenImageSeedConfigs, public bool, source io.ReadCloser) (_ io.ReadSeekCloser, _ provisioning.SeedImageInfo, err error) {
	// source is only consumed, if the image has to be generated.
	defer func() {
		if source != nil {
			err = errors.Join(err, source.Close())
		}
	}()

	if f.cache == nil {
		return nil, provisioning.SeedImageInfo{}, errors.New("Seed image cache is not configured")
	}

	if !cacheIDRegexp.MatchString(cacheID) {
		return nil, provisioning.SeedImageInfo{}, fmt.Errorf("Invalid seed image cache ID %q", cacheID)
	}

	// The seed tarball is deterministic for a given configuration and cheap to
	// build compared to the image, so the image can be named before it is known,
	// whether it has to be generated at all.
	offset, tarball, err := f.seedTarball(ctx, id, seedConfig)
	if err != nil {
		return nil, provisioning.SeedImageInfo{}, err
	}

	fingerprintID := seedImageFingerprintID(fingerprint, tarball)

	for {
		// A waiting caller must not generate the image again, if it has been
		// removed in the meantime.
		if f.cache.generation(cacheID) != generation {
			return nil, provisioning.SeedImageInfo{}, errSeedImageStale(fingerprintID)
		}

		image, info, err := f.cache.open(ctx, public, cacheID, fingerprintID)
		if err == nil {
			return image, info, nil
		}

		if !errors.Is(err, errCacheMiss) {
			return nil, provisioning.SeedImageInfo{}, err
		}

		wait, release := f.cache.acquire(public, cacheID, fingerprintID)
		if release == nil {
			// The very same image is already being generated, wait for it
			// instead of generating it a second time.
			select {
			case <-ctx.Done():
				return nil, provisioning.SeedImageInfo{}, ctx.Err()

			case <-wait:
			}

			continue
		}

		image, info, err = func() (io.ReadSeekCloser, provisioning.SeedImageInfo, error) {
			defer release()

			image, info, err := f.cache.open(ctx, public, cacheID, fingerprintID)
			if err == nil {
				return image, info, nil
			}

			if !errors.Is(err, errCacheMiss) {
				return nil, provisioning.SeedImageInfo{}, err
			}

			generateSource := source

			// generate takes ownership of the source and closes it.
			source = nil

			err = f.generate(ctx, public, cacheID, generation, fingerprintID, offset, tarball, generateSource)
			if err != nil {
				return nil, provisioning.SeedImageInfo{}, err
			}

			image, info, err = f.cache.open(ctx, public, cacheID, fingerprintID)
			if err != nil {
				return nil, provisioning.SeedImageInfo{}, fmt.Errorf("Failed to open the just generated cached seed image: %w", err)
			}

			return image, info, nil
		}()
		if err != nil {
			return nil, provisioning.SeedImageInfo{}, err
		}

		return image, info, nil
	}
}

// OpenSeededImage returns the generated image addressed by cacheID and
// fingerprintID as a seekable stream.
//
// It only ever hands out an image generated for a public token seed.
// An image being generated right now is waited for.
//
// A file does not prove that the token seed is still public. The caller must
// check the access in the database first.
func (f *Flasher) OpenSeededImage(ctx context.Context, cacheID string, fingerprintID string) (_ io.ReadSeekCloser, _ provisioning.SeedImageInfo, _ error) {
	if f.cache == nil {
		return nil, provisioning.SeedImageInfo{}, errors.New("Seed image cache is not configured")
	}

	if !cacheIDRegexp.MatchString(cacheID) || !cacheIDRegexp.MatchString(fingerprintID) {
		return nil, provisioning.SeedImageInfo{}, domain.NewErrorf(domain.ErrNotFound, "", "No seed image %q is available", fingerprintID).
			WithDetail("fingerprint", fingerprintID)
	}

	for {
		wait := f.cache.generating(true, cacheID, fingerprintID)

		image, info, err := f.cache.open(ctx, true, cacheID, fingerprintID)
		if err == nil {
			return image, info, nil
		}

		if !errors.Is(err, errCacheMiss) {
			return nil, provisioning.SeedImageInfo{}, err
		}

		if wait == nil {
			return nil, provisioning.SeedImageInfo{}, domain.NewErrorf(domain.ErrNotFound, "", "No seed image %q is available", fingerprintID).
				WithDetail("fingerprint", fingerprintID)
		}

		select {
		case <-ctx.Done():
			return nil, provisioning.SeedImageInfo{}, ctx.Err()

		case <-wait:
		}
	}
}

// SeededImageHolder returns the cluster member storing the image of a public
// token seed addressed by cacheID and fingerprintID. available is false if no
// member can serve the image, since none is recorded or it is offline.
//
// A record only tells where the file is. The caller must check the access in
// the database first.
func (f *Flasher) SeededImageHolder(ctx context.Context, cacheID string, fingerprintID string) (memberID int64, available bool, _ error) {
	if f.cache == nil || f.cache.records == nil {
		return 0, false, nil
	}

	record, holder, err := f.cache.records.Holder(ctx, imageBasename(cacheID, fingerprintID))
	if errors.Is(err, domain.ErrNotFound) {
		return 0, false, nil
	}

	if err != nil {
		return 0, false, err
	}

	return record.MemberID, !holder.Offline, nil
}

// RemoveSeededImages removes all cached images with a cache ID starting with
// cachePrefix.
//
// An image being generated right now is not stored.
func (f *Flasher) RemoveSeededImages(_ context.Context, cachePrefix string) error {
	if f.cache == nil {
		return nil
	}

	if len(cachePrefix) != provisioning.SeedImageCachePrefixLength || !cacheIDRegexp.MatchString(cachePrefix) {
		return fmt.Errorf("Invalid seed image cache prefix %q", cachePrefix)
	}

	return f.cache.removeByPrefix(cachePrefix)
}

// RemoveSeededImageRecords removes the records of the images of public token
// seeds with a cache ID starting with cachePrefix, so the members storing them
// prune them. It runs in the transaction changing the token seed.
func (f *Flasher) RemoveSeededImageRecords(ctx context.Context, cachePrefix string) error {
	if f.cache == nil || f.cache.records == nil {
		return nil
	}

	if len(cachePrefix) != provisioning.SeedImageCachePrefixLength || !cacheIDRegexp.MatchString(cachePrefix) {
		return fmt.Errorf("Invalid seed image cache prefix %q", cachePrefix)
	}

	return f.cache.removeRecordsByPrefix(ctx, cachePrefix)
}

// PruneCache removes cached images, which have not been accessed within ttl,
// together with leftovers of interrupted generations.
func (f *Flasher) PruneCache(ctx context.Context, ttl time.Duration) error {
	if f.cache == nil {
		return nil
	}

	return f.cache.prune(ctx, ttl)
}

// generate writes the seeded image to the cache. It closes source.
func (f *Flasher) generate(ctx context.Context, public bool, cacheID string, generation uint64, fingerprintID string, offset int64, tarball []byte, source io.ReadCloser) (err error) {
	image, err := seededImage(source, offset, tarball)
	if err != nil {
		return errors.Join(fmt.Errorf("Failed to generate seeded image: %w", err), source.Close())
	}

	// Closing the generated image also closes source.
	defer func() {
		err = errors.Join(err, image.Close())
	}()

	err = f.cache.checkFreeSpace(seedImageSizeUpperBound)
	if err != nil {
		return err
	}

	return f.cache.write(ctx, public, cacheID, generation, fingerprintID, image)
}

// acquire either returns a channel to wait on, because another caller is
// generating the image already, or a function to release the generation with,
// because the caller has taken it over.
func (c *imageCache) acquire(public bool, cacheID string, fingerprintID string) (wait <-chan struct{}, release func()) {
	c.beforeAcquire()

	key := cacheKey(public, cacheID, fingerprintID)

	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[key]
	if !ok {
		entry = &cacheEntry{}
		c.entries[key] = entry
	}

	if entry.generating != nil {
		return entry.generating, nil
	}

	generating := make(chan struct{})
	entry.generating = generating

	return nil, func() {
		c.mu.Lock()
		defer c.mu.Unlock()

		entry.generating = nil
		close(generating)
	}
}

// generation returns the current generation of the images of the token seed,
// that id belongs to. id is a cache ID or a cache prefix.
func (c *imageCache) generation(id string) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.generations[cachePrefix(id)]
}

func cachePrefix(id string) string {
	if len(id) <= provisioning.SeedImageCachePrefixLength {
		return id
	}

	return id[:provisioning.SeedImageCachePrefixLength]
}

func errSeedImageStale(fingerprintID string) error {
	return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "The token seed of seed image %q has been changed while the image was requested", fingerprintID).
		WithHintf("Request the image again.").
		WithDetail("fingerprint", fingerprintID)
}

// generating returns a channel closed as soon as the image is done being
// generated, or nil, if nobody is generating it. Unlike acquire it only reports
// what is going on and never takes the generation over.
func (c *imageCache) generating(public bool, cacheID string, fingerprintID string) <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[cacheKey(public, cacheID, fingerprintID)]
	if !ok {
		return nil
	}

	return entry.generating
}

// open returns the cached image, or reports errCacheMiss, if it is not stored.
func (c *imageCache) open(ctx context.Context, public bool, cacheID string, fingerprintID string) (_ io.ReadSeekCloser, _ provisioning.SeedImageInfo, _ error) {
	imageFile, err := c.root.Open(c.imageFilename(public, cacheID, fingerprintID))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, provisioning.SeedImageInfo{}, errCacheMiss
		}

		return nil, provisioning.SeedImageInfo{}, fmt.Errorf("Failed to open cached seed image %q: %w", fingerprintID, err)
	}

	fileInfo, err := imageFile.Stat()
	if err != nil {
		return nil, provisioning.SeedImageInfo{}, errors.Join(fmt.Errorf("Failed to stat cached seed image %q: %w", fingerprintID, err), imageFile.Close())
	}

	err = c.used(ctx, public, cacheID, fingerprintID)
	if err != nil {
		return nil, provisioning.SeedImageInfo{}, errors.Join(err, imageFile.Close())
	}

	return imageFile, provisioning.SeedImageInfo{
		Size:    fileInfo.Size(),
		ModTime: fileInfo.ModTime(),
	}, nil
}

// write stores the image under the name it is addressed by.
func (c *imageCache) write(ctx context.Context, public bool, cacheID string, generation uint64, fingerprintID string, image io.Reader) (err error) {
	dir := c.namespaceDir(public)

	err = c.root.MkdirAll(dir, 0o700)
	if err != nil {
		return fmt.Errorf("Failed to create seed image cache directory %q: %w", dir, err)
	}

	partial, partialName, err := file.CreateTempIn(c.root, dir, imageBasename(cacheID, fingerprintID)+".*"+cachePartialExt)
	if err != nil {
		return fmt.Errorf("Failed to create partial file for cached seed image %q: %w", fingerprintID, err)
	}

	closePartial := sync.OnceValue(partial.Close)

	defer func() {
		if err == nil {
			return
		}

		err = errors.Join(err, closePartial())

		if partialName != "" {
			err = errors.Join(err, c.root.Remove(partialName))
		}
	}()

	_, err = iox.SafeCopy(partial, newContextReader(ctx, image))
	if err != nil {
		return fmt.Errorf("Failed to write cached seed image %q: %w", fingerprintID, err)
	}

	err = closePartial()
	if err != nil {
		return fmt.Errorf("Failed to close partial file for cached seed image %q: %w", fingerprintID, err)
	}

	err = c.moveIntoPlace(partialName, public, cacheID, generation, fingerprintID)
	if err != nil {
		return err
	}

	partialName = ""

	return c.used(ctx, public, cacheID, fingerprintID)
}

// used records, that a cached image has been handed out or stored. An image of a
// public token seed is recorded as stored by this member, which takes it over
// from a member, whose lease ended or which is gone.
func (c *imageCache) used(ctx context.Context, public bool, cacheID string, fingerprintID string) error {
	if !public || c.records == nil {
		c.touch(cacheKey(public, cacheID, fingerprintID))
		return nil
	}

	name := imageBasename(cacheID, fingerprintID)

	record, holder, err := c.records.Holder(ctx, name)
	if err == nil && holder.Local {
		return c.records.Renew(ctx, *record)
	}

	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}

	return c.records.Record(ctx, name, seedImageConfig{CacheID: cacheID, FingerprintID: fingerprintID})
}

// moveIntoPlace makes the generated image available, unless the images have
// been removed since the caller has read generation.
func (c *imageCache) moveIntoPlace(partialName string, public bool, cacheID string, generation uint64, fingerprintID string) error {
	// The lock is shared with removeByPrefix. Either the image is in place
	// before the removal and gets removed, or it is rejected here.
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.generations[cachePrefix(cacheID)] != generation {
		return errSeedImageStale(fingerprintID)
	}

	err := c.root.Rename(partialName, c.imageFilename(public, cacheID, fingerprintID))
	if err != nil {
		return fmt.Errorf("Failed to move cached seed image %q into place: %w", fingerprintID, err)
	}

	return nil
}

// removeByPrefix removes the cached images with a name starting with prefix
// from all namespaces and starts a new generation for prefix.
func (c *imageCache) removeByPrefix(prefix string) error {
	// The lock is held all the way, see moveIntoPlace.
	c.mu.Lock()
	defer c.mu.Unlock()

	c.generations[prefix]++

	var errs []error

	for _, namespace := range []string{cachePublicDir, cachePrivateDir} {
		for key, entry := range c.entries {
			// The entry of an image being generated is still in use.
			if !strings.HasPrefix(key, namespace+"/"+prefix) || entry.generating != nil {
				continue
			}

			delete(c.entries, key)
		}

		dirEntries, err := fs.ReadDir(c.root.FS(), namespace)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}

			errs = append(errs, fmt.Errorf("Failed to read seed image cache directory %q: %w", namespace, err))
			continue
		}

		for _, dirEntry := range dirEntries {
			filename := dirEntry.Name()

			if dirEntry.IsDir() || !strings.HasPrefix(filename, prefix) || !strings.HasSuffix(filename, cacheImageExt) {
				continue
			}

			err = c.root.Remove(filepath.Join(namespace, filename))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, fmt.Errorf("Failed to remove cached seed image %q: %w", filename, err))
			}
		}
	}

	return errors.Join(errs...)
}

// removeRecordsByPrefix removes the records of the images with a cache ID starting with prefix.
func (c *imageCache) removeRecordsByPrefix(ctx context.Context, prefix string) error {
	records, err := c.records.All(ctx)
	if err != nil {
		return err
	}

	var errs []error
	for _, record := range records {
		var config seedImageConfig

		err := json.Unmarshal(record.Config, &config)
		if err != nil {
			errs = append(errs, fmt.Errorf("Failed to decode the config of the seed image %q: %w", record.Name, err))
			continue
		}

		if !strings.HasPrefix(config.CacheID, prefix) {
			continue
		}

		errs = append(errs, c.records.Delete(ctx, record.Name))
	}

	return errors.Join(errs...)
}

// prune removes cached images not accessed within ttl and leftovers of
// interrupted generations. The images of public token seeds are removed once
// their lease ended or they are recorded for another member, the ones not
// recorded at all like the other images.
func (c *imageCache) prune(ctx context.Context, ttl time.Duration) error {
	var errs []error

	var recorded, recordedAnywhere map[string]bool
	if c.records != nil {
		all, err := c.records.All(ctx)
		if err != nil {
			return err
		}

		// Images recorded for any member, also with an ended lease.
		recordedAnywhere = map[string]bool{}
		for _, record := range all {
			recordedAnywhere[record.Name] = true
		}

		recorded, err = c.pruneRecords(ctx)
		if err != nil {
			return err
		}
	}

	for _, namespace := range []string{cachePublicDir, cachePrivateDir} {
		err := c.pruneNamespace(ctx, namespace, ttl, recorded, recordedAnywhere)
		if err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// pruneRecords removes the records of this member, whose lease ended, and returns the names of the images still recorded for it.
func (c *imageCache) pruneRecords(ctx context.Context) (map[string]bool, error) {
	records, err := c.records.Local(ctx)
	if err != nil {
		return nil, err
	}

	var errs []error

	recorded := map[string]bool{}
	for _, record := range records {
		if c.records.Expired(record) && !c.generatingKey(cachePublicDir+"/"+record.Name) {
			errs = append(errs, c.records.Delete(ctx, record.Name))
			continue
		}

		recorded[record.Name] = true
	}

	return recorded, errors.Join(errs...)
}

func (c *imageCache) pruneNamespace(ctx context.Context, namespace string, ttl time.Duration, recorded map[string]bool, recordedAnywhere map[string]bool) error {
	dirEntries, err := fs.ReadDir(c.root.FS(), namespace)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}

		return fmt.Errorf("Failed to read seed image cache directory %q: %w", namespace, err)
	}

	var errs []error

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

		switch {
		case strings.HasSuffix(filename, cachePartialExt):
			// Partial files of a generation still in flight are younger than the
			// TTL by a wide margin.
			if time.Since(fileInfo.ModTime()) < ttl {
				continue
			}

		case strings.HasSuffix(filename, cacheImageExt) && namespace == cachePublicDir && recorded != nil:
			name := strings.TrimSuffix(filename, cacheImageExt)
			if recorded[name] || c.generatingKey(namespace+"/"+name) {
				continue
			}

			// An image, which is not recorded at all, e.g. one cached before the records existed, is kept while accessed recently.
			if !recordedAnywhere[name] {
				keep, err := c.keep(namespace+"/"+name, fileInfo.ModTime(), ttl)
				if err != nil {
					errs = append(errs, err)
					continue
				}

				if keep {
					continue
				}
			}

		case strings.HasSuffix(filename, cacheImageExt):
			key := namespace + "/" + strings.TrimSuffix(filename, cacheImageExt)

			keep, err := c.keep(key, fileInfo.ModTime(), ttl)
			if err != nil {
				errs = append(errs, err)
				continue
			}

			if keep {
				continue
			}

		default:
			// Not something the cache has written, leave it alone.
			continue
		}

		err = c.root.Remove(filepath.Join(namespace, filename))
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

// generatingKey reports whether the image of key is being generated right now.
func (c *imageCache) generatingKey(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[key]

	return ok && entry.generating != nil
}

// keep reports, whether the file of a cached image is still in use. modTime is
// the modification time of the file being considered, used as the last access
// for an entry, which has not been accessed since the last restart.
func (c *imageCache) keep(key string, modTime time.Time, ttl time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[key]
	if ok && entry.generating != nil {
		return true, nil
	}

	lastAccess := modTime
	if ok && entry.lastAccess.After(lastAccess) {
		lastAccess = entry.lastAccess
	}

	if time.Since(lastAccess) < ttl {
		return true, nil
	}

	delete(c.entries, key)

	return false, nil
}

// touch records, that a cached image has been used.
func (c *imageCache) touch(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[key]
	if !ok {
		entry = &cacheEntry{}
		c.entries[key] = entry
	}

	entry.lastAccess = time.Now()
}

// cacheKey identifies one cached image, both in the entries map and, with the
// extension appended, as the name of the file holding it.
func cacheKey(public bool, cacheID string, fingerprintID string) string {
	return cacheNamespace(public) + "/" + imageBasename(cacheID, fingerprintID)
}

// imageBasename is the name a cached image is addressed by: what was asked for,
// and what the image has been generated from.
func imageBasename(cacheID string, fingerprintID string) string {
	return cacheID + "-" + fingerprintID
}

func cacheNamespace(public bool) string {
	if public {
		return cachePublicDir
	}

	return cachePrivateDir
}

// namespaceDir returns the directory of the namespace relative to the root.
func (c *imageCache) namespaceDir(public bool) string {
	return cacheNamespace(public)
}

// imageFilename returns the name of the cached image relative to the root.
func (c *imageCache) imageFilename(public bool, cacheID string, fingerprintID string) string {
	return filepath.Join(c.namespaceDir(public), imageBasename(cacheID, fingerprintID)+cacheImageExt)
}

// checkFreeSpace reports an error, if writing requiredSize bytes would not leave
// enough free space on the filesystem holding the cache.
func (c *imageCache) checkFreeSpace(requiredSize int64) error {
	usage, err := c.usage()
	if err != nil {
		return err
	}

	if usage.TotalSpaceBytes < 1 {
		return fmt.Errorf("Seed image cache reported an invalid total space: %d", usage.TotalSpaceBytes)
	}

	if (float64(usage.AvailableSpaceBytes)-float64(requiredSize))/float64(usage.TotalSpaceBytes) < cacheFreeSpaceRatio {
		return domain.NewErrorf(domain.ErrConstraintViolation, api.ErrorReasonInsufficientStorage, "Not enough space available to cache the seeded image, %d bytes are required, %d bytes are available and %.0f%% of the total space is kept free", requiredSize, usage.AvailableSpaceBytes, cacheFreeSpaceRatio*100).
			WithHintf("Free space on the file system holding the seed image cache.").
			WithDetail("required_bytes", strconv.FormatInt(requiredSize, 10)).
			WithDetail("available_bytes", strconv.FormatUint(usage.AvailableSpaceBytes, 10))
	}

	return nil
}

// contextReader aborts a read, as soon as the context is done, so that a client
// going away does not leave a multi gigabyte copy running.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func newContextReader(ctx context.Context, r io.Reader) *contextReader {
	return &contextReader{
		ctx: ctx,
		r:   r,
	}
}

func (c *contextReader) Read(p []byte) (int, error) {
	err := c.ctx.Err()
	if err != nil {
		return 0, err
	}

	return c.r.Read(p)
}

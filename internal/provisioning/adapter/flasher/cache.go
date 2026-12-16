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
	"log/slog"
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
	"github.com/FuturFusion/operations-center/internal/util/logger"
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

	background *background

	// leaderContext returns a context that ends with the leader term. If it
	// returns false, this member can generate lost images again, but not prepare
	// images.
	leaderContext LeaderContextFunc

	// sourceTimeout is sourceStallTimeout, unless a test changes it.
	sourceTimeout time.Duration

	// beforeAcquire is called before the generation of an image is acquired. It
	// is only set by tests, to drive the window between the cache miss and the
	// generation being acquired.
	beforeAcquire func()

	mu      sync.Mutex
	entries map[string]*cacheEntry

	// generations contains the cache generation per cache prefix. It counts how
	// often the images have been removed on request.
	generations map[string]uint64
}

// seedImageConfig is the config recorded with an image of a public token seed.
type seedImageConfig struct {
	CacheID       string `json:"cache_id"`
	FingerprintID string `json:"fingerprint_id"`
}

// imageGeneration lets other callers wait for the generation of an image.
type imageGeneration struct {
	// done is closed as soon as the generation ended, successfully or not.
	done chan struct{}

	// err is set before done is closed if the image is unavailable for now. A
	// waiting caller must not generate the image itself in this case.
	err error

	// result is the result of a generation in the background. It is set before
	// done is closed.
	result error

	// resultCallers counts the callers that return result. If there is none, the
	// generation logs result. imageCache.mu protects it.
	resultCallers int
}

func (g *imageGeneration) wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return context.Cause(ctx)

	case <-g.done:
		return g.err
	}
}

type seedImage struct {
	public  bool
	cacheID string

	// generation is the cache generation, not an imageGeneration. An old value
	// prevents storing the image.
	generation uint64

	fingerprintID string
	offset        int64
	tarball       []byte
	source        provisioning.SeedImageSource
}

func (i seedImage) key() string {
	return cacheKey(i.public, i.cacheID, i.fingerprintID)
}

type cacheEntry struct {
	// generating is the current generation, nil if there is none. It can belong
	// to a request or run in the background.
	generating *imageGeneration

	// prepared is the generation in the background, nil if there is none. It is
	// either the one in generating or the one following it. If prepared is set,
	// generating is also set. This keeps the entry in the map. imageCache.mu
	// protects both fields.
	prepared *imageGeneration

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
		background:    newBackground(),
		sourceTimeout: sourceStallTimeout,
		leaderContext: func(ctx context.Context) (context.Context, context.CancelFunc, bool) {
			return ctx, func() {}, true
		},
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

// SeedImageCacheGeneration returns the current cache generation of the images
// with a cache ID starting with cachePrefix. RemoveSeededImages starts a new
// cache generation.
//
// Read the cache generation before the token seed. Pass it to
// GenerateSeededImage, PrepareSeededImage or RegenerateSeededImage. This stops
// a generation on this member early, if the token seed changed in the
// meantime. It is not an access check: other members do not see the cache
// generation. The image revision in the cache ID and the check in the database
// decide about the access.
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
// seed. The call fails if the images have been removed since then.
//
// public tells whether the image may be served to a request naming it, which is
// only true for an image generated for a public token seed. An image generated
// for any other token seed is kept apart, so that it can never be reached
// without the request having been authorized for it.
//
// The call blocks until the image is stored. Concurrent calls for the same
// image generate it only once. source is only opened if the image has to be
// generated. The generation ends with ctx or on shutdown.
func (f *Flasher) GenerateSeededImage(ctx context.Context, cacheID string, generation uint64, fingerprint string, id uuid.UUID, seedConfig provisioning.TokenImageSeedConfigs, public bool, source provisioning.SeedImageSource) (io.ReadSeekCloser, provisioning.SeedImageInfo, error) {
	image, err := f.newSeedImage(ctx, cacheID, generation, fingerprint, id, seedConfig, public, source)
	if err != nil {
		return nil, provisioning.SeedImageInfo{}, err
	}

	return f.openOrGenerate(ctx, image)
}

func (f *Flasher) openOrGenerate(ctx context.Context, image seedImage) (io.ReadSeekCloser, provisioning.SeedImageInfo, error) {
	for {
		// A waiting caller must not generate the image again, if it has been
		// removed in the meantime.
		content, info, err := f.openCurrent(ctx, image)
		if !errors.Is(err, errCacheMiss) {
			return content, info, err
		}

		err = f.cache.storedByOther(ctx, image)
		if err != nil {
			return nil, provisioning.SeedImageInfo{}, err
		}

		other, release := f.cache.acquire(image.key())
		if release != nil {
			return f.generateForRequest(ctx, image, release)
		}

		// The very same image is already being generated, wait for it
		// instead of generating it a second time.
		err = other.wait(ctx)
		if err != nil {
			return nil, provisioning.SeedImageInfo{}, err
		}
	}
}

// PrepareSeededImage starts the generation of the seeded image for cacheID in
// the background. It takes the same arguments as GenerateSeededImage.
//
// It returns the ID of the image once the image is stored or its generation in
// the background is registered. From then on, OpenSeededImage waits for the
// image. This does not mean that the generation succeeds.
//
// If the image is stored or already being prepared, source is not opened. If a
// request already generates the image, the generation in the background waits
// for the request. It only opens source if the image is still missing.
// Otherwise, the call checks the free space and opens source before it returns.
// If a request starts during this step, the generation in the background might
// open source again.
//
// The call returns the errors of these steps. Later errors are logged. The end
// of the leader term or a shutdown cancels the generation. The end of ctx does
// not cancel it.
func (f *Flasher) PrepareSeededImage(ctx context.Context, cacheID string, generation uint64, fingerprint string, id uuid.UUID, seedConfig provisioning.TokenImageSeedConfigs, public bool, source provisioning.SeedImageSource) (string, error) {
	image, err := f.newSeedImage(ctx, cacheID, generation, fingerprint, id, seedConfig, public, source)
	if err != nil {
		return "", err
	}

	_, err = f.prepare(ctx, image, f.leaderWork, 0)
	if err != nil {
		return "", err
	}

	return image.fingerprintID, nil
}

// RegenerateSeededImage generates a lost image again and returns it. It takes
// the same arguments as GenerateSeededImage.
//
// The end of ctx only ends the wait of this call. It does not cancel the
// generation in the background, so a later request can find the image. If this
// generation fails, the call returns the error and does not generate the image
// itself. If a request already generates the image, the generation in the
// background waits for it and takes over if the image is still missing.
//
// Every member can generate a lost image again. If the member runs the leader
// task when the work starts, the end of the term cancels the work. Otherwise,
// only a shutdown cancels it. This also applies to a new leader that has not
// started the task yet.
func (f *Flasher) RegenerateSeededImage(ctx context.Context, cacheID string, generation uint64, fingerprint string, id uuid.UUID, seedConfig provisioning.TokenImageSeedConfigs, public bool, source provisioning.SeedImageSource) (io.ReadSeekCloser, provisioning.SeedImageInfo, error) {
	image, err := f.newSeedImage(ctx, cacheID, generation, fingerprint, id, seedConfig, public, source)
	if err != nil {
		return nil, provisioning.SeedImageInfo{}, err
	}

	prepared, err := f.prepare(ctx, image, f.memberWork, 1)
	if err != nil {
		return nil, provisioning.SeedImageInfo{}, err
	}

	if prepared != nil {
		err = f.cache.waitForResult(ctx, prepared)
		if err != nil {
			return nil, provisioning.SeedImageInfo{}, err
		}
	}

	return f.openOrGenerate(ctx, image)
}

// startWorkFunc returns the context for work, which outlives ctx, and the
// function to call at the end of the work.
type startWorkFunc func(ctx context.Context) (context.Context, func(), error)

// prepare returns the generation in the background it started or joined, nil if
// this or another online member stores the image. resultCallers is the number of callers that call
// waitForResult for the returned generation.
func (f *Flasher) prepare(ctx context.Context, image seedImage, startWork startWorkFunc, resultCallers int) (*imageGeneration, error) {
	content, _, err := f.openCurrent(ctx, image)
	if err == nil {
		return nil, content.Close()
	}

	// The requests for the image are forwarded to the member storing it.
	if errors.As(err, new(provisioning.SeedImageStoredByMemberError)) {
		return nil, nil
	}

	if !errors.Is(err, errCacheMiss) {
		return nil, domain.RetryableIfTemporary(ctx, err)
	}

	err = f.cache.storedByOther(ctx, image)
	if errors.As(err, new(provisioning.SeedImageStoredByMemberError)) {
		return nil, nil
	}

	if err != nil {
		return nil, domain.RetryableIfTemporary(ctx, err)
	}

	prepared := f.cache.preparing(image.key(), resultCallers)
	if prepared != nil {
		return prepared, nil
	}

	workCtx, workDone, err := startWork(ctx)
	if err != nil {
		return nil, err
	}

	// Until the goroutine takes over, every return and panic has to clean up.
	started := false

	defer func() {
		if !started {
			workDone()
		}
	}()

	var source *sourceReader

	previous, prepared, release := f.cache.follow(image.key(), resultCallers)
	if prepared != nil && release == nil {
		// Another caller was faster.
		return prepared, nil
	}

	if release == nil {
		// Without a request generating the image, its space is not in use yet.
		err = f.cache.checkFreeSpace(seedImageSizeUpperBound)
		if err != nil {
			return nil, err
		}

		// Open the source before registering the generation. Once it is
		// registered, other calls return the image ID without opening their own
		// source.
		source, err = openSource(ctx, workCtx, image.source, f.cache.sourceTimeout)
		if err != nil {
			// A server deployment tries again only after a retryable error.
			return nil, domain.RetryableIfTemporary(ctx, fmt.Errorf("Failed to open the source of the seeded image: %w", err))
		}

		previous, prepared, release = f.cache.acquirePrepared(image.key(), resultCallers)
		if release == nil {
			// Another caller was faster.
			source.closeUnused(ctx)

			return prepared, nil
		}

		if previous != nil {
			// Do not keep the source open without reading it.
			source.closeUnused(ctx)
			source = nil
		}
	}

	started = true

	go func() {
		var err error

		defer workDone()
		defer func() {
			returned := release(err)

			// Another member stored the image first, so its copy is used.
			if err != nil && !returned && !errors.As(err, new(provisioning.SeedImageStoredByMemberError)) {
				slog.WarnContext(workCtx, "Failed to prepare seed image", logger.Err(err), slog.String("cache_id", image.cacheID), slog.String("fingerprint", image.fingerprintID))
			}
		}()

		err = f.generatePrepared(workCtx, image, previous, source)
		if err != nil {
			return
		}

		slog.InfoContext(workCtx, "Seed image prepared", slog.String("cache_id", image.cacheID), slog.String("fingerprint", image.fingerprintID))
	}()

	return prepared, nil
}

// generatePrepared generates the image after previous ended, unless it is
// stored. previous is nil if there is none.
func (f *Flasher) generatePrepared(ctx context.Context, image seedImage, previous *imageGeneration, source *sourceReader) error {
	if previous != nil {
		// Generate the image also after an error of the previous generation.
		_ = previous.wait(ctx)

		// source is nil here, so an early return does not leave it open.
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
	}

	content, _, err := f.generateAcquired(ctx, image, source)
	if err != nil {
		return err
	}

	return content.Close()
}

func (f *Flasher) leaderWork(ctx context.Context) (context.Context, func(), error) {
	// The DB transaction of ctx might end before the work.
	term, termDone, ok := f.cache.leaderContext(logger.DetachedContext(ctx))
	if !ok {
		return nil, nil, errNotLeader
	}

	// Set errNotLeader as the cause. Otherwise, waiting requests would generate
	// the image themselves after the term ends.
	termCtx, cancel := context.WithCancelCause(context.WithoutCancel(term))
	stopCancel := context.AfterFunc(term, func() { cancel(errNotLeader) })
	endTerm := func() {
		stopCancel()
		cancel(nil)
		termDone()
	}

	workCtx, done, err := f.cache.background.start(termCtx)
	if err != nil {
		endTerm()

		return nil, nil, err
	}

	return workCtx, func() {
		endTerm()
		done()
	}, nil
}

func (f *Flasher) memberWork(ctx context.Context) (context.Context, func(), error) {
	workCtx, done, err := f.leaderWork(ctx)
	if errors.Is(err, errNotLeader) {
		// Without a leader context, only a shutdown cancels the work. This also
		// applies to a new leader that has not started the leader task yet.
		return f.cache.background.start(logger.DetachedContext(ctx))
	}

	return workCtx, done, err
}

// BeginStop cancels all generations and rejects new ones. Callers waiting for a
// generation get an error. It does not wait, see Stop.
func (f *Flasher) BeginStop(_ context.Context) error {
	if f.cache != nil {
		f.cache.background.beginStop()
	}

	return nil
}

// Stop does the same as BeginStop and waits for the generations to end, at most
// until ctx is done.
func (f *Flasher) Stop(ctx context.Context) error {
	if f.cache == nil {
		return nil
	}

	return f.cache.background.stop(ctx)
}

// newSeedImage builds the seed tarball and the ID of the image generated from
// fingerprint and the tarball.
//
// The seed tarball is deterministic for a given configuration and cheap to
// build compared to the image. So the image can be named before it is known,
// whether it has to be generated at all.
func (f *Flasher) newSeedImage(ctx context.Context, cacheID string, generation uint64, fingerprint string, id uuid.UUID, seedConfig provisioning.TokenImageSeedConfigs, public bool, source provisioning.SeedImageSource) (seedImage, error) {
	if f.cache == nil {
		return seedImage{}, errors.New("Seed image cache is not configured")
	}

	if !cacheIDRegexp.MatchString(cacheID) {
		return seedImage{}, fmt.Errorf("Invalid seed image cache ID %q", cacheID)
	}

	offset, tarball, err := f.seedTarball(ctx, id, seedConfig)
	if err != nil {
		return seedImage{}, err
	}

	return seedImage{
		public:        public,
		cacheID:       cacheID,
		generation:    generation,
		fingerprintID: seedImageFingerprintID(fingerprint, tarball),
		offset:        offset,
		tarball:       tarball,
		source:        source,
	}, nil
}

func (f *Flasher) openCurrent(ctx context.Context, image seedImage) (io.ReadSeekCloser, provisioning.SeedImageInfo, error) {
	// Do not return an image if its cache generation is old.
	if f.cache.generation(image.cacheID) != image.generation {
		return nil, provisioning.SeedImageInfo{}, errSeedImageStale(image.fingerprintID)
	}

	return f.cache.open(ctx, image.public, image.cacheID, image.fingerprintID)
}

func (f *Flasher) generateForRequest(ctx context.Context, image seedImage, release func(err error)) (_ io.ReadSeekCloser, _ provisioning.SeedImageInfo, err error) {
	workCtx, done, err := f.cache.background.start(ctx)
	if err != nil {
		release(err)
		return nil, provisioning.SeedImageInfo{}, err
	}

	// Release the generation also on a panic, the HTTP server recovers it.
	defer done()
	defer func() {
		// The end of this request must not fail the waiting callers. Opening the
		// source can report it as an unavailable member.
		if ctx.Err() != nil {
			release(nil)
			return
		}

		release(err)
	}()

	return f.generateAcquired(workCtx, image, nil)
}

// generateAcquired generates the image after the caller acquired its
// generation. If source is nil, it is only opened to generate the image. source
// is closed in all cases.
func (f *Flasher) generateAcquired(ctx context.Context, image seedImage, source *sourceReader) (_ io.ReadSeekCloser, _ provisioning.SeedImageInfo, err error) {
	if source != nil {
		// The image might have been stored in the meantime.
		defer source.closeUnused(ctx)
	}

	// Report why the generation has been canceled.
	defer func() { err = withCause(ctx, err) }()

	content, info, err := f.cache.open(ctx, image.public, image.cacheID, image.fingerprintID)
	if !errors.Is(err, errCacheMiss) {
		return content, info, err
	}

	err = f.generate(ctx, image, source)
	if err != nil {
		return nil, provisioning.SeedImageInfo{}, err
	}

	// write recorded the image already. Recording it again would bring back a
	// record removed in the meantime.
	content, info, err = f.cache.openFile(image.public, image.cacheID, image.fingerprintID)
	if err != nil {
		return nil, provisioning.SeedImageInfo{}, fmt.Errorf("Failed to open the just generated cached seed image: %w", err)
	}

	return content, info, nil
}

// OpenSeededImage returns the generated image addressed by cacheID and
// fingerprintID as a seekable stream.
//
// It only ever hands out an image generated for a public token seed.
// If the image is being generated, the call waits. If the generation ends with
// an unavailable error, the call returns that error.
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
		wait := f.cache.generating(cacheID, fingerprintID)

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

		err = wait.wait(ctx)
		if err != nil {
			return nil, provisioning.SeedImageInfo{}, err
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
// cachePrefix together with the records of this member a generation created
// since RemoveSeededImageRecords.
//
// An image being generated right now is not stored.
func (f *Flasher) RemoveSeededImages(ctx context.Context, cachePrefix string) error {
	if f.cache == nil {
		return nil
	}

	if len(cachePrefix) != provisioning.SeedImageCachePrefixLength || !cacheIDRegexp.MatchString(cachePrefix) {
		return fmt.Errorf("Invalid seed image cache prefix %q", cachePrefix)
	}

	err := f.cache.removeByPrefix(cachePrefix)
	if err != nil {
		return err
	}

	if f.cache.records == nil {
		return nil
	}

	// A generation might have recorded its image after the records had been
	// removed. A later one sees the new cache generation in write.
	return f.cache.removeLocalRecordsByPrefix(ctx, cachePrefix)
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

func (f *Flasher) generate(ctx context.Context, image seedImage, source *sourceReader) (err error) {
	if source == nil {
		source, err = openSource(ctx, ctx, image.source, f.cache.sourceTimeout)
		if err != nil {
			return fmt.Errorf("Failed to open the source of the seeded image: %w", err)
		}
	}

	defer func() {
		err = errors.Join(err, source.Close())
	}()

	content, err := seededImage(source, image.offset, image.tarball)
	if err != nil {
		return fmt.Errorf("Failed to generate seeded image: %w", err)
	}

	defer func() {
		err = errors.Join(err, content.Close())
	}()

	err = f.cache.checkFreeSpace(seedImageSizeUpperBound)
	if err != nil {
		return err
	}

	return f.cache.write(ctx, image.public, image.cacheID, image.generation, image.fingerprintID, content)
}

// acquire either returns the generation to wait for, because another caller is
// generating the image already, or a function to release the generation with
// its result, because the caller has taken it over.
func (c *imageCache) acquire(key string) (other *imageGeneration, release func(err error)) {
	c.beforeAcquire()

	c.mu.Lock()
	defer c.mu.Unlock()

	entry := c.entry(key)

	if entry.generating != nil {
		return entry.generating, nil
	}

	generating := &imageGeneration{done: make(chan struct{})}
	entry.generating = generating

	return nil, func(err error) {
		c.mu.Lock()
		defer c.mu.Unlock()

		// A waiting caller waits for the prepared generation if one follows.
		if entry.prepared == nil && errors.Is(err, domain.ErrUnavailable) {
			generating.err = err
		}

		// The prepared generation follows without a gap, so a request always
		// finds it.
		entry.generating = entry.prepared
		close(generating.done)
	}
}

// releasePreparedFunc releases a generation in the background with its result.
// It reports whether a caller returns the result.
type releasePreparedFunc func(err error) (returned bool)

// follow registers a generation in the background that follows previous, the
// one in progress. If release is nil, prepared is the generation another caller
// registered. If prepared is also nil, there is nothing to follow.
func (c *imageCache) follow(key string, resultCallers int) (previous *imageGeneration, prepared *imageGeneration, release releasePreparedFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[key]
	if !ok || entry.generating == nil {
		return nil, nil, nil
	}

	return c.joinOrRegisterPrepared(entry, resultCallers)
}

// acquirePrepared registers a generation in the background. previous is the
// generation in progress to wait for, nil if there is none. If release is nil,
// prepared is the generation another caller registered.
func (c *imageCache) acquirePrepared(key string, resultCallers int) (previous *imageGeneration, prepared *imageGeneration, release releasePreparedFunc) {
	c.beforeAcquire()

	c.mu.Lock()
	defer c.mu.Unlock()

	return c.joinOrRegisterPrepared(c.entry(key), resultCallers)
}

// The caller must hold the lock.
func (c *imageCache) joinOrRegisterPrepared(entry *cacheEntry, resultCallers int) (previous *imageGeneration, prepared *imageGeneration, release releasePreparedFunc) {
	if entry.prepared != nil {
		entry.prepared.resultCallers += resultCallers

		return nil, entry.prepared, nil
	}

	previous = entry.generating
	prepared = &imageGeneration{done: make(chan struct{}), resultCallers: resultCallers}
	entry.prepared = prepared

	if entry.generating == nil {
		entry.generating = prepared
	}

	return previous, prepared, func(err error) bool {
		c.mu.Lock()
		defer c.mu.Unlock()

		prepared.result = err

		if errors.Is(err, domain.ErrUnavailable) {
			prepared.err = err
		}

		entry.prepared = nil

		// The previous generation might still be in progress.
		if entry.generating == prepared {
			entry.generating = nil
		}

		close(prepared.done)

		return prepared.resultCallers > 0
	}
}

// preparing joins the generation in the background. It returns nil if there is
// none.
func (c *imageCache) preparing(key string, resultCallers int) *imageGeneration {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[key]
	if !ok || entry.prepared == nil {
		return nil
	}

	entry.prepared.resultCallers += resultCallers

	return entry.prepared
}

func (c *imageCache) waitForResult(ctx context.Context, prepared *imageGeneration) error {
	select {
	case <-prepared.done:
		return prepared.result

	case <-ctx.Done():
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	select {
	case <-prepared.done:
		// The generation did not log the result, since it counted this caller.
		return prepared.result

	default:
		prepared.resultCallers--

		return context.Cause(ctx)
	}
}

// The caller must hold the lock.
func (c *imageCache) entry(key string) *cacheEntry {
	entry, ok := c.entries[key]
	if !ok {
		entry = &cacheEntry{}
		c.entries[key] = entry
	}

	return entry
}

// generation returns the current cache generation of the token seed that id
// belongs to. id is a cache ID or a cache prefix.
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

// generating returns the generation of the public image to wait for, or nil if
// nobody is generating it. Unlike acquire it only reports what is going on and
// never takes the generation over.
func (c *imageCache) generating(cacheID string, fingerprintID string) *imageGeneration {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[cacheKey(true, cacheID, fingerprintID)]
	if !ok {
		return nil
	}

	return entry.generating
}

// open returns the cached image and records its use, or reports errCacheMiss,
// if it is not stored.
func (c *imageCache) open(ctx context.Context, public bool, cacheID string, fingerprintID string) (_ io.ReadSeekCloser, _ provisioning.SeedImageInfo, _ error) {
	imageFile, info, err := c.openFile(public, cacheID, fingerprintID)
	if err != nil {
		return nil, provisioning.SeedImageInfo{}, err
	}

	err = c.used(ctx, public, cacheID, fingerprintID)
	if err != nil {
		return nil, provisioning.SeedImageInfo{}, errors.Join(err, imageFile.Close())
	}

	return imageFile, info, nil
}

// openFile returns the cached image without recording its use, or reports
// errCacheMiss, if it is not stored.
func (c *imageCache) openFile(public bool, cacheID string, fingerprintID string) (_ io.ReadSeekCloser, _ provisioning.SeedImageInfo, _ error) {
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

	err = c.moveIntoPlace(ctx, partialName, public, cacheID, generation, fingerprintID)
	if err != nil {
		return err
	}

	partialName = ""

	err = c.used(ctx, public, cacheID, fingerprintID)
	if err != nil {
		return err
	}

	// RemoveSeededImages might have removed the image after it was moved into
	// place, but before it was recorded.
	if c.generation(cacheID) != generation {
		return errors.Join(errSeedImageStale(fingerprintID), c.removeLocalRecord(ctx, public, cacheID, fingerprintID))
	}

	return nil
}

// used records, that a cached image has been handed out or stored. An image of a
// public token seed is recorded as stored by this member, which takes it over
// from a member, whose lease ended or which is offline or gone.
//
// If another online member stores the image, its record is kept and the copy
// of this member is removed. The returned SeedImageStoredByMemberError names
// that member.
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

	if err == nil && !holder.Offline {
		return c.dropCopy(cacheID, fingerprintID, record.MemberID)
	}

	err = c.records.Record(ctx, name, seedImageConfig{CacheID: cacheID, FingerprintID: fingerprintID})
	if !errors.Is(err, domain.ErrConstraintViolation) {
		return err
	}

	// Another request recorded the image first.
	record, holder, holderErr := c.records.Holder(ctx, name)
	if holderErr != nil {
		return errors.Join(err, holderErr)
	}

	if holder.Local {
		return c.records.Renew(ctx, *record)
	}

	if holder.Offline {
		return err
	}

	return c.dropCopy(cacheID, fingerprintID, record.MemberID)
}

// dropCopy removes the copy of a public image, which memberID stores.
func (c *imageCache) dropCopy(cacheID string, fingerprintID string, memberID int64) error {
	c.mu.Lock()
	err := c.root.Remove(c.imageFilename(true, cacheID, fingerprintID))
	c.mu.Unlock()

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("Failed to remove the copy of seed image %q stored by another member: %w", fingerprintID, err)
	}

	return provisioning.SeedImageStoredByMemberError{MemberID: memberID}
}

// storedByOther returns a SeedImageStoredByMemberError, if another online member
// stores the public image, so it isn't generated a second time.
func (c *imageCache) storedByOther(ctx context.Context, image seedImage) error {
	if !image.public || c.records == nil {
		return nil
	}

	record, holder, err := c.records.Holder(ctx, imageBasename(image.cacheID, image.fingerprintID))
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}

	if err != nil {
		return err
	}

	if holder.Local || holder.Offline {
		return nil
	}

	return provisioning.SeedImageStoredByMemberError{MemberID: record.MemberID}
}

// moveIntoPlace makes the generated image available, unless its cache generation
// is old.
func (c *imageCache) moveIntoPlace(ctx context.Context, partialName string, public bool, cacheID string, generation uint64, fingerprintID string) error {
	// The lock is shared with removeByPrefix. Either the image is in place
	// before the removal and gets removed, or it is rejected here.
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.generations[cachePrefix(cacheID)] != generation {
		return errSeedImageStale(fingerprintID)
	}

	// The generation might have been canceled after the last read.
	err := ctx.Err()
	if err != nil {
		return fmt.Errorf("Failed to store seed image %q: %w", fingerprintID, err)
	}

	err = c.root.Rename(partialName, c.imageFilename(public, cacheID, fingerprintID))
	if err != nil {
		return fmt.Errorf("Failed to move cached seed image %q into place: %w", fingerprintID, err)
	}

	return nil
}

// removeByPrefix removes the cached images with a name starting with prefix
// from all namespaces and starts a new cache generation for prefix.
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

	return c.deleteRecordsByPrefix(ctx, records, prefix, func(seedImageConfig) (bool, error) { return true, nil })
}

// removeLocalRecordsByPrefix removes the records of this member of the images
// with a cache ID starting with prefix, which it does not store.
func (c *imageCache) removeLocalRecordsByPrefix(ctx context.Context, prefix string) error {
	records, err := c.records.Local(ctx)
	if err != nil {
		return err
	}

	// The image of a stored record has been generated after the removal.
	return c.deleteRecordsByPrefix(ctx, records, prefix, func(config seedImageConfig) (bool, error) {
		_, err := c.root.Stat(c.imageFilename(true, config.CacheID, config.FingerprintID))
		if errors.Is(err, fs.ErrNotExist) {
			return true, nil
		}

		if err != nil {
			return false, fmt.Errorf("Failed to stat cached seed image %q: %w", config.FingerprintID, err)
		}

		return false, nil
	})
}

// removeLocalRecord removes the record of a public image, if this member holds
// it.
func (c *imageCache) removeLocalRecord(ctx context.Context, public bool, cacheID string, fingerprintID string) error {
	if !public || c.records == nil {
		return nil
	}

	name := imageBasename(cacheID, fingerprintID)

	_, holder, err := c.records.Holder(ctx, name)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}

	if err != nil {
		return err
	}

	if !holder.Local {
		return nil
	}

	return c.records.Delete(ctx, name)
}

// deleteRecordsByPrefix deletes the records with a cache ID starting with
// prefix, for which removable reports true.
func (c *imageCache) deleteRecordsByPrefix(ctx context.Context, records provisioning.Medias, prefix string, removable func(config seedImageConfig) (bool, error)) error {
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

		remove, err := removable(config)
		if err != nil {
			errs = append(errs, err)
			continue
		}

		if !remove {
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

	c.entry(key).lastAccess = time.Now()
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
	// Stop a large copy before the next read if the generation was canceled.
	err := c.ctx.Err()
	if err != nil {
		return 0, err
	}

	return c.r.Read(p)
}

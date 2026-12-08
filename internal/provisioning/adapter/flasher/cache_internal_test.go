package flasher

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/mediarecord"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/mediarecord/mediarecordtest"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/internal/util/testing/fsroot"
	"github.com/FuturFusion/operations-center/shared/api"
)

const testCacheID = "abcdef012345"

var testContent = "incus-os-image"

// testFlasher returns a flasher with an enabled cache, which reports plenty of
// free space.
func testFlasher(t *testing.T) *Flasher {
	t.Helper()

	cache := newImageCache(fsroot.Open(t, t.TempDir()))
	cache.usage = func() (domain.UsageInformation, error) {
		return domain.UsageInformation{
			TotalSpaceBytes:     1 << 60,
			AvailableSpaceBytes: 1 << 60,
		}, nil
	}

	return &Flasher{
		serverURL: "https://operations-center.local:8443",
		cache:     cache,
	}
}

// absNamespaceDir returns the absolute path of the namespace directory.
func absNamespaceDir(c *imageCache, public bool) string {
	return filepath.Join(c.root.Name(), c.namespaceDir(public))
}

// absImageFilename returns the absolute path of the cached image.
func absImageFilename(c *imageCache, public bool, cacheID string, fingerprintID string) string {
	return filepath.Join(c.root.Name(), c.imageFilename(public, cacheID, fingerprintID))
}

func gzipSource(t *testing.T, content string) io.ReadCloser {
	t.Helper()

	var buf bytes.Buffer

	gzipWriter := gzip.NewWriter(&buf)

	_, err := gzipWriter.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, gzipWriter.Close())

	return io.NopCloser(bytes.NewReader(buf.Bytes()))
}

func fingerprintID(t *testing.T, flasher *Flasher, fingerprint string) string {
	t.Helper()

	id, err := flasher.SeedImageFingerprintID(context.Background(), fingerprint, uuid.Nil, provisioning.TokenImageSeedConfigs{})
	require.NoError(t, err)

	return id
}

func sourceOf(rc io.ReadCloser) provisioning.SeedImageSource {
	return func(context.Context) (io.ReadCloser, error) {
		return rc, nil
	}
}

func requireNoLeftovers(t *testing.T, flasher *Flasher, public bool) {
	t.Helper()

	entries, err := os.ReadDir(absNamespaceDir(flasher.cache, public))
	if errors.Is(err, fs.ErrNotExist) {
		return
	}

	require.NoError(t, err)
	require.Empty(t, entries)
}

func generate(t *testing.T, flasher *Flasher, fingerprint string, content string) {
	t.Helper()

	image, _, err := flasher.GenerateSeededImage(context.Background(), testCacheID, 0, fingerprint, uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(gzipSource(t, content)))
	require.NoError(t, err)
	require.NoError(t, image.Close())
}

type countingReadCloser struct {
	io.ReadCloser

	reads  atomic.Int64
	closed atomic.Int64
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	c.reads.Add(1)

	return c.ReadCloser.Read(p)
}

func (c *countingReadCloser) Close() error {
	c.closed.Add(1)

	return c.ReadCloser.Close()
}

func TestFlasher_GenerateSeededImage(t *testing.T) {
	t.Parallel()

	content := testContent

	ctx := context.Background()

	t.Run("generates the image on a cold cache and serves it from the file afterwards", func(t *testing.T) {
		t.Parallel()

		flasher := testFlasher(t)

		source := &countingReadCloser{ReadCloser: gzipSource(t, content)}

		image, info, err := flasher.GenerateSeededImage(ctx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(source))
		require.NoError(t, err)

		body, err := io.ReadAll(image)
		require.NoError(t, err)
		require.NoError(t, image.Close())

		require.Equal(t, content, string(body))
		require.Equal(t, int64(len(content)), info.Size)
		require.False(t, info.ModTime.IsZero())
		require.Equal(t, int64(1), source.closed.Load())

		require.FileExists(t, absImageFilename(flasher.cache, true, testCacheID, fingerprintID(t, flasher, "fingerprint")))

		// A second request is served from the file, the source is not opened.
		secondSource := &countingReadCloser{ReadCloser: gzipSource(t, "not used")}

		image, secondInfo, err := flasher.GenerateSeededImage(ctx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(secondSource))
		require.NoError(t, err)

		body, err = io.ReadAll(image)
		require.NoError(t, err)
		require.NoError(t, image.Close())

		require.Equal(t, content, string(body))
		require.Equal(t, int64(len(content)), secondInfo.Size)
		require.Equal(t, int64(0), secondSource.closed.Load())

		require.Equal(t, info.ModTime, secondInfo.ModTime)
	})

	t.Run("serves arbitrary byte ranges of the cached image", func(t *testing.T) {
		t.Parallel()

		flasher := testFlasher(t)

		image, info, err := flasher.GenerateSeededImage(ctx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(gzipSource(t, content)))
		require.NoError(t, err)

		defer func() { _ = image.Close() }()

		// http.ServeContent probes the size by seeking to the end, then serves
		// the requested range, and a reader that jumps back and forth over the image.
		end, err := image.Seek(0, io.SeekEnd)
		require.NoError(t, err)
		require.Equal(t, info.Size, end)

		for _, offset := range []int64{int64(len(content)) - 1, 0, 5, 2} {
			pos, err := image.Seek(offset, io.SeekStart)
			require.NoError(t, err)
			require.Equal(t, offset, pos)

			body, err := io.ReadAll(image)
			require.NoError(t, err)
			require.Equal(t, content[offset:], string(body))
		}
	})

	t.Run("keeps images of different fingerprints side by side", func(t *testing.T) {
		t.Parallel()

		flasher := testFlasher(t)

		generate(t, flasher, "old", content)
		generate(t, flasher, "new", "regenerated")

		for fingerprint, want := range map[string]string{"old": content, "new": "regenerated"} {
			image, info, err := flasher.OpenSeededImage(ctx, testCacheID, fingerprintID(t, flasher, fingerprint))
			require.NoError(t, err)

			body, err := io.ReadAll(image)
			require.NoError(t, err)
			require.NoError(t, image.Close())

			require.Equal(t, want, string(body), fingerprint)
			require.Equal(t, int64(len(want)), info.Size, fingerprint)
		}
	})

	t.Run("names the image differently, if what is seeded into it changed", func(t *testing.T) {
		t.Parallel()

		flasher := testFlasher(t)

		before := fingerprintID(t, flasher, "fingerprint")

		flasher.UpdateServerURL("https://operations-center.example:8443")

		require.NotEqual(t, before, fingerprintID(t, flasher, "fingerprint"))
	})

	t.Run("generates the image only once for concurrent requests", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			flasher := testFlasher(t)

			const concurrency = 8

			var (
				wg      sync.WaitGroup
				started atomic.Int64
			)

			release := make(chan struct{})

			sources := make([]*blockingReadCloser, concurrency)
			bodies := make([]string, concurrency)
			errs := make([]error, concurrency)

			for i := range concurrency {
				sources[i] = &blockingReadCloser{
					ReadCloser: gzipSource(t, content),
					started:    &started,
					release:    release,
				}

				wg.Add(1)

				go func() {
					defer wg.Done()

					image, _, err := flasher.GenerateSeededImage(ctx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(sources[i]))
					if err != nil {
						errs[i] = err

						return
					}

					body, err := io.ReadAll(image)
					errs[i] = errors.Join(err, image.Close())
					bodies[i] = string(body)
				}()
			}

			synctest.Wait()
			require.Equal(t, int64(1), started.Load(), "expect only one request to generate the image")

			close(release)
			wg.Wait()

			for i := range concurrency {
				require.NoError(t, errs[i])
				require.Equal(t, content, bodies[i])
			}

			require.Equal(t, int64(1), started.Load(), "expect the other requests to reuse the generated image")
		})
	})

	t.Run("serves an image, which appeared between the cache miss and the generation being acquired", func(t *testing.T) {
		t.Parallel()

		flasher := testFlasher(t)

		// The hook runs in exactly the window the request below has to survive:
		// it has seen a cache miss already, but has not acquired the generation
		// yet, and in the meantime somebody else generates the very same image.
		var generated bool

		flasher.cache.beforeAcquire = func() {
			if generated {
				return
			}

			generated = true

			generate(t, flasher, "fingerprint", content)
		}

		source := &countingReadCloser{ReadCloser: gzipSource(t, content)}

		image, info, err := flasher.GenerateSeededImage(ctx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(source))
		require.NoError(t, err)

		body, err := io.ReadAll(image)
		require.NoError(t, err)
		require.NoError(t, image.Close())

		require.Equal(t, content, string(body))
		require.Equal(t, int64(len(content)), info.Size)

		// The image is served from the file, the source is not opened.
		require.Equal(t, int64(0), source.reads.Load())
		require.Equal(t, int64(0), source.closed.Load())
	})

	t.Run("refuses to generate the image, if the space does not suffice", func(t *testing.T) {
		t.Parallel()

		flasher := testFlasher(t)
		flasher.cache.usage = func() (domain.UsageInformation, error) {
			return domain.UsageInformation{
				TotalSpaceBytes:     100,
				AvailableSpaceBytes: 1,
			}, nil
		}

		source := &countingReadCloser{ReadCloser: gzipSource(t, content)}

		_, _, err := flasher.GenerateSeededImage(ctx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(source))
		require.Error(t, err)

		errassert.DomainError(domain.ErrConstraintViolation, api.ErrorReasonInsufficientStorage)(t, err)

		require.Equal(t, int64(1), source.closed.Load())
		require.NoFileExists(t, absImageFilename(flasher.cache, true, testCacheID, fingerprintID(t, flasher, "fingerprint")))

		requireNoLeftovers(t, flasher, true)
	})

	t.Run("leaves no partial file behind, if the context is cancelled", func(t *testing.T) {
		t.Parallel()

		flasher := testFlasher(t)

		cancelledCtx, cancel := context.WithCancel(ctx)
		cancel()

		source := &countingReadCloser{ReadCloser: gzipSource(t, content)}

		_, _, err := flasher.GenerateSeededImage(cancelledCtx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(source))
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, int64(1), source.closed.Load())

		requireNoLeftovers(t, flasher, true)
	})

	t.Run("rejects a cache ID, which is not usable as a filename", func(t *testing.T) {
		t.Parallel()

		flasher := testFlasher(t)

		source := &countingReadCloser{ReadCloser: gzipSource(t, content)}

		_, _, err := flasher.GenerateSeededImage(ctx, "../../etc/passwd", 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(source))
		require.Error(t, err)
		require.Equal(t, int64(0), source.closed.Load())
	})

	t.Run("reports the cache as unavailable, if it is not configured", func(t *testing.T) {
		t.Parallel()

		flasher := &Flasher{serverURL: "https://operations-center.local:8443"}

		source := &countingReadCloser{ReadCloser: gzipSource(t, content)}

		_, _, err := flasher.GenerateSeededImage(ctx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(source))
		require.Error(t, err)
		require.Equal(t, int64(0), source.closed.Load())
	})
}

func TestFlasher_OpenSeededImage(t *testing.T) {
	t.Parallel()

	content := testContent

	ctx := context.Background()

	t.Run("serves an image generated for a public token seed", func(t *testing.T) {
		t.Parallel()

		flasher := testFlasher(t)

		generate(t, flasher, "fingerprint", content)

		image, info, err := flasher.OpenSeededImage(ctx, testCacheID, fingerprintID(t, flasher, "fingerprint"))
		require.NoError(t, err)

		body, err := io.ReadAll(image)
		require.NoError(t, err)
		require.NoError(t, image.Close())

		require.Equal(t, content, string(body))
		require.Equal(t, int64(len(content)), info.Size)
		require.False(t, info.ModTime.IsZero())
	})

	t.Run("does not serve an image generated for a token seed, which is not public", func(t *testing.T) {
		t.Parallel()

		flasher := testFlasher(t)

		image, _, err := flasher.GenerateSeededImage(ctx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, false, sourceOf(gzipSource(t, content)))
		require.NoError(t, err)
		require.NoError(t, image.Close())

		_, _, err = flasher.OpenSeededImage(ctx, testCacheID, fingerprintID(t, flasher, "fingerprint"))
		require.ErrorIs(t, err, domain.ErrNotFound)
	})

	t.Run("reports an image, which has never been generated, as not found", func(t *testing.T) {
		t.Parallel()

		flasher := testFlasher(t)

		_, _, err := flasher.OpenSeededImage(ctx, testCacheID, "0123456789ab")
		require.ErrorIs(t, err, domain.ErrNotFound)
	})

	t.Run("rejects an ID, which is not usable as a filename", func(t *testing.T) {
		t.Parallel()

		flasher := testFlasher(t)

		for _, id := range []string{"../../etc/passwd", "", "short", "way-too-long-to-be-an-id"} {
			_, _, err := flasher.OpenSeededImage(ctx, testCacheID, id)
			require.ErrorIs(t, err, domain.ErrNotFound, id)
		}
	})

	t.Run("waits for an image, which is being generated right now", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			flasher := testFlasher(t)

			var started atomic.Int64

			release := make(chan struct{})

			id := fingerprintID(t, flasher, "fingerprint")

			source := &blockingReadCloser{
				ReadCloser: gzipSource(t, content),
				started:    &started,
				release:    release,
			}

			go func() {
				image, _, err := flasher.GenerateSeededImage(ctx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(source))
				if err == nil {
					_ = image.Close()
				}
			}()

			synctest.Wait()
			require.Equal(t, int64(1), started.Load(), "the generation has started")

			opened := make(chan string, 1)

			go func() {
				image, _, err := flasher.OpenSeededImage(ctx, testCacheID, id)
				if err != nil {
					opened <- err.Error()

					return
				}

				body, err := io.ReadAll(image)
				if err != nil {
					opened <- err.Error()

					return
				}

				_ = image.Close()

				opened <- string(body)
			}()

			synctest.Wait()

			select {
			case got := <-opened:
				t.Fatalf("the image must not be served before it is generated, got %q", got)

			default:
			}

			close(release)

			require.Equal(t, content, <-opened, "the image is served after the generation completed")
		})
	})

	t.Run("reports the cache as unavailable, if it is not configured", func(t *testing.T) {
		t.Parallel()

		flasher := &Flasher{serverURL: "https://operations-center.local:8443"}

		_, _, err := flasher.OpenSeededImage(ctx, testCacheID, "0123456789ab")
		require.Error(t, err)
	})
}

func TestFlasher_PruneCache(t *testing.T) {
	t.Parallel()

	content := testContent

	ctx := context.Background()

	t.Run("keeps a recently accessed image and removes a stale one", func(t *testing.T) {
		t.Parallel()

		flasher := testFlasher(t)

		generate(t, flasher, "fingerprint", content)

		id := fingerprintID(t, flasher, "fingerprint")
		imageFile := absImageFilename(flasher.cache, true, testCacheID, id)

		require.NoError(t, flasher.PruneCache(ctx, time.Hour))
		require.FileExists(t, imageFile)

		flasher.cache.entries[cacheKey(true, testCacheID, id)].lastAccess = time.Now().Add(-2 * time.Hour)

		stale := time.Now().Add(-2 * time.Hour)
		require.NoError(t, os.Chtimes(imageFile, stale, stale))

		require.NoError(t, flasher.PruneCache(ctx, time.Hour))

		requireNoLeftovers(t, flasher, true)
		require.Empty(t, flasher.cache.entries)
	})

	t.Run("prunes the images of a token seed, which is not public, as well", func(t *testing.T) {
		t.Parallel()

		flasher := testFlasher(t)

		image, _, err := flasher.GenerateSeededImage(ctx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, false, sourceOf(gzipSource(t, content)))
		require.NoError(t, err)
		require.NoError(t, image.Close())

		id := fingerprintID(t, flasher, "fingerprint")
		imageFile := absImageFilename(flasher.cache, false, testCacheID, id)
		require.FileExists(t, imageFile)

		flasher.cache.entries[cacheKey(false, testCacheID, id)].lastAccess = time.Now().Add(-2 * time.Hour)

		stale := time.Now().Add(-2 * time.Hour)
		require.NoError(t, os.Chtimes(imageFile, stale, stale))

		require.NoError(t, flasher.PruneCache(ctx, time.Hour))
		require.NoFileExists(t, imageFile)
	})

	t.Run("removes leftovers of an interrupted generation", func(t *testing.T) {
		t.Parallel()

		flasher := testFlasher(t)

		dir := absNamespaceDir(flasher.cache, true)
		require.NoError(t, os.MkdirAll(dir, 0o700))

		partial := filepath.Join(dir, testCacheID+".123456"+cachePartialExt)
		require.NoError(t, os.WriteFile(partial, []byte(content), 0o600))

		unrelated := filepath.Join(dir, "README")
		require.NoError(t, os.WriteFile(unrelated, []byte("keep me"), 0o600))

		require.NoError(t, flasher.PruneCache(ctx, time.Hour))
		require.FileExists(t, partial)

		stale := time.Now().Add(-2 * time.Hour)
		require.NoError(t, os.Chtimes(partial, stale, stale))
		require.NoError(t, os.Chtimes(unrelated, stale, stale))

		require.NoError(t, flasher.PruneCache(ctx, time.Hour))
		require.NoFileExists(t, partial)

		require.FileExists(t, unrelated)
	})

	t.Run("does nothing, if the cache is not configured or empty", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, (&Flasher{}).PruneCache(ctx, time.Hour))
		require.NoError(t, testFlasher(t).PruneCache(ctx, time.Hour))
	})
}

func TestFlasher_RemoveSeededImages(t *testing.T) {
	const (
		cachePrefix      = "abcdef012345"
		cacheID          = cachePrefix + "variant00001"
		otherVariantID   = cachePrefix + "variant00002"
		otherTokenSeedID = "012345abcdef" + "variant00001"
	)

	content := testContent

	ctx := context.Background()

	generateImage := func(t *testing.T, flasher *Flasher, cacheID string, public bool) string {
		t.Helper()

		image, _, err := flasher.GenerateSeededImage(ctx, cacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, public, sourceOf(gzipSource(t, content)))
		require.NoError(t, err)
		require.NoError(t, image.Close())

		return absImageFilename(flasher.cache, public, cacheID, fingerprintID(t, flasher, "fingerprint"))
	}

	t.Run("removes all images of the prefix and keeps the others", func(t *testing.T) {
		flasher := testFlasher(t)

		publicImage := generateImage(t, flasher, cacheID, true)
		publicVariantImage := generateImage(t, flasher, otherVariantID, true)
		privateImage := generateImage(t, flasher, cacheID, false)
		otherImage := generateImage(t, flasher, otherTokenSeedID, true)

		err := flasher.RemoveSeededImages(ctx, cachePrefix)
		require.NoError(t, err)

		require.NoFileExists(t, publicImage)
		require.NoFileExists(t, publicVariantImage)
		require.NoFileExists(t, privateImage)
		require.FileExists(t, otherImage, "The image of another token seed is kept.")
		require.Len(t, flasher.cache.entries, 1, "Only the entry of the other token seed is left.")

		_, _, err = flasher.OpenSeededImage(ctx, cacheID, fingerprintID(t, flasher, "fingerprint"))
		require.ErrorIs(t, err, domain.ErrNotFound)
	})

	t.Run("does not store an image being generated", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			flasher := testFlasher(t)

			var started atomic.Int64

			release := make(chan struct{})

			source := &blockingReadCloser{
				ReadCloser: gzipSource(t, content),
				started:    &started,
				release:    release,
			}

			generation := flasher.SeedImageCacheGeneration(ctx, cachePrefix)

			generated := make(chan error, 1)

			go func() {
				image, _, err := flasher.GenerateSeededImage(ctx, cacheID, generation, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, false, sourceOf(source))
				if err == nil {
					err = image.Close()
				}

				generated <- err
			}()

			synctest.Wait()
			require.Equal(t, int64(1), started.Load(), "the generation has started")

			err := flasher.RemoveSeededImages(ctx, cachePrefix)
			require.NoError(t, err)

			close(release)

			require.ErrorIs(t, <-generated, domain.ErrOperationNotPermitted, "The token seed has changed since the generation has been read.")
			requireNoLeftovers(t, flasher, false)
		})
	})

	t.Run("rejects a request, which has read the generation before the removal", func(t *testing.T) {
		flasher := testFlasher(t)

		generation := flasher.SeedImageCacheGeneration(ctx, cachePrefix)

		err := flasher.RemoveSeededImages(ctx, cachePrefix)
		require.NoError(t, err)

		source := &countingReadCloser{ReadCloser: gzipSource(t, content)}

		_, _, err = flasher.GenerateSeededImage(ctx, cacheID, generation, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(source))
		require.ErrorIs(t, err, domain.ErrOperationNotPermitted)
		require.Zero(t, source.reads.Load(), "Nothing is generated for a stale request.")
		require.NoFileExists(t, absImageFilename(flasher.cache, true, cacheID, fingerprintID(t, flasher, "fingerprint")))
	})

	t.Run("serves a request, which has read the generation after the removal", func(t *testing.T) {
		flasher := testFlasher(t)

		err := flasher.RemoveSeededImages(ctx, cachePrefix)
		require.NoError(t, err)

		generation := flasher.SeedImageCacheGeneration(ctx, cachePrefix)
		require.NotEqual(t, flasher.SeedImageCacheGeneration(ctx, "012345abcdef"), generation, "The generation of another token seed is not affected.")

		image, _, err := flasher.GenerateSeededImage(ctx, cacheID, generation, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(gzipSource(t, content)))
		require.NoError(t, err)
		require.NoError(t, image.Close())
		require.FileExists(t, absImageFilename(flasher.cache, true, cacheID, fingerprintID(t, flasher, "fingerprint")))
	})

	t.Run("rejects a prefix, which is not usable as a filename", func(t *testing.T) {
		flasher := testFlasher(t)

		image := generateImage(t, flasher, cacheID, true)

		for _, prefix := range []string{"", "../", "abc/def", "*", "abcdef01234", "abcdef0123456", "abcdef01234/"} {
			err := flasher.RemoveSeededImages(ctx, prefix)
			require.Error(t, err, prefix)
		}

		require.FileExists(t, image)
	})

	t.Run("does nothing, if the cache is not configured or empty", func(t *testing.T) {
		require.NoError(t, (&Flasher{}).RemoveSeededImages(ctx, cachePrefix))
		require.NoError(t, testFlasher(t).RemoveSeededImages(ctx, cachePrefix))
	})
}

func TestImageCache_open(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("reports a cache miss for an image, which is not stored", func(t *testing.T) {
		t.Parallel()

		cache := newImageCache(fsroot.Open(t, t.TempDir()))

		_, _, err := cache.open(t.Context(), true, testCacheID, "0123456789ab")
		require.ErrorIs(t, err, errCacheMiss)
	})

	t.Run("reports the size and the generation time of the stored image", func(t *testing.T) {
		t.Parallel()

		cache := newImageCache(fsroot.Open(t, t.TempDir()))

		before := time.Now().Add(-time.Second)

		require.NoError(t, cache.write(ctx, true, testCacheID, 0, "0123456789ab", bytes.NewReader([]byte("incus-os-image"))))

		image, info, err := cache.open(t.Context(), true, testCacheID, "0123456789ab")
		require.NoError(t, err)
		require.NoError(t, image.Close())

		require.Equal(t, int64(len("incus-os-image")), info.Size)
		require.True(t, info.ModTime.After(before))
	})

	t.Run("keeps the two namespaces apart", func(t *testing.T) {
		t.Parallel()

		cache := newImageCache(fsroot.Open(t, t.TempDir()))

		require.NoError(t, cache.write(ctx, false, testCacheID, 0, "0123456789ab", bytes.NewReader([]byte("private"))))

		_, _, err := cache.open(t.Context(), true, testCacheID, "0123456789ab")
		require.ErrorIs(t, err, errCacheMiss)

		image, _, err := cache.open(t.Context(), false, testCacheID, "0123456789ab")
		require.NoError(t, err)
		require.NoError(t, image.Close())
	})
}

type blockingReadCloser struct {
	io.ReadCloser

	started *atomic.Int64
	release chan struct{}
	once    sync.Once
}

func (b *blockingReadCloser) Read(p []byte) (int, error) {
	b.once.Do(func() {
		b.started.Add(1)
		<-b.release
	})

	return b.ReadCloser.Read(p)
}

func TestImageCache_symlinkOutsideOfRoot(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		run  func(t *testing.T, cache *imageCache) error
	}{
		{
			name: "write",
			run: func(t *testing.T, cache *imageCache) error {
				t.Helper()
				return cache.write(t.Context(), true, testCacheID, cache.generation(testCacheID), "fingerprint", strings.NewReader(testContent))
			},
		},
		{
			name: "open",
			run: func(t *testing.T, cache *imageCache) error {
				t.Helper()
				_, _, err := cache.open(t.Context(), true, testCacheID, "fingerprint")
				return err
			},
		},
		{
			name: "removeByPrefix",
			run: func(t *testing.T, cache *imageCache) error {
				t.Helper()
				return cache.removeByPrefix(testCacheID)
			},
		},
		{
			name: "prune",
			run: func(t *testing.T, cache *imageCache) error {
				t.Helper()
				return cache.prune(t.Context(), 0)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			tmpDir := t.TempDir()
			outsideDir := filepath.Join(tmpDir, "outside")
			require.NoError(t, os.Mkdir(outsideDir, 0o700))
			outsideImage := filepath.Join(outsideDir, testCacheID+"-fingerprint"+cacheImageExt)
			require.NoError(t, os.WriteFile(outsideImage, []byte("outside"), 0o600))

			cacheDir := filepath.Join(tmpDir, "cache")
			require.NoError(t, os.Mkdir(cacheDir, 0o700))
			require.NoError(t, os.Symlink(outsideDir, filepath.Join(cacheDir, cachePublicDir)))

			cache := newImageCache(fsroot.Open(t, cacheDir))

			// Run test
			err := tc.run(t, cache)

			// Assert
			require.ErrorContains(t, err, "path escapes from parent", "the symlink must not be followed out of the root")

			entries, err := os.ReadDir(outsideDir)
			require.NoError(t, err)
			require.Len(t, entries, 1, "files outside of the root must not be created or removed")
			require.Equal(t, filepath.Base(outsideImage), entries[0].Name())
		})
	}
}

func TestFlasher_PrepareSeededImage(t *testing.T) {
	t.Parallel()

	const (
		cachePrefix = "abcdef012345"
		cacheID     = cachePrefix + "variant00001"
	)

	content := testContent

	ctx := context.Background()

	noSpace := func() (domain.UsageInformation, error) {
		return domain.UsageInformation{TotalSpaceBytes: 100, AvailableSpaceBytes: 1}, nil
	}

	tests := []struct {
		name    string
		cacheID string
		setup   func(t *testing.T) (*Flasher, uint64)

		assertErr  require.ErrorAssertionFunc
		wantID     func(t *testing.T, flasher *Flasher) string
		wantReads  int64
		wantClosed int64
	}{
		{
			name:    "returns the ID of a stored image without opening the source",
			cacheID: cacheID,
			setup: func(t *testing.T) (*Flasher, uint64) {
				t.Helper()

				flasher := testFlasher(t)

				image, _, err := flasher.GenerateSeededImage(ctx, cacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(gzipSource(t, content)))
				require.NoError(t, err)
				require.NoError(t, image.Close())

				return flasher, 0
			},

			assertErr: require.NoError,
			wantID: func(t *testing.T, flasher *Flasher) string {
				t.Helper()

				return fingerprintID(t, flasher, "fingerprint")
			},
			wantReads:  0,
			wantClosed: 0,
		},
		{
			name:    "returns the ID of an image being generated by a request without opening the source or checking the space",
			cacheID: cacheID,
			setup: func(t *testing.T) (*Flasher, uint64) {
				t.Helper()

				flasher := testFlasher(t)
				flasher.cache.usage = noSpace

				_, release := flasher.cache.acquire(cacheKey(true, cacheID, fingerprintID(t, flasher, "fingerprint")))
				t.Cleanup(func() {
					// End the generation following the request first.
					require.NoError(t, flasher.Stop(context.Background()))
					release(nil)
				})

				return flasher, 0
			},

			assertErr: require.NoError,
			wantID: func(t *testing.T, flasher *Flasher) string {
				t.Helper()

				return fingerprintID(t, flasher, "fingerprint")
			},
			wantReads:  0,
			wantClosed: 0,
		},
		{
			name:    "refuses to prepare the image if the space does not suffice",
			cacheID: cacheID,
			setup: func(t *testing.T) (*Flasher, uint64) {
				t.Helper()

				flasher := testFlasher(t)
				flasher.cache.usage = noSpace

				return flasher, 0
			},

			assertErr: errassert.DomainError(domain.ErrConstraintViolation, api.ErrorReasonInsufficientStorage),
			wantID: func(t *testing.T, flasher *Flasher) string {
				t.Helper()

				return ""
			},
			wantReads:  0,
			wantClosed: 0,
		},
		{
			name:    "reports a missing leader before missing space",
			cacheID: cacheID,
			setup: func(t *testing.T) (*Flasher, uint64) {
				t.Helper()

				flasher := testFlasher(t)
				flasher.cache.usage = noSpace
				newLeaderTerm(flasher).isLeader = false

				return flasher, 0
			},

			assertErr: errassert.Is(errNotLeader),
			wantID: func(t *testing.T, flasher *Flasher) string {
				t.Helper()

				return ""
			},
			wantReads:  0,
			wantClosed: 0,
		},
		{
			name:    "rejects a request, which has read the generation before the removal",
			cacheID: cacheID,
			setup: func(t *testing.T) (*Flasher, uint64) {
				t.Helper()

				flasher := testFlasher(t)

				generation := flasher.SeedImageCacheGeneration(ctx, cachePrefix)
				require.NoError(t, flasher.RemoveSeededImages(ctx, cachePrefix))

				return flasher, generation
			},

			assertErr: errassert.OperationNotPermittedError,
			wantID: func(t *testing.T, flasher *Flasher) string {
				t.Helper()

				return ""
			},
			wantReads:  0,
			wantClosed: 0,
		},
		{
			name:    "rejects a cache ID, which is not usable as a filename",
			cacheID: "../../etc/passwd",
			setup: func(t *testing.T) (*Flasher, uint64) {
				t.Helper()

				return testFlasher(t), 0
			},

			assertErr: require.Error,
			wantID: func(t *testing.T, flasher *Flasher) string {
				t.Helper()

				return ""
			},
			wantReads:  0,
			wantClosed: 0,
		},
		{
			name:    "reports the cache as unavailable, if it is not configured",
			cacheID: cacheID,
			setup: func(t *testing.T) (*Flasher, uint64) {
				t.Helper()

				return &Flasher{serverURL: "https://operations-center.local:7443"}, 0
			},

			assertErr: require.Error,
			wantID: func(t *testing.T, flasher *Flasher) string {
				t.Helper()

				return ""
			},
			wantReads:  0,
			wantClosed: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			flasher, generation := tc.setup(t)

			source := &countingReadCloser{ReadCloser: gzipSource(t, content)}

			// Run test
			id, err := flasher.PrepareSeededImage(ctx, tc.cacheID, generation, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(source))

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantID(t, flasher), id, "expect the ID of the image")
			require.Equal(t, tc.wantReads, source.reads.Load(), "expect the source not to be consumed")
			require.Equal(t, tc.wantClosed, source.closed.Load(), "expect the source not to be opened")
		})
	}
}

func TestFlasher_PrepareSeededImage_background(t *testing.T) {
	t.Parallel()

	content := testContent

	ctx := context.Background()

	prepare := func(ctx context.Context, flasher *Flasher, source provisioning.SeedImageSource) (string, error) {
		return flasher.PrepareSeededImage(ctx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, source)
	}

	open := func(ctx context.Context, flasher *Flasher, id string) (string, error) {
		image, _, err := flasher.OpenSeededImage(ctx, testCacheID, id)
		if err != nil {
			return "", err
		}

		body, err := io.ReadAll(image)

		return string(body), errors.Join(err, image.Close())
	}

	// stalledSource opens a source, which only returns from a read once ctx is
	// done, like the response body of another member.
	stalledSource := func(closed *atomic.Int64) provisioning.SeedImageSource {
		return func(ctx context.Context) (io.ReadCloser, error) {
			return &stalledReadCloser{ctx: ctx, closed: closed}, nil
		}
	}

	t.Run("the ID is not returned before a request waits for the image", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			// Setup
			flasher := testFlasher(t)
			source := sourceOf(gzipSource(t, content))
			acquire := make(chan struct{})
			flasher.cache.beforeAcquire = func() { <-acquire }

			prepared := make(chan error, 1)

			// Run test
			go func() {
				_, err := prepare(ctx, flasher, source)
				prepared <- err
			}()

			synctest.Wait()

			preparedBeforeAcquire := len(prepared)

			close(acquire)

			err := <-prepared

			synctest.Wait()

			// Assert
			require.NoError(t, err)
			require.Zero(t, preparedBeforeAcquire, "expect the ID only after the generation is registered")
		})
	})

	t.Run("a request for the image waits for the generation in the background", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			// Setup
			flasher := testFlasher(t)

			var started atomic.Int64

			release := make(chan struct{})

			source := &blockingReadCloser{
				ReadCloser: gzipSource(t, content),
				started:    &started,
				release:    release,
			}

			opened := make(chan struct{})

			var (
				body    string
				openErr error
			)

			// Run test
			id, err := prepare(ctx, flasher, sourceOf(source))

			go func() {
				defer close(opened)

				body, openErr = open(ctx, flasher, id)
			}()

			synctest.Wait()

			startedBeforeRelease := started.Load()
			bodyBeforeRelease := body

			close(release)
			<-opened

			// Assert
			require.NoError(t, err)
			require.NoError(t, openErr)
			require.Equal(t, fingerprintID(t, flasher, "fingerprint"), id, "expect the ID of the image before it is generated")
			require.Equal(t, int64(1), startedBeforeRelease, "expect the generation to run in the background")
			require.Empty(t, bodyBeforeRelease, "expect the image not to be served before it is generated")
			require.Equal(t, content, body, "expect the image to be served after the generation completed")
		})
	})

	t.Run("the generation outlives the request and its transaction and records the image", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			// Setup
			repo := &transactionRepo{Repo: mediarecordtest.NewRepo()}
			targets := memberfiles.NewTargets(func() memberfiles.Cluster { return nil })
			records := mediarecord.New(repo, targets, provisioning.MediaTypeSeedImage, time.Hour, mediarecord.WithCacheTTL(0))

			flasher := testFlasher(t)
			flasher.cache.records = &records

			var (
				sourceInTransaction bool
				sourceCtx           context.Context
			)

			release := make(chan struct{})

			source := func(ctx context.Context) (io.ReadCloser, error) {
				sourceCtx = ctx
				sourceInTransaction = transaction.IsActive(ctx)

				return &gatedReadCloser{ReadCloser: gzipSource(t, content), release: release, err: nil}, nil
			}

			requestCtx, cancel := context.WithCancel(ctx)

			requestCtx, trans := transaction.Begin(requestCtx)
			defer func() { _ = trans.Rollback() }()

			requestInTransaction := transaction.IsActive(requestCtx)

			// Run test
			id, err := prepare(requestCtx, flasher, source)

			cancel()
			synctest.Wait()

			sourceErrAfterCancel := sourceCtx.Err()

			close(release)
			synctest.Wait()

			// Do not open the image before, since this records it as well.
			memberID, available, holderErr := flasher.SeededImageHolder(ctx, testCacheID, id)
			body, openErr := open(ctx, flasher, id)

			// Assert
			require.NoError(t, err)
			require.NoError(t, holderErr)
			require.NoError(t, openErr)
			require.True(t, requestInTransaction, "expect the request to have a transaction")
			require.NoError(t, sourceErrAfterCancel, "expect reading the source not to end with the request")
			require.False(t, sourceInTransaction, "expect the source to be opened without the transaction of the request")
			require.Equal(t, []bool{false}, repo.createdInTransaction, "expect the image to be recorded without the transaction of the request")
			require.True(t, available, "expect the image to be available to the other members")
			require.Equal(t, int64(1), memberID, "expect the image to be recorded for this member")
			require.Equal(t, content, body, "expect the generation to complete after the request ended")
		})
	})

	t.Run("stop ends all generations and rejects new ones", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			// Setup
			flasher := testFlasher(t)

			var closed atomic.Int64

			opened := make(chan error, 1)
			generated := make(chan error, 1)
			rejected := &countingReadCloser{ReadCloser: gzipSource(t, content)}

			id, err := prepare(ctx, flasher, stalledSource(&closed))
			require.NoError(t, err)

			go func() {
				_, err := open(ctx, flasher, id)
				opened <- err
			}()

			go func() {
				_, _, err := flasher.GenerateSeededImage(ctx, testCacheID, 0, "other", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, stalledSource(&closed))
				generated <- err
			}()

			synctest.Wait()

			start := time.Now()

			// Run test
			beginErr := flasher.BeginStop(ctx)
			openErr := <-opened
			generateErr := <-generated
			stopErr := flasher.Stop(ctx)
			_, prepareErr := prepare(ctx, flasher, sourceOf(rejected))
			_, _, rejectedErr := flasher.GenerateSeededImage(ctx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(rejected))

			// Assert
			require.Zero(t, time.Since(start), "expect the generations to end right away, not after the timeout of the source")
			require.NoError(t, beginErr)
			require.NoError(t, stopErr)
			require.ErrorIs(t, openErr, domain.ErrUnavailable, "expect the waiting request not to generate the image again")
			require.ErrorIs(t, generateErr, domain.ErrUnavailable, "expect the generation of a request to end as well")
			require.Equal(t, int64(2), closed.Load(), "expect the sources to be closed")
			require.ErrorIs(t, prepareErr, domain.ErrUnavailable, "expect no new generation after stop")
			require.ErrorIs(t, rejectedErr, domain.ErrUnavailable, "expect no new generation of a request after stop")
			require.Zero(t, rejected.reads.Load(), "expect the rejected source not to be opened")
			require.Nil(t, flasher.cache.generating(testCacheID, id), "expect the rejected generation to be released")
			requireNoLeftovers(t, flasher, true)
		})
	})

	t.Run("stop waits at most until its context is done", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			// Setup
			flasher := testFlasher(t)
			release := make(chan struct{})

			_, err := prepare(ctx, flasher, sourceOf(&gatedReadCloser{
				ReadCloser: gzipSource(t, content),
				release:    release,
				err:        nil,
			}))
			require.NoError(t, err)

			stopCtx, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()

			// Run test
			timeoutErr := flasher.Stop(stopCtx)

			close(release)

			stopErr := flasher.Stop(ctx)

			// Assert
			require.ErrorIs(t, timeoutErr, context.DeadlineExceeded)
			require.NoError(t, stopErr, "expect stop to succeed after the generation ended")
		})
	})
}

func TestFlasher_PrepareSeededImage_failsInBackground(t *testing.T) {
	t.Parallel()

	ignoreRequest := func(*testing.T, *Flasher) func() { return func() {} }

	tests := []struct {
		name string
		// startRequest returns the function that ends the request.
		startRequest func(t *testing.T, flasher *Flasher) func()
		source       func(t *testing.T, closed *atomic.Int64) provisioning.SeedImageSource
		interrupt    func(leader *leaderTerm)

		assertOpenErr require.ErrorAssertionFunc
		wantDuration  time.Duration
		wantClosed    int64
	}{
		{
			name:         "the source is truncated",
			startRequest: ignoreRequest,
			source: func(t *testing.T, closed *atomic.Int64) provisioning.SeedImageSource {
				t.Helper()

				return sourceOf(&failingReadCloser{Reader: truncatedGzip(t), closed: closed, delay: time.Second})
			},
			interrupt: func(*leaderTerm) {},

			assertOpenErr: errassert.NotFoundError,
			wantDuration:  time.Second,
			wantClosed:    1,
		},
		{
			name:         "the source becomes unavailable",
			startRequest: ignoreRequest,
			source: func(t *testing.T, closed *atomic.Int64) provisioning.SeedImageSource {
				t.Helper()

				return func(context.Context) (io.ReadCloser, error) {
					return &failingReadCloser{
						Reader: iotest.ErrReader(domain.NewErrorf(domain.ErrUnavailable, "", "Member is offline")),
						closed: closed,
						delay:  time.Second,
					}, nil
				}
			},
			interrupt: func(*leaderTerm) {},

			assertOpenErr: errassert.Is(domain.ErrUnavailable),
			wantDuration:  time.Second,
			wantClosed:    1,
		},
		{
			name:         "the term of the leader ends",
			startRequest: ignoreRequest,
			source: func(t *testing.T, closed *atomic.Int64) provisioning.SeedImageSource {
				t.Helper()

				return func(ctx context.Context) (io.ReadCloser, error) {
					return &stalledReadCloser{ctx: ctx, closed: closed}, nil
				}
			},
			interrupt: func(leader *leaderTerm) { leader.end() },

			assertOpenErr: errassert.Is(errNotLeader),
			wantDuration:  0,
			wantClosed:    1,
		},
		{
			name:         "reading the source makes no progress",
			startRequest: ignoreRequest,
			source: func(t *testing.T, closed *atomic.Int64) provisioning.SeedImageSource {
				t.Helper()

				return func(ctx context.Context) (io.ReadCloser, error) {
					return &stalledReadCloser{ctx: ctx, closed: closed}, nil
				}
			},
			interrupt: func(*leaderTerm) {},

			assertOpenErr: errassert.Is(errSourceStalled),
			wantDuration:  sourceStallTimeout,
			wantClosed:    1,
		},
		{
			name: "opening the source after a request makes no progress",
			startRequest: func(t *testing.T, flasher *Flasher) func() {
				t.Helper()

				_, release := flasher.cache.acquire(cacheKey(true, testCacheID, fingerprintID(t, flasher, "fingerprint")))

				return func() { release(nil) }
			},
			source: func(t *testing.T, _ *atomic.Int64) provisioning.SeedImageSource {
				t.Helper()

				return func(ctx context.Context) (io.ReadCloser, error) {
					<-ctx.Done()

					return nil, ctx.Err()
				}
			},
			interrupt: func(*leaderTerm) {},

			assertOpenErr: errassert.Is(errSourceStalled),
			wantDuration:  sourceStallTimeout,
			wantClosed:    0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				// Setup
				flasher := testFlasher(t)
				leader := newLeaderTerm(flasher)
				endRequest := tc.startRequest(t, flasher)

				var closed atomic.Int64

				opened := make(chan error, 1)
				start := time.Now()

				// Run test
				id, prepareErr := flasher.PrepareSeededImage(t.Context(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, tc.source(t, &closed))

				go func() {
					_, _, err := flasher.OpenSeededImage(t.Context(), testCacheID, id)
					opened <- err
				}()

				endRequest()
				synctest.Wait()
				tc.interrupt(leader)

				openErr := <-opened
				duration := time.Since(start)

				synctest.Wait()

				// Assert
				require.NoError(t, prepareErr, "expect the failure to happen in the background")
				tc.assertOpenErr(t, openErr, "expect a waiting request to report the result")
				require.Equal(t, tc.wantDuration, duration)
				require.Equal(t, tc.wantClosed, closed.Load(), "expect an open source to be closed")
				require.Equal(t, int64(1), leader.done.Load(), "expect the work of the leader to be marked as done")
				requireNoLeftovers(t, flasher, true)
			})
		})
	}
}

func TestFlasher_GenerateSeededImage_interrupted(t *testing.T) {
	t.Parallel()

	stalledRead := func(closed *atomic.Int64) provisioning.SeedImageSource {
		return func(ctx context.Context) (io.ReadCloser, error) {
			return &stalledReadCloser{ctx: ctx, closed: closed}, nil
		}
	}

	stalledOpen := func(*atomic.Int64) provisioning.SeedImageSource {
		return func(ctx context.Context) (io.ReadCloser, error) {
			<-ctx.Done()

			return nil, ctx.Err()
		}
	}

	// A source can return a reader after its context ends.
	lateOpen := func(closed *atomic.Int64) provisioning.SeedImageSource {
		return func(ctx context.Context) (io.ReadCloser, error) {
			<-ctx.Done()

			return &stalledReadCloser{ctx: ctx, closed: closed}, nil
		}
	}

	tests := []struct {
		name      string
		source    func(closed *atomic.Int64) provisioning.SeedImageSource
		interrupt func(flasher *Flasher) error

		wantDuration time.Duration
		wantClosed   int64
	}{
		{
			name:      "reading the source makes no progress",
			source:    stalledRead,
			interrupt: func(*Flasher) error { return nil },

			wantDuration: sourceStallTimeout,
			wantClosed:   1,
		},
		{
			name:      "opening the source makes no progress",
			source:    stalledOpen,
			interrupt: func(*Flasher) error { return nil },

			wantDuration: sourceStallTimeout,
			wantClosed:   0,
		},
		{
			name:      "the source is opened after the timeout",
			source:    lateOpen,
			interrupt: func(*Flasher) error { return nil },

			wantDuration: sourceStallTimeout,
			wantClosed:   1,
		},
		{
			name:   "stop",
			source: stalledRead,
			interrupt: func(flasher *Flasher) error {
				return flasher.BeginStop(context.Background())
			},

			wantDuration: 0,
			wantClosed:   1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				// Setup
				flasher := testFlasher(t)
				id := fingerprintID(t, flasher, "fingerprint")

				var closed atomic.Int64

				generated := make(chan error, 1)
				opened := make(chan error, 1)

				start := time.Now()

				// Run test
				go func() {
					_, _, err := flasher.GenerateSeededImage(t.Context(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, tc.source(&closed))
					generated <- err
				}()

				synctest.Wait()

				go func() {
					_, _, err := flasher.OpenSeededImage(t.Context(), testCacheID, id)
					opened <- err
				}()

				synctest.Wait()

				interruptErr := tc.interrupt(flasher)
				generateErr, openErr := <-generated, <-opened
				duration := time.Since(start)
				stopErr := flasher.Stop(t.Context())

				// Assert
				require.NoError(t, interruptErr)
				require.NoError(t, stopErr)
				errassert.RetryableError(t, generateErr)
				require.ErrorIs(t, generateErr, domain.ErrUnavailable)
				require.ErrorIs(t, openErr, domain.ErrUnavailable, "expect the waiting request not to generate the image again")
				require.Equal(t, tc.wantDuration, duration)
				require.Equal(t, tc.wantClosed, closed.Load(), "expect an open source to be closed")
				require.Nil(t, flasher.cache.generating(testCacheID, id))
				requireNoLeftovers(t, flasher, true)
			})
		})
	}
}

func TestFlasher_Stop(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		// Setup
		flasher := testFlasher(t)
		release := make(chan struct{})
		source := &gatedReadCloser{ReadCloser: gzipSource(t, testContent), release: release, err: nil}
		generated := make(chan error, 1)
		rejected := &countingReadCloser{ReadCloser: gzipSource(t, testContent)}

		generateImage := func(source io.ReadCloser) error {
			_, _, err := flasher.GenerateSeededImage(context.Background(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(source))

			return err
		}

		go func() {
			generated <- generateImage(source)
		}()

		synctest.Wait()

		stopCtx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()

		// Run test
		timeoutErr := flasher.Stop(stopCtx)

		close(release)

		stopErr := flasher.Stop(t.Context())
		generateErr := <-generated
		rejectedErr := generateImage(rejected)
		uncachedErr := errors.Join((&Flasher{}).BeginStop(t.Context()), (&Flasher{}).Stop(t.Context()))

		// Assert
		require.ErrorIs(t, timeoutErr, context.DeadlineExceeded, "expect the wait for the running generation to be bounded")
		require.NoError(t, stopErr)
		require.ErrorIs(t, generateErr, domain.ErrUnavailable)
		require.ErrorIs(t, rejectedErr, domain.ErrUnavailable, "expect no new generation after stop")
		require.Zero(t, rejected.reads.Load(), "expect the rejected source not to be opened")
		require.NoError(t, uncachedErr, "expect nothing to stop without a cache")
	})
}

func TestFlasher_GenerateSeededImage_panic(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		source func(closed *atomic.Int64) provisioning.SeedImageSource

		wantClosed int64
	}{
		{
			name: "opening the source",
			source: func(*atomic.Int64) provisioning.SeedImageSource {
				return func(context.Context) (io.ReadCloser, error) { panic("boom") }
			},

			wantClosed: 0,
		},
		{
			name: "reading the source",
			source: func(closed *atomic.Int64) provisioning.SeedImageSource {
				return sourceOf(&panicReadCloser{closed: closed})
			},

			wantClosed: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var closed atomic.Int64

			flasher := testFlasher(t)

			// Run test
			require.Panics(t, func() {
				_, _, _ = flasher.GenerateSeededImage(t.Context(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, tc.source(&closed))
			})

			stopErr := flasher.Stop(t.Context())

			// Assert
			require.NoError(t, stopErr, "expect the generation to have ended")
			require.Nil(t, flasher.cache.generating(testCacheID, fingerprintID(t, flasher, "fingerprint")), "expect the generation to be released")
			require.Equal(t, tc.wantClosed, closed.Load(), "expect an open source to be closed")
		})
	}
}

type transactionRepo struct {
	*mediarecordtest.Repo

	createdInTransaction []bool
}

func (r *transactionRepo) Create(ctx context.Context, media provisioning.Media) (int64, error) {
	r.createdInTransaction = append(r.createdInTransaction, transaction.IsActive(ctx))

	return r.Repo.Create(ctx, media)
}

type stalledReadCloser struct {
	ctx    context.Context
	closed *atomic.Int64
}

func (s *stalledReadCloser) Read([]byte) (int, error) {
	<-s.ctx.Done()

	return 0, s.ctx.Err()
}

func (s *stalledReadCloser) Close() error {
	s.closed.Add(1)

	return nil
}

type panicReadCloser struct {
	closed *atomic.Int64
}

func (p *panicReadCloser) Read([]byte) (int, error) {
	panic("boom")
}

func (p *panicReadCloser) Close() error {
	p.closed.Add(1)

	return nil
}

// gatedReadCloser ignores its context. Its reads wait for release and return
// err, if it is set.
type gatedReadCloser struct {
	io.ReadCloser

	release <-chan struct{}
	err     error
}

func (g *gatedReadCloser) Read(p []byte) (int, error) {
	<-g.release

	if g.err != nil {
		return 0, g.err
	}

	return g.ReadCloser.Read(p)
}

// failingReadCloser waits for delay before the first read, so a request can wait
// for the generation.
type failingReadCloser struct {
	io.Reader

	closed *atomic.Int64
	delay  time.Duration
	once   sync.Once
}

func (f *failingReadCloser) Read(p []byte) (int, error) {
	f.once.Do(func() { time.Sleep(f.delay) })

	return f.Reader.Read(p)
}

func (f *failingReadCloser) Close() error {
	f.closed.Add(1)

	return nil
}

func truncatedGzip(t *testing.T) io.Reader {
	t.Helper()

	compressed, err := io.ReadAll(gzipSource(t, testContent))
	require.NoError(t, err)

	return bytes.NewReader(compressed[:len(compressed)-4])
}

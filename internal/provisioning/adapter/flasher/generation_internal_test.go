package flasher

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/mediarecord"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/mediarecord/mediarecordtest"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
)

func TestFlasher_GenerateSeededImage_slowSource(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		// Setup
		flasher := testFlasher(t)
		source := func(ctx context.Context) (io.ReadCloser, error) {
			return &slowReadCloser{ReadCloser: gzipSource(t, testContent), ctx: ctx, delay: sourceStallTimeout / 2}, nil
		}

		start := time.Now()

		// Run test
		image, _, err := flasher.GenerateSeededImage(t.Context(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, source)
		body := readImage(t, image)

		// Assert
		require.NoError(t, err, "expect the timeout to apply to each read")
		require.Equal(t, testContent, body)
		require.Greater(t, time.Since(start), sourceStallTimeout)
	})
}

func TestSourceReader_pauseBetweenReads(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		// Setup
		source, err := openSource(t.Context(), t.Context(), func(ctx context.Context) (io.ReadCloser, error) {
			return &slowReadCloser{ReadCloser: io.NopCloser(strings.NewReader("ab")), ctx: ctx, delay: time.Second}, nil
		}, sourceStallTimeout)
		require.NoError(t, err)

		first, second := make([]byte, 1), make([]byte, 1)

		// Run test
		_, firstErr := source.Read(first)

		time.Sleep(2 * sourceStallTimeout)

		_, secondErr := source.Read(second)
		closeErr := source.Close()

		// Assert
		require.NoError(t, firstErr)
		require.NoError(t, secondErr, "expect the timeout not to apply between two reads")
		require.NoError(t, closeErr)
		require.Equal(t, "ab", string(first)+string(second))
	})
}

func TestFlasher_GenerateSeededImage_failedRequest(t *testing.T) {
	t.Parallel()

	generateImage := func(ctx context.Context, flasher *Flasher, source provisioning.SeedImageSource) (io.ReadSeekCloser, error) {
		image, _, err := flasher.GenerateSeededImage(ctx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, source)

		return image, err
	}

	generateWaiter := func(t *testing.T, flasher *Flasher) (io.ReadSeekCloser, error) {
		t.Helper()

		return generateImage(context.Background(), flasher, sourceOf(gzipSource(t, testContent)))
	}

	openWaiter := func(t *testing.T, flasher *Flasher) (io.ReadSeekCloser, error) {
		t.Helper()

		image, _, err := flasher.OpenSeededImage(context.Background(), testCacheID, fingerprintID(t, flasher, "fingerprint"))

		return image, err
	}

	remoteOpen := func(*testing.T, <-chan struct{}) provisioning.SeedImageSource {
		return func(ctx context.Context) (io.ReadCloser, error) {
			<-ctx.Done()

			return nil, memberfiles.Unavailable(memberfiles.Member{Name: "two"}, ctx.Err())
		}
	}

	blockedRead := func(t *testing.T, release <-chan struct{}) provisioning.SeedImageSource {
		t.Helper()

		return sourceOf(&gatedReadCloser{ReadCloser: gzipSource(t, testContent), release: release, err: nil})
	}

	failedRead := func(t *testing.T, release <-chan struct{}) provisioning.SeedImageSource {
		t.Helper()

		return sourceOf(&gatedReadCloser{ReadCloser: gzipSource(t, testContent), release: release, err: boom.Error})
	}

	cancelRequest := func(cancel context.CancelFunc) { cancel() }

	tests := []struct {
		name   string
		source func(t *testing.T, release <-chan struct{}) provisioning.SeedImageSource
		wait   func(t *testing.T, flasher *Flasher) (io.ReadSeekCloser, error)
		// interrupt gets the function that cancels the request.
		interrupt func(cancelRequest context.CancelFunc)

		assertRequestErr require.ErrorAssertionFunc
		assertWaitErr    require.ErrorAssertionFunc
		wantBody         string
	}{
		{
			name:      "generating request takes over while a remote source is opened",
			source:    remoteOpen,
			wait:      generateWaiter,
			interrupt: cancelRequest,

			assertRequestErr: errassert.Is(context.Canceled),
			assertWaitErr:    require.NoError,
			wantBody:         testContent,
		},
		{
			name:      "generating request takes over while the source is read",
			source:    blockedRead,
			wait:      generateWaiter,
			interrupt: cancelRequest,

			assertRequestErr: errassert.Is(context.Canceled),
			assertWaitErr:    require.NoError,
			wantBody:         testContent,
		},
		{
			name:      "generating request takes over after a read error",
			source:    failedRead,
			wait:      generateWaiter,
			interrupt: func(context.CancelFunc) {},

			assertRequestErr: boom.ErrorIs,
			assertWaitErr:    require.NoError,
			wantBody:         testContent,
		},
		{
			name:      "opening request can regenerate the image",
			source:    remoteOpen,
			wait:      openWaiter,
			interrupt: cancelRequest,

			assertRequestErr: errassert.Is(context.Canceled),
			assertWaitErr:    errassert.NotFoundError,
			wantBody:         "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				// Setup
				flasher := testFlasher(t)
				release := make(chan struct{})

				requestCtx, cancel := context.WithCancel(context.Background())
				defer cancel()

				type result struct {
					image io.ReadSeekCloser
					err   error
				}

				requested := make(chan error, 1)
				waited := make(chan result, 1)

				// Run test
				go func() {
					_, err := generateImage(requestCtx, flasher, tc.source(t, release))
					requested <- err
				}()

				synctest.Wait()

				go func() {
					image, err := tc.wait(t, flasher)
					waited <- result{image: image, err: err}
				}()

				synctest.Wait()
				tc.interrupt(cancel)
				close(release)

				requestErr, waitResult := <-requested, <-waited
				body := readImage(t, waitResult.image)

				// Assert
				tc.assertRequestErr(t, requestErr)
				tc.assertWaitErr(t, waitResult.err, "expect the failed request not to fail a waiting request")
				require.Equal(t, tc.wantBody, body)
			})
		})
	}
}

func TestFlasher_PrepareSeededImage_alreadyPreparing(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		// Setup
		flasher := testFlasher(t)
		leader := newLeaderTerm(flasher)
		release := make(chan struct{})

		prepare := func(source provisioning.SeedImageSource) (string, error) {
			return flasher.PrepareSeededImage(context.Background(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, source)
		}

		secondOpened := 0

		// Run test
		firstID, firstErr := prepare(sourceOf(&gatedReadCloser{ReadCloser: gzipSource(t, testContent), release: release, err: nil}))

		leader.isLeader = false

		secondID, secondErr := prepare(func(context.Context) (io.ReadCloser, error) {
			secondOpened++

			return nil, boom.Error
		})

		close(release)
		synctest.Wait()

		// Assert
		require.NoError(t, firstErr)
		require.NoError(t, secondErr, "expect a preparation in progress not to need the leader")
		require.Equal(t, firstID, secondID)
		require.Zero(t, secondOpened, "expect the second call not to open its source")
	})
}

func TestFlasher_PrepareSeededImage_fasterCallerBeforeFollow(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		// Setup
		flasher := testFlasher(t)
		release := make(chan struct{})

		prepare := func(source provisioning.SeedImageSource) (string, error) {
			return flasher.PrepareSeededImage(context.Background(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, source)
		}

		var (
			fasterID  string
			fasterErr error
		)

		slowerOpened := 0

		// The faster call starts after the slower one found no preparation.
		startedSlower := false
		flasher.cache.leaderContext = func(ctx context.Context) (context.Context, context.CancelFunc, bool) {
			if !startedSlower {
				startedSlower = true

				fasterID, fasterErr = prepare(sourceOf(&gatedReadCloser{ReadCloser: gzipSource(t, testContent), release: release, err: nil}))
			}

			return ctx, func() {}, true
		}

		// Run test
		slowerID, slowerErr := prepare(func(context.Context) (io.ReadCloser, error) {
			slowerOpened++

			return nil, boom.Error
		})

		close(release)
		synctest.Wait()

		// Assert
		require.NoError(t, fasterErr)
		require.NoError(t, slowerErr)
		require.Equal(t, fasterID, slowerID)
		require.Zero(t, slowerOpened, "expect the slower call not to open its source")
	})
}

func TestFlasher_PrepareSeededImage_canceledRecordLookup(t *testing.T) {
	t.Parallel()

	// Setup
	flasher := testFlasher(t)
	generate(t, flasher, "fingerprint", testContent)

	targets := memberfiles.NewTargets(func() memberfiles.Cluster { return nil })
	records := mediarecord.New(&failingRepo{Repo: mediarecordtest.NewRepo()}, targets, provisioning.MediaTypeSeedImage, time.Hour, mediarecord.WithCacheTTL(0))
	flasher.cache.records = &records

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	// Run test
	id, err := flasher.PrepareSeededImage(ctx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(gzipSource(t, testContent)))

	// Assert
	errassert.RetryableBoomError(t, err)
	require.Empty(t, id)
}

func TestFlasher_RegenerateSeededImage_detachedFromTransaction(t *testing.T) {
	t.Parallel()

	// Setup
	repo := &transactionRepo{Repo: mediarecordtest.NewRepo()}
	targets := memberfiles.NewTargets(func() memberfiles.Cluster { return nil })
	records := mediarecord.New(repo, targets, provisioning.MediaTypeSeedImage, time.Hour, mediarecord.WithCacheTTL(0))

	flasher := testFlasher(t)
	flasher.cache.records = &records
	newLeaderTerm(flasher).isLeader = false

	ctx, trans := transaction.Begin(t.Context())
	defer func() { _ = trans.Rollback() }()

	var sourceInTransaction []bool

	source := func(ctx context.Context) (io.ReadCloser, error) {
		sourceInTransaction = append(sourceInTransaction, transaction.IsActive(ctx))

		return gzipSource(t, testContent), nil
	}

	// Run test
	image, _, err := flasher.RegenerateSeededImage(ctx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, source)
	body := readImage(t, image)

	// Assert
	require.NoError(t, err)
	require.Equal(t, testContent, body)
	require.True(t, transaction.IsActive(ctx), "expect the request to have a transaction")
	require.Equal(t, []bool{false}, sourceInTransaction, "expect the source to be opened without the transaction")
	require.Equal(t, []bool{false}, repo.createdInTransaction, "expect the image to be recorded without the transaction")
}

func TestFlasher_GenerateSeededImage_recordRemovedDuringGeneration(t *testing.T) {
	t.Parallel()

	// Setup
	repo := &removedAfterCreateRepo{Repo: mediarecordtest.NewRepo()}
	targets := memberfiles.NewTargets(func() memberfiles.Cluster { return nil })
	records := mediarecord.New(repo, targets, provisioning.MediaTypeSeedImage, time.Hour, mediarecord.WithCacheTTL(0))

	flasher := testFlasher(t)
	flasher.cache.records = &records

	// Run test
	image, _, err := flasher.GenerateSeededImage(t.Context(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, func(ctx context.Context) (io.ReadCloser, error) {
		return gzipSource(t, testContent), nil
	})
	body := readImage(t, image)

	// Assert
	require.NoError(t, err)
	require.Equal(t, testContent, body)
	require.Equal(t, int64(1), repo.created.Load(), "expect the image to be recorded once")

	medias, err := repo.GetAllWithFilter(t.Context(), provisioning.MediaFilter{})
	require.NoError(t, err)
	require.Empty(t, medias, "expect a record removed during the generation to stay removed")
}

func TestFlasher_RegenerateSeededImage_lateFailure(t *testing.T) {
	t.Parallel()

	// Setup
	flasher := testFlasher(t)

	var closed atomic.Int64

	opened := 0

	source := func(context.Context) (io.ReadCloser, error) {
		opened++

		return &failingReadCloser{Reader: truncatedGzip(t), closed: &closed, delay: 0}, nil
	}

	// Run test
	_, _, err := flasher.RegenerateSeededImage(t.Context(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, source)

	// Assert
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.Equal(t, 1, opened, "expect the failed generation not to be repeated")
	require.Equal(t, int64(1), closed.Load())
	requireNoLeftovers(t, flasher, true)
}

// This test replaces the default logger, so it must not run in parallel.
func TestFlasher_backgroundFailureIsLoggedOrReturned(t *testing.T) {
	prepare := func(_ context.Context, flasher *Flasher, source provisioning.SeedImageSource) error {
		_, err := flasher.PrepareSeededImage(context.Background(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, source)

		return err
	}

	regenerate := func(ctx context.Context, flasher *Flasher, source provisioning.SeedImageSource) error {
		_, _, err := flasher.RegenerateSeededImage(ctx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, source)

		return err
	}

	tests := []struct {
		name          string
		generate      func(ctx context.Context, flasher *Flasher, source provisioning.SeedImageSource) error
		callerTimeout time.Duration

		assertErr  require.ErrorAssertionFunc
		wantLogged int
	}{
		{
			name:          "prepare",
			generate:      prepare,
			callerTimeout: time.Hour,

			assertErr:  require.NoError,
			wantLogged: 1,
		},
		{
			name:          "regenerate",
			generate:      regenerate,
			callerTimeout: time.Hour,

			assertErr:  boom.ErrorIs,
			wantLogged: 0,
		},
		{
			name: "regenerate joins prepare",
			generate: func(ctx context.Context, flasher *Flasher, source provisioning.SeedImageSource) error {
				return errors.Join(prepare(ctx, flasher, source), regenerate(ctx, flasher, source))
			},
			callerTimeout: time.Hour,

			assertErr:  boom.ErrorIs,
			wantLogged: 0,
		},
		{
			name:          "caller of regenerate ends",
			generate:      regenerate,
			callerTimeout: time.Second,

			assertErr:  errassert.Is(context.DeadlineExceeded),
			wantLogged: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// Setup
				var logs bytes.Buffer

				defaultLogger := slog.Default()
				slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))

				defer slog.SetDefault(defaultLogger)

				flasher := testFlasher(t)

				ctx, cancel := context.WithTimeout(t.Context(), tc.callerTimeout)
				defer cancel()

				release := make(chan struct{})
				defer time.AfterFunc(2*time.Second, func() { close(release) }).Stop()

				source := sourceOf(&gatedReadCloser{ReadCloser: gzipSource(t, testContent), release: release, err: boom.Error})

				// Run test
				err := tc.generate(ctx, flasher, source)

				time.Sleep(3 * time.Second)
				synctest.Wait()

				// Assert
				tc.assertErr(t, err)
				require.Equal(t, tc.wantLogged, strings.Count(logs.String(), "Failed to prepare seed image"), "expect the failure to be either returned or logged once")
			})
		})
	}
}

func TestImageCache_waitForResult_endedBeforeCallerLeaves(t *testing.T) {
	t.Parallel()

	// Setup
	cache := testFlasher(t).cache
	_, prepared, release := cache.acquirePrepared("key", 1)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	// Run test
	returned := release(boom.Error)
	err := cache.waitForResult(ctx, prepared)

	// Assert
	require.True(t, returned)
	boom.ErrorIs(t, err, "expect the result, since nobody logged it")
}

func TestImageCache_moveIntoPlace_canceled(t *testing.T) {
	t.Parallel()

	// Setup
	cache := testFlasher(t).cache
	partialName := cachePublicDir + "/image" + cachePartialExt

	require.NoError(t, cache.root.Mkdir(cachePublicDir, 0o700))
	require.NoError(t, cache.root.WriteFile(partialName, []byte(testContent), 0o600))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	// Run test
	err := cache.moveIntoPlace(ctx, partialName, true, testCacheID, 0, "fingerprint")

	// Assert
	require.ErrorIs(t, err, context.Canceled)
	require.NoFileExists(t, absImageFilename(cache, true, testCacheID, "fingerprint"))
}

type failingRepo struct {
	*mediarecordtest.Repo
}

func (*failingRepo) GetByTypeAndName(context.Context, provisioning.MediaType, string) (*provisioning.Media, error) {
	return nil, boom.Error
}

// removedAfterCreateRepo removes every record right after its creation, like a
// change of the token seed during the generation.
type removedAfterCreateRepo struct {
	*mediarecordtest.Repo

	created atomic.Int64
}

func (r *removedAfterCreateRepo) Create(ctx context.Context, media provisioning.Media) (int64, error) {
	id, err := r.Repo.Create(ctx, media)
	if err != nil {
		return 0, err
	}

	r.created.Add(1)

	return id, r.DeleteByTypeAndName(ctx, media.Type, media.Name)
}

type slowReadCloser struct {
	io.ReadCloser

	ctx   context.Context
	delay time.Duration
}

func (s *slowReadCloser) Read(p []byte) (int, error) {
	select {
	case <-s.ctx.Done():
		return 0, s.ctx.Err()

	case <-time.After(s.delay):
	}

	return s.ReadCloser.Read(p[:min(1, len(p))])
}

func readImage(t *testing.T, image io.ReadSeekCloser) string {
	t.Helper()

	if image == nil {
		return ""
	}

	body, err := io.ReadAll(image)
	require.NoError(t, errors.Join(err, image.Close()))

	return string(body)
}

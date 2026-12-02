package flasher

import (
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	"github.com/FuturFusion/operations-center/internal/provisioning"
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

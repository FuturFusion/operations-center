package flasher

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
)

func TestFlasher_RegenerateSeededImage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		isLeader      bool
		setup         func(t *testing.T, flasher *Flasher)
		openSourceErr error

		assertErr require.ErrorAssertionFunc
		wantBody  string
		wantDone  int64
	}{
		{
			name:          "success - leader",
			isLeader:      true,
			setup:         func(t *testing.T, flasher *Flasher) { t.Helper() },
			openSourceErr: nil,

			assertErr: require.NoError,
			wantBody:  testContent,
			wantDone:  1,
		},
		{
			name:          "success - member, which is not the leader",
			isLeader:      false,
			setup:         func(t *testing.T, flasher *Flasher) { t.Helper() },
			openSourceErr: nil,

			assertErr: require.NoError,
			wantBody:  testContent,
			wantDone:  0,
		},
		{
			name:          "error - open source",
			isLeader:      true,
			setup:         func(t *testing.T, flasher *Flasher) { t.Helper() },
			openSourceErr: boom.Error,

			assertErr: boom.ErrorIs,
			wantBody:  "",
			wantDone:  1,
		},
		{
			name:     "error - stopped",
			isLeader: true,
			setup: func(t *testing.T, flasher *Flasher) {
				t.Helper()

				require.NoError(t, flasher.Stop(t.Context()))
			},
			openSourceErr: nil,

			assertErr: errassert.Is(domain.ErrUnavailable),
			wantBody:  "",
			wantDone:  1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				// Setup
				flasher := testFlasher(t)
				leader := newLeaderTerm(flasher)
				leader.isLeader = tc.isLeader
				tc.setup(t, flasher)

				openSource := func(_ context.Context) (io.ReadCloser, error) {
					if tc.openSourceErr != nil {
						return nil, tc.openSourceErr
					}

					return gzipSource(t, testContent), nil
				}

				// Run test
				image, _, err := flasher.RegenerateSeededImage(t.Context(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, openSource)
				body := readImage(t, image)

				synctest.Wait()

				// Assert
				tc.assertErr(t, err)
				require.Equal(t, tc.wantBody, body)
				require.Equal(t, tc.wantDone, leader.done.Load(), "expect the work of the leader to be marked as done")
			})
		})
	}
}

func TestFlasher_RegenerateSeededImage_callerEnds(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		isLeader bool
	}{
		{
			name:     "leader",
			isLeader: true,
		},
		{
			name:     "member, which is not the leader",
			isLeader: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				// Setup
				flasher := testFlasher(t)
				leader := newLeaderTerm(flasher)
				leader.isLeader = tc.isLeader

				release := make(chan struct{})
				source := &gatedReadCloser{ReadCloser: gzipSource(t, testContent), release: release, err: nil}

				callerCtx, cancelCaller := context.WithTimeout(t.Context(), time.Second)
				defer cancelCaller()

				// Run test
				_, _, err := flasher.RegenerateSeededImage(callerCtx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(source))

				close(release)
				synctest.Wait()

				image, _, openErr := flasher.OpenSeededImage(t.Context(), testCacheID, fingerprintID(t, flasher, "fingerprint"))
				body := readImage(t, image)

				// Assert
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.NoError(t, openErr, "expect a later request to find the image")
				require.Equal(t, testContent, body)
			})
		})
	}
}

func TestFlasher_interruptedGeneration(t *testing.T) {
	t.Parallel()

	prepare := func(flasher *Flasher, source io.ReadCloser) error {
		_, err := flasher.PrepareSeededImage(context.Background(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(source))

		return err
	}

	regenerate := func(flasher *Flasher, source io.ReadCloser) error {
		_, _, err := flasher.RegenerateSeededImage(context.Background(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(source))

		return err
	}

	endTerm := func(_ *Flasher, leader *leaderTerm) error {
		leader.end()

		return nil
	}

	stop := func(flasher *Flasher, _ *leaderTerm) error {
		return flasher.Stop(context.Background())
	}

	tests := []struct {
		name      string
		isLeader  bool
		generate  func(flasher *Flasher, source io.ReadCloser) error
		interrupt func(flasher *Flasher, leader *leaderTerm) error

		assertGenerateErr require.ErrorAssertionFunc
		wantDone          int64
	}{
		{
			name:      "prepare - leader term ends",
			isLeader:  true,
			generate:  prepare,
			interrupt: endTerm,

			assertGenerateErr: require.NoError,
			wantDone:          1,
		},
		{
			name:      "prepare - stop",
			isLeader:  true,
			generate:  prepare,
			interrupt: stop,

			assertGenerateErr: require.NoError,
			wantDone:          1,
		},
		{
			name:      "regenerate - leader term ends",
			isLeader:  true,
			generate:  regenerate,
			interrupt: endTerm,

			assertGenerateErr: errassert.Is(domain.ErrUnavailable),
			wantDone:          1,
		},
		{
			name:      "regenerate - stop",
			isLeader:  true,
			generate:  regenerate,
			interrupt: stop,

			assertGenerateErr: errassert.Is(domain.ErrUnavailable),
			wantDone:          1,
		},
		{
			name:      "regenerate - stop of a member, which is not the leader",
			isLeader:  false,
			generate:  regenerate,
			interrupt: stop,

			assertGenerateErr: errassert.Is(domain.ErrUnavailable),
			wantDone:          0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				// Setup
				flasher := testFlasher(t)
				leader := newLeaderTerm(flasher)
				leader.isLeader = tc.isLeader

				release := make(chan struct{})
				source := &blockingReadCloser{
					ReadCloser: gzipSource(t, testContent),
					started:    &atomic.Int64{},
					release:    release,
				}

				id := fingerprintID(t, flasher, "fingerprint")
				generated := make(chan error, 1)
				opened := make(chan error, 1)
				interrupted := make(chan error, 1)

				// Run test
				go func() { generated <- tc.generate(flasher, source) }()

				synctest.Wait()

				go func() {
					_, _, err := flasher.OpenSeededImage(context.Background(), testCacheID, id)
					opened <- err
				}()

				synctest.Wait()

				go func() { interrupted <- tc.interrupt(flasher, leader) }()

				synctest.Wait()
				close(release)

				generateErr, openErr, interruptErr := <-generated, <-opened, <-interrupted

				synctest.Wait()

				// Assert
				tc.assertGenerateErr(t, generateErr)
				require.NoError(t, interruptErr)
				require.ErrorIs(t, openErr, domain.ErrUnavailable, "expect a waiting request to not generate the image again")
				require.NotErrorIs(t, openErr, domain.ErrNotFound, "expect a waiting request to not generate the image again")
				require.Equal(t, tc.wantDone, leader.done.Load(), "expect the work of the leader to be marked as done")
				require.Nil(t, flasher.cache.generating(testCacheID, id), "expect the generation to be released")
				requireNoLeftovers(t, flasher, true)
			})
		})
	}
}

func TestFlasher_PrepareSeededImage_openSource(t *testing.T) {
	t.Parallel()

	const never = 24 * time.Hour

	waitForEnd := func(ctx context.Context, _ io.ReadCloser) (io.ReadCloser, error) {
		<-ctx.Done()

		// An aborted request to another member is reported this way.
		return nil, domain.NewErrorf(domain.ErrUnavailable, "", "Member is unreachable").WithCause(ctx.Err())
	}

	tests := []struct {
		name          string
		isLeader      bool
		callerTimeout time.Duration
		termDuration  time.Duration
		openSource    func(ctx context.Context, source io.ReadCloser) (io.ReadCloser, error)

		assertErr     require.ErrorAssertionFunc
		wantRetryable bool
		wantElapsed   time.Duration
		wantOpened    int
		wantClosed    int64
		wantDone      int64
	}{
		{
			name:          "error - permanent",
			isLeader:      true,
			callerTimeout: never,
			termDuration:  never,
			openSource: func(_ context.Context, _ io.ReadCloser) (io.ReadCloser, error) {
				return nil, boom.Error
			},

			assertErr:     boom.ErrorIs,
			wantRetryable: false,
			wantElapsed:   0,
			wantOpened:    1,
			wantClosed:    0,
			wantDone:      1,
		},
		{
			name:          "error - no database leader",
			isLeader:      true,
			callerTimeout: never,
			termDuration:  never,
			openSource: func(_ context.Context, _ io.ReadCloser) (io.ReadCloser, error) {
				return nil, errors.New("no available cowsql leader server found")
			},

			assertErr:     errassert.Contains("no available cowsql leader server found"),
			wantRetryable: true,
			wantElapsed:   0,
			wantOpened:    1,
			wantClosed:    0,
			wantDone:      1,
		},
		{
			name:          "error - member with the source is unavailable",
			isLeader:      true,
			callerTimeout: never,
			termDuration:  never,
			openSource: func(_ context.Context, _ io.ReadCloser) (io.ReadCloser, error) {
				return nil, domain.NewErrorf(domain.ErrUnavailable, "", "Member is unreachable")
			},

			assertErr:     errassert.Is(domain.ErrUnavailable),
			wantRetryable: true,
			wantElapsed:   0,
			wantOpened:    1,
			wantClosed:    0,
			wantDone:      1,
		},
		{
			name:          "error - member is not the leader",
			isLeader:      false,
			callerTimeout: never,
			termDuration:  never,
			openSource:    waitForEnd,

			assertErr:     errassert.Is(domain.ErrUnavailable),
			wantRetryable: true,
			wantElapsed:   0,
			wantOpened:    0,
			wantClosed:    0,
			wantDone:      0,
		},
		{
			name:          "error - member with the source does not answer",
			isLeader:      true,
			callerTimeout: never,
			termDuration:  never,
			openSource:    waitForEnd,

			assertErr:     errassert.Is(domain.ErrUnavailable),
			wantRetryable: true,
			wantElapsed:   sourceStallTimeout,
			wantOpened:    1,
			wantClosed:    0,
			wantDone:      1,
		},
		{
			name:          "error - caller ends while the source is opened",
			isLeader:      true,
			callerTimeout: time.Second,
			termDuration:  never,
			openSource:    waitForEnd,

			assertErr:     errassert.Is(context.DeadlineExceeded),
			wantRetryable: true,
			wantElapsed:   time.Second,
			wantOpened:    1,
			wantClosed:    0,
			wantDone:      1,
		},
		{
			name:          "error - source is opened after the caller ended",
			isLeader:      true,
			callerTimeout: time.Second,
			termDuration:  never,
			openSource: func(ctx context.Context, source io.ReadCloser) (io.ReadCloser, error) {
				<-ctx.Done()

				return source, nil
			},

			assertErr:     errassert.Is(context.DeadlineExceeded),
			wantRetryable: true,
			wantElapsed:   time.Second,
			wantOpened:    1,
			wantClosed:    1,
			wantDone:      1,
		},
		{
			name:          "error - leader term ends while the source is opened",
			isLeader:      true,
			callerTimeout: never,
			termDuration:  time.Second,
			openSource:    waitForEnd,

			assertErr:     errassert.Is(domain.ErrUnavailable),
			wantRetryable: true,
			wantElapsed:   time.Second,
			wantOpened:    1,
			wantClosed:    0,
			wantDone:      1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				// Setup
				flasher := testFlasher(t)
				leader := newLeaderTerm(flasher)
				leader.isLeader = tc.isLeader

				endTerm := time.AfterFunc(tc.termDuration, leader.end)
				defer endTerm.Stop()

				callerCtx, cancelCaller := context.WithTimeout(context.Background(), tc.callerTimeout)
				defer cancelCaller()

				source := &countingReadCloser{ReadCloser: gzipSource(t, testContent)}

				var opened int

				openSource := func(ctx context.Context) (io.ReadCloser, error) {
					opened++

					return tc.openSource(ctx, source)
				}

				start := time.Now()

				// Run test
				id, err := flasher.PrepareSeededImage(callerCtx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, openSource)

				// Assert
				tc.assertErr(t, err)
				require.Empty(t, id)
				require.Equal(t, tc.wantRetryable, domain.IsRetryableError(err), "expect only temporary errors to be retryable")
				require.Equal(t, tc.wantElapsed, time.Since(start), "expect opening the source to be bounded")
				require.Equal(t, tc.wantOpened, opened)
				require.Equal(t, tc.wantClosed, source.closed.Load(), "expect an unused source to be closed")
				require.Equal(t, tc.wantDone, leader.done.Load(), "expect the work of the leader to be marked as done")
				require.Nil(t, flasher.cache.generating(testCacheID, fingerprintID(t, flasher, "fingerprint")), "expect the generation to be released")
			})
		})
	}
}

func TestFlasher_PrepareSeededImage_concurrentOpenSource(t *testing.T) {
	t.Parallel()

	unavailable := domain.NewErrorf(domain.ErrUnavailable, "", "Member is unreachable")

	tests := []struct {
		name      string
		firstErr  error
		secondErr error

		assertFirstErr   require.ErrorAssertionFunc
		assertSecondErr  require.ErrorAssertionFunc
		assertOpenErr    require.ErrorAssertionFunc
		wantBody         string
		wantFirstReads   bool
		wantSecondReads  bool
		wantFirstClosed  int64
		wantSecondClosed int64
	}{
		{
			name:      "success - both sources are opened",
			firstErr:  nil,
			secondErr: nil,

			assertFirstErr:   require.NoError,
			assertSecondErr:  require.NoError,
			assertOpenErr:    require.NoError,
			wantBody:         testContent,
			wantFirstReads:   true,
			wantSecondReads:  false,
			wantFirstClosed:  1,
			wantSecondClosed: 1,
		},
		{
			name:      "success - only the second source is opened",
			firstErr:  unavailable,
			secondErr: nil,

			assertFirstErr:   errassert.RetryableError,
			assertSecondErr:  require.NoError,
			assertOpenErr:    require.NoError,
			wantBody:         testContent,
			wantFirstReads:   false,
			wantSecondReads:  true,
			wantFirstClosed:  0,
			wantSecondClosed: 1,
		},
		{
			name:      "error - no source is opened",
			firstErr:  unavailable,
			secondErr: unavailable,

			assertFirstErr:   errassert.RetryableError,
			assertSecondErr:  errassert.RetryableError,
			assertOpenErr:    errassert.NotFoundError,
			wantBody:         "",
			wantFirstReads:   false,
			wantSecondReads:  false,
			wantFirstClosed:  0,
			wantSecondClosed: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				// Setup
				flasher := testFlasher(t)
				leader := newLeaderTerm(flasher)

				first := &countingReadCloser{ReadCloser: gzipSource(t, testContent)}
				second := &countingReadCloser{ReadCloser: gzipSource(t, testContent)}

				prepare := func(source io.ReadCloser, duration time.Duration, openErr error) error {
					_, err := flasher.PrepareSeededImage(context.Background(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, func(_ context.Context) (io.ReadCloser, error) {
						time.Sleep(duration)

						return source, openErr
					})

					return err
				}

				firstErr := make(chan error, 1)

				// Run test
				go func() { firstErr <- prepare(first, 2*time.Second, tc.firstErr) }()

				synctest.Wait()

				// The second call starts, while the first one opens its source, and ends after it.
				secondErr := prepare(second, 3*time.Second, tc.secondErr)

				synctest.Wait()

				image, _, openErr := flasher.OpenSeededImage(context.Background(), testCacheID, fingerprintID(t, flasher, "fingerprint"))
				body := readImage(t, image)

				// Assert
				tc.assertFirstErr(t, <-firstErr)
				tc.assertSecondErr(t, secondErr, "expect each call to report its own error")
				tc.assertOpenErr(t, openErr)
				require.Equal(t, tc.wantBody, body)
				require.Equal(t, tc.wantFirstReads, first.reads.Load() > 0)
				require.Equal(t, tc.wantSecondReads, second.reads.Load() > 0)
				require.Equal(t, tc.wantFirstClosed, first.closed.Load())
				require.Equal(t, tc.wantSecondClosed, second.closed.Load())
				require.Equal(t, int64(2), leader.done.Load(), "expect the work of both calls to be marked as done")
			})
		})
	}
}

func TestFlasher_PrepareSeededImage_fasterCaller(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		// Setup
		flasher := testFlasher(t)
		leader := newLeaderTerm(flasher)

		release := make(chan struct{})
		faster := &blockingReadCloser{
			ReadCloser: gzipSource(t, testContent),
			started:    &atomic.Int64{},
			release:    release,
		}
		slower := &countingReadCloser{ReadCloser: &closeErrReadCloser{}}

		prepare := func(source provisioning.SeedImageSource) (string, error) {
			return flasher.PrepareSeededImage(context.Background(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, source)
		}

		var (
			fasterID  string
			fasterErr error
		)

		// Run test
		slowerID, slowerErr := prepare(func(_ context.Context) (io.ReadCloser, error) {
			fasterID, fasterErr = prepare(sourceOf(faster))

			return slower, nil
		})

		slowerClosed, doneBeforeEnd := slower.closed.Load(), leader.done.Load()

		close(release)
		synctest.Wait()

		// Assert
		require.NoError(t, fasterErr)
		require.NoError(t, slowerErr, "expect an error closing the unused source not to matter")
		require.Equal(t, fasterID, slowerID, "expect the ID of the image being prepared")
		require.Zero(t, slower.reads.Load(), "expect the image to be generated only once")
		require.Equal(t, int64(1), slowerClosed, "expect the unused source to be closed right away")
		require.Equal(t, int64(1), doneBeforeEnd, "expect only the work of the slower call to be done")
		require.Equal(t, int64(2), leader.done.Load())
	})
}

func TestFlasher_PrepareSeededImage_followsRequest(t *testing.T) {
	t.Parallel()

	nothing := func(*testing.T, *Flasher, *leaderTerm, context.CancelFunc) {}

	tests := []struct {
		name           string
		requestReadErr error
		interrupt      func(t *testing.T, flasher *Flasher, leader *leaderTerm, cancelRequest context.CancelFunc)

		assertRequestErr   require.ErrorAssertionFunc
		wantRequestBody    string
		assertOpenErr      require.ErrorAssertionFunc
		wantOpenBody       string
		wantPreparedOpened int64
	}{
		{
			name:           "request completes",
			requestReadErr: nil,
			interrupt:      nothing,

			assertRequestErr:   require.NoError,
			wantRequestBody:    testContent,
			assertOpenErr:      require.NoError,
			wantOpenBody:       testContent,
			wantPreparedOpened: 0,
		},
		{
			name:           "request is canceled",
			requestReadErr: nil,
			interrupt: func(_ *testing.T, _ *Flasher, _ *leaderTerm, cancelRequest context.CancelFunc) {
				cancelRequest()
			},

			assertRequestErr:   errassert.Is(context.Canceled),
			wantRequestBody:    "",
			assertOpenErr:      require.NoError,
			wantOpenBody:       testContent,
			wantPreparedOpened: 1,
		},
		{
			name:           "source of the request becomes unavailable",
			requestReadErr: domain.NewErrorf(domain.ErrUnavailable, "", "Member is unreachable"),
			interrupt:      nothing,

			assertRequestErr:   errassert.Is(domain.ErrUnavailable),
			wantRequestBody:    "",
			assertOpenErr:      require.NoError,
			wantOpenBody:       testContent,
			wantPreparedOpened: 1,
		},
		{
			name:           "leader term ends before the request completes",
			requestReadErr: nil,
			interrupt: func(_ *testing.T, _ *Flasher, leader *leaderTerm, _ context.CancelFunc) {
				leader.end()
			},

			assertRequestErr:   require.NoError,
			wantRequestBody:    testContent,
			assertOpenErr:      require.NoError,
			wantOpenBody:       testContent,
			wantPreparedOpened: 0,
		},
		{
			name:           "stop before the request completes",
			requestReadErr: nil,
			interrupt: func(t *testing.T, flasher *Flasher, _ *leaderTerm, _ context.CancelFunc) {
				t.Helper()

				require.NoError(t, flasher.BeginStop(context.Background()))
			},

			assertRequestErr:   errassert.Is(domain.ErrUnavailable),
			wantRequestBody:    "",
			assertOpenErr:      errassert.Is(domain.ErrUnavailable),
			wantOpenBody:       "",
			wantPreparedOpened: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				// Setup
				flasher := testFlasher(t)
				leader := newLeaderTerm(flasher)

				requestCtx, cancelRequest := context.WithCancel(context.Background())
				defer cancelRequest()

				release := make(chan struct{})
				requestSource := &gatedReadCloser{ReadCloser: gzipSource(t, testContent), release: release, err: tc.requestReadErr}
				preparedSource := &countingReadCloser{ReadCloser: gzipSource(t, testContent)}

				var preparedOpened atomic.Int64

				openPrepared := func(context.Context) (io.ReadCloser, error) {
					preparedOpened.Add(1)

					return preparedSource, nil
				}

				type result struct {
					image io.ReadSeekCloser
					err   error
				}

				requested := make(chan result, 1)
				opened := make(chan result, 1)
				openedLate := make(chan result, 1)

				// Run test
				go func() {
					image, _, err := flasher.GenerateSeededImage(requestCtx, testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, sourceOf(requestSource))
					requested <- result{image: image, err: err}
				}()

				synctest.Wait()

				id, prepareErr := flasher.PrepareSeededImage(context.Background(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, openPrepared)

				go func() {
					image, _, err := flasher.OpenSeededImage(context.Background(), testCacheID, id)
					opened <- result{image: image, err: err}
				}()

				synctest.Wait()
				tc.interrupt(t, flasher, leader, cancelRequest)
				synctest.Wait()

				// This reader has to look up the generation after the interruption.
				go func() {
					image, _, err := flasher.OpenSeededImage(context.Background(), testCacheID, id)
					openedLate <- result{image: image, err: err}
				}()

				synctest.Wait()

				openedBeforeEnd := preparedOpened.Load()

				close(release)
				synctest.Wait()

				requestResult, openResult, lateResult := <-requested, <-opened, <-openedLate
				requestBody, openBody, lateBody := readImage(t, requestResult.image), readImage(t, openResult.image), readImage(t, lateResult.image)

				// Assert
				require.NoError(t, prepareErr)
				tc.assertRequestErr(t, requestResult.err)
				require.Equal(t, tc.wantRequestBody, requestBody)
				tc.assertOpenErr(t, openResult.err)
				require.Equal(t, tc.wantOpenBody, openBody)
				tc.assertOpenErr(t, lateResult.err, "expect a new reader to find the generation")
				require.Equal(t, tc.wantOpenBody, lateBody, "expect a new reader to find the generation")
				require.Zero(t, openedBeforeEnd, "expect the source not to be opened while the request generates the image")
				require.Equal(t, tc.wantPreparedOpened, preparedOpened.Load(), "expect the source only to be opened, if the image is missing")
				require.Equal(t, tc.wantPreparedOpened, preparedSource.closed.Load(), "expect an open source to be closed")
				require.Equal(t, int64(1), leader.done.Load(), "expect the work of the leader to be marked as done")
				require.Nil(t, flasher.cache.generating(testCacheID, id), "expect the generation to be released")
				require.Nil(t, flasher.cache.preparing(cacheKey(true, testCacheID, id), 0), "expect the preparation to be released")
			})
		})
	}
}

func TestFlasher_PrepareSeededImage_requestStartsWhileOpeningSource(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		// Setup
		flasher := testFlasher(t)
		id := fingerprintID(t, flasher, "fingerprint")

		var (
			sources        []*countingReadCloser
			releaseRequest func(err error)
		)

		openSource := func(context.Context) (io.ReadCloser, error) {
			if releaseRequest == nil {
				_, releaseRequest = flasher.cache.acquire(cacheKey(true, testCacheID, id))
			}

			source := &countingReadCloser{ReadCloser: gzipSource(t, testContent)}
			sources = append(sources, source)

			return source, nil
		}

		// Run test
		_, prepareErr := flasher.PrepareSeededImage(t.Context(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, openSource)

		synctest.Wait()

		openedBeforeEnd, closedBeforeEnd := len(sources), sources[0].closed.Load()

		releaseRequest(context.Canceled)
		synctest.Wait()

		image, _, openErr := flasher.OpenSeededImage(t.Context(), testCacheID, id)
		body := readImage(t, image)

		// Assert
		require.NoError(t, prepareErr)
		require.NoError(t, openErr)
		require.Equal(t, testContent, body)
		require.Equal(t, 1, openedBeforeEnd)
		require.Equal(t, int64(1), closedBeforeEnd, "expect the source not to stay open while the request generates the image")
		require.Len(t, sources, 2, "expect the source to be opened again after the request ended")
		require.Zero(t, sources[0].reads.Load())
		require.Equal(t, int64(1), sources[1].closed.Load())
	})
}

func TestFlasher_PrepareSeededImage_panic(t *testing.T) {
	t.Parallel()

	// Setup
	flasher := testFlasher(t)
	leader := newLeaderTerm(flasher)

	// Run test
	require.Panics(t, func() {
		_, _ = flasher.PrepareSeededImage(t.Context(), testCacheID, 0, "fingerprint", uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, func(context.Context) (io.ReadCloser, error) {
			panic("boom")
		})
	})

	stopErr := flasher.Stop(t.Context())

	// Assert
	require.NoError(t, stopErr, "expect the work to have ended")
	require.Equal(t, int64(1), leader.done.Load(), "expect the work of the leader to be marked as done")
	require.Nil(t, flasher.cache.generating(testCacheID, fingerprintID(t, flasher, "fingerprint")), "expect the generation to be released")
}

func TestFlasher_generateAcquired_unusedSourceCloseError(t *testing.T) {
	t.Parallel()

	// Setup
	flasher := testFlasher(t)
	generate(t, flasher, "fingerprint", testContent)

	unused := &countingReadCloser{ReadCloser: &closeErrReadCloser{}}

	source, err := openSource(t.Context(), t.Context(), sourceOf(unused), sourceStallTimeout)
	require.NoError(t, err)

	stored := seedImage{
		public:        true,
		cacheID:       testCacheID,
		generation:    0,
		fingerprintID: fingerprintID(t, flasher, "fingerprint"),
		offset:        0,
		tarball:       nil,
		source:        sourceOf(unused),
	}

	// Run test
	image, info, err := flasher.generateAcquired(t.Context(), stored, source)
	body := readImage(t, image)

	// Assert
	require.NoError(t, err, "expect the stored image not to depend on the unused source")
	require.Equal(t, testContent, body)
	require.Equal(t, int64(len(testContent)), info.Size)
	require.Equal(t, int64(1), unused.closed.Load(), "expect the unused source to be closed")
}

type closeErrReadCloser struct{}

func (c *closeErrReadCloser) Read(_ []byte) (int, error) {
	return 0, io.EOF
}

func (c *closeErrReadCloser) Close() error {
	return boom.Error
}

type leaderTerm struct {
	isLeader bool
	end      context.CancelFunc
	done     atomic.Int64
}

func newLeaderTerm(flasher *Flasher) *leaderTerm {
	term, end := context.WithCancel(context.Background())
	leader := &leaderTerm{isLeader: true, end: end}

	// Like the daemon, keep the values of ctx and end the work with the term.
	flasher.cache.leaderContext = func(ctx context.Context) (context.Context, context.CancelFunc, bool) {
		if !leader.isLeader {
			return nil, nil, false
		}

		workCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		stop := context.AfterFunc(term, cancel)

		return workCtx, func() {
			stop()
			cancel()
			leader.done.Add(1)
		}, true
	}

	return leader
}

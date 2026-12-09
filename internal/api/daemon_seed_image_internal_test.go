package api

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	incustls "github.com/lxc/incus/v7/shared/tls"
	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	hostenv "github.com/FuturFusion/operations-center/internal/environment"
	"github.com/FuturFusion/operations-center/internal/environment/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/flasher"
	"github.com/FuturFusion/operations-center/internal/util/testing/fsroot"
)

const seedImageTestCacheID = "abcdef012345"

func TestSeedImageGenerationTask_backgroundTasksDisabled(t *testing.T) {
	// Setup
	tmpDir := t.TempDir()

	env := &mock.EnvironmentMock{
		OSFunc:                 func() hostenv.OS { return hostenv.OSOther },
		HasIncusOSStateDirFunc: func() bool { return false },
		GetUnixSocketFunc:      func() string { return filepath.Join(tmpDir, "unix.socket") },
		VarDirFunc:             func() string { return tmpDir },
		CacheDirFunc:           func() string { return tmpDir },
		UsrShareDirFunc:        func() string { return tmpDir },
		GetTokenFunc:           func(ctx context.Context) (string, error) { return "", nil },
		ClusteredFunc:          func() bool { return false },
	}

	config.InitTest(t, env, nil, config.InternalConfig{
		IsBackgroundTasksDisabled: true,
		SourcePollSkipFirst:       true,
	})

	d := NewDaemon(t.Context(), env)
	stop := sync.OnceValue(func() error { return d.Stop(context.Background()) })

	t.Cleanup(func() { _ = stop() })

	require.NoError(t, d.Start(t.Context()))

	// The shutdown of the daemon does not stop this flasher. Only the end of the
	// leader term ends its work.
	imageFlasher := d.newImageFlasher(nil, fsroot.Open(t, t.TempDir()), flasher.WithCacheUsage(ampleCacheUsage))

	imageFlasher.UpdateServerURL("https://192.0.2.1:8443")

	t.Cleanup(func() { _ = imageFlasher.Stop(context.Background()) })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Run test
	id, prepareErr := prepareSeedImageUntilLeader(ctx, imageFlasher, stalledSeedImageSource)
	opened, waiting := openSeedImage(ctx, imageFlasher, id)

	<-waiting

	stopErr := stop()
	openErr := <-opened

	// Assert
	require.NoError(t, prepareErr, "expect the leader to run the task")
	require.NoError(t, stopErr)
	require.ErrorIs(t, openErr, domain.ErrUnavailable, "expect the work to end with the term of the leader")
}

func TestAPIShutdownFuncs(t *testing.T) {
	t.Parallel()

	// Setup
	certPEM, keyPEM, err := incustls.GenerateMemCert(false, false)
	require.NoError(t, err)

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)

	imageFlasher := flasher.New("https://192.0.2.1:8443", cert, flasher.WithCacheRoot(fsroot.Open(t, t.TempDir())), flasher.WithCacheUsage(ampleCacheUsage))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	requestedID, err := prepareSeedImage(ctx, imageFlasher, "requested", stalledSeedImageSource)
	require.NoError(t, err)

	release := make(chan struct{})

	var closed atomic.Int64

	_, err = prepareSeedImage(ctx, imageFlasher, "slow", func(context.Context) (io.ReadCloser, error) {
		return &slowSeedImage{release: release, closed: &closed}, nil
	})
	require.NoError(t, err)

	waiting := make(chan (<-chan struct{}), 1)

	server := &http.Server{
		ReadHeaderTimeout: time.Minute,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			opened, started := openSeedImage(context.Background(), imageFlasher, requestedID)
			waiting <- started

			if errors.Is(<-opened, domain.ErrUnavailable) {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		}),
	}

	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	go func() { _ = server.Serve(listener) }()

	t.Cleanup(func() { _ = server.Close() })

	type response struct {
		statusCode int
		err        error
	}

	responses := make(chan response, 1)

	go func() {
		statusCode, err := getStatusCode(ctx, "http://"+listener.Addr().String())
		responses <- response{statusCode: statusCode, err: err}
	}()

	<-<-waiting

	// The slow work ends only after the API stopped.
	stopBackgroundTasks := func(context.Context) error {
		time.AfterFunc(50*time.Millisecond, func() { close(release) })

		return nil
	}

	// Run test
	stopFuncs := apiShutdownFuncs(server, stopBackgroundTasks, imageFlasher)
	stopErrs := make([]error, 0, len(stopFuncs))

	for _, stop := range stopFuncs {
		stopErrs = append(stopErrs, stop(ctx))
	}

	closedAfterStop := closed.Load()
	got := <-responses

	// Assert
	require.NoError(t, errors.Join(stopErrs...), "expect the waiting request not to block the shutdown of the API")
	require.NoError(t, got.err)
	require.Equal(t, http.StatusServiceUnavailable, got.statusCode, "expect the waiting request to be released")
	require.Equal(t, int64(1), closedAfterStop, "expect the shutdown to wait for the work")
}

func prepareSeedImage(ctx context.Context, imageFlasher *flasher.Flasher, fingerprint string, source provisioning.SeedImageSource) (string, error) {
	return imageFlasher.PrepareSeededImage(ctx, seedImageTestCacheID, 0, fingerprint, uuid.Nil, provisioning.TokenImageSeedConfigs{}, true, source)
}

func prepareSeedImageUntilLeader(ctx context.Context, imageFlasher *flasher.Flasher, source provisioning.SeedImageSource) (string, error) {
	for {
		id, err := prepareSeedImage(ctx, imageFlasher, "fingerprint", source)
		if err == nil || ctx.Err() != nil {
			return id, err
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// openSeedImage closes waiting once the call waits for the image or ended.
func openSeedImage(ctx context.Context, imageFlasher *flasher.Flasher, id string) (opened <-chan error, waiting <-chan struct{}) {
	result := make(chan error, 1)
	signal := make(chan struct{})
	once := sync.OnceFunc(func() { close(signal) })

	go func() {
		defer once()

		_, _, err := imageFlasher.OpenSeededImage(waitContext{Context: ctx, onWait: once}, seedImageTestCacheID, id)
		result <- err
	}()

	return result, signal
}

func getStatusCode(ctx context.Context, url string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return 0, err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}

	return resp.StatusCode, resp.Body.Close()
}

type waitContext struct {
	context.Context

	onWait func()
}

func (c waitContext) Done() <-chan struct{} {
	c.onWait()

	return c.Context.Done()
}

func stalledSeedImageSource(ctx context.Context) (io.ReadCloser, error) {
	return &stalledSeedImage{ctx: ctx}, nil
}

type stalledSeedImage struct {
	ctx context.Context
}

func (s *stalledSeedImage) Read([]byte) (int, error) {
	<-s.ctx.Done()

	return 0, s.ctx.Err()
}

func (s *stalledSeedImage) Close() error {
	return nil
}

type slowSeedImage struct {
	release <-chan struct{}
	closed  *atomic.Int64
}

func (s *slowSeedImage) Read([]byte) (int, error) {
	<-s.release

	return 0, io.ErrUnexpectedEOF
}

func (s *slowSeedImage) Close() error {
	s.closed.Add(1)

	return nil
}

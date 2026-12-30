package simplestreams

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/image"
	testingnet "github.com/FuturFusion/operations-center/internal/util/testing/net"
)

func TestSimplestreams_GetFile_closesBody(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		statusCode int

		assertErr      require.ErrorAssertionFunc
		wantOpenBodies int
	}{
		{
			name:       "success - caller closes the body",
			statusCode: http.StatusOK,

			assertErr:      require.NoError,
			wantOpenBodies: 1,
		},
		{
			name:       "error - wrong status code",
			statusCode: http.StatusNotFound,

			assertErr:      require.Error,
			wantOpenBodies: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.statusCode)
				_, _ = w.Write([]byte("some text"))
			}))
			t.Cleanup(svr.Close)

			tracker := &testingnet.BodyTracker{}
			s := &simplestreams{client: &http.Client{Transport: tracker}, stallTimeout: defaultStallTimeout}

			// Run test
			body, err := s.GetFile(t.Context(), image.IncusImageSource{Name: "one", URL: svr.URL}, "file.tar.xz")
			t.Cleanup(func() { closeBody(body) })

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantOpenBodies, tracker.Open(), "number of open response bodies")
		})
	}
}

func TestSimplestreams_stalledSource(t *testing.T) {
	t.Parallel()

	stallBeforeHeader := func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}

	stallInBody := func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{"))
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}

	getImageList := func(ctx context.Context, s *simplestreams, source image.IncusImageSource) error {
		_, err := s.GetImageList(ctx, source)
		return err
	}

	getFile := func(ctx context.Context, s *simplestreams, source image.IncusImageSource) error {
		body, err := s.GetFile(ctx, source, "file.tar.xz")
		if err != nil {
			return err
		}

		defer body.Close()

		_, err = io.ReadAll(body)

		return err
	}

	tests := []struct {
		name    string
		handler http.HandlerFunc
		call    func(ctx context.Context, s *simplestreams, source image.IncusImageSource) error
	}{
		{
			name:    "image list - no response",
			handler: stallBeforeHeader,
			call:    getImageList,
		},
		{
			name:    "image list - body stalls",
			handler: stallInBody,
			call:    getImageList,
		},
		{
			name:    "file - no response",
			handler: stallBeforeHeader,
			call:    getFile,
		},
		{
			name:    "file - body stalls",
			handler: stallInBody,
			call:    getFile,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			svr := httptest.NewServer(tc.handler)
			t.Cleanup(svr.Close)

			s := &simplestreams{client: http.DefaultClient, stallTimeout: 100 * time.Millisecond}

			// Run test
			err := tc.call(t.Context(), s, image.IncusImageSource{Name: "one", URL: svr.URL})

			// Assert
			require.ErrorIs(t, err, errStalled, "The request to a stalled source stops")
			require.NotErrorIs(t, err, context.Canceled, "A stall is not reported as a canceled refresh")
		})
	}
}

func TestSimplestreams_GetFile_slowDownload(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		// Setup
		content := []byte("some text")
		s := &simplestreams{
			client: &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       &slowBody{ctx: req.Context(), content: bytes.NewReader(content), delay: defaultStallTimeout / 2},
				}, nil
			})},
			stallTimeout: defaultStallTimeout,
		}

		// Run test
		start := time.Now()
		body, err := s.GetFile(t.Context(), image.IncusImageSource{Name: "one", URL: "http://localhost"}, "file.tar.xz")
		require.NoError(t, err)

		time.Sleep(2 * defaultStallTimeout)
		got, err := io.ReadAll(body)

		// Assert
		require.NoError(t, err, "Neither a slow source nor a slow consumer is a stall")
		require.Equal(t, content, got, "The file is complete")
		require.Greater(t, time.Since(start), 4*defaultStallTimeout, "The total time is not limited")
		require.NoError(t, body.Close())
	})
}

type roundTripperFunc func(req *http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// slowBody returns one byte after each delay.
type slowBody struct {
	ctx     context.Context
	content io.Reader
	delay   time.Duration
}

func (b *slowBody) Read(p []byte) (int, error) {
	select {
	case <-b.ctx.Done():
		return 0, b.ctx.Err()

	case <-time.After(b.delay):
		return b.content.Read(p[:1])
	}
}

func (b *slowBody) Close() error {
	return nil
}

func closeBody(body io.Closer) {
	if body != nil {
		_ = body.Close()
	}
}

package simplestreams

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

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
			s := &simplestreams{client: &http.Client{Transport: tracker}}

			// Run test
			body, err := s.GetFile(t.Context(), image.IncusImageSource{Name: "one", URL: svr.URL}, "file.tar.xz")
			t.Cleanup(func() { closeBody(body) })

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantOpenBodies, tracker.Open(), "number of open response bodies")
		})
	}
}

func closeBody(body io.Closer) {
	if body != nil {
		_ = body.Close()
	}
}

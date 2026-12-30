package updateserver

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	testingnet "github.com/FuturFusion/operations-center/internal/util/testing/net"
)

func TestUpdateServer_GetUpdateFileByFilenameUnverified_closesBody(t *testing.T) {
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
			s := New(svr.URL, "", false, tokenProviderFunc(func(context.Context) (string, error) { return "", nil }))
			s.client = &http.Client{Transport: tracker}

			// Run test
			body, _, err := s.GetUpdateFileByFilenameUnverified(t.Context(), provisioning.Update{URL: "/1"}, "one.txt")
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

type tokenProviderFunc func(ctx context.Context) (string, error)

func (f tokenProviderFunc) GetToken(ctx context.Context) (string, error) {
	return f(ctx)
}

package api

import (
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Not parallel, since it changes serverShutdownTimeout.
func TestShutdownServer_requestWithoutBody(t *testing.T) {
	oldTimeout := serverShutdownTimeout
	serverShutdownTimeout = 100 * time.Millisecond
	t.Cleanup(func() {
		serverShutdownTimeout = oldTimeout
	})

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	server := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("ok"))
		}),
	}

	go func() {
		_ = server.Serve(listener)
	}()

	// A client, which sends the headers of a request, but not its body.
	conn, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	defer func() {
		_ = conn.Close()
	}()

	_, err = fmt.Fprintf(conn, "POST / HTTP/1.1\r\nHost: test\r\nContent-Length: 1000\r\n\r\n")
	require.NoError(t, err)

	// Wait for the request to be read, so the connection is active.
	time.Sleep(100 * time.Millisecond)

	// Run test
	start := time.Now()
	err = shutdownServer(t.Context(), server)

	// Assert
	require.NoError(t, err)
	require.Less(t, time.Since(start), 5*time.Second)
}

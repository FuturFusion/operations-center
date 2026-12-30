package api

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	hostenv "github.com/FuturFusion/operations-center/internal/environment"
	"github.com/FuturFusion/operations-center/internal/environment/mock"
	"github.com/FuturFusion/operations-center/internal/lifecycle"
	apisystem "github.com/FuturFusion/operations-center/shared/api/system"
)

func TestDaemon_Start_holdUntilDatabaseRegistered(t *testing.T) {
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

	internalConfig := config.InternalConfig{
		IsBackgroundTasksDisabled: true,
		SourcePollSkipFirst:       true,
	}

	client := &http.Client{
		Timeout: 20 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", env.GetUnixSocket())
			},
		},
	}

	getStatus := func(path string) (int, error) {
		resp, err := client.Get("http://unix" + path)
		if err != nil {
			return 0, err
		}

		return resp.StatusCode, resp.Body.Close()
	}

	// The stored security configuration differs from the provisional one of the next start.
	config.InitTest(t, env, nil, internalConfig)

	previous := NewDaemon(t.Context(), env)
	stopPrevious := sync.OnceValue(func() error { return previous.Stop(context.Background()) })

	t.Cleanup(func() { _ = stopPrevious() })

	require.NoError(t, previous.Start(t.Context()))
	require.NoError(t, config.UpdateSecurity(t.Context(), apisystem.SecurityPut{
		TrustedTLSClientCertFingerprints: []string{"b7e23ec29af22b0b4e41da31e868d57226121c84b8e2ff1c5d5d0f2d3c4b5a69"},
		TrustedHTTPSProxies:              []string{"192.0.2.1"},
	}))
	require.NoError(t, stopPrevious())

	config.InitTest(t, env, nil, internalConfig)

	type result struct {
		status int
		err    error
	}

	var probe result

	held := make(chan result, 1)

	// Loading the shared configuration emits this signal after the security update signal and before the database is registered.
	probeOnce := sync.OnceFunc(func() {
		go func() {
			status, err := getStatus("/1.0/provisioning/updates")
			held <- result{status: status, err: err}
		}()

		probe.status, probe.err = getStatus("/1.0")
	})
	lifecycle.SecurityTrustedHTTPSProxiesUpdateSignal.AddListener(func(context.Context, []string) { probeOnce() }, t.Name())
	t.Cleanup(func() { lifecycle.SecurityTrustedHTTPSProxiesUpdateSignal.RemoveListener(t.Name()) })

	d := NewDaemon(t.Context(), env)

	t.Cleanup(func() { _ = d.Stop(context.Background()) })

	// Run test
	startErr := d.Start(t.Context())
	probeOnce()

	heldResult := <-held

	// Assert
	require.NoError(t, startErr)
	require.NoError(t, probe.err)
	require.Equal(t, http.StatusServiceUnavailable, probe.status, "expect the daemon to be starting until the database is registered")
	require.NoError(t, heldResult.err)
	require.Equal(t, http.StatusOK, heldResult.status, "expect the held request to be served once the database is registered")
}

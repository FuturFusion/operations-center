package e2e

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/FuturFusion/incus-redfish-proxy/redfishproxy"
	"github.com/stretchr/testify/require"
)

// startRedfishProxy serves an in-process Redfish proxy with the given profile
// for the given Incus instance on an ephemeral host port and returns the
// endpoint URL, at which the proxy is reachable from inside the
// Operations Center VM. A profile that streams the media mounts it below
// mediaDir.
func startRedfishProxy(t *testing.T, instanceName string, profile string, mediaDir string) string {
	t.Helper()

	stop := timeTrack(t)
	defer stop()

	hostAddress := redfishProxyHostAddress(t)

	// The proxy needs to talk to the same Incus remote and project as the incus
	// CLI used by the tests, otherwise it does not find the instance.
	handler, err := redfishproxy.NewHandler(redfishproxy.Config{
		InstanceName: instanceName,
		Remote:       mustRun(t, `incus remote get-default`).OutputTrimmed(),
		Project:      mustRun(t, `incus project get-current`).OutputTrimmed(),
		// Virtual media is served by Operations Center with its own certificate,
		// the proxy reports VerifyCertificate false for it.
		HTTPClient: &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // nolint: gosec // self signed certificate of the Operations Center under test.
			},
		},
		Context:  t.Context(),
		Profile:  profile,
		MediaDir: mediaDir,
	})
	require.NoErrorf(t, err, "Failed to create Redfish proxy handler for %q", instanceName)

	// Operations Center pins this certificate during the connection test and then
	// derives the expected server name from it, preferring the first DNS SAN over
	// the first IP SAN. The certificate therefore contains the address, at which the
	// Operations Center VM reaches the proxy, as its only SAN.
	tlsCert, _ := mustGenerateSelfSignedCertificate(t, hostAddress, "incus-redfish-proxy")

	// Bind on all the interfaces, since the address, at which the
	// Operations Center VM reaches the host, is derived separately.
	listener, err := net.Listen("tcp", "0.0.0.0:0")
	require.NoError(t, err, "Failed to listen for the Redfish proxy")

	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	require.True(t, ok, "Failed to get the port of the Redfish proxy listener")

	port := strconv.Itoa(tcpAddr.Port)
	server := &http.Server{
		Handler:           handler,
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{tlsCert}},
		ReadHeaderTimeout: strechedTimeout(10 * time.Second),
	}

	t.Cleanup(func() {
		if noCleanup || (noCleanupOnError && t.Failed()) {
			return
		}

		// In t.Cleanup, t.Context() is already cancelled, so we need a detached context.
		ctx, cancel := context.WithTimeout(context.Background(), strechedTimeout(30*time.Second))
		defer cancel()

		err := server.Shutdown(ctx)
		if err != nil {
			t.Errorf("Failed to shut down the Redfish proxy for %q: %v", instanceName, err)
		}
	})

	go func() {
		err := server.ServeTLS(listener, "", "")
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("Redfish proxy for %q stopped unexpectedly: %v", instanceName, err)
		}
	}()

	endpoint := "https://" + net.JoinHostPort(hostAddress, port)

	ctx, cancel := context.WithTimeout(t.Context(), strechedTimeout(10*time.Second))
	defer cancel()

	err = waitForTCPPort(ctx, t, net.JoinHostPort("127.0.0.1", port), 100*time.Millisecond)
	require.NoErrorf(t, err, "Redfish proxy for %q did not come up", instanceName)

	mustAssertRedfishProxyReachable(t, endpoint, instanceName, profile)

	t.Logf("Redfish proxy for %q with profile %q is listening on %s", instanceName, profile, endpoint)

	return endpoint
}

// mustAssertRedfishProxyReachable verifies, that the Redfish proxy answers the
// service root, which is the first resource requested by a Redfish client, and
// the computer system of the instance, which is the first resource requiring
// the proxy to talk to Incus. This distinguishes a broken proxy from a proxy,
// which is not reachable from inside the Operations Center VM. The model of the
// computer system names the profile, so a proxy without support for the
// profile is reported before the deployment starts.
func mustAssertRedfishProxyReachable(t *testing.T, endpoint string, instanceName string, profile string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), strechedTimeout(10*time.Second))
	defer cancel()

	// The certificate is pinned by Operations Center, not by this smoke test.
	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // nolint: gosec // self signed certificate of the test's own proxy.
		},
	}

	mustGetRedfishResource(ctx, t, client, endpoint, "/redfish/v1/")

	body := mustGetRedfishResource(ctx, t, client, endpoint, fmt.Sprintf("/redfish/v1/Systems/%s", instanceName))

	var system struct {
		Model string
	}

	err := json.Unmarshal(body, &system)
	require.NoError(t, err, "expect the computer system to be valid JSON")
	require.Equal(t, redfishProxyModel(profile), system.Model, "expect the Redfish proxy to run with profile %q", profile)
}

// mustGetRedfishResource returns the body of a Redfish resource served by the proxy.
func mustGetRedfishResource(ctx context.Context, t *testing.T, client *http.Client, endpoint string, resource string) []byte {
	t.Helper()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+resource, nil)
	require.NoError(t, err)

	resp, err := client.Do(req)
	require.NoErrorf(t, err, "Redfish proxy at %q is not answering", endpoint)

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	err = resp.Body.Close()
	require.NoError(t, err)

	require.Equalf(t, http.StatusOK, resp.StatusCode, "expect the Redfish proxy to serve %q, got: %s", resource, body)

	return body
}

// redfishProxyHostAddress returns the address of the e2e host, at which the
// in-process Redfish proxy is reachable from inside the Operations Center VM.
func redfishProxyHostAddress(t *testing.T) string {
	t.Helper()

	if bmcProxyAddress != "" {
		return bmcProxyAddress
	}

	return e2eHostAddress(t)
}

// redfishProxyMediaDir returns the directory, below which the Redfish proxy of
// an instance mounts streamed media. The default of the proxy is only writable
// by root. Each instance gets its own directory, since the proxy uses fixed
// names within it.
func redfishProxyMediaDir(tmpDir string, instanceName string) string {
	return filepath.Join(tmpDir, "redfish-proxy-media", instanceName)
}

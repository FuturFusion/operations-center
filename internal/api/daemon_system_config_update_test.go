package api_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	incustls "github.com/lxc/incus/v7/shared/tls"
	"github.com/stretchr/testify/require"

	restapi "github.com/FuturFusion/operations-center/internal/api"
	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/environment"
	"github.com/FuturFusion/operations-center/internal/environment/mock"
	testingnet "github.com/FuturFusion/operations-center/internal/util/testing/net"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestSystemConfigUpdate(t *testing.T) {
	if testing.Short() {
		t.Skip("System config update tests are slow")
	}

	err := os.Setenv("OPERATIONS_CENTER_DISABLE_BACKGROUND_TASKS", "true")
	require.NoError(t, err)

	// Setup
	ctx := context.Background()
	tmpDir := t.TempDir()

	// Add dummy server.crt.
	f, err := os.Create(filepath.Join(tmpDir, "server.crt"))
	require.NoError(t, err)
	err = f.Close()
	require.NoError(t, err)

	// Setup client certificate
	certPEM, keyPEM, err := incustls.GenerateMemCert(true, false)
	require.NoError(t, err)

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)

	certFingerprint := incustls.CertFingerprint(cert.Leaf)

	// Setup OIDC mock service.
	oidcProvider, accessTokens := setupMockOIDC(t)

	openFGAEndpoint, openFGAStoreID := setupOpenFGA(t)

	env := &mock.EnvironmentMock{
		OSFunc: func() environment.OS { return environment.OSOther },
		HasIncusOSStateDirFunc: func() bool {
			return false
		},
		GetUnixSocketFunc: func() string {
			return filepath.Join(tmpDir, "unix.socket")
		},
		VarDirFunc: func() string {
			return tmpDir
		},
		CacheDirFunc: func() string {
			return tmpDir
		},
		UsrShareDirFunc: func() string {
			return tmpDir
		},
		GetTokenFunc: func(ctx context.Context) (string, error) {
			return "", nil
		},
		ClusteredFunc: func() bool { return false },
	}

	// Setup daemon with empty (default) configuration for actual tests.
	config.InitTest(t, env, nil, config.InternalConfig{
		IsBackgroundTasksDisabled: true,
		SourcePollSkipFirst:       true,
	})

	d := restapi.NewDaemon(ctx, env)
	err = d.Start(ctx)
	t.Cleanup(func() {
		err = d.Stop(context.Background())
		require.NoError(t, err)
	})

	require.NoError(t, err)

	// Prepare clients for TCP and unix socket.
	tcpClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true,
			},
		},
	}

	socketClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
				return net.Dial("unix", filepath.Join(tmpDir, "unix.socket"))
			},
		},
	}

	// Switch between two ports back and forth.
	ports := []string{testingnet.FreePort(t, ""), testingnet.FreePort(t, "")}
	openFGAInitialized := false
	for i := range 4 {
		port := ports[i%2]

		t.Log(`1. Expect error over http with no rest port defined`)
		req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("https://localhost:%s/1.0", port), http.NoBody)
		require.NoError(t, err)
		resp, err := tcpClient.Do(req)
		require.Error(t, err)
		if resp != nil {
			// Make linter happy.
			_ = resp.Body.Close()
		}

		t.Log(`2. Update network configuration, listen on the current port`)
		req, err = http.NewRequest(http.MethodPut, "http://unix.socket/1.0/system/network", bytes.NewBufferString(fmt.Sprintf(`{
  "rest_server_address": "%[1]s:%[2]s",
  "address": "https://127.0.0.1:%[2]s"
}
`, testingnet.LocalhostIP(t), port)))
		require.NoError(t, err)
		req.Header.Add("Content-Type", "application/json")
		resp, err = socketClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		req, err = http.NewRequest(http.MethodGet, "http://unix.socket/1.0/provisioning/servers/operations-center", http.NoBody)
		require.NoError(t, err)
		resp, err = socketClient.Do(req)
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		var serverResponse struct {
			Metadata api.ServerFull `json:"metadata"`
		}

		err = json.Unmarshal(body, &serverResponse)
		require.NoError(t, err)
		require.Equal(t, "https://127.0.0.1:"+port, serverResponse.Metadata.PublicConnectionURL, "expect the server record to follow the updated public address")

		// Expect unauthorized over http without trusted credentials.
		req, err = http.NewRequest(http.MethodGet, fmt.Sprintf("https://localhost:%s/1.0/provisioning/clusters", port), http.NoBody)
		require.NoError(t, err)
		resp, err = tcpClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode)

		t.Log(`3. Update trusted TLS client certificates`)
		req, err = http.NewRequest(http.MethodPut, "http://unix.socket/1.0/system/security", bytes.NewBufferString(`{
  "trusted_tls_client_cert_fingerprints": [ "`+certFingerprint+`" ]
}
`))
		require.NoError(t, err)
		req.Header.Add("Content-Type", "application/json")
		resp, err = socketClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		// Expect successful call with client certificate.
		tcpClient = &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					Certificates:       []tls.Certificate{cert},
					InsecureSkipVerify: true,
				},
			},
		}

		req, err = http.NewRequest(http.MethodGet, fmt.Sprintf("https://localhost:%s/1.0/provisioning/clusters", port), http.NoBody)
		require.NoError(t, err)
		resp, err = tcpClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		t.Log(`4. Expect unauthorized with user "admin" without OIDC configuration`)
		tcpClient = &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					InsecureSkipVerify: true,
				},
			},
		}

		req, err = http.NewRequest(http.MethodGet, fmt.Sprintf("https://localhost:%s/1.0/provisioning/clusters", port), http.NoBody)
		require.NoError(t, err)
		req.Header.Add("Authorization", "Bearer "+accessTokens[admin])
		resp, err = tcpClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode)

		t.Log(`5. Add OIDC configuration`)
		req, err = http.NewRequest(http.MethodPut, "http://unix.socket/1.0/system/security", bytes.NewBufferString(`{
  "oidc": {
    "issuer": "`+oidcProvider.Issuer()+`",
    "client_id": "`+oidcProvider.ClientID+`",
    "scope": "openid,offline_access,email"
  }
}
`))
		require.NoError(t, err)
		req.Header.Add("Content-Type", "application/json")
		resp, err = socketClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		// Expect successful call with user "admin" and OIDC configuration set.
		tcpClient = &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					InsecureSkipVerify: true,
				},
			},
		}

		req, err = http.NewRequest(http.MethodGet, fmt.Sprintf("https://localhost:%s/1.0/provisioning/clusters", port), http.NoBody)
		require.NoError(t, err)
		req.Header.Add("Authorization", "Bearer "+accessTokens[admin])
		resp, err = tcpClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		t.Log(`6. Add OpenFGA configuration`)
		// Add it using user "viewer", which works now, since no authorization is happening.
		req, err = http.NewRequest(http.MethodPut, fmt.Sprintf("https://localhost:%s/1.0/system/security", port), bytes.NewBufferString(`{
  "oidc": {
    "issuer": "`+oidcProvider.Issuer()+`",
    "client_id": "`+oidcProvider.ClientID+`",
    "scope": "openid,offline_access,email"
  },
  "openfga": {
    "api_token": "dummy",
    "api_url": "`+openFGAEndpoint+`",
    "store_id": "`+openFGAStoreID+`"
  },
  "trusted_tls_client_cert_fingerprints": [ "dummy" ]
}
`))
		require.NoError(t, err)
		req.Header.Add("Content-Type", "application/json")
		req.Header.Add("Authorization", "Bearer "+accessTokens[viewer])
		resp, err = tcpClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		_ = resp.Body.Close()

		// With OpenFGA now configured, we need to add the permission tuples to the
		// store on the first run.
		if !openFGAInitialized {
			setupOpenFGATuples(t, openFGAEndpoint, openFGAStoreID)
			openFGAInitialized = true
		}

		// Expect successful call with viewer if OIDC and OpenFGA configuration set.
		tcpClient = &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					InsecureSkipVerify: true,
				},
			},
		}

		req, err = http.NewRequest(http.MethodGet, fmt.Sprintf("https://localhost:%s/1.0/provisioning/clusters", port), http.NoBody)
		require.NoError(t, err)
		req.Header.Add("Authorization", "Bearer "+accessTokens[viewer])
		resp, err = tcpClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		// Expect PUT to fail now, since user "viewer" is not allowed to update security settings.
		req, err = http.NewRequest(http.MethodPut, fmt.Sprintf("https://localhost:%s/1.0/system/security", port), bytes.NewBufferString(`{
  "oidc": {
    "issuer": "`+oidcProvider.Issuer()+`",
    "client_id": "`+oidcProvider.ClientID+`",
    "scope": "openid,offline_access,email"
  },
  "openfga": {
    "api_token": "dummy",
    "api_url": "`+openFGAEndpoint+`",
    "store_id": "`+openFGAStoreID+`"
  }
}
`))
		require.NoError(t, err)
		req.Header.Add("Content-Type", "application/json")
		req.Header.Add("Authorization", "Bearer "+accessTokens[viewer])
		resp, err = tcpClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusForbidden, resp.StatusCode)

		// Removing the OpenFGA configuration gives all OIDC users unrestricted
		// access. Only an admin may do this.
		req, err = http.NewRequest(http.MethodPut, fmt.Sprintf("https://localhost:%s/1.0/system/security", port), bytes.NewBufferString(`{
  "oidc": {
    "issuer": "`+oidcProvider.Issuer()+`",
    "client_id": "`+oidcProvider.ClientID+`",
    "scope": "openid,offline_access,email"
  }
}
`))
		require.NoError(t, err)
		req.Header.Add("Content-Type", "application/json")
		req.Header.Add("Authorization", "Bearer "+accessTokens[operator])
		resp, err = tcpClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusForbidden, resp.StatusCode, "expect operator not to be able to remove the OpenFGA config")

		t.Log(`7. Expect bad request for an unreachable OIDC issuer or OpenFGA server`)
		unreachableEndpoint := "http://" + net.JoinHostPort("127.0.0.1", testingnet.FreePort(t, "127.0.0.1"))

		req, err = http.NewRequest(http.MethodPut, "http://unix.socket/1.0/system/security", bytes.NewBufferString(`{
  "oidc": {
    "issuer": "`+unreachableEndpoint+`",
    "client_id": "`+oidcProvider.ClientID+`",
    "scopes": "openid,offline_access,email"
  },
  "openfga": {
    "api_token": "dummy",
    "api_url": "`+openFGAEndpoint+`",
    "store_id": "`+openFGAStoreID+`"
  }
}
`))
		require.NoError(t, err)
		req.Header.Add("Content-Type", "application/json")
		resp, err = socketClient.Do(req)
		require.NoError(t, err)
		body, err = io.ReadAll(resp.Body)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp.StatusCode, "expect a validation error for an unreachable OIDC issuer")
		require.Contains(t, string(body), "Failed to reach OIDC issuer")
		require.NotContains(t, string(body), "connection refused", "expect the cause to be kept out of the response")

		req, err = http.NewRequest(http.MethodPut, "http://unix.socket/1.0/system/security", bytes.NewBufferString(`{
  "oidc": {
    "issuer": "`+oidcProvider.Issuer()+`",
    "client_id": "`+oidcProvider.ClientID+`",
    "scopes": "openid,offline_access,email"
  },
  "openfga": {
    "api_token": "dummy",
    "api_url": "`+unreachableEndpoint+`",
    "store_id": "`+openFGAStoreID+`"
  }
}
`))
		require.NoError(t, err)
		req.Header.Add("Content-Type", "application/json")
		resp, err = socketClient.Do(req)
		require.NoError(t, err)
		body, err = io.ReadAll(resp.Body)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp.StatusCode, "expect a validation error for an unreachable OpenFGA server")
		require.Contains(t, string(body), "Failed to reach OpenFGA")
		require.NotContains(t, string(body), "connection refused", "expect the cause to be kept out of the response")

		req, err = http.NewRequest(http.MethodGet, "http://unix.socket/1.0/system/security", http.NoBody)
		require.NoError(t, err)
		resp, err = socketClient.Do(req)
		require.NoError(t, err)
		body, err = io.ReadAll(resp.Body)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Contains(t, string(body), oidcProvider.Issuer(), "expect the rejected updates to keep the previous OIDC issuer")
		require.Contains(t, string(body), openFGAEndpoint, "expect the rejected updates to keep the previous OpenFGA API URL")
		require.NotContains(t, string(body), unreachableEndpoint, "expect the rejected updates not to be applied")

		req, err = http.NewRequest(http.MethodGet, fmt.Sprintf("https://localhost:%s/1.0/provisioning/clusters", port), http.NoBody)
		require.NoError(t, err)
		req.Header.Add("Authorization", "Bearer "+accessTokens[viewer])
		resp, err = tcpClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, "expect OpenFGA to still authorize the viewer")

		t.Log(`8. Reset security config with user "admin`)
		req, err = http.NewRequest(http.MethodPut, fmt.Sprintf("https://localhost:%s/1.0/system/security", port), bytes.NewBufferString(`{}`))
		require.NoError(t, err)
		req.Header.Add("Content-Type", "application/json")
		req.Header.Add("Authorization", "Bearer "+accessTokens[admin])
		resp, err = tcpClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		t.Log(`9. Update the settings with the ETag, a stale one is refused, none is accepted`)
		etagPut := func(etag string, scriptlet string) int {
			req, err := http.NewRequest(http.MethodPut, "http://unix.socket/1.0/system/settings", bytes.NewBufferString(fmt.Sprintf(`{"server_registration_scriptlet": %q}`, scriptlet)))
			require.NoError(t, err)
			req.Header.Add("Content-Type", "application/json")
			if etag != "" {
				req.Header.Add("If-Match", etag)
			}

			resp, err := socketClient.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()

			return resp.StatusCode
		}

		req, err = http.NewRequest(http.MethodGet, "http://unix.socket/1.0/system/settings", http.NoBody)
		require.NoError(t, err)
		resp, err = socketClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		etag := resp.Header.Get("ETag")
		require.NotEmpty(t, etag)

		require.Equal(t, http.StatusOK, etagPut(etag, "def server_registration(candidate):\n  pass\n"))
		require.Equal(t, http.StatusPreconditionFailed, etagPut(etag, ""))
		require.Equal(t, http.StatusOK, etagPut("", ""))

		t.Log(`10. Reset network config over unix socket`)
		req, err = http.NewRequest(http.MethodPut, "http://unix.socket/1.0/system/network", bytes.NewBufferString(`{}`))
		require.NoError(t, err)
		req.Header.Add("Content-Type", "application/json")
		resp, err = socketClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
	}
}

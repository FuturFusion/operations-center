package provisioning

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
)

func TestCmdChannelShow_run(t *testing.T) {
	t.Parallel()

	writeResponse := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
	}

	tests := []struct {
		name          string
		tokensHandler http.HandlerFunc

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "with tokens",
			tokensHandler: writeResponse(http.StatusOK, `{"type":"sync","status":"Success","status_code":200,"metadata":[
				{"uuid":"b32d0079-c48b-4957-b1cb-bef54125c861","description":"assigned","channel":"stable"},
				{"uuid":"0dd4e2b3-0fb4-4d2b-9a8c-7a2f8a3c9d51","description":"other","channel":"testing"}
			]}`),

			assertErr: require.NoError,
		},
		{
			name:          "tokens forbidden",
			tokensHandler: writeResponse(http.StatusForbidden, `{"type":"error","error":"Forbidden","error_code":403}`),

			assertErr: require.NoError,
		},
		{
			name:          "error - tokens internal server error",
			tokensHandler: writeResponse(http.StatusInternalServerError, `{"type":"error","error":"boom","error_code":500}`),

			assertErr: errassert.Contains("boom"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			mux := http.NewServeMux()
			mux.HandleFunc("GET /1.0/provisioning/channels/stable", writeResponse(http.StatusOK, `{"type":"sync","status":"Success","status_code":200,"metadata":
				{"name":"stable","description":"stable channel","last_updated":"2025-01-01T00:00:00Z"}}`))
			mux.HandleFunc("GET /1.0/provisioning/clusters", writeResponse(http.StatusOK, `{"type":"sync","status":"Success","status_code":200,"metadata":
				[{"name":"cluster1","connection_url":"https://cluster1:8443"}]}`))
			mux.HandleFunc("GET /1.0/provisioning/servers", writeResponse(http.StatusOK, `{"type":"sync","status":"Success","status_code":200,"metadata":
				[{"name":"server1","connection_url":"https://server1:8443"}]}`))
			mux.HandleFunc("GET /1.0/provisioning/tokens", tc.tokensHandler)
			mux.HandleFunc("GET /1.0/provisioning/updates", writeResponse(http.StatusOK, `{"type":"sync","status":"Success","status_code":200,"metadata":
				[{"uuid":"8a3f6a35-1b7c-4d5e-9f0a-2c4b6d8e0f12","origin":"linuxcontainers.org","version":"202501010000"}]}`))

			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)

			ocClient, err := client.New(srv.URL)
			require.NoError(t, err)

			c := &cmdChannelShow{ocClient: &ocClient}
			cmd := &cobra.Command{}
			cmd.SetContext(t.Context())

			// Run test
			err = c.run(cmd, []string{"stable"})

			// Assert
			tc.assertErr(t, err, "channel show with tokens response: %s", tc.name)
		})
	}
}

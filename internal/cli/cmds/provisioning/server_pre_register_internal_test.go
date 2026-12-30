package provisioning

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestCmdServerPreRegister_channel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string

		wantChannel string
	}{
		{
			name: "without channel, the server selects the default channel",
			args: []string{"server1"},

			wantChannel: "",
		},
		{
			name: "with channel",
			args: []string{"server1", "--channel", "testing"},

			wantChannel: "testing",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var servers []api.ServerPost
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var server api.ServerPost
				_ = json.NewDecoder(r.Body).Decode(&server)
				servers = append(servers, server)
				_, _ = w.Write([]byte(`{"type":"sync","status":"Success","status_code":200,"metadata":{}}`))
			}))
			t.Cleanup(srv.Close)

			ocClient, err := client.New(srv.URL)
			require.NoError(t, err)

			cmd := (&cmdServerPreRegister{ocClient: &ocClient}).Command()
			cmd.SetArgs(tc.args)

			// Run test
			err = cmd.Execute()

			// Assert
			require.NoError(t, err)
			require.Equal(t, []api.ServerPost{{Name: "server1", ServerPut: api.ServerPut{Channel: tc.wantChannel}}}, servers)
		})
	}
}

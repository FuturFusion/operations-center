package provisioning

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/client"
)

func TestServerDeployRecordBMCFlag(t *testing.T) {
	t.Parallel()

	// Setup
	deploy := cmdServerDeploy{}

	// Run test
	flag := deploy.Command().Flags().Lookup("record-bmc")

	// Assert
	require.NotNil(t, flag, "the flag exists")
	require.True(t, flag.Hidden, "the flag is a development feature and not listed in the help")
	require.Contains(t, flag.Usage, "for development")
}

func TestServerDeployRecordBMCRequest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string

		wantQuery url.Values
		wantNotes string
	}{
		{
			name: "with flag",
			args: []string{"one", "b32d0079-c48b-4957-b1cb-bef54125c861", "default", "--record-bmc"},

			wantQuery: url.Values{"record_bmc": {"true"}},
			wantNotes: bmcRecordingNote + "\n",
		},
		{
			name: "without flag",
			args: []string{"one", "b32d0079-c48b-4957-b1cb-bef54125c861", "default"},

			wantQuery: url.Values{},
			wantNotes: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var (
				gotRequests []string
				gotQuery    url.Values
			)

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotRequests = append(gotRequests, r.Method+" "+r.URL.Path)
				gotQuery = r.URL.Query()

				_, _ = w.Write([]byte(`{"type":"sync","status":"Success","status_code":200}`))
			}))
			t.Cleanup(server.Close)

			ocClient, err := client.New(server.URL)
			require.NoError(t, err)

			deploy := cmdServerDeploy{ocClient: &ocClient}
			cmd := deploy.Command()
			cmd.SetArgs(tc.args)

			var notes bytes.Buffer
			cmd.SetErr(&notes)

			// Run test
			err = cmd.ExecuteContext(t.Context())

			// Assert
			require.NoError(t, err)
			require.Equal(t, []string{"POST /1.0/provisioning/servers/one/:deploy"}, gotRequests, "the deployment is requested once")
			require.Equal(t, tc.wantQuery, gotQuery, "the flag sets the query parameter")
			require.Equal(t, tc.wantNotes, notes.String(), "the limitations are only shown with the flag")
		})
	}
}

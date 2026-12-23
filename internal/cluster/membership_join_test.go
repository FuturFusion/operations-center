package cluster_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	incustls "github.com/lxc/incus/v7/shared/tls"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/cluster"
	membershipapi "github.com/FuturFusion/operations-center/internal/cluster/api"
	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	envMock "github.com/FuturFusion/operations-center/internal/environment/mock"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	testingnet "github.com/FuturFusion/operations-center/internal/util/testing/net"
	"github.com/FuturFusion/operations-center/shared/api"
)

// joinerGlobalDB is the global database of a joiner.
type joinerGlobalDB struct {
	cluster.GlobalRaftRepo

	db *sql.DB
}

func (joinerGlobalDB) SchemaVersion() int { return 1 }

func (j joinerGlobalDB) DB() *sql.DB { return j.db }

func TestMembership_Join_error(t *testing.T) {
	// Not parallel, the join updates the global daemon config.
	certPEM, keyPEM, err := incustls.GenerateMemCert(false, true)
	require.NoError(t, err)

	accepted, err := json.Marshal(membershipapi.InternalClusterAcceptResponse{
		PublicKey:         string(certPEM),
		PrivateKey:        string(keyPEM),
		ClientCertificate: "invalid",
		ClientKey:         "invalid",
	})
	require.NoError(t, err)

	const (
		success  = `{"type":"sync","status":"Success","status_code":200,"metadata":{}}`
		rejected = `{"type":"error","error":"Unknown join token","error_code":403}`
		failed   = `{"type":"error","error":"Internal server error","error_code":500}`
	)

	reachable := func(t *testing.T, server *httptest.Server) string {
		t.Helper()

		return server.Listener.Addr().String()
	}

	// A validation error in the chain changes the status code to 400.
	unavailableOnly := func(tt require.TestingT, err error, a ...any) {
		var validationErr domain.ErrValidation

		require.ErrorIs(tt, err, domain.ErrUnavailable, a...)
		require.NotErrorAs(tt, err, &validationErr, a...)
	}

	joinReset := func(tt require.TestingT, err error, a ...any) {
		require.ErrorIs(tt, err, cluster.ErrJoinReset, a...)
	}

	noJoinReset := func(tt require.TestingT, err error, a ...any) {
		require.NotErrorIs(tt, err, cluster.ErrJoinReset, a...)
	}

	tests := []struct {
		name           string
		address        func(t *testing.T, server *httptest.Server) string
		trustResponse  string
		acceptResponse string

		assertErr   require.ErrorAssertionFunc
		wantMessage string
		assertReset require.ErrorAssertionFunc
	}{
		{
			name: "cluster not reachable",
			address: func(t *testing.T, server *httptest.Server) string {
				t.Helper()

				return "127.0.0.1:" + testingnet.FreePort(t, "127.0.0.1")
			},
			trustResponse:  success,
			acceptResponse: success,

			assertErr:   errassert.Is(domain.ErrUnavailable),
			wantMessage: "None of the cluster members in the join token is reachable",
			assertReset: noJoinReset,
		},
		{
			name:           "trust rejected",
			address:        reachable,
			trustResponse:  rejected,
			acceptResponse: success,

			assertErr:   errassert.Is(domain.ErrInvalidArgument),
			wantMessage: "The cluster rejected the join: Unknown join token",
			assertReset: noJoinReset,
		},
		{
			name:           "trust failed",
			address:        reachable,
			trustResponse:  failed,
			acceptResponse: success,

			assertErr:   errassert.Is(domain.ErrUnavailable),
			wantMessage: "The cluster could not process the join",
			assertReset: noJoinReset,
		},
		{
			name:           "accept rejected",
			address:        reachable,
			trustResponse:  success,
			acceptResponse: rejected,

			assertErr:   errassert.Is(domain.ErrInvalidArgument),
			wantMessage: "The cluster rejected the join: Unknown join token",
			assertReset: noJoinReset,
		},
		{
			name:           "accept failed",
			address:        reachable,
			trustResponse:  success,
			acceptResponse: failed,

			assertErr:   errassert.Is(domain.ErrUnavailable),
			wantMessage: "The cluster could not process the join",
			assertReset: noJoinReset,
		},
		{
			name:           "failure after the accept",
			address:        reachable,
			trustResponse:  success,
			acceptResponse: `{"type":"sync","status":"Success","status_code":200,"metadata":` + string(accepted) + `}`,

			assertErr:   unavailableOnly,
			wantMessage: "Failed to join the cluster, this server has been reset to an empty standalone server",
			assertReset: joinReset,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{
				ClusteredFunc:          func() bool { return false },
				HasIncusOSStateDirFunc: func() bool { return false },
			}, nil)

			mux := http.NewServeMux()
			respond := func(pattern string, body string) {
				mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
					var response api.Response
					_ = json.Unmarshal([]byte(body), &response)
					w.WriteHeader(max(response.Code, http.StatusOK))
					_, _ = w.Write([]byte(body))
				})
			}

			respond("POST /internal/membership/{action}", success)
			respond("POST /internal/membership/:trust", tc.trustResponse)
			respond("POST /internal/membership/:accept", tc.acceptResponse)
			respond("/", success)

			server := httptest.NewTLSServer(mux)
			t.Cleanup(server.Close)

			svc := newMembershipServiceWithAddress(t, "192.0.2.5:8443")
			svc.SetGlobalDB(joinerGlobalDB{db: newSQLDB(t)})

			token, err := api.ClusterJoinToken{
				ServerName:         "joiner",
				Secret:             "secret",
				ClusterFingerprint: incustls.CertFingerprint(server.Certificate()),
				ClusterAddresses:   []string{tc.address(t, server)},
			}.String()
			require.NoError(t, err)

			// Run test
			err = svc.Join(t.Context(), api.ClusterJoinPost{ServerName: "joiner", ClusterAddress: "192.0.2.5:8443", Token: token})

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantMessage, domain.UserMessage(err))
			tc.assertReset(t, err, "the daemon only restarts after a reset")
		})
	}
}

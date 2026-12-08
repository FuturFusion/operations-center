package updatefiletarget_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	cowsqldb "github.com/cowsql/go-cowsql/cluster/db"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/updatefiletarget"
	"github.com/FuturFusion/operations-center/internal/util/testing/uuidgen"
)

func TestUpdateFileTarget_GetFile_serverError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		statusCode int

		wantRetryable bool
	}{
		{name: "internal server error", statusCode: http.StatusInternalServerError, wantRetryable: true},
		{name: "bad gateway", statusCode: http.StatusBadGateway, wantRetryable: true},
		{name: "gateway timeout", statusCode: http.StatusGatewayTimeout, wantRetryable: true},
		{name: "not found", statusCode: http.StatusNotFound, wantRetryable: false},
		{name: "forbidden", statusCode: http.StatusForbidden, wantRetryable: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "failed", tc.statusCode)
			}))
			defer server.Close()

			targets := memberfiles.NewTargets(func() memberfiles.Cluster { return fakeCluster{address: server.URL} })
			update := provisioning.Update{UUID: uuidgen.FromPattern(t, "1"), MemberID: 2}

			// Run test
			_, _, err := updatefiletarget.New(targets).GetFile(t.Context(), update, "file")

			// Assert
			var serverErr *client.ServerError
			require.ErrorAs(t, err, &serverErr)
			require.Equal(t, tc.statusCode, serverErr.StatusCode)
			require.Equal(t, tc.wantRetryable, domain.IsRetryableError(err))
		})
	}
}

type fakeCluster struct {
	address string
}

func (f fakeCluster) LocalMemberID() (int64, error) {
	return 1, nil
}

func (f fakeCluster) GetMembersByID(context.Context) (map[int64]cowsqldb.NodeInfo, error) {
	return map[int64]cowsqldb.NodeInfo{2: {Name: "two", Address: f.address, Heartbeat: time.Now()}}, nil
}

func (f fakeCluster) HeartbeatOfflineThreshold() time.Duration {
	return time.Minute
}

func (f fakeCluster) MemberClient(address string) (client.OperationsCenterClient, error) {
	return client.New(address)
}

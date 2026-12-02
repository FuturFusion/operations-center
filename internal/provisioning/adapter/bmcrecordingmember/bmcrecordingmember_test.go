package bmcrecordingmember_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	cowsqldb "github.com/cowsql/go-cowsql/cluster/db"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/bmcrecordingmember"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/shared/api"
)

type fakeCluster struct {
	members    map[int64]cowsqldb.NodeInfo
	membersErr error
}

func (f fakeCluster) LocalMemberID() (int64, error) {
	return 1, nil
}

func (f fakeCluster) GetMembersByID(ctx context.Context) (map[int64]cowsqldb.NodeInfo, error) {
	return f.members, f.membersErr
}

func (f fakeCluster) HeartbeatOfflineThreshold() time.Duration {
	return 20 * time.Second
}

func (f fakeCluster) MemberClient(address string) (client.OperationsCenterClient, error) {
	return client.New(address)
}

func TestBMCRecordingMember_GetAllFromOthers(t *testing.T) {
	t.Parallel()

	// Setup
	var gotURL atomic.Value

	online := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURL.Store(r.URL.String())

		_, _ = w.Write([]byte(`{"type":"sync","status":"Success","status_code":200,"metadata":{"recordings":[{"recording_id":"20261027T081500Z"}]}}`))
	}))
	t.Cleanup(online.Close)

	old := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(old.Close)

	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()

	members := bmcrecordingmember.New(memberfiles.NewTargets(func() memberfiles.Cluster {
		return fakeCluster{members: map[int64]cowsqldb.NodeInfo{
			1: {Name: "m1", Address: "http://192.0.2.1", Heartbeat: time.Now()},
			2: {Name: "m2", Address: online.URL, Heartbeat: time.Now()},
			3: {Name: "m3", Address: down.URL, Heartbeat: time.Now()},
			4: {Name: "m4", Address: old.URL, Heartbeat: time.Now()},
		}}
	}))

	// Run test
	got, err := members.GetAllFromOthers(t.Context(), "one")
	localID, errLocalID := members.LocalMemberID(t.Context())

	// Assert
	require.NoError(t, err)
	require.NoError(t, errLocalID)
	require.Equal(t, int64(1), localID)
	require.Equal(t, "/internal/bmc-recordings/one?local=true", gotURL.Load(), "a member does not ask the other members again")

	byName := map[string]provisioning.BMCRecordingMember{}
	for _, member := range got {
		byName[member.MemberName] = member
	}

	require.Len(t, byName, 3, "this member is not asked")
	require.Equal(t, provisioning.BMCRecordingMember{
		MemberID:   2,
		MemberName: "m2",
		Recordings: []api.BMCRecordingManifest{{RecordingID: "20261027T081500Z"}},
	}, byName["m2"])
	require.ErrorIs(t, byName["m3"].Err, domain.ErrUnavailable)
	require.Error(t, byName["m4"].Err, "an error response does not count as no recordings")
}

func TestBMCRecordingMember_GetAllFromOthersUnknownMembers(t *testing.T) {
	t.Parallel()

	// Setup
	members := bmcrecordingmember.New(memberfiles.NewTargets(func() memberfiles.Cluster {
		return fakeCluster{membersErr: boom.Error}
	}))

	// Run test
	_, err := members.GetAllFromOthers(t.Context(), "one")

	// Assert
	boom.ErrorIs(t, err)
}

package server

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	repoMock "github.com/FuturFusion/operations-center/internal/provisioning/repo/mock"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/internal/util/testing/queue"
	"github.com/FuturFusion/operations-center/internal/util/testing/retrytx"
	"github.com/FuturFusion/operations-center/shared/api"
)

type testBMCRecordingSession struct {
	provisioning.BMCRecorder

	stats       provisioning.BMCRecordingStats
	finalizeErr error
	finalized   []provisioning.ServerDeployment
	interrupted bool
	reasons     []string
}

func (s *testBMCRecordingSession) Interrupt(ctx context.Context, reason string) error {
	s.interrupted = true
	s.reasons = append(s.reasons, reason)

	return s.finalizeErr
}

func (s *testBMCRecordingSession) Interrupted() bool {
	return s.interrupted
}

func (s *testBMCRecordingSession) Stats() provisioning.BMCRecordingStats {
	return s.stats
}

func (s *testBMCRecordingSession) Finalize(ctx context.Context, deployment provisioning.ServerDeployment) error {
	s.finalized = append(s.finalized, deployment)

	return s.finalizeErr
}

func TestServerService_ensureBMCRecordingSession(t *testing.T) {
	t.Parallel()

	const (
		currentID = "20261027T081500Z"
		earlierID = "20261027T071500Z"
	)

	current := &provisioning.ServerDeploymentBMCRecording{ID: currentID}
	sessions := func(id string) func(session *testBMCRecordingSession) map[int64]bmcRecordingSession {
		return func(session *testBMCRecordingSession) map[int64]bmcRecordingSession {
			return map[int64]bmcRecordingSession{7: {id: id, session: session}}
		}
	}

	noSessions := func(*testBMCRecordingSession) map[int64]bmcRecordingSession {
		return map[int64]bmcRecordingSession{}
	}

	tests := []struct {
		name         string
		clustered    bool
		recording    *provisioning.ServerDeploymentBMCRecording
		sessions     func(session *testBMCRecordingSession) map[int64]bmcRecordingSession
		interruptErr error
		openErr      error
		updateErr    error

		wantOpens      int
		wantUpdates    int
		wantSessionIDs map[int64]string
		wantReasons    []string
	}{
		{
			name:      "standalone - opens the recording",
			recording: current,
			sessions:  noSessions,

			wantOpens:      1,
			wantUpdates:    0,
			wantSessionIDs: map[int64]string{7: currentID},
			wantReasons:    nil,
		},
		{
			name:      "standalone - open fails",
			recording: current,
			sessions:  noSessions,
			openErr:   boom.Error,

			wantOpens:      1,
			wantUpdates:    1,
			wantSessionIDs: map[int64]string{},
			wantReasons:    nil,
		},
		{
			name:         "standalone - replaces the session of an earlier deployment",
			recording:    current,
			sessions:     sessions(earlierID),
			interruptErr: boom.Error,

			wantOpens:      1,
			wantUpdates:    0,
			wantSessionIDs: map[int64]string{7: currentID},
			wantReasons:    []string{provisioning.BMCRecordingReasonNotContinued},
		},
		{
			name:      "clustered - keeps the open recording",
			clustered: true,
			recording: current,
			sessions:  sessions(currentID),

			wantOpens:      0,
			wantUpdates:    0,
			wantSessionIDs: map[int64]string{7: currentID},
			wantReasons:    nil,
		},
		{
			name:      "clustered - never opens a recording",
			clustered: true,
			recording: current,
			sessions:  noSessions,

			wantOpens:      0,
			wantUpdates:    1,
			wantSessionIDs: map[int64]string{},
			wantReasons:    nil,
		},
		{
			name:      "clustered - removing the recording from the deployment fails",
			clustered: true,
			recording: current,
			sessions:  noSessions,
			updateErr: boom.Error,

			wantOpens:      0,
			wantUpdates:    1,
			wantSessionIDs: map[int64]string{},
			wantReasons:    nil,
		},
		{
			name:      "clustered - another member removed the recording",
			clustered: true,
			recording: nil,
			sessions:  sessions(currentID),

			wantOpens:      0,
			wantUpdates:    0,
			wantSessionIDs: map[int64]string{},
			wantReasons:    []string{provisioning.BMCRecordingReasonNotContinued},
		},
		{
			name:      "deployment without a recording",
			recording: nil,
			sessions:  noSessions,

			wantOpens:      0,
			wantUpdates:    0,
			wantSessionIDs: map[int64]string{},
			wantReasons:    nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			server := provisioning.Server{
				ID:   7,
				Name: "one",
				StatusInternal: provisioning.ServerStatusInternal{
					Deployment: &provisioning.ServerDeployment{
						State:        api.ServerDeploymentStateApplyBIOS,
						BMCRecording: tc.recording,
					},
				},
			}

			var updates []*provisioning.ServerDeploymentBMCRecording

			serverRepo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return &server, nil
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
					updates = append(updates, server.StatusInternal.Deployment.BMCRecording)

					return tc.updateErr
				},
			}

			repo := &repoMock.BMCRecordingRepoMock{
				OpenFunc: func(ctx context.Context, server provisioning.Server, deployment provisioning.ServerDeployment) (provisioning.BMCRecordingSession, error) {
					return &testBMCRecordingSession{}, tc.openErr
				},
			}

			existing := &testBMCRecordingSession{finalizeErr: tc.interruptErr}

			svc := New(serverRepo, nil, nil, nil, nil, nil, nil, tls.Certificate{}, WithBMCRecordingRepo(repo), WithClustered(func() bool { return tc.clustered }))
			svc.bmcRecordingSessions = tc.sessions(existing)

			// Run test
			svc.ensureBMCRecordingSession(t.Context(), slog.Default(), server)

			// Assert
			ids := map[int64]string{}
			for serverID, session := range svc.bmcRecordingSessions {
				ids[serverID] = session.id
			}

			require.Len(t, repo.OpenCalls(), tc.wantOpens)
			require.Len(t, updates, tc.wantUpdates)
			require.Equal(t, tc.wantSessionIDs, ids, "the open recordings")
			require.Equal(t, tc.wantReasons, existing.reasons, "an unused session is interrupted")
			require.Empty(t, existing.finalized, "an unused session is never finalized")

			for _, recording := range updates {
				require.Nil(t, recording, "the recording is removed from the deployment")
			}
		})
	}
}

func TestServerService_deploymentStepContext_bmcRecording(t *testing.T) {
	t.Parallel()

	const id = "20261027T081500Z"

	tests := []struct {
		name       string
		deployment *provisioning.ServerDeployment

		wantScoped bool
	}{
		{
			name:       "recording of the deployment",
			deployment: &provisioning.ServerDeployment{BMCRecording: &provisioning.ServerDeploymentBMCRecording{ID: id}},

			wantScoped: true,
		},
		{
			name:       "recording of an earlier deployment",
			deployment: &provisioning.ServerDeployment{BMCRecording: &provisioning.ServerDeploymentBMCRecording{ID: "20261027T091500Z"}},

			wantScoped: false,
		},
		{
			name:       "deployment without a recording",
			deployment: &provisioning.ServerDeployment{},

			wantScoped: false,
		},
		{
			name:       "no deployment",
			deployment: nil,

			wantScoped: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			svc := New(nil, nil, nil, nil, nil, nil, nil, tls.Certificate{})
			svc.bmcRecordingSessions[7] = bmcRecordingSession{id: id, session: &testBMCRecordingSession{}}

			// Run test
			ctx, cancel := svc.deploymentStepContext(t.Context(), provisioning.Server{
				ID:             7,
				Name:           "one",
				StatusInternal: provisioning.ServerStatusInternal{Deployment: tc.deployment},
			}, time.Minute)
			defer cancel()

			// Assert
			_, scoped := provisioning.BMCRecordingScopeFromContext(ctx)
			require.Equal(t, tc.wantScoped, scoped, "only the deployment of the session is recorded")
		})
	}
}

func TestServerService_settleBMCRecording(t *testing.T) {
	t.Parallel()

	const id = "20261027T081500Z"

	stats := provisioning.BMCRecordingStats{Exchanges: 3, Bytes: 300, TruncatedExchanges: 1}
	settled := &provisioning.ServerDeploymentBMCRecording{ID: id, Exchanges: 3, Bytes: 300, TruncatedExchanges: 1}

	deployment := func(state api.ServerDeploymentState, recording *provisioning.ServerDeploymentBMCRecording) *provisioning.Server {
		return &provisioning.Server{
			ID:   7,
			Name: "one",
			StatusInternal: provisioning.ServerStatusInternal{
				Deployment: &provisioning.ServerDeployment{
					State:        state,
					BMCRecording: recording,
				},
			},
		}
	}

	tests := []struct {
		name   string
		server *provisioning.Server
		getErr error
		// interrupted is the state of the session before the call.
		interrupted bool

		wantUpdates   int
		wantFinalized []provisioning.ServerDeployment
		wantReasons   []string
		wantSessions  int
	}{
		{
			name:   "success - active deployment gets the counts",
			server: deployment(api.ServerDeploymentStateApplyBIOS, &provisioning.ServerDeploymentBMCRecording{ID: id}),

			wantUpdates:   1,
			wantFinalized: nil,
			wantReasons:   nil,
			wantSessions:  1,
		},
		{
			name:   "success - unchanged counts are not written",
			server: deployment(api.ServerDeploymentStateApplyBIOS, settled),

			wantUpdates:   0,
			wantFinalized: nil,
			wantReasons:   nil,
			wantSessions:  1,
		},
		{
			name:   "success - ended deployment finalizes the recording",
			server: deployment(api.ServerDeploymentStateCompleted, settled),

			wantUpdates:   0,
			wantFinalized: []provisioning.ServerDeployment{{State: api.ServerDeploymentStateCompleted, BMCRecording: settled}},
			wantReasons:   nil,
			wantSessions:  0,
		},
		{
			name:   "success - session of an earlier deployment is closed",
			server: deployment(api.ServerDeploymentStateApplyBIOS, &provisioning.ServerDeploymentBMCRecording{ID: "20261027T091500Z"}),

			wantUpdates:   0,
			wantFinalized: nil,
			wantReasons:   []string{provisioning.BMCRecordingReasonNotContinued},
			wantSessions:  0,
		},
		{
			name:   "success - session without deployment is closed",
			server: &provisioning.Server{ID: 7, Name: "one"},

			wantUpdates:   0,
			wantFinalized: nil,
			wantReasons:   []string{provisioning.BMCRecordingReasonNotContinued},
			wantSessions:  0,
		},
		{
			name:   "success - renamed or deleted server keeps the session",
			getErr: domain.ErrNotFound,

			wantUpdates:   0,
			wantFinalized: nil,
			wantReasons:   nil,
			wantSessions:  1,
		},
		{
			name:   "success - new server with the old name keeps the session",
			server: &provisioning.Server{ID: 8, Name: "one"},

			wantUpdates:   0,
			wantFinalized: nil,
			wantReasons:   nil,
			wantSessions:  1,
		},
		{
			name:        "success - interrupted recording is removed from the deployment",
			server:      deployment(api.ServerDeploymentStateApplyBIOS, &provisioning.ServerDeploymentBMCRecording{ID: id}),
			interrupted: true,

			wantUpdates:   1,
			wantFinalized: nil,
			wantReasons:   []string{provisioning.BMCRecordingReasonWriteFailed},
			wantSessions:  0,
		},
		{
			name:   "error - get server fails",
			getErr: boom.Error,

			wantUpdates:   0,
			wantFinalized: nil,
			wantReasons:   nil,
			wantSessions:  1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			serverRepo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return tc.server, tc.getErr
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
					return nil
				},
			}

			recordingRepo := &repoMock.BMCRecordingRepoMock{
				DeleteAllFunc: func(ctx context.Context, serverID int64) error {
					return nil
				},
			}

			session := &testBMCRecordingSession{stats: stats, interrupted: tc.interrupted}

			svc := New(serverRepo, nil, nil, nil, nil, nil, nil, tls.Certificate{}, WithBMCRecordingRepo(recordingRepo))
			svc.bmcRecordingSessions[7] = bmcRecordingSession{id: id, session: session}

			// Run test
			svc.settleBMCRecording(t.Context(), slog.Default(), 7, "one")

			// Assert
			require.Len(t, serverRepo.UpdateCalls(), tc.wantUpdates, "the counts are only written when they change")
			require.Equal(t, tc.wantFinalized, session.finalized, "the recording is finalized once it is no longer needed")
			require.Equal(t, tc.wantReasons, session.reasons, "a recording that is no longer used is interrupted")
			require.Len(t, svc.bmcRecordingSessions, tc.wantSessions, "a finalized session is dropped")
			require.Empty(t, recordingRepo.DeleteAllCalls(), "a missing name does not prove that the server was deleted")
		})
	}
}

func TestServerService_settleBMCRecording_newDeployment(t *testing.T) {
	const id = "20261027T081500Z"

	earlier := &provisioning.ServerDeploymentBMCRecording{ID: id}
	later := &provisioning.ServerDeploymentBMCRecording{ID: "20261027T091500Z"}

	tests := []struct {
		name string
		// recordings are returned by the reads of the server, in this order.
		recordings []*provisioning.ServerDeploymentBMCRecording
		updateErrs queue.Errs

		wantUpdates []*provisioning.ServerDeploymentBMCRecording
	}{
		{
			name:       "new deployment without a recording",
			recordings: []*provisioning.ServerDeploymentBMCRecording{earlier, nil},

			wantUpdates: []*provisioning.ServerDeploymentBMCRecording{nil},
		},
		{
			name:       "new deployment with a recording",
			recordings: []*provisioning.ServerDeploymentBMCRecording{earlier, later},

			wantUpdates: []*provisioning.ServerDeploymentBMCRecording{later},
		},
		{
			name:       "new deployment before the transaction is retried",
			recordings: []*provisioning.ServerDeploymentBMCRecording{earlier, earlier, later},
			updateErrs: queue.Errs{errors.New("database is locked")},

			wantUpdates: []*provisioning.ServerDeploymentBMCRecording{{ID: id, Exchanges: 3}, later},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			retrytx.Register(t)

			reads := 0
			var updates []*provisioning.ServerDeploymentBMCRecording

			repo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					recording := tc.recordings[reads]
					reads++

					return &provisioning.Server{
						ID:   7,
						Name: name,
						StatusInternal: provisioning.ServerStatusInternal{
							Deployment: &provisioning.ServerDeployment{
								State:        api.ServerDeploymentStateApplyBIOS,
								BMCRecording: recording,
							},
						},
					}, nil
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
					updates = append(updates, server.StatusInternal.Deployment.BMCRecording)

					return tc.updateErrs.PopOrNil(t)
				},
			}

			session := &testBMCRecordingSession{stats: provisioning.BMCRecordingStats{Exchanges: 3}}

			svc := New(repo, nil, nil, nil, nil, nil, nil, tls.Certificate{}, WithBMCRecordingRepo(&repoMock.BMCRecordingRepoMock{}))
			svc.bmcRecordingSessions[7] = bmcRecordingSession{id: id, session: session}

			// Run test
			svc.settleBMCRecording(t.Context(), slog.Default(), 7, "one")

			// Assert
			require.Equal(t, tc.wantUpdates, updates, "a new deployment keeps its own recording")
			require.Len(t, tc.recordings, reads, "every read of the server is used")
		})
	}
}

func TestServerService_DeleteBMCRecording_interruptedStandaloneRecording(t *testing.T) {
	t.Parallel()

	// Setup
	const id = "20261027T081500Z"

	// Every read returns a new server, since the update fails.
	newServer := func() *provisioning.Server {
		return &provisioning.Server{
			ID:   7,
			Name: "one",
			StatusInternal: provisioning.ServerStatusInternal{
				Deployment: &provisioning.ServerDeployment{
					State:        api.ServerDeploymentStateApplyBIOS,
					BMCRecording: &provisioning.ServerDeploymentBMCRecording{ID: id},
				},
			},
		}
	}

	serverRepo := &repoMock.ServerRepoMock{
		GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
			return newServer(), nil
		},
		UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
			return boom.Error
		},
	}

	repo := &repoMock.BMCRecordingRepoMock{
		GetIDsFunc: func(ctx context.Context, serverID int64) ([]string, error) {
			return []string{id}, nil
		},
		DeleteByIDFunc: func(ctx context.Context, serverID int64, id string) error {
			return nil
		},
		OpenFunc: func(ctx context.Context, server provisioning.Server, deployment provisioning.ServerDeployment) (provisioning.BMCRecordingSession, error) {
			return &testBMCRecordingSession{}, nil
		},
	}

	session := &testBMCRecordingSession{interrupted: true}

	svc := New(serverRepo, nil, nil, nil, nil, nil, nil, tls.Certificate{}, WithBMCRecordingRepo(repo))
	svc.bmcRecordingSessions[7] = bmcRecordingSession{id: id, session: session}

	// Run test
	svc.settleBMCRecording(t.Context(), slog.Default(), 7, "one")
	err := svc.DeleteBMCRecording(t.Context(), "one", id)
	svc.ensureBMCRecordingSession(t.Context(), slog.Default(), *newServer())

	// Assert
	errassert.OperationNotPermittedError(t, err, "the deployment still references the recording")
	require.Empty(t, repo.DeleteByIDCalls(), "the recording is not deleted")
	require.Empty(t, repo.OpenCalls(), "the next step does not open the recording again")
	require.Equal(t, map[int64]bmcRecordingSession{7: {id: id, session: session}}, svc.bmcRecordingSessions, "the interrupted session is kept")
	require.Nil(t, session.reasons, "the session is not closed before the recording is removed from the deployment")
}

func TestServerService_deleteBMCRecordings(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		interruptErr error
		deleteAllErr error
	}{
		{
			name: "success",
		},
		{
			name:         "error - interrupt fails",
			interruptErr: boom.Error,
		},
		{
			name:         "error - delete fails",
			deleteAllErr: boom.Error,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo := &repoMock.BMCRecordingRepoMock{
				DeleteAllFunc: func(ctx context.Context, serverID int64) error {
					return tc.deleteAllErr
				},
			}

			session := &testBMCRecordingSession{finalizeErr: tc.interruptErr}

			svc := New(nil, nil, nil, nil, nil, nil, nil, tls.Certificate{}, WithBMCRecordingRepo(repo))
			svc.bmcRecordingSessions[7] = bmcRecordingSession{id: "20261027T081500Z", session: session}

			// Run test
			svc.deleteBMCRecordings(t.Context(), provisioning.Server{ID: 7, Name: "one"})

			// Assert
			require.Equal(t, []string{provisioning.BMCRecordingReasonServerDeleted}, session.reasons, "the open recording is closed before it is deleted")
			require.Empty(t, svc.bmcRecordingSessions, "the session is dropped")
			require.Len(t, repo.DeleteAllCalls(), 1, "the recordings are deleted")
			require.Equal(t, int64(7), repo.DeleteAllCalls()[0].ServerID)
		})
	}
}

func TestServerService_PruneBMCRecordings(t *testing.T) {
	t.Parallel()

	const (
		day    = 24 * time.Hour
		active = "20261120T080000Z"
	)

	now := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	id := func(age time.Duration) string { return provisioning.BMCRecordingID(now.Add(-age)) }

	deployment := func(state api.ServerDeploymentState, recording *provisioning.ServerDeploymentBMCRecording) *provisioning.ServerDeployment {
		return &provisioning.ServerDeployment{State: state, BMCRecording: recording}
	}

	noLock := func(*serverService) func() { return func() {} }

	tests := []struct {
		name       string
		clustered  bool
		servers    provisioning.Servers
		getAllErr  error
		deployment *provisioning.ServerDeployment
		lock       func(svc *serverService) func()
		sessionID  string
		// manifests holds the stored status by recording ID. A missing status
		// makes the manifest unreadable.
		manifests map[string]api.BMCRecordingStatus

		assertErr      require.ErrorAssertionFunc
		wantDeleted    []string
		wantDeletedAll []int64
		wantReasons    []string
		wantFinalized  int
	}{
		{
			name:    "success - expired recordings are removed",
			servers: provisioning.Servers{{ID: 7, Name: "one"}},
			lock:    noLock,
			manifests: map[string]api.BMCRecordingStatus{
				id(day - time.Second):     api.BMCRecordingStatusIncomplete,
				id(day):                   api.BMCRecordingStatusIncomplete,
				id(day + time.Second):     api.BMCRecordingStatusRecording,
				id(7*day - time.Second):   api.BMCRecordingStatusComplete,
				id(7 * day):               api.BMCRecordingStatusComplete,
				id(7*day - 2*time.Second): "",
				id(7*day + time.Second):   "",
			},

			assertErr:      require.NoError,
			wantDeleted:    []string{id(day), id(day + time.Second), id(7 * day), id(7*day + time.Second)},
			wantDeletedAll: nil,
			wantReasons:    nil,
			wantFinalized:  0,
		},
		{
			name:       "success - active recording is kept",
			clustered:  true,
			servers:    provisioning.Servers{{ID: 7, Name: "one"}},
			deployment: deployment(api.ServerDeploymentStateWaitInstall, &provisioning.ServerDeploymentBMCRecording{ID: active}),
			lock:       noLock,
			sessionID:  active,
			manifests:  map[string]api.BMCRecordingStatus{active: api.BMCRecordingStatusRecording},

			assertErr:      require.NoError,
			wantDeleted:    nil,
			wantDeletedAll: nil,
			wantReasons:    nil,
			wantFinalized:  0,
		},
		{
			name:       "success - standalone recording is kept before it is opened again",
			servers:    provisioning.Servers{{ID: 7, Name: "one"}},
			deployment: deployment(api.ServerDeploymentStateWaitInstall, &provisioning.ServerDeploymentBMCRecording{ID: active}),
			lock:       noLock,
			manifests:  map[string]api.BMCRecordingStatus{active: api.BMCRecordingStatusRecording},

			assertErr:      require.NoError,
			wantDeleted:    nil,
			wantDeletedAll: nil,
			wantReasons:    nil,
			wantFinalized:  0,
		},
		{
			name:       "success - session of a former leader is closed",
			clustered:  true,
			servers:    provisioning.Servers{{ID: 7, Name: "one"}},
			deployment: deployment(api.ServerDeploymentStateWaitInstall, nil),
			lock:       noLock,
			sessionID:  active,
			manifests:  map[string]api.BMCRecordingStatus{active: api.BMCRecordingStatusRecording},

			assertErr:      require.NoError,
			wantDeleted:    []string{active},
			wantDeletedAll: nil,
			wantReasons:    []string{provisioning.BMCRecordingReasonNotContinued},
			wantFinalized:  0,
		},
		{
			name:       "success - missed finalize is done",
			clustered:  true,
			servers:    provisioning.Servers{{ID: 7, Name: "one"}},
			deployment: deployment(api.ServerDeploymentStateCompleted, &provisioning.ServerDeploymentBMCRecording{ID: active}),
			lock:       noLock,
			sessionID:  active,
			manifests:  map[string]api.BMCRecordingStatus{},

			assertErr:      require.NoError,
			wantDeleted:    nil,
			wantDeletedAll: nil,
			wantReasons:    nil,
			wantFinalized:  1,
		},
		{
			name:    "success - server that is being deployed is skipped",
			servers: provisioning.Servers{{ID: 7, Name: "one"}},
			lock: func(svc *serverService) func() {
				run := svc.acquireDeploymentRun("one")
				run.mu.Lock()

				return run.mu.Unlock
			},
			manifests: map[string]api.BMCRecordingStatus{id(8 * day): api.BMCRecordingStatusComplete},

			assertErr:      require.NoError,
			wantDeleted:    nil,
			wantDeletedAll: nil,
			wantReasons:    nil,
			wantFinalized:  0,
		},
		{
			name:      "success - recordings of a deleted server are removed",
			servers:   provisioning.Servers{{ID: 8, Name: "one"}},
			lock:      noLock,
			sessionID: active,
			manifests: map[string]api.BMCRecordingStatus{active: api.BMCRecordingStatusRecording},

			assertErr:      require.NoError,
			wantDeleted:    nil,
			wantDeletedAll: []int64{7},
			wantReasons:    []string{provisioning.BMCRecordingReasonServerDeleted},
			wantFinalized:  0,
		},
		{
			name:      "error - nothing is removed if the database is not available",
			getAllErr: boom.Error,
			lock:      noLock,
			manifests: map[string]api.BMCRecordingStatus{id(8 * day): api.BMCRecordingStatusComplete},

			assertErr:      boom.ErrorIs,
			wantDeleted:    nil,
			wantDeletedAll: nil,
			wantReasons:    nil,
			wantFinalized:  0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			serverRepo := &repoMock.ServerRepoMock{
				GetAllFunc: func(ctx context.Context) (provisioning.Servers, error) {
					return tc.servers, tc.getAllErr
				},
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return &provisioning.Server{ID: 7, Name: name, StatusInternal: provisioning.ServerStatusInternal{Deployment: tc.deployment}}, nil
				},
			}

			repo := &repoMock.BMCRecordingRepoMock{
				GetServerIDsFunc: func(ctx context.Context) ([]int64, error) {
					return []int64{7}, nil
				},
				GetIDsFunc: func(ctx context.Context, serverID int64) ([]string, error) {
					return slices.Collect(maps.Keys(tc.manifests)), nil
				},
				GetByIDFunc: func(ctx context.Context, serverID int64, id string) (*api.BMCRecordingManifest, error) {
					if tc.manifests[id] == "" {
						return nil, boom.Error
					}

					return &api.BMCRecordingManifest{RecordingID: id, Status: tc.manifests[id]}, nil
				},
				DeleteByIDFunc: func(ctx context.Context, serverID int64, id string) error {
					return nil
				},
				DeleteAllFunc: func(ctx context.Context, serverID int64) error {
					return nil
				},
			}

			session := &testBMCRecordingSession{}

			svc := New(serverRepo, nil, nil, nil, nil, nil, nil, tls.Certificate{},
				WithBMCRecordingRepo(repo),
				WithClustered(func() bool { return tc.clustered }),
				WithNow(func() time.Time { return now }),
			)

			if tc.sessionID != "" {
				svc.bmcRecordingSessions[7] = bmcRecordingSession{id: tc.sessionID, session: session}
			}

			unlock := tc.lock(svc)
			defer unlock()

			// Run test
			err := svc.PruneBMCRecordings(t.Context())

			// Assert
			tc.assertErr(t, err)

			var deleted []string
			for _, call := range repo.DeleteByIDCalls() {
				deleted = append(deleted, call.ID)
			}

			var deletedAll []int64
			for _, call := range repo.DeleteAllCalls() {
				deletedAll = append(deletedAll, call.ServerID)
			}

			require.ElementsMatch(t, tc.wantDeleted, deleted)
			require.Equal(t, tc.wantDeletedAll, deletedAll)
			require.Equal(t, tc.wantReasons, session.reasons)
			require.Len(t, session.finalized, tc.wantFinalized)
		})
	}
}

func TestServerService_BMCRecordingStatus(t *testing.T) {
	t.Parallel()

	const id = "20261027T081500Z"

	recorded := func(state api.ServerDeploymentState, recordingID string) *provisioning.ServerDeployment {
		return &provisioning.ServerDeployment{State: state, BMCRecording: &provisioning.ServerDeploymentBMCRecording{ID: recordingID}}
	}

	tests := []struct {
		name       string
		clustered  bool
		deployment *provisioning.ServerDeployment
		sessions   map[int64]bmcRecordingSession
		stored     api.BMCRecordingManifest

		wantStatus api.BMCRecordingStatus
		wantReason string
		assertErr  require.ErrorAssertionFunc
	}{
		{
			name:       "open recording of the deployment",
			clustered:  true,
			deployment: recorded(api.ServerDeploymentStateApplyBIOS, id),
			sessions:   map[int64]bmcRecordingSession{7: {id: id, session: &testBMCRecordingSession{}}},
			stored:     api.BMCRecordingManifest{Status: api.BMCRecordingStatusRecording},

			wantStatus: api.BMCRecordingStatusRecording,
			wantReason: "",
			assertErr:  errassert.OperationNotPermittedError,
		},
		{
			name:       "standalone recording is not opened again yet",
			deployment: recorded(api.ServerDeploymentStateApplyBIOS, id),
			stored:     api.BMCRecordingManifest{Status: api.BMCRecordingStatusRecording},

			wantStatus: api.BMCRecordingStatusRecording,
			wantReason: "",
			assertErr:  errassert.OperationNotPermittedError,
		},
		{
			name:       "clustered recording without session",
			clustered:  true,
			deployment: recorded(api.ServerDeploymentStateApplyBIOS, id),
			stored:     api.BMCRecordingManifest{Status: api.BMCRecordingStatusRecording},

			wantStatus: api.BMCRecordingStatusIncomplete,
			wantReason: provisioning.BMCRecordingReasonNotFinished,
			assertErr:  require.NoError,
		},
		{
			name:       "open recording that another member removed from the deployment",
			clustered:  true,
			deployment: &provisioning.ServerDeployment{State: api.ServerDeploymentStateApplyBIOS},
			sessions:   map[int64]bmcRecordingSession{7: {id: id, session: &testBMCRecordingSession{}}},
			stored:     api.BMCRecordingManifest{Status: api.BMCRecordingStatusRecording},

			wantStatus: api.BMCRecordingStatusIncomplete,
			wantReason: provisioning.BMCRecordingReasonNotFinished,
			assertErr:  require.NoError,
		},
		{
			name:       "interrupted recording whose reason could not be stored",
			clustered:  true,
			deployment: recorded(api.ServerDeploymentStateApplyBIOS, id),
			sessions:   map[int64]bmcRecordingSession{7: {id: id, session: &testBMCRecordingSession{interrupted: true}}},
			stored:     api.BMCRecordingManifest{Status: api.BMCRecordingStatusRecording},

			wantStatus: api.BMCRecordingStatusIncomplete,
			wantReason: provisioning.BMCRecordingReasonNotFinished,
			assertErr:  require.NoError,
		},
		{
			name:       "ended deployment without finalized recording",
			deployment: recorded(api.ServerDeploymentStateCompleted, id),
			stored:     api.BMCRecordingManifest{Status: api.BMCRecordingStatusRecording},

			wantStatus: api.BMCRecordingStatusIncomplete,
			wantReason: provisioning.BMCRecordingReasonNotFinished,
			assertErr:  require.NoError,
		},
		{
			name:   "stored reason is kept",
			stored: api.BMCRecordingManifest{Status: api.BMCRecordingStatusIncomplete, IncompleteReason: provisioning.BMCRecordingReasonRestart},

			wantStatus: api.BMCRecordingStatusIncomplete,
			wantReason: provisioning.BMCRecordingReasonRestart,
			assertErr:  require.NoError,
		},
		{
			name:   "manifest without status",
			stored: api.BMCRecordingManifest{},

			wantStatus: api.BMCRecordingStatusIncomplete,
			wantReason: provisioning.BMCRecordingReasonNotFinished,
			assertErr:  require.NoError,
		},
		{
			name:       "complete recording of a failed deployment",
			deployment: recorded(api.ServerDeploymentStateFailed, id),
			stored:     api.BMCRecordingManifest{Status: api.BMCRecordingStatusComplete},

			wantStatus: api.BMCRecordingStatusComplete,
			wantReason: "",
			assertErr:  require.NoError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			serverRepo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return &provisioning.Server{ID: 7, Name: name, StatusInternal: provisioning.ServerStatusInternal{Deployment: tc.deployment}}, nil
				},
			}

			stored := tc.stored
			stored.RecordingID = id

			var archived []api.BMCRecordingManifest

			repo := &repoMock.BMCRecordingRepoMock{
				GetByIDFunc: func(ctx context.Context, serverID int64, id string) (*api.BMCRecordingManifest, error) {
					manifest := stored
					return &manifest, nil
				},
				GetArchiveFunc: func(ctx context.Context, serverID int64, manifest api.BMCRecordingManifest, rewrite *provisioning.BMCRecordingRewrite) (io.ReadCloser, int, error) {
					archived = append(archived, manifest)
					return http.NoBody, 0, nil
				},
				GetIDsFunc: func(ctx context.Context, serverID int64) ([]string, error) {
					return []string{id}, nil
				},
				DeleteByIDFunc: func(ctx context.Context, serverID int64, id string) error {
					return nil
				},
			}

			svc := New(serverRepo, nil, nil, nil, nil, nil, nil, tls.Certificate{},
				WithBMCRecordingRepo(repo),
				WithClustered(func() bool { return tc.clustered }),
				WithOperationsCenterMember(func(ctx context.Context) (*provisioning.OperationsCenterMember, error) {
					return &provisioning.OperationsCenterMember{Name: "m1"}, nil
				}),
			)

			maps.Copy(svc.bmcRecordingSessions, tc.sessions)

			// Run test
			manifest, errGet := svc.GetBMCRecording(t.Context(), "one", id)
			_, _, errRaw := svc.GetBMCRecordingArchive(t.Context(), "one", id)
			_, _, errAnonymized := svc.GetAnonymizedBMCRecordingArchive(t.Context(), "one", id)
			errDelete := svc.DeleteBMCRecording(t.Context(), "one", id)

			// Assert
			require.NoError(t, errGet)
			require.NoError(t, errRaw)
			require.NoError(t, errAnonymized)
			require.Equal(t, tc.wantStatus, manifest.Status)
			require.Equal(t, tc.wantReason, manifest.IncompleteReason)
			require.Equal(t, "m1", manifest.Member)

			require.Len(t, archived, 2)
			require.Equal(t, *manifest, archived[0], "the archive has the same status")
			require.Equal(t, tc.wantStatus, archived[1].Status)
			require.Empty(t, archived[1].Member, "an anonymized archive does not name the member")

			tc.assertErr(t, errDelete, "only a recording in progress can not be deleted")
		})
	}
}

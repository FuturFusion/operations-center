package server

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/util/logger"
)

// bmcRecordingSession is an open recording together with the ID of the
// recording, so a session of an earlier deployment is not reused.
type bmcRecordingSession struct {
	id      string
	session provisioning.BMCRecordingSession
}

func (s *serverService) lookupBMCRecordingSession(serverID int64) (bmcRecordingSession, bool) {
	s.deploymentControlLoopMu.Lock()
	defer s.deploymentControlLoopMu.Unlock()

	session, ok := s.bmcRecordingSessions[serverID]

	return session, ok
}

func (s *serverService) storeBMCRecordingSession(serverID int64, session bmcRecordingSession) {
	s.deploymentControlLoopMu.Lock()
	defer s.deploymentControlLoopMu.Unlock()

	s.bmcRecordingSessions[serverID] = session
}

func (s *serverService) dropBMCRecordingSession(serverID int64) (bmcRecordingSession, bool) {
	s.deploymentControlLoopMu.Lock()
	defer s.deploymentControlLoopMu.Unlock()

	session, ok := s.bmcRecordingSessions[serverID]
	delete(s.bmcRecordingSessions, serverID)

	return session, ok
}

// bmcRecordingSessionServerIDs returns the IDs of the servers with an open recording.
func (s *serverService) bmcRecordingSessionServerIDs() []int64 {
	s.deploymentControlLoopMu.Lock()
	defer s.deploymentControlLoopMu.Unlock()

	return slices.Collect(maps.Keys(s.bmcRecordingSessions))
}

func (s *serverService) isClustered() bool {
	return s.clustered != nil && s.clustered()
}

// lockDeploymentRun keeps the deployment of the server from being advanced
// until the returned function is called. It fails if the lock is not free in
// time or ctx ends.
func (s *serverService) lockDeploymentRun(ctx context.Context, name string) (func(), error) {
	ctx, cancel := context.WithTimeout(ctx, config.ServerDeploymentLockTimeout)
	defer cancel()

	run := s.acquireDeploymentRun(name)

	for !run.mu.TryLock() {
		select {
		case <-ctx.Done():
			s.releaseDeploymentRun(name, run)

			return nil, domain.NewErrorf(domain.ErrUnavailable, "", "Server %q is busy with a deployment step or the cleanup of its BMC recordings", name).
				WithHintf("Retry the request.").
				WithCause(ctx.Err()).
				WithDetail("server", name)

		case <-time.After(config.ServerDeploymentLockRetryInterval):
		}
	}

	return sync.OnceFunc(func() {
		run.mu.Unlock()
		s.releaseDeploymentRun(name, run)
	}), nil
}

// openBMCRecordingSession opens the recording of the deployment. The caller
// holds the run of the server.
func (s *serverService) openBMCRecordingSession(ctx context.Context, server provisioning.Server) error {
	s.interruptBMCRecordingSession(ctx, server.ID, provisioning.BMCRecordingReasonNotContinued)

	session, err := s.bmcRecording.Open(ctx, server, *server.StatusInternal.Deployment)
	if err != nil {
		return err
	}

	s.storeBMCRecordingSession(server.ID, bmcRecordingSession{
		id:      server.StatusInternal.Deployment.BMCRecording.ID,
		session: session,
	})

	return nil
}

// startBMCRecording opens the recording of a new deployment. A failure is only
// logged, since a recording must never fail a deployment.
func (s *serverService) startBMCRecording(ctx context.Context, server provisioning.Server) {
	deployment := server.StatusInternal.Deployment
	if s.bmcRecording == nil || deployment == nil || deployment.BMCRecording == nil {
		return
	}

	err := s.openBMCRecordingSession(ctx, server)
	if err != nil {
		slog.ErrorContext(ctx, "Failed to open BMC recording", slog.String("name", server.Name), slog.String("recording_id", deployment.BMCRecording.ID), logger.Err(err))
	}
}

// ensureBMCRecordingSession makes sure that a step is only recorded if all
// earlier steps are recorded. In a cluster, a missing session means that
// another member or an earlier process ran the deployment. A standalone
// Operations Center continues its recording after a restart. If there is no
// session, the recording is removed from the deployment before the step. So a
// former leader does not continue its part later.
func (s *serverService) ensureBMCRecordingSession(ctx context.Context, log *slog.Logger, server provisioning.Server) {
	if s.bmcRecording == nil {
		return
	}

	deployment := server.StatusInternal.Deployment

	entry, ok := s.lookupBMCRecordingSession(server.ID)
	if ok && (deployment.BMCRecording == nil || deployment.BMCRecording.ID != entry.id) {
		s.interruptBMCRecordingSession(ctx, server.ID, provisioning.BMCRecordingReasonNotContinued)

		ok = false
	}

	if ok || deployment.BMCRecording == nil {
		return
	}

	id := deployment.BMCRecording.ID

	if !s.isClustered() {
		err := s.openBMCRecordingSession(ctx, server)
		if err == nil {
			return
		}

		log.ErrorContext(ctx, "Failed to open BMC recording", slog.String("recording_id", id), logger.Err(err))
	}

	log.WarnContext(ctx, "Continuing the deployment without its BMC recording", slog.String("recording_id", id))

	err := s.removeBMCRecordingFromDeployment(ctx, server.Name, id)
	if err != nil {
		log.ErrorContext(ctx, "Failed to remove BMC recording from the deployment", slog.String("recording_id", id), logger.Err(err))
	}
}

func (s *serverService) removeBMCRecordingFromDeployment(ctx context.Context, name string, id string) error {
	return s.updateDeployment(ctx, name, func(deployment *provisioning.ServerDeployment) {
		// A new deployment can have started in the meantime.
		if deployment.BMCRecording != nil && deployment.BMCRecording.ID == id {
			deployment.BMCRecording = nil
		}
	})
}

// settleBMCRecording keeps the counts of the recording with the deployment and
// finalizes the recording, once the deployment has ended. Every terminal
// transition happens within a deployment step, so this catches all of them.
// Failures are only logged, since a recording must never fail a deployment.
func (s *serverService) settleBMCRecording(ctx context.Context, log *slog.Logger, serverID int64, name string) {
	entry, ok := s.lookupBMCRecordingSession(serverID)
	if !ok {
		return
	}

	server, err := s.repo.GetByName(ctx, name)
	if errors.Is(err, domain.ErrNotFound) || (err == nil && server.ID != serverID) {
		// The server was renamed or deleted during the step. The next step of a
		// renamed server continues the session. The pruning closes it otherwise.
		return
	}

	if err != nil {
		log.ErrorContext(ctx, "Failed to get server for BMC recording", logger.Err(err))
		return
	}

	deployment := server.StatusInternal.Deployment
	if deployment == nil || deployment.BMCRecording == nil || deployment.BMCRecording.ID != entry.id {
		s.interruptBMCRecordingSession(ctx, serverID, provisioning.BMCRecordingReasonNotContinued)

		return
	}

	if entry.session.Interrupted() {
		// Keep the session until this succeeds. Otherwise, a later step can open
		// the recording again and hide the gap.
		err = s.removeBMCRecordingFromDeployment(ctx, name, entry.id)
		if err != nil {
			log.ErrorContext(ctx, "Failed to remove BMC recording from the deployment", slog.String("recording_id", entry.id), logger.Err(err))
			return
		}

		s.interruptBMCRecordingSession(ctx, serverID, provisioning.BMCRecordingReasonWriteFailed)

		return
	}

	stats := entry.session.Stats()
	recording := provisioning.ServerDeploymentBMCRecording{
		ID:                 entry.id,
		Exchanges:          stats.Exchanges,
		Bytes:              stats.Bytes,
		TruncatedExchanges: stats.TruncatedExchanges,
	}

	if *deployment.BMCRecording != recording {
		err = s.updateDeployment(ctx, name, func(deployment *provisioning.ServerDeployment) {
			// A new deployment can start after the server was read above. A new
			// leader can have removed the recording.
			if deployment.BMCRecording == nil || deployment.BMCRecording.ID != entry.id {
				return
			}

			deployment.BMCRecording = &recording
		})
		if err != nil {
			log.ErrorContext(ctx, "Failed to update BMC recording counts", logger.Err(err))
		}

		deployment.BMCRecording = &recording
	}

	if deployment.IsActive() {
		return
	}

	// Drop the session last. Without it, the recording looks incomplete until
	// the manifest is written.
	err = entry.session.Finalize(ctx, *deployment)
	if err != nil {
		log.ErrorContext(ctx, "Failed to finalize BMC recording", slog.String("recording_id", entry.id), logger.Err(err))
	}

	s.dropBMCRecordingSession(serverID)
}

// interruptBMCRecordingSession closes the open recording of the server as
// incomplete, if there is one. A failure is only logged. A recording without a
// stored reason is also reported as incomplete.
func (s *serverService) interruptBMCRecordingSession(ctx context.Context, serverID int64, reason string) {
	entry, ok := s.dropBMCRecordingSession(serverID)
	if !ok {
		return
	}

	slog.WarnContext(ctx, "BMC recording is incomplete", slog.Int64("server_id", serverID), slog.String("recording_id", entry.id), slog.String("reason", reason))

	err := entry.session.Interrupt(ctx, reason)
	if err != nil {
		slog.ErrorContext(ctx, "Failed to mark BMC recording as incomplete", slog.Int64("server_id", serverID), slog.String("recording_id", entry.id), logger.Err(err))
	}
}

// InterruptBMCRecordings closes all open recordings as incomplete, since
// another member can continue the deployments. A standalone Operations Center
// continues its recordings after a restart.
func (s *serverService) InterruptBMCRecordings(ctx context.Context) {
	if !s.isClustered() {
		return
	}

	for _, serverID := range s.bmcRecordingSessionServerIDs() {
		s.interruptBMCRecordingSession(ctx, serverID, provisioning.BMCRecordingReasonLeaderChange)
	}
}

// deleteBMCRecordings removes the recordings of a deleted server on this
// member. The pruning removes them on the other members. A failure is only
// logged, since the server is gone already.
func (s *serverService) deleteBMCRecordings(ctx context.Context, server provisioning.Server) {
	if s.bmcRecording == nil {
		return
	}

	s.interruptBMCRecordingSession(ctx, server.ID, provisioning.BMCRecordingReasonServerDeleted)

	err := s.bmcRecording.DeleteAll(ctx, server.ID)
	if err != nil {
		slog.ErrorContext(ctx, "Failed to delete BMC recordings", slog.String("name", server.Name), logger.Err(err))
	}
}

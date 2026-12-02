package server

import (
	"context"
	"errors"
	"log/slog"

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

func (s *serverService) isClustered() bool {
	return s.clustered != nil && s.clustered()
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

// ensureBMCRecordingSession opens the recording of the deployment if it is not
// open yet. This also reopens it after a restart of the daemon. If this fails,
// the recording is removed from the deployment before the step. So a later step
// does not continue a recording with a gap.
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

	err := s.openBMCRecordingSession(ctx, server)
	if err == nil {
		return
	}

	log.ErrorContext(ctx, "Failed to open BMC recording", slog.String("recording_id", id), logger.Err(err))
	log.WarnContext(ctx, "Continuing the deployment without its BMC recording", slog.String("recording_id", id))

	err = s.removeBMCRecordingFromDeployment(ctx, server.Name, id)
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
		// renamed server continues the session.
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
			// A new deployment can start after the server was read above.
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

// deleteBMCRecordings removes the recordings of a deleted server on this
// member. A failure is only logged, since the server is gone already.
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

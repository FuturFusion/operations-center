package localrecording

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/shared/api"
)

type session struct {
	mu       sync.Mutex
	root     *os.Root
	file     *os.File
	dir      string
	manifest api.BMCRecordingManifest
	stats    provisioning.BMCRecordingStats
	now      func() time.Time

	closed bool
	// incompleteReason is set if the recording is closed as incomplete.
	incompleteReason string
	// stored is true once the manifest of the closed recording is written.
	stored bool
}

var _ provisioning.BMCRecordingSession = &session{}

// Record appends the exchange. An error interrupts the recording, but it never
// fails the deployment.
func (s *session) Record(ctx context.Context, exchange api.BMCRecordingExchange) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		slog.DebugContext(ctx, "Dropping BMC exchange for closed recording", slog.String("dir", s.dir))
		return
	}

	exchange.Sequence = s.stats.Exchanges + 1

	line, err := json.Marshal(exchange)
	if err != nil {
		slog.ErrorContext(ctx, "Failed to encode BMC exchange", slog.String("dir", s.dir), logger.Err(err))
		s.interruptAfterFailure(ctx)

		return
	}

	line = append(line, '\n')

	n, err := s.file.Write(line)
	if err != nil {
		slog.ErrorContext(ctx, "Failed to write BMC exchange", slog.String("dir", s.dir), logger.Err(err))

		// A partial line is no valid exchange.
		if n > 0 {
			err = s.file.Truncate(s.stats.Bytes)
			if err != nil {
				slog.ErrorContext(ctx, "Failed to cut partial BMC exchange", slog.String("dir", s.dir), logger.Err(err))
			}
		}

		s.interruptAfterFailure(ctx)

		return
	}

	s.stats.Exchanges++
	s.stats.Bytes += int64(len(line))

	if exchange.RequestTruncated || exchange.ResponseTruncated {
		s.stats.TruncatedExchanges++
	}
}

func (s *session) Stats() provisioning.BMCRecordingStats {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.stats
}

func (s *session) Interrupted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.incompleteReason != ""
}

func (s *session) Finalize(ctx context.Context, deployment provisioning.ServerDeployment) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return nil
	}

	// An exchange can be lost if syncing or closing the file fails. A complete
	// recording is not checked again, so its exchanges are synced first.
	s.closed = true
	err := errors.Join(s.file.Sync(), s.file.Close())
	if err != nil {
		return errors.Join(
			fmt.Errorf("Failed to close BMC recording exchanges: %w", err),
			s.storeInterrupted(provisioning.BMCRecordingReasonWriteFailed),
		)
	}

	manifest := s.manifest
	manifest.Status = api.BMCRecordingStatusComplete
	manifest.FinishedAt = deployment.FinishedAt
	if manifest.FinishedAt.IsZero() {
		manifest.FinishedAt = s.now()
	}

	manifest.FinalState = deployment.State
	manifest.History = deployment.History
	manifest.MediaURLs = mediaURLs(deployment)
	manifest.Exchanges = s.stats.Exchanges
	manifest.Bytes = s.stats.Bytes
	manifest.TruncatedExchanges = s.stats.TruncatedExchanges

	err = writeManifest(s.root, s.dir, manifest)
	if err != nil {
		// A later Interrupt tries to store the reason again.
		return errors.Join(err, s.storeInterrupted(provisioning.BMCRecordingReasonWriteFailed))
	}

	return nil
}

func (s *session) Interrupt(ctx context.Context, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.interrupt(reason)
}

// interruptAfterFailure is called with mu held.
func (s *session) interruptAfterFailure(ctx context.Context) {
	err := s.interrupt(provisioning.BMCRecordingReasonWriteFailed)
	if err != nil {
		slog.ErrorContext(ctx, "Failed to mark BMC recording as incomplete", slog.String("dir", s.dir), logger.Err(err))
	}
}

// interrupt is called with mu held.
func (s *session) interrupt(reason string) error {
	if s.closed && s.incompleteReason == "" {
		return nil
	}

	var closeErr error
	if !s.closed {
		s.closed = true

		closeErr = s.file.Close()
		if closeErr != nil {
			closeErr = fmt.Errorf("Failed to close BMC recording exchanges: %w", closeErr)
		}
	}

	return errors.Join(s.storeInterrupted(reason), closeErr)
}

// storeInterrupted is called with mu held.
func (s *session) storeInterrupted(reason string) error {
	if s.incompleteReason == "" {
		s.incompleteReason = reason
	}

	if s.stored {
		return nil
	}

	err := writeManifest(s.root, s.dir, interruptedManifest(s.manifest, s.stats, s.incompleteReason))
	if err != nil {
		return err
	}

	s.stored = true

	return nil
}

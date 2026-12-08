package flasher

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/util/logger"
)

// sourceStallTimeout is the time after which opening the source or a single read
// of it is canceled. This might not interrupt a local source.
const sourceStallTimeout = time.Minute

var errSourceStalled = domain.NewRetryableErr(
	domain.NewErrorf(domain.ErrUnavailable, "", "The seed image is not generated, reading the update file made no progress"),
)

type sourceReader struct {
	ctx     context.Context
	cancel  context.CancelCauseFunc
	source  io.ReadCloser
	timer   *time.Timer
	timeout time.Duration
	once    sync.Once
}

// The end of ctx cancels the source context during opening and reading. The end
// of callerCtx only cancels it during opening. If opening or a single read
// exceeds timeout, the source context is canceled. This might not interrupt a
// local source.
func openSource(callerCtx context.Context, ctx context.Context, source provisioning.SeedImageSource, timeout time.Duration) (*sourceReader, error) {
	sourceCtx, cancel := context.WithCancelCause(ctx)

	opened := false

	defer func() {
		if !opened {
			cancel(nil)
		}
	}()

	timer := time.AfterFunc(timeout, func() { cancel(errSourceStalled) })
	defer timer.Stop()

	stopCaller := context.AfterFunc(callerCtx, func() { cancel(context.Cause(callerCtx)) })
	defer stopCaller()

	rc, err := source(sourceCtx)
	if err != nil {
		return nil, withCause(sourceCtx, err)
	}

	// After opening, callerCtx must not cancel the source. If stopCaller returns
	// false, its callback might not have run cancel yet. Cancel the source here.
	if !stopCaller() {
		cancel(context.Cause(callerCtx))
	}

	if sourceCtx.Err() != nil {
		return nil, errors.Join(context.Cause(sourceCtx), rc.Close())
	}

	opened = true

	return &sourceReader{ctx: sourceCtx, cancel: cancel, source: rc, timer: timer, timeout: timeout}, nil
}

func (s *sourceReader) Read(p []byte) (int, error) {
	s.timer.Reset(s.timeout)
	defer s.timer.Stop()

	n, err := s.source.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		err = withCause(s.ctx, err)
	}

	return n, err
}

func (s *sourceReader) Close() error {
	var err error
	s.once.Do(func() {
		err = s.source.Close()
		s.cancel(nil)
	})

	return err
}

func (s *sourceReader) closeUnused(ctx context.Context) {
	err := s.Close()
	if err != nil {
		// No image depends on a source that has not been read.
		slog.WarnContext(ctx, "Failed to close the unused source of a seed image", logger.Err(err))
	}
}

func withCause(ctx context.Context, err error) error {
	cause := context.Cause(ctx)
	if err == nil || cause == nil || errors.Is(err, cause) {
		return err
	}

	return errors.Join(cause, err)
}

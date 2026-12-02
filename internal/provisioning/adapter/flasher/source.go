package flasher

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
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

// openSource opens source. Opening and reading it ends with ctx. Opening it and
// each read must not take longer than timeout.
func openSource(ctx context.Context, source provisioning.SeedImageSource, timeout time.Duration) (_ *sourceReader, err error) {
	sourceCtx, cancel := context.WithCancelCause(ctx)

	opened := false

	defer func() {
		if !opened {
			cancel(nil)
		}
	}()

	timer := time.AfterFunc(timeout, func() { cancel(errSourceStalled) })
	defer timer.Stop()

	rc, err := source(sourceCtx)
	if err != nil {
		return nil, withCause(sourceCtx, err)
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

// withCause adds the reason to err, if ctx has been canceled.
func withCause(ctx context.Context, err error) error {
	cause := context.Cause(ctx)
	if err == nil || cause == nil || errors.Is(err, cause) {
		return err
	}

	return errors.Join(cause, err)
}

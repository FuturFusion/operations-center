package simplestreams

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

var errStalled = errors.New("Image source does not send data")

// stallGuard cancels a request that waits longer than timeout for data.
type stallGuard struct {
	ctx     context.Context
	cancel  context.CancelCauseFunc
	timer   *time.Timer
	timeout time.Duration
}

func newStallGuard(ctx context.Context, timeout time.Duration) (context.Context, *stallGuard) {
	ctx, cancel := context.WithCancelCause(ctx)

	timer := time.AfterFunc(timeout, func() {
		cancel(fmt.Errorf("%w for %s", errStalled, timeout))
	})
	timer.Stop()

	return ctx, &stallGuard{ctx: ctx, cancel: cancel, timer: timer, timeout: timeout}
}

func (g *stallGuard) start() {
	g.timer.Reset(g.timeout)
}

func (g *stallGuard) stop() {
	g.timer.Stop()
}

func (g *stallGuard) release() {
	g.timer.Stop()
	g.cancel(nil)
}

// cause returns the stall error if the guard canceled the request, err otherwise.
func (g *stallGuard) cause(err error) error {
	cause := context.Cause(g.ctx)
	if errors.Is(cause, errStalled) {
		return cause
	}

	return err
}

// stallGuardedBody guards only the reads. A slow consumer is not a stalled source.
type stallGuardedBody struct {
	io.ReadCloser

	guard *stallGuard
}

func (b *stallGuardedBody) Read(p []byte) (int, error) {
	b.guard.start()
	n, err := b.ReadCloser.Read(p)
	b.guard.stop()

	if err != nil && !errors.Is(err, io.EOF) {
		err = b.guard.cause(err)
	}

	return n, err
}

func (b *stallGuardedBody) Close() error {
	b.guard.release()

	return b.ReadCloser.Close()
}

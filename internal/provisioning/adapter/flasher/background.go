package flasher

import (
	"context"
	"fmt"
	"sync"

	"github.com/FuturFusion/operations-center/internal/domain"
)

var (
	errStopping = domain.NewRetryableErr(
		domain.NewErrorf(domain.ErrUnavailable, "", "The seed image is not generated, Operations Center is shutting down"),
	)

	errNotLeader = domain.NewRetryableErr(
		domain.NewErrorf(domain.ErrUnavailable, "", "The seed image is not generated, this member does not run the seed image generation of the cluster leader").
			WithHintf("Try again after the change of the cluster leader completed."),
	)
)

type background struct {
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	stopped bool
	running sync.WaitGroup
}

func newBackground() *background {
	ctx, cancel := context.WithCancel(context.Background())

	return &background{ctx: ctx, cancel: cancel}
}

func (b *background) start(ctx context.Context) (_ context.Context, done func(), _ error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.stopped {
		return nil, nil, errStopping
	}

	b.running.Add(1)

	workCtx, cancel := context.WithCancelCause(ctx)

	// Set errStopping as the cause. Otherwise, waiting requests would generate
	// the image themselves.
	stopCancel := context.AfterFunc(b.ctx, func() { cancel(errStopping) })

	return workCtx, func() {
		stopCancel()
		cancel(nil)
		b.running.Done()
	}, nil
}

func (b *background) beginStop() {
	b.mu.Lock()
	b.stopped = true
	b.mu.Unlock()

	b.cancel()
}

func (b *background) stop(ctx context.Context) error {
	b.beginStop()

	done := make(chan struct{})
	go func() {
		b.running.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil

	case <-ctx.Done():
		return fmt.Errorf("Failed to wait for the generation of seed images: %w", ctx.Err())
	}
}

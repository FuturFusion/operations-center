package task

import (
	"context"
	"fmt"
	"sync"

	"github.com/FuturFusion/operations-center/internal/util/logger"
)

// Detached tracks one-off goroutines that their owner stops on shutdown.
type Detached struct {
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	stopped bool
	running sync.WaitGroup
}

// NewDetached returns a tracker whose goroutines run until Stop is called.
func NewDetached() *Detached {
	ctx, cancel := context.WithCancel(context.Background())

	return &Detached{ctx: ctx, cancel: cancel}
}

// Go runs fn in a new goroutine with a context derived from ctx that Stop also cancels. It returns false once Stop was called.
func (b *Detached) Go(ctx context.Context, fn Func) bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.stopped {
		return false
	}

	b.running.Add(1)

	taskCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(b.ctx, cancel)

	go func() {
		defer b.running.Done()
		defer cancel()
		defer stop()

		fn(taskCtx)
	}()

	return true
}

// GoDetached is Go with a context that keeps only the logging values of ctx, not its cancellation.
func (b *Detached) GoDetached(ctx context.Context, fn Func) bool {
	return b.Go(logger.DetachedContext(ctx), fn)
}

// Stop cancels the running goroutines and waits for them to end, at most until ctx is done. No new ones are started.
func (b *Detached) Stop(ctx context.Context) error {
	b.mu.Lock()
	b.stopped = true
	b.mu.Unlock()

	b.cancel()

	done := make(chan struct{})
	go func() {
		b.running.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil

	case <-ctx.Done():
		return fmt.Errorf("Failed to wait for the background tasks: %w", ctx.Err())
	}
}

// Wait waits for the running goroutines to end.
func (b *Detached) Wait() {
	b.running.Wait()
}

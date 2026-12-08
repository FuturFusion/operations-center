package background

import (
	"context"
	"fmt"
	"sync"
)

// Tasks are goroutines, which their owner stops on shutdown.
type Tasks struct {
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	stopped bool
	running sync.WaitGroup
}

// New returns tasks, which run until Stop is called.
func New() *Tasks {
	ctx, cancel := context.WithCancel(context.Background())

	return &Tasks{ctx: ctx, cancel: cancel}
}

// Go runs fn in a new goroutine with ctx, which is also cancelled by Stop. It returns false once Stop was called.
func (t *Tasks) Go(ctx context.Context, fn func(ctx context.Context)) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.stopped {
		return false
	}

	t.running.Add(1)

	taskCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(t.ctx, cancel)

	go func() {
		defer t.running.Done()
		defer cancel()
		defer stop()

		fn(taskCtx)
	}()

	return true
}

// Stop cancels the running tasks and waits for them to end, at most until ctx is done. No new tasks are started.
func (t *Tasks) Stop(ctx context.Context) error {
	t.mu.Lock()
	t.stopped = true
	t.mu.Unlock()

	t.cancel()

	done := make(chan struct{})
	go func() {
		t.running.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil

	case <-ctx.Done():
		return fmt.Errorf("Failed to wait for the background tasks: %w", ctx.Err())
	}
}

// Wait waits for the running tasks to end.
func (t *Tasks) Wait() {
	t.running.Wait()
}

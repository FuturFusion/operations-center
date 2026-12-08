package task_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/util/task"
)

func TestDetached_Stop(t *testing.T) {
	t.Parallel()

	tasks := task.NewDetached()

	ended := make(chan struct{})
	require.True(t, tasks.Go(t.Context(), func(ctx context.Context) {
		<-ctx.Done()
		close(ended)
	}))

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	// A running task is cancelled and awaited.
	require.NoError(t, tasks.Stop(ctx))

	select {
	case <-ended:
	default:
		t.Fatal("Stop returned before the task ended")
	}

	// No task starts once the tasks are stopped.
	require.False(t, tasks.Go(t.Context(), func(ctx context.Context) {
		t.Error("A task started after the tasks were stopped")
	}))
}

func TestDetached_Stop_deadline(t *testing.T) {
	t.Parallel()

	tasks := task.NewDetached()

	release := make(chan struct{})
	defer close(release)

	// A task ignoring the cancellation holds the stop up until its deadline.
	tasks.Go(t.Context(), func(ctx context.Context) {
		<-release
	})

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	require.ErrorIs(t, tasks.Stop(ctx), context.DeadlineExceeded)
}

func TestDetached_GoDetached(t *testing.T) {
	t.Parallel()

	b := task.NewDetached()

	ctx, cancel := context.WithCancel(t.Context())

	started := make(chan struct{})
	ended := make(chan struct{})
	require.True(t, b.GoDetached(ctx, func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		close(ended)
	}))

	<-started
	cancel()

	// The cancellation of the caller does not reach the goroutine.
	select {
	case <-ended:
		t.Fatal("The goroutine ended with the context of the caller")

	case <-time.After(50 * time.Millisecond):
	}

	stopCtx, stopCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer stopCancel()

	// Stop still ends it.
	require.NoError(t, b.Stop(stopCtx))
	<-ended
}

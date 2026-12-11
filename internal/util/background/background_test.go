package background_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/util/background"
)

func TestTasks_Stop(t *testing.T) {
	t.Parallel()

	tasks := background.New()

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

func TestTasks_Stop_deadline(t *testing.T) {
	t.Parallel()

	tasks := background.New()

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

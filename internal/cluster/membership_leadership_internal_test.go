package cluster

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	cowsqlcluster "github.com/cowsql/go-cowsql/cluster"
	cowstate "github.com/cowsql/go-cowsql/cluster/state"
	cowsqltls "github.com/cowsql/go-cowsql/cluster/tls"
	"github.com/stretchr/testify/require"

	membershipapi "github.com/FuturFusion/operations-center/internal/cluster/api"
	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/warning"
	warningMock "github.com/FuturFusion/operations-center/internal/warning/mock"
	"github.com/FuturFusion/operations-center/shared/api"
)

// leaderGateway is a gateway only answering whether this member is the leader.
type leaderGateway struct {
	cowsqlcluster.Gateway

	isLeader atomic.Bool
	err      atomic.Bool

	// notLeader is how many of the next checks report that this member is not the leader.
	notLeader atomic.Int32

	// addresses are the other members a notifier reaches.
	addresses []string
}

func (g *leaderGateway) IsLeader(context.Context) (bool, error) {
	if g.err.Load() {
		return false, errors.New("Leadership check failed")
	}

	if g.notLeader.Add(-1) >= 0 {
		return false, nil
	}

	g.notLeader.Store(0)

	return g.isLeader.Load(), nil
}

// localAddress is the cluster address of the member under test.
const localAddress = "192.0.2.1:8443"

// addressState is a state only answering the cluster address.
type addressState struct {
	cowstate.State
}

func (addressState) ClusterAddress() string {
	return localAddress
}

func (g *leaderGateway) State() cowstate.State {
	return addressState{}
}

func (g *leaderGateway) NetworkCert() cowsqltls.CertInfo { return nil }

func (g *leaderGateway) ServerCert() cowsqltls.CertInfo { return nil }

// NewNotifier returns a notifier reaching the addresses concurrently, like the notifier of cowsql.
func (g *leaderGateway) NewNotifier(ctx context.Context, _ cowsqltls.CertInfo, _ cowsqltls.CertInfo, _ cowsqlcluster.NotifierPolicy) (cowsqlcluster.Notifier, error) {
	return func(hook func(ctx context.Context, address string, networkCert, serverCert cowsqltls.CertInfo) error) []error {
		var wg sync.WaitGroup
		for _, address := range g.addresses {
			wg.Go(func() { _ = hook(ctx, address, nil, nil) })
		}

		wg.Wait()

		return nil
	}, nil
}

// recordingTask is a leader task reporting its starts and stops.
type recordingTask struct {
	LeaderTask

	started chan context.Context
	stopped chan struct{}
}

func newRecordingTask(name string) recordingTask {
	r := recordingTask{started: make(chan context.Context, 10), stopped: make(chan struct{}, 10)}
	r.LeaderTask = LeaderTask{Name: name, Start: func(ctx context.Context) func(context.Context) error {
		r.started <- ctx

		return func(context.Context) error {
			r.stopped <- struct{}{}
			return nil
		}
	}}

	return r
}

// busyTasks is a stand-in for the other members, which run or stop the tasks it holds.
type busyTasks struct {
	mu    sync.Mutex
	tasks map[string][]string

	// err makes asking the other members fail.
	err atomic.Bool
}

// clear lets the other members stop all tasks.
func (b *busyTasks) clear() {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.tasks = nil
}

// set sets the tasks that other members run.
func (b *busyTasks) set(tasks map[string][]string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.tasks = tasks
}

func (b *busyTasks) get(context.Context) (map[string][]string, error) {
	if b.err.Load() {
		return nil, errors.New("Failed to ask the other members")
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	return maps.Clone(b.tasks), nil
}

func newLeaderTestMembership(ctx context.Context, cancel context.CancelFunc, g *leaderGateway, busy *busyTasks, tasks ...recordingTask) *membership {
	m := &membership{
		gateway:          g,
		ctx:              ctx,
		cancel:           cancel,
		busyMemberTasks:  busy.get,
		handoverTimeout:  leaderHandoverTimeout,
		handoverInterval: leaderHandoverInterval,
	}

	for _, t := range tasks {
		m.backgroundTasks = append(m.backgroundTasks, t.LeaderTask)
	}

	return m
}

// taskState returns the state of the task name, as this member reports it to the other members.
func taskState(m *membership, name string) string {
	for _, t := range m.taskStatus.list([]string{name}) {
		if t.Name == name {
			return t.State
		}
	}

	return ""
}

func TestMembership_checkLeadership(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		leaderTask := newRecordingTask("task")
		g := &leaderGateway{}
		m := newLeaderTestMembership(ctx, cancel, g, &busyTasks{}, leaderTask)

		// A member, which is not the leader, has no term and runs no leader tasks.
		m.checkLeadership(ctx)
		_, _, ok := m.LeaderContext("task")
		require.False(t, ok)
		require.Empty(t, leaderTask.started)

		// The leader tasks run on the term, which starts with the leadership.
		g.isLeader.Store(true)
		m.checkLeadership(ctx)
		synctest.Wait()

		require.Len(t, leaderTask.started, 1, "the leader tasks start with the term")
		term := <-leaderTask.started
		leaderCtx, done, ok := m.LeaderContext("task")
		require.True(t, ok)
		require.Equal(t, term, leaderCtx)
		require.NoError(t, term.Err())
		require.Equal(t, membershipapi.TaskRunning, taskState(m, "task"))

		// A further check during the term keeps the tasks running.
		m.checkLeadership(ctx)
		require.Empty(t, leaderTask.started)

		// The term ends with the leadership, which stops the tasks; the work still in flight keeps the task stopping.
		g.isLeader.Store(false)
		m.checkLeadership(ctx)

		require.Error(t, term.Err())
		require.Len(t, leaderTask.stopped, 1, "the leader tasks stop with the term")
		<-leaderTask.stopped
		_, _, ok = m.LeaderContext("task")
		require.False(t, ok)
		require.Equal(t, membershipapi.TaskStopping, taskState(m, "task"))

		done()
		require.Equal(t, membershipapi.TaskStopped, taskState(m, "task"))

		// A new leadership starts a new term.
		g.isLeader.Store(true)
		m.checkLeadership(ctx)
		synctest.Wait()

		require.Len(t, leaderTask.started, 1, "the leader tasks start with the second term")
		secondTerm := <-leaderTask.started
		require.NoError(t, secondTerm.Err())

		// A failed check leaves the leadership unknown, so the term goes on: every run of a task checks the leadership itself.
		g.err.Store(true)
		m.checkLeadership(ctx)

		require.NoError(t, secondTerm.Err())
		require.Empty(t, leaderTask.stopped)
		require.Empty(t, leaderTask.started)

		g.err.Store(false)
		m.checkLeadership(ctx)
		require.NoError(t, secondTerm.Err())
		require.Empty(t, leaderTask.started)

		// A term, which ended without the leadership moving, is started again by the next check.
		m.termMu.Lock()
		m.endTerm()
		m.termMu.Unlock()

		m.checkLeadership(ctx)
		synctest.Wait()

		require.Len(t, leaderTask.stopped, 1, "the tasks of the ended term are stopped before the new term starts them")
		<-leaderTask.stopped
		require.Len(t, leaderTask.started, 1, "the leader tasks start with the third term")
		thirdTerm := <-leaderTask.started
		require.NoError(t, thirdTerm.Err())

		// Once stopped, the leader tasks don't start again.
		require.Empty(t, m.stopLeaderTasks(ctx))
		require.Error(t, thirdTerm.Err())
		require.Len(t, leaderTask.stopped, 1, "the leader tasks stop for good")
		<-leaderTask.stopped

		m.checkLeadership(ctx)
		_, _, ok = m.LeaderContext("task")
		require.False(t, ok)
		require.Empty(t, leaderTask.started)
	})
}

// blockingConfigRepo blocks the read of the shared config until release is closed.
type blockingConfigRepo struct {
	ConfigRepo

	release chan struct{}
	gets    atomic.Int32
}

func (r *blockingConfigRepo) GetSharedConfig(context.Context) (*config.SharedConfig, error) {
	r.gets.Add(1)
	<-r.release

	return nil, errReloadNotTested
}

func TestMembership_checkLeadership_resyncSharedConfig(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		// Setup
		leaderTask := newRecordingTask("task")
		g := &leaderGateway{addresses: []string{"192.0.2.2:8443", "192.0.2.3:8443"}}
		g.isLeader.Store(true)
		m := newLeaderTestMembership(ctx, cancel, g, &busyTasks{}, leaderTask)

		var mu sync.Mutex
		var asked []string
		release := make(chan struct{})

		blocking := &blockingConfigRepo{release: release}
		var repo ConfigRepo = blocking
		m.configRepo.Store(&repo)

		m.reloadConfigOnMember = func(_ context.Context, address string) error {
			mu.Lock()
			asked = append(asked, address)
			mu.Unlock()

			<-release

			return nil
		}

		// Run test
		m.checkLeadership(ctx)
		synctest.Wait()

		gotLocalReloads := blocking.gets.Load()
		gotStarted := len(leaderTask.started)

		close(release)
		synctest.Wait()

		mu.Lock()
		gotAsked := slices.Clone(asked)
		mu.Unlock()

		// Assert
		require.Equal(t, int32(1), gotLocalReloads, "a new leader reloads its own shared config")
		require.Equal(t, 1, gotStarted, "the leader tasks start while the local reload still waits")
		require.ElementsMatch(t, g.addresses, gotAsked, "a new leader asks every other member to reload the shared config")
		require.Empty(t, m.stopLeaderTasks(ctx), "the leader tasks stop")
	})
}

func TestMembership_checkLeadership_lostLeadershipForgetsPendingMembers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		// Setup
		g := &leaderGateway{}
		g.isLeader.Store(true)
		m := newLeaderTestMembership(ctx, cancel, g, &busyTasks{})

		m.checkLeadership(ctx)
		synctest.Wait()

		m.resyncReturnedMembers([]string{localAddress, "192.0.2.2:8443"}, []string{"192.0.2.2:8443"})
		pendingBefore := len(m.configResync.pending)

		// Run test
		g.isLeader.Store(false)
		m.checkLeadership(ctx)
		synctest.Wait()

		// Assert
		require.Equal(t, 1, pendingBefore, "the unavailable member is pending")
		require.Empty(t, m.configResync.pending, "a lost leadership forgets the pending members, since the next leader asks all members")
	})
}

func TestMembership_handOverTasks_perTask(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		waiting := newRecordingTask("waiting")
		free := newRecordingTask("free")
		busy := &busyTasks{tasks: map[string][]string{"waiting": {"192.0.2.2:8443"}}}

		g := &leaderGateway{}
		g.isLeader.Store(true)
		m := newLeaderTestMembership(ctx, cancel, g, busy, waiting, free)

		// A task no other member runs starts right away, the other one waits.
		m.checkLeadership(ctx)
		synctest.Wait()

		require.Len(t, free.started, 1)
		require.Empty(t, waiting.started)

		// A task waiting to be started counts as stopped, so it never holds up another member.
		require.Equal(t, membershipapi.TaskStopped, taskState(m, "waiting"))

		time.Sleep(5 * time.Second)
		synctest.Wait()
		require.Empty(t, waiting.started, "the task waits, while another member runs it")

		// Once the other member stopped it, the task starts within a round.
		busy.clear()
		time.Sleep(m.handoverInterval)
		synctest.Wait()
		require.Len(t, waiting.started, 1)
		require.Equal(t, membershipapi.TaskRunning, taskState(m, "waiting"))

		require.Empty(t, m.stopLeaderTasks(ctx))
	})
}

func TestMembership_handOverTasks_leadershipLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		waiting := newRecordingTask("waiting")
		free := newRecordingTask("free")
		busy := &busyTasks{tasks: map[string][]string{"waiting": {"192.0.2.2:8443"}}}

		g := &leaderGateway{}
		g.isLeader.Store(true)
		m := newLeaderTestMembership(ctx, cancel, g, busy, waiting, free)

		m.checkLeadership(ctx)
		synctest.Wait()
		require.Len(t, free.started, 1)

		// The leadership moves to another member. The handover starts no more tasks. The leadership check stops the started task.
		g.isLeader.Store(false)
		busy.clear()
		time.Sleep(m.handoverInterval)
		synctest.Wait()
		require.Empty(t, waiting.started, "no task starts without the leadership")
		require.Empty(t, free.stopped, "only the leadership check ends the term")

		m.checkLeadership(ctx)
		synctest.Wait()

		require.Len(t, free.stopped, 1, "the started task is stopped")
		require.Empty(t, waiting.started, "the waiting task is not started anymore")
		_, _, ok := m.LeaderContext("free")
		require.False(t, ok)

		busy.clear()
		time.Sleep(time.Minute)
		synctest.Wait()
		require.Empty(t, waiting.started, "the handover of an ended term starts nothing")

		// A new leadership starts a new handover.
		g.isLeader.Store(true)
		m.checkLeadership(ctx)
		synctest.Wait()
		require.Len(t, waiting.started, 1)
		require.Len(t, free.started, 2)

		require.Empty(t, m.stopLeaderTasks(ctx))
	})
}

func TestMembership_handOverTasks_leadershipFlip(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		waiting := newRecordingTask("waiting")
		var beforeStart atomic.Int32
		waiting.BeforeStart = func(context.Context) { beforeStart.Add(1) }

		free := newRecordingTask("free")
		busy := &busyTasks{tasks: map[string][]string{"waiting": {"192.0.2.2:8443"}}}

		g := &leaderGateway{}
		g.isLeader.Store(true)
		m := newLeaderTestMembership(ctx, cancel, g, busy, waiting, free)

		m.checkLeadership(ctx)
		synctest.Wait()
		require.Len(t, free.started, 1)

		// Shortly before the timeout the handover misses the leadership for two rounds. The term keeps running.
		time.Sleep(m.handoverTimeout - 2*time.Second)
		synctest.Wait()
		g.notLeader.Store(2)
		busy.clear()
		time.Sleep(m.handoverInterval)
		synctest.Wait()

		require.Empty(t, waiting.started, "no task starts in a round without the leadership")
		require.Zero(t, beforeStart.Load(), "BeforeStart does not run in a round without the leadership")

		// The handover continues with a new timeout. A busy task still waits for the other member.
		busy.set(map[string][]string{"waiting": {"192.0.2.2:8443"}})
		time.Sleep(5 * time.Second)
		synctest.Wait()
		require.Empty(t, waiting.started, "the task waits while another member runs it")
		require.Empty(t, free.stopped, "the started task keeps running")

		busy.clear()
		time.Sleep(m.handoverInterval)
		synctest.Wait()
		require.Len(t, waiting.started, 1, "the task starts once the other member stopped it")
		require.Equal(t, int32(1), beforeStart.Load())
		require.Len(t, free.started, 1)

		require.Empty(t, m.stopLeaderTasks(ctx))
	})
}

func TestMembership_handOverTasks_localWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		task := newRecordingTask("task")
		busy := &busyTasks{}

		g := &leaderGateway{}
		g.isLeader.Store(true)
		m := newLeaderTestMembership(ctx, cancel, g, busy, task)

		m.checkLeadership(ctx)
		synctest.Wait()
		require.Len(t, task.started, 1)

		// Work of the task is still in flight, when the leadership moves on.
		_, done, ok := m.LeaderContext("task")
		require.True(t, ok)

		g.isLeader.Store(false)
		m.checkLeadership(ctx)
		<-task.stopped

		// The leadership returns: the task waits for its own work of the former term.
		g.isLeader.Store(true)
		m.checkLeadership(ctx)
		time.Sleep(5 * time.Second)
		synctest.Wait()
		require.Len(t, task.started, 1, "the task does not start, while its work of the former term is in flight on this member")

		done()
		time.Sleep(m.handoverInterval)
		synctest.Wait()
		require.Len(t, task.started, 2)

		require.Empty(t, m.stopLeaderTasks(ctx))
	})
}

func TestMembership_handOverTasks_localWorkMembersFailed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		task := newRecordingTask("task")
		busy := &busyTasks{}

		var emitted []warning.Warning

		g := &leaderGateway{}
		g.isLeader.Store(true)
		m := newLeaderTestMembership(ctx, cancel, g, busy, task)

		m.checkLeadership(ctx)
		synctest.Wait()
		require.Len(t, task.started, 1, "the task starts with the first term")

		_, done, ok := m.LeaderContext("task")
		require.True(t, ok, "the task accepts work in its term")

		g.isLeader.Store(false)
		m.checkLeadership(ctx)
		<-task.stopped

		// The other members cannot be asked, while the work of the former term is still in flight.
		m.warnings = &warningMock.WarningServiceMock{
			EmitFunc: func(ctx context.Context, w warning.Warning) {
				emitted = append(emitted, w)
			},
		}
		busy.err.Store(true)
		g.isLeader.Store(true)
		m.checkLeadership(ctx)
		time.Sleep(m.handoverTimeout + m.handoverInterval)
		synctest.Wait()

		require.Len(t, task.started, 2, "the task starts once the handover timed out")
		require.Len(t, emitted, 1, "the incomplete handover is reported")
		require.Contains(t, emitted[0].Messages[0], strconv.Quote(localAddress), "the warning names this member, which still has work in flight")

		done()
		require.Empty(t, m.stopLeaderTasks(ctx))
	})
}

func TestMembership_startLeaderTask_once(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		task := newRecordingTask("task")

		g := &leaderGateway{}
		g.isLeader.Store(true)
		m := newLeaderTestMembership(ctx, cancel, g, &busyTasks{}, task)

		m.checkLeadership(ctx)
		synctest.Wait()
		require.Len(t, task.started, 1)

		m.termMu.Lock()
		term := m.term
		m.termMu.Unlock()

		require.True(t, m.startLeaderTask(term, task.LeaderTask))
		require.Len(t, task.started, 1, "a task runs only once on this member")

		require.Empty(t, m.stopLeaderTasks(ctx))
	})
}

func TestMembership_handOverTasks_checkFailed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		waiting := newRecordingTask("waiting")
		free := newRecordingTask("free")
		busy := &busyTasks{tasks: map[string][]string{"waiting": {"192.0.2.2:8443"}}}

		g := &leaderGateway{}
		g.isLeader.Store(true)
		m := newLeaderTestMembership(ctx, cancel, g, busy, waiting, free)

		m.checkLeadership(ctx)
		synctest.Wait()
		require.Len(t, free.started, 1)

		// A failed check during the handover neither ends the term nor starts a task, the handover goes on.
		g.err.Store(true)
		busy.clear()
		time.Sleep(5 * m.handoverInterval)
		synctest.Wait()

		require.Empty(t, free.stopped)
		require.Empty(t, waiting.started)

		g.err.Store(false)
		time.Sleep(m.handoverInterval)
		synctest.Wait()
		require.Len(t, waiting.started, 1)

		// The periodic check finds the term running and leaves it alone.
		m.checkLeadership(ctx)
		synctest.Wait()
		require.Len(t, free.started, 1)
		require.Len(t, waiting.started, 1)

		require.Empty(t, m.stopLeaderTasks(ctx))
	})
}

func TestMembership_handOverTasks_checkFailedTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		waiting := newRecordingTask("waiting")
		busy := &busyTasks{tasks: map[string][]string{"waiting": {"192.0.2.2:8443"}}}

		var emitted []warning.Warning

		g := &leaderGateway{}
		g.isLeader.Store(true)
		m := newLeaderTestMembership(ctx, cancel, g, busy, waiting)
		m.warnings = &warningMock.WarningServiceMock{
			EmitFunc: func(ctx context.Context, w warning.Warning) {
				emitted = append(emitted, w)
			},
		}

		m.checkLeadership(ctx)
		synctest.Wait()

		// The leadership check fails until the timeout has passed.
		g.err.Store(true)
		time.Sleep(m.handoverTimeout)
		synctest.Wait()
		require.Empty(t, waiting.started, "no task starts while the leadership check fails")

		g.err.Store(false)
		time.Sleep(m.handoverInterval)
		synctest.Wait()

		require.Len(t, waiting.started, 1, "failed checks do not restart the timeout")
		require.Len(t, emitted, 1, "the incomplete handover is reported")
		require.Contains(t, emitted[0].Messages[0], `"192.0.2.2:8443"`, "the warning names the member still running the task")

		require.Empty(t, m.stopLeaderTasks(ctx))
	})
}

func TestMembership_handOverTasks_timeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		waiting := newRecordingTask("waiting")
		busy := &busyTasks{tasks: map[string][]string{"waiting": {"192.0.2.2:8443"}}}

		var emitted []warning.Warning
		var removed []api.WarningScope

		g := &leaderGateway{}
		g.isLeader.Store(true)
		m := newLeaderTestMembership(ctx, cancel, g, busy, waiting)
		m.warnings = &warningMock.WarningServiceMock{
			EmitFunc: func(ctx context.Context, w warning.Warning) {
				emitted = append(emitted, w)
			},
			RemoveStaleFunc: func(ctx context.Context, scope api.WarningScope, newWarnings warning.Warnings) {
				removed = append(removed, scope)
			},
		}

		m.checkLeadership(ctx)

		time.Sleep(m.handoverTimeout - time.Second)
		synctest.Wait()
		require.Empty(t, waiting.started)

		// Once the handover timed out, the task starts anyway and the member still running it is named in a warning.
		time.Sleep(2 * time.Second)
		synctest.Wait()
		require.Len(t, waiting.started, 1)
		require.Len(t, emitted, 1)
		require.Equal(t, api.WarningTypeLeaderHandoverIncomplete, emitted[0].Type)
		scope := api.WarningScope{Scope: emitted[0].Scope, EntityType: emitted[0].EntityType, Entity: emitted[0].Entity}
		require.Equal(t, leaderHandoverScope, scope)
		require.Contains(t, emitted[0].Messages[0], `"192.0.2.2:8443"`)
		require.Empty(t, removed)

		// A clean handover of the next term removes the warning.
		g.isLeader.Store(false)
		m.checkLeadership(ctx)
		<-waiting.stopped

		g.isLeader.Store(true)
		busy.clear()
		m.checkLeadership(ctx)
		synctest.Wait()
		require.Len(t, waiting.started, 2)
		require.Equal(t, []api.WarningScope{leaderHandoverScope}, removed)

		require.Empty(t, m.stopLeaderTasks(ctx))
	})
}

func TestMembership_handOverTasks_beforeStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		refresh := newRecordingTask("refresh")
		busy := &busyTasks{tasks: map[string][]string{"refresh": {"192.0.2.2:8443"}}}

		var events []string
		refresh.BeforeStart = func(context.Context) {
			events = append(events, "before start")
		}

		g := &leaderGateway{}
		g.isLeader.Store(true)
		m := newLeaderTestMembership(ctx, cancel, g, busy, refresh)

		// The hook waits like its task, while another member still runs it.
		m.checkLeadership(ctx)
		synctest.Wait()
		require.Empty(t, events)

		busy.clear()
		time.Sleep(m.handoverInterval)
		synctest.Wait()
		require.Equal(t, []string{"before start"}, events)
		require.Len(t, refresh.started, 1, "the task starts after its hook")

		// Every term runs the hook again.
		g.isLeader.Store(false)
		m.checkLeadership(ctx)
		<-refresh.stopped

		g.isLeader.Store(true)
		m.checkLeadership(ctx)
		synctest.Wait()
		require.Equal(t, []string{"before start", "before start"}, events)
		require.Len(t, refresh.started, 2)

		require.Empty(t, m.stopLeaderTasks(ctx))
	})
}

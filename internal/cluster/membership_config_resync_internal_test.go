package cluster

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	envMock "github.com/FuturFusion/operations-center/internal/environment/mock"
)

func TestMembership_resyncReturnedMembers_inFlight(t *testing.T) {
	t.Parallel()

	// Setup
	const member3 = "192.0.2.3:8443"

	all := []string{"192.0.2.1:8443", "192.0.2.2:8443", member3}

	var calls atomic.Int32
	release := make(chan struct{})

	m := &membership{
		reloadConfigOnMember: func(context.Context, string) error {
			calls.Add(1)
			<-release

			return nil
		},
	}

	m.term = t.Context()

	// Run test
	m.resyncReturnedMembers(all, []string{member3})
	m.resyncReturnedMembers(all, []string{})
	m.resyncReturnedMembers(all, []string{})
	close(release)
	m.configResync.running.Wait()

	m.resyncReturnedMembers(all, []string{})
	m.configResync.running.Wait()

	// Assert
	require.Equal(t, int32(1), calls.Load(), "a member is asked once while its request runs, and not again after it reloaded")
}

func TestMembership_resyncReturnedMembers_resetDuringRequest(t *testing.T) {
	t.Parallel()

	// Setup
	const member3 = "192.0.2.3:8443"

	all := []string{"192.0.2.1:8443", "192.0.2.2:8443", member3}

	release := make(chan struct{})

	m := &membership{
		reloadConfigOnMember: func(context.Context, string) error {
			<-release

			return nil
		},
	}

	m.term = t.Context()

	m.resyncReturnedMembers(all, []string{member3})
	m.resyncReturnedMembers(all, []string{})

	// Run test
	m.configResync.reset()
	m.resyncReturnedMembers(all, []string{member3})
	close(release)
	m.configResync.running.Wait()

	// Assert
	require.Equal(t, map[string]struct{}{member3: {}}, m.configResync.pending, "a request of the former term does not remove the member unavailable again")
}

func TestMembership_resyncReturnedMembers(t *testing.T) {
	const (
		member1 = "192.0.2.1:8443"
		member2 = "192.0.2.2:8443"
		member3 = "192.0.2.3:8443"
	)

	all := []string{member1, member2, member3}

	type round struct {
		members     []string
		unavailable []string
		failing     map[string]error
		before      func(m *membership)
	}

	neverReachedErr := &net.OpError{Op: "dial", Err: errors.New("connection refused")}

	noop := func(*membership) {}
	reset := func(m *membership) { m.configResync.reset() }

	running := func(t *testing.T) context.Context {
		t.Helper()

		return t.Context()
	}

	tests := []struct {
		name   string
		term   func(t *testing.T) context.Context
		rounds []round

		wantAsked [][]string
	}{
		{
			name: "member available all along",
			term: running,
			rounds: []round{
				{members: all, unavailable: []string{}, failing: map[string]error{}, before: noop},
				{members: all, unavailable: []string{}, failing: map[string]error{}, before: noop},
			},

			wantAsked: [][]string{{}, {}},
		},
		{
			name: "member available again",
			term: running,
			rounds: []round{
				{members: all, unavailable: []string{member3}, failing: map[string]error{}, before: noop},
				{members: all, unavailable: []string{member3}, failing: map[string]error{}, before: noop},
				{members: all, unavailable: []string{}, failing: map[string]error{}, before: noop},
				{members: all, unavailable: []string{}, failing: map[string]error{}, before: noop},
			},

			wantAsked: [][]string{{}, {}, {member3}, {}},
		},
		{
			name: "member never reached is asked again",
			term: running,
			rounds: []round{
				{members: all, unavailable: []string{member2, member3}, failing: map[string]error{}, before: noop},
				{members: all, unavailable: []string{}, failing: map[string]error{member3: neverReachedErr}, before: noop},
				{members: all, unavailable: []string{}, failing: map[string]error{}, before: noop},
				{members: all, unavailable: []string{}, failing: map[string]error{}, before: noop},
			},

			wantAsked: [][]string{{}, {member2, member3}, {member3}, {}},
		},
		{
			name: "member failing to reload is not asked again",
			term: running,
			rounds: []round{
				{members: all, unavailable: []string{member2, member3}, failing: map[string]error{}, before: noop},
				{members: all, unavailable: []string{}, failing: map[string]error{member3: errors.New("listener failed")}, before: noop},
				{members: all, unavailable: []string{}, failing: map[string]error{member3: errors.New("listener failed")}, before: noop},
			},

			wantAsked: [][]string{{}, {member2, member3}, {}},
		},
		{
			name: "removed member is not asked",
			term: running,
			rounds: []round{
				{members: all, unavailable: []string{member3}, failing: map[string]error{}, before: noop},
				{members: []string{member1, member2}, unavailable: []string{}, failing: map[string]error{}, before: noop},
			},

			wantAsked: [][]string{{}, {}},
		},
		{
			name: "lost leadership forgets the members",
			term: running,
			rounds: []round{
				{members: all, unavailable: []string{member3}, failing: map[string]error{}, before: noop},
				{members: all, unavailable: []string{}, failing: map[string]error{}, before: reset},
			},

			wantAsked: [][]string{{}, {}},
		},
		{
			name: "member is not asked without a running term",
			term: func(*testing.T) context.Context { return nil },
			rounds: []round{
				{members: all, unavailable: []string{member3}, failing: map[string]error{}, before: noop},
				{members: all, unavailable: []string{}, failing: map[string]error{}, before: noop},
			},

			wantAsked: [][]string{{}, {}},
		},
		{
			name: "member is not asked after the term ended",
			term: func(t *testing.T) context.Context {
				t.Helper()

				ctx, cancel := context.WithCancel(t.Context())
				cancel()

				return ctx
			},
			rounds: []round{
				{members: all, unavailable: []string{member3}, failing: map[string]error{}, before: noop},
				{members: all, unavailable: []string{}, failing: map[string]error{}, before: noop},
			},

			wantAsked: [][]string{{}, {}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var mu sync.Mutex
			var asked []string
			var failing map[string]error

			m := &membership{
				reloadConfigOnMember: func(_ context.Context, address string) error {
					mu.Lock()
					defer mu.Unlock()

					asked = append(asked, address)

					return failing[address]
				},
			}

			m.term = tc.term(t)

			// Run test
			gotAsked := make([][]string, 0, len(tc.rounds))
			for _, r := range tc.rounds {
				mu.Lock()
				asked = []string{}
				failing = r.failing
				mu.Unlock()

				r.before(m)
				m.resyncReturnedMembers(r.members, r.unavailable)
				m.configResync.running.Wait()

				gotAsked = append(gotAsked, asked)
			}

			// Assert
			require.Len(t, gotAsked, len(tc.wantAsked))
			for i := range tc.wantAsked {
				require.ElementsMatch(t, tc.wantAsked[i], gotAsked[i], "members asked to reload in round %d", i)
			}
		})
	}
}

func TestMembership_resyncSharedConfig(t *testing.T) {
	tests := []struct {
		name        string
		failing     map[string]error
		notifierErr error

		wantAsked []string
		wantMsg   string
	}{
		{
			name:        "all members reachable",
			failing:     map[string]error{},
			notifierErr: nil,

			wantAsked: []string{"192.0.2.2:8443", "192.0.2.3:8443"},
			wantMsg:   "a new leader asks every member to reload",
		},
		{
			name:        "member failing to reload",
			failing:     map[string]error{"192.0.2.2:8443": errors.New("connection refused")},
			notifierErr: nil,

			wantAsked: []string{"192.0.2.2:8443", "192.0.2.3:8443"},
			wantMsg:   "a member failing to reload does not stop the others",
		},
		{
			name:        "notifier failing",
			failing:     map[string]error{},
			notifierErr: errors.New("no cluster certificate"),

			wantAsked: []string{},
			wantMsg:   "a new leader asks no member without a notifier",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var mu sync.Mutex
			var asked []string

			m := &membership{
				gateway: &memberGateway{addresses: []string{"192.0.2.2:8443", "192.0.2.3:8443"}, notifierErr: tc.notifierErr},
				reloadConfigOnMember: func(_ context.Context, address string) error {
					mu.Lock()
					defer mu.Unlock()

					asked = append(asked, address)

					return tc.failing[address]
				},
			}

			// Run test
			m.resyncSharedConfig(t.Context())
			m.configResync.running.Wait()

			// Assert
			require.ElementsMatch(t, tc.wantAsked, asked, tc.wantMsg)
		})
	}
}

// Not parallel, since it changes the global configuration.
func TestMembership_resyncSharedConfig_localReload(t *testing.T) {
	// Setup
	config.InitTest(t, &envMock.EnvironmentMock{
		HasIncusOSStateDirFunc: func() bool { return false },
		ClusteredFunc:          func() bool { return true },
	}, nil)

	want := []string{strings.Repeat("ef", 32)}

	stored := config.SharedConfig{
		Network:  config.GetNetwork(),
		Security: config.GetSecurity(),
		Settings: config.GetSettings(),
		Updates:  config.GetUpdates(),
	}
	stored.Security.TrustedTLSClientCertFingerprints = want

	var repo ConfigRepo = &sharedConfigRepo{stored: stored}

	var mu sync.Mutex
	var asked []string

	m := &membership{
		gateway: &memberGateway{addresses: []string{"192.0.2.2:8443", "192.0.2.3:8443"}},
		reloadConfigOnMember: func(_ context.Context, address string) error {
			mu.Lock()
			defer mu.Unlock()

			asked = append(asked, address)

			return nil
		},
	}

	m.configRepo.Store(&repo)

	// Run test
	m.resyncSharedConfig(t.Context())
	m.configResync.running.Wait()

	// Assert
	require.Equal(t, want, config.GetSecurity().TrustedTLSClientCertFingerprints, "a new leader applies the stored shared config")
	require.ElementsMatch(t, []string{"192.0.2.2:8443", "192.0.2.3:8443"}, asked, "a new leader asks every member to reload")
}

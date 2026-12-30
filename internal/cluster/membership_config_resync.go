package cluster

import (
	"context"
	"log/slog"
	"sync"

	cowsqlcluster "github.com/cowsql/go-cowsql/cluster"
	cowsqltls "github.com/cowsql/go-cowsql/cluster/tls"

	"github.com/FuturFusion/operations-center/internal/util/logger"
)

// configResync tracks the members, which might have missed a shared config change while they were unavailable.
// Only the leader uses it.
type configResync struct {
	mu sync.Mutex

	// pending holds the addresses of the members, which were unavailable and did not reload the shared config since.
	pending map[string]struct{}

	// inFlight holds the addresses of the members, which are asked to reload right now.
	inFlight map[string]struct{}

	// running tracks the requests to the members, so tests can wait for them.
	running sync.WaitGroup
}

// reset forgets the pending members. A new leader asks all members to reload anyway.
func (r *configResync) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.pending = nil
	r.inFlight = nil
}

// resyncReturnedMembers asks each member, which is available again after a heartbeat round, to reload the shared config.
// members holds the addresses of all cluster members, unavailable the ones the heartbeat round did not reach.
// A member never reached stays pending, so the next heartbeat round asks it again.
// A member reached but failing the request is not asked again, its periodic reload catches up.
func (m *membership) resyncReturnedMembers(members []string, unavailable []string) {
	r := &m.configResync

	// The requests end with the term, since only the leader asks the members.
	m.termMu.Lock()
	ctx := m.term
	m.termMu.Unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.pending == nil {
		r.pending = map[string]struct{}{}
		r.inFlight = map[string]struct{}{}
	}

	for _, address := range unavailable {
		r.pending[address] = struct{}{}
	}

	current := make(map[string]struct{}, len(members))
	for _, address := range members {
		current[address] = struct{}{}
	}

	unreachable := make(map[string]struct{}, len(unavailable))
	for _, address := range unavailable {
		unreachable[address] = struct{}{}
	}

	for address := range r.pending {
		// A removed member never comes back.
		_, ok := current[address]
		if !ok {
			delete(r.pending, address)
			continue
		}

		_, ok = unreachable[address]
		if ok {
			continue
		}

		_, ok = r.inFlight[address]
		if ok || ctx == nil || ctx.Err() != nil {
			continue
		}

		r.inFlight[address] = struct{}{}
		pending, inFlight := r.pending, r.inFlight

		// The request runs beside the heartbeats, so a slow member does not delay them.
		r.running.Go(func() {
			err := m.reloadSharedConfigOnMember(ctx, address)

			r.mu.Lock()
			defer r.mu.Unlock()

			delete(inFlight, address)

			if err != nil && neverReached(err) {
				slog.WarnContext(ctx, "Cluster member available again was not reached to reload the shared config", slog.String("address", address), logger.Err(err))
				return
			}

			// A reset meanwhile replaced the pending members.
			delete(pending, address)

			if err != nil {
				slog.WarnContext(ctx, "Request to let a cluster member available again reload the shared config failed, its periodic reload catches up", slog.String("address", address), logger.Err(err))
				return
			}

			slog.DebugContext(ctx, "Cluster member available again reloaded the shared config", slog.String("address", address))
		})
	}
}

// resyncSharedConfig reloads the shared config of a new leader and asks all other members to reload theirs.
// The former leader might not have asked the members, which were unavailable, so they hold an older config.
// It is best effort: a failure is only logged, the periodic reload of each member catches up later.
func (m *membership) resyncSharedConfig(term context.Context) {
	// The reloads run beside the handover of the leader tasks, so a change in progress or an unavailable member does not delay it.
	m.configResync.running.Go(func() {
		err := m.ReloadSharedConfig(term)
		if err != nil {
			slog.WarnContext(term, "New cluster leader failed to reload the shared config", logger.Err(err))
		} else {
			slog.DebugContext(term, "New cluster leader reloaded the shared config")
		}

		notifier, err := m.gateway.NewNotifier(term, m.gateway.NetworkCert(), m.gateway.ServerCert(), cowsqlcluster.NotifyTryAll)
		if err != nil {
			slog.WarnContext(term, "New cluster leader failed to ask the members to reload the shared config", logger.Err(err))
			return
		}

		_ = notifier(func(ctx context.Context, address string, _ cowsqltls.CertInfo, _ cowsqltls.CertInfo) error {
			err := m.reloadSharedConfigOnMember(ctx, address)
			if err != nil {
				slog.WarnContext(ctx, "Cluster member did not reload the shared config for the new leader", slog.String("address", address), logger.Err(err))
			}

			return nil
		})
	})
}

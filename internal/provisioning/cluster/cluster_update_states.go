package cluster

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/util/ptr"
	"github.com/FuturFusion/operations-center/shared/api"
)

// rollingUpdateStateKind tells the control loop, how the server it is working on
// is moved out of its current update state.
type rollingUpdateStateKind int

const (
	// rollingUpdateStateKindUnsupported is a state, the run has no way to drive a
	// server out of. It is the zero value, so a state, which is not described in
	// rollingUpdateStates, ends the run instead of being silently skipped.
	rollingUpdateStateKindUnsupported rollingUpdateStateKind = iota

	// rollingUpdateStateKindDone is a state, in which the server has no work left.
	rollingUpdateStateKindDone

	// rollingUpdateStateKindTrigger issues the step of the state.
	rollingUpdateStateKindTrigger

	// rollingUpdateStateKindWait waits for the step, which has been triggered.
	rollingUpdateStateKindWait

	// rollingUpdateStateKindSettle waits for a delay to pass, which no step is
	// accounted against.
	rollingUpdateStateKindSettle

	// rollingUpdateStateKindHold waits for the server to leave a state, which the
	// run did not cause.
	rollingUpdateStateKindHold
)

// rollingUpdateOutOfOrder tells the control loop, how a server in a given update
// state is treated, while the run works on another one.
type rollingUpdateOutOfOrder int

const (
	// rollingUpdateOutOfOrderBenign is a state, a server may sit in until its turn
	// comes.
	rollingUpdateOutOfOrderBenign rollingUpdateOutOfOrder = iota

	// rollingUpdateOutOfOrderBlocks is a state, only the server, the run is
	// working on, may be in.
	rollingUpdateOutOfOrderBlocks

	// rollingUpdateOutOfOrderHolds is a state, the server leaves on its own. The
	// run waits for this, before it continues with any server.
	rollingUpdateOutOfOrderHolds
)

// rollingUpdateKeptEvacuated tells the control loop, how a server, which the run
// leaves evacuated, is treated in a state, which would otherwise put it back
// into service.
type rollingUpdateKeptEvacuated int

const (
	rollingUpdateKeptEvacuatedNone rollingUpdateKeptEvacuated = iota

	// rollingUpdateKeptEvacuatedTolerated only exempts the server from blocking
	// the one, the run is working on. It still owes the step of the state, since
	// being left evacuated does not spare it the reboot, which activates its
	// staged update.
	rollingUpdateKeptEvacuatedTolerated

	// rollingUpdateKeptEvacuatedDone additionally leaves the server here, which is
	// where the reported progress stops counting steps for it as well.
	rollingUpdateKeptEvacuatedDone
)

// rollingUpdateStateDefinition describes, how the control loop treats a server in
// a single update state.
type rollingUpdateStateDefinition struct {
	kind rollingUpdateStateKind

	// step is the step a trigger issues and a wait waits for.
	step provisioning.ServerUpdateStep

	// retries is the number of attempts a trigger is granted for its step, which
	// it shares with the wait, that falls back to it.
	retries int

	// timeout is the time a wait is granted, after which nothing is going to
	// report the outcome of the step anymore.
	timeout time.Duration

	// settleDelay is the time a settle waits for, before it moves the server on.
	// In contrast to a timeout, it is a minimum rather than a maximum.
	settleDelay time.Duration

	// retrigger says, whether a wait, whose step has stalled, falls back to
	// issuing the step again. A step, which can not be issued a second time, ends
	// the run instead.
	retrigger bool

	// awaitMembersOnline holds the trigger back, until the server sees all
	// cluster members online and they can reach the server. The wait, that falls
	// back to the trigger, does not check this.
	awaitMembersOnline bool

	keptEvacuated rollingUpdateKeptEvacuated
	outOfOrder    rollingUpdateOutOfOrder
}

// rollingUpdateStates holds the per server state machine of a cluster wide
// rolling restart or rolling reboot.
//
// api.ServerUpdateStateUndefined and api.ServerUpdateStateUpdating are
// deliberately absent: neither is a state of this machine. An update ends the run
// wherever it is observed. An undefined state holds the run and ends it, if the
// server does not leave the state in time.
var rollingUpdateStates = map[api.ServerUpdateState]rollingUpdateStateDefinition{
	api.ServerUpdateStateUpToDate: {
		kind: rollingUpdateStateKindDone,
	},

	// serverUpdateStateForRollingUpdate reports NeedsUpdate = false, so the run
	// never observes a pending update.
	api.ServerUpdateStateUpdatePending: {
		kind: rollingUpdateStateKindUnsupported,
	},

	api.ServerUpdateStateEvacuationPending: {
		kind:    rollingUpdateStateKindTrigger,
		step:    provisioning.ServerUpdateStepEvacuate,
		retries: config.ClusterRollingUpdateStepRetries,
	},

	api.ServerUpdateStateEvacuating: {
		kind:       rollingUpdateStateKindWait,
		step:       provisioning.ServerUpdateStepEvacuate,
		timeout:    config.ClusterRollingUpdateEvacuateTimeout,
		retrigger:  true,
		outOfOrder: rollingUpdateOutOfOrderBlocks,
	},

	api.ServerUpdateStateInMaintenanceRebootPending: {
		kind:          rollingUpdateStateKindTrigger,
		step:          provisioning.ServerUpdateStepReboot,
		retries:       config.ClusterRollingUpdateStepRetries,
		keptEvacuated: rollingUpdateKeptEvacuatedTolerated,
		outOfOrder:    rollingUpdateOutOfOrderBlocks,
	},

	api.ServerUpdateStateInMaintenanceRebooting: {
		// A server, which does not come back, can not be rebooted again, so the step
		// has no trigger to fall back to and ends the run instead.
		kind:       rollingUpdateStateKindWait,
		step:       provisioning.ServerUpdateStepReboot,
		timeout:    config.ClusterRollingUpdateRebootTimeout,
		outOfOrder: rollingUpdateOutOfOrderHolds,
	},

	api.ServerUpdateStateInMaintenanceRestorePending: {
		// Right after the reboot, the server and the other members can have a stale
		// view of each other, and the migrations back to the server can fail.
		kind:               rollingUpdateStateKindTrigger,
		step:               provisioning.ServerUpdateStepRestore,
		retries:            config.ClusterRollingUpdateStepRetries,
		awaitMembersOnline: true,
		keptEvacuated:      rollingUpdateKeptEvacuatedDone,
		outOfOrder:         rollingUpdateOutOfOrderBlocks,
	},

	api.ServerUpdateStateInMaintenanceRestoring: {
		kind:       rollingUpdateStateKindWait,
		step:       provisioning.ServerUpdateStepRestore,
		timeout:    config.ClusterRollingUpdateRestoreTimeout,
		retrigger:  true,
		outOfOrder: rollingUpdateOutOfOrderBlocks,
	},

	api.ServerUpdateStateInMaintenancePostRestore: {
		// A cluster, which configures no post restore delay, is granted this one,
		// rather than no delay at all.
		kind:        rollingUpdateStateKindSettle,
		settleDelay: config.ClusterRollingUpdatePostRestoreDelay,
		outOfOrder:  rollingUpdateOutOfOrderBlocks,
	},

	// A server, which is not a member of a clustered Incus, can not be evacuated,
	// so the run has no way to drive it through the cycle.
	api.ServerUpdateStateRebootPending: {
		kind:       rollingUpdateStateKindUnsupported,
		outOfOrder: rollingUpdateOutOfOrderBlocks,
	},

	// The run only reboots evacuated servers, so this reboot is not its own.
	api.ServerUpdateStateRebooting: {
		kind:       rollingUpdateStateKindHold,
		outOfOrder: rollingUpdateOutOfOrderHolds,
	},
}

// rollingUpdateOrder returns the servers in the order the run works on them. A
// server, that a run has evacuated, comes first. Behind another server, it would
// fail the run as being updated out of turn.
func rollingUpdateOrder(servers provisioning.Servers) provisioning.Servers {
	servers = slices.Clone(servers)
	slices.SortStableFunc(servers, func(a provisioning.Server, b provisioning.Server) int {
		switch {
		case a.StatusInternal.Update.WasEvacuatedByRun() == b.StatusInternal.Update.WasEvacuatedByRun():
			return 0

		case a.StatusInternal.Update.WasEvacuatedByRun():
			return -1

		default:
			return 1
		}
	})

	return servers
}

// rollingUpdateStepTrigger returns the call, which issues the given step on the
// server. It is shared by the state, which triggers the step, and by the wait,
// which falls back to issuing it again.
func (s *clusterService) rollingUpdateStepTrigger(cluster provisioning.Cluster, server provisioning.Server, step provisioning.ServerUpdateStep) func(context.Context) error {
	switch step {
	case provisioning.ServerUpdateStepUpdate:
		updateRequest := rollingUpdateRequest(cluster.UpdateStatus.InProgressStatus, server)

		return func(ctx context.Context) error {
			return s.serverSvc.UpdateSystemByName(ctx, server.Name, updateRequest, true)
		}

	case provisioning.ServerUpdateStepEvacuate:
		return func(ctx context.Context) error {
			return s.serverSvc.EvacuateSystemByName(ctx, server.Name, true, false)
		}

	case provisioning.ServerUpdateStepReboot:
		return func(ctx context.Context) error {
			return s.serverSvc.RebootSystemByName(ctx, server.Name, true)
		}

	case provisioning.ServerUpdateStepRestore:
		restoreModeSkip := cluster.Config.RollingRestart.RestoreMode == "skip"

		return func(ctx context.Context) error {
			return s.serverSvc.RestoreSystemByName(ctx, server.Name, true, false, restoreModeSkip)
		}
	}

	return nil
}

// rollingUpdateAfterMembersOnline runs the trigger, once the server sees all
// cluster members online and they can reach the server. Otherwise, it fails the
// run after config.ClusterRollingUpdateMembersOnlineTimeout.
func (s *clusterService) rollingUpdateAfterMembersOnline(cluster provisioning.Cluster, servers provisioning.Servers, server provisioning.Server, trigger func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		err := s.checkRestoreMembersOnline(ctx, servers, server)
		if err != nil {
			return err
		}

		// The checks can take long enough for the user to cancel the run.
		currentCluster, err := s.repo.GetByName(ctx, cluster.Name)
		if err != nil {
			return fmt.Errorf("Failed to get cluster %q after checking its members: %w", cluster.Name, err)
		}

		if !isSameRollingUpdateRun(cluster, *currentCluster) {
			slog.InfoContext(ctx, "Cluster rolling update was canceled or changed during the member checks, skipping", slog.String("cluster", cluster.Name), slog.String("server", server.Name))
			return nil
		}

		return trigger(ctx)
	}
}

// rollingUpdateWaitsSince returns the time, from which a wait for the state of
// the server is measured. A server, that did not change since an earlier run,
// is granted the full time again.
func rollingUpdateWaitsSince(server provisioning.Server) time.Time {
	if server.StatusInternal.Update != nil && server.StatusInternal.Update.StartedAt.After(server.LastStatusUpdated) {
		return server.StatusInternal.Update.StartedAt
	}

	return server.LastStatusUpdated
}

// rollingUpdateHold holds the run, until the server has left a state, which the
// run did not cause. It fails the run after
// config.ClusterRollingUpdateServerStateTimeout.
func (s *clusterService) rollingUpdateHold(server provisioning.Server, state api.ServerUpdateState) func(context.Context) error {
	return func(ctx context.Context) error {
		status := server.Status.String()
		if server.StatusDetail != api.ServerStatusDetailNone {
			status += ", " + server.StatusDetail.String()
		}

		timeout := config.ClusterRollingUpdateServerStateTimeout
		if s.now().Sub(rollingUpdateWaitsSince(server)) > timeout {
			return domain.NewErrorf(domain.ErrTerminal, "", "The rolling update cannot continue, server %q did not become ready within %s, status %q", server.Name, timeout, status).
				WithHintf("Check the state of server %q, cancel the operation and start it again.", server.Name).
				WithDetail("server", server.Name).
				WithDetail("connection_url", server.ConnectionURL).
				WithDetail("state", state.String()).
				WithDetail("timeout", timeout.String())
		}

		return domain.NewRetryableErr(fmt.Errorf("The rolling update waits for server %q, status %q", server.Name, status))
	}
}

func (s *clusterService) checkRestoreMembersOnline(ctx context.Context, servers provisioning.Servers, server provisioning.Server) error {
	evacuatedMembers := []string{server.Name}
	var membersInService provisioning.Servers
	for _, member := range servers {
		if ptr.From(member.VersionData.InMaintenance) == api.InMaintenanceEvacuated {
			evacuatedMembers = append(evacuatedMembers, member.Name)
			continue
		}

		if member.Name != server.Name {
			membersInService = append(membersInService, member)
		}
	}

	err := s.checkRestoredServerMembersOnline(ctx, server, len(servers), evacuatedMembers)
	if err == nil {
		err = s.checkServerReachable(ctx, membersInService, server)
	}

	if err == nil {
		return nil
	}

	timeout := config.ClusterRollingUpdateMembersOnlineTimeout
	if s.now().Sub(rollingUpdateWaitsSince(server)) > timeout {
		return domain.NewErrorf(domain.ErrTerminal, "", "Server %q is not ready for the restore after %s: %s", server.Name, timeout, domain.UserMessage(err)).
			WithHintf("Check that all cluster members are online and can reach server %q, cancel the operation and start it again.", server.Name).
			WithDetail("server", server.Name).
			WithDetail("step", string(provisioning.ServerUpdateStepRestore)).
			WithDetail("timeout", timeout.String()).
			WithCause(err)
	}

	return domain.NewRetryableErr(fmt.Errorf("Server %q is not ready for the restore yet: %w", server.Name, err))
}

func (s *clusterService) checkRestoredServerMembersOnline(ctx context.Context, server provisioning.Server, wantMembers int, evacuatedMembers []string) error {
	ctx, cancel := context.WithTimeout(ctx, config.ClusterRollingUpdateMembersOnlineRequestTimeout)
	defer cancel()

	return s.checkClusterMembersOnline(ctx, server, wantMembers, evacuatedMembers)
}

func (s *clusterService) checkMemberReachable(ctx context.Context, member provisioning.Server, serverName string) error {
	ctx, cancel := context.WithTimeout(ctx, config.ClusterRollingUpdateMembersOnlineRequestTimeout)
	defer cancel()

	return s.client.CheckClusterMemberReachable(ctx, member, serverName)
}

// checkServerReachable checks, that the given members can reach the server.
// Incus reports an evacuated server as "Evacuated", even if the other members
// still consider it offline. The migrations back to the server then fail.
func (s *clusterService) checkServerReachable(ctx context.Context, members provisioning.Servers, server provisioning.Server) error {
	for _, member := range members {
		err := s.checkMemberReachable(ctx, member, server.Name)
		if err != nil {
			return err
		}
	}

	return nil
}

// rollingUpdateRequest returns the update request for what the run covers, empty if the server needs none of it.
func rollingUpdateRequest(inProgressStatus api.ClusterUpdateInProgressStatus, server provisioning.Server) api.ServerUpdatePost {
	if len(inProgressStatus.Applications) == 0 {
		// An OS update covers the applications as well, unless restricted with OSOnly.
		return api.ServerUpdatePost{
			OS: api.ServerUpdateApplication{
				Name:          "os",
				TriggerUpdate: true,
			},
			OSOnly: inProgressStatus.OSOnly,
		}
	}

	updateRequest := api.ServerUpdatePost{}
	for _, application := range server.VersionData.Applications {
		if !slices.Contains(inProgressStatus.Applications, application.Name) || !ptr.From(application.NeedsUpdate) {
			continue
		}

		updateRequest.Applications = append(updateRequest.Applications, api.ServerUpdateApplication{
			Name:          application.Name,
			TriggerUpdate: true,
		})
	}

	return updateRequest
}

// rollingRestartPostRestoreDelay is the time waited between the restore of a
// server and the evacuation of the next one, which grants the cluster enough
// time to move the instances back to the restored server.
func rollingRestartPostRestoreDelay(cluster provisioning.Cluster, defaultDelay time.Duration) time.Duration {
	if cluster.Config.RollingRestart.PostRestoreDelay == "" {
		return defaultDelay
	}

	// The duration is validated on save, so it can only fail to parse if it is
	// empty, which is handled above.
	postRestoreDelay, _ := time.ParseDuration(cluster.Config.RollingRestart.PostRestoreDelay)

	return postRestoreDelay
}

// removeOutdatedRestoreWarning removes the warning about a pending outcome, if
// the restore has succeeded since the control loop has read the server. The
// success may have removed the warnings before this one was emitted.
func (s *clusterService) removeOutdatedRestoreWarning(ctx context.Context, serverName string) error {
	server, err := s.serverSvc.GetByName(ctx, serverName)
	if err != nil {
		return fmt.Errorf("Failed to get server %q to check the outcome of its restore: %w", serverName, err)
	}

	if server.StatusInternal.Update != nil && !server.StatusInternal.Update.RestoreSucceededAt.IsZero() {
		s.warning.RemoveStale(ctx, provisioning.ServerLifecycleOperationWarningScope(serverName), nil)
	}

	return nil
}

// rollingUpdateSettle ends the settle period after the restore of a server, or
// parks the run until the delay has passed. Nothing has been triggered on the
// server, so there is no step to account the period against and no attempt to
// spend on it.
//
// Incus can put the cluster member back into service, even if it fails to move
// instances back. So the run first waits for the outcome of the restore, at most
// until the restore timeout. A warning tells the user about the wait, and that
// the run continues without an outcome.
func (s *clusterService) rollingUpdateSettle(cluster provisioning.Cluster, server provisioning.Server) func(context.Context) error {
	if server.StatusInternal.Update.RestoreOutcomePending(s.now()) {
		return func(ctx context.Context) error {
			waitsUntil := server.StatusInternal.Update.RestoreTriggeredAt.Add(provisioning.ServerUpdateStepRestore.Timeout())
			s.warnRestoreOutcomef(ctx, server, "The result of the restore of server %q is not known yet. The cluster operation waits for it until %s.", server.Name, waitsUntil.UTC().Format(time.RFC3339))

			return s.removeOutdatedRestoreWarning(ctx, server.Name)
		}
	}

	// The default is taken from the state, this is the settle of, so there is no
	// way to drive the settle with a delay, the table does not declare.
	defaultDelay := rollingUpdateStates[api.ServerUpdateStateInMaintenancePostRestore].settleDelay

	// Without a reported success, the delay starts at the last status change.
	settlesSince := server.LastStatusUpdated
	if server.StatusInternal.Update != nil && !server.StatusInternal.Update.RestoreSucceededAt.IsZero() {
		settlesSince = server.StatusInternal.Update.RestoreSucceededAt
	}

	if settlesSince.Add(rollingRestartPostRestoreDelay(cluster, defaultDelay)).Before(s.now()) {
		return func(ctx context.Context) error {
			err := s.serverSvc.PostRestoreSystemDoneByName(ctx, server.Name)
			if err != nil {
				return err
			}

			if server.StatusInternal.Update.RestoreOutcomeOpen() {
				s.warnRestoreOutcomef(ctx, server, "The result of the restore of server %q is unknown. The cluster operation continues. Check that all instances are back on the server.", server.Name)
			}

			return nil
		}
	}

	return func(ctx context.Context) error {
		return nil
	}
}

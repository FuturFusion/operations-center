package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/ptr"
	"github.com/FuturFusion/operations-center/internal/warning"
	"github.com/FuturFusion/operations-center/shared/api"
)

// claimRollingUpdateStep takes the claim on a step of a cluster wide run for the
// given server, which the caller is about to trigger.
func (s *serverService) claimRollingUpdateStep(server *provisioning.Server, step provisioning.ServerUpdateStep) error {
	serverUpdate := server.StatusInternal.Update
	if !serverUpdate.IsActive() {
		return nil
	}

	now := s.now()

	if serverUpdate.InFlight(now) {
		return domain.NewRetryableErr(fmt.Errorf("Step %q for server %q is in flight", step, server.Name))
	}

	retries := step.Retries()
	if serverUpdate.Step == step {
		if serverUpdate.Retries >= retries {
			return domain.NewErrorf(domain.ErrTerminal, "", "Failed to %s server %q in %d attempts: %s", step, server.Name, retries, serverUpdate.FailureReason()).
				WithHintf("Resolve the reported problem on server %q, cancel the operation and start it again.", server.Name).
				WithDetail("server", server.Name).
				WithDetail("step", string(step)).
				WithDetail("first_error", serverUpdate.FirstError).
				WithDetail("last_error", serverUpdate.LastError)
		}

		// A failed attempt is not retried immediately. The condition, which made
		// it fail, is often transient but needs longer to clear than the control
		// loop needs to pick the server up again.
		if serverUpdate.RetryBackoffRemaining(now, s.rollingUpdateStepRetryBackoff) > 0 {
			return domain.NewRetryableErr(
				domain.NewErrorf(nil, "", "Step %q for server %q backs off for %s after a failed attempt: %s", step, server.Name, s.rollingUpdateStepRetryBackoff, serverUpdate.LastError).
					WithDetail("server", server.Name).
					WithDetail("step", string(step)).
					WithDetail("last_error", serverUpdate.LastError),
			)
		}
	}

	serverUpdate.Claim(now, step)

	return nil
}

// claimClusterUpdateStep takes the claim on a step, which only a cluster wide run
// triggers. It refuses the step, if the run was canceled in the meantime.
func (s *serverService) claimClusterUpdateStep(server *provisioning.Server, step provisioning.ServerUpdateStep) error {
	if !server.StatusInternal.Update.IsActive() {
		return domain.NewErrorf(domain.ErrTerminal, "", "Server %q does not take part in a cluster operation", server.Name).
			WithHintf("Cancel the operation and start it again.").
			WithDetail("server", server.Name).
			WithDetail("step", string(step))
	}

	return s.claimRollingUpdateStep(server, step)
}

// stepCallback returns the callback for the outcome of a step, which runs on
// the server in the background. For a manually triggered step, it is the only
// thing that rewinds the transient state of the server.
func (s *serverService) stepCallback(name string, step provisioning.ServerUpdateStep, clusterUpdate bool, previousServer provisioning.Server) func(ctx context.Context, err error) {
	// Evacuate and restore share the scope, so a later success of either one
	// clears the warning.
	scope := provisioning.ServerLifecycleOperationWarningScope(name)

	return func(ctx context.Context, stepErr error) {
		// The error comes from the operation directly. It did not pass the error
		// wrapper middleware of the client.
		stepErr = domain.RetryableWrapper()(stepErr)
		if stepErr == nil {
			// Record the success first. Otherwise, the control loop can still emit a
			// warning about the pending outcome after the removal.
			if clusterUpdate && step == provisioning.ServerUpdateStepRestore {
				s.recordRestoreSuccess(ctx, name)
			}

			s.warning.RemoveStale(ctx, scope, nil)

			return
		}

		// The warning is also emitted for an accepted earlier attempt. The operator
		// then sees a cluster member, which is stuck in a transient state.
		s.emitServerWarning(ctx, name, warning.NewWarningFromError(api.WarningTypeServerLifecycleOperationFailed, scope, stepErr, "Failed to %s server %q", step, name))

		if isStepAlreadyRunning(step, stepErr) {
			// The earlier attempt still runs, so the transient state is kept.
			// Polling clears it, once the server reaches the state.
			keep := true
			if clusterUpdate {
				keep = s.acceptStepAlreadyRunning(ctx, name, step, stepErr)
			}

			if keep {
				slog.InfoContext(ctx, "An earlier attempt of the step is still running on the server", slog.String("server", name), slog.String("step", string(step)), logger.Err(stepErr))
				return
			}
		}

		s.recordStepFailure(ctx, name, step, clusterUpdate, previousServer, stepErr)
	}
}

func isStepAlreadyRunning(step provisioning.ServerUpdateStep, err error) bool {
	switch step {
	case provisioning.ServerUpdateStepEvacuate:
		return errors.Is(err, provisioning.ErrAlreadyEvacuating)

	case provisioning.ServerUpdateStepRestore:
		return errors.Is(err, provisioning.ErrAlreadyRestoring)

	default:
		return false
	}
}

// isRestoreOutcome reports whether the error tells that the restore has failed.
// Otherwise a restore can still be running and succeed.
func isRestoreOutcome(err error) bool {
	return !errors.Is(err, provisioning.ErrOperationOutcomeUnknown) && !errors.Is(err, provisioning.ErrAlreadyRestoring)
}

// isEvacuationFailure reports whether the error tells that the server is not
// evacuated. Otherwise it is evacuated or an evacuation can still succeed.
func isEvacuationFailure(err error) bool {
	return !errors.Is(err, provisioning.ErrOperationOutcomeUnknown) &&
		!errors.Is(err, provisioning.ErrAlreadyEvacuating) &&
		!errors.Is(err, provisioning.ErrAlreadyEvacuated)
}

// acceptStepAlreadyRunning keeps the step of a rolling update in flight, because
// an earlier attempt is still running. Polling releases the step, once the
// server reaches the state. It returns false, if the step already accepted this
// once. The caller then fails the attempt, so a stuck cluster member does not
// block the run. It returns true without a change, if the run no longer works
// on the step. Then no attempt of the run is left to count.
func (s *serverService) acceptStepAlreadyRunning(ctx context.Context, name string, step provisioning.ServerUpdateStep, stepErr error) bool {
	accepted := true
	err := transaction.Do(ctx, func(ctx context.Context) error {
		server, err := s.repo.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q by name: %w", name, err)
		}

		serverUpdate := server.StatusInternal.Update
		if !serverUpdate.IsActive() || serverUpdate.Step != step {
			// Keep the state, as for a step outside of a run.
			return nil
		}

		accepted = serverUpdate.AcceptAlreadyRunning(step, stepErr)
		if !accepted {
			return nil
		}

		return s.repo.Update(ctx, *server)
	})
	if err != nil {
		// The step stays in flight. Its timeout ends it, if nothing runs.
		slog.ErrorContext(ctx, "Failed to record that a step is already running", slog.String("server", name), slog.String("step", string(step)), logger.Err(err))
		return true
	}

	return accepted
}

// recordStepFailure rewinds the status detail and the Incus maintenance state,
// which Operations Center set when it triggered the step. Only a step of a
// rolling update counts as a failed attempt of the run.
//
// The rewind only happens if the status detail still belongs to the step. This
// does not tell apart two attempts of the same step.
func (s *serverService) recordStepFailure(ctx context.Context, name string, step provisioning.ServerUpdateStep, clusterUpdate bool, previousServer provisioning.Server, stepErr error) {
	var server *provisioning.Server
	err := transaction.Do(ctx, func(ctx context.Context) error {
		var err error

		server, err = s.repo.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q by name: %w", name, err)
		}

		if clusterUpdate {
			server.StatusInternal.Update.Fail(s.now(), step, stepErr)

			if step == provisioning.ServerUpdateStepRestore && isRestoreOutcome(stepErr) {
				server.StatusInternal.Update.FailRestore(stepErr)
			}

			if step == provisioning.ServerUpdateStepEvacuate && isEvacuationFailure(stepErr) {
				server.StatusInternal.Update.ClearEvacuatedByRun()
			}
		}

		if step.OwnsStatusDetail(server.StatusDetail) {
			server.StatusDetail = api.ServerStatusDetailNone
			server.LastStatusUpdated = s.now()

			rewindIncusInMaintenance(server, incusInMaintenance(previousServer))
		}

		// The user has not evacuated the server, so it still belongs to the run.
		if !clusterUpdate && previousServer.StatusInternal.Update.WasEvacuatedByRun() && incusInMaintenance(*server) == api.InMaintenanceEvacuated {
			server.StatusInternal.Update.MarkEvacuatedByRun()
		}

		return s.repo.Update(ctx, *server)
	})
	if err != nil {
		slog.ErrorContext(ctx, "Failed to record the failure of a step", slog.String("server", name), slog.String("step", string(step)), logger.Err(err))
		return
	}

	server.SignalLifecycleEvent(s.signalLifecycleEventDelay)
}

// recordRestoreSuccess ends the wait of the control loop for the outcome of the
// restore. The post restore delay starts now.
func (s *serverService) recordRestoreSuccess(ctx context.Context, name string) {
	var server *provisioning.Server
	err := transaction.Do(ctx, func(ctx context.Context) error {
		var err error

		server, err = s.repo.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q by name: %w", name, err)
		}

		if !server.StatusInternal.Update.RestoreOutcomeOpen() {
			return nil
		}

		server.StatusInternal.Update.SucceedRestore(s.now())

		return s.repo.Update(ctx, *server)
	})
	if err != nil {
		slog.ErrorContext(ctx, "Failed to record the success of the restore", slog.String("server", name), logger.Err(err))
		return
	}

	server.SignalLifecycleEvent(s.signalLifecycleEventDelay)
}

func rewindIncusInMaintenance(server *provisioning.Server, previousInMaintenance api.InMaintenanceState) {
	for i := range server.VersionData.Applications {
		application := &server.VersionData.Applications[i]
		if !domain.IsApplicationNameIncusKind(application.Name) {
			continue
		}

		// Polling may already have reported the actual state.
		if application.InMaintenance == api.InMaintenanceEvacuating || application.InMaintenance == api.InMaintenanceRestoring {
			application.InMaintenance = previousInMaintenance
		}

		return
	}
}

func incusInMaintenance(server provisioning.Server) api.InMaintenanceState {
	for _, application := range server.VersionData.Applications {
		if !domain.IsApplicationNameIncusKind(application.Name) {
			continue
		}

		// A rewind to a transient state would never resolve, so use the state
		// before the transition.
		switch application.InMaintenance {
		case api.InMaintenanceEvacuating:
			return api.NotInMaintenance

		case api.InMaintenanceRestoring:
			return api.InMaintenanceEvacuated

		default:
			return application.InMaintenance
		}
	}

	return api.NotInMaintenance
}

// BeginUpdateRunByCluster starts a cluster wide rolling update or rolling reboot
// for every server of the cluster.
func (s *serverService) BeginUpdateRunByCluster(ctx context.Context, clusterName string, rebootPending bool) error {
	return transaction.Do(ctx, func(ctx context.Context) error {
		servers, err := s.repo.GetAllWithFilter(ctx, provisioning.ServerFilter{
			Cluster: &clusterName,
		})
		if err != nil {
			return fmt.Errorf("Failed to get servers of cluster %q: %w", clusterName, err)
		}

		now := s.now()

		for _, server := range servers {
			// The repository does not store the calculated fields.
			server.VersionData.Compute("", nil)

			triggered := server.StatusInternal.Update.TriggeredUpdate()
			evacuated := ptr.From(server.VersionData.InMaintenance) == api.InMaintenanceEvacuated
			evacuatedByRun := evacuated && server.StatusInternal.Update.WasEvacuatedByRun()

			server.StatusInternal.Update = &provisioning.ServerUpdate{
				Triggered:      triggered,
				StartedAt:      now,
				RebootPending:  rebootPending || serverOwesReboot(server),
				KeepEvacuated:  evacuated && !evacuatedByRun,
				EvacuatedByRun: evacuatedByRun,
			}

			if isTransientStatusDetail(server.StatusDetail) {
				server.StatusDetail = api.ServerStatusDetailNone
				server.LastStatusUpdated = now
			}

			err = s.repo.Update(ctx, server)
			if err != nil {
				return fmt.Errorf("Failed to start the update run for server %q: %w", server.Name, err)
			}
		}

		return nil
	})
}

// KeepEvacuatedByCluster records the servers, which the user has evacuated since
// the launch of the run. Call it before the run evacuates the first server.
func (s *serverService) KeepEvacuatedByCluster(ctx context.Context, clusterName string) error {
	return transaction.Do(ctx, func(ctx context.Context) error {
		servers, err := s.repo.GetAllWithFilter(ctx, provisioning.ServerFilter{
			Cluster: &clusterName,
		})
		if err != nil {
			return fmt.Errorf("Failed to get servers of cluster %q: %w", clusterName, err)
		}

		for _, server := range servers {
			// The repository does not store the calculated fields.
			server.VersionData.Compute("", nil)

			update := server.StatusInternal.Update
			evacuated := ptr.From(server.VersionData.InMaintenance) == api.InMaintenanceEvacuated
			if !update.IsActive() || !evacuated || update.WasEvacuatedByRun() || update.KeepsEvacuated() {
				continue
			}

			update.KeepEvacuated = true

			err = s.repo.Update(ctx, server)
			if err != nil {
				return fmt.Errorf("Failed to keep server %q evacuated: %w", server.Name, err)
			}
		}

		return nil
	})
}

// EndUpdateRunByCluster drops what the run has recorded about the servers of the
// cluster.
func (s *serverService) EndUpdateRunByCluster(ctx context.Context, clusterName string) error {
	return transaction.Do(ctx, func(ctx context.Context) error {
		servers, err := s.repo.GetAllWithFilter(ctx, provisioning.ServerFilter{
			Cluster: &clusterName,
		})
		if err != nil {
			return fmt.Errorf("Failed to get servers of cluster %q: %w", clusterName, err)
		}

		for _, server := range servers {
			if !server.StatusInternal.Update.IsActive() {
				continue
			}

			server.StatusInternal.Update.EndRun()

			if server.StatusInternal.Update.IsEmpty() {
				server.StatusInternal.Update = nil
			}

			err = s.repo.Update(ctx, server)
			if err != nil {
				return fmt.Errorf("Failed to end the update run for server %q: %w", server.Name, err)
			}
		}

		return nil
	})
}

// isIncusInService reports, whether the server reports its Incus as a cluster
// member in service.
func isIncusInService(versionData api.ServerVersionData) bool {
	return slices.ContainsFunc(versionData.Applications, func(application api.ApplicationVersionData) bool {
		return domain.IsApplicationNameIncusKind(application.Name) && application.InMaintenance == api.NotInMaintenance
	})
}

// keepIncusInMaintenance keeps the recorded maintenance state of Incus in version
// data, which was fetched before this state was recorded.
func keepIncusInMaintenance(versionData *api.ServerVersionData, recorded api.ServerVersionData) {
	isIncus := func(application api.ApplicationVersionData) bool {
		return domain.IsApplicationNameIncusKind(application.Name)
	}

	i := slices.IndexFunc(versionData.Applications, isIncus)
	j := slices.IndexFunc(recorded.Applications, isIncus)
	if i < 0 || j < 0 {
		return
	}

	versionData.Applications = slices.Clone(versionData.Applications)
	versionData.Applications[i].InMaintenance = recorded.Applications[j].InMaintenance
}

// serverOwesReboot reports, whether the server has an IncusOS update, that is
// staged but not booted yet.
func serverOwesReboot(server provisioning.Server) bool {
	if ptr.From(server.VersionData.NeedsReboot) {
		return true
	}

	return server.VersionData.OS.VersionNext != "" && server.VersionData.OS.VersionNext != server.VersionData.OS.Version
}

// isTransientStatusDetail reports, whether the status detail is one Operations
// Center sets while it waits for a step of a rolling update to complete and
// which it may rewind, when it launches a run.
func isTransientStatusDetail(statusDetail api.ServerStatusDetail) bool {
	switch statusDetail {
	case api.ServerStatusDetailReadyUpdatingOS,
		api.ServerStatusDetailReadyUpdatingApplication,
		api.ServerStatusDetailReadyEvacuating,
		api.ServerStatusDetailReadyRestoring:
		return true
	}

	return false
}

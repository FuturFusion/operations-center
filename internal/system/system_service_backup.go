package system

import (
	"context"
	"fmt"
	"io"
	"log/slog"

	"github.com/lxc/incus/v7/shared/revert"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/shared/api"
)

// Backup creates a backup, the backup of a cluster restores to a standalone server.
func (s *systemService) Backup(ctx context.Context, options BackupOptions) (io.ReadCloser, error) {
	return s.backupRepo.Create(ctx, options, func(ctx context.Context, dir string) error {
		return s.databaseRepo.Snapshot(ctx, dir, options)
	}, s.memberFilesRepo)
}

func (s *systemService) Restore(ctx context.Context, archive io.Reader) error {
	if !s.restoreMu.TryLock() {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "A restore is already in progress")
	}

	reverter := revert.New()
	defer reverter.Fail()

	reverter.Add(s.restoreMu.Unlock)

	err := s.checkNotClustered()
	if err != nil {
		return err
	}

	err = s.checkNoOperationInProgress(ctx)
	if err != nil {
		return err
	}

	dir, err := s.backupRepo.Extract(ctx, archive)
	if err != nil {
		return err
	}

	reverter.Add(func() {
		err := s.backupRepo.Discard(ctx)
		if err != nil {
			slog.WarnContext(ctx, "Failed to discard backup after unsuccessful restore", logger.Err(err))
		}
	})

	err = s.validateBackup(ctx, dir)
	if err != nil {
		return err
	}

	// The state might have changed during the upload.
	err = s.checkNotClustered()
	if err != nil {
		return err
	}

	err = s.checkNoOperationInProgress(ctx)
	if err != nil {
		return err
	}

	err = s.backupRepo.Stage(ctx)
	if err != nil {
		return err
	}

	reverter.Success()

	// The staged restore is applied by the restarted daemon.
	s.requestRestart()

	return nil
}

func (s *systemService) IsRestoreApplied(ctx context.Context) bool {
	return s.backupRepo.IsRestoreApplied(ctx)
}

func (s *systemService) AbortRestoredOperations(ctx context.Context) error {
	clusters, err := s.clusterSvc.GetAll(ctx)
	if err != nil {
		return fmt.Errorf("Failed to get clusters after restore: %w", err)
	}

	for _, cluster := range clusters {
		if !cluster.IsUpdateRunning() {
			continue
		}

		slog.InfoContext(ctx, "Aborting cluster operation after restore", slog.String("cluster", cluster.Name), slog.String("operation", string(cluster.UpdateStatus.InProgressStatus.InProgress)))

		err = s.clusterSvc.AbortClusterOperation(ctx, cluster.Name)
		if err != nil {
			return fmt.Errorf("Failed to abort operation of cluster %q after restore: %w", cluster.Name, err)
		}
	}

	servers, err := s.serverSvc.GetAll(ctx)
	if err != nil {
		return fmt.Errorf("Failed to get servers after restore: %w", err)
	}

	for _, server := range servers {
		if !server.StatusInternal.Deployment.IsActive() {
			continue
		}

		slog.InfoContext(ctx, "Cancelling server deployment after restore", slog.String("server", server.Name))

		// Skip the cleanup, the server might have been deployed since.
		err = s.serverSvc.CancelDeploymentByName(ctx, server.Name, true)
		if err != nil {
			return fmt.Errorf("Failed to cancel deployment of server %q after restore: %w", server.Name, err)
		}
	}

	return nil
}

func (s *systemService) CompleteRestore(ctx context.Context) error {
	return s.backupRepo.CompleteRestore(ctx)
}

// checkNotClustered prevents a restore on a cluster, a backup is restored on a standalone server.
func (s *systemService) checkNotClustered() error {
	if !s.env.Clustered() {
		return nil
	}

	return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Backup cannot be restored while Operations Center is clustered").
		WithHintf("Restore the backup on a standalone Operations Center, for example a member removed from the cluster, then enable clustering on it and join the other members.")
}

// checkNoOperationInProgress prevents a restore, while an operation is in progress.
func (s *systemService) checkNoOperationInProgress(ctx context.Context) error {
	servers, err := s.serverSvc.GetAll(ctx)
	if err != nil {
		return fmt.Errorf("Failed to get servers: %w", err)
	}

	for _, server := range servers {
		if server.StatusInternal.Deployment.IsActive() {
			return serverOperationInProgressErr(server.Name, "being deployed")
		}

		switch server.StatusDetail {
		case api.ServerStatusDetailReadyUpdatingOS,
			api.ServerStatusDetailReadyUpdatingApplication,
			api.ServerStatusDetailReadyEvacuating,
			api.ServerStatusDetailReadyRestoring:
			return serverOperationInProgressErr(server.Name, string(server.StatusDetail))
		}
	}

	clusters, err := s.clusterSvc.GetAll(ctx)
	if err != nil {
		return fmt.Errorf("Failed to get clusters: %w", err)
	}

	// A failed cluster operation is stopped and does not prevent a restore.
	for _, cluster := range clusters {
		if cluster.IsUpdateRunning() {
			return clusterOperationInProgressErr(cluster.Name, string(cluster.UpdateStatus.InProgressStatus.InProgress))
		}
	}

	return nil
}

func serverOperationInProgressErr(name string, operation string) error {
	return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Backup cannot be restored while server %q is %s", name, operation).
		WithHintf("Wait for the operation to complete or abort it first.").
		WithDetail("server", name)
}

func clusterOperationInProgressErr(name string, operation string) error {
	return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Backup cannot be restored while cluster %q is %s", name, operation).
		WithHintf("Wait for the operation to complete or abort it first.").
		WithDetail("cluster", name)
}

// validateBackup verifies, that Operations Center can start with the backup in dir.
func (s *systemService) validateBackup(ctx context.Context, dir string) error {
	current, latest, err := s.databaseRepo.SchemaVersion(ctx, dir)
	if err != nil || current == 0 {
		return invalidBackupErr(err, "Backup contains an invalid database")
	}

	if current > latest {
		return domain.NewErrorf(domain.ErrInvalidArgument, "", "Backup has been created by a newer version of Operations Center").
			WithHintf("Update Operations Center before restoring this backup.")
	}

	standalone, err := s.databaseRepo.IsStandalone(ctx, dir)
	if err != nil || !standalone {
		return invalidBackupErr(err, "Backup is not of a standalone Operations Center")
	}

	return nil
}

// invalidBackupErr reports a backup, which can not be restored.
func invalidBackupErr(cause error, message string) error {
	return domain.NewErrorf(domain.ErrInvalidArgument, "", "%s", message).
		WithCause(cause).
		WithHintf("Provide a backup created by Operations Center.")
}

package system

import (
	"context"
	"io"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

type SystemService interface {
	GetCertificate(ctx context.Context) (system.Certificate, error)
	UpdateCertificate(ctx context.Context, certificatePEM string, keyPEM string) error
	TriggerCertificateRenew(ctx context.Context, force bool) (changed bool, _ error)
	PropagateCertificate(ctx context.Context) error

	GetNetworkConfig(ctx context.Context) system.Network
	UpdateNetworkConfig(ctx context.Context, cfg system.NetworkPut) error

	GetSecurityConfig(ctx context.Context) system.Security
	UpdateSecurityConfig(ctx context.Context, cfg system.SecurityPut) error

	GetSettingsConfig(ctx context.Context) system.Settings
	UpdateSettingsConfig(ctx context.Context, cfg system.SettingsPut) error

	GetUpdatesConfig(ctx context.Context) system.Updates
	UpdateUpdatesConfig(ctx context.Context, cfg system.UpdatesPut) error

	GetClusterConfig(ctx context.Context) system.Cluster
	UpdateClusterConfig(ctx context.Context, cfg system.ClusterPut) error

	CleanCache(ctx context.Context) error

	Backup(ctx context.Context, options BackupOptions) (io.ReadCloser, error)
	Restore(ctx context.Context, archive io.Reader) error

	// IsRestoreApplied reports, if this start applied a restore, which is not yet completed.
	IsRestoreApplied(ctx context.Context) bool

	// AbortRestoredOperations aborts the operations, which have been in progress at backup time.
	AbortRestoredOperations(ctx context.Context) error

	// CompleteRestore makes an applied restore final, it can not be rolled back afterwards.
	CompleteRestore(ctx context.Context) error
}

// CertificateRepo stores the server certificate and key.
type CertificateRepo interface {
	// GetServerCertificate returns the PEM encoded server certificate.
	GetServerCertificate(ctx context.Context) (certificatePEM []byte, _ error)

	// GetServerKeyPair returns the PEM encoded server certificate and key.
	GetServerKeyPair(ctx context.Context) (certificatePEM []byte, keyPEM []byte, _ error)

	// UpdateServerKeyPair persists the PEM encoded server certificate and key.
	// It writes the certificate first. If it fails, only the certificate might
	// be written.
	UpdateServerKeyPair(ctx context.Context, certificatePEM []byte, keyPEM []byte) error
}

type CacheRepo interface {
	CleanupAll(ctx context.Context) error
}

type BackupRepo interface {
	// Create returns the state as gzip compressed tar archive, snapshotDatabase writes the database to include to dir.
	// The files stored on the other cluster members are read through memberFiles.
	Create(ctx context.Context, options BackupOptions, snapshotDatabase func(ctx context.Context, dir string) error, memberFiles MemberFilesRepo) (io.ReadCloser, error)

	// Extract extracts archive and returns the directory holding the extracted state, which replaces a previous one.
	Extract(ctx context.Context, archive io.Reader) (dir string, _ error)

	// Stage hands the extracted state over to be applied by the next start.
	Stage(ctx context.Context) error

	// Discard removes the extracted state.
	Discard(ctx context.Context) error

	// IsRestoreApplied reports, if a restore is in place but not yet completed.
	IsRestoreApplied(ctx context.Context) bool

	// CompleteRestore removes the state replaced by a restore, which has been applied successfully.
	CompleteRestore(ctx context.Context) error
}

// MemberFilesRepo reads the files stored on the other cluster members.
type MemberFilesRepo interface {
	// GetRemote returns the file sets of stores, which the other cluster members store. It fails if such a member is offline.
	GetRemote(ctx context.Context, stores []string) ([]MemberFiles, error)

	// Open returns the files of the set as a tar archive.
	Open(ctx context.Context, files MemberFiles) (io.ReadCloser, error)
}

type DatabaseRepo interface {
	// Snapshot writes a copy of the database without the inventory to dir, the images are only kept, if they are part of the backup.
	Snapshot(ctx context.Context, dir string, options BackupOptions) error

	// SchemaVersion returns the current and the latest schema version of the database in dir.
	SchemaVersion(ctx context.Context, dir string) (current int, latest int, _ error)

	// IsStandalone reports, if the database in dir belongs to a standalone server.
	IsStandalone(ctx context.Context, dir string) (bool, error)
}

type ProvisioningClusterService interface {
	GetAll(ctx context.Context) (provisioning.Clusters, error)
	AbortClusterOperation(ctx context.Context, name string) error
}

type ProvisioningServerService interface {
	GetAll(ctx context.Context) (provisioning.Servers, error)
	GetAllWithFilter(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error)
	GetSystemProvider(ctx context.Context, name string) (provisioning.ServerSystemProvider, error)
	UpdateSystemProvider(ctx context.Context, name string, providerConfig provisioning.ServerSystemProvider) error
	RestartApplication(ctx context.Context, name string, applicationName string) error
	CancelDeploymentByName(ctx context.Context, name string, skipCleanup bool) error
}

// ACMEPort requests server certificates from an ACME server.
type ACMEPort interface {
	// RequestCertificate requests a new certificate and key for the configured domain.
	RequestCertificate(ctx context.Context, cfg system.SecurityACME) (*system.CertificatePost, error)
}

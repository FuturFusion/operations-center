package cluster

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"maps"
	"net"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
	"github.com/google/uuid"
	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus-os/incus-osd/api/images"
	incusapi "github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/revert"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/inventory"
	"github.com/FuturFusion/operations-center/internal/lifecycle"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	securitytls "github.com/FuturFusion/operations-center/internal/security/tls"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/certificate"
	"github.com/FuturFusion/operations-center/internal/util/expropts"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/ptr"
	"github.com/FuturFusion/operations-center/internal/util/structs"
	"github.com/FuturFusion/operations-center/internal/warning"
	"github.com/FuturFusion/operations-center/shared/api"
)

// Scopes of the warnings of a rolling update.
const (
	warningScopePollServers   = "poll_servers"
	warningScopeRollingUpdate = "rolling_update"
)

type clusterService struct {
	deployableApplications []string

	repo             provisioning.ClusterRepo
	localartifact    provisioning.ClusterArtifactRepo
	client           provisioning.ClusterClientPort
	serverSvc        provisioning.ServerService
	tokenSvc         provisioning.TokenService
	inventorySyncers map[domain.ResourceType]provisioning.InventorySyncer
	provisioner      provisioning.ClusterProvisioningPort
	warning          provisioning.WarningServicePort
	inventorySvc     interface {
		GetAllWithFilter(ctx context.Context, filter inventory.InventoryAggregateFilter) (inventory.InventoryAggregates, error)
	}

	createClusterConnectionTestTimeout     time.Duration
	createClusterRetryTimeout              time.Duration
	createClusterCertificateNotBeforeDelay time.Duration

	now func() time.Time

	signalLifecycleEventDelay time.Duration

	lifecycleEventHandlerBackoffStart time.Duration
	lifecycleEventHandlerBackoffLimit time.Duration

	clusterUpdatePendingUpdateRecheckInterval time.Duration

	removeServerFactoryResetWaitDelay           time.Duration
	removeServerDeleteClusterMemberRetryDelay   time.Duration
	removeServerDeleteClusterMemberRetryTimeout time.Duration

	meshTunnelInterfaceDetectionTimeout    time.Duration
	meshTunnelInterfaceDetectionRetryDelay time.Duration

	clusterMembersOnlineTimeout    time.Duration
	clusterMembersOnlineRetryDelay time.Duration

	clusterUpdateControlLoopMu        sync.Mutex
	clusterUpdateControlLoopClusterMu map[string]*sync.Mutex

	clusterUpdateProgress *clusterUpdateProgressLatch
}

var _ provisioning.ClusterService = &clusterService{}

type Option func(s *clusterService)

// WithDeployableApplications sets the primary applications that a factory
// reset with a token seed accepts. The first one is the default, if the token
// seed lists no application.
func WithDeployableApplications(applications []string) Option {
	return func(s *clusterService) {
		s.deployableApplications = applications
	}
}

func WithCreateRetryTimeout(timeout time.Duration) Option {
	return func(s *clusterService) {
		s.createClusterRetryTimeout = timeout
	}
}

func WithCreateClusterConnectionTestTimeout(timeout time.Duration) Option {
	return func(s *clusterService) {
		s.createClusterConnectionTestTimeout = timeout
	}
}

func WithCreateClusterCertificateNotBeforeDelay(delay time.Duration) Option {
	return func(s *clusterService) {
		s.createClusterCertificateNotBeforeDelay = delay
	}
}

// WithSignalLifecycleEventDelay sets the delay before the service signals a
// lifecycle event.
func WithSignalLifecycleEventDelay(delay time.Duration) Option {
	return func(s *clusterService) {
		s.signalLifecycleEventDelay = delay
	}
}

func WithNow(nowFunc func() time.Time) Option {
	return func(s *clusterService) {
		s.now = nowFunc
	}
}

func WithPendingUpdateRecheckInterval(d time.Duration) Option {
	return func(s *clusterService) {
		s.clusterUpdatePendingUpdateRecheckInterval = d
	}
}

func WithRemoveServerFactoryResetWaitDelay(delay time.Duration) Option {
	return func(s *clusterService) {
		s.removeServerFactoryResetWaitDelay = delay
	}
}

func WithRemoveServerDeleteClusterMemberRetryDelay(delay time.Duration) Option {
	return func(s *clusterService) {
		s.removeServerDeleteClusterMemberRetryDelay = delay
	}
}

// WithRemoveServerDeleteClusterMemberRetryTimeout limits the time to retry
// the deletion of a removed server from the cluster.
func WithRemoveServerDeleteClusterMemberRetryTimeout(timeout time.Duration) Option {
	return func(s *clusterService) {
		s.removeServerDeleteClusterMemberRetryTimeout = timeout
	}
}

func WithMeshTunnelInterfaceDetectionTimeout(timeout time.Duration) Option {
	return func(s *clusterService) {
		s.meshTunnelInterfaceDetectionTimeout = timeout
	}
}

func WithMeshTunnelInterfaceDetectionRetryDelay(delay time.Duration) Option {
	return func(s *clusterService) {
		s.meshTunnelInterfaceDetectionRetryDelay = delay
	}
}

func WithClusterMembersOnlineTimeout(timeout time.Duration) Option {
	return func(s *clusterService) {
		s.clusterMembersOnlineTimeout = timeout
	}
}

func WithClusterMembersOnlineRetryDelay(delay time.Duration) Option {
	return func(s *clusterService) {
		s.clusterMembersOnlineRetryDelay = delay
	}
}

func WithWarningEmitter(warn provisioning.WarningServicePort) Option {
	return func(s *clusterService) {
		s.warning = warn
	}
}

func New(
	repo provisioning.ClusterRepo,
	localartifact provisioning.ClusterArtifactRepo,
	client provisioning.ClusterClientPort,
	serverSvc provisioning.ServerService,
	tokenSvc provisioning.TokenService,
	inventorySyncers map[domain.ResourceType]provisioning.InventorySyncer,
	provisioner provisioning.ClusterProvisioningPort,
	inventorySvc interface {
		GetAllWithFilter(ctx context.Context, filter inventory.InventoryAggregateFilter) (inventory.InventoryAggregates, error)
	},
	opts ...Option,
) *clusterService {
	clusterSvc := &clusterService{
		repo:             repo,
		localartifact:    localartifact,
		client:           client,
		serverSvc:        serverSvc,
		tokenSvc:         tokenSvc,
		inventorySyncers: inventorySyncers,
		provisioner:      provisioner,
		inventorySvc:     inventorySvc,
		warning:          provisioning.LogWarningService{},

		deployableApplications: domain.DeployablePrimaryApplications(),

		createClusterConnectionTestTimeout:     30 * time.Second,
		createClusterRetryTimeout:              200 * time.Millisecond,
		createClusterCertificateNotBeforeDelay: 5 * time.Second,

		now: time.Now,

		signalLifecycleEventDelay: provisioning.DefaultSignalLifecycleEventDelay,

		lifecycleEventHandlerBackoffStart: 200 * time.Millisecond,
		lifecycleEventHandlerBackoffLimit: 60 * time.Second,

		clusterUpdatePendingUpdateRecheckInterval: 60 * time.Second,

		removeServerFactoryResetWaitDelay:           10 * time.Second,
		removeServerDeleteClusterMemberRetryDelay:   5 * time.Second,
		removeServerDeleteClusterMemberRetryTimeout: 1 * time.Minute,

		meshTunnelInterfaceDetectionTimeout:    2 * time.Minute,
		meshTunnelInterfaceDetectionRetryDelay: 5 * time.Second,

		clusterMembersOnlineTimeout:    2 * time.Minute,
		clusterMembersOnlineRetryDelay: 5 * time.Second,

		clusterUpdateControlLoopClusterMu: map[string]*sync.Mutex{},
		clusterUpdateProgress:             newClusterUpdateProgressLatch(),
	}

	for _, opt := range opts {
		opt(clusterSvc)
	}

	return clusterSvc
}

func (s *clusterService) SetInventorySyncers(inventorySyncers map[domain.ResourceType]provisioning.InventorySyncer) {
	(*s).inventorySyncers = inventorySyncers
}

// Create forms a new Incus cluster from servers which previously registered themselves
// in Operations Center. The process has the following phases:
//
// 1st DB transaction:
//   - Ensure name of the cluster is not taken.
//   - Create a pending cluster entry to reserve the name.
//   - Fetch server IDs to configure the LVM cluster.
//
// Perform pre-clustering and clustering API calls.
//
// 2nd DB transaction:
//   - Update cluster entry with certificate and mark the cluster as ready.
//   - Update server entries by linking them with the cluster.
//
// Perform post-clustering initialization using provisioner (Terraform):
//   - Create internal project
//   - Initialize default storage:
//     Create local storage pool on each server and finalize it for the cluster.
//     Create two volumes on that pool on each server named images and backups.
//     Set storage.images_volume, storage.backups_volume and storage.logs_volume on each server to point to the volumes.
//     Update the default profile in the default project to use the local storage pool.
//     Update the default profile in the internal project to use the local storage pool.
//   - Initialize default networking:
//     Create local network bridge "incusbr0" on each server.
//     Create an "internal" network bridge on each server.
//     Update the default profile in the default project to use incusbr0 for networking.
//     Update the default profile in the internal project to use internal-mesh for networking.
func (s *clusterService) Create(ctx context.Context, newCluster provisioning.Cluster) (_ provisioning.Cluster, err error) {
	if newCluster.Channel == "" {
		newCluster.Channel = config.GetUpdates().ServerDefaultChannel
	}

	err = newCluster.ValidateCreate()
	if err != nil {
		return provisioning.Cluster{}, err
	}

	var bootstrapServer provisioning.Server
	var servers []provisioning.Server

	// 1st DB transaction.
	err = transaction.Do(ctx, func(ctx context.Context) error {
		// Ensure there is no name conflict for the new cluster.
		exists, err := s.repo.ExistsByName(ctx, newCluster.Name)
		if err != nil {
			return fmt.Errorf("Error while verifying cluster name: %w", err)
		}

		if exists {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster with name %q already exists", newCluster.Name)
		}

		// Do retries this function. Start each attempt with no servers.
		servers = make([]provisioning.Server, 0, len(newCluster.ServerNames))

		// Validate all listed servers are already known and do have configuration
		// valid for clustering.
		incusVersions := make([]string, 0, len(newCluster.ServerNames))
		incusApplicationNames := make([]string, 0, len(newCluster.ServerNames))
		for _, serverName := range newCluster.ServerNames {
			server, err := s.serverSvc.GetByName(ctx, serverName)
			if err != nil {
				return err
			}

			if server.Cluster != nil {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q is already part of cluster %q", serverName, *server.Cluster)
			}

			if server.Type != newCluster.ServerType {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q has type %q but %q was expected", server.Name, server.Type, newCluster.ServerType)
			}

			if server.Status != api.ServerStatusReady {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q is not in ready state and can therefore not be used for clustering", serverName)
			}

			if newCluster.Channel != server.Channel {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q update channel %q does not match channel requested for cluster %q", server.Name, server.Channel, newCluster.Channel)
			}

			if ptr.From(server.VersionData.NeedsUpdate) || ptr.From(server.VersionData.NeedsReboot) || ptr.From(server.VersionData.InMaintenance) != api.NotInMaintenance {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q not ready to be clustered (needs update: %t, needs reboot: %t, in maintenance: %v)", server.Name, ptr.From(server.VersionData.NeedsUpdate), ptr.From(server.VersionData.NeedsReboot), server.VersionData.InMaintenance.String())
			}

			hasIncus := false
			for _, app := range server.VersionData.Applications {
				if domain.IsApplicationNameIncusKind(app.Name) {
					incusVersions = append(incusVersions, app.Version)
					incusApplicationNames = append(incusApplicationNames, app.Name)
					hasIncus = true
					break
				}
			}

			if !hasIncus {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q does not have application Incus", server.Name)
			}

			servers = append(servers, *server)
		}

		bootstrapIncusVersion := incusVersions[0]
		for _, incusVersion := range incusVersions {
			if bootstrapIncusVersion != incusVersion {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Incus version is not the same on all servers, found %q and %q", bootstrapIncusVersion, incusVersion)
			}
		}

		bootstrapIncusApplicationName := incusApplicationNames[0]
		for _, incusApplicationName := range incusApplicationNames {
			if bootstrapIncusApplicationName != incusApplicationName {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Incus application is not the same on all servers, found %q and %q", bootstrapIncusApplicationName, incusApplicationName)
			}
		}

		// Create Cluster record in pending state in the repo.
		newCluster.Status = api.ClusterStatusPending

		newCluster.ID, err = s.repo.Create(ctx, newCluster)
		if err != nil {
			return fmt.Errorf("Failed to create cluster record in the repository: %w", err)
		}

		return nil
	})
	if err != nil {
		return newCluster, err
	}

	// Until clustering is enabled, nothing depends on the pending record.
	// Remove it on failure, so a retry with the same name is possible.
	reverter := revert.New()
	defer reverter.Fail()

	reverter.Add(func() {
		err := s.repo.DeleteByName(context.WithoutCancel(ctx), newCluster.Name)
		if err != nil {
			slog.ErrorContext(ctx, "Failed to remove pending cluster record after failed cluster creation", slog.String("cluster", newCluster.Name), logger.Err(err))
		}
	})

	// Perform pre-clustering and clustering API calls.

	// Check, that all the listed servers are online.
	for _, server := range servers {
		ctxWithTimeout, cancelFunc := context.WithTimeout(ctx, 5*time.Second)
		err = s.client.Ping(ctxWithTimeout, server)
		cancelFunc()
		if err != nil {
			return newCluster, fmt.Errorf("Connection test for server %q failed: %w", server.Name, err)
		}
	}

	// Some service addresses are member dependent. Derive them for all servers before
	// the first configuration is pushed.
	memberDependentConfigs := map[string]struct {
		key    string
		derive func(servers []provisioning.Server, address string) (map[string]string, error)
	}{
		"ovn":     {key: "tunnel_address", derive: memberDependentOVNTunnelAddresses},
		"linstor": {key: "listen_address", derive: memberDependentLinstorListenAddresses},
	}

	memberDependentAddresses := map[string]map[string]string{}

	for service, memberDependentConfig := range memberDependentConfigs {
		serviceConfig, ok := newCluster.ServicesConfig[service].(map[string]any)
		if !ok || serviceConfig[memberDependentConfig.key] == nil {
			continue
		}

		address, ok := serviceConfig[memberDependentConfig.key].(string)
		if !ok {
			return newCluster, domain.NewValidationErrf("Invalid configuration for OS service %q, %q is not a string", service, memberDependentConfig.key)
		}

		memberDependentAddresses[service], err = memberDependentConfig.derive(servers, address)
		if err != nil {
			return newCluster, err
		}
	}

	// Push pre-clustering configuration to the servers.
	for i, server := range servers {
		for service, configAny := range newCluster.ServicesConfig {
			cfg, ok := configAny.(map[string]any)
			if !ok {
				return newCluster, domain.NewValidationErrf("Invalid configuration for OS service %q of server %q, the configuration is not an object", service, server.Name)
			}

			// LVM system_id is controlled by Operations Center and not the user.
			// system_id is required to be between 1 and 2000. Just using the server.ID
			// will fail, when we hit values > 2000.
			if service == "lvm" {
				enabledAny := cfg["enabled"]
				enabled, ok := enabledAny.(bool)
				if !ok {
					return newCluster, domain.NewValidationErrf(`Invalid configuration for OS service "lvm" of server %q, "enabled" is not a bool`, server.Name)
				}

				if enabled {
					if server.ID > 2000 {
						return newCluster, domain.NewErrorf(domain.ErrOperationNotPermitted, "", `The OS service "lvm" can not be enabled on server %q, it is only supported for servers with an internal ID of up to 2000`, server.Name)
					}

					cfg["system_id"] = server.ID
				}
			}

			addresses, ok := memberDependentAddresses[service]
			if ok {
				cfg = maps.Clone(cfg)
				cfg[memberDependentConfigs[service].key] = addresses[server.Name]
			}

			err = s.client.UpdateOSService(ctx, server, service, cfg)
			if err != nil {
				return newCluster, fmt.Errorf("Failed to enable OS service %q on %q: %w", service, server.Name, err)
			}
		}

		clusterRoleAddress, err := determineClusterRoleAddress(server)
		if err != nil {
			return newCluster, err
		}

		err = s.client.SetServerConfig(ctx, server, map[string]string{
			"cluster.https_address": clusterRoleAddress,
			"core.https_address":    determineManagementRoleAddress(server),
		})
		if err != nil {
			return newCluster, fmt.Errorf("Failed to set cluster.https_address and core.https_address on %q: %w", server.Name, err)
		}

		servers[i].ConnectionURL, err = provisioning.DetermineManagementRoleURL(server.OSData)
		if err != nil {
			return newCluster, err
		}
	}

	// Select first server as the bootstrap server.
	bootstrapServer = servers[0]

	// Clustering might be enabled, even if EnableCluster returns an error.
	reverter.Success()

	// Bootstrap cluster on bootstrap server (first server of the provided server list).
	clusterCertificate, err := s.client.EnableCluster(ctx, bootstrapServer)
	if err != nil {
		return newCluster, fmt.Errorf("Failed to enable clustering on bootstrap server %q: %w", bootstrapServer.Name, err)
	}

	// From now on, use the cluster certificate to connect to the cluster instead
	// of the certificate of the bootstrap server.
	clusterEndpoint := provisioning.ClusterEndpoint{
		provisioning.Server{
			ConnectionURL:        bootstrapServer.ConnectionURL,
			Cluster:              &newCluster.Name,
			ClusterCertificate:   &clusterCertificate,
			ClusterConnectionURL: &newCluster.ConnectionURL,
		},
	}

	err = s.waitBootstrapServerJoined(ctx, clusterEndpoint)
	if err != nil {
		return newCluster, err
	}

	// Get join tokens on from the cluster, skip the bootstrap server.
	joinTokens := make([]string, 0, len(servers[1:]))
	for _, server := range servers[1:] {
		joinToken, err := s.client.GetClusterJoinToken(ctx, clusterEndpoint, server.Name)
		if err != nil {
			return newCluster, fmt.Errorf("Failed to get cluster join token from cluster %q (bootstrap server: %s) for server %q: %w", newCluster.Name, bootstrapServer.ConnectionURL, server.Name, err)
		}

		joinTokens = append(joinTokens, joinToken)
	}

	// Make sure, the cluster certificate is already valid ("not before date" has passed).
	select {
	case <-ctx.Done():
		return newCluster, fmt.Errorf("Wait for cluster certificate to become valid: %w", ctx.Err())

	case <-time.After(s.createClusterCertificateNotBeforeDelay):
	}

	// Send the join tokens to the remaining servers to join the cluster.
	for i, server := range servers[1:] {
		// Ignore the error, the cluster role address has already been successfully determined for `core.https_address`.
		clusterRoleAddress, _ := determineClusterRoleAddress(server)

		err = s.client.JoinCluster(ctx, server, joinTokens[i], clusterRoleAddress, clusterEndpoint, nil)
		if err != nil {
			return newCluster, fmt.Errorf("Failed to join cluster on %q: %w", server.Name, err)
		}
	}

	// Update server records for further use.
	for i := range servers {
		servers[i].Cluster = &newCluster.Name
		servers[i].ClusterCertificate = &clusterCertificate
		servers[i].ClusterConnectionURL = &newCluster.ConnectionURL
		servers[i].Channel = newCluster.Channel
	}

	// 2nd DB transaction.
	err = transaction.Do(ctx, func(ctx context.Context) error {
		// Validate again all listed servers are not yet part of cluster.
		for _, server := range servers {
			server, err := s.serverSvc.GetByName(ctx, server.Name)
			if err != nil {
				return err
			}

			if server.Cluster != nil {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q was not part of a cluster, but is now part of %q", server.Name, *server.Cluster)
			}
		}

		// Update cluster entry in the repo, set state to ready and certificate.
		newCluster.Status = api.ClusterStatusReady
		newCluster.Certificate = &clusterCertificate

		err = s.repo.Update(ctx, newCluster)
		if err != nil {
			return fmt.Errorf("Failed to update cluster record in the repository: %w", err)
		}

		return nil
	})
	if err != nil {
		return newCluster, err
	}

	for _, server := range servers {
		err = s.serverSvc.Update(ctx, server, true, true, false)
		if err != nil {
			return newCluster, err
		}
	}

	// Refresh OS Data, required for the detection of the network interface for
	// the internal mesh.
	err = s.refreshOSDataForMeshTunnelInterface(ctx, servers)
	if err != nil {
		return newCluster, err
	}

	// The Terraform configuration requires all cluster members to be online.
	err = s.waitClusterMembersOnline(ctx, newCluster.Name, clusterEndpoint, len(servers))
	if err != nil {
		return newCluster, err
	}

	nodeSpecificConfigKeys, err := s.client.GetNodeSpecificConfigKeys(ctx, clusterEndpoint)
	if err != nil {
		return newCluster, err
	}

	trustedClientCertificates, knownTrustedClientCertificates, err := s.splitKnownClientCertificates(ctx, clusterEndpoint, config.GetSecurity().TrustedTLSClientCertificates)
	if err != nil {
		return newCluster, err
	}

	// Perform post-clustering initialization using provisioner (Terraform).
	temporaryPath, cleanup, err := s.provisioner.Init(ctx, newCluster.Name, provisioning.ClusterProvisioningConfig{
		ClusterEndpoint: clusterEndpoint,
		Servers:         servers,
		Cluster:         newCluster,

		NodeSpecificConfigKeys:         nodeSpecificConfigKeys,
		TrustedClientCertificates:      trustedClientCertificates,
		KnownTrustedClientCertificates: knownTrustedClientCertificates,
	})
	if err != nil {
		return newCluster, err
	}

	defer func() {
		err = errors.Join(err, cleanup())
	}()

	var retryCount int
	for {
		err = s.provisioner.Apply(ctx, newCluster)
		if err != nil {
			var retryableErr domain.ErrRetryable
			if errors.As(err, &retryableErr) {
				retryCount++
				if retryCount > 2 {
					return newCluster, fmt.Errorf("Failed to apply Terraform configuration, retried for %d times: %w", retryCount, err)
				}

				slog.WarnContext(ctx, "Terraform apply failed with a retryable error, will retry", logger.Err(err))

				// Terraform apply fails, when terraform configuration does update the certificate
				// e.g. due to ACME configuration. In this case, the cluster certificate is updated
				// half way through the terraform apply, which causes the client connection in the
				// provider to fail.
				// Therefore we poll the first server, which will cause the cluster certificate to get
				// updated in DB in the case it is now a publicly valid certificate (e.g. ACME).
				// The updated cluster certificate is then fetched from the DB and passed to the
				// terraform provider and terraform apply is retried.
				err := s.serverSvc.PollServer(ctx, servers[0], false)
				if err != nil {
					return newCluster, fmt.Errorf("Failed to poll server %q: %w", servers[0].Name, err)
				}

				updatedServers, err := s.serverSvc.GetAllWithFilter(ctx, provisioning.ServerFilter{
					Cluster: &newCluster.Name,
					Name:    &bootstrapServer.Name,
				})
				if err != nil || len(updatedServers) != 1 {
					return newCluster, fmt.Errorf("Failed to get servers for cluster %q: %w", newCluster.Name, err)
				}

				// After polling the server, we expect the cluster certificate to be empty.
				// If this is not the case, we hit an other issue and we fail.
				if ptr.From(updatedServers[0].ClusterCertificate) != "" {
					//domain-errors:internal Violated invariant, nothing the user can do about it.
					return newCluster, fmt.Errorf("Cluster certificate is not nil after polling the server, but we expected a publicly valid certificate")
				}

				newCluster.Certificate = updatedServers[0].ClusterCertificate

				clusterEndpoint = provisioning.ClusterEndpoint{
					provisioning.Server{
						ConnectionURL:        updatedServers[0].ConnectionURL,
						Cluster:              &newCluster.Name,
						ClusterCertificate:   updatedServers[0].ClusterCertificate,
						ClusterConnectionURL: &updatedServers[0].ConnectionURL,
					},
				}

				cert, err := s.client.GetRemoteCertificate(ctx, clusterEndpoint)
				if err != nil {
					return newCluster, fmt.Errorf("Failed to get remote certificate for %q: %w", clusterEndpoint.GetConnectionURL(), err)
				}

				certificatePEM := certificate.EncodeToPEM(cert.Raw)

				err = s.provisioner.SeedCertificate(ctx, newCluster.Name, certificatePEM)
				if err != nil {
					return newCluster, fmt.Errorf("Failed to update cluster certificate: %w", err)
				}

				continue
			}

			return newCluster, fmt.Errorf("Failed to apply Terraform configuration: %w", err)
		}

		break
	}

	_, err = s.localartifact.CreateClusterArtifactFromPath(ctx, provisioning.ClusterArtifact{
		Cluster:     newCluster.Name,
		Name:        "terraform-configuration",
		Description: "Initial terraform configuration used for post-clustering.",
	}, temporaryPath, []string{".terraform.lock.hcl"})
	if err != nil {
		return newCluster, err
	}

	err = s.ResyncInventoryByName(ctx, newCluster.Name)
	if err != nil {
		slog.WarnContext(ctx, "Post cluster creation inventory sync failed", logger.Err(err))
	}

	lifecycle.ClusterUpdateSignal.Emit(ctx, lifecycle.ClusterUpdateMessage{
		Operation: lifecycle.ClusterUpdateOperationCreate,
		Name:      newCluster.Name,
	})

	return newCluster, nil
}

// splitKnownClientCertificates splits the given X509 PEM encoded client
// certificates into the ones, which are not yet part of the trust store of the
// cluster, and the ones, which the cluster does already trust.
func (s *clusterService) splitKnownClientCertificates(ctx context.Context, endpoint provisioning.Endpoint, certificatesPEM []string) (unknown []string, known []string, _ error) {
	if len(certificatesPEM) == 0 {
		return nil, nil, nil
	}

	incusClient, err := s.client.IncusClient(ctx, endpoint)
	if err != nil {
		return nil, nil, fmt.Errorf("Failed to get incus client instance for cluster %q: %w", endpoint.GetName(), err)
	}

	trustedFingerprints, err := incusClient.GetCertificateFingerprints()
	if err != nil {
		return nil, nil, fmt.Errorf("Failed to get the certificates trusted by cluster %q: %w", endpoint.GetName(), err)
	}

	unknown, err = securitytls.FilterCertificatesByFingerprints(certificatesPEM, trustedFingerprints, false)
	if err != nil {
		return nil, nil, fmt.Errorf("Failed to process the trusted client certificates for cluster %q: %w", endpoint.GetName(), err)
	}

	known, err = securitytls.FilterCertificatesByFingerprints(certificatesPEM, trustedFingerprints, true)
	if err != nil {
		return nil, nil, fmt.Errorf("Failed to process the trusted client certificates for cluster %q: %w", endpoint.GetName(), err)
	}

	return unknown, known, nil
}

func determineManagementRoleAddress(server provisioning.Server) string {
	ip := server.OSData.Network.State.GetInterfaceAddressByRole(incusosapi.SystemNetworkInterfaceRoleManagement)
	if ip == nil {
		return ":8443"
	}

	return net.JoinHostPort(ip.String(), "8443")
}

func determineClusterRoleAddress(server provisioning.Server) (string, error) {
	ip := server.OSData.Network.State.GetInterfaceAddressByRole(incusosapi.SystemNetworkInterfaceRoleCluster)
	if ip == nil {
		ip = server.OSData.Network.State.GetInterfaceAddressByRole(incusosapi.SystemNetworkInterfaceRoleManagement)
		if ip == nil {
			return "", domain.NewErrorf(domain.ErrOperationNotPermitted, "", `Server %q does not have an IP address on a network interface with the role "cluster" or "management"`, server.Name)
		}
	}

	return net.JoinHostPort(ip.String(), "8443"), nil
}

// hasApplication reports, whether the given application is installed on the server.
// Some OS services are only available, if the corresponding application is installed.
func hasApplication(server provisioning.Server, application images.UpdateFileComponent) bool {
	return slices.ContainsFunc(server.VersionData.Applications, func(app api.ApplicationVersionData) bool {
		return app.Name == string(application)
	})
}

// memberDependentAddress returns the address of targetServer, which corresponds to
// referenceAddress of referenceServer.
//
// An empty address, a hostname and a wildcard address are not member dependent and are
// therefore returned unmodified. For a concrete IP address, the network interface of
// referenceServer, which has this address assigned, is looked up and the equivalent
// address of targetServer is taken from the network interface with the same role and of
// the same IP family.
func memberDependentAddress(referenceServer provisioning.Server, referenceAddress string, targetServer provisioning.Server) (string, error) {
	referenceIP := net.ParseIP(referenceAddress)
	if referenceIP == nil || referenceIP.IsUnspecified() {
		return referenceAddress, nil
	}

	roles := interfaceRolesForAddress(referenceServer, referenceIP)
	if len(roles) == 0 {
		return "", domain.NewValidationErrf("Failed to determine the role of the network interface of server %q (%s) with the address %q assigned", referenceServer.Name, referenceServer.GetConnectionURL(), referenceAddress)
	}

	isIPv4 := referenceIP.To4() != nil

	for _, role := range roles {
		ip := interfaceAddressByRoleAndFamily(targetServer, role, isIPv4)
		if ip != nil {
			return ip.String(), nil
		}
	}

	return "", domain.NewValidationErrf("Server %q (%s) does not have an address of the same IP family as %q on a network interface with any of the roles %v", targetServer.Name, targetServer.GetConnectionURL(), referenceAddress, roles)
}

// memberDependentOVNTunnelAddresses returns the OVN tunnel address for each of the servers,
// keyed by the server name.
func memberDependentOVNTunnelAddresses(servers []provisioning.Server, tunnelAddress string) (map[string]string, error) {
	referenceServer, ok := referenceServerForAddress(servers, tunnelAddress)
	if !ok {
		return nil, domain.NewValidationErrf(`Invalid configuration for OS service "ovn", the "tunnel_address" %q is not assigned to a network interface with a role on any of the servers`, tunnelAddress)
	}

	tunnelAddresses := make(map[string]string, len(servers))
	for _, server := range servers {
		serverTunnelAddress, err := memberDependentAddress(referenceServer, tunnelAddress, server)
		if err != nil {
			return nil, fmt.Errorf("Failed to derive the ovn tunnel address for server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		tunnelAddresses[server.Name] = serverTunnelAddress
	}

	return tunnelAddresses, nil
}

// memberDependentLinstorListenAddresses returns the "host:port" linstor listen address for
// each of the servers, keyed by the server name.
func memberDependentLinstorListenAddresses(servers []provisioning.Server, listenAddress string) (map[string]string, error) {
	var referenceServer provisioning.Server

	if listenAddress != "" {
		host, _, err := net.SplitHostPort(listenAddress)
		if err != nil {
			return nil, domain.NewValidationErrf(`Invalid configuration for OS service "linstor", invalid "listen_address" %q: %v`, listenAddress, err)
		}

		var ok bool

		referenceServer, ok = referenceServerForAddress(servers, host)
		if !ok {
			return nil, domain.NewValidationErrf(`Invalid configuration for OS service "linstor", the host of the "listen_address" %q is not assigned to a network interface with a role on any of the servers`, listenAddress)
		}
	}

	listenAddresses := make(map[string]string, len(servers))
	for _, server := range servers {
		serverListenAddress, err := memberDependentListenAddress(referenceServer, listenAddress, server)
		if err != nil {
			return nil, fmt.Errorf("Failed to derive the linstor listen address for server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		listenAddresses[server.Name] = serverListenAddress
	}

	return listenAddresses, nil
}

// referenceServerForAddress returns the first of the servers, which has the given address
// assigned to a network interface with a role. It reports false, if there is none.
//
// An empty address, a hostname and a wildcard address are not member dependent. For those,
// no reference server is needed and the zero value is returned.
func referenceServerForAddress(servers []provisioning.Server, address string) (provisioning.Server, bool) {
	ip := net.ParseIP(address)
	if ip == nil || ip.IsUnspecified() {
		return provisioning.Server{}, true
	}

	idx := slices.IndexFunc(servers, func(server provisioning.Server) bool {
		return len(interfaceRolesForAddress(server, ip)) > 0
	})
	if idx == -1 {
		return provisioning.Server{}, false
	}

	return servers[idx], true
}

// memberDependentListenAddress returns the "host:port" listen address of targetServer,
// which corresponds to referenceListenAddress of referenceServer. Only the host part is
// member dependent, see memberDependentAddress, the port is kept as is.
func memberDependentListenAddress(referenceServer provisioning.Server, referenceListenAddress string, targetServer provisioning.Server) (string, error) {
	if referenceListenAddress == "" {
		return "", nil
	}

	host, port, err := net.SplitHostPort(referenceListenAddress)
	if err != nil {
		return "", domain.NewValidationErrf("Invalid listen address %q of server %q (%s): %v", referenceListenAddress, referenceServer.Name, referenceServer.GetConnectionURL(), err)
	}

	memberHost, err := memberDependentAddress(referenceServer, host, targetServer)
	if err != nil {
		return "", err
	}

	return net.JoinHostPort(memberHost, port), nil
}

// interfaceRolesForAddress returns the roles of the network interface of server, which has
// the given IP address assigned.
func interfaceRolesForAddress(server provisioning.Server, ip net.IP) []string {
	for _, name := range slices.Sorted(maps.Keys(server.OSData.Network.State.Interfaces)) {
		iface := server.OSData.Network.State.Interfaces[name]
		for _, address := range iface.Addresses {
			if ip.Equal(net.ParseIP(address)) {
				return iface.Roles
			}
		}
	}

	return nil
}

// interfaceAddressByRoleAndFamily returns the address of the given IP family from a network
// interface of server with the given role. In contrast to
// incusosapi.SystemNetworkState.GetInterfaceAddressByRole, the IP family is not negotiable,
// since it is defined by the address of the respective reference server.
func interfaceAddressByRoleAndFamily(server provisioning.Server, role string, isIPv4 bool) net.IP {
	interfaceNames := server.OSData.Network.State.GetInterfaceNamesByRole(role)
	slices.Sort(interfaceNames)

	for _, name := range interfaceNames {
		for _, address := range server.OSData.Network.State.Interfaces[name].Addresses {
			ip := net.ParseIP(address)
			if ip == nil {
				continue
			}

			if (ip.To4() != nil) == isIPv4 {
				return ip
			}
		}
	}

	return nil
}

func (s *clusterService) AddServers(ctx context.Context, name string, serverNames []string, skipPostJoinOperations bool, copyServicesConfig bool) error {
	// Pre checks
	cluster, err := s.repo.GetByName(ctx, name)
	if err != nil {
		return fmt.Errorf("Failed to get cluster %q: %w", name, err)
	}

	if len(serverNames) == 0 {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Empty list of servers provided to join the cluster")
	}

	// Make sure, the "to be added" servers are known and do have a configuration
	// valid for clustering.
	additionalServers := make([]provisioning.Server, 0, len(serverNames))
	for _, serverName := range serverNames {
		server, err := s.serverSvc.GetByName(ctx, serverName)
		if err != nil {
			return fmt.Errorf("Failed to get server %q: %w", serverName, err)
		}

		if server.Cluster != nil {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q is already part of cluster %q", serverName, *server.Cluster)
		}

		if server.Status != api.ServerStatusReady {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q is not in ready state and can therefore not be used for clustering", serverName)
		}

		if cluster.Channel != server.Channel {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q update channel %q does not match channel requested for cluster %q", server.Name, server.Channel, cluster.Channel)
		}

		if ptr.From(server.VersionData.NeedsUpdate) || ptr.From(server.VersionData.NeedsReboot) || ptr.From(server.VersionData.InMaintenance) != api.NotInMaintenance {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q not ready to be clustered (needs update: %t, needs reboot: %t, in maintenance: %v)", server.Name, ptr.From(server.VersionData.NeedsUpdate), ptr.From(server.VersionData.NeedsReboot), server.VersionData.InMaintenance.String())
		}

		hasIncus := false
		for _, app := range server.VersionData.Applications {
			if domain.IsApplicationNameIncusKind(app.Name) {
				hasIncus = true
				break
			}
		}

		if !hasIncus {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q does not have application Incus", server.Name)
		}

		additionalServers = append(additionalServers, *server)
	}

	currentClusterServers, err := s.serverSvc.GetAllWithFilter(ctx, provisioning.ServerFilter{
		Cluster: new(name),
	})
	if err != nil {
		return fmt.Errorf("Failed to get current servers of cluster %q: %w", name, err)
	}

	if len(currentClusterServers) == 0 {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster %q does not have any servers, which could be used as source for the join", name)
	}

	servicesConfigReverter := revert.New()
	defer servicesConfigReverter.Fail()

	if copyServicesConfig {
		err = s.copyServicesConfigFromClusterMember(ctx, currentClusterServers[0], additionalServers, servicesConfigReverter)
		if err != nil {
			return err
		}
	}

	// Check configuration consistency.
	err = s.checkClusteringServerConsistency(ctx, append(currentClusterServers, additionalServers...), servicesConfigReverter)
	if err != nil {
		return fmt.Errorf("Failed to check cluster consistency for %q including the additional servers (%s): %w", name, strings.Join(serverNames, ","), err)
	}

	clusterEndpoint := currentClusterServers[0]
	incusClient, err := s.client.IncusClient(ctx, clusterEndpoint)
	if err != nil {
		return fmt.Errorf("Failed to get incus client instance for cluster %q: %w", name, err)
	}

	// Query the existing server for the cluster config.
	clusterConfig, _, err := incusClient.GetCluster()
	if err != nil {
		return fmt.Errorf("Failed to get cluster %q: %w", name, err)
	}

	// Get the missing values for the cluster config from one of the already clustered servers.
	for i, memberConfig := range clusterConfig.MemberConfig {
		switch memberConfig.Entity {
		case "storage-pool":
			storagePool, _, err := incusClient.UseTarget(clusterEndpoint.GetName()).GetStoragePool(memberConfig.Name)
			if err != nil {
				return fmt.Errorf("Failed to get storage pool details for %q on server %q: %w", memberConfig.Name, clusterEndpoint.GetName(), err)
			}

			clusterConfig.MemberConfig[i].Value = storagePool.Config[memberConfig.Key]

		case "network":
			network, _, err := incusClient.UseTarget(clusterEndpoint.GetName()).GetNetwork(memberConfig.Name)
			if err != nil {
				return fmt.Errorf("Failed to get network details for %q on server %q: %w", memberConfig.Name, clusterEndpoint.GetName(), err)
			}

			clusterConfig.MemberConfig[i].Value = network.Config[memberConfig.Key]
		}
	}

	// Get join tokens on from the cluster, skip the bootstrap server.
	joinTokens := make([]string, 0, len(additionalServers))
	for _, server := range additionalServers {
		joinToken, err := s.client.GetClusterJoinToken(ctx, clusterEndpoint, server.Name)
		if err != nil {
			return fmt.Errorf("Failed to get cluster join token from cluster %q for server %q: %w", name, server.Name, err)
		}

		joinTokens = append(joinTokens, joinToken)
	}

	// From here on the servers start to join the cluster. Undoing the copied
	// services config would break the servers, which already joined, so it is kept
	// in place, even if one of the following steps fails.
	servicesConfigReverter.Success()

	// Send the join tokens to the remaining servers to join the cluster.
	for i, server := range additionalServers {
		// Ignore the error, the cluster role address has already been successfully determined for `core.https_address`.
		clusterRoleAddress, _ := determineClusterRoleAddress(server)

		err = s.client.JoinCluster(ctx, server, joinTokens[i], clusterRoleAddress, clusterEndpoint, memberConfigForServer(clusterConfig.MemberConfig, server))
		if err != nil {
			return fmt.Errorf("Failed to join cluster %q for server %q: %w", cluster.Name, server.Name, err)
		}
	}

	// Update server records.
	for i := range additionalServers {
		additionalServers[i].Cluster = &cluster.Name
		additionalServers[i].ClusterCertificate = cluster.Certificate
		additionalServers[i].ClusterConnectionURL = &cluster.ConnectionURL
		additionalServers[i].Channel = cluster.Channel
	}

	err = transaction.Do(ctx, func(ctx context.Context) error {
		// Validate again all listed servers are not yet part of cluster.
		for _, server := range additionalServers {
			currentServer, err := s.serverSvc.GetByName(ctx, server.Name)
			if err != nil {
				return fmt.Errorf("Failed to get server %q: %w", server.Name, err)
			}

			if currentServer.Cluster != nil {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q was not part of a cluster, but is now part of %q", server.Name, *currentServer.Cluster)
			}
		}

		// Update Server records in the repo.
		for _, server := range additionalServers {
			err = s.serverSvc.Update(ctx, server, true, false, false)
			if err != nil {
				return fmt.Errorf("Failed to update server record for %q: %w", server.Name, err)
			}
		}

		return nil
	})
	if err != nil {
		return err
	}

	var errs []error
	for _, server := range additionalServers {
		err = s.serverSvc.UpdateSystemUpdate(ctx, server.Name, incusosapi.SystemUpdate{
			Config: incusosapi.SystemUpdateConfig{
				AutoReboot:     false,
				Channel:        server.Channel,
				CheckFrequency: "never",
			},
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("Failed to update system update configuration for server %q: %w", server.Name, err))
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("Servers joined cluster %q, but setting the update channel failed: %w", name, errors.Join(errs...))
	}

	if skipPostJoinOperations {
		return nil
	}

	// Refresh OS Data, required for the detection of the network interface for
	// the internal mesh.
	err = s.refreshOSDataForMeshTunnelInterface(ctx, additionalServers)
	if err != nil {
		return err
	}

	// Pin the source address of the internal mesh, if not done while joining.
	for _, server := range additionalServers {
		// A failed reconciliation is retried with the next poll of the server.
		err = s.serverSvc.ReconcileMeshTunnelLocalAddress(ctx, server)
		if err != nil {
			slog.WarnContext(ctx, "Failed to reconcile the source address of the internal mesh network", slog.String("cluster", cluster.Name), slog.String("server", server.Name), logger.Err(err))
		}
	}

	// Create local storage pool and the internal storage volumes for backup,
	// images and logs and set the necessary server configuration.
	for _, server := range additionalServers {
		incusClient, err := s.client.IncusClient(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get incus client instance for server %q: %w", server.Name, err)
		}

		storageVolumes := []string{
			"backups",
			"images",
			"logs",
		}
		for _, storageVolume := range storageVolumes {
			err = incusClient.UseTarget(server.Name).CreateStoragePoolVolume("local", incusapi.StorageVolumesPost{
				Name:        storageVolume,
				Type:        "custom",
				ContentType: "filesystem",
				StorageVolumePut: incusapi.StorageVolumePut{
					Description: fmt.Sprintf("Volume holding system %s", storageVolume),
				},
			})
			if err != nil {
				return fmt.Errorf("Failed to create storage volume %q on %q: %w", storageVolume, server.Name, err)
			}
		}

		err = s.client.SetServerConfig(ctx, server, map[string]string{
			"storage.backups_volume": "local/backups",
			"storage.images_volume":  "local/images",
			"storage.logs_volume":    "local/logs",
		})
		if err != nil {
			return fmt.Errorf("Failed to set config on server %q: %w", server.Name, err)
		}
	}

	return nil
}

func (s *clusterService) copyServicesConfigFromClusterMember(ctx context.Context, sourceServer provisioning.Server, targetServers []provisioning.Server, reverter *revert.Reverter) error {
	lvmConfig, err := s.client.GetOSServiceLVM(ctx, sourceServer)
	if err != nil {
		return fmt.Errorf("Failed to get lvm service config from cluster member %q (%s): %w", sourceServer.Name, sourceServer.GetConnectionURL(), err)
	}

	iscsiConfig, err := s.client.GetOSServiceISCSI(ctx, sourceServer)
	if err != nil {
		return fmt.Errorf("Failed to get iscsi service config from cluster member %q (%s): %w", sourceServer.Name, sourceServer.GetConnectionURL(), err)
	}

	multipathConfig, err := s.client.GetOSServiceMultipath(ctx, sourceServer)
	if err != nil {
		return fmt.Errorf("Failed to get multipath service config from cluster member %q (%s): %w", sourceServer.Name, sourceServer.GetConnectionURL(), err)
	}

	nvmeConfig, err := s.client.GetOSServiceNVME(ctx, sourceServer)
	if err != nil {
		return fmt.Errorf("Failed to get nvme service config from cluster member %q (%s): %w", sourceServer.Name, sourceServer.GetConnectionURL(), err)
	}

	copyCeph := hasApplication(sourceServer, images.UpdateFileComponentIncusCeph)
	copyLinstor := hasApplication(sourceServer, images.UpdateFileComponentIncusLinstor)

	var cephConfig incusosapi.ServiceCeph
	if copyCeph {
		cephConfig, err = s.client.GetOSServiceCeph(ctx, sourceServer)
		if err != nil {
			return fmt.Errorf("Failed to get ceph service config from cluster member %q (%s): %w", sourceServer.Name, sourceServer.GetConnectionURL(), err)
		}
	}

	var linstorConfig incusosapi.ServiceLinstor
	if copyLinstor {
		linstorConfig, err = s.client.GetOSServiceLinstor(ctx, sourceServer)
		if err != nil {
			return fmt.Errorf("Failed to get linstor service config from cluster member %q (%s): %w", sourceServer.Name, sourceServer.GetConnectionURL(), err)
		}
	}

	ovnConfig, err := s.client.GetOSServiceOVN(ctx, sourceServer)
	if err != nil {
		return fmt.Errorf("Failed to get ovn service config from cluster member %q (%s): %w", sourceServer.Name, sourceServer.GetConnectionURL(), err)
	}

	// The LVM system_id is controlled by Operations Center and not the user.
	// system_id is required to be between 1 and 2000. Just using the server.ID
	// will fail, when we hit values > 2000.
	if lvmConfig.Config.Enabled {
		for _, server := range targetServers {
			if server.ID > 2000 {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", `Failed to enable OS service "lvm" on %q: can not enable LVM on servers with internal ID > 2000`, server.Name)
			}
		}
	}

	type servicesConfig struct {
		lvm       incusosapi.ServiceLVMConfig
		iscsi     incusosapi.ServiceISCSIConfig
		multipath incusosapi.ServiceMultipathConfig
		nvme      incusosapi.ServiceNVMEConfig
		ceph      incusosapi.ServiceCephConfig
		linstor   incusosapi.ServiceLinstorConfig
		ovn       incusosapi.ServiceOVNConfig
	}

	type copiedServiceConfig struct {
		name          string
		config        any
		currentConfig any
	}

	currentServicesConfigs := make(map[string]servicesConfig, len(targetServers))
	for _, server := range targetServers {
		currentLVMConfig, err := s.client.GetOSServiceLVM(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get lvm service config from server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		currentISCSIConfig, err := s.client.GetOSServiceISCSI(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get iscsi service config from server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		currentMultipathConfig, err := s.client.GetOSServiceMultipath(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get multipath service config from server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		currentNVMEConfig, err := s.client.GetOSServiceNVME(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get nvme service config from server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		var currentCephConfig incusosapi.ServiceCeph
		if copyCeph && hasApplication(server, images.UpdateFileComponentIncusCeph) {
			currentCephConfig, err = s.client.GetOSServiceCeph(ctx, server)
			if err != nil {
				return fmt.Errorf("Failed to get ceph service config from server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
			}
		}

		var currentLinstorConfig incusosapi.ServiceLinstor
		if copyLinstor && hasApplication(server, images.UpdateFileComponentIncusLinstor) {
			currentLinstorConfig, err = s.client.GetOSServiceLinstor(ctx, server)
			if err != nil {
				return fmt.Errorf("Failed to get linstor service config from server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
			}
		}

		currentOVNConfig, err := s.client.GetOSServiceOVN(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get ovn service config from server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		currentServicesConfigs[server.Name] = servicesConfig{
			lvm:       currentLVMConfig.Config,
			iscsi:     currentISCSIConfig.Config,
			multipath: currentMultipathConfig.Config,
			nvme:      currentNVMEConfig.Config,
			ceph:      currentCephConfig.Config,
			linstor:   currentLinstorConfig.Config,
			ovn:       currentOVNConfig.Config,
		}
	}

	revertCtx := context.WithoutCancel(ctx)

	for _, server := range targetServers {
		currentServicesConfig := currentServicesConfigs[server.Name]

		serverLVMConfig := lvmConfig.Config
		if serverLVMConfig.Enabled && !currentServicesConfig.lvm.Enabled {
			serverLVMConfig.SystemID = int(server.ID)
		} else {
			// The system_id is either already assigned to the target server or not
			// needed, since LVM stays disabled. Keep the one of the target server.
			serverLVMConfig.SystemID = currentServicesConfig.lvm.SystemID
		}

		// The linstor listen address and the ovn tunnel address are member dependent,
		// unless they are empty or a wildcard address.
		serverLinstorConfig := linstorConfig.Config

		serverLinstorConfig.ListenAddress, err = memberDependentListenAddress(sourceServer, linstorConfig.Config.ListenAddress, server)
		if err != nil {
			return fmt.Errorf("Failed to derive the linstor listen address for server %q (%s) from cluster member %q: %w", server.Name, server.GetConnectionURL(), sourceServer.Name, err)
		}

		serverOVNConfig := ovnConfig.Config

		serverOVNConfig.TunnelAddress, err = memberDependentAddress(sourceServer, ovnConfig.Config.TunnelAddress, server)
		if err != nil {
			return fmt.Errorf("Failed to derive the ovn tunnel address for server %q (%s) from cluster member %q: %w", server.Name, server.GetConnectionURL(), sourceServer.Name, err)
		}

		copiedServicesConfigs := []copiedServiceConfig{
			{name: "lvm", config: incusosapi.ServiceLVM{Config: serverLVMConfig}, currentConfig: incusosapi.ServiceLVM{Config: currentServicesConfig.lvm}},
			{name: "iscsi", config: incusosapi.ServiceISCSI{Config: iscsiConfig.Config}, currentConfig: incusosapi.ServiceISCSI{Config: currentServicesConfig.iscsi}},
			{name: "multipath", config: incusosapi.ServiceMultipath{Config: multipathConfig.Config}, currentConfig: incusosapi.ServiceMultipath{Config: currentServicesConfig.multipath}},
			{name: "nvme", config: incusosapi.ServiceNVME{Config: nvmeConfig.Config}, currentConfig: incusosapi.ServiceNVME{Config: currentServicesConfig.nvme}},
		}

		if copyCeph && hasApplication(server, images.UpdateFileComponentIncusCeph) {
			copiedServicesConfigs = append(copiedServicesConfigs, copiedServiceConfig{name: "ceph", config: incusosapi.ServiceCeph{Config: cephConfig.Config}, currentConfig: incusosapi.ServiceCeph{Config: currentServicesConfig.ceph}})
		}

		if copyLinstor && hasApplication(server, images.UpdateFileComponentIncusLinstor) {
			copiedServicesConfigs = append(copiedServicesConfigs, copiedServiceConfig{name: "linstor", config: incusosapi.ServiceLinstor{Config: serverLinstorConfig}, currentConfig: incusosapi.ServiceLinstor{Config: currentServicesConfig.linstor}})
		}

		copiedServicesConfigs = append(copiedServicesConfigs, copiedServiceConfig{name: "ovn", config: incusosapi.ServiceOVN{Config: serverOVNConfig}, currentConfig: incusosapi.ServiceOVN{Config: currentServicesConfig.ovn}})

		for _, serviceConfig := range copiedServicesConfigs {
			err = s.client.UpdateOSService(ctx, server, serviceConfig.name, serviceConfig.config)
			if err != nil {
				return fmt.Errorf("Failed to copy %s service config from cluster member %q to server %q (%s): %w", serviceConfig.name, sourceServer.Name, server.Name, server.GetConnectionURL(), err)
			}

			reverter.Add(func() {
				revertErr := s.client.UpdateOSService(revertCtx, server, serviceConfig.name, serviceConfig.currentConfig)
				if revertErr != nil {
					slog.ErrorContext(revertCtx, "Failed to revert previously copied service config", logger.Err(revertErr), slog.String("service", serviceConfig.name), slog.String("server", server.Name), slog.String("connection_url", server.GetConnectionURL()), slog.Any("service_config", serviceConfig.currentConfig))
				}
			})
		}
	}

	return nil
}

const servicesConfigMismatchHint = "Configure the service on all servers or copy the services configuration from an existing cluster member."

const lvmConfigMismatchHint = servicesConfigMismatchHint + " Align skip_discards of existing cluster members with the cluster bulk action update_lvm_config. Change io_timeout and watchdog_timeout of existing cluster members directly on the servers. An older IncusOS version ignores LVM settings it does not support. If an added server does not keep the copied settings, update IncusOS on this server."

func (s *clusterService) checkClusteringServerConsistency(ctx context.Context, servers []provisioning.Server, reverter *revert.Reverter) error {
	inconsistent := func(format string, a ...any) *domain.Error {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server configuration is inconsistent: "+format, a...)
	}

	if len(servers) == 0 {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Unable to check clustering server consistency for empty servers list")
	}

	if len(servers) == 1 {
		// A single server is always consistent with it self.
		return nil
	}

	// Compare OS version, installed applications and their versions.
	applicationVersions := func(apps []api.ApplicationVersionData) map[string]string {
		appNames := make(map[string]string, len(apps))
		for _, app := range apps {
			if app.Name == string(images.UpdateFileComponentGPUSupport) || app.Name == string(images.UpdateFileComponentDebug) {
				continue
			}

			appNames[app.Name] = app.Version
		}

		return appNames
	}

	referenceOSVersion := servers[0].VersionData.OS.Version
	referenceAppVersions := applicationVersions(servers[0].VersionData.Applications)
	for _, server := range servers[1:] {
		if referenceOSVersion != server.VersionData.OS.Version {
			return inconsistent("OS version mismatch, found %q (%s) and %q (%s)", referenceOSVersion, servers[0].Name, server.VersionData.OS.Version, server.Name)
		}

		appVersions := applicationVersions(server.VersionData.Applications)
		if !maps.Equal(referenceAppVersions, appVersions) {
			return inconsistent("Application list mismatch, found %v (%s) and %v (%s)", referenceAppVersions, servers[0].Name, appVersions, server.Name)
		}
	}

	// Compare network interface and bond names and VLANs. Interfaces and bonds
	// share a single flat name space, so both are collected into one map.
	networkNamesAndVLANTags := func(netConfig *incusosapi.SystemNetworkConfig) map[string][]int {
		namesAndVLANTags := make(map[string][]int, len(netConfig.Interfaces)+len(netConfig.Bonds))
		for _, iface := range netConfig.Interfaces {
			namesAndVLANTags[iface.Name] = iface.VLANTags
		}

		for _, bond := range netConfig.Bonds {
			namesAndVLANTags[bond.Name] = bond.VLANTags
		}

		return namesAndVLANTags
	}

	referenceNetworkConfig, err := s.client.GetNetworkConfig(ctx, servers[0])
	if err != nil {
		return fmt.Errorf("Failed to get network configuration for server %q: %w", servers[0].Name, err)
	}

	if referenceNetworkConfig.Config == nil {
		return domain.NewValidationErrf("Server %q (%s) does not have any network config", servers[0].Name, servers[0].GetConnectionURL())
	}

	referenceNetworkNamesAndVLANTags := networkNamesAndVLANTags(referenceNetworkConfig.Config)

	for _, server := range servers[1:] {
		networkConfig, err := s.client.GetNetworkConfig(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get network configuration for server %q: %w", server.Name, err)
		}

		if networkConfig.Config == nil {
			return domain.NewValidationErrf("Server %q (%s) does not have any network config", server.Name, server.GetConnectionURL())
		}

		namesAndVLANTags := networkNamesAndVLANTags(networkConfig.Config)

		if !reflect.DeepEqual(referenceNetworkNamesAndVLANTags, namesAndVLANTags) {
			return inconsistent("Network interface and bond names and vlans configuration mismatch, found %v (%s) and %v (%s)", referenceNetworkNamesAndVLANTags, servers[0].Name, namesAndVLANTags, server.Name)
		}
	}

	// Compare storage pools.
	storagePoolsComparableConfig := func(storageConfig incusosapi.SystemStorageConfig) map[string]incusosapi.SystemStoragePool {
		pools := make(map[string]incusosapi.SystemStoragePool, len(storageConfig.Pools))
		for _, pool := range storageConfig.Pools {
			// Device paths contain the disk serial number. They differ for each server.
			pool.Devices = nil
			pool.Cache = nil
			pool.Log = nil
			if pool.Special != nil {
				// Copy to not modify the storage configuration of the caller.
				special := *pool.Special
				special.Devices = nil
				pool.Special = &special
			}

			// Read-only fields.
			pool.Managed = false
			pool.State = ""
			pool.LastScrub = nil
			pool.LastTrim = nil
			pool.EncryptionKeyStatus = ""
			pool.DevicesDegraded = nil
			pool.CacheDegraded = nil
			pool.LogDegraded = nil
			pool.SpecialDegraded = nil
			pool.RawPoolSizeInBytes = 0
			pool.UsablePoolSizeInBytes = 0
			pool.PoolAllocatedSpaceInBytes = 0
			pool.Volumes = nil

			pools[pool.Name] = pool
		}

		return pools
	}

	referenceStorageConfig, err := s.client.GetStorageConfig(ctx, servers[0])
	if err != nil {
		return fmt.Errorf("Failed to get storage configuration for server %q: %w", servers[0].Name, err)
	}

	referenceStoragePools := storagePoolsComparableConfig(referenceStorageConfig.Config)

	for _, server := range servers[1:] {
		storageConfig, err := s.client.GetStorageConfig(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get storage configuration for server %q: %w", server.Name, err)
		}

		if referenceStorageConfig.Config.ScrubSchedule != storageConfig.Config.ScrubSchedule {
			return inconsistent("Storage scrub schedule mismatch, found %q (%s) and %q (%s)", referenceStorageConfig.Config.ScrubSchedule, servers[0].Name, storageConfig.Config.ScrubSchedule, server.Name)
		}

		storagePools := storagePoolsComparableConfig(storageConfig.Config)

		if !reflect.DeepEqual(referenceStoragePools, storagePools) {
			return inconsistent("Storage pool configuration mismatch, found %v (%s) and %v (%s)", referenceStoragePools, servers[0].Name, storagePools, server.Name)
		}
	}

	// Compare LVM service configuration.
	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	seenSystemIDs := make([]int, 0, len(servers))
	referenceLVMConfig, err := s.client.GetOSServiceLVM(ctx, servers[0])
	if err != nil {
		return fmt.Errorf("Failed to get LVM service configuration for server %q: %w", servers[0].Name, err)
	}

	seenSystemIDs = append(seenSystemIDs, referenceLVMConfig.Config.SystemID)

	for _, server := range servers[1:] {
		lvmConfig, err := s.client.GetOSServiceLVM(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get LVM service configuration for server %q: %w", server.Name, err)
		}

		if !referenceLVMConfig.Config.Enabled {
			if referenceLVMConfig.Config.Enabled != lvmConfig.Config.Enabled {
				return inconsistent("LVM enabled mismatch, found enabled %t (%s) and %t (%s)", referenceLVMConfig.Config.Enabled, servers[0].Name, lvmConfig.Config.Enabled, server.Name).
					WithHintf("%s", servicesConfigMismatchHint)
			}

			continue
		}

		// If the existing cluster has LVM enabled, make sure this is also the case for the added servers.
		// Set the LVM system_id following the same logic as during cluster creation.
		if !lvmConfig.Config.Enabled {
			if server.ID > 2000 {
				return inconsistent(`Failed to enable OS service "lvm" on %q: can not enable LVM on servers with internal ID > 2000`, server.Name)
			}

			// Copy the LVM settings of the first member. The timeouts and
			// skip_discards must match.
			cfg := incusosapi.ServiceLVM{
				Config: referenceLVMConfig.Config,
			}

			cfg.Config.SystemID = int(server.ID)

			// Check before the change. Two hosts with the same system_id break the shared lockspaces.
			if slices.Contains(seenSystemIDs, cfg.Config.SystemID) {
				return inconsistent("LVM configuration mismatch, found multiple systems with system_id %d", cfg.Config.SystemID)
			}

			err = s.client.UpdateOSService(ctx, server, "lvm", cfg)
			if err != nil {
				return fmt.Errorf(`Failed to enable OS service "lvm" on %q: %w`, server.Name, err)
			}

			previousLVMConfig := incusosapi.ServiceLVM{Config: lvmConfig.Config}
			reverter.Add(func() {
				revertErr := s.client.UpdateOSService(revertCtx, server, "lvm", previousLVMConfig)
				if revertErr != nil {
					slog.ErrorContext(revertCtx, "Failed to revert previously enabled lvm service", logger.Err(revertErr), slog.String("server", server.Name), slog.String("connection_url", server.GetConnectionURL()), slog.Any("service_config", previousLVMConfig))
				}
			})

			// Older IncusOS versions ignore unknown settings. Read the config back,
			// so the comparison below uses the settings the server applied.
			lvmConfig, err = s.client.GetOSServiceLVM(ctx, server)
			if err != nil {
				return fmt.Errorf("Failed to get LVM service configuration for server %q: %w", server.Name, err)
			}

			wantSettings := comparableLVMSettings(cfg.Config)
			appliedSettings := comparableLVMSettings(lvmConfig.Config)
			if wantSettings != appliedSettings {
				return inconsistent("Server %q did not apply the LVM settings %s, found %s. Its IncusOS version does not support them", server.Name, wantSettings, appliedSettings)
			}
		}

		// The shared sanlock lockspaces need the same timeouts on all members.
		// Compare skip_discards too, so all members handle freed space the same way.
		referenceSettings := comparableLVMSettings(referenceLVMConfig.Config)
		settings := comparableLVMSettings(lvmConfig.Config)
		if referenceSettings != settings {
			return inconsistent("LVM configuration mismatch, found %s (%s) and %s (%s)", referenceSettings, servers[0].Name, settings, server.Name).
				WithHintf("%s", lvmConfigMismatchHint)
		}

		if slices.Contains(seenSystemIDs, lvmConfig.Config.SystemID) {
			return inconsistent("LVM configuration mismatch, found multiple systems with system_id %d", lvmConfig.Config.SystemID)
		}

		seenSystemIDs = append(seenSystemIDs, lvmConfig.Config.SystemID)
	}

	// Compare iSCSI service configuration.
	referenceISCSIConfig, err := s.client.GetOSServiceISCSI(ctx, servers[0])
	if err != nil {
		return fmt.Errorf("Failed to get iSCSI service configuration for server %q: %w", servers[0].Name, err)
	}

	for _, server := range servers[1:] {
		iscsiConfig, err := s.client.GetOSServiceISCSI(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get iSCSI service configuration for server %q: %w", server.Name, err)
		}

		if !reflect.DeepEqual(referenceISCSIConfig.Config, iscsiConfig.Config) {
			return inconsistent("iSCSI configuration mismatch, found %v (%s) and %v (%s)", referenceISCSIConfig.Config, servers[0].Name, iscsiConfig.Config, server.Name).
				WithHintf("%s", servicesConfigMismatchHint)
		}
	}

	// Compare multipath service configuration.
	referenceMultipathConfig, err := s.client.GetOSServiceMultipath(ctx, servers[0])
	if err != nil {
		return fmt.Errorf("Failed to get multipath service configuration for server %q: %w", servers[0].Name, err)
	}

	for _, server := range servers[1:] {
		multipathConfig, err := s.client.GetOSServiceMultipath(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get multipath service configuration for server %q: %w", server.Name, err)
		}

		if !reflect.DeepEqual(referenceMultipathConfig.Config, multipathConfig.Config) {
			return inconsistent("Multipath configuration mismatch, found %v (%s) and %v (%s)", referenceMultipathConfig.Config, servers[0].Name, multipathConfig.Config, server.Name).
				WithHintf("%s", servicesConfigMismatchHint)
		}
	}

	// Compare NVME service configuration.
	referenceNVMEConfig, err := s.client.GetOSServiceNVME(ctx, servers[0])
	if err != nil {
		return fmt.Errorf("Failed to get NVME service configuration for server %q: %w", servers[0].Name, err)
	}

	for _, server := range servers[1:] {
		nvmeConfig, err := s.client.GetOSServiceNVME(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get NVME service configuration for server %q: %w", server.Name, err)
		}

		if !reflect.DeepEqual(referenceNVMEConfig.Config, nvmeConfig.Config) {
			return inconsistent("NVME configuration mismatch, found %v (%s) and %v (%s)", referenceNVMEConfig.Config, servers[0].Name, nvmeConfig.Config, server.Name).
				WithHintf("%s", servicesConfigMismatchHint)
		}
	}

	// Compare Ceph service configuration.
	if hasApplication(servers[0], images.UpdateFileComponentIncusCeph) {
		referenceCephConfig, err := s.client.GetOSServiceCeph(ctx, servers[0])
		if err != nil {
			return fmt.Errorf("Failed to get Ceph service configuration for server %q: %w", servers[0].Name, err)
		}

		for _, server := range servers[1:] {
			cephConfig, err := s.client.GetOSServiceCeph(ctx, server)
			if err != nil {
				return fmt.Errorf("Failed to get Ceph service configuration for server %q: %w", server.Name, err)
			}

			if !reflect.DeepEqual(referenceCephConfig.Config, cephConfig.Config) {
				return inconsistent("Ceph configuration mismatch, found %v (%s) and %v (%s)", referenceCephConfig.Config, servers[0].Name, cephConfig.Config, server.Name).
					WithHintf("%s", servicesConfigMismatchHint)
			}
		}
	}

	// Compare Linstor service configuration. The listen address is member dependent,
	// unless it is empty or a wildcard address, so it is compared separately.
	if hasApplication(servers[0], images.UpdateFileComponentIncusLinstor) {
		referenceLinstorConfig, err := s.client.GetOSServiceLinstor(ctx, servers[0])
		if err != nil {
			return fmt.Errorf("Failed to get Linstor service configuration for server %q: %w", servers[0].Name, err)
		}

		for _, server := range servers[1:] {
			linstorConfig, err := s.client.GetOSServiceLinstor(ctx, server)
			if err != nil {
				return fmt.Errorf("Failed to get Linstor service configuration for server %q: %w", server.Name, err)
			}

			expectedListenAddress, err := memberDependentListenAddress(servers[0], referenceLinstorConfig.Config.ListenAddress, server)
			if err != nil {
				return inconsistent("Linstor listen address mismatch, failed to derive the listen address for %s: %v", server.Name, err)
			}

			if expectedListenAddress != linstorConfig.Config.ListenAddress {
				return inconsistent("Linstor listen address mismatch, found %q (%s) and %q (%s), expected %q for %s", referenceLinstorConfig.Config.ListenAddress, servers[0].Name, linstorConfig.Config.ListenAddress, server.Name, expectedListenAddress, server.Name).
					WithHintf("%s", servicesConfigMismatchHint)
			}

			referenceConfig := referenceLinstorConfig.Config
			referenceConfig.ListenAddress = ""
			serverConfig := linstorConfig.Config
			serverConfig.ListenAddress = ""

			if !reflect.DeepEqual(referenceConfig, serverConfig) {
				return inconsistent("Linstor configuration mismatch, found %v (%s) and %v (%s)", referenceLinstorConfig.Config, servers[0].Name, linstorConfig.Config, server.Name).
					WithHintf("%s", servicesConfigMismatchHint)
			}
		}
	}

	// Compare OVN service configuration. The tunnel address is member dependent, unless
	// it is empty, so it is compared separately.
	referenceOVNConfig, err := s.client.GetOSServiceOVN(ctx, servers[0])
	if err != nil {
		return fmt.Errorf("Failed to get OVN service configuration for server %q: %w", servers[0].Name, err)
	}

	for _, server := range servers[1:] {
		ovnConfig, err := s.client.GetOSServiceOVN(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get OVN service configuration for server %q: %w", server.Name, err)
		}

		expectedTunnelAddress, err := memberDependentAddress(servers[0], referenceOVNConfig.Config.TunnelAddress, server)
		if err != nil {
			return inconsistent("OVN tunnel address mismatch, failed to derive the tunnel address for %s: %v", server.Name, err)
		}

		if expectedTunnelAddress != ovnConfig.Config.TunnelAddress {
			return inconsistent("OVN tunnel address mismatch, found %q (%s) and %q (%s), expected %q for %s", referenceOVNConfig.Config.TunnelAddress, servers[0].Name, ovnConfig.Config.TunnelAddress, server.Name, expectedTunnelAddress, server.Name).
				WithHintf("%s", servicesConfigMismatchHint)
		}

		referenceConfig := referenceOVNConfig.Config
		referenceConfig.TunnelAddress = ""
		serverConfig := ovnConfig.Config
		serverConfig.TunnelAddress = ""

		if !reflect.DeepEqual(referenceConfig, serverConfig) {
			return inconsistent("OVN configuration mismatch, found %v (%s) and %v (%s)", referenceOVNConfig.Config, servers[0].Name, ovnConfig.Config, server.Name).
				WithHintf("%s", servicesConfigMismatchHint)
		}
	}

	return nil
}

// ocCreatedStorageVolumes are the local storage volumes, operations center
// creates on every member, when it joins a cluster.
var ocCreatedStorageVolumes = []string{
	"backups",
	"images",
	"logs",
}

// RemoveServer removes the given servers from the cluster.
//
// With force set, the servers are removed even if they are unreachable or not
// evacuated. The checks, which protect the local resources of the removed
// servers, are reported but do not block, the removed servers are not factory
// reset and their server records are kept in operations center, detached from
// the cluster.
func (s *clusterService) RemoveServer(ctx context.Context, name string, removedServerNames []string, force bool) error {
	servers, err := s.serverSvc.GetAllWithFilter(ctx, provisioning.ServerFilter{
		Cluster: new(name),
	})
	if err != nil {
		return fmt.Errorf("Server removal failed while getting servers of cluster %q: %w", name, err)
	}

	if len(servers) <= len(removedServerNames) {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, api.ErrorReasonClusterTooSmall, "Cluster %q has %d servers, removing %d of them would leave the cluster without any server", name, len(servers), len(removedServerNames)).
			WithHintf("Keep at least one server in the cluster or delete the cluster instead.").
			WithDetail("cluster", name)
	}

	removedServers := make([]provisioning.Server, 0, len(removedServerNames))
	for _, removedServerName := range removedServerNames {
		idx := slices.IndexFunc(servers, func(server provisioning.Server) bool {
			return server.Name == removedServerName
		})

		if idx < 0 {
			return domain.NewErrorf(domain.ErrNotFound, api.ErrorReasonServerNotClusterMember, "Server %q is not a member of cluster %q", removedServerName, name).
				WithDetail("server", removedServerName).
				WithDetail("cluster", name)
		}

		removedServers = append(removedServers, servers[idx].Clone())
	}

	// Find endpoint to talk to, must not be one of the servers, that get removed from the cluster.
	endpoint, err := s.removeServerEndpoint(ctx, name, servers, removedServerNames)
	if err != nil {
		return err
	}

	incusClient, err := s.client.IncusClient(ctx, endpoint)
	if err != nil {
		return fmt.Errorf("Failed to get incus client for server %q: %w", endpoint.GetName(), err)
	}

	err = s.removeServerPreCheck(ctx, name, removedServers, removedServerNames, incusClient, force)
	if err != nil {
		return err
	}

	var errs []error
	for _, removedServerName := range removedServerNames {
		err = s.removeSingleServer(ctx, name, removedServerName, incusClient, force)
		if err != nil {
			errs = append(errs, err)
		}
	}

	if force {
		// The inventory of the removed servers is gone with them.
		err = s.ResyncInventoryByName(ctx, name)
		if err != nil {
			slog.WarnContext(ctx, "Forceful server removal failed to resync the inventory", slog.String("cluster", name), logger.Err(err))
		}
	}

	return errors.Join(errs...)
}

// removeServerEndpoint returns a reachable member of the cluster, which is not
// one of the servers, that get removed from the cluster.
func (s *clusterService) removeServerEndpoint(ctx context.Context, clusterName string, servers provisioning.Servers, removedServerNames []string) (provisioning.Server, error) {
	// The servers, which are reported ready, are tried first.
	ready := make([]provisioning.Server, 0, len(servers))
	rest := make([]provisioning.Server, 0, len(servers))

	for _, server := range servers {
		if slices.Contains(removedServerNames, server.Name) {
			continue
		}

		if server.Status == api.ServerStatusReady && server.StatusDetail == api.ServerStatusDetailNone {
			ready = append(ready, server)
			continue
		}

		rest = append(rest, server)
	}

	candidates := slices.Concat(ready, rest)

	errs := make([]error, 0, len(candidates))
	for _, candidate := range candidates {
		err := s.client.Ping(ctx, candidate)
		if err == nil {
			return candidate, nil
		}

		errs = append(errs, fmt.Errorf("Server %q: %w", candidate.Name, err))
	}

	return provisioning.Server{}, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "None of the remaining servers of cluster %q is reachable to perform the removal", clusterName).
		WithHintf("Make sure at least one server, which stays in the cluster, is reachable.").
		WithDetail("cluster", clusterName).
		WithCause(errors.Join(errs...))
}

// removeServerPreCheck verifies, that the servers can be removed from the
// cluster without losing resources. With force set, the findings are reported
// but do not block the removal.
func (s *clusterService) removeServerPreCheck(ctx context.Context, name string, removedServers []provisioning.Server, removedServerNames []string, incusClient provisioning.InstanceServer, force bool) error {
	rejectOrWarn := func(reason api.ErrorReason, server string, hint string, format string, a ...any) error {
		if force {
			slog.WarnContext(ctx, "Forceful server removal ignores blocking condition", slog.String("cluster", name), slog.String("condition", fmt.Sprintf(format, a...)))
			return nil
		}

		err := domain.NewErrorf(domain.ErrOperationNotPermitted, reason, format, a...).
			WithHintf("%s", hint).
			WithDetail("cluster", name)
		if server != "" {
			err = err.WithDetail("server", server)
		}

		return err
	}

	// Make sure, our inventory information is up to date.
	err := s.ResyncInventoryByName(ctx, name)
	if err != nil {
		if !force {
			return fmt.Errorf("Inventory resync for cluster %q failed: %w", name, err)
		}

		slog.WarnContext(ctx, "Forceful server removal continues with potentially stale inventory", slog.String("cluster", name), logger.Err(err))
	}

	for _, removedServer := range removedServers {
		if ptr.From(removedServer.VersionData.InMaintenance) != api.InMaintenanceEvacuated {
			err = rejectOrWarn(api.ErrorReasonServerNotEvacuated, removedServer.Name,
				"Evacuate the server first or use the force option.",
				"Server %q can not be removed from cluster %q, it is not evacuated", removedServer.Name, name)
			if err != nil {
				return err
			}
		}

		localResources, err := s.inventorySvc.GetAllWithFilter(ctx, inventory.InventoryAggregateFilter{
			Clusters:           []string{name},
			Servers:            []string{removedServer.Name},
			ProjectIncludeNull: true,
			ParentIncludeNull:  true,
		})
		if err != nil {
			return fmt.Errorf("Failed to get local resources from inventory for server %q: %w", name, err)
		}

		// We found some local resources. Verify, if we can proceed with the server removal.
		// Logic based on https://github.com/lxc/incus/blob/e4c1a19d64615a2e6cb0ca0fe5a7b4cc135e69c1/internal/server/db/node.go#L963
		if len(localResources) == 1 {
			localInstances := []string{}
			for _, instance := range localResources[0].Instances {
				localInstances = append(localInstances, instance.Name)
			}

			if len(localInstances) > 0 {
				err = rejectOrWarn(api.ErrorReasonServerHasInstances, removedServer.Name,
					"Move or delete the instances first or use the force option.",
					"Server %q can not be removed from cluster %q, it still has instances (%s)", removedServer.Name, name, strings.Join(localInstances, ", "))
				if err != nil {
					return err
				}
			}

			localStorageVolumes := []string{}
			for _, storageVolume := range localResources[0].StorageVolumes {
				storageVolumeName, ok := strings.CutPrefix(storageVolume.Name, "custom/")
				if !ok {
					continue
				}

				if slices.Contains(ocCreatedStorageVolumes, storageVolumeName) {
					continue
				}

				localStorageVolumes = append(localStorageVolumes, storageVolume.Name)
			}

			if len(localStorageVolumes) > 0 {
				err = rejectOrWarn(api.ErrorReasonServerHasCustomVolumes, removedServer.Name,
					"Move or delete the custom storage volumes first or use the force option.",
					"Server %q can not be removed from cluster %q, it still has custom storage volumes (%s)", removedServer.Name, name, strings.Join(localStorageVolumes, ", "))
				if err != nil {
					return err
				}
			}
		}
	}

	// Images are tracked cluster-wide via their Locations. Removing a server that
	// holds the only copy of an image would lose that image from the cluster, so
	// reject the removal if any image is present exclusively on servers that are
	// being removed.
	if incusClient.HasExtension("image_locations") {
		clusterResources, err := s.inventorySvc.GetAllWithFilter(ctx, inventory.InventoryAggregateFilter{
			Clusters:           []string{name},
			ProjectIncludeNull: true,
			ParentIncludeNull:  true,
		})
		if err != nil {
			return fmt.Errorf("Failed to get resources from inventory for cluster %q: %w", name, err)
		}

		lostImages := []string{}
		for _, clusterResource := range clusterResources {
			for _, image := range clusterResource.Images {
				remaining := 0
				for _, location := range image.Object.Locations {
					if !slices.Contains(removedServerNames, location) {
						remaining++
					}
				}

				if remaining == 0 {
					lostImages = append(lostImages, image.ProjectName+"/"+image.Name)
				}
			}
		}

		if len(lostImages) > 0 {
			slices.Sort(lostImages)

			err = rejectOrWarn(api.ErrorReasonImagesOnlyOnRemovedServers, "",
				"Copy the images to a server, which stays in the cluster, or use the force option.",
				"The images (%s) are only present on the servers being removed from cluster %q", strings.Join(lostImages, ", "), name)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

// removeSingleServer removes one server from the cluster.
func (s *clusterService) removeSingleServer(ctx context.Context, name string, removedServerName string, incusClient provisioning.InstanceServer, force bool) error {
	// With force set, the server is expected to be unreachable, so the graceful
	// cleanup is attempted but its failure does not stop the removal.
	tolerate := func(err error) error {
		if err == nil || !force {
			return err
		}

		slog.WarnContext(ctx, "Forceful server removal skips failed cleanup step", slog.String("cluster", name), slog.String("server", removedServerName), logger.Err(err))

		return nil
	}

	err := tolerate(assignDatabaseClientRole(removedServerName, incusClient))
	if err != nil {
		return err
	}

	err = tolerate(clearOCCreatedStorageVolumes(removedServerName, incusClient))
	if err != nil {
		return err
	}

	if !force {
		// Perform factory reset on the removed server. This also removes the
		// server record from operations center.
		err = s.serverSvc.FactoryResetByName(ctx, removedServerName, nil, nil, true)
		if err != nil {
			return fmt.Errorf("Failed to trigger factory set on server %q: %w", removedServerName, err)
		}

		// The factory reset removed the server record. Finish the removal even if
		// the caller cancels. Otherwise the server stays a member of the cluster.
		ctx = context.WithoutCancel(ctx)

		// Wait for the factory reset to take place.
		<-time.After(s.removeServerFactoryResetWaitDelay)
	}

	// Forcefully remove the server from the cluster.
	err = s.deleteClusterMemberWithRetry(ctx, removedServerName, s.removeServerDeleteClusterMemberRetryTimeout, incusClient)
	if err != nil {
		return fmt.Errorf("Server removal failed after %v: %w", s.removeServerDeleteClusterMemberRetryTimeout, err)
	}

	if force {
		// The server has not been factory reset, so its record is kept, detached
		// from the cluster, to preserve the data the user has provided for it.
		err = s.serverSvc.DetachFromCluster(ctx, removedServerName)
		if err != nil {
			return fmt.Errorf("Failed to detach server %q from cluster %q: %w", removedServerName, name, err)
		}
	}

	return nil
}

// assignDatabaseClientRole assigns the "database-client" role to the server.
func assignDatabaseClientRole(removedServerName string, incusClient provisioning.InstanceServer) error {
	memberConfig, etag, err := incusClient.GetClusterMember(removedServerName)
	if err != nil {
		return fmt.Errorf("Failed to get cluster member configuration for server %q: %w", removedServerName, err)
	}

	if !slices.Contains(memberConfig.Roles, "database-client") {
		memberConfig.Roles = append(memberConfig.Roles, "database-client")
	}

	err = incusClient.UpdateClusterMember(removedServerName, memberConfig.ClusterMemberPut, etag)
	if err != nil {
		return fmt.Errorf("Failed to update cluster member configuration for server %q: %w", removedServerName, err)
	}

	return nil
}

// clearOCCreatedStorageVolumes removes the configuration keys and the local
// storage volumes for backups, images and logs.
func clearOCCreatedStorageVolumes(removedServerName string, incusClient provisioning.InstanceServer) error {
	serverConfig, etag, err := incusClient.UseTarget(removedServerName).GetServer()
	if err != nil {
		return fmt.Errorf("Failed to get server configuration for %q: %w", removedServerName, err)
	}

	if serverConfig.Config != nil {
		for _, storageVolumeName := range ocCreatedStorageVolumes {
			serverConfig.Config[fmt.Sprintf("storage.%s_volume", storageVolumeName)] = ""
		}
	}

	err = incusClient.UseTarget(removedServerName).UpdateServer(serverConfig.ServerPut, etag)
	if err != nil {
		return fmt.Errorf("Failed to update server configuration for %q: %w", removedServerName, err)
	}

	for _, storageVolumeName := range ocCreatedStorageVolumes {
		err = incusClient.UseTarget(removedServerName).DeleteStoragePoolVolume("local", "custom", storageVolumeName)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				continue
			}

			return fmt.Errorf("Failed to remove operations center managed storage volume %q from server %q: %w", storageVolumeName, removedServerName, err)
		}
	}

	return nil
}

// refreshOSDataForMeshTunnelInterface refreshes the OS data of the given servers in
// place until every server reports a network interface usable for the internal mesh
// network.
func (s *clusterService) refreshOSDataForMeshTunnelInterface(ctx context.Context, servers []provisioning.Server) error {
	ctx, cancel := context.WithTimeout(ctx, s.meshTunnelInterfaceDetectionTimeout)
	defer cancel()

	for {
		var err error

		for i, server := range servers {
			var osData api.OSData

			osData, err = s.client.GetOSData(ctx, server)
			if err != nil {
				err = fmt.Errorf("Failed to get OS data from %q: %w", server.Name, err)
				break
			}

			servers[i].OSData = osData

			_, err = provisioning.DetermineMeshTunnelInterface(osData)
			if err != nil {
				err = fmt.Errorf("Server %q: %w", server.Name, err)
				break
			}
		}

		if err == nil {
			return nil
		}

		if ctx.Err() != nil {
			return errors.Join(ctx.Err(), err)
		}

		slog.WarnContext(ctx, "Failed to determine the network interface for the internal mesh network, will retry", logger.Err(err))

		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), err)

		case <-time.After(s.meshTunnelInterfaceDetectionRetryDelay):
		}
	}
}

// errClusterMembersOnlineTimeout is the cause of the timeout of
// waitClusterMembersOnline. It tells the timeout apart from a cancellation by
// the caller.
var errClusterMembersOnlineTimeout = errors.New("Timeout for cluster members to come online reached")

// waitClusterMembersOnline waits until the cluster reports the expected number
// of members and all of them are online. A member that just joined can be
// reported as offline until its heartbeat arrives. It returns an error after
// clusterMembersOnlineTimeout.
func (s *clusterService) waitClusterMembersOnline(ctx context.Context, clusterName string, clusterEndpoint provisioning.ClusterEndpoint, wantMembers int) error {
	ctx, cancel := context.WithTimeoutCause(ctx, s.clusterMembersOnlineTimeout, errClusterMembersOnlineTimeout)
	defer cancel()

	var lastErr error
	for attempt := 1; ; attempt++ {
		err := s.checkClusterMembersOnline(ctx, clusterEndpoint, wantMembers, nil)
		if err == nil {
			return nil
		}

		// A call cut off by the deadline only reports the deadline. Keep the
		// diagnosis of the previous attempt in this case.
		if ctx.Err() == nil || lastErr == nil {
			lastErr = err
		}

		if ctx.Err() != nil {
			return s.clusterMembersOnlineErr(ctx, clusterName, lastErr)
		}

		slog.WarnContext(ctx, "Cluster members are not online yet, will retry", slog.String("cluster", clusterName), slog.Int("attempt", attempt), logger.Err(err))

		select {
		case <-ctx.Done():
			return s.clusterMembersOnlineErr(ctx, clusterName, lastErr)

		case <-time.After(s.clusterMembersOnlineRetryDelay):
		}
	}
}

// clusterMembersOnlineErr formats lastErr with %v on purpose. Its kind must
// not decide the HTTP status. A retryable client error would become HTTP 503,
// but a retry of the request fails, because the cluster already exists.
func (s *clusterService) clusterMembersOnlineErr(ctx context.Context, clusterName string, lastErr error) error {
	// Only the own timeout means that the members needed too long. The caller
	// can stop the wait earlier, for example if the client goes away.
	if !errors.Is(context.Cause(ctx), errClusterMembersOnlineTimeout) {
		//domain-errors:internal The wait was stopped by the caller. A retry of the request does not help.
		return fmt.Errorf("Stopped waiting for members of cluster %q to come online: %w (last error: %v)", clusterName, ctx.Err(), lastErr)
	}

	//domain-errors:internal The members did not come online. A retry of the request does not help.
	return fmt.Errorf("Members of cluster %q not online after %s: %w (last error: %v)", clusterName, s.clusterMembersOnlineTimeout, ctx.Err(), lastErr)
}

// checkClusterMembersOnline checks, that the cluster reports the expected
// number of members and all of them online. The given evacuated members may
// report "Evacuated" instead. Incus does not report an evacuated member as offline.
func (s *clusterService) checkClusterMembersOnline(ctx context.Context, endpoint provisioning.Endpoint, wantMembers int, evacuatedMembers []string) error {
	statuses, err := s.client.GetClusterMemberStatuses(ctx, endpoint)
	if err != nil {
		return err
	}

	if len(statuses) != wantMembers {
		//domain-errors:internal Diagnostic text only. The callers report it as part of their own error.
		return fmt.Errorf("Cluster reports %d members, expected %d", len(statuses), wantMembers)
	}

	var notOnline []string
	for _, name := range slices.Sorted(maps.Keys(statuses)) {
		if statuses[name] == "Online" || (statuses[name] == "Evacuated" && slices.Contains(evacuatedMembers, name)) {
			continue
		}

		notOnline = append(notOnline, fmt.Sprintf("%s (%s)", name, statuses[name]))
	}

	if len(notOnline) > 0 {
		//domain-errors:internal Diagnostic text only. The callers report it as part of their own error.
		return fmt.Errorf("Cluster members not online: %s", strings.Join(notOnline, ", "))
	}

	return nil
}

// waitBootstrapServerJoined waits until the bootstrap server answers with the
// cluster certificate. The certificate is only valid from the time of its
// creation on the bootstrap server. Retry long enough to tolerate a clock skew
// between Operations Center and the bootstrap server.
func (s *clusterService) waitBootstrapServerJoined(ctx context.Context, clusterEndpoint provisioning.ClusterEndpoint) error {
	deadline := time.Now().Add(s.createClusterConnectionTestTimeout)

	for attempt := 1; ; attempt++ {
		nodeNames, err := s.client.GetClusterNodeNames(ctx, clusterEndpoint)
		if err == nil && len(nodeNames) > 0 {
			return nil
		}

		if err == nil {
			err = errors.New("Bootstrap server is not a cluster member yet")
		}

		if !time.Now().Before(deadline) {
			return fmt.Errorf("Failed to perform connection test to the bootstrap node using the cluster certificate in %d attempts: %w", attempt, err)
		}

		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), err)

		case <-time.After(s.createClusterRetryTimeout):
		}
	}
}

// memberConfigForServer returns a copy of the member config with the values, which
// can not be taken over from an other cluster member, replaced by the ones of server.
func memberConfigForServer(memberConfig []incusapi.ClusterMemberConfigKey, server provisioning.Server) []incusapi.ClusterMemberConfigKey {
	isMeshNetworkKey := func(key incusapi.ClusterMemberConfigKey, name string) bool {
		return key.Entity == "network" && key.Name == provisioning.MeshNetworkName && key.Key == name
	}

	var localAddress string

	for _, key := range memberConfig {
		if !isMeshNetworkKey(key, provisioning.MeshTunnelInterfaceKey) {
			continue
		}

		localAddresses := provisioning.MeshTunnelLocalAddresses(server.OSData, key.Value)
		if len(localAddresses) > 0 {
			localAddress = localAddresses[0]
		}
	}

	serverMemberConfig := make([]incusapi.ClusterMemberConfigKey, 0, len(memberConfig))
	for _, key := range memberConfig {
		if isMeshNetworkKey(key, provisioning.MeshTunnelLocalKey) {
			// Without a usable address, the source address is left unset instead of taken over.
			if localAddress == "" {
				continue
			}

			key.Value = localAddress
		}

		serverMemberConfig = append(serverMemberConfig, key)
	}

	return serverMemberConfig
}

func (s *clusterService) deleteClusterMemberWithRetry(ctx context.Context, serverName string, timeout time.Duration, incusClient provisioning.InstanceServer) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var err error
	for {
		err = incusClient.DeleteClusterMember(serverName, true)
		if err == nil {
			return nil
		}

		// The server is already gone from the cluster, nothing left to do.
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("Wait to retry deletion of cluster member: %w", errors.Join(ctx.Err(), err))

		case <-time.After(s.removeServerDeleteClusterMemberRetryDelay):
		}
	}
}

func (s *clusterService) GetAll(ctx context.Context) (provisioning.Clusters, error) {
	return s.repo.GetAll(ctx)
}

func (s *clusterService) GetAllWithFilter(ctx context.Context, filter provisioning.ClusterFilter) (provisioning.Clusters, error) {
	var filterExpression *vm.Program
	var err error

	if filter.Expression != nil {
		filterExpression, err = expropts.Compile(
			*filter.Expression,
			expr.Env(provisioning.ToExprCluster(provisioning.Cluster{})),
			expr.AsBool(),
			expr.Patch(expropts.UnderlyingBaseTypePatcher{}),
			expr.Function("toFloat64", expropts.ToFloat64, new(func(any) float64)),
		)
		if err != nil {
			return nil, domain.NewValidationErrf("Failed to compile filter expression: %v", err)
		}
	}

	var clusters provisioning.Clusters
	err = transaction.Do(ctx, func(ctx context.Context) error {
		if filter.IsEmpty() {
			clusters, err = s.repo.GetAll(ctx)
		} else {
			clusters, err = s.repo.GetAllWithFilter(ctx, filter)
		}

		if err != nil {
			return err
		}

		var filteredClusters provisioning.Clusters
		if filter.Expression != nil {
			for _, cluster := range clusters {
				result, err := expr.Run(filterExpression, provisioning.ToExprCluster(cluster))
				if err != nil {
					return domain.NewValidationErrf("Failed to execute filter expression: %v", err)
				}

				if result.(bool) {
					filteredClusters = append(filteredClusters, cluster)
				}
			}

			clusters = filteredClusters
		}

		for i := range clusters {
			err = s.getClusterUpdateStatus(ctx, clusters[i].Name, &clusters[i].UpdateStatus)
			if err != nil {
				return fmt.Errorf("Failed to get cluster update status for %q: %w", clusters[i].Name, err)
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return clusters, nil
}

func (s *clusterService) GetAllNames(ctx context.Context) ([]string, error) {
	return s.repo.GetAllNames(ctx)
}

func (s *clusterService) GetAllNamesWithFilter(ctx context.Context, filter provisioning.ClusterFilter) ([]string, error) {
	var filterExpression *vm.Program
	var err error

	type Env struct {
		Name string `expr:"name"`
	}

	if filter.Expression != nil {
		filterExpression, err = expropts.Compile(
			*filter.Expression,
			expr.Env(Env{}),
			expr.AsBool(),
			expr.Patch(expropts.UnderlyingBaseTypePatcher{}),
			expr.Function("toFloat64", expropts.ToFloat64, new(func(any) float64)),
		)
		if err != nil {
			return nil, domain.NewValidationErrf("Failed to compile filter expression: %v", err)
		}
	}

	clusterIDs, err := s.repo.GetAllNames(ctx)
	if err != nil {
		return nil, err
	}

	var filteredClusterIDs []string
	if filter.Expression != nil {
		for _, clusterID := range clusterIDs {
			result, err := expr.Run(filterExpression, Env{clusterID})
			if err != nil {
				return nil, domain.NewValidationErrf("Failed to execute filter expression: %v", err)
			}

			if result.(bool) {
				filteredClusterIDs = append(filteredClusterIDs, clusterID)
			}
		}

		return filteredClusterIDs, nil
	}

	return clusterIDs, nil
}

func (s *clusterService) GetByName(ctx context.Context, name string) (*provisioning.Cluster, error) {
	var cluster *provisioning.Cluster
	err := transaction.Do(ctx, func(ctx context.Context) error {
		var err error
		cluster, err = s.GetRecordByName(ctx, name)
		if err != nil {
			return err
		}

		err = s.getClusterUpdateStatus(ctx, name, &cluster.UpdateStatus)
		if err != nil {
			return fmt.Errorf("Failed to get cluster update status for %q: %w", name, err)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return cluster, nil
}

// GetRecordByName returns the stored cluster, without the update status, which only the leader knows.
func (s *clusterService) GetRecordByName(ctx context.Context, name string) (*provisioning.Cluster, error) {
	if name == "" {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster name cannot be empty")
	}

	cluster, err := s.repo.GetByName(ctx, name)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, domain.NewErrorf(domain.ErrNotFound, "", "Cluster %q not found", name).
				WithDetail("cluster", name).
				WithCause(err)
		}

		return nil, fmt.Errorf("Failed to get cluster %q by name: %w", name, err)
	}

	return cluster, nil
}

func (s *clusterService) getClusterUpdateStatus(ctx context.Context, name string, clusterUpdateStatus *api.ClusterUpdateStatus) error {
	servers, err := s.serverSvc.GetAllWithFilter(ctx, provisioning.ServerFilter{
		Cluster: new(name),
	})
	if err != nil {
		return fmt.Errorf("Failed to get servers for cluster %q: %w", name, err)
	}

	clusterUpdateStatus.NeedsUpdate = make([]string, 0, len(servers))
	clusterUpdateStatus.NeedsReboot = make([]string, 0, len(servers))
	clusterUpdateStatus.InMaintenance = make([]string, 0, len(servers))
	clusterUpdateStatus.InProgressStatus.PendingReboot = nil

	for _, server := range servers {
		if server.VersionData.NeedsUpdate != nil && *server.VersionData.NeedsUpdate {
			clusterUpdateStatus.NeedsUpdate = append(clusterUpdateStatus.NeedsUpdate, server.Name)
		}

		if server.VersionData.NeedsReboot != nil && *server.VersionData.NeedsReboot {
			clusterUpdateStatus.NeedsReboot = append(clusterUpdateStatus.NeedsReboot, server.Name)
		}

		if server.VersionData.InMaintenance != nil && *server.VersionData.InMaintenance != api.NotInMaintenance {
			clusterUpdateStatus.InMaintenance = append(clusterUpdateStatus.InMaintenance, server.Name)
		}

		// The pending reboots are reported from what the ongoing run has recorded
		// about the servers, which is where they are tracked.
		if server.StatusInternal.Update.RebootOwed() {
			clusterUpdateStatus.InProgressStatus.PendingReboot = append(clusterUpdateStatus.InProgressStatus.PendingReboot, server.Name)
		}
	}

	if clusterUpdateStatus.InProgressStatus.InProgress != api.ClusterUpdateInProgressInactive {
		// The progress is calculated from a live snapshot of the server states, which
		// are updated asynchronously from several sources. Pass it through the latch,
		// so the progress reported to the user never moves backwards.
		progress := s.clusterUpdateProgress.apply(name, clusterUpdateState(clusterUpdateStatus.InProgressStatus, servers))
		clusterUpdateStatus.InProgressStatus.StatusDescription = new(progress.String())
	} else {
		s.clusterUpdateProgress.reset(name)
	}

	return nil
}

func (s *clusterService) Update(ctx context.Context, newCluster provisioning.Cluster, updateServers bool) error {
	err := newCluster.Validate()
	if err != nil {
		return err
	}

	var previousCluster *provisioning.Cluster
	var servers provisioning.Servers

	err = transaction.Do(ctx, func(ctx context.Context) error {
		previousCluster, err = s.repo.GetByName(ctx, newCluster.Name)
		if err != nil {
			return err
		}

		err = s.repo.Update(ctx, newCluster)
		if err != nil {
			return err
		}

		if !updateServers {
			return nil
		}

		// Get servers of cluster and update "channel" to same value as cluster.
		servers, err = s.serverSvc.GetAllWithFilter(ctx, provisioning.ServerFilter{
			Cluster: &newCluster.Name,
		})
		if err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		return err
	}

	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	reverter.Add(func() {
		err = s.repo.Update(revertCtx, *previousCluster)
		if err != nil {
			slog.ErrorContext(revertCtx, "Failed to restore previous cluster state after failed to update servers of the cluster", slog.String("cluster", newCluster.Name), logger.Err(err))
		}
	})

	for _, server := range servers {
		previousChannel := server.Channel
		server.Channel = newCluster.Channel
		err = s.serverSvc.Update(ctx, server, true, true, false)
		if err != nil {
			return fmt.Errorf("Failed to update member %q of cluster %q: %w", server.Name, newCluster.Name, err)
		}

		reverter.Add(func() {
			server.Channel = previousChannel
			err = s.serverSvc.Update(revertCtx, server, true, false, false)
			if err != nil {
				slog.ErrorContext(revertCtx, "Failed to restore previous server state after failed to update member server of cluster", slog.String("cluster", newCluster.Name), slog.String("server", server.Name), logger.Err(err))
			}
		})
	}

	reverter.Success()

	return nil
}

func (s *clusterService) Rename(ctx context.Context, oldName string, newName string) error {
	if oldName == "" {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster name cannot be empty")
	}

	if newName == "" {
		return domain.NewValidationErrf("New Cluster name cannot by empty")
	}

	err := provisioning.ValidateClusterName(newName)
	if err != nil {
		return err
	}

	err = s.repo.Rename(ctx, oldName, newName)
	if err != nil {
		return err
	}

	// The listeners act on the new name, so they must only learn about it, once
	// the rename is committed. They must not use the transaction.
	return transaction.AfterCommit(ctx, func(ctx context.Context) error {
		s.clusterUpdateProgress.reset(oldName)

		lifecycle.ClusterUpdateSignal.Emit(ctx, lifecycle.ClusterUpdateMessage{
			Operation: lifecycle.ClusterUpdateOperationRename,
			Name:      newName,
			OldName:   oldName,
		})

		// The signal stops the lifecycle event handler, which emits warnings.
		s.warning.RemoveByEntity(ctx, "cluster", oldName)

		return nil
	})
}

func (s *clusterService) DeleteByName(ctx context.Context, name string, force bool) error {
	if name == "" {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster name cannot be empty")
	}

	// forceful delete
	if force {
		var clusterUUID uuid.UUID
		var serverNames []string
		err := transaction.Do(ctx, func(ctx context.Context) error {
			cluster, err := s.repo.GetByName(ctx, name)
			if err != nil {
				return err
			}

			clusterUUID = cluster.UUID

			// The servers of the cluster are deleted with it.
			serverNames, err = s.serverSvc.GetAllNamesWithFilter(ctx, provisioning.ServerFilter{
				Cluster: &name,
			})
			if err != nil {
				return fmt.Errorf("Failed to get servers linked with cluster: %w", err)
			}

			return s.repo.DeleteByName(ctx, name)
		})
		if err != nil {
			return fmt.Errorf("Failed to delete cluster: %w", err)
		}

		s.clusterUpdateProgress.reset(name)

		lifecycle.ClusterUpdateSignal.Emit(ctx, lifecycle.ClusterUpdateMessage{
			Operation: lifecycle.ClusterUpdateOperationDelete,
			Name:      name,
			UUID:      clusterUUID,
		})

		// The signal stops the lifecycle event handler, which emits warnings.
		s.warning.RemoveByEntity(ctx, "cluster", name)
		s.warning.RemoveByEntity(ctx, "server", serverNames...)

		return nil
	}

	// normal delete
	var clusterUUID uuid.UUID
	err := transaction.Do(ctx, func(ctx context.Context) error {
		cluster, err := s.repo.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to delete cluster: %w", err)
		}

		clusterUUID = cluster.UUID

		switch cluster.Status {
		case api.ClusterStatusUnknown,
			api.ClusterStatusPending:
			// delete is fine
		case api.ClusterStatusReady:
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster %q can not be deleted while it is in state %q", name, cluster.Status.String())

		default:
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster %q can not be deleted, its state is invalid", name)
		}

		servers, err := s.serverSvc.GetAllNamesWithFilter(ctx, provisioning.ServerFilter{
			Cluster: &name,
		})
		if err != nil {
			return fmt.Errorf("Failed to get servers linked with cluster: %w", err)
		}

		if len(servers) > 0 {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster %q still has %d servers (%v)", name, len(servers), servers).
				WithHintf("Remove the servers from the cluster first.")
		}

		err = s.repo.DeleteByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to delete cluster: %w", err)
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("Failed to delete cluster: %w", err)
	}

	s.clusterUpdateProgress.reset(name)

	lifecycle.ClusterUpdateSignal.Emit(ctx, lifecycle.ClusterUpdateMessage{
		Operation: lifecycle.ClusterUpdateOperationDelete,
		Name:      name,
		UUID:      clusterUUID,
	})

	// The signal stops the lifecycle event handler, which emits warnings.
	s.warning.RemoveByEntity(ctx, "cluster", name)

	return nil
}

func (s *clusterService) DeleteAndFactoryResetByName(ctx context.Context, name string, tokenID *uuid.UUID, tokenSeedName *string) error {
	if name == "" {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster name cannot be empty")
	}

	if tokenSeedName != nil && tokenID == nil {
		return domain.NewValidationErrf("Token seed %q requires a token", *tokenSeedName)
	}

	servers, err := s.serverSvc.GetAllWithFilter(ctx, provisioning.ServerFilter{
		Cluster: new(name),
	})
	if err != nil {
		return fmt.Errorf("Get cluster servers for factory reset: %w", err)
	}

	if len(servers) == 0 {
		return domain.NewErrorf(domain.ErrNotFound, "", "Cluster %q does not have any servers", name)
	}

	for _, server := range servers {
		err = s.client.Ping(ctx, server)
		if err != nil {
			return fmt.Errorf("Pre factory reset connection test to server %q: %w", server.Name, err)
		}
	}

	var seed provisioning.TokenImageSeedConfigs
	if tokenID != nil && tokenSeedName != nil {
		tokenSeed, err := s.tokenSvc.GetTokenSeedByName(ctx, *tokenID, *tokenSeedName)
		if err != nil {
			return fmt.Errorf("Pre factory reset failed to get token seed: %w", err)
		}

		seed = tokenSeed.Seeds
		seed.ApplyApplicationsDefault(s.deployableApplications[0])

		err = seed.ValidateApplications(s.deployableApplications)
		if err != nil {
			return err
		}
	}

	if tokenID == nil {
		token, err := s.tokenSvc.Create(ctx, provisioning.Token{
			Description:   fmt.Sprintf("Factory reset of cluster %q", name),
			UsesRemaining: len(servers),
			ExpireAt:      time.Now().Add(1 * time.Hour),
			AutoRemove:    true,
		})
		if err != nil {
			return fmt.Errorf("Pre factory reset failed to get a provisioning token: %w", err)
		}

		tokenID = &token.UUID
	}

	if tokenSeedName == nil {
		applications := make([]api.SeedApplication, 0, 1)
		for _, application := range servers[0].VersionData.Applications {
			if !domain.IsPrimaryApplication(application.Name) {
				continue
			}

			applications = append(applications, api.SeedApplication{
				Name: application.Name,
			})

			break
		}

		seed = provisioning.TokenImageSeedConfigs{
			Applications: api.SeedApplications{
				Version:      "1",
				Applications: applications,
			},
		}
	}

	seed.Incus = api.SeedIncus{
		Version:       "1",
		ApplyDefaults: false,
	}

	// The servers are deployed again by Operations Center, so they trust the same
	// clients as any other system deployed by Operations Center.
	err = seed.ApplyTrustedClientCertificates(config.GetSecurity().TrustedTLSClientCertificates)
	if err != nil {
		return fmt.Errorf("Pre factory reset failed to apply the trusted client certificates: %w", err)
	}

	providerConfig, err := s.tokenSvc.GetTokenProviderConfig(ctx, *tokenID)
	if err != nil {
		return fmt.Errorf("Pre factory reset failed to get provider config: %w", err)
	}

	for _, server := range servers {
		// TODO: First try with allowTPMResetFailure = false and later retry with true, if an error occurs. Print an warning in this case.
		err = s.client.SystemFactoryReset(ctx, server, false, seed, *providerConfig)
		if err != nil {
			return fmt.Errorf("Factory reset on server %s: %w", server.Name, err)
		}
	}

	var clusterUUID uuid.UUID
	err = transaction.Do(ctx, func(ctx context.Context) error {
		cluster, err := s.repo.GetByName(ctx, name)
		if err != nil {
			return err
		}

		clusterUUID = cluster.UUID

		return s.repo.DeleteByName(ctx, name)
	})
	if err != nil {
		return fmt.Errorf("Failed to delete cluster: %w", err)
	}

	s.clusterUpdateProgress.reset(name)

	lifecycle.ClusterUpdateSignal.Emit(ctx, lifecycle.ClusterUpdateMessage{
		Operation: lifecycle.ClusterUpdateOperationDelete,
		Name:      name,
		UUID:      clusterUUID,
	})

	// The signal stops the lifecycle event handler, which emits warnings.
	s.warning.RemoveByEntity(ctx, "cluster", name)

	serverNames := make([]string, 0, len(servers))
	for _, server := range servers {
		serverNames = append(serverNames, server.Name)
	}

	s.warning.RemoveByEntity(ctx, "server", serverNames...)

	return nil
}

func (s *clusterService) ResyncInventory(ctx context.Context) error {
	clusters, err := s.GetAll(ctx)
	if err != nil {
		return fmt.Errorf("Failed to get clusters while resyncing the inventory: %w", err)
	}

	var errs []error
	for _, cluster := range clusters {
		// Exit early, if context is done.
		err = ctx.Err()
		if err != nil {
			errs = append(errs, err)
			return fmt.Errorf("Failed to resync inventory: %w", errors.Join(errs...))
		}

		scope := api.WarningScope{
			Scope:      "inventory_resync",
			EntityType: "cluster",
			Entity:     cluster.Name,
		}

		err = s.ResyncInventoryByName(ctx, cluster.Name)
		if err != nil {
			errs = append(errs, fmt.Errorf("Failed to resync inventory: %w", err))
			s.emitClusterWarning(ctx, cluster.Name, warning.NewWarningFromError(
				api.WarningTypeClusterInventoryResyncFailed,
				scope,
				err,
				"",
			))
			continue
		}

		s.warning.RemoveStale(ctx, scope, nil)
	}

	if len(errs) > 0 {
		return fmt.Errorf("Failed to resync inventory: %w", errors.Join(errs...))
	}

	return nil
}

func (s *clusterService) ResyncInventoryByName(ctx context.Context, name string) error {
	if name == "" {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster name cannot be empty")
	}

	// We iterate a map, so the order is random. But this should not be an issue
	// since there are no constraints in the DB between the different resource
	// types. The data in the DB will become eventually consistent after the
	// sync is completed.
	var errs []error
	for _, inventorySyncer := range s.inventorySyncers {
		err := inventorySyncer.SyncCluster(ctx, name)
		if err != nil {
			errs = append(errs, fmt.Errorf("Inventory sync for %T on cluster %q failed: %w", inventorySyncer, name, err))
		}
	}

	return errors.Join(errs...)
}

func (s *clusterService) IsInstanceLifecycleOperationPermitted(ctx context.Context, name string) bool {
	if name == "" {
		return true
	}

	cluster, err := s.GetByName(ctx, name)
	if err != nil {
		return false
	}

	return !cluster.IsUpdateInProgress()
}

func (s *clusterService) LaunchClusterUpdate(ctx context.Context, name string, request api.ClusterUpdatePost) error {
	if len(request.Applications) > 0 && request.OSOnly {
		return domain.NewValidationErrf("An update restricted to the OS can not be combined with an update of individual applications")
	}

	if len(request.Applications) > 0 && request.Reboot {
		return domain.NewValidationErrf("An update of individual applications does not require a reboot and can not be combined with a rolling reboot")
	}

	restricted := len(request.Applications) > 0 || request.OSOnly

	if len(request.Applications) > 0 {
		servers, err := s.serverSvc.GetAllWithFilter(ctx, provisioning.ServerFilter{
			Cluster: new(name),
		})
		if err != nil {
			return fmt.Errorf("Failed to get server details for cluster %q: %w", name, err)
		}

		// Servers without a requested application are skipped by the run.
		for _, application := range request.Applications {
			installed := slices.ContainsFunc(servers, func(server provisioning.Server) bool {
				return hasApplication(server, images.UpdateFileComponent(application))
			})
			if !installed {
				return domain.NewValidationErrf("Application %q is not installed on any server of cluster %q", application, name)
			}
		}
	}

	// Check, that no update is in progress for this cluster and set cluster
	// update status to "in progress".
	var cluster *provisioning.Cluster
	var updateDone bool
	err := transaction.Do(ctx, func(ctx context.Context) error {
		var err error

		cluster, err = s.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get cluster %q: %w", name, err)
		}

		if cluster.IsUpdateInProgress() {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster %q already has an operation in progress", name)
		}

		if (len(cluster.UpdateStatus.NeedsUpdate) == 0) && (len(cluster.UpdateStatus.NeedsReboot) == 0) {
			if restricted {
				return nothingToUpdateInScopeErr(name, request)
			}

			// Cluster is already up to date, nothing to be done.
			updateDone = true
			return nil
		}

		cluster.UpdateStatus.InProgressStatus.InProgress = api.ClusterUpdateInProgressApplyUpdate
		if request.Reboot {
			cluster.UpdateStatus.InProgressStatus.InProgress = api.ClusterUpdateInProgressApplyUpdateWithReboot
		}

		cluster.UpdateStatus.InProgressStatus.Applications = request.Applications
		cluster.UpdateStatus.InProgressStatus.OSOnly = request.OSOnly
		cluster.UpdateStatus.InProgressStatus.Error = ""
		cluster.UpdateStatus.InProgressStatus.LastUpdated = s.now()

		err = s.Update(ctx, *cluster, false)
		if err != nil {
			return fmt.Errorf("Failed to update cluster %q: %w", name, err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	s.clusterUpdateProgress.reset(name)

	if updateDone {
		return nil
	}

	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	reverter.Add(func() {
		cluster.UpdateStatus.InProgressStatus = api.ClusterUpdateInProgressStatus{
			LastUpdated: s.now(),
		}

		err = s.Update(revertCtx, *cluster, false)
		if err != nil {
			slog.ErrorContext(revertCtx, "Failed to revert cluster update status", logger.Err(err), slog.String("cluster", cluster.Name))
		}
	})

	// Refresh all status information for all servers.
	err = s.serverSvc.PollServers(ctx, provisioning.ServerFilter{
		Cluster: new(name),
	}, true)
	if err != nil {
		return fmt.Errorf("Failed to refresh server state information for cluster %q: %w", name, err)
	}

	// Make sure, cluster is ready for a rolling update. This is the case if:
	//   * All servers are in ready state with no update currently running.
	//   * None of the servers is in maintenance.
	servers, err := s.serverSvc.GetAllWithFilter(ctx, provisioning.ServerFilter{
		Cluster: new(name),
	})
	if err == nil && len(servers) == 0 {
		err = domain.ErrNotFound
	}

	if err != nil {
		return fmt.Errorf("Failed to get server details for cluster %q: %w", name, err)
	}

	err = clusterReadyForRollingUpdate("update", name, servers)
	if err != nil {
		return err
	}

	if restricted {
		needsUpdate := slices.ContainsFunc(servers, func(server provisioning.Server) bool {
			return serverNeedsUpdateInScope(cluster.UpdateStatus.InProgressStatus, server)
		})

		// A rolling reboot, which is still owed, is a reason to run on its own.
		rebootOwed := request.Reboot && len(cluster.UpdateStatus.NeedsReboot) > 0
		if !needsUpdate && !rebootOwed {
			return nothingToUpdateInScopeErr(name, request)
		}
	}

	// Record what the run has decided about every server, before anything is
	// triggered on them.
	err = s.serverSvc.BeginUpdateRunByCluster(ctx, name, false)
	if err != nil {
		return fmt.Errorf("Failed to start the update run for cluster %q: %w", name, err)
	}

	reverter.Add(func() {
		err := s.serverSvc.EndUpdateRunByCluster(revertCtx, name)
		if err != nil {
			slog.ErrorContext(revertCtx, "Failed to end the update run", logger.Err(err), slog.String("cluster", name))
		}
	})

	cluster.UpdateStatus.InProgressStatus.LastUpdated = s.now()

	err = s.repo.Update(ctx, *cluster)
	if err != nil {
		return fmt.Errorf("Failed to update cluster %q: %w", name, err)
	}

	reverter.Success()

	s.removeRollingUpdateWarnings(ctx, name)

	return nil
}

// removeRollingUpdateWarnings removes the warnings of the previous rolling update.
// A canceled run keeps its warnings for debugging until the next run starts.
func (s *clusterService) removeRollingUpdateWarnings(ctx context.Context, clusterName string) {
	s.warning.RemoveStale(ctx, clusterWarningScope(warningScopePollServers, clusterName), nil)
	s.warning.RemoveStale(ctx, clusterWarningScope(warningScopeRollingUpdate, clusterName), nil)
}

// emitClusterWarning checks the cluster after the emit. A delete or rename before the check
// is seen here, a later one removes the warning itself.
func (s *clusterService) emitClusterWarning(ctx context.Context, clusterName string, w warning.Warning) {
	s.warning.Emit(ctx, w)

	_, err := s.repo.GetByName(ctx, clusterName)
	if errors.Is(err, domain.ErrNotFound) {
		s.warning.RemoveByEntity(ctx, "cluster", clusterName)
	}
}

func clusterWarningScope(scope string, clusterName string) api.WarningScope {
	return api.WarningScope{
		Scope:      scope,
		EntityType: "cluster",
		Entity:     clusterName,
	}
}

// nothingToUpdateInScopeErr reports, that a restricted update has nothing to update.
func nothingToUpdateInScopeErr(name string, request api.ClusterUpdatePost) error {
	if request.OSOnly {
		return domain.NewValidationErrf("None of the servers of cluster %q needs an update of the OS", name)
	}

	return domain.NewValidationErrf("None of the servers of cluster %q needs an update of the requested applications", name)
}

// clusterReadyForRollingUpdate verifies, that the cluster is in a state, which
// allows a rolling update or a rolling reboot to be launched.
// This is the case if
//
//   - all servers are in ready state with no update currently running
//   - none of the servers is in maintenance.
//
// operation names the operation, that is about to be launched, and is only used
// to report which one has been rejected.
//
// Evacuated servers are accepted. BeginUpdateRunByCluster records, which of them
// are kept in the evacuated state for the whole run.
func clusterReadyForRollingUpdate(operation string, name string, servers provisioning.Servers) error {
	for _, server := range servers {
		if server.Status != api.ServerStatusReady {
			return domain.NewValidationErrf("Cluster %s can not be launched for %q: Server %q (%s) is in state %q (%s)", operation, name, server.Name, server.ConnectionURL, server.Status, server.StatusDetail)
		}

		if server.VersionData.InMaintenance == nil || *server.VersionData.InMaintenance == api.InMaintenanceEvacuating || *server.VersionData.InMaintenance == api.InMaintenanceRestoring {
			return domain.NewValidationErrf("Cluster %s can not be launched for %q: Server %q (%s) is in maintenance state %q", operation, name, server.Name, server.ConnectionURL, server.VersionData.InMaintenance.String())
		}
	}

	return nil
}

// clusterReadyForRollingReboot verifies the additional preconditions, an on
// demand rolling reboot has on top of clusterReadyForRollingUpdate:
//
//   - None of the servers is ready but currently busy (e.g. applying an update).
func clusterReadyForRollingReboot(name string, servers provisioning.Servers) error {
	err := clusterReadyForRollingUpdate("reboot", name, servers)
	if err != nil {
		return err
	}

	for _, server := range servers {
		if server.StatusDetail != api.ServerStatusDetailNone {
			return domain.NewValidationErrf("Cluster reboot can not be launched for %q: Server %q (%s) is busy (%s)", name, server.Name, server.ConnectionURL, server.StatusDetail)
		}
	}

	return nil
}

// LaunchClusterReboot launches an on demand rolling reboot of all servers of the
// cluster.
func (s *clusterService) LaunchClusterReboot(ctx context.Context, name string) error {
	cluster, err := s.GetByName(ctx, name)
	if err != nil {
		return fmt.Errorf("Failed to get cluster %q: %w", name, err)
	}

	if cluster.IsUpdateInProgress() {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster %q already has an operation in progress", name)
	}

	// Refresh all status information for all servers.
	err = s.serverSvc.PollServers(ctx, provisioning.ServerFilter{
		Cluster: new(name),
	}, true)
	if err != nil {
		return fmt.Errorf("Failed to refresh server state information for cluster %q: %w", name, err)
	}

	servers, err := s.serverSvc.GetAllWithFilter(ctx, provisioning.ServerFilter{
		Cluster: new(name),
	})
	if err == nil && len(servers) == 0 {
		err = domain.ErrNotFound
	}

	if err != nil {
		return fmt.Errorf("Failed to get server details for cluster %q: %w", name, err)
	}

	err = clusterReadyForRollingReboot(name, servers)
	if err != nil {
		return err
	}

	// The control loop is driven by the in progress status, so a rolling reboot,
	// whose servers do not report a pending reboot, would be seen as a run with
	// nothing left to do and would be cleaned up right away.
	err = s.serverSvc.BeginUpdateRunByCluster(ctx, name, true)
	if err != nil {
		return fmt.Errorf("Failed to start the reboot run for cluster %q: %w", name, err)
	}

	err = transaction.Do(ctx, func(ctx context.Context) error {
		cluster, err := s.repo.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get cluster %q: %w", name, err)
		}

		if cluster.IsUpdateInProgress() {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster %q already has an operation in progress", name)
		}

		cluster.UpdateStatus.InProgressStatus = api.ClusterUpdateInProgressStatus{
			InProgress:  api.ClusterUpdateInProgressRollingReboot,
			LastUpdated: s.now(),
		}

		err = s.repo.Update(ctx, *cluster)
		if err != nil {
			return fmt.Errorf("Failed to update cluster %q: %w", name, err)
		}

		return nil
	})
	if err != nil {
		endErr := s.serverSvc.EndUpdateRunByCluster(ctx, name)
		if endErr != nil {
			slog.ErrorContext(ctx, "Failed to end the reboot run", logger.Err(endErr), slog.String("cluster", name))
		}

		return err
	}

	s.clusterUpdateProgress.reset(name)
	s.removeRollingUpdateWarnings(ctx, name)

	// Kick the control loop right away instead of waiting for the next tick of the
	// periodic cluster update control loop.
	servers[0].SignalLifecycleEvent(s.signalLifecycleEventDelay)

	return nil
}

func (s *clusterService) ClusterUpdateControlLoop(ctx context.Context, clusterNameFilter *string) error {
	clusters, err := s.GetAllWithFilter(ctx, provisioning.ClusterFilter{
		Name:       clusterNameFilter,
		Expression: new(`update_status.in_progress_status.in_progress != ""`),
	})
	if err != nil {
		return fmt.Errorf("Failed to get clusters for update control loop: %w", err)
	}

	var errs []error
	for _, cluster := range clusters {
		err := func() error {
			// Get and try to obtain the per cluster mutex.
			s.clusterUpdateControlLoopMu.Lock()
			mu, ok := s.clusterUpdateControlLoopClusterMu[cluster.Name]
			if !ok {
				mu = &sync.Mutex{}
				s.clusterUpdateControlLoopClusterMu[cluster.Name] = mu
			}

			s.clusterUpdateControlLoopMu.Unlock()

			ok = mu.TryLock()
			if !ok {
				return domain.NewRetryableErr(fmt.Errorf("Failed to optain cluster update control loop mutex for cluster %q", cluster.Name))
			}

			defer mu.Unlock()

			log := slog.With(slog.String("cluster", cluster.Name))
			log.InfoContext(
				ctx,
				"Cluster rolling update control loop started",
				slog.String("in_progress_status", string(cluster.UpdateStatus.InProgressStatus.InProgress)),
			)
			defer log.InfoContext(ctx, "Cluster rolling update control loop end")

			if cluster.UpdateStatus.InProgressStatus.Error != "" {
				// The error is logged as error once, when it is recorded. Logging
				// it on every run of the loop adds no information.
				log.DebugContext(
					ctx,
					"Cluster rolling update control loop in progress status error",
					slog.String("err", cluster.UpdateStatus.InProgressStatus.Error),
				)
				return nil
			}

			pollScope := clusterWarningScope(warningScopePollServers, cluster.Name)

			// Refresh all status information for all servers.
			err := s.serverSvc.PollServers(ctx, provisioning.ServerFilter{
				Cluster: &cluster.Name,
			}, true)
			if err != nil {
				if !domain.IsRetryableError(err) {
					s.emitClusterWarning(
						ctx,
						cluster.Name,
						warning.NewWarningFromError(
							api.WarningTypeClusterRollingUpdateNextAction,
							pollScope,
							err,
							"Rolling cluster update blocked, failed to refresh server state information",
						),
					)

					return fmt.Errorf("Failed to refresh server state information for cluster %q: %w", cluster.Name, err)
				}
			} else {
				s.warning.RemoveStale(ctx, pollScope, nil)
			}

			// Get updated server state information.
			servers, err := s.serverSvc.GetAllWithFilter(ctx, provisioning.ServerFilter{
				Cluster: &cluster.Name,
			})
			if err == nil && len(servers) == 0 {
				return domain.NewErrorf(domain.ErrNotFound, "", "Failed to get server details for cluster %q", cluster.Name)
			}

			if err != nil {
				return fmt.Errorf("Failed to get server details for cluster %q: %w", cluster.Name, err)
			}

			// The poll can take long enough for the user to cancel the run.
			currentCluster, err := s.repo.GetByName(ctx, cluster.Name)
			if err != nil {
				return fmt.Errorf("Failed to get cluster %q after polling its servers: %w", cluster.Name, err)
			}

			if !isSameRollingUpdateRun(cluster, *currentCluster) {
				log.InfoContext(ctx, "Cluster rolling update was canceled or changed during the poll, skipping")
				return nil
			}

			switch cluster.UpdateStatus.InProgressStatus.InProgress {
			case api.ClusterUpdateInProgressApplyUpdate,
				api.ClusterUpdateInProgressApplyUpdateWithReboot:
				err = s.executeRollingUpdate(ctx, cluster, servers)

			case api.ClusterUpdateInProgressRollingRestart,
				api.ClusterUpdateInProgressRollingReboot:
				err = s.executeRollingRestartNextStep(ctx, cluster, servers)
			}

			if errors.Is(err, domain.ErrTerminal) {
				err = s.recordRollingUpdateFailure(ctx, cluster, err)
			}

			if err != nil {
				return fmt.Errorf("Failed to execute control loop action for cluster %q: %w", cluster.Name, err)
			}

			return nil
		}()
		if err != nil {
			errs = append(errs, err)
			continue
		}
	}

	return errors.Join(errs...)
}

func (s *clusterService) executeRollingUpdate(ctx context.Context, cluster provisioning.Cluster, servers provisioning.Servers) error {
	log := slog.With(slog.String("cluster", cluster.Name))
	updateState := clusterUpdateState(cluster.UpdateStatus.InProgressStatus, servers).String()

	// Update the servers one by one, until none of them needs an update for what the run covers.
	for _, server := range servers {
		if !serverNeedsUpdateInScope(cluster.UpdateStatus.InProgressStatus, server) {
			if provisioning.ServerUpdateStepUpdate.OwnsStatusDetail(server.StatusDetail) {
				// Server status detail needs to be updated first, not yet ready to proceed.
				return s.runRollingUpdateAction(ctx, cluster, updateState, s.awaitRollingUpdateStep(server, provisioning.ServerUpdateStepUpdate, nil))
			}

			continue
		}

		// To get a consistent log, print the current state before triggering the next action, since
		// it will likely update the state.
		if updateState != "" {
			log.InfoContext(ctx, "Cluster rolling update next step", slog.String("cluster_update_state", updateState))
		}

		action := s.rollingUpdateStepTrigger(cluster, server, provisioning.ServerUpdateStepUpdate)
		if provisioning.ServerUpdateStepUpdate.OwnsStatusDetail(server.StatusDetail) {
			action = s.awaitRollingUpdateStep(server, provisioning.ServerUpdateStepUpdate, action)
		}

		// Update servers one by one, so we have to wait.
		return s.runRollingUpdateAction(ctx, cluster, updateState, action)
	}

	log.InfoContext(ctx, "Cluster rolling update, all servers are updated")

	if cluster.UpdateStatus.InProgressStatus.InProgress == api.ClusterUpdateInProgressApplyUpdateWithReboot {
		err := s.serverSvc.KeepEvacuatedByCluster(ctx, cluster.Name)
		if err != nil {
			return fmt.Errorf("Failed to record the evacuated servers of cluster %q: %w", cluster.Name, err)
		}
	}

	// All servers are updated, update the clusters update status
	var emitLifecycleSignal bool
	var runDone bool
	err := transaction.Do(ctx, func(ctx context.Context) error {
		cluster, err := s.repo.GetByName(ctx, cluster.Name)
		if err != nil {
			return fmt.Errorf("Failed to get cluster: %w", err)
		}

		if cluster.UpdateStatus.InProgressStatus.InProgress == api.ClusterUpdateInProgressApplyUpdateWithReboot {
			cluster.UpdateStatus.InProgressStatus.InProgress = api.ClusterUpdateInProgressRollingRestart
			emitLifecycleSignal = true
		} else {
			cluster.UpdateStatus.InProgressStatus = api.ClusterUpdateInProgressStatus{}
			runDone = true
		}

		cluster.UpdateStatus.InProgressStatus.LastUpdated = s.now()

		err = s.repo.Update(ctx, *cluster)
		if err != nil {
			return fmt.Errorf("Failed to update cluster: %w", err)
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("Failed to update cluster update state after successfully updating all servers: %w", err)
	}

	s.warning.RemoveStale(ctx, clusterWarningScope(warningScopeRollingUpdate, cluster.Name), nil)

	if runDone {
		err = s.serverSvc.EndUpdateRunByCluster(ctx, cluster.Name)
		if err != nil {
			return fmt.Errorf("Failed to end the update run for cluster %q: %w", cluster.Name, err)
		}
	}

	if emitLifecycleSignal {
		// Use last server as the triggering server, since it was most likely the last one that was updated.
		servers[len(servers)-1].SignalLifecycleEvent(s.signalLifecycleEventDelay)
	}

	return nil
}

// awaitRollingUpdateStep decides what to do about a step, which has been
// triggered on a server and whose outcome is still outstanding.
//
// Within the time the step has been granted, the run simply waits for it. Beyond
// it, nothing is going to report its outcome anymore: a step, which has a trigger
// to fall back to, is issued again, and the attempt is counted by the trigger, so
// a step, that keeps stalling, runs out of attempts and ends the run. A step
// without a fallback ends the run right away.
//
// The same applies to a step, whose record shows no outstanding attempt at all,
// which is the state a server is left in by an operation, whose failure has been
// reported, and by a status detail, that no longer has an owner.
func (s *clusterService) awaitRollingUpdateStep(server provisioning.Server, step provisioning.ServerUpdateStep, retrigger func(context.Context) error) func(context.Context) error {
	if server.StatusInternal.Update.InFlightStep(s.now()) == step {
		return func(ctx context.Context) error {
			return nil
		}
	}

	if retrigger == nil {
		return func(ctx context.Context) error {
			return domain.NewErrorf(domain.ErrTerminal, "", "Server %q did not complete %s within %s", server.Name, step, step.Timeout()).
				WithHintf("Resolve the reported problem on server %q, cancel the operation and start it again.", server.Name).
				WithDetail("server", server.Name).
				WithDetail("connection_url", server.ConnectionURL).
				WithDetail("step", string(step)).
				WithDetail("timeout", step.Timeout().String())
		}
	}

	return func(ctx context.Context) error {
		slog.WarnContext(ctx, "Rolling update step did not complete in time, triggering it again", slog.String("server", server.Name), slog.String("step", string(step)))

		return retrigger(ctx)
	}
}

// rollingUpdateRestoreFailure fails the run, if the restore of the server has
// failed, but Incus has put the cluster member back into service anyway. The
// server then looks up to date, while instances can be missing on it.
func rollingUpdateRestoreFailure(now time.Time, server provisioning.Server) error {
	serverUpdate := server.StatusInternal.Update
	if serverUpdate.RestoreOutcomePending(now) {
		return nil
	}

	restoreErr := serverUpdate.RestoreFailure()
	if restoreErr == "" || server.VersionData.InMaintenance == nil || *server.VersionData.InMaintenance != api.NotInMaintenance {
		return nil
	}

	return domain.NewErrorf(domain.ErrTerminal, "", "Server %q is back in service, but a restore attempt failed. Instances can be missing: %s", server.Name, restoreErr).
		WithHintf("Check that all instances are back on server %q, cancel the operation and start it again.", server.Name).
		WithDetail("server", server.Name).
		WithDetail("step", string(provisioning.ServerUpdateStepRestore)).
		WithDetail("error", restoreErr)
}

// warnRestoreOutcomef emits a warning in the scope of the restore, so the next
// successful evacuation or restore of the server removes it.
func (s *clusterService) warnRestoreOutcomef(ctx context.Context, server provisioning.Server, format string, a ...any) {
	s.warning.Emit(ctx, warning.NewWarning(api.WarningTypeServerLifecycleOperationFailed, provisioning.ServerLifecycleOperationWarningScope(server.Name), fmt.Sprintf(format, a...)))
}

func (s *clusterService) executeRollingRestartNextStep(ctx context.Context, cluster provisioning.Cluster, servers provisioning.Servers) error {
	log := slog.With(slog.String("cluster", cluster.Name))

	// Calculate, if we are done based on the current state of all servers and the desired target state and
	// calculate next action if we are not done yet.
	var err error
	var nextAction func(context.Context) error
	var holdAction func(context.Context) error

nextServer:
	for _, server := range rollingUpdateOrder(servers) {
		// serverUpdateStateForRollingUpdate intentionally ignores pending updates
		// during the rolling restart phase. All servers of a cluster have been updated
		// to the same version before entering the rolling restart. This procedure
		// should not be interrupted by new updates appearing while a rolling update is
		// processed.
		// For an on demand rolling reboot, it also synthesizes the need for
		// a reboot for all servers, which have not been rebooted yet, which is what
		// drives the cycle in the absence of a pending update.
		// The same state is used
		// to report the progress to the user, so the reported progress can not
		// disagree with the action taken here.
		serverUpdateState := serverUpdateStateForRollingUpdate(cluster.UpdateStatus.InProgressStatus, server)

		// Neither state belongs to the machine, so neither is driven, wherever it is
		// observed.
		switch serverUpdateState {
		case api.ServerUpdateStateUndefined:
			// For example, a server is pending for a moment after a network change.
			holdAction = s.rollingUpdateHold(server, serverUpdateState)

			break nextServer

		case api.ServerUpdateStateUpdating:
			return domain.NewErrorf(domain.ErrTerminal, "", "The rolling reboot is blocked, server %q is updating while a cluster wide reboot cycle is ongoing", server.Name).
				WithHintf("Wait for the update of server %q to finish, cancel the operation and start it again.", server.Name).
				WithDetail("server", server.Name)
		}

		err = rollingUpdateRestoreFailure(s.now(), server)
		if err != nil {
			return err
		}

		definition := rollingUpdateStates[serverUpdateState]

		keptEvacuated := server.StatusInternal.Update.KeepsEvacuated()

		// The run works on one server at a time, so every other server is only
		// checked for being somewhere it is allowed to be, while it waits for its
		// turn.
		if nextAction != nil {
			if definition.outOfOrder == rollingUpdateOutOfOrderBenign ||
				(keptEvacuated && definition.keptEvacuated != rollingUpdateKeptEvacuatedNone) {
				continue
			}

			if definition.outOfOrder == rollingUpdateOutOfOrderHolds {
				holdAction = s.rollingUpdateHold(server, serverUpdateState)

				break nextServer
			}

			return domain.NewErrorf(domain.ErrTerminal, "", "The rolling update is blocked, server %q is being updated out of turn, state %v", server.Name, serverUpdateState).
				WithHintf("Wait for the update of server %q to finish, cancel the operation and start it again.", server.Name).
				WithDetail("server", server.Name).
				WithDetail("connection_url", server.ConnectionURL).
				WithDetail("state", fmt.Sprintf("%v", serverUpdateState))
		}

		if keptEvacuated && definition.keptEvacuated == rollingUpdateKeptEvacuatedDone {
			continue
		}

		switch definition.kind {
		case rollingUpdateStateKindDone:
			continue

		case rollingUpdateStateKindTrigger:
			nextAction = s.rollingUpdateStepTrigger(cluster, server, definition.step)
			if definition.awaitMembersOnline {
				nextAction = s.rollingUpdateAfterMembersOnline(cluster, servers, server, nextAction)
			}

		case rollingUpdateStateKindWait:
			var retrigger func(context.Context) error
			if definition.retrigger {
				retrigger = s.rollingUpdateStepTrigger(cluster, server, definition.step)
			}

			nextAction = s.awaitRollingUpdateStep(server, definition.step, retrigger)

		case rollingUpdateStateKindSettle:
			nextAction = s.rollingUpdateSettle(cluster, server)

		case rollingUpdateStateKindHold:
			holdAction = s.rollingUpdateHold(server, serverUpdateState)

			break nextServer

		default:
			return domain.NewErrorf(domain.ErrTerminal, "", "The rolling update cannot continue, state %q of server %q is not supported", serverUpdateState, server.Name).
				WithHintf("Check the state of server %q, cancel the operation and start it again.", server.Name).
				WithDetail("server", server.Name).
				WithDetail("connection_url", server.ConnectionURL).
				WithDetail("state", serverUpdateState.String())
		}
	}

	// To get a consistent log, print the current state before triggering the next action, since
	// it will likely update the state.
	updateState := clusterUpdateState(cluster.UpdateStatus.InProgressStatus, servers).String()
	if updateState != "" {
		log.InfoContext(ctx, "Cluster rolling update next step", slog.String("cluster_update_state", updateState))
	}

	if holdAction != nil {
		nextAction = holdAction
	}

	if nextAction != nil {
		return s.runRollingUpdateAction(ctx, cluster, updateState, nextAction)
	}

	err = s.serverSvc.EndUpdateRunByCluster(ctx, cluster.Name)
	if err != nil {
		return fmt.Errorf("Failed to end the update run for cluster %q: %w", cluster.Name, err)
	}

	// Update the cluster update status in the DB, if we are done with the update.
	err = s.updateInProgressStatus(ctx, cluster.Name, api.ClusterUpdateInProgressStatus{})
	if err != nil {
		return err
	}

	s.warning.RemoveStale(ctx, clusterWarningScope(warningScopeRollingUpdate, cluster.Name), nil)

	return nil
}

// runRollingUpdateAction runs the next action of a rolling update. A retryable
// error is reported as warning.
func (s *clusterService) runRollingUpdateAction(ctx context.Context, cluster provisioning.Cluster, updateState string, action func(context.Context) error) error {
	scope := clusterWarningScope(warningScopeRollingUpdate, cluster.Name)

	err := action(ctx)
	if err == nil {
		s.warning.RemoveStale(ctx, scope, nil)

		return nil
	}

	// A terminal error can have a retryable cause.
	if domain.IsRetryableError(err) && !errors.Is(err, domain.ErrTerminal) {
		s.emitClusterWarning(
			ctx,
			cluster.Name,
			warning.NewWarningFromError(
				api.WarningTypeClusterRollingUpdateNextAction,
				scope,
				err,
				"Rolling cluster update next action %s", updateState,
			),
		)

		return nil
	}

	return fmt.Errorf("Failed to trigger next action for rolling update of cluster %q: %w", cluster.Name, err)
}

// isSameRollingUpdateRun reports, whether the run observed before is still in
// the same phase. It is false after a cancel, even if a new run has started.
func isSameRollingUpdateRun(observed provisioning.Cluster, current provisioning.Cluster) bool {
	observedStatus := observed.UpdateStatus.InProgressStatus
	currentStatus := current.UpdateStatus.InProgressStatus

	return observedStatus.InProgress == currentStatus.InProgress && observedStatus.LastUpdated.Equal(currentStatus.LastUpdated)
}

// rollingUpdateFailureText returns the message of the error followed by its
// hint. The run ends in the background, so no response reports the hint.
func rollingUpdateFailureText(err error) string {
	message := domain.UserMessage(err)

	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Hint() == "" {
		return message
	}

	return strings.TrimRight(message, ". \n") + ". " + domainErr.Hint()
}

// recordRollingUpdateFailure ends the run with the given terminal error, so the
// cluster reports it and the control loop stops driving the run. It drops the
// error, if the run was canceled in the meantime.
func (s *clusterService) recordRollingUpdateFailure(ctx context.Context, cluster provisioning.Cluster, runErr error) error {
	canceled := false
	updateErr := transaction.Do(ctx, func(ctx context.Context) error {
		currentCluster, err := s.repo.GetByName(ctx, cluster.Name)
		if err != nil {
			return fmt.Errorf("Failed to get cluster %q: %w", cluster.Name, err)
		}

		canceled = !isSameRollingUpdateRun(cluster, *currentCluster)
		if canceled {
			return nil
		}

		currentCluster.UpdateStatus.InProgressStatus.InProgress = api.ClusterUpdateInProgressError
		currentCluster.UpdateStatus.InProgressStatus.Error = rollingUpdateFailureText(runErr)
		currentCluster.UpdateStatus.InProgressStatus.LastUpdated = s.now()

		err = s.repo.Update(ctx, *currentCluster)
		if err != nil {
			return fmt.Errorf("Failed to update cluster %q: %w", cluster.Name, err)
		}

		return nil
	})
	if canceled {
		slog.InfoContext(ctx, "Rolling update of cluster was canceled, dropping its error", slog.String("cluster", cluster.Name), logger.Err(runErr))
		return nil
	}

	// The caller can log the joined errors of all clusters at info level. Log
	// the terminal error here, so it is reported as error.
	slog.ErrorContext(ctx, "Rolling update of cluster failed", slog.String("cluster", cluster.Name), logger.Err(runErr))

	if updateErr != nil {
		return errors.Join(runErr, updateErr)
	}

	return runErr
}

func (s *clusterService) updateInProgressStatus(ctx context.Context, clusterName string, inProgressStatus api.ClusterUpdateInProgressStatus) error {
	return transaction.Do(ctx, func(ctx context.Context) error {
		inProgressStatus.LastUpdated = s.now()

		updateCluster, err := s.repo.GetByName(ctx, clusterName)
		if err != nil {
			return fmt.Errorf("Failed to get cluster %q: %w", clusterName, err)
		}

		updateCluster.UpdateStatus.InProgressStatus = inProgressStatus

		err = s.repo.Update(ctx, *updateCluster)
		if err != nil {
			return fmt.Errorf("Failed to update cluster %q: %w", clusterName, err)
		}

		return nil
	})
}

func (s *clusterService) AbortClusterOperation(ctx context.Context, name string) error {
	// In one transaction, so the control loop never sees a run, whose servers have
	// already lost their records.
	err := transaction.Do(ctx, func(ctx context.Context) error {
		err := s.serverSvc.EndUpdateRunByCluster(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to end the update run for cluster %q: %w", name, err)
		}

		cluster, err := s.repo.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get cluster %q: %w", name, err)
		}

		cluster.UpdateStatus.InProgressStatus = api.ClusterUpdateInProgressStatus{
			LastUpdated: s.now(),
		}

		err = s.repo.Update(ctx, *cluster)
		if err != nil {
			return fmt.Errorf("Failed to update cluster %q: %w", name, err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	s.clusterUpdateProgress.reset(name)

	return nil
}

// findVLANTags returns a reference to the VLAN tags of the interface or bond
// called name, or nil if neither exists. Interfaces take precedence over bonds.
func findVLANTags(networkConfig *incusosapi.SystemNetworkConfig, name string) *[]int {
	for i, iface := range networkConfig.Interfaces {
		if iface.Name == name {
			return &networkConfig.Interfaces[i].VLANTags
		}
	}

	for i, bond := range networkConfig.Bonds {
		if bond.Name == name {
			return &networkConfig.Bonds[i].VLANTags
		}
	}

	return nil
}

func (s *clusterService) AddServerSystemNetworkVLANTags(ctx context.Context, clusterName string, interfaceName string, vlanTags []int) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("Add VLAN tags to interface %q on cluster members for %q failed: %w", interfaceName, clusterName, err)
		}
	}()

	servers, err := s.prepareBulkUpdate(ctx, clusterName)
	if err != nil {
		return err
	}

	// Ensure the interface is present on all of the servers and prepare
	// the updated interface config.
	currentNetworkConfig := make(map[string]*incusosapi.SystemNetworkConfig, len(servers))
	for _, server := range servers {
		if server.OSData.Network.Config == nil {
			return domain.NewValidationErrf("Server %q (%s) does not have any network config", server.Name, server.GetConnectionURL())
		}

		vlanTagsRef := findVLANTags(server.OSData.Network.Config, interfaceName)
		if vlanTagsRef == nil {
			return domain.NewValidationErrf("Server %q (%s) does not have interface or bond %q", server.Name, server.GetConnectionURL(), interfaceName)
		}

		networkConfig := &incusosapi.SystemNetworkConfig{}
		// Ignore the error, DeepCopy would fail, if source or dest are nil
		// which is ensured already before.
		_ = structs.DeepCopy(server.OSData.Network.Config, networkConfig)

		currentNetworkConfig[server.Name] = networkConfig

		// Append vlan tag if not yet present.
		for _, vlanTag := range vlanTags {
			if slices.Contains(*vlanTagsRef, vlanTag) {
				continue
			}

			*vlanTagsRef = append(*vlanTagsRef, vlanTag)
		}
	}

	// Perform change on all servers.
	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	for _, server := range servers {
		err = s.client.UpdateNetworkConfig(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to update network configuration for server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		reverter.Add(func() {
			server.OSData.Network.Config = currentNetworkConfig[server.Name]
			revertErr := s.client.UpdateNetworkConfig(revertCtx, server)
			if revertErr != nil {
				slog.ErrorContext(revertCtx, "Failed to revert previously updated network configuration", logger.Err(revertErr), slog.String("server", server.Name), slog.String("connection_url", server.ConnectionURL), slog.Any("vlan_tags", vlanTags), slog.Any("root_cause", err))
			}
		})
	}

	reverter.Success()

	return nil
}

func (s *clusterService) RemoveServerSystemNetworkVLANTags(ctx context.Context, clusterName string, interfaceName string, vlanTags []int) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("Remove VLAN tags from interface %q on cluster members for %q failed: %w", interfaceName, clusterName, err)
		}
	}()

	servers, err := s.prepareBulkUpdate(ctx, clusterName)
	if err != nil {
		return err
	}

	// Ensure the interface is present on all of the servers and prepare
	// the updated interface config.
	currentNetworkConfig := make(map[string]*incusosapi.SystemNetworkConfig, len(servers))
	for _, server := range servers {
		if server.OSData.Network.Config == nil {
			return domain.NewValidationErrf("Server %q (%s) does not have any network config", server.Name, server.GetConnectionURL())
		}

		vlanTagsRef := findVLANTags(server.OSData.Network.Config, interfaceName)
		if vlanTagsRef == nil {
			return domain.NewValidationErrf("Server %q (%s) does not have interface or bond %q", server.Name, server.GetConnectionURL(), interfaceName)
		}

		networkConfig := &incusosapi.SystemNetworkConfig{}
		// Ignore the error, DeepCopy would fail, if source or dest are nil
		// which is ensured already before.
		_ = structs.DeepCopy(server.OSData.Network.Config, networkConfig)

		currentNetworkConfig[server.Name] = networkConfig

		// Remove vlan tag if present.
		*vlanTagsRef = slices.DeleteFunc(*vlanTagsRef, func(vlanTag int) bool {
			return slices.Contains(vlanTags, vlanTag)
		})
	}

	// Perform change on all servers.
	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	for _, server := range servers {
		err = s.client.UpdateNetworkConfig(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to update network configuration for server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		reverter.Add(func() {
			server.OSData.Network.Config = currentNetworkConfig[server.Name]
			revertErr := s.client.UpdateNetworkConfig(revertCtx, server)
			if revertErr != nil {
				slog.ErrorContext(revertCtx, "Failed to revert previously updated network configuration", logger.Err(revertErr), slog.String("server", server.Name), slog.String("connection_url", server.ConnectionURL), slog.Any("vlan_tags", vlanTags), slog.Any("root_cause", err))
			}
		})
	}

	reverter.Success()

	return nil
}

func (s *clusterService) UpdateSystemLogging(ctx context.Context, clusterName string, loggingConfig provisioning.ServerSystemLogging) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("Update logging for cluster members for %q failed: %w", clusterName, err)
		}
	}()

	servers, err := s.prepareBulkUpdate(ctx, clusterName)
	if err != nil {
		return err
	}

	// Perform change on all servers.
	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	for _, server := range servers {
		var currentLoggingConfig provisioning.ServerSystemLogging
		currentLoggingConfig, err = s.serverSvc.GetSystemLogging(ctx, server.Name)
		if err != nil {
			return fmt.Errorf("Failed to get current logging config from server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		err = s.serverSvc.UpdateSystemLogging(ctx, server.Name, loggingConfig)
		if err != nil {
			return fmt.Errorf("Failed to update logging config on server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		reverter.Add(func() {
			revertErr := s.serverSvc.UpdateSystemLogging(revertCtx, server.Name, currentLoggingConfig)
			if revertErr != nil {
				slog.ErrorContext(revertCtx, "Failed to revert previously updated logging config", logger.Err(revertErr), slog.String("server", server.Name), slog.String("connection_url", server.GetConnectionURL()), slog.Any("logging_config", currentLoggingConfig), slog.Any("root_cause", err))
			}
		})
	}

	reverter.Success()

	return nil
}

func (s *clusterService) UpdateSystemKernel(ctx context.Context, clusterName string, kernelConfig provisioning.ServerSystemKernel) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("Update kernel for cluster members for %q failed: %w", clusterName, err)
		}
	}()

	servers, err := s.prepareBulkUpdate(ctx, clusterName)
	if err != nil {
		return err
	}

	// Perform change on all servers.
	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	for _, server := range servers {
		var currentKernelConfig provisioning.ServerSystemKernel
		currentKernelConfig, err = s.serverSvc.GetSystemKernel(ctx, server.Name)
		if err != nil {
			return fmt.Errorf("Failed to get current kernel config from server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		err = s.serverSvc.UpdateSystemKernel(ctx, server.Name, kernelConfig)
		if err != nil {
			return fmt.Errorf("Failed to update kernel config on server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		reverter.Add(func() {
			revertErr := s.serverSvc.UpdateSystemKernel(revertCtx, server.Name, currentKernelConfig)
			if revertErr != nil {
				slog.ErrorContext(revertCtx, "Failed to revert previously updated kernel config", logger.Err(revertErr), slog.String("server", server.Name), slog.String("connection_url", server.GetConnectionURL()), slog.Any("kernel_config", currentKernelConfig), slog.Any("root_cause", err))
			}
		})
	}

	reverter.Success()

	return nil
}

func (s *clusterService) AddApplication(ctx context.Context, clusterName string, applicationName string) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("Add application to cluster members for %q failed: %w", clusterName, err)
		}
	}()

	servers, err := s.prepareBulkUpdate(ctx, clusterName)
	if err != nil {
		return err
	}

	for _, server := range servers {
		err = s.serverSvc.AddApplication(ctx, server.Name, applicationName)
		if err != nil {
			return fmt.Errorf("Failed to add application on server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}
	}

	return nil
}

func (s *clusterService) AddStorageTargetISCSI(ctx context.Context, clusterName string, target incusosapi.ServiceISCSITarget) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("Add iscsi storage target to cluster members for %q failed: %w", clusterName, err)
		}
	}()

	servers, err := s.prepareBulkUpdate(ctx, clusterName)
	if err != nil {
		return err
	}

	// Ensure the service is enabled and target is not yet present on all servers.
	iscsiConfigs := make(map[string]incusosapi.ServiceISCSI, len(servers))
	for _, server := range servers {
		var iscsiConfig incusosapi.ServiceISCSI
		iscsiConfig, err = s.client.GetOSServiceISCSI(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get iscsi service config from server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		if slices.Contains(iscsiConfig.Config.Targets, target) {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Service iscsi target %q (%s:%d) already defined on server %q (%s)", target.Target, target.Address, target.Port, server.Name, server.GetConnectionURL())
		}

		iscsiConfigs[server.Name] = iscsiConfig
	}

	// Perform change on all servers.
	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	for _, server := range servers {
		currentISCSIConfig := iscsiConfigs[server.Name]

		updatedISCSIConfig := incusosapi.ServiceISCSI{
			Config: incusosapi.ServiceISCSIConfig{
				Enabled: true,
				Targets: append(currentISCSIConfig.Config.Targets, target),
			},
		}

		err = s.client.UpdateOSService(ctx, server, "iscsi", updatedISCSIConfig)
		if err != nil {
			return fmt.Errorf("Failed to update iscsi service config on server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		reverter.Add(func() {
			revertErr := s.client.UpdateOSService(revertCtx, server, "iscsi", currentISCSIConfig)
			if revertErr != nil {
				slog.ErrorContext(revertCtx, "Failed to revert previously updated iscsi service config", logger.Err(revertErr), slog.String("server", server.Name), slog.String("connection_url", server.GetConnectionURL()), slog.Any("target", target), slog.Any("service_config", currentISCSIConfig), slog.Any("root_cause", err))
			}
		})
	}

	reverter.Success()

	return nil
}

func (s *clusterService) RemoveStorageTargetISCSI(ctx context.Context, clusterName string, target incusosapi.ServiceISCSITarget) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("Remove iscsi storage target from cluster members for %q failed: %w", clusterName, err)
		}
	}()

	servers, err := s.prepareBulkUpdate(ctx, clusterName)
	if err != nil {
		return err
	}

	// Ensure the service is enabled and target is present on all servers.
	iscsiConfigs := make(map[string]incusosapi.ServiceISCSI, len(servers))
	for _, server := range servers {
		var iscsiConfig incusosapi.ServiceISCSI
		iscsiConfig, err = s.client.GetOSServiceISCSI(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get iscsi service config from server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		if !slices.Contains(iscsiConfig.Config.Targets, target) {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Service iscsi target %q (%s:%d) does not exist on server %q (%s)", target.Target, target.Address, target.Port, server.Name, server.GetConnectionURL())
		}

		iscsiConfigs[server.Name] = iscsiConfig
	}

	// Perform change on all servers.
	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	for _, server := range servers {
		currentISCSIConfig := iscsiConfigs[server.Name]

		updatedISCSIConfig := incusosapi.ServiceISCSI{
			Config: incusosapi.ServiceISCSIConfig{
				Enabled: true,
				Targets: slices.DeleteFunc(currentISCSIConfig.Config.Targets, func(t incusosapi.ServiceISCSITarget) bool {
					return t == target
				}),
			},
		}

		err = s.client.UpdateOSService(ctx, server, "iscsi", updatedISCSIConfig)
		if err != nil {
			return fmt.Errorf("Failed to update iscsi service config on server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		reverter.Add(func() {
			revertErr := s.client.UpdateOSService(revertCtx, server, "iscsi", currentISCSIConfig)
			if revertErr != nil {
				slog.ErrorContext(revertCtx, "Failed to revert previously updated iscsi service config", logger.Err(revertErr), slog.String("server", server.Name), slog.String("connection_url", server.GetConnectionURL()), slog.Any("target", target), slog.Any("service_config", currentISCSIConfig), slog.Any("root_cause", err))
			}
		})
	}

	reverter.Success()

	return nil
}

func (s *clusterService) AddStorageTargetMultipath(ctx context.Context, clusterName string, target string) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("Add multipath storage target to cluster members for %q failed: %w", clusterName, err)
		}
	}()

	servers, err := s.prepareBulkUpdate(ctx, clusterName)
	if err != nil {
		return err
	}

	// Ensure the service is enabled and target is not yet present on all servers.
	multipathConfigs := make(map[string]incusosapi.ServiceMultipath, len(servers))
	for _, server := range servers {
		var multipathConfig incusosapi.ServiceMultipath
		multipathConfig, err = s.client.GetOSServiceMultipath(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get multipath service config from server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		if slices.Contains(multipathConfig.Config.WWNs, target) {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Service multipath target %q already defined on server %q (%s)", target, server.Name, server.GetConnectionURL())
		}

		multipathConfigs[server.Name] = multipathConfig
	}

	// Perform change on all servers.
	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	for _, server := range servers {
		currentMultipathConfig := multipathConfigs[server.Name]

		updatedMultipathConfig := incusosapi.ServiceMultipath{
			Config: incusosapi.ServiceMultipathConfig{
				Enabled: true,
				WWNs:    append(currentMultipathConfig.Config.WWNs, target),
			},
		}

		err = s.client.UpdateOSService(ctx, server, "multipath", updatedMultipathConfig)
		if err != nil {
			return fmt.Errorf("Failed to update multipath service config on server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		reverter.Add(func() {
			revertErr := s.client.UpdateOSService(revertCtx, server, "multipath", currentMultipathConfig)
			if revertErr != nil {
				slog.ErrorContext(revertCtx, "Failed to revert previously updated multipath service config", logger.Err(revertErr), slog.String("server", server.Name), slog.String("connection_url", server.GetConnectionURL()), slog.Any("target", target), slog.Any("service_config", currentMultipathConfig), slog.Any("root_cause", err))
			}
		})
	}

	reverter.Success()

	return nil
}

func (s *clusterService) RemoveStorageTargetMultipath(ctx context.Context, clusterName string, target string) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("Remove multipath storage target from cluster members for %q failed: %w", clusterName, err)
		}
	}()

	servers, err := s.prepareBulkUpdate(ctx, clusterName)
	if err != nil {
		return err
	}

	// Ensure the service is enabled and target is present on all servers.
	multipathConfigs := make(map[string]incusosapi.ServiceMultipath, len(servers))
	for _, server := range servers {
		var multipathConfig incusosapi.ServiceMultipath
		multipathConfig, err = s.client.GetOSServiceMultipath(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get multipath service config from server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		if !slices.Contains(multipathConfig.Config.WWNs, target) {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Service multipath target %q does not exist on server %q (%s)", target, server.Name, server.GetConnectionURL())
		}

		multipathConfigs[server.Name] = multipathConfig
	}

	// Perform change on all servers.
	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	for _, server := range servers {
		currentMultipathConfig := multipathConfigs[server.Name]

		updatedMultipathConfig := incusosapi.ServiceMultipath{
			Config: incusosapi.ServiceMultipathConfig{
				Enabled: true,
				WWNs: slices.DeleteFunc(currentMultipathConfig.Config.WWNs, func(t string) bool {
					return t == target
				}),
			},
		}

		err = s.client.UpdateOSService(ctx, server, "multipath", updatedMultipathConfig)
		if err != nil {
			return fmt.Errorf("Failed to update multipath service config on server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		reverter.Add(func() {
			revertErr := s.client.UpdateOSService(revertCtx, server, "multipath", currentMultipathConfig)
			if revertErr != nil {
				slog.ErrorContext(revertCtx, "Failed to revert previously updated multipath service config", logger.Err(revertErr), slog.String("server", server.Name), slog.String("connection_url", server.GetConnectionURL()), slog.Any("target", target), slog.Any("service_config", currentMultipathConfig), slog.Any("root_cause", err))
			}
		})
	}

	reverter.Success()

	return nil
}

func (s *clusterService) AddStorageTargetNVME(ctx context.Context, clusterName string, target incusosapi.ServiceNVMETarget) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("Add nvme storage target to cluster members for %q failed: %w", clusterName, err)
		}
	}()

	servers, err := s.prepareBulkUpdate(ctx, clusterName)
	if err != nil {
		return err
	}

	// Ensure the service is enabled and target is not yet present on all servers.
	nvmeConfigs := make(map[string]incusosapi.ServiceNVME, len(servers))
	for _, server := range servers {
		var nvmeConfig incusosapi.ServiceNVME
		nvmeConfig, err = s.client.GetOSServiceNVME(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get nvme service config from server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		if slices.Contains(nvmeConfig.Config.Targets, target) {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Service nvme transport %q (%s:%d) already defined on server %q (%s)", target.Transport, target.Address, target.Port, server.Name, server.GetConnectionURL())
		}

		nvmeConfigs[server.Name] = nvmeConfig
	}

	// Perform change on all servers.
	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	for _, server := range servers {
		currentNVMEConfig := nvmeConfigs[server.Name]

		updatedNVMEConfig := incusosapi.ServiceNVME{
			Config: incusosapi.ServiceNVMEConfig{
				Enabled: true,
				Targets: append(currentNVMEConfig.Config.Targets, target),
			},
		}

		err = s.client.UpdateOSService(ctx, server, "nvme", updatedNVMEConfig)
		if err != nil {
			return fmt.Errorf("Failed to update nvme service config on server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		reverter.Add(func() {
			revertErr := s.client.UpdateOSService(revertCtx, server, "nvme", currentNVMEConfig)
			if revertErr != nil {
				slog.ErrorContext(revertCtx, "Failed to revert previously updated nvme service config", logger.Err(revertErr), slog.String("server", server.Name), slog.String("connection_url", server.GetConnectionURL()), slog.Any("target", target), slog.Any("service_config", currentNVMEConfig), slog.Any("root_cause", err))
			}
		})
	}

	reverter.Success()

	return nil
}

func (s *clusterService) RemoveStorageTargetNVME(ctx context.Context, clusterName string, target incusosapi.ServiceNVMETarget) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("Remove nvme storage target from cluster members for %q failed: %w", clusterName, err)
		}
	}()

	servers, err := s.prepareBulkUpdate(ctx, clusterName)
	if err != nil {
		return err
	}

	// Ensure the service is enabled and target is present on all servers.
	nvmeConfigs := make(map[string]incusosapi.ServiceNVME, len(servers))
	for _, server := range servers {
		var nvmeConfig incusosapi.ServiceNVME
		nvmeConfig, err = s.client.GetOSServiceNVME(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get nvme service config from server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		if !slices.Contains(nvmeConfig.Config.Targets, target) {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Service nvme transport %q (%s:%d) does not exist on server %q (%s)", target.Transport, target.Address, target.Port, server.Name, server.GetConnectionURL())
		}

		nvmeConfigs[server.Name] = nvmeConfig
	}

	// Perform change on all servers.
	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	for _, server := range servers {
		currentNVMEConfig := nvmeConfigs[server.Name]

		updatedNVMEConfig := incusosapi.ServiceNVME{
			Config: incusosapi.ServiceNVMEConfig{
				Enabled: true,
				Targets: slices.DeleteFunc(currentNVMEConfig.Config.Targets, func(t incusosapi.ServiceNVMETarget) bool {
					return t == target
				}),
			},
		}

		err = s.client.UpdateOSService(ctx, server, "nvme", updatedNVMEConfig)
		if err != nil {
			return fmt.Errorf("Failed to update nvme service config on server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		reverter.Add(func() {
			revertErr := s.client.UpdateOSService(revertCtx, server, "nvme", currentNVMEConfig)
			if revertErr != nil {
				slog.ErrorContext(revertCtx, "Failed to revert previously updated nvme service config", logger.Err(revertErr), slog.String("server", server.Name), slog.String("connection_url", server.GetConnectionURL()), slog.Any("target", target), slog.Any("service_config", currentNVMEConfig), slog.Any("root_cause", err))
			}
		})
	}

	reverter.Success()

	return nil
}

func (s *clusterService) UpdateLVMConfig(ctx context.Context, clusterName string, lvmConfig provisioning.ClusterBulkUpdateLVMConfig) (err error) {
	// The rollbacks run before this deferred function, so it sees all their errors.
	var revertErrs []error

	defer func() {
		if err == nil {
			return
		}

		if len(revertErrs) > 0 {
			err = domain.NewErrorf(domain.ErrTerminal, "", "Failed to revert the lvm service config of cluster %q, the cluster members can differ in skip_discards", clusterName).
				WithHintf("Check skip_discards on all members of cluster %q and run the cluster bulk action update_lvm_config again.", clusterName).
				WithCause(errors.Join(append([]error{err}, revertErrs...)...))
		}

		err = fmt.Errorf("Update lvm service config of cluster members for %q failed: %w", clusterName, err)
	}()

	if lvmConfig.SkipDiscards == nil {
		return domain.NewValidationErrf(`Missing "skip_discards" in lvm service config`)
	}

	skipDiscards := *lvmConfig.SkipDiscards

	servers, err := s.prepareBulkUpdate(ctx, clusterName)
	if err != nil {
		return err
	}

	lvmConfigs := make(map[string]incusosapi.ServiceLVM, len(servers))
	for _, server := range servers {
		var currentLVMConfig incusosapi.ServiceLVM
		currentLVMConfig, err = s.client.GetOSServiceLVM(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get lvm service config from server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		if !currentLVMConfig.Config.Enabled {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Service lvm is not enabled on server %q (%s)", server.Name, server.GetConnectionURL())
		}

		lvmConfigs[server.Name] = currentLVMConfig
	}

	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	for _, server := range servers {
		currentLVMConfig := lvmConfigs[server.Name]
		if currentLVMConfig.Config.SkipDiscards == skipDiscards {
			continue
		}

		// Change only skip_discards. IncusOS restarts the LVM service if other settings change.
		updatedLVMConfig := incusosapi.ServiceLVM{
			Config: currentLVMConfig.Config,
		}

		updatedLVMConfig.Config.SkipDiscards = skipDiscards

		err = s.client.UpdateOSService(ctx, server, "lvm", updatedLVMConfig)
		if err != nil {
			return fmt.Errorf("Failed to update lvm service config on server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		previousSkipDiscards := currentLVMConfig.Config.SkipDiscards
		reverter.Add(func() {
			revertErr := s.revertLVMSkipDiscards(revertCtx, server, previousSkipDiscards)
			if revertErr != nil {
				revertErrs = append(revertErrs, fmt.Errorf("Failed to revert lvm service config on server %q (%s): %w", server.Name, server.GetConnectionURL(), revertErr))
				slog.ErrorContext(revertCtx, "Failed to revert previously updated lvm service config", logger.Err(revertErr), slog.String("server", server.Name), slog.String("connection_url", server.GetConnectionURL()), slog.Bool("skip_discards", previousSkipDiscards), slog.Any("root_cause", err))
			}
		})

		// Older IncusOS versions ignore unknown settings. Read the config back.
		// This detects servers that do not support skip_discards.
		var appliedLVMConfig incusosapi.ServiceLVM
		appliedLVMConfig, err = s.client.GetOSServiceLVM(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get lvm service config from server %q (%s): %w", server.Name, server.GetConnectionURL(), err)
		}

		if appliedLVMConfig.Config.SkipDiscards != skipDiscards {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", `Server %q (%s) did not apply "skip_discards". Its IncusOS version does not support it`, server.Name, server.GetConnectionURL())
		}
	}

	reverter.Success()

	return nil
}

func (s *clusterService) revertLVMSkipDiscards(ctx context.Context, server provisioning.Server, skipDiscards bool) error {
	// Read the config again. Other settings can have changed since the update.
	// Writing back an old copy changes them, and IncusOS restarts the LVM service.
	lvmConfig, err := s.client.GetOSServiceLVM(ctx, server)
	if err != nil {
		return fmt.Errorf("Failed to get lvm service config: %w", err)
	}

	lvmConfig.Config.SkipDiscards = skipDiscards

	return s.client.UpdateOSService(ctx, server, "lvm", incusosapi.ServiceLVM{Config: lvmConfig.Config})
}

func (s *clusterService) prepareBulkUpdate(ctx context.Context, clusterName string) (provisioning.Servers, error) {
	cluster, err := s.GetByName(ctx, clusterName)
	if err != nil {
		return nil, fmt.Errorf("Failed to get cluster %q: %w", clusterName, err)
	}

	if cluster.Status != api.ClusterStatusReady {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster %q is not ready", clusterName)
	}

	// Update the current server states in the DB, serves as a connection test at the same time.
	err = s.serverSvc.PollServers(ctx, provisioning.ServerFilter{
		Cluster: new(clusterName),
	}, true)
	if err != nil {
		return nil, fmt.Errorf("Polling of cluster members failed: %w", err)
	}

	servers, err := s.serverSvc.GetAllWithFilter(ctx, provisioning.ServerFilter{
		Cluster: new(clusterName),
	})
	if err != nil {
		return nil, fmt.Errorf("Failed to get server names for cluster %q: %w", clusterName, err)
	}

	if len(servers) == 0 {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster %q does not have any servers", clusterName)
	}

	// Ensure all servers are in ready state and online.
	for _, server := range servers {
		isReady := server.Status == api.ServerStatusReady &&
			server.StatusDetail == api.ServerStatusDetailNone &&
			server.VersionData.InMaintenance != nil &&
			*server.VersionData.InMaintenance == api.NotInMaintenance
		if !isReady {
			return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q (%s) is not ready (status: %q, status detail: %q, maintenance: %q)", server.Name, server.GetConnectionURL(), server.Status, server.StatusDetail, server.VersionData.InMaintenance.String())
		}
	}

	return servers, nil
}

func (s *clusterService) StartLifecycleEventsMonitor(ctx context.Context) error {
	clusters, err := s.GetAll(ctx)
	if err != nil {
		return fmt.Errorf("Failed to initially load clusters for lifecycle events monitor: %w", err)
	}

	lifecycleMonitors := make(map[string]context.CancelFunc, len(clusters))
	lifecycleMonitorsMu := sync.Mutex{}

	lifecycleMonitorsMu.Lock()
	defer lifecycleMonitorsMu.Unlock()

	for _, cluster := range clusters {
		cancel, err := s.startLifecycleEventHandler(ctx, cluster.Name)
		if err != nil {
			slog.ErrorContext(ctx, "Failed to start lifecycle monitor", slog.String("cluster", cluster.Name), logger.Err(err))
			continue
		}

		lifecycleMonitors[cluster.Name] = cancel
	}

	listenerKey := uuid.NewString()

	lifecycle.ClusterUpdateSignal.AddListener(func(signalCtx context.Context, cum lifecycle.ClusterUpdateMessage) {
		lifecycleMonitorsMu.Lock()
		defer lifecycleMonitorsMu.Unlock()

		switch cum.Operation {
		case lifecycle.ClusterUpdateOperationCreate:
			// Use the monitor context, not the signal context. The handler must stop when the monitor stops.
			cancel, err := s.startLifecycleEventHandler(ctx, cum.Name)
			if err != nil {
				slog.ErrorContext(signalCtx, "Failed to start lifecycle monitor", slog.String("cluster", cum.Name), logger.Err(err))
				return
			}

			lifecycleMonitors[cum.Name] = cancel

		case lifecycle.ClusterUpdateOperationDelete:
			cancel, ok := lifecycleMonitors[cum.Name]
			if !ok {
				return
			}

			cancel()
			delete(lifecycleMonitors, cum.Name)

		case lifecycle.ClusterUpdateOperationRename:
			// The handler uses the cluster name for the endpoint lookup and the
			// inventory resync, so it is restarted under the new name.
			cancel, ok := lifecycleMonitors[cum.OldName]
			if ok {
				cancel()
				delete(lifecycleMonitors, cum.OldName)
			}

			cancel, err := s.startLifecycleEventHandler(ctx, cum.Name)
			if err != nil {
				slog.ErrorContext(signalCtx, "Failed to start lifecycle monitor", slog.String("cluster", cum.Name), logger.Err(err))
				return
			}

			lifecycleMonitors[cum.Name] = cancel
		}
	}, listenerKey)

	// The task starts again on leadership changes, which must not add another listener.
	go func() {
		<-ctx.Done()
		lifecycle.ClusterUpdateSignal.RemoveListener(listenerKey)
	}()

	return nil
}

func (s *clusterService) startLifecycleEventHandler(ctx context.Context, clusterName string) (context.CancelFunc, error) {
	endpoint, err := s.GetEndpoint(ctx, clusterName)
	if err != nil {
		return nil, fmt.Errorf("Failed to get cluster endpoint for lifecycle event handler: %w", err)
	}

	ctx, cancel := context.WithCancel(ctx)

	go func() {
		for {
			var events chan domain.LifecycleEvent
			var errChan chan error
			var err error

			scope := api.WarningScope{
				Scope:      "lifecycle_event_handler",
				EntityType: "cluster",
				Entity:     clusterName,
			}

		retry:
			for backoff := range exponentialBackoff(s.lifecycleEventHandlerBackoffStart, s.lifecycleEventHandlerBackoffLimit) {
				events, errChan, err = s.client.SubscribeLifecycleEvents(ctx, endpoint)
				if err == nil {
					s.warning.RemoveStale(ctx, scope, nil)
					// Event stream re-established, break retry loop and start processing.
					break
				}

				s.warning.Emit(
					ctx,
					warning.NewWarningFromError(
						api.WarningTypeUnreachable,
						scope,
						err,
						"Failed to re-establish event stream",
					),
				)

				select {
				case <-time.After(backoff):
					continue retry

				case <-ctx.Done():
					return
				}
			}

		process:
			for {
				select {
				case event := <-events:
					slog.InfoContext(ctx, "Lifecycle event", slog.String("event", event.LifecycleEventAction), slog.String("cluster", clusterName), slog.Any("action", event.Operation), slog.Any("resource_type", event.ResourceType), slog.String("source", event.Source.String()))

					inventorySyncer, ok := s.inventorySyncers[event.ResourceType]
					if !ok {
						slog.WarnContext(ctx, "No inventory syncer available for the resource type", slog.String("cluster", clusterName), slog.String("action", string(event.Operation)), slog.Any("resource_type", event.ResourceType), slog.String("source", event.Source.String()))
						continue
					}

					scope := api.WarningScope{
						Scope:      "life_cycle_inventory_resync",
						EntityType: "cluster",
						Entity:     clusterName,
					}

					err := inventorySyncer.ResyncByName(ctx, clusterName, event)
					if err != nil {
						s.warning.Emit(
							ctx,
							warning.NewWarningFromError(
								api.WarningTypeClusterInventoryResyncFailed,
								scope,
								err,
								"Failed to resync %q", string(event.ResourceType),
							),
						)
					} else {
						s.warning.RemoveStale(ctx, scope, nil)
					}

				case err := <-errChan:
					if err != nil {
						slog.WarnContext(ctx, "Lifecycle events subscription ended", logger.Err(err))
					}

					break process

				case <-ctx.Done():
					return
				}
			}
		}
	}()

	return cancel, nil
}

func exponentialBackoff(start time.Duration, limit time.Duration) iter.Seq[time.Duration] {
	return func(yield func(time.Duration) bool) {
		for {
			if !yield(start) {
				return
			}

			start = min(start*2, limit)
		}
	}
}

func (s *clusterService) UpdateCertificate(ctx context.Context, name string, certificatePEM string, keyPEM string) error {
	_, err := tls.X509KeyPair([]byte(certificatePEM), []byte(keyPEM))
	if err != nil {
		return domain.NewValidationErrf("Failed to validate key pair: %v", err)
	}

	endpoint, err := s.GetEndpoint(ctx, name)
	if err != nil {
		return fmt.Errorf("Failed to get cluster endpoint for certificate update: %w", err)
	}

	err = s.client.UpdateClusterCertificate(ctx, endpoint, certificatePEM, keyPEM)
	if err != nil {
		return fmt.Errorf("Failed to update cluster certificate: %w", err)
	}

	return transaction.Do(ctx, func(ctx context.Context) error {
		cluster, err := s.repo.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get cluster for certificate update: %w", err)
		}

		cluster.Certificate = &certificatePEM

		err = s.repo.Update(ctx, *cluster)
		if err != nil {
			return fmt.Errorf("Failed to persist updated cluster certificate: %w", err)
		}

		return nil
	})
}

func (s *clusterService) GetEndpoint(ctx context.Context, name string) (provisioning.Endpoint, error) {
	servers, err := s.serverSvc.GetAllWithFilter(ctx, provisioning.ServerFilter{
		Cluster: &name,
	})
	if err != nil {
		return provisioning.ClusterEndpoint{}, err
	}

	return provisioning.ClusterEndpoint(servers), nil
}

func (s *clusterService) GetClusterArtifactAll(ctx context.Context, clusterName string) (provisioning.ClusterArtifacts, error) {
	if clusterName == "" {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster name cannot be empty")
	}

	return s.localartifact.GetClusterArtifactAll(ctx, clusterName)
}

func (s *clusterService) GetClusterArtifactAllNames(ctx context.Context, clusterName string) ([]string, error) {
	if clusterName == "" {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster name cannot be empty")
	}

	return s.localartifact.GetClusterArtifactAllNames(ctx, clusterName)
}

func (s *clusterService) GetClusterArtifactByName(ctx context.Context, clusterName string, artifactName string) (*provisioning.ClusterArtifact, error) {
	if clusterName == "" {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster name cannot be empty")
	}

	if artifactName == "" {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Cluster artifact name cannot be empty")
	}

	return s.localartifact.GetClusterArtifactByName(ctx, clusterName, artifactName)
}

func (s *clusterService) GetClusterArtifactFileByName(ctx context.Context, clusterName string, artifactName string, filename string) (*provisioning.ClusterArtifactFile, error) {
	if filename == "" {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Filename cannot be empty")
	}

	artifact, err := s.GetClusterArtifactByName(ctx, clusterName, artifactName)
	if err != nil {
		return nil, fmt.Errorf("Failed to get artifact %q for cluster %q: %w", artifactName, clusterName, err)
	}

	for _, file := range artifact.Files {
		if file.Name == filename {
			return &file, nil
		}
	}

	return nil, domain.NewErrorf(domain.ErrNotFound, "", "File %q not found in artifact %q for cluster %q", filename, artifactName, clusterName)
}

func (s *clusterService) GetClusterArtifactArchiveByName(ctx context.Context, clusterName string, artifactName string, archiveType provisioning.ClusterArtifactArchiveType) (_ io.ReadCloser, size int, _ error) {
	rc, size, err := s.localartifact.GetClusterArtifactArchiveByName(ctx, clusterName, artifactName, archiveType)
	if err != nil {
		return nil, 0, fmt.Errorf("Failed to get artifact %q for cluster %q: %w", artifactName, clusterName, err)
	}

	return rc, size, nil
}

// IncusOS does not write a timeout of 0. sanlock then uses these defaults.
const (
	sanlockDefaultIOTimeout       = 10
	sanlockDefaultWatchdogTimeout = 60
)

type lvmSettings struct {
	ioTimeout       int
	watchdogTimeout int
	skipDiscards    bool
}

func (l lvmSettings) String() string {
	return fmt.Sprintf("io_timeout %d, watchdog_timeout %d, skip_discards %t", l.ioTimeout, l.watchdogTimeout, l.skipDiscards)
}

// comparableLVMSettings returns the LVM settings that must match on all cluster
// members. It replaces a timeout of 0 with the sanlock default.
func comparableLVMSettings(lvmConfig incusosapi.ServiceLVMConfig) lvmSettings {
	settings := lvmSettings{
		ioTimeout:       lvmConfig.IOTimeout,
		watchdogTimeout: lvmConfig.WatchdogTimeout,
		skipDiscards:    lvmConfig.SkipDiscards,
	}

	if settings.ioTimeout == 0 {
		settings.ioTimeout = sanlockDefaultIOTimeout
	}

	if settings.watchdogTimeout == 0 {
		settings.watchdogTimeout = sanlockDefaultWatchdogTimeout
	}

	return settings
}

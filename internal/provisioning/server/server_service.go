package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net"
	"net/url"
	"slices"
	"strconv"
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
	incustls "github.com/lxc/incus/v7/shared/tls"
	"github.com/maniartech/signals"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/lifecycle"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/certificate"
	"github.com/FuturFusion/operations-center/internal/util/expropts"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/ptr"
	"github.com/FuturFusion/operations-center/internal/util/task"
	"github.com/FuturFusion/operations-center/internal/warning"
	"github.com/FuturFusion/operations-center/shared/api"
)

const rebootStatusUpdateGracePeriod = 30 * time.Second

type serverService struct {
	deployableApplications []string

	repo             provisioning.ServerRepo
	client           provisioning.ServerClientPort
	bmcServerClients map[api.BMCAPIType]provisioning.BMCServerClientPort
	scriptlet        provisioning.ServerScriptletPort
	biosProfile      provisioning.BIOSProfilePort
	tokenSvc         provisioning.TokenService
	clusterSvc       provisioning.ClusterService
	channelSvc       provisioning.ChannelService
	updateSvc        provisioning.UpdateService
	warning          provisioning.WarningServicePort

	seedImageProgress provisioning.SeedImageProgressPort

	secureBootMedia provisioning.SecureBootMediaPort

	// operationsCenterMember returns this cluster member, nil if not clustered.
	operationsCenterMember func(ctx context.Context) (*provisioning.OperationsCenterMember, error)
	// contactOperationsCenterMembers checks that the other cluster members except the named one can be reached.
	contactOperationsCenterMembers func(ctx context.Context, except string) error
	secureBootCertificate          provisioning.SecureBootCertificateSourcePort
	secureBootCatalog              provisioning.SecureBootCertificateCatalogPort
	// isMemberCertificate reports whether a certificate belongs to a cluster member of this Operations Center.
	isMemberCertificate func(certificatePEM string) bool
	// clustered reports whether this Operations Center is a cluster member.
	clustered func() bool

	deploymentControlLoopMu   sync.Mutex
	deploymentControlLoopRuns map[string]*deploymentRun

	meshTunnelMu       sync.Mutex
	meshTunnelInFlight map[string]struct{}

	registrationMu       sync.Mutex
	registrationInFlight map[string]struct{}

	mu                sync.Mutex
	serverCertificate tls.Certificate

	now                       func() time.Time
	initialConnectionDelay    time.Duration
	signalLifecycleEventDelay time.Duration

	selfUpdateSignal signals.Signal[provisioning.Server]

	rebootStatusUpdateGracePeriod time.Duration
	rollingUpdateStepRetryBackoff time.Duration

	background *task.Detached
}

var _ provisioning.ServerService = &serverService{}

type Option func(s *serverService)

// WithDeployableApplications sets the primary applications that a factory
// reset with a token seed accepts. The first one is the default, if the token
// seed lists no application.
func WithDeployableApplications(applications []string) Option {
	return func(s *serverService) {
		s.deployableApplications = applications
	}
}

// WithBackgroundTasks lets the tasks of the service run in background, so its owner can stop them.
func WithBackgroundTasks(tasks *task.Detached) Option {
	return func(s *serverService) {
		s.background = tasks
	}
}

func WithNow(nowFunc func() time.Time) Option {
	return func(s *serverService) {
		s.now = nowFunc
	}
}

// WithSignalLifecycleEventDelay sets the delay before the service signals a
// lifecycle event.
func WithSignalLifecycleEventDelay(delay time.Duration) Option {
	return func(s *serverService) {
		s.signalLifecycleEventDelay = delay
	}
}

func WithInitialConnectionDelay(delay time.Duration) Option {
	return func(s *serverService) {
		s.initialConnectionDelay = delay
	}
}

func WithWarningEmitter(warn provisioning.WarningServicePort) Option {
	return func(s *serverService) {
		s.warning = warn
	}
}

func WithRebootStatusUpdateGracePeriod(rebootStatusUpdateGracePeriod time.Duration) Option {
	return func(s *serverService) {
		s.rebootStatusUpdateGracePeriod = rebootStatusUpdateGracePeriod
	}
}

func WithRollingUpdateStepRetryBackoff(rollingUpdateStepRetryBackoff time.Duration) Option {
	return func(s *serverService) {
		s.rollingUpdateStepRetryBackoff = rollingUpdateStepRetryBackoff
	}
}

func WithBIOSProfilePort(biosProfile provisioning.BIOSProfilePort) Option {
	return func(s *serverService) {
		s.biosProfile = biosProfile
	}
}

func WithSeedImageProgressPort(seedImageProgress provisioning.SeedImageProgressPort) Option {
	return func(s *serverService) {
		s.seedImageProgress = seedImageProgress
	}
}

// WithOperationsCenterMember registers every cluster member of Operations Center as its own server.
func WithOperationsCenterMember(member func(ctx context.Context) (*provisioning.OperationsCenterMember, error)) Option {
	return func(s *serverService) {
		s.operationsCenterMember = member
	}
}

// WithOperationsCenterMembersContact refuses to take down a cluster member while contact fails to reach another member.
func WithOperationsCenterMembersContact(contact func(ctx context.Context, except string) error) Option {
	return func(s *serverService) {
		s.contactOperationsCenterMembers = contact
	}
}

// WithOperationsCenterMemberCertificates identifies the server records of this cluster's members by isMemberCertificate.
func WithOperationsCenterMemberCertificates(isMemberCertificate func(certificatePEM string) bool) Option {
	return func(s *serverService) {
		s.isMemberCertificate = isMemberCertificate
	}
}

// WithClustered tells the service whether this Operations Center is a cluster member.
func WithClustered(clustered func() bool) Option {
	return func(s *serverService) {
		s.clustered = clustered
	}
}

// WithSecureBootMediaPort enables the enrollment of the secure boot
// certificates from a generated enrollment media.
func WithSecureBootMediaPort(media provisioning.SecureBootMediaPort, source provisioning.SecureBootCertificateSourcePort, catalog provisioning.SecureBootCertificateCatalogPort) Option {
	return func(s *serverService) {
		s.secureBootMedia = media
		s.secureBootCertificate = source
		s.secureBootCatalog = catalog
	}
}

func AddBMCServerClient(bmcAPIType api.BMCAPIType, client provisioning.BMCServerClientPort) Option {
	return func(s *serverService) {
		s.bmcServerClients[bmcAPIType] = client
	}
}

func (s *serverService) UpdateServerCertificate(ctx context.Context, serverCertificate tls.Certificate) error {
	s.mu.Lock()
	s.serverCertificate = serverCertificate
	s.mu.Unlock()

	// The record of a cluster member holds the member's own certificate, which a change of the cluster certificate leaves as it is.
	if s.clustered != nil && s.clustered() {
		return nil
	}

	return s.SelfRegisterOperationsCenter(ctx)
}

// reconcileServerCertificate updates the server certificate in the provider
// config of the server, if the server still pins an outdated certificate.
// This covers servers, that were not reachable during the certificate update.
func (s *serverService) reconcileServerCertificate(ctx context.Context, server provisioning.Server) error {
	s.mu.Lock()
	serverCertificate := s.serverCertificate
	s.mu.Unlock()

	if len(serverCertificate.Certificate) == 0 {
		return nil
	}

	providerConfig, err := s.client.GetProviderConfig(ctx, server)
	if err != nil {
		return fmt.Errorf("Failed to get provider config: %w", err)
	}

	// IncusOS removes the pinned certificate, if it trusts Operations Center
	// through the system CA pool.
	pinnedCertificatePEM := providerConfig.Config.Config["server_certificate"]
	if pinnedCertificatePEM == "" {
		return nil
	}

	// A certificate, that can not be parsed, is replaced as well.
	pinnedCertificate, err := certificate.Decode([]byte(pinnedCertificatePEM))
	if err == nil && bytes.Equal(pinnedCertificate.Raw, serverCertificate.Certificate[0]) {
		return nil
	}

	var certificatePEM strings.Builder
	for _, der := range serverCertificate.Certificate {
		certificatePEM.WriteString(certificate.EncodeToPEM(der))
	}

	providerConfig.Config.Config["server_certificate"] = certificatePEM.String()

	err = s.client.UpdateProviderConfig(ctx, server, providerConfig)
	if err != nil {
		return fmt.Errorf("Failed to update provider config: %w", err)
	}

	return nil
}

func New(
	repo provisioning.ServerRepo,
	client provisioning.ServerClientPort,
	scriptlet provisioning.ServerScriptletPort,
	tokenSvc provisioning.TokenService,
	clusterSvc provisioning.ClusterService,
	channelSvc provisioning.ChannelService,
	updateSvc provisioning.UpdateService,
	serverCertificate tls.Certificate,
	opts ...Option,
) *serverService {
	serverSvc := &serverService{
		repo:             repo,
		client:           client,
		bmcServerClients: map[api.BMCAPIType]provisioning.BMCServerClientPort{},
		scriptlet:        scriptlet,
		tokenSvc:         tokenSvc,
		clusterSvc:       clusterSvc,
		channelSvc:       channelSvc,
		updateSvc:        updateSvc,
		warning:          provisioning.LogWarningService{},

		deployableApplications: domain.DeployablePrimaryApplications(),

		deploymentControlLoopRuns: map[string]*deploymentRun{},

		serverCertificate: serverCertificate,

		now:                       time.Now,
		initialConnectionDelay:    1 * time.Second,
		signalLifecycleEventDelay: provisioning.DefaultSignalLifecycleEventDelay,
		background:                task.NewDetached(),

		selfUpdateSignal: signals.New[provisioning.Server](),

		rebootStatusUpdateGracePeriod: rebootStatusUpdateGracePeriod,
		rollingUpdateStepRetryBackoff: config.ClusterRollingUpdateStepRetryBackoff,
	}

	for _, opt := range opts {
		opt(serverSvc)
	}

	return serverSvc
}

func (s *serverService) SetClusterService(clusterSvc provisioning.ClusterService) {
	s.clusterSvc = clusterSvc
}

// waitForBMCTask awaits a BMC task monitor, bounded, since a BMC, that keeps
// reporting a task as running, would otherwise be polled forever, which also
// holds the graceful shutdown up.
func waitForBMCTask(ctx context.Context, client provisioning.BMCServerClientPort, server provisioning.Server, taskMonitor *provisioning.BMCTaskMonitor) error {
	ctx, cancel := context.WithTimeout(ctx, config.BMCTaskWaitTimeout)
	defer cancel()

	return client.WaitForTask(ctx, server, taskMonitor)
}

// runInBackground runs fn in a new goroutine, tracked by s.background.
// fn gets a context without the cancellation and the DB transaction of ctx,
// which is canceled once the background tasks are stopped.
// Only the logging related values of ctx are kept.
func (s *serverService) runInBackground(ctx context.Context, fn func(ctx context.Context)) {
	s.background.GoDetached(ctx, fn)
}

func (s *serverService) PreRegister(ctx context.Context, newServer provisioning.Server) (provisioning.Server, error) {
	newServer.NormalizeIdentifiers()

	if newServer.Channel == "" {
		newServer.Channel = config.GetUpdates().ServerDefaultChannel
	}

	err := newServer.Validate()
	if err != nil {
		return provisioning.Server{}, err
	}

	if newServer.BMCConfig.HasBMC() {
		client, ok := s.bmcServerClients[newServer.BMCConfig.APIType]
		if !ok {
			//domain-errors:internal Programmer error, the BMC API type is not handled.
			return provisioning.Server{}, fmt.Errorf("Failed to get BMC server client for type %q", newServer.BMCConfig.APIType)
		}

		bmcCertificatePEM, err := client.ConnectionTest(ctx, newServer)
		if err != nil {
			return provisioning.Server{}, fmt.Errorf("Failed to perform connection test to BMC: %w", err)
		}

		if newServer.BMCConfig.AutoPinCertificate && newServer.BMCConfig.Certificate == "" {
			newServer.BMCConfig.Certificate = bmcCertificatePEM
		}

		newServer.BMCConfig.AutoPinCertificate = false
	}

	newServer.ID, err = s.repo.Create(ctx, newServer)
	if err != nil {
		return provisioning.Server{}, err
	}

	s.runInBackground(ctx, func(ctx context.Context) {
		err := s.resyncBMCData(ctx, newServer)
		if err != nil {
			slog.WarnContext(ctx, "Initial resync of BMC data failed (non-critical)", logger.Err(err), slog.String("name", newServer.Name))
		}
	})

	return newServer, nil
}

func (s *serverService) Register(ctx context.Context, token uuid.UUID, newServer provisioning.Server) (provisioning.Server, error) {
	deploymentInProgress := false

	newServer.NormalizeIdentifiers()

	slog.InfoContext(ctx, "Register for new server started", slog.String("system_uuid", ptr.From(newServer.SystemUUID)), slog.String("machine_id", ptr.From(newServer.MachineID)))

	err := transaction.Do(ctx, func(ctx context.Context) error {
		channel, err := s.tokenSvc.Consume(ctx, token)
		if err != nil {
			return fmt.Errorf("Consume token for server creation: %w", err)
		}

		var preRegisteredServer *provisioning.Server
		if newServer.SystemUUID != nil {
			preRegisteredServer, err = s.repo.GetBySystemUUID(ctx, *newServer.SystemUUID)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return fmt.Errorf("Failed to lookup server by system uuid: %w", err)
			}
		}

		if preRegisteredServer == nil && newServer.MachineID != nil {
			preRegisteredServer, err = s.repo.GetByMachineID(ctx, *newServer.MachineID)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return fmt.Errorf("Failed to lookup server by machine-id: %w", err)
			}
		}

		if preRegisteredServer != nil {
			if preRegisteredServer.Status != api.ServerStatusUnregistered && preRegisteredServer.Status != api.ServerStatusDeploying {
				// The existing server is not named, the caller is only authenticated by the token.
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "A server with the same system UUID or machine ID is already registered").
					WithHintf("Remove the existing server first, if it has been reinstalled.")
			}

			deploymentInProgress = preRegisteredServer.StatusInternal.Deployment.IsActive()

			preRegisteredServer.ConnectionURL = newServer.ConnectionURL
			preRegisteredServer.Certificate = newServer.Certificate
			newServer = *preRegisteredServer
		}

		newServer.Status = api.ServerStatusPending
		newServer.StatusDetail = api.ServerStatusDetailPendingRegistering
		newServer.LastStatusUpdated = s.now()
		newServer.LastSeen = s.now()
		newServer.Channel = channel

		if newServer.Type == "" {
			newServer.Type = api.ServerTypeUnknown
		}

		err = newServer.Validate()
		if err != nil {
			return fmt.Errorf("Validate server: %w", err)
		}

		if newServer.Type == api.ServerTypeOperationsCenter {
			return domain.NewValidationErrf("Remote operations centers can not be registered")
		}

		if preRegisteredServer != nil {
			err = s.repo.Update(ctx, newServer)
			if err != nil {
				return fmt.Errorf("Update pre registered server: %w", err)
			}
		} else {
			newServer.ID, err = s.repo.Create(ctx, newServer)
			if err != nil {
				return fmt.Errorf("Create server: %w", err)
			}
		}

		return nil
	})
	if err != nil {
		return provisioning.Server{}, err
	}

	// Perform initial connection test to server right after registration.
	// Since we have the background task to update the server state, we do not
	// care about graceful shutdown for this "one off" check.
	s.runInBackground(ctx, func(ctx context.Context) {
		var err error
		log := slog.With(slog.String("name", newServer.Name), slog.String("url", newServer.ConnectionURL))

		for i := range 10 {
			select {
			case <-ctx.Done():
				return

			case <-time.After(s.initialConnectionDelay):
			}

			err = s.PollServer(ctx, newServer, true)
			if err == nil {
				break
			}

			log.DebugContext(ctx, "Initial server connection test failed", logger.Err(err), slog.Int("count", i))
		}

		if err != nil {
			log.WarnContext(ctx, "Initial server connection test failed", logger.Err(err))
		}
	})

	if deploymentInProgress {
		newServer.SignalLifecycleEvent(s.signalLifecycleEventDelay)
	}

	return newServer, nil
}

func (s *serverService) GetAll(ctx context.Context) (provisioning.Servers, error) {
	return s.GetAllWithFilter(ctx, provisioning.ServerFilter{})
}

func (s *serverService) GetAllWithFilter(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
	var filterExpression *vm.Program
	var err error

	if filter.Expression != nil {
		filterExpression, err = expropts.Compile(
			*filter.Expression,
			expr.Env(provisioning.ToExprServer(provisioning.Server{})),
			expr.AsBool(),
			expr.Patch(expropts.UnderlyingBaseTypePatcher{}),
			expr.Function("toFloat64", expropts.ToFloat64, new(func(any) float64)),
		)
		if err != nil {
			return nil, domain.NewValidationErrf("Failed to compile filter expression: %v", err)
		}
	}

	var servers provisioning.Servers
	if filter.IsEmpty() {
		servers, err = s.repo.GetAll(ctx)
	} else {
		servers, err = s.repo.GetAllWithFilter(ctx, filter)
	}

	if err != nil {
		return nil, err
	}

	if filter.Expression != nil {
		n := 0
		for i := range servers {
			result, err := expr.Run(filterExpression, provisioning.ToExprServer(servers[i].WithoutSecrets()))
			if err != nil {
				return nil, domain.NewValidationErrf("Failed to execute filter expression: %v", err)
			}

			if !result.(bool) {
				continue
			}

			servers[n] = servers[i]
			n++
		}

		servers = servers[:n]
	}

	// Many servers share a channel. Load the updates of each channel only once.
	updatesByChannel := map[string]provisioning.Updates{}
	for i := range servers {
		channel := servers[i].Channel
		updates, ok := updatesByChannel[channel]
		if !ok {
			updates, err = s.getUpdatesForChannel(ctx, channel)
			if err != nil {
				return nil, err
			}

			updatesByChannel[channel] = updates
		}

		s.applyVersionDetails(ctx, &servers[i], updates)
	}

	return servers, nil
}

func (s *serverService) GetAllNames(ctx context.Context) ([]string, error) {
	return s.repo.GetAllNames(ctx)
}

func (s *serverService) GetAllNamesWithFilter(ctx context.Context, filter provisioning.ServerFilter) ([]string, error) {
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

	var serverIDs []string

	if filter.Name == nil && filter.Cluster == nil {
		serverIDs, err = s.repo.GetAllNames(ctx)
	} else {
		serverIDs, err = s.repo.GetAllNamesWithFilter(ctx, filter)
	}

	if err != nil {
		return nil, err
	}

	var filteredServerIDs []string
	if filter.Expression != nil {
		for _, serverID := range serverIDs {
			result, err := expr.Run(filterExpression, Env{serverID})
			if err != nil {
				return nil, domain.NewValidationErrf("Failed to execute filter expression: %v", err)
			}

			if result.(bool) {
				filteredServerIDs = append(filteredServerIDs, serverID)
			}
		}

		return filteredServerIDs, nil
	}

	return serverIDs, nil
}

// lifecycleOperationNotPermittedErr reports that a lifecycle operation for the
// given server is currently blocked by an ongoing update of its cluster.
func lifecycleOperationNotPermittedErr(server *provisioning.Server) error {
	cluster := ptr.From(server.Cluster)
	if cluster == "" {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Lifecycle operations for server %q are currently not permitted, an update is in progress", server.Name).
			WithHintf("Wait for the update to complete or use the force option.").
			WithDetail("server", server.Name)
	}

	return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Lifecycle operations for server %q are currently not permitted, cluster %q has an update in progress", server.Name, cluster).
		WithHintf("Wait for the update of the cluster to complete or use the force option.").
		WithDetail("server", server.Name).
		WithDetail("cluster", cluster)
}

func (s *serverService) GetByName(ctx context.Context, name string) (*provisioning.Server, error) {
	if name == "" {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server name cannot be empty")
	}

	server, err := s.repo.GetByName(ctx, name)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, domain.NewErrorf(domain.ErrNotFound, "", "Server %q not found", name).
				WithDetail("server", name).
				WithCause(err)
		}

		return nil, fmt.Errorf("Failed to get server %q by name: %w", name, err)
	}

	err = s.enrichServerWithVersionDetails(ctx, server)
	if err != nil {
		return nil, fmt.Errorf("Failed to enrich server %q with update version details: %w", name, err)
	}

	return server, nil
}

func (s *serverService) enrichServerWithVersionDetails(ctx context.Context, server *provisioning.Server) error {
	updates, err := s.getUpdatesForChannel(ctx, server.Channel)
	if err != nil {
		return err
	}

	s.applyVersionDetails(ctx, server, updates)

	return nil
}

func (s *serverService) getUpdatesForChannel(ctx context.Context, channel string) (provisioning.Updates, error) {
	updates, err := s.updateSvc.GetAllWithFilter(ctx, provisioning.UpdateFilter{
		Channel: &channel,
	})
	if err != nil {
		return nil, fmt.Errorf("Failed to get updates for channel %q: %w", channel, err)
	}

	return updates, nil
}

func (s *serverService) applyVersionDetails(ctx context.Context, server *provisioning.Server, updates provisioning.Updates) {
	if len(updates) == 0 {
		// No updates found, enrich without update version information.
		server.VersionData.Compute("", nil)
		return
	}

	serverOSAndApplications := make([]string, 0, len(server.VersionData.Applications)+1) // All applications + OS
	serverOSAndApplications = append(serverOSAndApplications, server.VersionData.OS.Name)
	for i, app := range server.VersionData.Applications {
		serverOSAndApplications = append(serverOSAndApplications, app.Name)
		server.VersionData.Applications[i].NeedsUpdate = new(false)
	}

	// Updates are sorted by version, highest first, so the first match gives each component its latest version.
	latestAvailableVersions := make(map[string]string, len(updates))
	for _, update := range updates {
		if len(serverOSAndApplications) == 0 {
			break
		}

		for _, updateApplication := range update.Applications() {
			serverOSAndApplications = slices.DeleteFunc(serverOSAndApplications, func(application string) bool {
				if application == updateApplication {
					latestAvailableVersions[updateApplication] = update.Version
					return true
				}

				return false
			})
		}
	}

	scope := api.WarningScope{
		Scope:      "version_data",
		EntityType: "server",
		Entity:     server.Name,
	}

	if len(serverOSAndApplications) != 0 {
		// This indicates, that for some components, we have not found any update.
		// This is a possible case, e.g. if someone clears and refreshes all the
		// updates and then queries servers, registered in Operations Center, before
		// Operations Center has refreshed the Updates from upstream.
		s.emitServerWarning(
			ctx,
			server.Name,
			warning.NewWarning(
				api.WarningTypeVersionDatailsMissing,
				scope,
				fmt.Sprintf("Failed to find updates for some components while enriching server record with update version information: %v", serverOSAndApplications),
			),
		)
	} else {
		s.warning.RemoveStale(ctx, scope, nil)
	}

	server.VersionData.Compute(server.VersionData.OS.Name, latestAvailableVersions)
}

func availableVersionGreaterThan(currentVersion string, availableVersion string) bool {
	current, err := strconv.ParseInt(currentVersion, 16, 64)
	if err != nil {
		current = math.MinInt // invalid versions are moved to the end.
	}

	available, err := strconv.ParseInt(availableVersion, 16, 64)
	if err != nil {
		available = math.MinInt // invalid versions are moved to the end.
	}

	return available > current
}

// Update writes the new server state to the DB and pushes the changed
// settings to the system as well, if updateSystem argument is set to true.
func (s *serverService) Update(ctx context.Context, server provisioning.Server, force bool, updateSystem bool, bmcConnectionTest bool) error {
	err := server.Validate()
	if err != nil {
		return fmt.Errorf("Failed to validate server for update: %w", err)
	}

	if bmcConnectionTest && server.BMCConfig.HasBMC() {
		client, ok := s.bmcServerClients[server.BMCConfig.APIType]
		if !ok {
			//domain-errors:internal Programmer error, the BMC API type is not handled.
			return fmt.Errorf("Failed to get BMC server client for type %q", server.BMCConfig.APIType)
		}

		bmcCertificatePEM, err := client.ConnectionTest(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to perform connection test to BMC: %w", err)
		}

		if server.BMCConfig.AutoPinCertificate && server.BMCConfig.Certificate == "" {
			server.BMCConfig.Certificate = bmcCertificatePEM
		}

		server.BMCConfig.AutoPinCertificate = false
	}

	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	var previousServer *provisioning.Server
	err = transaction.Do(ctx, func(ctx context.Context) error {
		var err error
		previousServer, err = s.repo.GetByName(ctx, server.Name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q for update: %w", server.Name, err)
		}

		if !force && previousServer.Cluster != nil && previousServer.Channel != server.Channel {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, api.ErrorReasonServerIsClusterMember, "The update channel of server %q is managed by cluster %q and can not be changed for a single server", server.Name, *previousServer.Cluster).
				WithHintf("Change the update channel of cluster %q instead.", *previousServer.Cluster).
				WithDetail("server", server.Name).
				WithDetail("cluster", *previousServer.Cluster)
		}

		// The member maintains the fields that follow the cluster.
		if bmcConnectionTest && s.isOperationsCenterMember(*previousServer) {
			if server.PublicConnectionURL != previousServer.PublicConnectionURL {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "The public connection URL of the Operations Center cluster member %q follows the shared address", server.Name).
					WithHintf(`Change the "address" of the shared network configuration instead.`).
					WithDetail("server", server.Name)
			}

			if server.Channel != previousServer.Channel {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "The update channel of the Operations Center cluster member %q follows the default update channel", server.Name).
					WithHintf(`Change "updates.server_default_channel" instead.`).
					WithDetail("server", server.Name)
			}
		}

		if bmcConnectionTest {
			// The caller is the API. A poll may have updated the server since the
			// caller read it. Only apply the fields, that the API allows to change.
			currentServer := *previousServer
			currentServer.PublicConnectionURL = server.PublicConnectionURL
			currentServer.Description = server.Description
			currentServer.Properties = server.Properties
			currentServer.BMCConfig = server.BMCConfig
			currentServer.Channel = server.Channel
			server = currentServer
		}

		err = s.repo.Update(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to update server %q: %w", server.Name, err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	if !updateSystem {
		reverter.Success()
		return nil
	}

	reverter.Add(func() {
		err := s.repo.Update(revertCtx, *previousServer)
		if err != nil {
			slog.ErrorContext(revertCtx, "Failed to restore previous server state after failed to update system update config", slog.String("server", server.Name), logger.Err(err))
		}
	})

	err = s.UpdateSystemUpdate(ctx, server.Name, incusosapi.SystemUpdate{
		Config: incusosapi.SystemUpdateConfig{
			AutoReboot:     false,
			Channel:        server.Channel,
			CheckFrequency: "never",
		},
	})
	if err != nil {
		return fmt.Errorf("Failed to update system update configuration for server %q: %w", server.Name, err)
	}

	reverter.Success()

	return nil
}

func (s *serverService) UpdateSystemNetwork(ctx context.Context, name string, systemNetwork provisioning.ServerSystemNetwork) (err error) {
	server := &provisioning.Server{}
	updatedServer := &provisioning.Server{}

	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	err = transaction.Do(ctx, func(ctx context.Context) error {
		var err error

		server, err = s.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q: %w", name, err)
		}

		// The address of a cluster member can not change.
		if s.isOperationsCenterMember(*server) {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "The network of the Operations Center cluster member %q can not be changed", name).
				WithHintf("Remove the member from the cluster first.").
				WithDetail("server", name)
		}

		updatedServer, _ = ptr.Clone(server)

		updatedServer.OSData.Network = systemNetwork
		updatedServer.Status = api.ServerStatusPending
		updatedServer.StatusDetail = api.ServerStatusDetailPendingReconfiguring
		updatedServer.LastStatusUpdated = s.now()
		updatedServer.LastSeen = s.now()

		err = s.Update(ctx, *updatedServer, true, false, false)
		if err != nil {
			return fmt.Errorf("Failed to update system network: %w", err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	reverter.Add(func() {
		revertErr := s.repo.Update(revertCtx, *server)
		if revertErr != nil {
			err = errors.Join(err, revertErr)
		}
	})

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	// Listen to self update signal for the case, when the network update prevents the response for the regular update call.
	signalHandlerKey := uuid.New().String()
	s.selfUpdateSignal.AddListener(func(_ context.Context, inServer provisioning.Server) {
		if inServer.Name == server.Name {
			// Received self update from the updated server. Cancel potientiall hanging update config request.
			cancel(provisioning.ErrSelfUpdateNotification)
			s.selfUpdateSignal.RemoveListener(signalHandlerKey)
		}
	}, signalHandlerKey)
	defer s.selfUpdateSignal.RemoveListener(signalHandlerKey)

	err = s.client.UpdateNetworkConfig(ctx, *updatedServer)
	// If context is canceled with cause provisioning.ErrSelfUpdateNotification, the self update
	// call has been processed and the operations was successful.
	// Therefore this is not considered an error.
	if err != nil && !errors.Is(context.Cause(ctx), provisioning.ErrSelfUpdateNotification) {
		return err
	}

	reverter.Success()

	return nil
}

func (s *serverService) UpdateSystemStorage(ctx context.Context, name string, systemStorage provisioning.ServerSystemStorage) (err error) {
	server := &provisioning.Server{}
	updatedServer := &provisioning.Server{}

	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	err = transaction.Do(ctx, func(ctx context.Context) error {
		var err error

		server, err = s.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q: %w", name, err)
		}

		updatedServer, _ = ptr.Clone(server)

		updatedServer.OSData.Storage = systemStorage
		updatedServer.Status = api.ServerStatusPending
		updatedServer.StatusDetail = api.ServerStatusDetailPendingReconfiguring
		updatedServer.LastStatusUpdated = s.now()
		updatedServer.LastSeen = s.now()

		err = s.Update(ctx, *updatedServer, true, false, false)
		if err != nil {
			return fmt.Errorf("Failed to update system network: %w", err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	reverter.Add(func() {
		revertErr := s.repo.Update(revertCtx, *server)
		if revertErr != nil {
			err = errors.Join(err, revertErr)
		}
	})

	err = s.client.UpdateStorageConfig(ctx, *updatedServer)
	if err != nil {
		return err
	}

	reverter.Success()

	return nil
}

func (s *serverService) GetSystemProvider(ctx context.Context, name string) (provisioning.ServerSystemProvider, error) {
	server, err := s.GetByName(ctx, name)
	if err != nil {
		return provisioning.ServerSystemProvider{}, fmt.Errorf("Failed to get server %q: %w", name, err)
	}

	providerConfig, err := s.client.GetProviderConfig(ctx, *server)
	if err != nil {
		return provisioning.ServerSystemProvider{}, err
	}

	return providerConfig, nil
}

func (s *serverService) UpdateSystemProvider(ctx context.Context, name string, providerConfig provisioning.ServerSystemProvider) error {
	server, err := s.GetByName(ctx, name)
	if err != nil {
		return fmt.Errorf("Failed to get server %q: %w", name, err)
	}

	err = s.client.UpdateProviderConfig(ctx, *server, providerConfig)
	if err != nil {
		return err
	}

	return nil
}

func (s *serverService) GetSystemUpdate(ctx context.Context, name string) (provisioning.ServerSystemUpdate, error) {
	server, err := s.GetByName(ctx, name)
	if err != nil {
		return provisioning.ServerSystemUpdate{}, fmt.Errorf("Failed to get server %q: %w", name, err)
	}

	updateConfig, err := s.client.GetUpdateConfig(ctx, *server)
	if err != nil {
		return provisioning.ServerSystemUpdate{}, fmt.Errorf("Failed to get update config from %q: %w", server.Name, err)
	}

	return updateConfig, nil
}

func (s *serverService) UpdateSystemUpdate(ctx context.Context, name string, updateConfig provisioning.ServerSystemUpdate) error {
	_, err := s.channelSvc.GetByName(ctx, updateConfig.Config.Channel)
	if err != nil {
		return fmt.Errorf("Failed to get channel %q: %w", name, err)
	}

	server, err := s.GetByName(ctx, name)
	if err != nil {
		return fmt.Errorf("Failed to get server %q: %w", name, err)
	}

	serverSystemUpdate := provisioning.ServerSystemUpdate{
		Config: incusosapi.SystemUpdateConfig{
			AutoReboot: false, // forced by Operations Center
			// For now, the only setting that we allow to be changed by the user is the Update Channel.
			Channel:        updateConfig.Config.Channel,
			CheckFrequency: "never", // forced by Operations Center
		},
	}

	err = s.client.UpdateUpdateConfig(ctx, *server, serverSystemUpdate)
	if err != nil {
		return fmt.Errorf("Failed to update the update config for %q: %w", server.Name, err)
	}

	s.runInBackground(ctx, func(ctx context.Context) {
		err := s.PollServer(ctx, *server, true)
		if err != nil {
			slog.WarnContext(ctx, "Server poll after changing the update configuration failed (non-critical), fixed by the next successful server poll interval", logger.Err(err), slog.String("name", server.Name), slog.String("url", server.ConnectionURL))
		}
	})

	return nil
}

func (s *serverService) SelfUpdate(ctx context.Context, serverUpdate provisioning.ServerSelfUpdate) error {
	if serverUpdate.Self {
		// For Operations Center it self, only network config changed events are supported
		// (in legacy format without cause and with cause explicitly defined).
		if serverUpdate.Cause != api.ServerSelfUpdateCauseDefault && serverUpdate.Cause != api.ServerSelfUpdateCauseNetworkConfigChanged {
			return nil
		}

		return s.SelfRegisterOperationsCenter(ctx)
	}

	var server *provisioning.Server
	var triggerBackgroundPolling bool

	err := transaction.Do(ctx, func(ctx context.Context) error {
		var err error

		authenticationCertificatePEM := certificate.EncodeToPEM(serverUpdate.AuthenticationCertificate.Raw)

		server, err = s.repo.GetByCertificate(ctx, authenticationCertificatePEM)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return domain.NewErrorf(domain.ErrNotAuthorized, "", "Failed to find server (%s) with cause %q by certificate (fingerprint: %s)", serverUpdate.ConnectionURL, serverUpdate.Cause, incustls.CertFingerprint(serverUpdate.AuthenticationCertificate))
			}

			return fmt.Errorf("Failed to get server (%s) with cause %q by certificate: %w", serverUpdate.ConnectionURL, serverUpdate.Cause, err)
		}

		switch serverUpdate.Cause {
		case api.ServerSelfUpdateCauseDefault, api.ServerSelfUpdateCauseNetworkConfigChanged:
			server.ConnectionURL = serverUpdate.ConnectionURL
			triggerBackgroundPolling = true

		case api.ServerSelfUpdateCauseSystemIsReady:
			// Ensure, the registration scriptlet is executed on initial registration.
			if server.Status == api.ServerStatusPending && server.StatusDetail == api.ServerStatusDetailPendingRegistering {
				break
			}

			server.Status = api.ServerStatusReady
			server.StatusInternal.Update.ReleaseAll()
			server.StatusInternal.Update.ClearTriggered()
			server.StatusDetail = api.ServerStatusDetailNone
			server.LastStatusUpdated = s.now()
			server.VersionData.OS.NeedsReboot = false

			triggerBackgroundPolling = true

		case api.ServerSelfUpdateCauseOSUpdateApplied:
			// Intentionally keep the status detail as is to prevent state from
			// falling back. Update polling triggered below will update the state
			// correctly.
			triggerBackgroundPolling = true

		case api.ServerSelfUpdateCauseApplicationUpdateApplied:
			triggerBackgroundPolling = true

		case api.ServerSelfUpdateCauseNetworkInterfaceStateChanged:
			triggerBackgroundPolling = true

		case api.ServerSelfUpdateCauseStorageConfigChanged:

		case api.ServerSelfUpdateCauseSystemRebootTriggered:
			server.Status = api.ServerStatusOffline
			server.StatusDetail = api.ServerStatusDetailOfflineRebooting
			server.LastStatusUpdated = s.now()

		case api.ServerSelfUpdateCauseShutdownTriggered:
			server.Status = api.ServerStatusOffline
			server.StatusDetail = api.ServerStatusDetailOfflineShutdown
			server.LastStatusUpdated = s.now()

		case api.ServerSelfUpdateCauseSecureBootUpdateApplied:

		case api.ServerSelfUpdateCauseSuspendTriggered:

		default:
			slog.WarnContext(ctx, "Ignoring unknown server self update cause", slog.String("server_self_update_cause", string(serverUpdate.Cause)))
			return nil
		}

		err = server.Validate()
		if err != nil {
			return fmt.Errorf("Failed to validate server update: %w", err)
		}

		err = s.repo.Update(ctx, *server)
		if err != nil {
			return fmt.Errorf("Failed to self-update server: %w", err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	if triggerBackgroundPolling {
		s.runInBackground(ctx, func(ctx context.Context) {
			var err error
			log := slog.With(slog.String("name", server.Name), slog.String("url", server.ConnectionURL))

			for i := range 10 {
				select {
				case <-ctx.Done():
					return

				case <-time.After(s.initialConnectionDelay):
				}

				err = s.PollServer(ctx, *server, true)
				if err == nil {
					break
				}

				log.DebugContext(ctx, "Failed to poll server after self update", logger.Err(err), slog.Int("count", i))
			}

			if err != nil {
				log.ErrorContext(ctx, "Failed to update server configuration after self update", logger.Err(err))
				return
			}

			s.selfUpdateSignal.Emit(ctx, *server)
		})
	}

	return nil
}

func (s *serverService) SelfRegisterOperationsCenter(ctx context.Context) error {
	member, err := s.localOperationsCenterMember(ctx)
	if err != nil {
		return err
	}

	var server provisioning.Server
	pollAfterCreate := false

	err = transaction.Do(ctx, func(ctx context.Context) error {
		name, connectionURL, serverCert := s.operationsCenterIdentity(member)

		records, err := s.repo.GetAllWithFilter(ctx, provisioning.ServerFilter{
			Type: new(api.ServerTypeOperationsCenter),
		})
		if err != nil {
			return fmt.Errorf(`Failed to get server of type "operations-center": %w`, err)
		}

		current, err := s.currentOperationsCenterRecord(ctx, records, name, serverCert, member != nil)
		if err != nil {
			return err
		}

		channel := config.GetUpdates().ServerDefaultChannel
		publicConnectionURL := config.GetNetwork().OperationsCenterAddress

		// Skip writing an unchanged record, since all members start at once after a restart.
		if current != nil && current.ConnectionURL == connectionURL && current.PublicConnectionURL == publicConnectionURL &&
			ptr.From(current.Certificate) == serverCert && current.Status == api.ServerStatusReady && current.StatusDetail == api.ServerStatusDetailNone &&
			(member == nil || current.Channel == channel) {
			return nil
		}

		if current == nil {
			server = provisioning.Server{
				Name: name,
				Type: api.ServerTypeOperationsCenter,
			}

			pollAfterCreate = true
		} else {
			server = *current
		}

		server.ConnectionURL = connectionURL
		server.PublicConnectionURL = publicConnectionURL
		server.Certificate = &serverCert
		server.Status = api.ServerStatusReady
		server.StatusDetail = api.ServerStatusDetailNone
		server.LastStatusUpdated = s.now()
		server.LastSeen = s.now()

		// All cluster members follow the default channel, since they run the same version.
		if current == nil || member != nil {
			server.Channel = channel
		}

		err = server.Validate()
		if err != nil {
			return fmt.Errorf("Validate server: %w", err)
		}

		if current == nil {
			_, err = s.repo.Create(ctx, server)
		} else {
			err = s.repo.Update(ctx, server)
		}

		if err != nil {
			return fmt.Errorf("Self register operations-center as server: %w", err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	if pollAfterCreate {
		err = s.PollServer(ctx, server, true)
		if err != nil {
			return fmt.Errorf("Failed to update server configuration after self registration: %w", err)
		}
	}

	return nil
}

// currentOperationsCenterRecord returns the record of this Operations Center among records, nil if there is none yet.
func (s *serverService) currentOperationsCenterRecord(ctx context.Context, records provisioning.Servers, name string, certificatePEM string, clustered bool) (*provisioning.Server, error) {
	if !clustered {
		if len(records) > 1 {
			//domain-errors:internal Violated invariant, nothing the user can do about it.
			return nil, fmt.Errorf(`Invalid internal state, expect at most 1 server of type "operations-center", found %d`, len(records))
		}

		if len(records) == 0 {
			return nil, nil
		}

		return &records[0], nil
	}

	// A server of the same name with another certificate is not this member.
	for _, record := range records {
		if record.Name == name && ptr.From(record.Certificate) == certificatePEM {
			return &record, nil
		}
	}

	for _, record := range records {
		if record.Name != api.ServerNameOperationsCenter {
			continue
		}

		err := s.repo.Rename(ctx, record.Name, name)
		if err != nil {
			return nil, fmt.Errorf("Failed to rename server %q to %q: %w", record.Name, name, err)
		}

		s.warning.RemoveByEntity(ctx, "server", record.Name)

		record.Name = name

		return &record, nil
	}

	other, err := s.repo.GetByName(ctx, name)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, fmt.Errorf("Failed to get server %q: %w", name, err)
	}

	if other != nil {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "The server %q is not the Operations Center cluster member of the same name", name).
			WithHintf("Rename the server %q.", name)
	}

	return nil, nil
}

// isOperationsCenterMember reports whether server is a cluster member of this Operations Center.
func (s *serverService) isOperationsCenterMember(server provisioning.Server) bool {
	if server.Type != api.ServerTypeOperationsCenter || s.isMemberCertificate == nil {
		return false
	}

	return s.isMemberCertificate(ptr.From(server.Certificate))
}

// refuseOperationsCenterMember refuses the action on the record of a cluster member of this Operations Center.
func (s *serverService) refuseOperationsCenterMember(server provisioning.Server, action string) error {
	if !s.isOperationsCenterMember(server) {
		return nil
	}

	return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "The server %q is a member of the Operations Center cluster and can not be %s", server.Name, action).
		WithHintf("Remove the member from the cluster to delete its record.").
		WithDetail("server", server.Name)
}

// localOperationsCenterMember returns this cluster member of Operations Center, nil if not clustered.
func (s *serverService) localOperationsCenterMember(ctx context.Context) (*provisioning.OperationsCenterMember, error) {
	if s.operationsCenterMember == nil {
		return nil, nil
	}

	return s.operationsCenterMember(ctx)
}

// operationsCenterIdentity returns the name, connection URL and certificate of the server record of this Operations Center.
func (s *serverService) operationsCenterIdentity(member *provisioning.OperationsCenterMember) (name string, connectionURL string, certificatePEM string) {
	if member != nil {
		return member.Name, member.ConnectionURL, member.Certificate
	}

	s.mu.Lock()
	serverCert := certificate.EncodeToPEM(s.serverCertificate.Leaf.Raw)
	s.mu.Unlock()

	// Ignore the error, since operationsCenterRESTAddress has been validated before.
	host, port, _ := net.SplitHostPort(config.GetLocalNetwork().RestServerAddress)
	if host == "::" {
		host = "::1"
	}

	connectionURL = (&url.URL{
		Scheme: "https",
		Host:   net.JoinHostPort(host, port),
	}).String()

	return api.ServerNameOperationsCenter, connectionURL, serverCert
}

// checkOperationsCenterQuorum refuses to take down a cluster member while another member can not be reached.
func (s *serverService) checkOperationsCenterQuorum(ctx context.Context, name string) error {
	if s.contactOperationsCenterMembers == nil {
		return nil
	}

	server, err := s.repo.GetByName(ctx, name)
	if err != nil {
		return fmt.Errorf("Failed to get server %q by name: %w", name, err)
	}

	if !s.isOperationsCenterMember(*server) {
		return nil
	}

	err = s.contactOperationsCenterMembers(ctx, name)
	if err != nil {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Taking down %q could lose the quorum of the Operations Center cluster: %s", name, domain.UserMessage(err)).
			WithHintf("Bring the other cluster members back online first.").
			WithDetail("server", name).
			WithCause(err)
	}

	return nil
}

func (s *serverService) Rename(ctx context.Context, oldName string, newName string) error {
	if oldName == "" {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server name cannot be empty")
	}

	if newName == "" {
		return domain.NewValidationErrf("New Server name cannot by empty")
	}

	if oldName == newName {
		return domain.NewValidationErrf("Old and new Server name are equal")
	}

	err := transaction.Do(ctx, func(ctx context.Context) error {
		server, err := s.repo.GetByName(ctx, oldName)
		if err != nil {
			return fmt.Errorf("Failed to fetch server %q for rename: %w", oldName, err)
		}

		if server.Cluster != nil {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, api.ErrorReasonServerIsClusterMember, "Server %q is a member of cluster %q and can not be renamed", oldName, *server.Cluster).
				WithHintf("Remove the server from the cluster first.").
				WithDetail("server", oldName).
				WithDetail("cluster", *server.Cluster)
		}

		err = s.refuseOperationsCenterMember(*server, "renamed")
		if err != nil {
			return err
		}

		err = s.repo.Rename(ctx, oldName, newName)
		if err != nil {
			return fmt.Errorf("Failed to rename server: %w", err)
		}

		s.warning.RemoveByEntity(ctx, "server", oldName)

		return nil
	})

	return err
}

func (s *serverService) DeleteByName(ctx context.Context, name string) error {
	if name == "" {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server name cannot be empty")
	}

	err := transaction.Do(ctx, func(ctx context.Context) error {
		server, err := s.repo.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get server for delete: %w", err)
		}

		if server.Cluster != nil {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, api.ErrorReasonServerIsClusterMember, "Server %q is a member of cluster %q and can not be deleted", name, *server.Cluster).
				WithHintf("Remove the server from the cluster first.").
				WithDetail("server", name).
				WithDetail("cluster", *server.Cluster)
		}

		err = s.refuseOperationsCenterMember(*server, "deleted")
		if err != nil {
			return err
		}

		return s.repo.DeleteByName(ctx, name)
	})
	if err != nil {
		return fmt.Errorf("Failed to delete server %q: %w", name, err)
	}

	s.warning.RemoveByEntity(ctx, "server", name)

	return nil
}

// DetachFromCluster removes the link between the server and its cluster, while
// keeping the server record itself.
func (s *serverService) DetachFromCluster(ctx context.Context, name string) error {
	if name == "" {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server name cannot be empty")
	}

	return transaction.Do(ctx, func(ctx context.Context) error {
		server, err := s.repo.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q for detach from cluster: %w", name, err)
		}

		if server.Cluster == nil {
			return nil
		}

		server.Cluster = nil
		server.ClusterCertificate = nil
		server.ClusterConnectionURL = nil

		// Drop the state, which only has a meaning for a member of a cluster.
		// VersionData is left untouched, it is refreshed by the next poll.
		server.StatusInternal.Update = nil

		// The next connectivity check reports the detail matching the actual state.
		server.StatusDetail = api.ServerStatusDetailNone
		server.LastStatusUpdated = s.now()

		err = s.repo.Update(ctx, *server)
		if err != nil {
			return fmt.Errorf("Failed to detach server %q from cluster: %w", name, err)
		}

		return nil
	})
}

// PollServers tests server connectivity for servers registered in operations center.
// This is used in the following ways:
//   - Periodic connectivity test for all servers in the inventory.
//   - Periodic connectivity test for all pending servers in the inventory.
//   - Periodic update of server configuration data (network, security, resources)
//   - Executed prior to cluster wide bulk operations to refresh the inventory and as connection test
func (s *serverService) PollServers(ctx context.Context, serverFilter provisioning.ServerFilter, updateServerConfiguration bool) error {
	servers, err := s.repo.GetAllWithFilter(ctx, serverFilter)
	if err != nil {
		return fmt.Errorf("Failed to get servers for polling: %w", err)
	}

	var errs []error
	var retryableErrs []error
	for _, server := range servers {
		err = s.PollServer(ctx, server, updateServerConfiguration)
		if err != nil {
			if domain.IsRetryableError(err) {
				retryableErrs = append(retryableErrs, err)

				continue
			}

			if !errors.Is(err, api.NotIncusOSError) {
				errs = append(errs, err)
				continue
			}
		}
	}

	if len(errs) > 0 {
		// Fold retryable errors, since there are terminal errors.
		if len(retryableErrs) > 0 {
			errs = append(errs, errors.New(errors.Join(retryableErrs...).Error()))
		}

		return errors.Join(errs...)
	}

	// All errors, if any, are retryable, so it is ok to return them as retryable error.
	return errors.Join(retryableErrs...)
}

func (s *serverService) EvacuateSystemByName(ctx context.Context, name string, clusterUpdate bool, force bool) error {
	slog.InfoContext(ctx, "Evacuation initiated", slog.String("server", name), slog.Bool("force", force))

	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	var server *provisioning.Server
	var previousServer provisioning.Server
	err := transaction.Do(ctx, func(ctx context.Context) error {
		var err error

		server, err = s.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q by name: %w", name, err)
		}

		if !server.Type.IsIncus() {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q is not of type %q", name, api.ServerTypeIncus)
		}

		// Without a cluster, the status detail stays "evacuating" forever.
		// Polling reads the maintenance state only for cluster members.
		if server.Cluster == nil {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q is not a cluster member", name)
		}

		if !clusterUpdate && !force && !s.clusterSvc.IsInstanceLifecycleOperationPermitted(ctx, ptr.From(server.Cluster)) {
			return lifecycleOperationNotPermittedErr(server)
		}

		if clusterUpdate {
			err = s.claimClusterUpdateStep(server, provisioning.ServerUpdateStepEvacuate)
			if err != nil {
				return err
			}
		}

		// The claim is taken before the snapshot, so a failure to trigger the
		// evacuation rewinds the status detail but keeps the attempt spent on it.
		previousServer = server.Clone()

		if !clusterUpdate {
			server.StatusInternal.Update.ClearEvacuatedByRun()
		}

		server.StatusDetail = api.ServerStatusDetailReadyEvacuating
		server.LastStatusUpdated = s.now()

		for i := range server.VersionData.Applications {
			if domain.IsApplicationNameIncusKind(server.VersionData.Applications[i].Name) {
				server.VersionData.Applications[i].InMaintenance = api.InMaintenanceEvacuating
				break
			}
		}

		err = s.repo.Update(ctx, *server)
		if err != nil {
			return fmt.Errorf("Failed put server %q in evacuating: %w", name, err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	reverter.Add(func() {
		err := s.repo.Update(revertCtx, previousServer)
		if err != nil {
			slog.ErrorContext(revertCtx, "Failed to restore previous server state after failed to trigger evacuation", slog.String("server", name), logger.Err(err))
		}
	})

	callback := s.stepCallback(name, provisioning.ServerUpdateStepEvacuate, clusterUpdate, previousServer)

	err = s.client.Evacuate(ctx, *server, callback)
	if err != nil {
		if clusterUpdate {
			previousServer.StatusInternal.Update.Fail(s.now(), provisioning.ServerUpdateStepEvacuate, err)
		}

		return fmt.Errorf("Failed to evacuate server %q by name: %w", name, err)
	}

	reverter.Success()

	server.SignalLifecycleEvent(s.signalLifecycleEventDelay)

	return nil
}

func (s *serverService) PoweroffSystemByName(ctx context.Context, name string, force bool) error {
	slog.InfoContext(ctx, "Poweroff initiated", slog.String("server", name), slog.Bool("force", force))

	var server *provisioning.Server
	var previousServer provisioning.Server
	// Contact the other members outside of the transaction.
	if !force {
		err := s.checkOperationsCenterQuorum(ctx, name)
		if err != nil {
			return err
		}
	}

	err := transaction.Do(ctx, func(ctx context.Context) error {
		var err error

		server, err = s.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q by name: %w", name, err)
		}

		if !force && !s.clusterSvc.IsInstanceLifecycleOperationPermitted(ctx, ptr.From(server.Cluster)) {
			return lifecycleOperationNotPermittedErr(server)
		}

		previousServer = server.Clone()

		server.Status = api.ServerStatusOffline
		server.StatusDetail = api.ServerStatusDetailOfflineShutdown
		server.LastStatusUpdated = s.now()

		err = s.repo.Update(ctx, *server)
		if err != nil {
			return fmt.Errorf("Failed to update server %q: %w", name, err)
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
		err := s.repo.Update(revertCtx, previousServer)
		if err != nil {
			slog.ErrorContext(revertCtx, "Failed to restore previous server state after failed to trigger poweroff", slog.String("server", name), logger.Err(err))
		}
	})

	err = s.client.Poweroff(ctx, *server)
	if err != nil {
		return fmt.Errorf("Failed to poweroff server %q by name: %w", name, err)
	}

	reverter.Success()

	server.SignalLifecycleEvent(s.signalLifecycleEventDelay)

	return nil
}

func (s *serverService) RebootSystemByName(ctx context.Context, name string, force bool) error {
	slog.InfoContext(ctx, "Reboot initiated", slog.String("server", name), slog.Bool("force", force))

	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	var server *provisioning.Server
	var previousServer provisioning.Server

	// Contact the other members outside of the transaction.
	if !force {
		err := s.checkOperationsCenterQuorum(ctx, name)
		if err != nil {
			return err
		}
	}

	err := transaction.Do(ctx, func(ctx context.Context) error {
		var err error

		server, err = s.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q by name: %w", name, err)
		}

		if !force && !s.clusterSvc.IsInstanceLifecycleOperationPermitted(ctx, ptr.From(server.Cluster)) {
			return lifecycleOperationNotPermittedErr(server)
		}

		err = s.claimRollingUpdateStep(server, provisioning.ServerUpdateStepReboot)
		if err != nil {
			return err
		}

		// The claim is taken before the snapshot, so a failure to trigger the
		// reboot rewinds the status but keeps the attempt spent on it
		// and the reboot, the run owes the server.
		previousServer = server.Clone()

		// Triggering the reboot is what settles the reboot, the run owed the
		// server. Whether the server comes back is the wait, not the trigger.
		if server.StatusInternal.Update.IsActive() {
			server.StatusInternal.Update.RebootPending = false
		}

		server.Status = api.ServerStatusOffline
		server.StatusDetail = api.ServerStatusDetailOfflineRebooting
		server.LastStatusUpdated = s.now()

		err = s.repo.Update(ctx, *server)
		if err != nil {
			return fmt.Errorf("Failed to update server %q: %w", name, err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	reverter.Add(func() {
		err := s.repo.Update(revertCtx, previousServer)
		if err != nil {
			slog.ErrorContext(revertCtx, "Failed to restore previous server state after failed to trigger reboot", slog.String("server", name), logger.Err(err))
		}
	})

	err = s.client.Reboot(ctx, *server)
	if errors.Is(err, provisioning.ErrOperationOutcomeUnknown) && server.StatusInternal.Update.IsActive() {
		// The server can be rebooting already. A second trigger would reboot it
		// again, so the wait for the server decides.
		slog.WarnContext(ctx, "The result of the reboot trigger is unknown, waiting for the server", slog.String("server", name), logger.Err(err))
		err = nil
	}

	if err != nil {
		previousServer.StatusInternal.Update.Fail(s.now(), provisioning.ServerUpdateStepReboot, err)

		return fmt.Errorf("Failed to reboot server %q by name: %w", name, err)
	}

	reverter.Success()

	server.SignalLifecycleEvent(s.signalLifecycleEventDelay)

	return nil
}

func (s *serverService) RestoreSystemByName(ctx context.Context, name string, clusterUpdate bool, force bool, restoreModeSkip bool) error {
	slog.InfoContext(ctx, "Restore initiated", slog.String("server", name), slog.Bool("force", force))

	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	var server *provisioning.Server
	var previousServer provisioning.Server

	err := transaction.Do(ctx, func(ctx context.Context) error {
		var err error

		server, err = s.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q by name: %w", name, err)
		}

		if !server.Type.IsIncus() {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q is not of type %q", name, api.ServerTypeIncus)
		}

		// Without a cluster, the status detail stays "restoring" forever.
		// Polling clears it only for cluster members.
		if server.Cluster == nil {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q is not a cluster member", name)
		}

		if !clusterUpdate && !force && !s.clusterSvc.IsInstanceLifecycleOperationPermitted(ctx, ptr.From(server.Cluster)) {
			return lifecycleOperationNotPermittedErr(server)
		}

		if clusterUpdate {
			err = s.claimClusterUpdateStep(server, provisioning.ServerUpdateStepRestore)
			if err != nil {
				return err
			}
		}

		// The claim is taken before the snapshot, so a failure to trigger the
		// restore rewinds the status detail but keeps the attempt spent on it.
		previousServer = server.Clone()

		server.StatusDetail = api.ServerStatusDetailReadyRestoring
		server.LastStatusUpdated = s.now()

		for i := range server.VersionData.Applications {
			if domain.IsApplicationNameIncusKind(server.VersionData.Applications[i].Name) {
				server.VersionData.Applications[i].InMaintenance = api.InMaintenanceRestoring
				break
			}
		}

		err = s.repo.Update(ctx, *server)
		if err != nil {
			return fmt.Errorf("Failed put server %q in restoring: %w", name, err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	reverter.Add(func() {
		err := s.repo.Update(revertCtx, previousServer)
		if err != nil {
			slog.ErrorContext(revertCtx, "Failed to restore previous server state after failed to trigger restore", slog.String("server", name), logger.Err(err))
		}
	})

	callback := s.stepCallback(name, provisioning.ServerUpdateStepRestore, clusterUpdate, previousServer)

	err = s.client.Restore(ctx, *server, restoreModeSkip, callback)
	if err != nil {
		if clusterUpdate {
			previousServer.StatusInternal.Update.Fail(s.now(), provisioning.ServerUpdateStepRestore, err)
		}

		return fmt.Errorf("Failed to restore server %q by name: %w", name, err)
	}

	reverter.Success()

	server.SignalLifecycleEvent(s.signalLifecycleEventDelay)

	return nil
}

func (s *serverService) PostRestoreSystemDoneByName(ctx context.Context, name string) error {
	var server *provisioning.Server

	err := transaction.Do(ctx, func(ctx context.Context) error {
		var err error

		server, err = s.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q by name: %w", name, err)
		}

		if !server.Type.IsIncus() {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q is not of type %q", name, api.ServerTypeIncus)
		}

		// A server, that missed a poll, stays unresponsive until it answers again.
		if provisioning.ServerUpdateStepRestore.OwnsStatusDetail(server.StatusDetail) {
			server.StatusDetail = api.ServerStatusDetailNone
			server.LastStatusUpdated = s.now()
		}

		for i := range server.VersionData.Applications {
			if domain.IsApplicationNameIncusKind(server.VersionData.Applications[i].Name) {
				server.VersionData.Applications[i].InMaintenance = api.NotInMaintenance
				break
			}
		}

		server.StatusInternal.Update.Release(provisioning.ServerUpdateStepRestore)
		server.StatusInternal.Update.SettleRestore()
		server.StatusInternal.Update.ClearEvacuatedByRun()

		err = s.repo.Update(ctx, *server)
		if err != nil {
			return fmt.Errorf("Failed put server %q in restoring: %w", name, err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	server.SignalLifecycleEvent(s.signalLifecycleEventDelay)

	return nil
}

func (s *serverService) UpdateSystemByName(ctx context.Context, name string, updateRequest api.ServerUpdatePost, force bool) error {
	slog.InfoContext(ctx, "System update initiated", slog.String("server", name), slog.Bool("force", force))

	applications := make([]string, 0, len(updateRequest.Applications))
	for _, application := range updateRequest.Applications {
		if application.TriggerUpdate {
			applications = append(applications, application.Name)
		}
	}

	if updateRequest.OS.TriggerUpdate && len(applications) > 0 {
		return domain.NewValidationErrf("An update of the OS covers the applications as well and can not be combined with an update of individual applications")
	}

	if updateRequest.OSOnly && !updateRequest.OS.TriggerUpdate {
		return domain.NewValidationErrf("An update restricted to the OS requires an update of the OS to be triggered")
	}

	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	var server *provisioning.Server
	var previousServer provisioning.Server

	// Contact the other members outside of the transaction.
	if !force {
		err := s.checkOperationsCenterQuorum(ctx, name)
		if err != nil {
			return err
		}
	}

	err := transaction.Do(ctx, func(ctx context.Context) error {
		var err error

		server, err = s.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q by name: %w", name, err)
		}

		if server.Status != api.ServerStatusReady {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q is not ready, its current status is %q", name, server.Status)
		}

		if !force && !s.clusterSvc.IsInstanceLifecycleOperationPermitted(ctx, ptr.From(server.Cluster)) {
			return lifecycleOperationNotPermittedErr(server)
		}

		// Reject applications, which are not installed on the serer.
		for _, application := range applications {
			isInstalled := slices.ContainsFunc(server.VersionData.Applications, func(installed api.ApplicationVersionData) bool {
				return installed.Name == application
			})

			if !isInstalled {
				return domain.NewValidationErrf("Application %q is not installed on server %q", application, name)
			}
		}

		if updateRequest.OS.TriggerUpdate || len(applications) > 0 {
			err = s.claimRollingUpdateStep(server, provisioning.ServerUpdateStepUpdate)
			if err != nil {
				return err
			}
		}

		// The reboot, that activates the staged IncusOS update, is owed from the
		// moment the update is triggered. Deriving it from VersionData.NeedsReboot
		// instead would miss the window in which IncusOS already reports the staged
		// version but does not ask for a reboot yet, and the run would finish
		// without having rebooted anything.
		if updateRequest.OS.TriggerUpdate && server.StatusInternal.Update.IsActive() {
			server.StatusInternal.Update.RebootPending = true
		}

		// The claim is taken before the snapshot, so a failure to trigger the
		// update rewinds the status detail but keeps the attempt spent on it.
		previousServer = server.Clone()

		// An application update is applied right away, while an OS update is only
		// staged and applied on the next reboot.
		switch {
		case updateRequest.OS.TriggerUpdate:
			server.StatusDetail = api.ServerStatusDetailReadyUpdatingOS

		case len(applications) > 0:
			server.StatusDetail = api.ServerStatusDetailReadyUpdatingApplication
		}

		// Remember, which components the update covers, so that polling can tell
		// when it is done. Components, for which no version is available, have no
		// expectation to reach and are left out.
		if updateRequest.OS.TriggerUpdate || len(applications) > 0 {
			triggeredUpdate := provisioning.ServerTriggeredUpdate{
				TriggeredAt: s.now(),
			}

			if updateRequest.OS.TriggerUpdate {
				triggeredUpdate.OS = ptr.From(server.VersionData.OS.AvailableVersion)
			}

			for _, application := range server.VersionData.Applications {
				// An OS update makes IncusOS update every application as well, so all
				// of those in need of an update are covered by it. An update restricted
				// to the OS leaves them on the version they are on, so none of them is.
				isCovered := slices.Contains(applications, application.Name) ||
					(updateRequest.OS.TriggerUpdate && !updateRequest.OSOnly && ptr.From(application.NeedsUpdate))

				if !isCovered || application.AvailableVersion == nil {
					continue
				}

				if triggeredUpdate.Applications == nil {
					triggeredUpdate.Applications = make(map[string]string, len(server.VersionData.Applications))
				}

				triggeredUpdate.Applications[application.Name] = *application.AvailableVersion
			}

			if server.StatusInternal.Update == nil {
				server.StatusInternal.Update = &provisioning.ServerUpdate{}
			}

			server.StatusInternal.Update.Triggered = &triggeredUpdate
		}

		server.LastStatusUpdated = s.now()

		err = s.Update(ctx, *server, false, false, false)
		if err != nil {
			return fmt.Errorf("Failed to update server state to updating for %q: %w", server.Name, err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	reverter.Add(func() {
		err := s.Update(revertCtx, previousServer, false, false, false)
		if err != nil {
			slog.ErrorContext(revertCtx, "Failed to restore previous server state after failed to update the system", slog.String("server", name), logger.Err(err))
		}
	})

	// Forcefully set channel and update frequency on server before triggering update.
	err = s.UpdateSystemUpdate(ctx, name, incusosapi.SystemUpdate{
		Config: incusosapi.SystemUpdateConfig{
			AutoReboot:     false,
			Channel:        server.Channel,
			CheckFrequency: "never",
		},
	})
	if err != nil {
		return fmt.Errorf("Failed to enforce update channel for server %q: %w", server.Name, err)
	}

	if updateRequest.OS.TriggerUpdate {
		err = s.client.UpdateOS(ctx, *server, updateRequest.OSOnly)
		if err != nil {
			previousServer.StatusInternal.Update.Fail(s.now(), provisioning.ServerUpdateStepUpdate, err)

			return fmt.Errorf("Failed to update the OS of server %q by name: %w", name, err)
		}
	}

	for _, application := range applications {
		err = s.client.UpdateApplication(ctx, *server, application)
		if err != nil {
			previousServer.StatusInternal.Update.Fail(s.now(), provisioning.ServerUpdateStepUpdate, err)

			return fmt.Errorf("Failed to update application %q of server %q by name: %w", application, name, err)
		}
	}

	reverter.Success()

	server.SignalLifecycleEvent(s.signalLifecycleEventDelay)

	return nil
}

func (s *serverService) FactoryResetByName(ctx context.Context, name string, tokenID *uuid.UUID, tokenSeedName *string, force bool) error {
	if name == "" {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server name cannot be empty")
	}

	if tokenSeedName != nil && tokenID == nil {
		return domain.NewValidationErrf("Token seed %q requires a token", *tokenSeedName)
	}

	server, err := s.repo.GetByName(ctx, name)
	if err != nil {
		return fmt.Errorf("Failed to get server %q: %w", name, err)
	}

	if server.Type == api.ServerTypeOperationsCenter {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q runs the Operations Center itself, a factory reset is not permitted", name)
	}

	if server.Type.IsIncus() && server.Cluster != nil && !force {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, api.ErrorReasonServerIsClusterMember, "Server %q is a member of cluster %q, a factory reset of a cluster member is not permitted", name, *server.Cluster).
			WithHintf("Remove the server from the cluster first. This also factory resets the server.").
			WithDetail("server", name).
			WithDetail("cluster", *server.Cluster)
	}

	err = s.client.Ping(ctx, server)
	if err != nil {
		return fmt.Errorf("Pre factory reset connection test to server %q: %w", name, err)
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
			Description:   fmt.Sprintf("Factory reset of server %q", name),
			UsesRemaining: 1,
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
		for _, application := range server.VersionData.Applications {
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

	err = seed.ApplyTrustedClientCertificates(config.GetSecurity().TrustedTLSClientCertificates)
	if err != nil {
		return fmt.Errorf("Pre factory reset failed to apply the trusted client certificates: %w", err)
	}

	providerConfig, err := s.tokenSvc.GetTokenProviderConfig(ctx, *tokenID)
	if err != nil {
		return fmt.Errorf("Pre factory reset failed to get provider config: %w", err)
	}

	// TODO: First try with allowTPMResetFailure = false and later retry with true, if an error occurs. Print an warning in this case.
	err = s.client.SystemFactoryReset(ctx, server, false, seed, *providerConfig)
	if err != nil {
		return fmt.Errorf("Factory reset on server %s: %w", server.Name, err)
	}

	err = s.repo.DeleteByName(ctx, name)
	if err != nil {
		return fmt.Errorf("Factory reset failed to remove server from inventory: %w", err)
	}

	s.warning.RemoveByEntity(ctx, "server", name)

	return nil
}

func (s *serverService) GetSystemLogging(ctx context.Context, name string) (provisioning.ServerSystemLogging, error) {
	server, err := s.GetByName(ctx, name)
	if err != nil {
		return provisioning.ServerSystemLogging{}, fmt.Errorf("Failed to get server %q by name: %w", name, err)
	}

	loggingConfig, err := s.client.GetSystemLogging(ctx, *server)
	if err != nil {
		return provisioning.ServerSystemLogging{}, fmt.Errorf("Failed to get logging config for server %q: %w", name, err)
	}

	return loggingConfig, nil
}

func (s *serverService) UpdateSystemLogging(ctx context.Context, name string, loggingConfig provisioning.ServerSystemLogging) error {
	server, err := s.GetByName(ctx, name)
	if err != nil {
		return fmt.Errorf("Failed to get server %q by name: %w", name, err)
	}

	err = s.client.UpdateSystemLogging(ctx, *server, loggingConfig)
	if err != nil {
		return fmt.Errorf("Failed to update logging config for server %q: %w", name, err)
	}

	return nil
}

func (s *serverService) GetSystemKernel(ctx context.Context, name string) (provisioning.ServerSystemKernel, error) {
	server, err := s.GetByName(ctx, name)
	if err != nil {
		return provisioning.ServerSystemKernel{}, fmt.Errorf("Failed to get server %q by name: %w", name, err)
	}

	kernelConfig, err := s.client.GetSystemKernel(ctx, *server)
	if err != nil {
		return provisioning.ServerSystemKernel{}, fmt.Errorf("Failed to get kernel config for server %q: %w", name, err)
	}

	return kernelConfig, nil
}

func (s *serverService) UpdateSystemKernel(ctx context.Context, name string, kernelConfig provisioning.ServerSystemKernel) error {
	server, err := s.GetByName(ctx, name)
	if err != nil {
		return fmt.Errorf("Failed to get server %q by name: %w", name, err)
	}

	err = s.client.UpdateSystemKernel(ctx, *server, kernelConfig)
	if err != nil {
		return fmt.Errorf("Failed to update kernel config for server %q: %w", name, err)
	}

	return nil
}

func (s *serverService) AddApplication(ctx context.Context, name string, applicationName string) error {
	server, err := s.GetByName(ctx, name)
	if err != nil {
		return fmt.Errorf("Failed to get server %q by name: %w", name, err)
	}

	err = s.client.AddApplication(ctx, *server, applicationName)
	if err != nil {
		return fmt.Errorf("Failed to add application %q to server %q: %w", applicationName, name, err)
	}

	return nil
}

func (s *serverService) RestartApplication(ctx context.Context, name string, applicationName string) error {
	server, err := s.GetByName(ctx, name)
	if err != nil {
		return fmt.Errorf("Failed to get server %q by name: %w", name, err)
	}

	err = s.client.RestartApplication(ctx, *server, applicationName)
	if err != nil {
		return fmt.Errorf("Failed to restart application %q on server %q: %w", applicationName, name, err)
	}

	return nil
}

// ResyncByName implements the provisioning.InventorySyncer interface. Since we sync a server
// resource, the cluster name (2nd argument) is not relevant and we purely
// rely on the Source.Name attribute from the LifecycleEvent to determine
// the target server.
func (s *serverService) ResyncByName(ctx context.Context, _ string, event domain.LifecycleEvent) error {
	if event.ResourceType != domain.ResourceTypeServer {
		return nil
	}

	name := event.Source.Name

	server, err := s.GetByName(ctx, name)
	if err != nil {
		return fmt.Errorf("Failed to get server %q by name: %w", name, err)
	}

	switch event.Operation {
	case domain.LifecycleOperationEvacuate:
		err = s.handleMaintenanceUpdate(ctx, server, api.InMaintenanceEvacuated)

	case domain.LifecycleOperationRestore:
		err = s.handleMaintenanceUpdate(ctx, server, api.NotInMaintenance)

	case domain.LifecycleOperationUpdate:
		err = s.PollServer(ctx, *server, true)

	default:
	}

	if err != nil {
		return fmt.Errorf("Failed to resync server %q by name: %w", name, err)
	}

	return nil
}

func (s *serverService) handleMaintenanceUpdate(ctx context.Context, server *provisioning.Server, inMaintenance api.InMaintenanceState) error {
	if !server.Type.IsIncus() {
		return nil
	}

	name := server.Name

	// If restoring is happening outside of a rolling cluster update, skip post restore phase.
	skipPostRestore := false
	if server.Cluster != nil {
		cluster, err := s.clusterSvc.GetByName(ctx, *server.Cluster)
		if err != nil {
			return fmt.Errorf("Failed to get cluster for server %q: %w", name, err)
		}

		skipPostRestore = !cluster.IsUpdateInProgress()
	}

	// The callback of the step reports its outcome at almost the same time. Read
	// the server again in the transaction, so the outcome is not overwritten.
	err := transaction.Do(ctx, func(ctx context.Context) error {
		var err error

		server, err = s.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q by name: %w", name, err)
		}

		if skipPostRestore {
			server.StatusDetail = api.ServerStatusDetailNone
			server.LastStatusUpdated = s.now()
		}

		s.applyMaintenanceState(server, inMaintenance)

		return s.repo.Update(ctx, *server)
	})
	if err != nil {
		return fmt.Errorf("Failed to update servers in maintenance state: %w", err)
	}

	server.SignalLifecycleEvent(s.signalLifecycleEventDelay)

	return nil
}

// applyMaintenanceState records the maintenance state, which Incus has reported
// for the server.
func (s *serverService) applyMaintenanceState(server *provisioning.Server, inMaintenance api.InMaintenanceState) {
	if inMaintenance == api.InMaintenanceEvacuated {
		server.StatusDetail = api.ServerStatusDetailNone
		server.LastStatusUpdated = s.now()
	}

	// Releasing the claim here keeps it atomic with the maintenance state, that
	// settles it.
	switch inMaintenance {
	case api.InMaintenanceEvacuated:
		server.StatusInternal.Update.Release(provisioning.ServerUpdateStepEvacuate)

	case api.NotInMaintenance:
		server.StatusInternal.Update.Release(provisioning.ServerUpdateStepRestore)
		server.StatusInternal.Update.ObserveInService(s.now())
	}

	for i := range server.VersionData.Applications {
		if domain.IsApplicationNameIncusKind(server.VersionData.Applications[i].Name) {
			server.VersionData.Applications[i].InMaintenance = inMaintenance
			break
		}
	}
}

func (s *serverService) GetChangelogByName(ctx context.Context, name string) (api.UpdateChangelog, error) {
	server, err := s.GetByName(ctx, name)
	if err != nil {
		return api.UpdateChangelog{}, fmt.Errorf("Failed to get server %q: %w", name, err)
	}

	if server.VersionData.OS.AvailableVersion == nil || *server.VersionData.OS.AvailableVersion == "" || *server.VersionData.OS.AvailableVersion == server.VersionData.OS.Version {
		return api.UpdateChangelog{}, nil
	}

	updates, err := s.updateSvc.GetAllWithFilter(ctx, provisioning.UpdateFilter{
		Channel: new(server.Channel),
	})
	if err != nil {
		return api.UpdateChangelog{}, fmt.Errorf("Failed to get updates for channel %q: %w", server.Channel, err)
	}

	var (
		availableUpdateID uuid.UUID
		currentUpdateID   uuid.UUID
	)
	for _, update := range updates {
		if update.Version == server.VersionData.OS.Version {
			currentUpdateID = update.UUID
		}

		if update.Version == *server.VersionData.OS.AvailableVersion {
			availableUpdateID = update.UUID
		}
	}

	architecture := images.UpdateFileArchitecture(server.HardwareData.CPU.Architecture)
	_, ok := images.UpdateFileArchitectures[architecture]
	if !ok || architecture == images.UpdateFileArchitectureUndefined {
		architecture = images.UpdateFileArchitecture64BitX86
	}

	changelog, err := s.updateSvc.GetChangelog(ctx, availableUpdateID, currentUpdateID, architecture)
	if err != nil {
		return api.UpdateChangelog{}, fmt.Errorf("Failed to get changelog for update %s: %w", updates[0].UUID.String(), err)
	}

	changelog.Channel = server.Channel

	return changelog, nil
}

func (s *serverService) PollServer(ctx context.Context, server provisioning.Server, updateServerConfiguration bool) error {
	log := slog.With(slog.String("name", server.Name), slog.String("url", server.ConnectionURL))

	if transaction.IsActive(ctx) {
		log.WarnContext(ctx, "serverService.PollServer is called inside of a DB transaction", slog.Bool("update_server_configuration", updateServerConfiguration), logger.AddStacktrace())
	}

	var err error
	signalLifecycle := false

	scope := api.WarningScope{
		Scope:      "poll_server",
		EntityType: "server",
		Entity:     server.Name,
	}

	connTestErr := s.connectionTestWithCertificateUpdate(ctx, server, log)
	if connTestErr != nil {
		var retryableErr domain.ErrRetryable
		if errors.As(connTestErr, &retryableErr) {
			// Query the server again for updating in a transaction.
			var updateServer *provisioning.Server

			resyncBMC := false

			err = transaction.Do(ctx, func(ctx context.Context) error {
				var err error

				updateServer, err = s.repo.GetByName(ctx, server.Name)
				if err != nil {
					return err
				}

				log = log.With(slog.Any("status", server.Status))
				switch updateServer.Status {
				case api.ServerStatusUnknown:
					s.emitServerWarning(ctx, server.Name, warning.NewWarning(
						api.WarningTypeUnreachable,
						scope,
						"Server connection test failed (status unknown)",
					))

				case api.ServerStatusPending:
					return fmt.Errorf("still pending: %w", connTestErr)

				case api.ServerStatusReady:
					s.emitServerWarning(ctx, server.Name, warning.NewWarning(
						api.WarningTypeUnreachable,
						scope,
						"Server connection test failed (status ready)",
					))

					updateServer.Status = api.ServerStatusOffline
					updateServer.StatusDetail = api.ServerStatusDetailOfflineUnresponsive
					updateServer.LastStatusUpdated = s.now()
					err = s.repo.Update(ctx, *updateServer)
					if err != nil {
						return err
					}

					signalLifecycle = true

				case api.ServerStatusOffline:
					log = log.With(slog.Any("status_detail", updateServer.StatusDetail))
					switch updateServer.StatusDetail {
					case api.ServerStatusDetailOfflineRebooting:
						return fmt.Errorf("still rebooting: %w", connTestErr)

					case api.ServerStatusDetailOfflineShutdown:
						log.DebugContext(ctx, "Server connection test failed")

					case api.ServerStatusDetailOfflineUnresponsive:
						s.emitServerWarning(ctx, server.Name, warning.NewWarning(
							api.WarningTypeUnreachable,
							scope,
							"Server connection test failed (offline unresponsive)",
						))
					}

					resyncBMC = server.BMCConfig.HasBMC() && server.BMCData.ServerPowerState != "Off"
				}

				return nil
			})
			if err != nil {
				return err
			}

			if resyncBMC {
				err = s.resyncBMCData(ctx, server)
				if err != nil {
					log.WarnContext(ctx, "Failed to update BMC data for offline server", logger.Err(err))
				}
			}

			if signalLifecycle {
				updateServer.SignalLifecycleEvent(s.signalLifecycleEventDelay)
			}

			return nil
		}

		return connTestErr
	}

	s.warning.RemoveStale(ctx, scope, nil)

	if server.BMCConfig.HasBMC() && server.BMCData.ServerPowerState != "On" {
		err = s.resyncBMCData(ctx, server)
		if err != nil {
			log.WarnContext(ctx, "Failed to update BMC data for online server", logger.Err(err))
		}
	}

	err = s.client.IsReady(ctx, server)
	if err != nil {
		return err
	}

	if server.Status == api.ServerStatusOffline &&
		server.StatusDetail == api.ServerStatusDetailOfflineRebooting &&
		server.LastStatusUpdated.After(s.now().Add(-s.rebootStatusUpdateGracePeriod)) {
		return domain.NewRetryableErr(fmt.Errorf("still rebooting (in reboot grace period)"))
	}

	var hardwareData api.HardwareData
	var osData api.OSData
	var versionData api.ServerVersionData
	var versionDataAt time.Time
	var serverType api.ServerType
	var serverConnectionURL string
	if updateServerConfiguration {
		hardwareData, err = s.client.GetResources(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get resources from server %q: %w", server.Name, err)
		}

		osData, err = s.client.GetOSData(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get os data from server %q: %w", server.Name, err)
		}

		// A cluster member keeps the connection URL it registered itself.
		if !s.isOperationsCenterMember(server) {
			serverConnectionURL, err = provisioning.DetermineManagementRoleURL(osData)
			if err != nil {
				serverConnectionURL = ""

				s.emitServerWarning(
					ctx,
					server.Name,
					warning.NewWarningFromError(
						api.WarningTypeManagementAddressMissing,
						scope,
						err,
						"Failed to determine the connection URL of the server, keeping %q", server.ConnectionURL,
					),
				)
			}
		}

		versionDataAt = s.now()
		versionData, err = s.client.GetVersionData(ctx, server)
		if err != nil {
			return fmt.Errorf("Failed to get version data from server %q: %w", server.Name, err)
		}

		if server.Channel != versionData.UpdateChannel {
			s.emitServerWarning(
				ctx,
				server.Name,
				warning.NewWarning(
					api.WarningTypeUpdateChannelMismatch,
					scope,
					fmt.Sprintf("Update channel %q reported by server does not match expected update channel %q", versionData.UpdateChannel, server.Channel),
				),
			)
		}

		// For now, we ignore the error and we are fine to persist type "unknown",
		// if we are not able to determine the server type.
		serverType, _ = s.client.GetServerType(ctx, server)

		if server.Type != api.ServerTypeOperationsCenter && serverType != api.ServerTypeOperationsCenter {
			certificateScope := api.WarningScope{
				Scope:      "server_certificate_sync",
				EntityType: "server",
				Entity:     server.Name,
			}

			// A failed sync must not fail the poll. The next poll retries it.
			err = s.reconcileServerCertificate(ctx, server)
			if err != nil {
				s.emitServerWarning(
					ctx,
					server.Name,
					warning.NewWarningFromError(
						api.WarningTypeServerCertificateSyncFailed,
						certificateScope,
						err,
						"Failed to update the server certificate of Operations Center on server %q", server.Name,
					),
				)
			} else {
				s.warning.RemoveStale(ctx, certificateScope, nil)
			}
		}
	}

	// The scriptlet calls the server API, so it runs before the transaction.
	runServerRegistrationScriptlet := server.Status == api.ServerStatusPending && server.StatusDetail == api.ServerStatusDetailPendingRegistering

	if runServerRegistrationScriptlet {
		// Concurrent polls of the same server must not run the scriptlet twice.
		if !s.beginServerRegistration(server.Name) {
			return domain.NewRetryableErr(fmt.Errorf("Registration of server %q is in progress", server.Name))
		}

		defer s.endServerRegistration(server.Name)

		// The passed server may be outdated. Another poll may have completed the registration.
		currentServer, err := s.repo.GetByName(ctx, server.Name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q before server registration scriptlet: %w", server.Name, err)
		}

		runServerRegistrationScriptlet = currentServer.Status == api.ServerStatusPending && currentServer.StatusDetail == api.ServerStatusDetailPendingRegistering
	}

	var scriptletInput provisioning.Server
	var scriptedServer provisioning.Server
	if runServerRegistrationScriptlet {
		scriptletInput = server
		scriptletInput.Status = api.ServerStatusReady
		scriptletInput.StatusDetail = api.ServerStatusDetailNone

		if updateServerConfiguration {
			scriptletInput.HardwareData = hardwareData
			scriptletInput.OSData = osData
			scriptletInput.VersionData = versionData
			scriptletInput.Type = serverType

			if serverConnectionURL != "" {
				scriptletInput.ConnectionURL = serverConnectionURL
			}
		}

		scriptedServer = s.runServerRegistrationScriptlet(ctx, scriptletInput)
	}

	var updatedServer provisioning.Server

	// Perform the update of the server in a transaction in order to respect
	// potential updates, that happened since we queried for the list of servers
	// in pending state.
	err = transaction.Do(ctx, func(ctx context.Context) error {
		server, err := s.GetByName(ctx, server.Name)
		if err != nil {
			return err
		}

		// Another poll may have completed the registration while the scriptlet was running.
		applyServerRegistrationScriptlet := runServerRegistrationScriptlet &&
			server.Status == api.ServerStatusPending && server.StatusDetail == api.ServerStatusDetailPendingRegistering

		server.LastSeen = s.now()

		// An evacuation can have completed after the version data was fetched.
		versionDataOutdated := server.LastStatusUpdated.After(versionDataAt)

		// Clear status detail, if previous state was not ready, e.g. because
		// of reboot or reconfiguration.
		if server.Status != api.ServerStatusReady {
			runningStatusDetail, stepRunning := server.StatusInternal.Update.RunningStatusDetail(s.now())

			if server.StatusDetail == api.ServerStatusDetailOfflineUnresponsive && stepRunning {
				// The server only missed a poll. It did not reboot. The step still
				// runs. The checks below release it, once it is done.
				server.StatusDetail = runningStatusDetail
			} else {
				// The server is back, so whatever was in flight on it is settled.
				server.StatusInternal.Update.ReleaseAll()
				server.StatusInternal.Update.ClearTriggered()
				server.StatusDetail = api.ServerStatusDetailNone
			}

			server.Status = api.ServerStatusReady
			server.LastStatusUpdated = s.now()
			signalLifecycle = true
		}

		server.Status = api.ServerStatusReady

		// If an evacuation has been triggered, check if the evaucation is done.
		if server.StatusDetail == api.ServerStatusDetailReadyEvacuating {
			for i := range server.VersionData.Applications {
				if domain.IsApplicationNameIncusKind(server.VersionData.Applications[i].Name) {
					if server.VersionData.Applications[i].InMaintenance == api.InMaintenanceEvacuated {
						server.StatusDetail = api.ServerStatusDetailNone
						server.LastStatusUpdated = s.now()
						server.StatusInternal.Update.Release(provisioning.ServerUpdateStepEvacuate)
					}

					break
				}
			}
		}

		// If a restore has been triggered, check if the restore is done.
		if server.StatusDetail == api.ServerStatusDetailReadyRestoring {
			for i := range server.VersionData.Applications {
				if domain.IsApplicationNameIncusKind(server.VersionData.Applications[i].Name) {
					if server.VersionData.Applications[i].InMaintenance == api.NotInMaintenance {
						server.StatusInternal.Update.Release(provisioning.ServerUpdateStepRestore)
					}

					break
				}
			}
		}

		// If restoring is happening outside of a rolling cluster update, skip post restore phase.
		if ptr.From(server.VersionData.InMaintenance) == api.NotInMaintenance &&
			server.StatusDetail == api.ServerStatusDetailReadyRestoring &&
			server.Cluster != nil {
			cluster, err := s.clusterSvc.GetByName(ctx, *server.Cluster)
			if err != nil {
				return fmt.Errorf("Failed to get cluster for server %q: %w", server.Name, err)
			}

			if !cluster.IsUpdateInProgress() {
				server.StatusDetail = api.ServerStatusDetailNone
				server.LastStatusUpdated = s.now()
			}
		}

		// If an update has been triggered, check if an update is still needed.
		// If not, updating is done.
		if server.StatusDetail == api.ServerStatusDetailReadyUpdatingOS ||
			server.StatusDetail == api.ServerStatusDetailReadyUpdatingApplication {
			currentVersionData := server.VersionData

			if updateServerConfiguration {
				freshServer := *server
				freshServer.VersionData = versionData
				freshServer.VersionData.Applications = slices.Clone(versionData.Applications)

				err := s.enrichServerWithVersionDetails(ctx, &freshServer)
				if err != nil {
					return fmt.Errorf("Failed to enrich version data of server %q: %w", server.Name, err)
				}

				currentVersionData = freshServer.VersionData
			}

			// Only the components, the update has been triggered for, decide whether
			// it is done. Updates, which have been triggered before the covered
			// components were recorded, fall back to the aggregate over all of them.
			updatePending := ptr.From(currentVersionData.NeedsUpdate)

			update := server.StatusInternal.Update
			if update != nil && update.Triggered != nil {
				updatePending = update.Triggered.IsPending(currentVersionData)
			}

			if !updatePending {
				server.StatusDetail = api.ServerStatusDetailNone
				server.LastStatusUpdated = s.now()
				update.ClearTriggered()
				update.Release(provisioning.ServerUpdateStepUpdate)
			}
		}

		if updateServerConfiguration {
			server.HardwareData = hardwareData
			server.OSData = osData

			if versionDataOutdated {
				keepIncusInMaintenance(&versionData, server.VersionData)
			}

			server.VersionData = versionData
			server.Type = serverType

			if isIncusInService(versionData) && !versionDataOutdated {
				server.StatusInternal.Update.ObserveInService(s.now())
			}

			// Empty, if the management role address could not be determined, in which
			// case the current connection URL is kept.
			if serverConnectionURL != "" {
				server.ConnectionURL = serverConnectionURL
			}
		}

		if applyServerRegistrationScriptlet {
			// Only apply the fields changed by the scriptlet. This keeps updates,
			// that happened while the scriptlet was running.
			if scriptedServer.Name != scriptletInput.Name {
				err = s.repo.Rename(ctx, server.Name, scriptedServer.Name)
				if err != nil {
					return fmt.Errorf("Failed to rename server %q to %q: %w", server.Name, scriptedServer.Name, err)
				}

				s.warning.RemoveByEntity(ctx, "server", server.Name)

				server.Name = scriptedServer.Name
			}

			if scriptedServer.Description != scriptletInput.Description {
				server.Description = scriptedServer.Description
			}

			if !maps.Equal(scriptedServer.Properties, scriptletInput.Properties) {
				server.Properties = scriptedServer.Properties
			}

			if scriptedServer.ConnectionURL != scriptletInput.ConnectionURL {
				server.ConnectionURL = scriptedServer.ConnectionURL
			}

			if scriptedServer.PublicConnectionURL != scriptletInput.PublicConnectionURL {
				server.PublicConnectionURL = scriptedServer.PublicConnectionURL
			}

			if scriptedServer.Channel != scriptletInput.Channel {
				server.Channel = scriptedServer.Channel
			}
		}

		updatedServer = *server

		return s.repo.Update(ctx, *server)
	})
	if err != nil {
		return err
	}

	if signalLifecycle {
		updatedServer.SignalLifecycleEvent(s.signalLifecycleEventDelay)
	}

	if updateServerConfiguration && updatedServer.Cluster != nil {
		// The poll it self succeeded, a failed reconciliation is retried with the next poll.
		err = s.ReconcileMeshTunnelLocalAddress(ctx, updatedServer)
		if err != nil {
			log.WarnContext(ctx, "Failed to reconcile the source address of the internal mesh network", logger.Err(err))
		}
	}

	return nil
}

// ReconcileMeshTunnelLocalAddress ensures, that the source address of the internal mesh
// network of the given clustered server is pinned to an address of its mesh interface.
func (s *serverService) ReconcileMeshTunnelLocalAddress(ctx context.Context, server provisioning.Server) error {
	if server.Cluster == nil {
		return nil
	}

	// Updating the network recreates the tunnel, therefore process one server per cluster
	// at a time. A skipped server is processed with its next poll.
	if !s.beginMeshTunnelReconcile(server) {
		return nil
	}

	defer s.endMeshTunnelReconcile(server)

	incusClient, err := s.client.IncusClient(ctx, server)
	if err != nil {
		return fmt.Errorf("Failed to get incus client instance for server %q: %w", server.Name, err)
	}

	incusClient = incusClient.UseTarget(server.Name)

	network, etag, err := incusClient.GetNetwork(provisioning.MeshNetworkName)
	if err != nil {
		// Clusters without the internal mesh network are not managed.
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}

		return fmt.Errorf("Failed to get network %q on server %q: %w", provisioning.MeshNetworkName, server.Name, err)
	}

	// The network is still being created by the provisioner.
	if network.Status != incusapi.NetworkStatusCreated {
		return nil
	}

	// Never unset the address, the interface might just be in the process of being reconfigured.
	localAddresses := provisioning.MeshTunnelLocalAddresses(server.OSData, network.Config[provisioning.MeshTunnelInterfaceKey])
	if len(localAddresses) == 0 {
		return nil
	}

	// Keep the current address as long as it is a usable address of the mesh interface.
	currentIP := net.ParseIP(network.Config[provisioning.MeshTunnelLocalKey])
	if currentIP != nil && slices.Contains(localAddresses, currentIP.String()) {
		return nil
	}

	network.Config[provisioning.MeshTunnelLocalKey] = localAddresses[0]

	err = incusClient.UpdateNetwork(provisioning.MeshNetworkName, network.NetworkPut, etag)
	if err != nil {
		return fmt.Errorf("Failed to set %q of network %q on server %q: %w", provisioning.MeshTunnelLocalKey, provisioning.MeshNetworkName, server.Name, err)
	}

	slog.InfoContext(ctx, "Pinned the source address of the internal mesh network", slog.String("server", server.Name), slog.String("address", localAddresses[0]))

	return nil
}

// beginMeshTunnelReconcile reports, whether no other server of the same cluster is currently being processed.
func (s *serverService) beginMeshTunnelReconcile(server provisioning.Server) bool {
	s.meshTunnelMu.Lock()
	defer s.meshTunnelMu.Unlock()

	_, ok := s.meshTunnelInFlight[*server.Cluster]
	if ok {
		return false
	}

	if s.meshTunnelInFlight == nil {
		s.meshTunnelInFlight = map[string]struct{}{}
	}

	s.meshTunnelInFlight[*server.Cluster] = struct{}{}

	return true
}

func (s *serverService) endMeshTunnelReconcile(server provisioning.Server) {
	s.meshTunnelMu.Lock()
	defer s.meshTunnelMu.Unlock()

	delete(s.meshTunnelInFlight, *server.Cluster)
}

func (s *serverService) beginServerRegistration(name string) bool {
	s.registrationMu.Lock()
	defer s.registrationMu.Unlock()

	_, ok := s.registrationInFlight[name]
	if ok {
		return false
	}

	if s.registrationInFlight == nil {
		s.registrationInFlight = map[string]struct{}{}
	}

	s.registrationInFlight[name] = struct{}{}

	return true
}

func (s *serverService) endServerRegistration(name string) {
	s.registrationMu.Lock()
	defer s.registrationMu.Unlock()

	delete(s.registrationInFlight, name)
}

func (s *serverService) runServerRegistrationScriptlet(ctx context.Context, server provisioning.Server) provisioning.Server {
	scope := api.WarningScope{
		Scope:      "poll_server",
		EntityType: "server",
		Entity:     server.Name,
	}

	scriptedServer := server
	scriptedServer.Properties = maps.Clone(server.Properties)

	err := s.scriptlet.ServerRegistrationRun(ctx, &scriptedServer)
	if err != nil {
		s.emitServerWarning(
			ctx,
			server.Name,
			warning.NewWarningFromError(
				api.WarningTypeServerRegistrationScriptletFailed,
				scope,
				err,
				"Failed to run server registration scriptlet",
			),
		)

		return server
	}

	s.warning.RemoveStale(ctx, scope, nil)

	return scriptedServer
}

// emitServerWarning checks the server after the emit. A delete or rename before the check
// is seen here, a later one removes the warning itself.
func (s *serverService) emitServerWarning(ctx context.Context, name string, w warning.Warning) {
	s.warning.Emit(ctx, w)

	// In a transaction, the warning is recorded after the commit.
	_ = transaction.AfterCommit(ctx, func(ctx context.Context) error {
		ctx = logger.DetachedContext(ctx)

		_, err := s.repo.GetByName(ctx, name)
		if errors.Is(err, domain.ErrNotFound) {
			s.warning.RemoveByEntity(ctx, "server", name)
		}

		return nil
	})
}

func (s *serverService) connectionTestWithCertificateUpdate(ctx context.Context, server provisioning.Server, log *slog.Logger) error {
	// Since we re-try frequently, we only grant a short timeout for the
	// connection attept.
	ctxWithTimeout, cancelFunc := context.WithTimeout(ctx, 1*time.Second)
	err := s.client.Ping(ctxWithTimeout, server)
	cancelFunc()

	var urlErr *url.Error
	if errors.As(err, &urlErr) {
	refreshAttempt:
		switch urlErr.Unwrap().(type) {
		case *tls.CertificateVerificationError:
			// If the servers certificates authority can not be verified it might be,
			// that the cluster now has a publicly valid certificate.
			//
			// There are two main cases to distinguish:
			//
			//   1. Clustered Incus
			//   2. Standalone non Incus server (currently only Migration Manager)
			//
			// For the first case, clustered Incus, the following preconditions have
			// to be met:
			//
			//   - There is tls.CertificateVerificationError
			//   - The server is part of a cluster
			//   - The cluster has a pinned certificate set
			//
			// If the preconditions hold, retry connection with cluster certificate
			// empty to test the cluster's certificate against the system root
			// certificates. If this is successful, reset the cluster's certificate
			// in the DB to empty, causing subsequent connection attempts to rely
			// on the system root certificates.
			//
			// For the second case, standalone non Incus server, the following
			// preconditions have to be met:
			//
			//   - The server has a public connection URL configured
			//
			// If the preconditions hold, retry connection with server certificate
			// empty and connect to the public connection URL to test the server's
			// certificate against the system root certificates. If this is
			// successful, update the servers certificate in the DB, causing
			// subsequent connection attempts to verify against the new certificate.

			// Since we re-try frequently, we only grant a short timeout for the
			// connection attept.
			ctxWithTimeout, cancelFunc = context.WithTimeout(ctx, 5*time.Second)
			defer cancelFunc()

			isClusteredIncus := server.Cluster != nil && server.ClusterCertificate != nil && *server.ClusterCertificate != ""
			// The members of this cluster present the cluster certificate while their records hold their own.
			isStandaloneNonIncusServerWithPublicConnectionURL := server.Cluster == nil && !server.Type.IsIncus() && !s.isOperationsCenterMember(server) && server.PublicConnectionURL != ""

			switch {
			case isClusteredIncus: // case 1, clustered Incus with cluster certificate set
				server.ClusterCertificate = nil

				retryErr := s.client.Ping(ctxWithTimeout, server)
				cancelFunc()
				if retryErr != nil {
					// Ping without pinned certificate failed, keep the original error.
					break refreshAttempt
				}

				retryErr = transaction.Do(ctx, func(ctx context.Context) error {
					cluster, retryErr := s.clusterSvc.GetByName(ctx, *server.Cluster)
					if retryErr != nil {
						return fmt.Errorf("Failed to get cluster for server %q: %w", server.Name, retryErr)
					}

					cluster.Certificate = nil

					retryErr = s.clusterSvc.Update(ctx, *cluster, false)
					if retryErr != nil {
						return fmt.Errorf("Failed to update cluster's certificate for server %q: %w", server.Name, retryErr)
					}

					return nil
				})
				if retryErr != nil {
					// The clusters certificate has passed validation against system root
					// certificates but we failed to update the cluster record in the DB.
					return retryErr
				}

			case isStandaloneNonIncusServerWithPublicConnectionURL: // case 2, standalone non Incus server
				peerCertificate, retryErr := s.client.GetPublicCertificate(ctxWithTimeout, server.PublicConnectionURL)
				if retryErr != nil {
					// Connection to public connection URL failed. This can be a network
					// issue, an invalid or unreachable public connection URL, a
					// certificate error or a connection without TLS. We don't care about
					// the root cause in this case and break the refresh attempt and keep
					// the original error.
					log.DebugContext(ctx, "Refresh certificate connection attempt to public connection URL failed", logger.Err(retryErr))
					break refreshAttempt
				}

				serverCert := certificate.EncodeToPEM(peerCertificate.Raw)

				retryErr = transaction.Do(ctx, func(ctx context.Context) error {
					updateServer, err := s.repo.GetByName(ctx, server.Name)
					if err != nil {
						return err
					}

					updateServer.Certificate = &serverCert
					updateServer.LastSeen = s.now()

					return s.repo.Update(ctx, *updateServer)
				})
				if retryErr != nil {
					return retryErr
				}

			default:
				// neither case 1 nor case 2, don't attempt to refresh certificate
				break refreshAttempt
			}

			// Successfully updated the servers's or the cluster's certificate, the
			// original error has been mitigated, so we can clear it.
			err = nil
		}
	}

	return domain.NewRetryableErr(err)
}

func (s *serverService) ResyncBMCData(ctx context.Context) error {
	servers, err := s.repo.GetAll(ctx)
	if err != nil {
		return fmt.Errorf("Failed to get servers for BMC resync: %w", err)
	}

	var errs []error
	for _, server := range servers {
		err = s.resyncBMCData(ctx, server)
		if err != nil {
			errs = append(errs, fmt.Errorf("Failed to update bmc data for server %q: %w", server.Name, err))
			continue
		}
	}

	if len(errs) > 0 {
		return errors.Join(errs...)
	}

	return nil
}

func (s *serverService) resyncBMCData(ctx context.Context, server provisioning.Server) error {
	if !server.BMCConfig.HasBMC() {
		return nil
	}

	client, ok := s.bmcServerClients[server.BMCConfig.APIType]
	if !ok {
		//domain-errors:internal Programmer error, the BMC API type is not handled.
		return fmt.Errorf("Failed to get BMC server client for type %q", server.BMCConfig.APIType)
	}

	// Collecting the BMC data is bounded, so a BMC, that accepts the connection
	// and then stops answering, does not park its caller.
	collectCtx, cancel := context.WithTimeout(ctx, config.BMCDataRefreshTimeout)
	defer cancel()

	details, err := client.GetData(collectCtx, server)
	if err != nil {
		return fmt.Errorf("Failed to get BMC data from %q: %w", server.Name, err)
	}

	err = transaction.Do(ctx, func(ctx context.Context) error {
		server, err := s.repo.GetByName(ctx, server.Name)
		if err != nil {
			return err
		}

		// A part, the BMC could not report this round, keeps what was observed of
		// it before and stays named as not collected. The stored data is then at
		// worst out of date, rather than claiming a server without virtual media,
		// without a TPM and powered off, none of which the BMC ever said.
		details = details.CarryOver(server.BMCData)

		details.LastUpdated = s.now()
		if details.ServerUUID != "" {
			server.SystemUUID = &details.ServerUUID
			server.NormalizeIdentifiers()
		}

		server.BMCData = details

		err = s.repo.Update(ctx, *server)
		if err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("Failed to update bmc data for server %q: %w", server.Name, err)
	}

	return nil
}

func (s *serverService) SyncCluster(ctx context.Context, clusterName string) error {
	return nil
}

func (s *serverService) getServerAndBMCClientByName(ctx context.Context, name string) (*provisioning.Server, provisioning.BMCServerClientPort, error) {
	if name == "" {
		return nil, nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server name cannot be empty")
	}

	server, err := s.repo.GetByName(ctx, name)
	if err != nil {
		return nil, nil, fmt.Errorf("Failed to get server %q by name: %w", name, err)
	}

	if !server.BMCConfig.HasBMC() {
		return nil, nil, errNoBMCConfigured(server.Name)
	}

	client, ok := s.bmcServerClients[server.BMCConfig.APIType]
	if !ok {
		//domain-errors:internal Programmer error, the BMC API type is not handled.
		return nil, nil, fmt.Errorf("Failed to get BMC server client for type %q", server.BMCConfig.APIType)
	}

	return server, client, nil
}

func errNoBMCConfigured(name string) error {
	return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q has no BMC configured", name).
		WithHintf("Configure the BMC of the server first.").
		WithDetail("server", name)
}

func (s *serverService) BMCRefreshByName(ctx context.Context, name string) error {
	if name == "" {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server name cannot be empty")
	}

	server, err := s.repo.GetByName(ctx, name)
	if err != nil {
		return fmt.Errorf("Failed to get server %q by name: %w", name, err)
	}

	err = s.resyncBMCData(ctx, *server)
	if err != nil {
		return fmt.Errorf("Failed to trigger BMC data refresh of server %q: %w", server.Name, err)
	}

	return nil
}

func (s *serverService) BMCServerPowerOnByName(ctx context.Context, name string, force bool) error {
	_, err := s.bmcServerPowerOnByName(ctx, name, force, true)

	return err
}

// bmcServerPowerOnByName returns the task monitor instead of awaiting it in the background, if wait is false.
func (s *serverService) bmcServerPowerOnByName(ctx context.Context, name string, force bool, wait bool) (*provisioning.BMCTaskMonitor, error) {
	server, client, err := s.getServerAndBMCClientByName(ctx, name)
	if err != nil {
		return nil, err
	}

	taskMonitor, err := client.ServerPowerOn(ctx, *server, force)
	if err != nil {
		return nil, fmt.Errorf("Failed to trigger power on of server %q via BMC: %w", server.Name, err)
	}

	if !wait {
		return taskMonitor, nil
	}

	s.runInBackground(ctx, func(ctx context.Context) {
		err := waitForBMCTask(ctx, client, *server, taskMonitor)
		if err != nil {
			slog.WarnContext(ctx, "Failed to wait for task monitor to complete after server power on operation", logger.Err(err))
		}

		err = s.resyncBMCData(ctx, *server)
		if err != nil {
			slog.WarnContext(ctx, "Resync of BMC data after power on failed", logger.Err(err), slog.String("name", server.Name))
		}
	})

	return nil, nil
}

func (s *serverService) BMCServerPowerOffByName(ctx context.Context, name string, force bool) error {
	_, err := s.bmcServerPowerOffByName(ctx, name, force, true)

	return err
}

// bmcServerPowerOffByName returns the task monitor instead of awaiting it in the background, if wait is false.
func (s *serverService) bmcServerPowerOffByName(ctx context.Context, name string, force bool, wait bool) (*provisioning.BMCTaskMonitor, error) {
	server, client, err := s.getServerAndBMCClientByName(ctx, name)
	if err != nil {
		return nil, err
	}

	taskMonitor, err := client.ServerPowerOff(ctx, *server, force)
	if err != nil {
		return nil, fmt.Errorf("Failed to trigger power off of server %q via BMC: %w", server.Name, err)
	}

	if !wait {
		return taskMonitor, nil
	}

	s.runInBackground(ctx, func(ctx context.Context) {
		err := waitForBMCTask(ctx, client, *server, taskMonitor)
		if err != nil {
			slog.WarnContext(ctx, "Failed to wait for task monitor to complete after server power off operation", logger.Err(err))
		}

		err = s.resyncBMCData(ctx, *server)
		if err != nil {
			slog.WarnContext(ctx, "Resync of BMC data after power off failed", logger.Err(err), slog.String("name", server.Name))
		}
	})

	return nil, nil
}

func (s *serverService) BMCServerRestartByName(ctx context.Context, name string, force bool) error {
	_, err := s.bmcServerRestartByName(ctx, name, force, true)

	return err
}

// bmcServerRestartByName returns the task monitor instead of discarding it, if wait is false.
func (s *serverService) bmcServerRestartByName(ctx context.Context, name string, force bool, wait bool) (*provisioning.BMCTaskMonitor, error) {
	server, client, err := s.getServerAndBMCClientByName(ctx, name)
	if err != nil {
		return nil, err
	}

	taskMonitor, err := client.ServerRestart(ctx, *server, force)
	if err != nil {
		return nil, fmt.Errorf("Failed to trigger restart of server %q via BMC: %w", server.Name, err)
	}

	if !wait {
		return taskMonitor, nil
	}

	return nil, nil
}

func (s *serverService) BMCServerSetLocationIndicatorByName(ctx context.Context, name string, active bool) error {
	server, client, err := s.getServerAndBMCClientByName(ctx, name)
	if err != nil {
		return err
	}

	err = client.ServerSetLocationIndicator(ctx, *server, active)
	if err != nil {
		return fmt.Errorf("Failed to set location indicator LED of server %q via BMC: %w", server.Name, err)
	}

	err = s.resyncBMCData(ctx, *server)
	if err != nil {
		slog.WarnContext(ctx, "Resync of BMC data after location indicator change failed", logger.Err(err), slog.String("name", server.Name))
	}

	return nil
}

func (s *serverService) ApplyBIOSAttributesByName(ctx context.Context, name string, attributes map[string]any) error {
	_, err := s.applyBIOSAttributesByName(ctx, name, attributes, true)

	return err
}

// applyBIOSAttributesByName returns the task monitor instead of awaiting it in the background, if wait is false.
func (s *serverService) applyBIOSAttributesByName(ctx context.Context, name string, attributes map[string]any, wait bool) (*provisioning.BMCTaskMonitor, error) {
	server, client, err := s.getServerAndBMCClientByName(ctx, name)
	if err != nil {
		return nil, err
	}

	taskMonitor, err := client.ApplyBIOSAttributes(ctx, *server, attributes)
	if err != nil {
		return nil, fmt.Errorf("Failed to trigger BIOS attribute application of server %q via BMC: %w", server.Name, err)
	}

	if !wait {
		return taskMonitor, nil
	}

	// The BIOS settings are applied on the next reset of the server, so the task
	// is not awaited synchronously.
	s.runInBackground(ctx, func(ctx context.Context) {
		err := waitForBMCTask(ctx, client, *server, taskMonitor)
		if err != nil {
			slog.WarnContext(ctx, "Failed to wait for task monitor to complete after BIOS attribute application", logger.Err(err), slog.String("name", server.Name))
		}
	})

	return nil, nil
}

// BIOSProfileByName returns the BIOS profiles resolved from the BMC data of the
// server or nil, if no profile matches.
func (s *serverService) BIOSProfileByName(ctx context.Context, name string) (*provisioning.BIOSProfileResolution, error) {
	if name == "" {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server name cannot be empty")
	}

	server, err := s.repo.GetByName(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("Failed to get server %q by name: %w", name, err)
	}

	return s.resolveBIOSProfile(ctx, *server)
}

// ValidateBIOSProfileByName returns the BIOS profiles resolved for the server
// after checking their attributes against the BIOS attribute registry published
// by the BMC of the server. Mismatches are reported as domain.ErrValidation.
func (s *serverService) ValidateBIOSProfileByName(ctx context.Context, name string) (*provisioning.BIOSProfileResolution, error) {
	server, client, err := s.getServerAndBMCClientByName(ctx, name)
	if err != nil {
		return nil, err
	}

	resolution, err := s.resolveBIOSProfile(ctx, *server)
	if err != nil {
		return nil, err
	}

	if resolution == nil {
		return nil, nil
	}

	err = validateDeploymentSettings(resolution.Deployment)
	if err != nil {
		return nil, err
	}

	biosAttributes, err := client.BIOSAttributes(ctx, *server)
	if err != nil {
		return nil, fmt.Errorf("Failed to get BIOS attributes of server %q via BMC: %w", server.Name, err)
	}

	err = resolution.ValidateAgainstBIOSAttributes(biosAttributes)
	if err != nil {
		return nil, fmt.Errorf("Server %q: %w", server.Name, err)
	}

	return resolution, nil
}

func (s *serverService) resolveBIOSProfile(ctx context.Context, server provisioning.Server) (*provisioning.BIOSProfileResolution, error) {
	if s.biosProfile == nil {
		return nil, domain.NewErrorf(domain.ErrNotFound, "", "No source of BIOS profiles is configured")
	}

	resolution, err := s.biosProfile.Resolve(ctx, server)
	if err != nil {
		return nil, fmt.Errorf("Failed to resolve BIOS profiles for server %q: %w", server.Name, err)
	}

	return resolution, nil
}

func (s *serverService) BMCBIOSAttributesByName(ctx context.Context, name string) ([]api.BIOSAttribute, error) {
	server, client, err := s.getServerAndBMCClientByName(ctx, name)
	if err != nil {
		return nil, err
	}

	attributes, err := client.BIOSAttributes(ctx, *server)
	if err != nil {
		return nil, fmt.Errorf("Failed to get BIOS attributes of server %q via BMC: %w", server.Name, err)
	}

	return attributes, nil
}

func (s *serverService) BMCBIOSAttributeByName(ctx context.Context, name string, attributeName string) (api.BIOSAttribute, error) {
	server, client, err := s.getServerAndBMCClientByName(ctx, name)
	if err != nil {
		return api.BIOSAttribute{}, err
	}

	values, err := client.BIOSAttribute(ctx, *server, attributeName)
	if err != nil {
		return api.BIOSAttribute{}, fmt.Errorf("Failed to get acceptable values for BIOS attribute %q of server %q via BMC: %w", attributeName, server.Name, err)
	}

	return values, nil
}

// BMCApplySecureBootCertificatesByName resolves the BIOS profiles of the server
// and reinitializes its UEFI key databases with the certificates of IncusOS.
func (s *serverService) BMCApplySecureBootCertificatesByName(ctx context.Context, name string) error {
	server, client, err := s.getServerAndBMCClientByName(ctx, name)
	if err != nil {
		return err
	}

	var secureBoot api.BIOSSecureBoot

	if s.biosProfile != nil {
		resolution, err := s.resolveBIOSProfile(ctx, *server)
		if err != nil {
			return err
		}

		if resolution != nil {
			secureBoot = resolution.SecureBoot
		}
	}

	_, err = applySecureBootCertificates(ctx, client, *server, secureBoot)

	return err
}

func (s *serverService) applySecureBootCertificatesByName(ctx context.Context, name string, secureBoot api.BIOSSecureBoot) (bool, error) {
	server, client, err := s.getServerAndBMCClientByName(ctx, name)
	if err != nil {
		return false, err
	}

	return applySecureBootCertificates(ctx, client, *server, secureBoot)
}

func applySecureBootCertificates(ctx context.Context, client provisioning.BMCServerClientPort, server provisioning.Server, secureBoot api.BIOSSecureBoot) (bool, error) {
	enrolled, err := client.ApplySecureBootCertificates(ctx, server, secureBoot)
	if err != nil {
		return false, fmt.Errorf("Failed to apply secure boot certificates of server %q via BMC: %w", server.Name, err)
	}

	return enrolled, nil
}

// BMCResetSecureBootKeysByName clears the UEFI key databases of a server, which
// puts it into the secure boot setup mode.
func (s *serverService) BMCResetSecureBootKeysByName(ctx context.Context, name string) error {
	server, client, err := s.getServerAndBMCClientByName(ctx, name)
	if err != nil {
		return err
	}

	reset, taskMonitor, err := resetSecureBootKeys(ctx, client, *server)
	if err != nil {
		return err
	}

	if !reset {
		return nil
	}

	err = waitForBMCTask(ctx, client, *server, taskMonitor)
	if err != nil {
		return fmt.Errorf("Failed to wait for the reset of the secure boot keys of server %q: %w", server.Name, err)
	}

	return s.resyncBMCData(ctx, *server)
}

func (s *serverService) resetSecureBootKeysByName(ctx context.Context, name string) (bool, *provisioning.BMCTaskMonitor, error) {
	server, client, err := s.getServerAndBMCClientByName(ctx, name)
	if err != nil {
		return false, nil, err
	}

	return resetSecureBootKeys(ctx, client, *server)
}

func resetSecureBootKeys(ctx context.Context, client provisioning.BMCServerClientPort, server provisioning.Server) (bool, *provisioning.BMCTaskMonitor, error) {
	reset, taskMonitor, err := client.ResetSecureBootKeys(ctx, server)
	if err != nil {
		return false, nil, fmt.Errorf("Failed to reset the secure boot keys of server %q via BMC: %w", server.Name, err)
	}

	return reset, taskMonitor, nil
}

// secureBootEnrollmentCertificates assembles what the secure boot enrollment
// media of a server enrolls: the certificates of IncusOS, plus the certificates
// the resolved BIOS profiles keep in the key databases. The additional
// certificates, keyed by fingerprint, take precedence over the catalog.
func (s *serverService) secureBootEnrollmentCertificates(ctx context.Context, log *slog.Logger, secureBoot api.BIOSSecureBoot, additional map[string]string) (provisioning.SecureBootCertificates, error) {
	if s.secureBootMedia == nil || s.secureBootCertificate == nil || s.secureBootCatalog == nil {
		return provisioning.SecureBootCertificates{}, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Enrolling the secure boot certificates from an enrollment media is not supported, no source for the certificates is configured")
	}

	incusOSCertificates, err := s.secureBootCertificate.GetSecureBootCertificates(ctx)
	if err != nil {
		return provisioning.SecureBootCertificates{}, fmt.Errorf("Failed to get secure boot certificates from IncusOS: %w", err)
	}

	// The platform key is enrolled from the update IncusOS ships rather than
	// from its certificate, since firmware, that requires the platform key to be
	// self signed, only accepts the update signed by the platform key itself.
	platformKeyUpdate, err := s.secureBootCertificate.GetSecureBootPlatformKeyUpdate(ctx)
	if err != nil {
		return provisioning.SecureBootCertificates{}, fmt.Errorf("Failed to get the secure boot platform key update from IncusOS: %w", err)
	}

	certificates := provisioning.SecureBootCertificates{
		PK:       incusOSCertificates.PK,
		KEK:      nonEmptyStrings(incusOSCertificates.KEK),
		DB:       nonEmptyStrings(incusOSCertificates.DB),
		DBX:      nonEmptyStrings(incusOSCertificates.DBX),
		PKUpdate: platformKeyUpdate,
	}

	certificates.KEK = append(certificates.KEK, s.keptSecureBootCertificates(ctx, log, api.SecureBootDatabaseKEK, secureBoot.KEK, additional)...)
	certificates.DB = append(certificates.DB, s.keptSecureBootCertificates(ctx, log, api.SecureBootDatabaseDB, secureBoot.DB, additional)...)
	certificates.DBX = append(certificates.DBX, s.keptSecureBootCertificates(ctx, log, api.SecureBootDatabaseDBX, secureBoot.DBX, additional)...)

	if certificates.PK == "" {
		return provisioning.SecureBootCertificates{}, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Enrolling the secure boot certificates from an enrollment media is not possible, IncusOS did not provide a platform key")
	}

	return certificates, nil
}

// validateKeptSecureBootCertificates checks, that the enrollment media is able to enroll what the provided BIOS profiles keep.
func (s *serverService) validateKeptSecureBootCertificates(name string, secureBoot api.BIOSSecureBoot, additional map[string]string) error {
	kept := map[string]bool{}

	for _, database := range []api.BIOSSecureBootDatabase{secureBoot.DB, secureBoot.DBX, secureBoot.KEK} {
		for fingerprint, keep := range database.Certificates {
			if keep {
				kept[strings.ToLower(strings.TrimSpace(fingerprint))] = true
			}
		}
	}

	for _, fingerprint := range slices.Sorted(maps.Keys(additional)) {
		if !kept[fingerprint] {
			return domain.NewErrorf(domain.ErrInvalidArgument, "", "Secure boot certificate %q is not kept by the provided BIOS profiles as they resolve for server %q", fingerprint, name).
				WithHintf("Keep the certificate in a BIOS profile, which matches the server and is not overridden, or do not provide it.").
				WithDetail("server", name).
				WithDetail("fingerprint", fingerprint)
		}

		delete(kept, fingerprint)
	}

	if s.secureBootCatalog == nil || len(kept) == 0 {
		return nil
	}

	_, unknown := s.secureBootCatalog.CertificatesByFingerprint(slices.Sorted(maps.Keys(kept)))
	if len(unknown) > 0 {
		return domain.NewErrorf(domain.ErrInvalidArgument, "", "Secure boot certificate %q is kept by the provided BIOS profiles, but is neither provided nor part of the certificate catalog, so the enrollment media can not enroll it", unknown[0]).
			WithHintf("Provide the certificate together with the BIOS profiles or do not keep it.").
			WithDetail("server", name).
			WithDetail("fingerprint", unknown[0])
	}

	return nil
}

// keptSecureBootCertificates resolves the entries, that the resolved BIOS
// profiles keep in a key database, to the additional certificates and the
// certificates of the catalog.
func (s *serverService) keptSecureBootCertificates(ctx context.Context, log *slog.Logger, database string, allowList api.BIOSSecureBootDatabase, additional map[string]string) []string {
	kept := make([]string, 0, len(allowList.Certificates))

	for fingerprint, keep := range allowList.Certificates {
		if !keep {
			continue
		}

		kept = append(kept, strings.ToLower(strings.TrimSpace(fingerprint)))
	}

	slices.Sort(kept)

	additionalCertificates := make([]string, 0, len(additional))
	fingerprints := make([]string, 0, len(kept))

	for _, fingerprint := range kept {
		pemCertificate, ok := additional[fingerprint]
		if ok {
			additionalCertificates = append(additionalCertificates, pemCertificate)
			continue
		}

		fingerprints = append(fingerprints, fingerprint)
	}

	certificates, unknown := s.secureBootCatalog.CertificatesByFingerprint(fingerprints)
	certificates = append(additionalCertificates, certificates...)

	for _, fingerprint := range unknown {
		log.WarnContext(ctx, "Secure boot certificate is kept by a BIOS profile, but is not part of the certificate catalog, so the enrollment media can not enroll it", slog.String("database", database), slog.String("fingerprint", fingerprint))
	}

	for _, signature := range slices.Sorted(maps.Keys(allowList.Signatures)) {
		if !allowList.Signatures[signature] {
			continue
		}

		log.WarnContext(ctx, "Secure boot signature is kept by a BIOS profile, but the enrollment media can only enroll certificates, so it is lost", slog.String("database", database), slog.String("signature", signature))
	}

	return certificates
}

func nonEmptyStrings(values []string) []string {
	result := make([]string, 0, len(values))

	for _, value := range values {
		if value == "" {
			continue
		}

		result = append(result, value)
	}

	return result
}

// bmcAttachSecureBootMediaByName generates the secure boot enrollment media for
// the certificates, attaches it and registers it as the boot device for the next
// boot.
func (s *serverService) bmcAttachSecureBootMediaByName(ctx context.Context, log *slog.Logger, server provisioning.Server, imageType api.ImageType, architecture images.UpdateFileArchitecture, secureBoot api.BIOSSecureBoot, additionalCertificates map[string]string, virtualMediaID string) (bmcAttachedMedia, error) {
	certificates, err := s.secureBootEnrollmentCertificates(ctx, log, secureBoot, additionalCertificates)
	if err != nil {
		return bmcAttachedMedia{}, err
	}

	mediaID, err := s.secureBootMedia.Generate(ctx, imageType, architecture, certificates)
	if err != nil {
		return bmcAttachedMedia{}, err
	}

	base := config.GetNetwork().OperationsCenterAddress
	if base == "" {
		return bmcAttachedMedia{}, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Operations Center address is not configured, cannot build the secure boot enrollment media URL").
			WithHintf(`Configure "network.operations_center_address" first.`)
	}

	// OperationsCenterAddress is validated on config save.
	baseURL, _ := url.Parse(base)

	mediaURL := baseURL.JoinPath(api.SecureBootMediaPathSegments(imageType, mediaID)...)

	for _, reason := range mediaURLWarnings(mediaURL) {
		slog.WarnContext(ctx, "Secure boot enrollment media URL might not be accepted by the BMC", slog.String("reason", reason), slog.String("url", mediaURL.String()), slog.String("name", server.Name))
	}

	client, ok := s.bmcServerClients[server.BMCConfig.APIType]
	if !ok {
		//domain-errors:internal Programmer error, the BMC API type is not handled.
		return bmcAttachedMedia{}, fmt.Errorf("Failed to get BMC server client for type %q", server.BMCConfig.APIType)
	}

	_, err = client.AttachMedia(ctx, server, virtualMediaID, mediaURL.String(), true)
	if err != nil {
		return bmcAttachedMedia{}, fmt.Errorf("Failed to attach the secure boot enrollment media to server %q via BMC: %w", server.Name, err)
	}

	return bmcAttachedMedia{
		imageURL:      mediaURL.String(),
		fingerprintID: mediaID,
	}, nil
}

func (s *serverService) BMCLogSourcesByName(ctx context.Context, name string) ([]string, error) {
	server, client, err := s.getServerAndBMCClientByName(ctx, name)
	if err != nil {
		return nil, err
	}

	logSources, err := client.LogSources(ctx, *server)
	if err != nil {
		return nil, fmt.Errorf("Failed to get BMC log sources of server %q: %w", server.Name, err)
	}

	return logSources, nil
}

func (s *serverService) BMCLogEntriesByNameAndLogSource(ctx context.Context, name string, logSource string) ([]api.BMCLogEvent, error) {
	logSourceParts := strings.Split(logSource, "/")
	if len(logSourceParts) != 2 || logSourceParts[0] == "" || logSourceParts[1] == "" {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", `Log source %q must have the structure "service/logService"`, logSource)
	}

	server, client, err := s.getServerAndBMCClientByName(ctx, name)
	if err != nil {
		return nil, err
	}

	logEntries, err := client.LogEntriesBySource(ctx, *server, logSource)
	if err != nil {
		return nil, fmt.Errorf("Failed to get BMC log entries of server %q for log source %q: %w", server.Name, logSource, err)
	}

	return logEntries, nil
}

func (s *serverService) BMCDumpByName(ctx context.Context, name string, additionalEndpoints []string, skipPredefined bool, trace bool) (api.BMCDump, error) {
	server, client, err := s.getServerAndBMCClientByName(ctx, name)
	if err != nil {
		return nil, err
	}

	dump, err := client.Dump(ctx, *server, additionalEndpoints, skipPredefined, trace)
	if err != nil {
		return nil, fmt.Errorf("Failed to get BMC dump of server %q: %w", server.Name, err)
	}

	return dump, nil
}

func (s *serverService) BMCAttachMediaByName(ctx context.Context, name string, media api.ServerBMCAttachMedia) error {
	_, err := s.bmcAttachMediaByName(ctx, name, media, "", true)

	return err
}

// bmcAttachedMedia is the outcome of attaching installation media to a server.
type bmcAttachedMedia struct {
	imageURL      string
	fingerprintID string
}

// bmcAttachMediaByName skips awaiting the task monitor in the background, if wait is false.
func (s *serverService) bmcAttachMediaByName(ctx context.Context, name string, media api.ServerBMCAttachMedia, deploymentID string, wait bool) (bmcAttachedMedia, error) {
	if name == "" {
		return bmcAttachedMedia{}, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server name cannot be empty")
	}

	tokenUUID, err := uuid.Parse(media.TokenUUID)
	if err != nil {
		return bmcAttachedMedia{}, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Invalid token UUID %q", media.TokenUUID)
	}

	if media.Seed == "" {
		return bmcAttachedMedia{}, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Token seed cannot be empty")
	}

	if media.VirtualMediaID == "" {
		return bmcAttachedMedia{}, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Virtual media ID cannot be empty")
	}

	imageType := api.ImageType(media.Type)
	if !imageType.IsValid() {
		return bmcAttachedMedia{}, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Invalid image type %q", media.Type)
	}

	// The undefined architecture is part of images.UpdateFileArchitectures, but
	// no image can be generated for it, so it is rejected explicitly.
	architecture := images.UpdateFileArchitecture(media.Architecture)
	_, ok := images.UpdateFileArchitectures[architecture]
	if !ok || architecture == images.UpdateFileArchitectureUndefined {
		return bmcAttachedMedia{}, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Invalid architecture %q", media.Architecture)
	}

	// Verify the requested channel exists, if provided. An empty channel lets
	// the image endpoint fall back to the channel of the token.
	if media.Channel != "" {
		_, err = s.channelSvc.GetByName(ctx, media.Channel)
		if err != nil {
			return bmcAttachedMedia{}, fmt.Errorf("Failed to get channel %q: %w", media.Channel, err)
		}
	}

	// The token seed must be public, so the BMC can retrieve the generated image
	// without authentication.
	seed, err := s.tokenSvc.GetTokenSeedByName(ctx, tokenUUID, media.Seed)
	if err != nil {
		return bmcAttachedMedia{}, fmt.Errorf("Failed to get token seed %q: %w", media.Seed, err)
	}

	if !seed.Public {
		return bmcAttachedMedia{}, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Token seed %q must be public to attach it as installation media via the BMC", media.Seed)
	}

	base := config.GetNetwork().OperationsCenterAddress
	if base == "" {
		return bmcAttachedMedia{}, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Operations Center address is not configured, cannot build installation media URL")
	}

	// OperationsCenterAddress is validated on config save.
	baseURL, _ := url.Parse(base)

	server, err := s.repo.GetByName(ctx, name)
	if err != nil {
		return bmcAttachedMedia{}, fmt.Errorf("Failed to get server %q by name: %w", name, err)
	}

	if !server.BMCConfig.HasBMC() {
		return bmcAttachedMedia{}, errNoBMCConfigured(server.Name)
	}

	client, ok := s.bmcServerClients[server.BMCConfig.APIType]
	if !ok {
		//domain-errors:internal Programmer error, the BMC API type is not handled.
		return bmcAttachedMedia{}, fmt.Errorf("Failed to get BMC server client for type %q", server.BMCConfig.APIType)
	}

	// Prepare the image first. The BMC might request it as soon as it gets the
	// URL. The request then waits for the image instead of failing.
	fingerprintID, err := s.tokenSvc.PrepareTokenSeedImage(ctx, tokenUUID, seed.Name, imageType, architecture, media.Channel)
	if err != nil {
		return bmcAttachedMedia{}, fmt.Errorf("Failed to prepare the installation media image of token seed %q: %w", media.Seed, err)
	}

	// The BMC has no credentials, so use the public token seed image endpoint.
	segments := append(
		[]string{"1.0", "provisioning", "tokens", tokenUUID.String(), "seeds", seed.Name},
		api.TokenSeedPreparedImagePathSegments(imageType, architecture, media.Channel, deploymentID, fingerprintID)...,
	)

	imageURL := baseURL.JoinPath(segments...)

	for _, reason := range mediaURLWarnings(imageURL) {
		slog.WarnContext(ctx, "Installation media URL might not be accepted by the BMC", slog.String("reason", reason), slog.String("url", strings.ReplaceAll(imageURL.String(), tokenUUID.String(), api.Redacted)), slog.String("name", name))
	}

	taskMonitor, err := client.AttachMedia(ctx, *server, media.VirtualMediaID, imageURL.String(), media.SetBootDevice)
	if err != nil {
		return bmcAttachedMedia{}, fmt.Errorf("Failed to attach media to server %q via BMC: %w", server.Name, err)
	}

	lifecycle.BMCVirtualMediaSignal.Emit(ctx, lifecycle.BMCVirtualMediaMessage{
		Operation:      lifecycle.BMCVirtualMediaOperationAttach,
		Server:         server.Name,
		VirtualMediaID: media.VirtualMediaID,
	})

	attached := bmcAttachedMedia{
		imageURL:      imageURL.String(),
		fingerprintID: fingerprintID,
	}

	if !wait {
		return attached, nil
	}

	s.runInBackground(ctx, func(ctx context.Context) {
		err := waitForBMCTask(ctx, client, *server, taskMonitor)
		if err != nil {
			slog.WarnContext(ctx, "Failed to wait for task monitor to complete after attach media operation", logger.Err(err))
		}

		err = s.resyncBMCData(ctx, *server)
		if err != nil {
			slog.WarnContext(ctx, "Resync of BMC data after attach media failed", logger.Err(err), slog.String("name", server.Name))
		}
	})

	return attached, nil
}

// maxMediaURLLength is the length beyond which BMCs are known to cut the image
// URI of a virtual media off.
const maxMediaURLLength = 255

// mediaURLWarnings returns what is known to trip BMC firmware up about an
// installation media URL.
func mediaURLWarnings(mediaURL *url.URL) []string {
	var warnings []string

	if mediaURL.Port() != "" && strings.Contains(mediaURL.Hostname(), ":") {
		warnings = append(warnings, "it combines an IPv6 address with a non-default port, which BMC firmware is known to parse incorrectly")
	}

	if len(mediaURL.String()) > maxMediaURLLength {
		warnings = append(warnings, fmt.Sprintf("it is longer than the %d characters some BMCs accept", maxMediaURLLength))
	}

	return warnings
}

func (s *serverService) BMCDetachMediaByName(ctx context.Context, name string, virtualMediaID string) error {
	_, err := s.bmcDetachMediaByName(ctx, name, virtualMediaID, true)

	return err
}

// bmcDetachMediaByName returns the task monitor instead of awaiting it in the background, if wait is false.
func (s *serverService) bmcDetachMediaByName(ctx context.Context, name string, virtualMediaID string, wait bool) (*provisioning.BMCTaskMonitor, error) {
	if name == "" {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server name cannot be empty")
	}

	if virtualMediaID == "" {
		return nil, domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Virtual media ID cannot be empty")
	}

	server, err := s.repo.GetByName(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("Failed to get server %q by name: %w", name, err)
	}

	if !server.BMCConfig.HasBMC() {
		return nil, errNoBMCConfigured(server.Name)
	}

	client, ok := s.bmcServerClients[server.BMCConfig.APIType]
	if !ok {
		//domain-errors:internal Programmer error, the BMC API type is not handled.
		return nil, fmt.Errorf("Failed to get BMC server client for type %q", server.BMCConfig.APIType)
	}

	taskMonitor, err := client.DetachMedia(ctx, *server, virtualMediaID)
	if err != nil {
		return nil, fmt.Errorf("Failed to detach media from server %q via BMC: %w", server.Name, err)
	}

	lifecycle.BMCVirtualMediaSignal.Emit(ctx, lifecycle.BMCVirtualMediaMessage{
		Operation:      lifecycle.BMCVirtualMediaOperationDetach,
		Server:         server.Name,
		VirtualMediaID: virtualMediaID,
	})

	if !wait {
		return taskMonitor, nil
	}

	s.runInBackground(ctx, func(ctx context.Context) {
		err := waitForBMCTask(ctx, client, *server, taskMonitor)
		if err != nil {
			slog.WarnContext(ctx, "Failed to wait for task monitor to complete after detach media operation", logger.Err(err))
		}

		err = s.resyncBMCData(ctx, *server)
		if err != nil {
			slog.WarnContext(ctx, "Resync of BMC data after detach media failed", logger.Err(err), slog.String("name", server.Name))
		}
	})

	return nil, nil
}

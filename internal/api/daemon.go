package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cowsql/go-cowsql/cluster/db/transaction"
	cowsqlheartbeat "github.com/cowsql/go-cowsql/cluster/heartbeat"
	cowsqlmembership "github.com/cowsql/go-cowsql/cluster/membership"
	"github.com/google/uuid"
	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	incusScriptlet "github.com/lxc/incus/v7/shared/scriptlet"
	incustls "github.com/lxc/incus/v7/shared/tls"
	"golang.org/x/sync/errgroup"

	incusAdapter "github.com/FuturFusion/operations-center/internal/adapter/incus"
	"github.com/FuturFusion/operations-center/internal/api/listener"
	clusteringSvc "github.com/FuturFusion/operations-center/internal/cluster"
	"github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	clusterServiceMiddleware "github.com/FuturFusion/operations-center/internal/cluster/middleware"
	clusterRepoMiddleware "github.com/FuturFusion/operations-center/internal/cluster/repo/middleware"
	clusterRepo "github.com/FuturFusion/operations-center/internal/cluster/repo/sqlite"
	clusterEntities "github.com/FuturFusion/operations-center/internal/cluster/repo/sqlite/entities"
	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	hostenv "github.com/FuturFusion/operations-center/internal/environment"
	internalenvironment "github.com/FuturFusion/operations-center/internal/environment/osenv"
	"github.com/FuturFusion/operations-center/internal/image"
	"github.com/FuturFusion/operations-center/internal/image/adapter/imagefiletarget"
	imageAdapterMiddleware "github.com/FuturFusion/operations-center/internal/image/adapter/middleware"
	"github.com/FuturFusion/operations-center/internal/image/adapter/simplestreams"
	imageXZ "github.com/FuturFusion/operations-center/internal/image/adapter/xz"
	imageServiceMiddleware "github.com/FuturFusion/operations-center/internal/image/middleware"
	imageLocalfs "github.com/FuturFusion/operations-center/internal/image/repo/localfs"
	imageRepoMiddleware "github.com/FuturFusion/operations-center/internal/image/repo/middleware"
	imageSqlite "github.com/FuturFusion/operations-center/internal/image/repo/sqlite"
	imageEntities "github.com/FuturFusion/operations-center/internal/image/repo/sqlite/entities"
	"github.com/FuturFusion/operations-center/internal/inventory"
	inventoryServiceMiddleware "github.com/FuturFusion/operations-center/internal/inventory/middleware"
	inventoryRepoMiddleware "github.com/FuturFusion/operations-center/internal/inventory/repo/middleware"
	inventorySqlite "github.com/FuturFusion/operations-center/internal/inventory/repo/sqlite"
	inventoryEntities "github.com/FuturFusion/operations-center/internal/inventory/repo/sqlite/entities"
	serverMiddleware "github.com/FuturFusion/operations-center/internal/inventory/server/middleware"
	"github.com/FuturFusion/operations-center/internal/lifecycle"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/bios"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/bmc/redfish"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/flasher"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/mediarecord"
	provisioningAdapterMiddleware "github.com/FuturFusion/operations-center/internal/provisioning/adapter/middleware"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/scriptlet"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/securebootcerts"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/securebootmedia"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/seedprogress"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/terraform"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/updatefiletarget"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/updateserver"
	provisioningChannel "github.com/FuturFusion/operations-center/internal/provisioning/channel"
	provisioningCluster "github.com/FuturFusion/operations-center/internal/provisioning/cluster"
	provisioningClusterTemplate "github.com/FuturFusion/operations-center/internal/provisioning/cluster_template"
	provisioningServiceMiddleware "github.com/FuturFusion/operations-center/internal/provisioning/middleware"
	provisioningClusterArtifactRepo "github.com/FuturFusion/operations-center/internal/provisioning/repo/localartifact"
	localartifactEntities "github.com/FuturFusion/operations-center/internal/provisioning/repo/localartifact/entities"
	provisioningLocalfs "github.com/FuturFusion/operations-center/internal/provisioning/repo/localfs"
	provisioningRepoMiddleware "github.com/FuturFusion/operations-center/internal/provisioning/repo/middleware"
	provisioningSqlite "github.com/FuturFusion/operations-center/internal/provisioning/repo/sqlite"
	provisioningEntities "github.com/FuturFusion/operations-center/internal/provisioning/repo/sqlite/entities"
	provisioningServer "github.com/FuturFusion/operations-center/internal/provisioning/server"
	provisioningStatistics "github.com/FuturFusion/operations-center/internal/provisioning/statistics"
	provisioningToken "github.com/FuturFusion/operations-center/internal/provisioning/token"
	provisioningUpdate "github.com/FuturFusion/operations-center/internal/provisioning/update"
	"github.com/FuturFusion/operations-center/internal/security/authn"
	authnmiddleware "github.com/FuturFusion/operations-center/internal/security/authn/middleware"
	authnoidc "github.com/FuturFusion/operations-center/internal/security/authn/oidc"
	authntls "github.com/FuturFusion/operations-center/internal/security/authn/tls"
	authnunixsocket "github.com/FuturFusion/operations-center/internal/security/authn/unixsocket"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	authzchain "github.com/FuturFusion/operations-center/internal/security/authz/chain"
	authzmiddleware "github.com/FuturFusion/operations-center/internal/security/authz/middleware"
	oidcAuthorizer "github.com/FuturFusion/operations-center/internal/security/authz/oidc"
	authzopenfga "github.com/FuturFusion/operations-center/internal/security/authz/openfga"
	authztls "github.com/FuturFusion/operations-center/internal/security/authz/tls"
	"github.com/FuturFusion/operations-center/internal/security/authz/unixsocket"
	securitytls "github.com/FuturFusion/operations-center/internal/security/tls"
	"github.com/FuturFusion/operations-center/internal/sql/cowsql"
	"github.com/FuturFusion/operations-center/internal/sql/patches"
	dbdriver "github.com/FuturFusion/operations-center/internal/sql/sqlite"
	internalTx "github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/supportbundle"
	supportBundleAdapterMiddleware "github.com/FuturFusion/operations-center/internal/supportbundle/adapter/middleware"
	supportBundleServiceMiddleware "github.com/FuturFusion/operations-center/internal/supportbundle/middleware"
	"github.com/FuturFusion/operations-center/internal/system"
	systemACME "github.com/FuturFusion/operations-center/internal/system/adapter/acme"
	systemAdapterMiddleware "github.com/FuturFusion/operations-center/internal/system/adapter/middleware"
	systemServiceMiddleware "github.com/FuturFusion/operations-center/internal/system/middleware"
	systemLocalfs "github.com/FuturFusion/operations-center/internal/system/repo/localfs"
	systemMemberfiles "github.com/FuturFusion/operations-center/internal/system/repo/memberfiles"
	systemRepoMiddleware "github.com/FuturFusion/operations-center/internal/system/repo/middleware"
	systemSqlite "github.com/FuturFusion/operations-center/internal/system/repo/sqlite"
	"github.com/FuturFusion/operations-center/internal/util/certificate"
	"github.com/FuturFusion/operations-center/internal/util/cors"
	"github.com/FuturFusion/operations-center/internal/util/file"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/metrics"
	"github.com/FuturFusion/operations-center/internal/util/ptr"
	"github.com/FuturFusion/operations-center/internal/util/response"
	"github.com/FuturFusion/operations-center/internal/util/task"
	"github.com/FuturFusion/operations-center/internal/version"
	"github.com/FuturFusion/operations-center/internal/warning"
	warningServiceMiddleware "github.com/FuturFusion/operations-center/internal/warning/middleware"
	warningRepoMiddleware "github.com/FuturFusion/operations-center/internal/warning/repo/middleware"
	warningSqlite "github.com/FuturFusion/operations-center/internal/warning/repo/sqlite"
	warningEntities "github.com/FuturFusion/operations-center/internal/warning/repo/sqlite/entities"
	"github.com/FuturFusion/operations-center/shared/api"
	apisystem "github.com/FuturFusion/operations-center/shared/api/system"
	"github.com/FuturFusion/operations-center/ui"
)

// seedImageCacheDir is the namespace below the cache dir holding the generated
// seed images.
const seedImageCacheDir = "seed-images"

type environment interface {
	GetUnixSocket() string
	VarDir() string
	CacheDir() string
	UsrShareDir() string
	HasIncusOSStateDir() bool
	OS() hostenv.OS
	GetToken(ctx context.Context) (string, error)
	GetSecureBootCertificates(ctx context.Context) (incusosapi.InternalSecureBootCertificates, error)
	GetSecureBootPlatformKeyUpdate(ctx context.Context) ([]byte, error)
	Clustered() bool
}

type Daemon struct {
	env environment

	// deployableApplications are the primary applications that Operations
	// Center deploys. The first one is the default.
	deployableApplications []string

	varRoot   *os.Root
	cacheRoot *os.Root
	subRoots  []*os.Root

	// forward forwards requests within the cluster once the API routes are set up.
	forward atomic.Pointer[forwarder]

	// Global mutex for any changes to the daemon config including authenticator
	// oidcVerifier, authorizer and the likes.
	configReloadMu *sync.Mutex

	clientKeypair *securitytls.ClientKeypairHolder

	authenticator *authn.Authenticator
	oidcVerifier  *authnoidc.Verifier
	authorizer    *authz.Authorizer

	// replaceableAuthorizer is the authorizer, its implementation is replaced on a security config change.
	replaceableAuthorizer *authz.Replaceable

	// requestTasks are the background tasks requests started, stopped with the daemon.
	requestTasks *task.Detached

	// supportBundleTasks collect the support bundles, stopped with the daemon.
	supportBundleTasks *task.Detached

	// securityRetryCancel stops the background connection retries of the
	// security infrastructure from the previous configuration.
	securityRetryCancel context.CancelFunc

	server    *http.Server
	listeners *listener.ListenerSet

	globalRepo clusteringSvc.GlobalRaftRepo

	systemSvc     system.SystemService
	membershipSvc clusteringSvc.MembershipService

	// apiCertificate is the certificate presented to API clients.
	apiCertificate tls.Certificate

	shutdownFuncs []func(context.Context) error
	errgroup      *errgroup.Group

	restartCh    chan struct{}
	restarting   atomic.Bool
	shuttingDown atomic.Bool

	// stopping is closed by stopHolding, so the requests held while starting do not delay the shutdown.
	stopping    <-chan struct{}
	stopHolding context.CancelFunc
}

// The file mover detects PendingFileTargetRepo at runtime. The decorators only implement it if UpdateRepo has its methods.
var _ memberfiles.PendingFileTargetRepo = provisioning.UpdateRepo(nil)

// dbtxWrapper is the global database of the services. It is registered once the database is open, while requests already check for it.
type dbtxWrapper struct {
	current atomic.Pointer[transaction.DBTX]
}

func (d *dbtxWrapper) Register(dbtx transaction.DBTX) {
	d.current.Store(&dbtx)
}

// get returns the global database, nil until it is registered.
func (d *dbtxWrapper) get() transaction.DBTX {
	dbtx := d.current.Load()
	if dbtx == nil {
		return nil
	}

	return *dbtx
}

func (d *dbtxWrapper) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return d.get().ExecContext(ctx, query, args...)
}

func (d *dbtxWrapper) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	return d.get().PrepareContext(ctx, query)
}

func (d *dbtxWrapper) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return d.get().QueryContext(ctx, query, args...)
}

func (d *dbtxWrapper) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return d.get().QueryRowContext(ctx, query, args...)
}

// startingAuthorizer answers like the routes waiting for the database, until the security configuration is loaded.
type startingAuthorizer struct{}

func (startingAuthorizer) CheckPermission(context.Context, *authz.RequestDetails, authz.Object, authz.Entitlement) error {
	return api.StatusErrorf(http.StatusServiceUnavailable, "Operations Center is starting up")
}

// startupHoldTimeout is the time update requests wait for the daemon to start.
const startupHoldTimeout = 30 * time.Second

// isUpdateRead matches the requests IncusOS sends right after it restarted Operations Center. IncusOS does not retry them on a 503.
func isUpdateRead(r *http.Request) bool {
	const updatesPath = "/1.0/provisioning/updates"

	return r.Method == http.MethodGet && (r.URL.Path == updatesPath || strings.HasPrefix(r.URL.Path, updatesPath+"/"))
}

func NewDaemon(ctx context.Context, env environment) *Daemon {
	registerComponentsValidation()

	// Until the security configuration is loaded, requests reaching an authorization check are asked to retry.
	replaceableAuthorizer := authz.NewReplaceable(startingAuthorizer{})

	var authorizer authz.Authorizer = replaceableAuthorizer

	stopCtx, stopHolding := context.WithCancel(context.WithoutCancel(ctx))

	d := &Daemon{
		env:            env,
		configReloadMu: &sync.Mutex{},
		clientKeypair:  securitytls.NewClientKeypairHolder("", ""),
		restartCh:      make(chan struct{}, 1),
		listeners:      &listener.ListenerSet{},

		oidcVerifier:          &authnoidc.Verifier{},
		authorizer:            &authorizer,
		replaceableAuthorizer: replaceableAuthorizer,
		requestTasks:          task.NewDetached(),
		supportBundleTasks:    task.NewDetached(),
		stopping:              stopCtx.Done(),
		stopHolding:           stopHolding,
	}

	d.deployableApplications = domain.DeployablePrimaryApplications()
	if env.OS() == hostenv.OSHypervisorOS {
		d.deployableApplications = domain.DeployablePrimaryApplicationsHypervisorOS()
	}

	slog.InfoContext(ctx, "Deployable applications", slog.Any("applications", d.deployableApplications))

	// Until the security configuration is loaded, only the unix socket and the cluster members are trusted.
	startingAuthenticator := authn.New([]authn.Auther{
		authnmiddleware.NewAutherWithSlog(
			authnunixsocket.UnixSocket{},
			authnmiddleware.AutherWithSlogWithComponent(componentAuthnUnixSocket),
		),
		authnmiddleware.NewAutherWithSlog(
			authntls.New(d.clusterMemberFingerprints),
			authnmiddleware.AutherWithSlogWithComponent(componentAuthnTLS),
		),
	}, authn.WithStarting())
	d.authenticator = &startingAuthenticator

	return d
}

func (d *Daemon) Start(ctx context.Context) error {
	ctx = logger.ContextWithComponent(ctx, componentDaemon)

	slog.InfoContext(ctx, "Starting up", slog.String("version", version.Version))

	err := d.openRoots()
	if err != nil {
		return err
	}

	// A member removed from its cluster, which died before its shutdown finished the reset, starts as a standalone server.
	_, err = clusteringSvc.CompletePendingReset(ctx, d.varRoot)
	if err != nil {
		return err
	}

	d.loadClientCertificate(ctx)

	localDB, err := clusteringSvc.OpenLocalDB(ctx, d.varRoot)
	if err != nil {
		return err
	}

	// A member, which was offline while the cluster certificate was renewed, adopts it before anything presents or pins the certificate.
	err = clusteringSvc.SyncClusterCertificate(ctx, d.varRoot, clusterRepo.NewRaftRepo(localDB, filepath.Join(d.varRoot.Name(), "database"), nil), config.GetLocalNetwork().ClusterAddress)
	if err != nil {
		slog.WarnContext(ctx, "Failed to check the cluster certificate of the other members", logger.Err(err))
	}

	err = d.initAndLoadServerCert()
	if err != nil {
		return err
	}

	// On update of the OIDC or OpenFGA configuration, verify the configured
	// services are reachable, so a broken configuration update is rejected
	// right away. Connection failures after a successful update are handled
	// by background retries.
	lifecycle.SecurityValidateSignal.AddListenerWithErr(func(ctx context.Context, cfg apisystem.Security) error {
		if oidcEnabled(cfg.OIDC) {
			err := authnoidc.CheckConnectivity(ctx, cfg.OIDC.Issuer)
			if err != nil {
				// The cause can contain the response of the remote service. Only log it.
				return domain.NewErrorf(domain.ErrInvalidArgument, "", "Failed to reach OIDC issuer %q", cfg.OIDC.Issuer).WithCause(err)
			}
		}

		if cfg.OpenFGA.APIURL != "" && cfg.OpenFGA.APIToken != "" && cfg.OpenFGA.StoreID != "" {
			err := authzopenfga.CheckConnectivity(ctx, cfg.OpenFGA.APIURL, cfg.OpenFGA.APIToken, cfg.OpenFGA.StoreID)
			if err != nil {
				return domain.NewErrorf(domain.ErrInvalidArgument, "", "Failed to reach OpenFGA at %q", cfg.OpenFGA.APIURL).WithCause(err)
			}
		}

		return nil
	})

	// Replace the client keypair when the cluster updates it.
	lifecycle.ClientKeypairUpdateSignal.AddListener(func(_ context.Context, msg lifecycle.ClientKeypairMessage) {
		d.clientKeypair.Set(msg.Certificate, msg.Key)
	})

	// On update of ACME configuration, perform renewal of the server certificate.
	lifecycle.SecurityACMEUpdateSignal.AddListener(func(ctx context.Context, ssa apisystem.SecurityACME) {
		// Only the leader renews and distributes the shared certificate. The renewal ends with its term, a new leader waits for it.
		leaderCtx, done, ok := d.leaderContext(logger.DetachedContext(ctx), taskName(componentTaskRenewACMECertificate), slog.Default())
		if !ok {
			if d.isClusterLeader(ctx, slog.Default()) {
				slog.WarnContext(ctx, "Skipped ACME renewal after config change, the renewal task is not running")
			}

			return
		}

		slog.InfoContext(ctx, "Trigger async ACME renewal after config change")

		go func() {
			defer done()

			ctx := leaderCtx
			_, err := d.systemSvc.TriggerCertificateRenew(ctx, true)
			if err != nil {
				slog.ErrorContext(ctx, "Failed to renew ACME server certificate", logger.Err(err))
				return
			}

			slog.InfoContext(ctx, "Async ACME renewal completed")
		}()
	})

	client := incusAdapter.New(
		d.clientKeypair,
		incusAdapter.WithEnvironment(d.env),
		incusAdapter.WithSkipGetServer(true),
		incusAdapter.WithOperationsCenterCluster(d.isClusterMemberCertificate, d.operationsCenterCertificate),
	)

	loader := incusScriptlet.NewLoader()
	runner, err := scriptlet.New(
		loader,
		provisioningAdapterMiddleware.NewScriptletClientPortWithSlog(
			provisioningAdapterMiddleware.NewScriptletClientPortWithMetrics(
				provisioningAdapterMiddleware.NewScriptletClientPortWithErrorWrapper(
					client,
					domain.RetryableWrapper(),
				),
			),
		),
	)
	if err != nil {
		return err
	}

	// API starts before DB in restricted mode.
	dbWithTransaction := &dbtxWrapper{}

	// Setup Services
	incusImageRepo := imageRepoMiddleware.NewImageIncusRepoWithSlog(
		imageRepoMiddleware.NewImageIncusRepoWithMetrics(
			imageSqlite.NewIncusImage(dbWithTransaction),
		),
	)

	incusImageSvc, err := d.setupIncusImageService(ctx, incusImageRepo)
	if err != nil {
		return err
	}

	imageSourceSvc := d.setupImageSourceService(
		dbWithTransaction,
		incusImageSvc,
	)

	warningSvc := d.setupWarningService(dbWithTransaction)
	// Temporary use log only warn service.
	// warningLogEmitter := provisioning.LogWarningService{}
	warningLogEmitter := warningSvc

	inventoryInventoryAggregateSvc := inventoryServiceMiddleware.NewInventoryAggregateServiceWithSlog(
		inventoryServiceMiddleware.NewInventoryAggregateServiceWithMetrics(
			inventory.NewInventoryAggregateService(
				inventoryRepoMiddleware.NewInventoryAggregateRepoWithSlog(
					inventoryRepoMiddleware.NewInventoryAggregateRepoWithMetrics(
						inventorySqlite.NewInventoryAggregate(dbWithTransaction),
					),
				),
			),
		),
	)

	updateRepo := provisioningRepoMiddleware.NewUpdateRepoWithSlog(
		provisioningRepoMiddleware.NewUpdateRepoWithMetrics(
			provisioningSqlite.NewUpdate(dbWithTransaction),
		),
	)

	updateSvc, err := d.setupUpdatesService(updateRepo)
	if err != nil {
		return err
	}

	channelSvc := d.setupChannelService(dbWithTransaction, updateSvc)

	tokenSvc, imageFlasher, err := d.setupTokenService(dbWithTransaction, client, updateSvc, channelSvc)
	if err != nil {
		return err
	}

	seedImageProgress := provisioningAdapterMiddleware.NewSeedImageProgressPortWithSlog(
		provisioningAdapterMiddleware.NewSeedImageProgressPortWithMetrics(
			seedprogress.New(),
		),
	)

	biosProfileCatalog, err := bios.New()
	if err != nil {
		return fmt.Errorf("Failed to load the BIOS profile catalog: %w", err)
	}

	biosProfile := provisioningAdapterMiddleware.NewBIOSProfilePortWithSlog(
		provisioningAdapterMiddleware.NewBIOSProfilePortWithMetrics(
			biosProfileCatalog,
		),
	)

	secureBootCatalog, err := securebootcerts.New()
	if err != nil {
		return fmt.Errorf("Failed to load the secure boot certificate catalog: %w", err)
	}

	secureBootMediaRoot, err := d.openSubRoot(d.cacheRoot, "secure-boot-media")
	if err != nil {
		return err
	}

	secureBootMedia := provisioningAdapterMiddleware.NewSecureBootMediaPortWithSlog(
		provisioningAdapterMiddleware.NewSecureBootMediaPortWithMetrics(
			securebootmedia.New(secureBootMediaRoot, d.mediaRecords(dbWithTransaction, provisioning.MediaTypeSecureBoot, config.SecureBootMediaCacheTTL)),
		),
	)

	serverSvc := d.setupServerService(dbWithTransaction, client, runner, tokenSvc, nil, channelSvc, updateSvc, warningLogEmitter, biosProfile, seedImageProgress, secureBootMedia, secureBootCatalog)
	artifactsRoot, err := d.openSubRoot(d.varRoot, "artifacts")
	if err != nil {
		return err
	}

	clusterArtifacts := provisioningClusterArtifactRepo.New(
		dbWithTransaction,
		artifactsRoot,
		memberfiles.NewTargets(func() memberfiles.Cluster { return d.membershipSvc }),
	)

	clusterArtifactRepo := provisioningRepoMiddleware.NewClusterArtifactRepoWithSlog(
		provisioningRepoMiddleware.NewClusterArtifactRepoWithMetrics(
			clusterArtifacts,
		),
	)

	clusterSvc, err := d.setupClusterService(dbWithTransaction, client, serverSvc, tokenSvc, inventoryInventoryAggregateSvc, warningLogEmitter, clusterArtifactRepo)
	if err != nil {
		return err
	}

	updateSvc.SetServerService(serverSvc)
	channelSvc.SetServerService(serverSvc)
	channelSvc.SetClusterService(clusterSvc)
	channelSvc.SetTokenService(tokenSvc)
	tokenSvc.SetServerService(serverSvc)
	serverSvc.SetClusterService(clusterSvc)
	clusterTemplateSvc := d.setupClusterTemplateService(dbWithTransaction)

	// The mover, the removal checks and the backup reach the membership service once it is set up.
	fileMover := memberfiles.NewMover(
		func() memberfiles.Cluster { return d.membershipSvc },
		updateRepo,
		incusImageRepo,
		clusterArtifactRepo,
	)

	d.systemSvc = d.setupSystemService(serverSvc, clusterSvc, fileMover)
	supportBundleSvc := setupSupportBundleService(serverSvc, clusterSvc, client, d.supportBundleTasks)

	restored := d.systemSvc.IsRestoreApplied(ctx)

	// Background tasks
	// Monitor lifecycle events before the other tasks, e.g. the initial inventory refresh.
	// Prefer to start the seed image generation before the server deployment.
	// The handover does not guarantee this order, so the deployment tries again.
	tasks := append([]clusteringSvc.LeaderTask{lifecycleEventsMonitorTask(clusterSvc), seedImageGenerationTask()}, d.backgroundTasks(updateSvc, imageSourceSvc, serverSvc, clusterSvc, warningLogEmitter)...)

	// Setup API routes
	membershipSvc, isClustered, err := d.setupClusterMembershipService(ctx, localDB, tasks, warningSvc,
		clusteringSvc.WithRemovalChecks(d.memberRemovalChecks(fileMover, serverSvc, secureBootMedia)...),
		clusteringSvc.WithJoinCheck(d.joinCheck(serverSvc, clusterSvc)),
	)
	if err != nil {
		return err
	}

	d.membershipSvc = membershipSvc

	serveMux, inventorySyncers, err := d.setupAPIRoutes(
		ctx,
		updateSvc,
		tokenSvc,
		serverSvc,
		clusterSvc,
		clusterTemplateSvc,
		channelSvc,
		warningSvc,
		inventoryInventoryAggregateSvc,
		imageSourceSvc,
		incusImageSvc,
		seedImageProgress,
		secureBootMedia,
		membershipSvc,
		fileMover,
		supportBundleSvc,
		dbWithTransaction,
	)
	if err != nil {
		return err
	}

	inventorySyncers[domain.ResourceTypeServer] = serverSvc

	clusterSvc.SetInventorySyncers(inventorySyncers)

	// Setup API server
	errorLogger := &log.Logger{}
	errorLogger.SetOutput(httpErrorLogger{})

	// Keep the metrics middleware inside of the middlewares that copy the
	// request. A copy does not receive the matched pattern. The shutdown gate
	// does not copy the request. It is inside, so the metrics include the
	// refused requests.
	compressedMux, err := compressionMiddleware(metrics.HTTPMiddleware(shutdownGate(&d.shuttingDown, serveMux)))
	if err != nil {
		return err
	}

	d.server = &http.Server{
		Handler: componentMiddleware(
			logger.RequestIDMiddleware(
				logger.AccessLogMiddleware(
					compressedMux,
				),
			),
		),
		IdleTimeout: 30 * time.Second,
		ErrorLog:    errorLogger,
	}

	// The streamed support bundles would hold the shutdown of the server up.
	d.shutdownFuncs = append(d.shutdownFuncs, d.supportBundleTasks.Stop)
	d.shutdownFuncs = append(d.shutdownFuncs, apiShutdownFuncs(d.server, d.requestTasks.Stop, imageFlasher)...)

	group, errgroupCtx := errgroup.WithContext(context.Background())
	d.errgroup = group

	// If the network configuration changes, we need to reload the API server on TCP.
	lifecycle.NetworkUpdateSignal.AddListener(func(ctx context.Context, sn apisystem.NetworkLocal) {
		err := d.setupTCPListener(ctx, sn)
		if err != nil {
			slog.ErrorContext(ctx, "Failed to reload network config", logger.Err(err))
		}
	})

	// API server on unix socket
	err = d.setupSocketListener(ctx)
	if err != nil {
		return err
	}

	// API server on TCP
	err = d.setupTCPListener(ctx, config.GetLocalNetwork())
	if err != nil {
		return err
	}

	globalDBTX, err := d.initGlobalDB(ctx, isClustered, membershipSvc, config.GetLocalNetwork().ClusterAddress, localDB)
	if err != nil {
		return err
	}

	dbWithTransaction.Register(globalDBTX)

	unregisterStateMetrics, err := registerStateCollectors(metrics.Registerer(), d.stateCollectors(dbWithTransaction, isClustered, fileMover))
	if err != nil {
		return err
	}

	d.shutdownFuncs = append(d.shutdownFuncs, unregisterStateMetrics)

	// On update of the security configuration, perform reload of the security
	// related infrastructure. A failure is reported, so a change reloaded from
	// another cluster member is reverted.
	// The reload releases the requests held while starting, so it must not run before the database is registered.
	lifecycle.SecurityUpdateSignal.AddListenerWithErr(func(ctx context.Context, cfg apisystem.Security) error {
		return d.securityConfigReload(ctx, cfg)
	})

	// Load the shared security configuration from the database.
	err = d.securityConfigReload(ctx, config.GetSecurity())
	if err != nil {
		slog.ErrorContext(ctx, "Failed to load security config", logger.Err(err))
	}

	err = clusterArtifacts.MigrateNameLayout(ctx)
	if err != nil {
		return fmt.Errorf("Failed to migrate cluster artifacts: %w", err)
	}

	// File records deleted on other members while this one was offline should be removed.
	// After a restore, only once it is complete, since a roll back needs the files known to the previous database.
	pruneLocalFiles := func() {
		err := d.pruneLocalFiles(ctx, updateSvc, incusImageSvc, clusterArtifacts.Prune)
		if err != nil {
			slog.WarnContext(ctx, "Failed to prune stale local files", logger.Err(err))
		}
	}

	if !restored {
		pruneLocalFiles()
	}

	if restored {
		err = d.systemSvc.AbortRestoredOperations(ctx)
		if err != nil {
			return err
		}
	} else {
		membershipSvc.StartLeaderTasks()
	}

	lifecycle.UpdatesUpdateSignal.AddListener(func(ctx context.Context, _ apisystem.Updates) {
		d.selfRegisterClusterMember(ctx, serverSvc)
	})

	d.selfRegisterClusterMember(ctx, serverSvc)

	for _, memberTask := range d.memberTasks(serverSvc, imageFlasher, secureBootMedia) {
		d.shutdownFuncs = append(d.shutdownFuncs, memberTask(ctx))
	}

	timeoutCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	err = d.incusOSSelfRegister(timeoutCtx)
	cancel()
	if err != nil {
		return fmt.Errorf("IncusOS self registration: %w", err)
	}

	timeoutCtx, cancel = context.WithTimeout(ctx, 3*time.Second)
	err = d.incusOSDisableAutoReboot(timeoutCtx)
	cancel()
	if err != nil {
		slog.WarnContext(ctx, "Failed to disable IncusOS auto-reboot on cluster member", logger.Err(err))
	}

	timeoutCtx, cancel = context.WithTimeout(ctx, 3*time.Second)
	err = d.incusOSSelfPoll(timeoutCtx, serverSvc)
	cancel()
	if err != nil {
		slog.WarnContext(ctx, "IncusOS startup self poll", logger.Err(err))
	}

	clusterTaskStop := clusterHeartbeatTask(ctx, membershipSvc)
	d.shutdownFuncs = append(d.shutdownFuncs, func(ctx context.Context) error {
		return clusterTaskStop(deadlineFrom(ctx, time.Second*3))
	})

	// Stop the membership after the heartbeats, which need the database.
	d.shutdownFuncs = append(d.shutdownFuncs, membershipSvc.Stop)

	// Hand over the role first, since the leader changes the role of this member through its API.
	// A restart to enable, join or reset the membership has no role to hand over and stops the API first.
	d.shutdownFuncs = append([]func(context.Context) error{func(ctx context.Context) error {
		if d.restarting.Load() {
			return nil
		}

		return membershipSvc.HandOverRole(ctx)
	}}, d.shutdownFuncs...)

	// Finalize daemon start
	// Wait for immediate errors during startup.
	select {
	case <-errgroupCtx.Done():
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer shutdownCancel()
		return d.Stop(shutdownCtx)

	case <-time.After(50 * time.Millisecond):
		// Grace period we wait for potential immediate errors from serving the http server.
	}

	if restored {
		err = d.systemSvc.CompleteRestore(ctx)
		if err != nil {
			return fmt.Errorf("Failed to complete restore: %w", err)
		}

		slog.InfoContext(ctx, "Restore from backup completed")

		pruneLocalFiles()

		// Started last to not act on a restore, which might be rolled back.
		membershipSvc.StartLeaderTasks()
	}

	return nil
}

func prepare(db clusteringSvc.GlobalRaftRepo) (transaction.DBTX, error) {
	internalTx.Register(db)
	dbWithTransaction, ok := db.DBTX().(transaction.Preparer)
	if !ok {
		return nil, fmt.Errorf("Unexpected transaction container %T", db.DBTX())
	}

	var err error

	clusterEntities.PreparedStmts, err = clusterEntities.PrepareStmts(dbWithTransaction, false)
	if err != nil {
		return nil, err
	}

	imageEntities.PreparedStmts, err = imageEntities.PrepareStmts(dbWithTransaction, false)
	if err != nil {
		return nil, err
	}

	provisioningEntities.PreparedStmts, err = provisioningEntities.PrepareStmts(dbWithTransaction, false)
	if err != nil {
		return nil, err
	}

	inventoryEntities.PreparedStmts, err = inventoryEntities.PrepareStmts(dbWithTransaction, false)
	if err != nil {
		return nil, err
	}

	localartifactEntities.PreparedStmts, err = localartifactEntities.PrepareStmts(dbWithTransaction, false)
	if err != nil {
		return nil, err
	}

	warningEntities.PreparedStmts, err = warningEntities.PrepareStmts(dbWithTransaction, false)
	if err != nil {
		return nil, err
	}

	return dbWithTransaction, nil
}

// openRoots opens the var and cache directories as roots.
func (d *Daemon) openRoots() error {
	var err error

	d.varRoot, err = file.MkdirAllOpenRoot(d.env.VarDir(), 0o750)
	if err != nil {
		return fmt.Errorf("Failed to open var directory: %w", err)
	}

	d.cacheRoot, err = file.MkdirAllOpenRoot(d.env.CacheDir(), 0o700)
	if err != nil {
		return fmt.Errorf("Failed to open cache directory: %w", err)
	}

	return nil
}

// openSubRoot opens the directory name in parent as root. It creates the
// directory if it is missing. closeRoots closes the returned root.
func (d *Daemon) openSubRoot(parent *os.Root, name string) (*os.Root, error) {
	root, err := file.MkdirAllOpenSubRoot(parent, name, 0o700)
	if err != nil {
		return nil, err
	}

	d.subRoots = append(d.subRoots, root)

	return root, nil
}

// closeRoots closes all roots of the daemon.
func (d *Daemon) closeRoots() error {
	errs := []error{}

	for _, root := range append(d.subRoots, d.varRoot, d.cacheRoot) {
		if root != nil {
			errs = append(errs, root.Close())
		}
	}

	return errors.Join(errs...)
}

func (d *Daemon) loadClientCertificate(ctx context.Context) {
	clientCert, err := d.varRoot.ReadFile(config.ClientCertificateFilename)
	if err != nil {
		slog.WarnContext(ctx, "failed to read client certificate", slog.String("file", config.ClientCertificateFilename), logger.Err(err))
	}

	clientKey, err := d.varRoot.ReadFile(config.ClientKeyFilename)
	if err != nil {
		slog.WarnContext(ctx, "failed to read client key", slog.String("file", config.ClientKeyFilename), logger.Err(err))
	}

	d.clientKeypair.Set(string(clientCert), string(clientKey))
}

func (d *Daemon) setupClusterMembershipService(ctx context.Context, localDB *clusterRepo.LocalDB, tasks []clusteringSvc.LeaderTask, warnings warning.WarningEmitter, opts ...clusteringSvc.Option) (clusteringSvc.MembershipService, bool, error) {
	// go-cowsql opens the raft database by path.
	localRepo := clusterRepo.NewRaftRepo(localDB, filepath.Join(d.varRoot.Name(), "database"), d.systemSvc)
	isClustered, err := cowsqlmembership.Enabled(localRepo)
	if err != nil {
		return nil, false, err
	}

	localCert, err := clusteringSvc.FindOrGenCertInfo(d.varRoot, config.ServerCertificateFilename, config.ServerKeyFilename)
	if err != nil {
		return nil, false, err
	}

	// Until clustered, the server certificate is used as the cluster certificate.
	clusterCert := localCert
	if isClustered {
		clusterCert, err = clusteringSvc.FindOrGenCertInfo(d.varRoot, "cluster.crt", "cluster.key")
		if err != nil {
			return nil, false, err
		}
	}

	acme := systemAdapterMiddleware.NewACMEPortWithMetrics(
		systemACME.New(),
	)

	// The raft repos aren't wrapped, they run every transaction of the daemon.
	svc, err := clusteringSvc.NewClusterMembershipService(ctx, acme, d.varRoot, d.systemSvc, d.listeners, localRepo, clusterCert, localCert, tasks, warnings, opts...)
	if err != nil {
		return nil, false, err
	}

	return clusterServiceMiddleware.NewMembershipServiceWithSlog(
		clusterServiceMiddleware.NewMembershipServiceWithMetrics(
			svc,
		),
	), isClustered, nil
}

func (d *Daemon) initGlobalDB(ctx context.Context, isClustered bool, membership clusteringSvc.MembershipService, clusterAddress string, localDB *clusterRepo.LocalDB) (dbdriver.DBTX, error) {
	globalRepo, err := openCowsqlGlobalDB(ctx, isClustered, membership, clusterAddress)
	if err != nil {
		return nil, err
	}

	d.globalRepo = globalRepo

	dbtx, err := prepare(globalRepo)
	if err != nil {
		return nil, err
	}

	slog.InfoContext(ctx, "Cluster database startup completed")

	configRepo := clusterRepoMiddleware.NewConfigRepoWithSlog(
		clusterRepoMiddleware.NewConfigRepoWithMetrics(
			clusterRepo.NewConfigRepo(globalRepo),
		),
	)
	err = membership.Enable(ctx, clusterAddress, clusterRepo.NewJoinTokenRepo(globalRepo), configRepo, globalRepo)
	if err != nil {
		return nil, err
	}

	sharedCfg, err := configRepo.GetSharedConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("Failed to read shared config: %w", err)
	}

	err = config.LoadShared(ctx, *sharedCfg, membership)
	if err != nil {
		return nil, err
	}

	// Apply all patches that need to be run before daemon security infrastructure
	// like certificates, authenticators and authorizers are initialized.
	err = patches.Apply(ctx, dbtx, localDB, d.varRoot, d.cacheRoot, patches.PreSecurityInfrastructure)
	if err != nil {
		return nil, err
	}

	return dbtx, nil
}

// openCowsqlGlobalDB opens the global db with cowsql backend.
func openCowsqlGlobalDB(ctx context.Context, isClustered bool, membership clusteringSvc.MembershipService, clusterAddress string) (clusteringSvc.GlobalRaftRepo, error) {
	var globalRepo clusteringSvc.GlobalRaftRepo
	for {
		globalDB, err := clusteringSvc.OpenGlobalDB(ctx, membership, isClustered, clusterAddress)
		if err != nil && !errors.Is(err, cowsql.ErrSomeNodesAreBehind) {
			return nil, err
		}

		globalRepo = clusterRepo.NewGlobalRaftRepo(globalDB)
		if err != nil {
			membership.SetGlobalDB(globalRepo)

			clusterTaskStop := clusterHeartbeatTask(ctx, membership)
			waitUpgradeNotification(ctx, membership.Gateway())
			_ = clusterTaskStop(time.Second)

			membership.SetGlobalDB(nil)
			_ = globalDB.Close()

			if ctx.Err() != nil {
				return nil, fmt.Errorf("Stopped waiting for the other members to upgrade: %w", ctx.Err())
			}

			continue
		}

		break
	}

	return globalRepo, nil
}

// waitUpgradeNotification returns early if ctx is canceled.
// The wait of the gateway does not support a context.
func waitUpgradeNotification(ctx context.Context, gateway interface{ WaitUpgradeNotification() }) {
	done := make(chan struct{})
	//gohawk:ignore goroutineownership the gateway limits the wait to one minute
	go func() {
		defer close(done)
		gateway.WaitUpgradeNotification()
	}()

	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (d *Daemon) initAndLoadServerCert() error {
	certFile := filepath.Join(d.varRoot.Name(), config.ServerCertificateFilename)
	keyFile := filepath.Join(d.varRoot.Name(), config.ServerKeyFilename)

	// Ensure that the certificate exists, or create a new one if it does not.
	err := incustls.FindOrGenCert(certFile, keyFile, false, true)
	if err != nil {
		return err
	}

	certificateFilename := config.ServerCertificateFilename
	keyFilename := config.ServerKeyFilename

	// When clustered, the server certificate is only used for member trust.
	if d.env.Clustered() {
		certificateFilename = config.ClusterCertificateFilename
		keyFilename = config.ClusterKeyFilename
	}

	certificatePEM, err := d.varRoot.ReadFile(certificateFilename)
	if err != nil {
		return fmt.Errorf("Failed to read certificate from %q: %w", certificateFilename, err)
	}

	keyPEM, err := d.varRoot.ReadFile(keyFilename)
	if err != nil {
		return fmt.Errorf("Failed to read key from %q: %w", keyFilename, err)
	}

	d.apiCertificate, err = tls.X509KeyPair(certificatePEM, keyPEM)
	if err != nil {
		return fmt.Errorf("Failed to validate certificate key pair: %w", err)
	}

	return nil
}

// clusterMemberFingerprints returns the fingerprints of the certificates of the cluster members.
func (d *Daemon) clusterMemberFingerprints() []string {
	if d.membershipSvc == nil {
		return []string{}
	}

	return slices.Collect(maps.Keys(d.membershipSvc.TrustedClients()))
}

func (d *Daemon) securityConfigReload(ctx context.Context, cfg apisystem.Security) error {
	d.configReloadMu.Lock()
	defer d.configReloadMu.Unlock()

	// Cancel background connection retries from the previous configuration.
	if d.securityRetryCancel != nil {
		d.securityRetryCancel()
	}

	// Detached context for background connection retries, which needs to
	// outlive ctx, e.g. if the reload is triggered by an API request.
	retryCtx, retryCancel := context.WithCancel(logger.DetachedContext(ctx))
	d.securityRetryCancel = retryCancel

	var errs []error

	// UnixSocket authenticator is always available.
	authers := []authn.Auther{
		authnmiddleware.NewAutherWithSlog(
			authnunixsocket.UnixSocket{},
			authnmiddleware.AutherWithSlogWithComponent(componentAuthnUnixSocket),
		),
	}

	// Setup OIDC authentication.
	if oidcEnabled(cfg.OIDC) {
		var err error
		newOIDCVerifier, err := authnoidc.NewVerifier(retryCtx, cfg.OIDC.Issuer, cfg.OIDC.ClientID, cfg.OIDC.Scope, cfg.OIDC.Audience, cfg.OIDC.Claim)
		if err != nil {
			errs = append(errs, err)
		} else {
			*d.oidcVerifier = *newOIDCVerifier

			authers = append(authers,
				authnmiddleware.NewAutherWithSlog(
					authnoidc.New(newOIDCVerifier),
					authnmiddleware.AutherWithSlogWithComponent(authnoidc.Component),
				),
			)
		}
	}

	// Setup client cert fingerprint authentication.
	trustedFingerprints := slices.Clone(cfg.TrustedTLSClientCertFingerprints)

	// The trusted client certificates grant access just like a bare fingerprint does.
	// The fingerprints of the valid certificates are used even if others fail to
	// parse, so a single invalid certificate does not lock everybody out.
	certificateFingerprints, err := securitytls.CertificateFingerprints(cfg.TrustedTLSClientCertificates)
	if err != nil {
		errs = append(errs, fmt.Errorf("Failed to derive fingerprints from the trusted client certificates: %w", err))
	}

	trustedFingerprints = append(trustedFingerprints, certificateFingerprints...)

	// Always trust our own client certificate if present.
	// This required to self connect if Operations Center is self-registered.
	clientFingerprint := func() []string {
		fingerprint := d.clientKeypair.Get().Fingerprint
		if fingerprint == "" {
			return nil
		}

		return []string{fingerprint}
	}

	// The metrics only certificates authenticate like the other trusted certificates.
	// The authorizer restricts them to metrics access.
	metricsCertificateFingerprints, err := securitytls.CertificateFingerprints(cfg.TrustedTLSMetricsClientCertificates)
	if err != nil {
		errs = append(errs, fmt.Errorf("Failed to derive fingerprints from the metrics only certificates: %w", err))
	}

	metricsFingerprints := slices.Concat(cfg.TrustedTLSMetricsClientCertFingerprints, metricsCertificateFingerprints)

	configTLS := func() []string {
		return slices.Concat(trustedFingerprints, clientFingerprint(), metricsFingerprints)
	}

	authers = append(authers,
		authnmiddleware.NewAutherWithSlog(
			authntls.New(configTLS, d.clusterMemberFingerprints),
			authnmiddleware.AutherWithSlogWithComponent(componentAuthnTLS),
		),
	)

	// Apply valid authers even on error so one broken setting does not block all clients.
	d.authenticator.Replace(authn.New(authers, authn.WithTrustedForward(d.isClusterMemberRequest)))

	authorizers := []authz.Authorizer{
		authzmiddleware.NewAuthorizerWithSlog(
			unixsocket.New(),
			authzmiddleware.AuthorizerWithSlogWithComponent(componentAuthzUnixSocket),
		),
		authzmiddleware.NewAuthorizerWithSlog(
			authztls.New(ctx, trustedFingerprints,
				authztls.WithCertificateFingerprintSources(clientFingerprint, d.clusterMemberFingerprints),
				authztls.WithMetricsCertificateFingerprints(metricsFingerprints),
			),
			authzmiddleware.AuthorizerWithSlogWithComponent(componentAuthzTLS),
		),
	}

	if cfg.OpenFGA.APIURL != "" && cfg.OpenFGA.APIToken != "" && cfg.OpenFGA.StoreID != "" {
		openfgaAuthorizer, err := authzopenfga.New(retryCtx, cfg.OpenFGA.APIURL, cfg.OpenFGA.APIToken, cfg.OpenFGA.StoreID)
		if err != nil {
			errs = append(errs, err)
		} else {
			authorizers = append(authorizers,
				authzmiddleware.NewAuthorizerWithSlog(
					openfgaAuthorizer,
					authzmiddleware.AuthorizerWithSlogWithComponent(authzopenfga.Component),
				),
			)
		}
	}

	// If OIDC is configured and OpenFGA is explicitly not configured, grant
	// unrestricted access to all authenticated OIDC users.
	if oidcEnabled(cfg.OIDC) && cfg.OpenFGA.APIURL == "" && cfg.OpenFGA.APIToken == "" && cfg.OpenFGA.StoreID == "" {
		authorizers = append(authorizers,
			authzmiddleware.NewAuthorizerWithSlog(
				oidcAuthorizer.New(),
				authzmiddleware.AuthorizerWithSlogWithComponent(componentAuthzOIDC),
			),
		)
	}

	d.replaceableAuthorizer.Replace(authzmiddleware.NewAuthorizerWithSlog(
		authzchain.New(authorizers...),
		authzmiddleware.AuthorizerWithSlogWithComponent(componentAuthzChain),
	))

	return errors.Join(errs...)
}

func (d *Daemon) setupIncusImageService(ctx context.Context, imageRepo image.ImageIncusRepo) (image.ImageIncusService, error) {
	imagesRoot, err := d.openSubRoot(d.varRoot, "images")
	if err != nil {
		return nil, err
	}

	imageFilesRepo := imageLocalfs.New(imagesRoot)

	// No download runs yet. A leftover temporary file comes from a crash.
	err = imageFilesRepo.RemovePartialFiles()
	if err != nil {
		slog.WarnContext(ctx, "Failed to remove the temporary files of interrupted image downloads", logger.Err(err))
	}

	imageIncusSvc := imageServiceMiddleware.NewImageIncusServiceWithSlog(
		imageServiceMiddleware.NewImageIncusServiceWithMetrics(
			image.NewIncusImage(
				imageRepo,
				imageRepoMiddleware.NewImageIncusFileRepoWithSlog(
					imageRepoMiddleware.NewImageIncusFileRepoWithMetrics(
						imageFilesRepo,
					),
				),
				imageAdapterMiddleware.NewSimplestreamsPortWithSlog(
					imageAdapterMiddleware.NewSimplestreamsPortWithMetrics(
						simplestreams.New(),
					),
				),
				imageAdapterMiddleware.NewXZPortWithSlog(
					imageAdapterMiddleware.NewXZPortWithMetrics(
						imageXZ.New(),
					),
				),
				image.WithFileTargets(
					imageAdapterMiddleware.NewImageFileTargetPortWithSlog(
						imageAdapterMiddleware.NewImageFileTargetPortWithMetrics(
							imagefiletarget.New(memberfiles.NewTargets(func() memberfiles.Cluster { return d.membershipSvc })),
						),
					),
				),
			),
		),
	)

	return imageIncusSvc, nil
}

func (d *Daemon) setupImageSourceService(db dbdriver.DBTX, incusImageSourcer image.IncusImageSourcePort) image.IncusImageSourceService {
	imageSourceSvc := imageServiceMiddleware.NewIncusImageSourceServiceWithSlog(
		imageServiceMiddleware.NewIncusImageSourceServiceWithMetrics(
			image.NewIncusSource(
				imageRepoMiddleware.NewIncusImageSourceRepoWithSlog(
					imageRepoMiddleware.NewIncusImageSourceRepoWithMetrics(
						imageSqlite.NewImageSource(db),
					),
				),
				incusImageSourcer,
			),
		),
	)

	return imageSourceSvc
}

func (d *Daemon) setupWarningService(db dbdriver.DBTX) warning.WarningService {
	warningSvc := warningServiceMiddleware.NewWarningServiceWithSlog(
		warningServiceMiddleware.NewWarningServiceWithMetrics(
			warning.NewWarningService(
				warningRepoMiddleware.NewWarningRepoWithSlog(
					warningRepoMiddleware.NewWarningRepoWithMetrics(
						warningSqlite.NewWarning(db),
					),
				),
			),
		),
	)

	return warningSvc
}

// stateCollectors returns the collectors for the state of the entities in the global database.
func (d *Daemon) stateCollectors(db dbdriver.DBTX, isClustered bool, fileMover memberfiles.Mover) map[*metrics.Component]stateCollector {
	isLeader := func(ctx context.Context) (bool, error) {
		return d.membershipSvc.Gateway().IsLeader(ctx)
	}

	collectors := map[*metrics.Component]stateCollector{
		componentStateProvisioning: newProvisioningStateCollector(isLeader,
			provisioningServiceMiddleware.NewStatisticsServiceWithSlog(
				provisioningServiceMiddleware.NewStatisticsServiceWithMetrics(
					provisioningStatistics.New(
						provisioningRepoMiddleware.NewStatisticsRepoWithSlog(
							provisioningRepoMiddleware.NewStatisticsRepoWithMetrics(
								provisioningSqlite.NewStatistics(db),
							),
						),
					),
				),
			),
		),
		componentStateInventory: newInventoryStateCollector(isLeader,
			inventoryServiceMiddleware.NewStatisticsServiceWithSlog(
				inventoryServiceMiddleware.NewStatisticsServiceWithMetrics(
					inventory.NewStatisticsService(
						inventoryRepoMiddleware.NewStatisticsRepoWithSlog(
							inventoryRepoMiddleware.NewStatisticsRepoWithMetrics(
								inventorySqlite.NewStatistics(db),
							),
						),
					),
				),
			),
		),
		componentStateImage: newImageStateCollector(isLeader,
			imageServiceMiddleware.NewStatisticsServiceWithSlog(
				imageServiceMiddleware.NewStatisticsServiceWithMetrics(
					image.NewStatisticsService(
						imageRepoMiddleware.NewStatisticsRepoWithSlog(
							imageRepoMiddleware.NewStatisticsRepoWithMetrics(
								imageSqlite.NewStatistics(db),
							),
						),
					),
				),
			),
		),
		componentStateWarning: newWarningStateCollector(isLeader,
			warningServiceMiddleware.NewStatisticsServiceWithSlog(
				warningServiceMiddleware.NewStatisticsServiceWithMetrics(
					warning.NewStatisticsService(
						warningRepoMiddleware.NewStatisticsRepoWithSlog(
							warningRepoMiddleware.NewStatisticsRepoWithMetrics(
								warningSqlite.NewStatistics(db),
							),
						),
					),
				),
			),
		),
	}

	// A standalone Operations Center has no members. Enabling clustering restarts the daemon.
	if isClustered {
		collectors[componentStateSystem] = newSystemStateCollector(isLeader, d.membershipSvc, fileMover.CountByTarget)
	}

	return collectors
}

func (d *Daemon) setupUpdatesService(updateRepo provisioning.UpdateRepo) (provisioning.UpdateService, error) {
	updatesRoot, err := d.openSubRoot(d.varRoot, "updates")
	if err != nil {
		return nil, err
	}

	repoUpdateFiles := provisioningLocalfs.New(
		updatesRoot,
		config.GetUpdates().SignatureVerificationRootCA,
	)

	// Make sure, the files repository learns about changes to the signature certificate.
	lifecycle.UpdatesUpdateSignal.AddListener(func(ctx context.Context, cfg apisystem.Updates) {
		repoUpdateFiles.UpdateConfig(ctx, cfg.SignatureVerificationRootCA)
	})

	updateServiceOptions := []provisioningUpdate.Option{
		provisioningUpdate.WithLatestLimit(3),
		provisioningUpdate.WithFileTargets(
			provisioningAdapterMiddleware.NewUpdateFileTargetPortWithSlog(
				provisioningAdapterMiddleware.NewUpdateFileTargetPortWithMetrics(
					updatefiletarget.New(memberfiles.NewTargets(func() memberfiles.Cluster { return d.membershipSvc })),
				),
			),
		),
	}

	updateServer := updateserver.New(
		config.GetUpdates().Source,
		config.GetUpdates().SignatureVerificationRootCA,
		config.GetUpdates().ImageServerAuthenticationByQueryParam,
		d.env,
	)
	listenerKey := uuid.New().String()
	lifecycle.UpdatesValidateSignal.AddListenerWithErr(func(ctx context.Context, su apisystem.Updates) error {
		return updateServer.SourceConnectionTest(ctx, su.Source, su.SignatureVerificationRootCA, su.ImageServerAuthenticationByQueryParam)
	}, listenerKey)
	lifecycle.UpdatesUpdateSignal.AddListener(func(ctx context.Context, cfg apisystem.Updates) {
		updateServer.UpdateConfig(ctx, cfg.Source, cfg.SignatureVerificationRootCA, cfg.ImageServerAuthenticationByQueryParam)
	}, listenerKey)
	runtime.AddCleanup(d, func(listenerKey string) {
		// config.UpdatesValidateSignal.RemoveListener(listenerKey)
		lifecycle.UpdatesUpdateSignal.RemoveListener(listenerKey)
	}, listenerKey)

	updateSvcBase := provisioningUpdate.New(
		updateRepo,
		provisioningRepoMiddleware.NewUpdateFilesRepoWithSlog(
			provisioningRepoMiddleware.NewUpdateFilesRepoWithMetrics(
				repoUpdateFiles,
			),
		),
		provisioningAdapterMiddleware.NewUpdateSourcePortWithSlog(
			provisioningAdapterMiddleware.NewUpdateSourcePortWithMetrics(
				updateServer,
			),
		),
		nil,
		updateServiceOptions...,
	)

	return provisioningServiceMiddleware.NewUpdateServiceWithSlog(
		provisioningServiceMiddleware.NewUpdateServiceWithMetrics(
			updateSvcBase,
		),
	), nil
}

// pruneLocalFiles removes the local files of updates, images and cluster artifacts not assigned to this member.
func (d *Daemon) pruneLocalFiles(ctx context.Context, updateSvc provisioning.UpdateService, imageSvc image.ImageIncusService, pruneClusterArtifacts func(ctx context.Context) error) error {
	localMemberID, err := d.membershipSvc.LocalMemberID()
	if err != nil {
		return err
	}

	updates, err := updateSvc.GetAll(ctx)
	if err != nil {
		return err
	}

	knownUpdateFiles := map[string]bool{}
	for _, update := range updates {
		if update.MemberID != localMemberID {
			continue
		}

		for _, updateFile := range update.Files {
			knownUpdateFiles[path.Join(update.UUID.String(), updateFile.Filename)] = true
		}

		knownUpdateFiles[path.Join(update.UUID.String(), provisioning.UpdateManifestFilename)] = true
	}

	images, err := imageSvc.GetAll(ctx)
	if err != nil {
		return err
	}

	knownImageFiles := map[string]bool{}
	for _, img := range images {
		if img.MemberID != localMemberID {
			continue
		}

		for versionIdentifier, imageVersion := range img.Versions {
			for filename := range imageVersion.Items {
				knownImageFiles[path.Join(filepath.ToSlash(img.FilePath()), versionIdentifier, filename)] = true
			}
		}
	}

	return errors.Join(
		memberfiles.DeleteUnknownFilesIn(d.varRoot, memberfiles.StoreUpdates, knownUpdateFiles),
		memberfiles.DeleteUnknownFilesIn(d.varRoot, memberfiles.StoreImages, knownImageFiles),
		pruneClusterArtifacts(ctx),
	)
}

func (d *Daemon) newImageFlasher(db dbdriver.DBTX, cacheRoot *os.Root, opts ...flasher.Option) *flasher.Flasher {
	opts = append([]flasher.Option{
		flasher.WithCacheRoot(cacheRoot),
		flasher.WithMediaRecords(d.mediaRecords(db, provisioning.MediaTypeSeedImage, config.SeedImageCacheTTL)),
		flasher.WithLeaderContext(func(ctx context.Context) (context.Context, context.CancelFunc, bool) {
			return d.leaderContext(ctx, seedImageGenerationTaskName, slog.Default())
		}),
	}, opts...)

	return flasher.New(config.GetNetwork().OperationsCenterAddress, d.apiCertificate, opts...)
}

func apiShutdownFuncs(server *http.Server, stopBackgroundTasks func(ctx context.Context) error, imageFlasher *flasher.Flasher) []func(ctx context.Context) error {
	return []func(ctx context.Context) error{
		// Requests might wait for the generation of a seed image, so cancel it before the API stops.
		imageFlasher.BeginStop,
		func(ctx context.Context) error {
			return shutdownServer(ctx, server)
		},
		// Once no request is served anymore, the background tasks the requests started are stopped.
		stopBackgroundTasks,
		imageFlasher.Stop,
	}
}

func (d *Daemon) setupTokenService(db dbdriver.DBTX, client provisioning.TokenClientPort, updateSvc provisioning.UpdateService, channelSvc provisioning.ChannelService) (provisioning.TokenService, *flasher.Flasher, error) {
	seedImageCacheRoot, err := d.openSubRoot(d.cacheRoot, seedImageCacheDir)
	if err != nil {
		return nil, nil, err
	}

	imageFlasher := d.newImageFlasher(db, seedImageCacheRoot)

	// Image flasher needs to learn about updates to the server certificate.
	lifecycle.ServerCertificateUpdateSignal.AddListener(func(_ context.Context, cert tls.Certificate) {
		imageFlasher.UpdateCertificate(cert)
	})
	// Image flasher needs to learn about updates the public Operations Center address.
	lifecycle.SharedNetworkUpdateSignal.AddListener(func(ctx context.Context, cfg apisystem.NetworkGlobal) {
		imageFlasher.UpdateServerURL(cfg.OperationsCenterAddress)
	})

	tokenSvc := provisioningServiceMiddleware.NewTokenServiceWithSlog(
		provisioningServiceMiddleware.NewTokenServiceWithMetrics(
			provisioningToken.New(
				provisioningRepoMiddleware.NewTokenRepoWithSlog(
					provisioningRepoMiddleware.NewTokenRepoWithMetrics(
						provisioningSqlite.NewToken(db),
					),
				),
				updateSvc,
				channelSvc,
				provisioningAdapterMiddleware.NewFlasherPortWithMetrics(
					imageFlasher,
				),
				provisioningAdapterMiddleware.NewTokenClientPortWithMetrics(
					provisioningAdapterMiddleware.NewTokenClientPortWithErrorWrapper(
						client,
						domain.RetryableWrapper(),
					),
				),
				provisioningToken.WithDeployableApplications(d.deployableApplications),
			),
		),
	)

	lifecycle.BMCVirtualMediaSignal.AddListener(func(ctx context.Context, msg lifecycle.BMCVirtualMediaMessage) {
		switch msg.Operation {
		case lifecycle.BMCVirtualMediaOperationAttach:
			slog.DebugContext(ctx, "Installation media attached", slog.String("name", msg.Server), slog.String("virtual_media_id", msg.VirtualMediaID))

		case lifecycle.BMCVirtualMediaOperationDetach:
			// A cached image is shared by all servers installed from the same
			// token seed, so detaching one of them must not remove it. Cached
			// images are removed time based instead.
			slog.DebugContext(ctx, "Installation media detached", slog.String("name", msg.Server), slog.String("virtual_media_id", msg.VirtualMediaID))
		}
	})

	return tokenSvc, imageFlasher, nil
}

func (d *Daemon) setupServerService(
	db dbdriver.DBTX,
	client provisioning.ServerClientPort,
	runner scriptlet.Runner,
	tokenSvc provisioning.TokenService,
	clusterSvc provisioning.ClusterService,
	channelSvc provisioning.ChannelService,
	updateSvc provisioning.UpdateService,
	warningSvc provisioning.WarningServicePort,
	biosProfile provisioning.BIOSProfilePort,
	seedImageProgress provisioning.SeedImageProgressPort,
	secureBootMedia provisioning.SecureBootMediaPort,
	secureBootCatalog provisioning.SecureBootCertificateCatalogPort,
) provisioning.ServerService {
	serverSvc := provisioningServer.New(
		provisioningRepoMiddleware.NewServerRepoWithSlog(
			provisioningRepoMiddleware.NewServerRepoWithMetrics(
				provisioningSqlite.NewServer(db),
			),
		),
		provisioningAdapterMiddleware.NewServerClientPortWithSlog(
			provisioningAdapterMiddleware.NewServerClientPortWithMetrics(
				provisioningAdapterMiddleware.NewServerClientPortWithErrorWrapper(
					client,
					domain.RetryableWrapper(),
				),
			),
		),
		provisioningAdapterMiddleware.NewServerScriptletPortWithMetrics(
			runner,
		),
		tokenSvc,
		clusterSvc,
		channelSvc,
		updateSvc,
		d.apiCertificate,
		provisioningServer.WithWarningEmitter(warningSvc),
		provisioningServer.WithBackgroundTasks(d.requestTasks),
		provisioningServer.WithOperationsCenterMember(d.operationsCenterMember),
		provisioningServer.WithOperationsCenterMembersContact(d.contactOperationsCenterMembers),
		provisioningServer.WithOperationsCenterMemberCertificates(d.isClusterMemberCertificate),
		provisioningServer.WithClustered(d.env.Clustered),
		provisioningServer.WithDeployableApplications(d.deployableApplications),
		provisioningServer.WithBIOSProfilePort(biosProfile),
		provisioningServer.WithSeedImageProgressPort(seedImageProgress),
		provisioningServer.WithSecureBootMediaPort(
			secureBootMedia,
			provisioningAdapterMiddleware.NewSecureBootCertificateSourcePortWithMetrics(
				d.env,
			),
			provisioningAdapterMiddleware.NewSecureBootCertificateCatalogPortWithMetrics(
				secureBootCatalog,
			),
		),
		provisioningServer.AddBMCServerClient(
			api.BMCAPITypeRedfishV1Generic,
			provisioningAdapterMiddleware.NewBMCServerClientPortWithSlog(
				provisioningAdapterMiddleware.NewBMCServerClientPortWithMetrics(
					provisioningAdapterMiddleware.NewBMCServerClientPortWithErrorWrapper(
						redfish.New(
							redfish.WithSecureBootCertificates(d.env),
						),
						redfish.ErrorWrapper(),
					),
				),
			),
		),
	)

	selfRegister := func(ctx context.Context) {
		err := serverSvc.SelfRegisterOperationsCenter(ctx)
		if err != nil {
			slog.WarnContext(ctx, "failed to update server URL", logger.Err(err))
		}
	}

	// Server service needs to learn about updates of the REST server address.
	lifecycle.NetworkUpdateSignal.AddListener(func(ctx context.Context, _ apisystem.NetworkLocal) {
		selfRegister(ctx)
	})

	// The public Operations Center address is part of the shared network config.
	lifecycle.SharedNetworkUpdateSignal.AddListener(func(ctx context.Context, _ apisystem.NetworkGlobal) {
		selfRegister(ctx)
	})

	// Server service needs to learn about updates of the server certificate.
	lifecycle.ServerCertificateUpdateSignal.AddListenerWithErr(func(ctx context.Context, c tls.Certificate) error {
		return serverSvc.UpdateServerCertificate(ctx, c)
	})

	return provisioningServiceMiddleware.NewServerServiceWithSlog(
		provisioningServiceMiddleware.NewServerServiceWithMetrics(
			serverSvc,
		),
	)
}

func (d *Daemon) setupClusterService(
	db dbdriver.DBTX,
	client provisioning.ClusterClientPort,
	serverSvc provisioning.ServerService,
	tokenSvc provisioning.TokenService,
	inventoryAggregateSvc inventory.InventoryAggregateService,
	warningSvc provisioning.WarningServicePort,
	clusterArtifactRepo provisioning.ClusterArtifactRepo,
) (provisioning.ClusterService, error) {
	// Terraform runs as an external tool, which requires an absolute path. The
	// directory is created in the temporary directory of the system.
	tmpTerraformDir, err := os.MkdirTemp("", "operations-center-terraform-*") //nolint:forbidigo // External tool needs an absolute path.
	if err != nil {
		return nil, fmt.Errorf("Failed to create the temporary directory for terraform: %w", err)
	}

	terraformRoot, err := os.OpenRoot(tmpTerraformDir)
	if err != nil {
		return nil, fmt.Errorf("Failed to open the temporary directory for terraform: %w", err)
	}

	d.subRoots = append(d.subRoots, terraformRoot)

	terraformProvisioner, err := terraform.New(
		terraformRoot,
		d.clientKeypair,
	)
	if err != nil {
		return nil, err
	}

	return provisioningServiceMiddleware.NewClusterServiceWithSlog(
		provisioningServiceMiddleware.NewClusterServiceWithMetrics(
			provisioningCluster.New(
				provisioningRepoMiddleware.NewClusterRepoWithSlog(
					provisioningRepoMiddleware.NewClusterRepoWithMetrics(
						provisioningSqlite.NewCluster(db),
					),
				),
				clusterArtifactRepo,
				provisioningAdapterMiddleware.NewClusterClientPortWithSlog(
					provisioningAdapterMiddleware.NewClusterClientPortWithMetrics(
						provisioningAdapterMiddleware.NewClusterClientPortWithErrorWrapper(
							client,
							domain.RetryableWrapper(),
						),
					),
				),
				serverSvc,
				tokenSvc,
				nil,
				provisioningAdapterMiddleware.NewClusterProvisioningPortWithMetrics(
					terraformProvisioner,
				),
				inventoryAggregateSvc,
				provisioningCluster.WithWarningEmitter(warningSvc),
				provisioningCluster.WithDeployableApplications(d.deployableApplications),
			),
		),
	), nil
}

func (d *Daemon) setupClusterTemplateService(db dbdriver.DBTX) provisioning.ClusterTemplateService {
	return provisioningServiceMiddleware.NewClusterTemplateServiceWithSlog(
		provisioningServiceMiddleware.NewClusterTemplateServiceWithMetrics(
			provisioningClusterTemplate.New(
				provisioningRepoMiddleware.NewClusterTemplateRepoWithSlog(
					provisioningRepoMiddleware.NewClusterTemplateRepoWithMetrics(
						provisioningSqlite.NewClusterTemplate(db),
					),
				),
			),
		),
	)
}

func (d *Daemon) setupChannelService(db dbdriver.DBTX, updateSvc provisioning.UpdateService) provisioning.ChannelService {
	return provisioningServiceMiddleware.NewChannelServiceWithSlog(
		provisioningServiceMiddleware.NewChannelServiceWithMetrics(
			provisioningChannel.New(
				provisioningRepoMiddleware.NewChannelRepoWithSlog(
					provisioningRepoMiddleware.NewChannelRepoWithMetrics(
						provisioningSqlite.NewChannel(db),
					),
				),
				updateSvc,
			),
		),
	)
}

func (d *Daemon) setupSystemService(serverSvc provisioning.ServerService, clusterSvc provisioning.ClusterService, fileMover memberfiles.Mover) system.SystemService {
	return systemServiceMiddleware.NewSystemServiceWithSlog(
		systemServiceMiddleware.NewSystemServiceWithMetrics(
			system.NewSystemService(
				d.env, serverSvc,
				systemRepoMiddleware.NewCacheRepoWithSlog(
					systemRepoMiddleware.NewCacheRepoWithMetrics(
						systemLocalfs.New(d.cacheRoot, seedImageCacheDir),
					),
				),
				// Do not wrap with slog. This repo handles the private key of the server.
				systemRepoMiddleware.NewCertificateRepoWithMetrics(
					systemLocalfs.NewCertificate(d.varRoot, systemLocalfs.WithClustered(d.env.Clustered)),
				),
				// Do not wrap with slog. The port handles the private key of the server and provider credentials.
				systemAdapterMiddleware.NewACMEPortWithMetrics(
					systemACME.New(),
				),
				system.WithClusterCertificateUpdater(func(ctx context.Context, certificatePEM string, keyPEM string) error {
					return d.membershipSvc.UpdateClusterCertificate(ctx, certificatePEM, keyPEM)
				}),
				system.WithClusterMemberCertificates(d.isClusterMemberCertificate),
				system.WithClusterMembersOnlineCheck(func(ctx context.Context) error {
					if !d.env.Clustered() || d.membershipSvc == nil {
						return nil
					}

					return d.membershipSvc.CheckMembersOnline(ctx)
				}),
				system.WithBackup(
					clusterSvc,
					systemRepoMiddleware.NewDatabaseRepoWithSlog(
						systemRepoMiddleware.NewDatabaseRepoWithMetrics(
							systemSqlite.NewDatabase(func(ctx context.Context) (map[string][]byte, error) {
								return d.membershipSvc.DumpGlobalDatabase(ctx)
							}),
						),
					),
					systemRepoMiddleware.NewBackupRepoWithSlog(
						systemRepoMiddleware.NewBackupRepoWithMetrics(
							systemLocalfs.NewBackup(d.varRoot),
						),
					),
					systemRepoMiddleware.NewMemberFilesRepoWithSlog(
						systemRepoMiddleware.NewMemberFilesRepoWithMetrics(
							systemMemberfiles.New(fileMover),
						),
					),
					d.requestRestart,
				),
			),
		),
	)
}

func setupSupportBundleService(serverSvc provisioning.ServerService, clusterSvc provisioning.ClusterService, client supportbundle.SupportBundleClientPort, tasks *task.Detached) supportbundle.SupportBundleService {
	return supportBundleServiceMiddleware.NewSupportBundleServiceWithSlog(
		supportBundleServiceMiddleware.NewSupportBundleServiceWithMetrics(
			supportbundle.New(
				clusterSvc,
				serverSvc,
				supportBundleAdapterMiddleware.NewSupportBundleClientPortWithSlog(
					supportBundleAdapterMiddleware.NewSupportBundleClientPortWithMetrics(
						supportBundleAdapterMiddleware.NewSupportBundleClientPortWithErrorWrapper(
							client,
							domain.RetryableWrapper(),
						),
					),
				),
				tasks,
			),
		),
	)
}

// requestRestart asks the daemon to restart. It does not block.
func (d *Daemon) requestRestart() {
	d.restarting.Store(true)

	select {
	case d.restartCh <- struct{}{}:
	default:
	}
}

// RestartRequested is signaled, once the daemon asks to be restarted.
func (d *Daemon) RestartRequested() <-chan struct{} {
	return d.restartCh
}

func (d *Daemon) setupAPIRoutes(
	ctx context.Context,
	updateSvc provisioning.UpdateService,
	tokenSvc provisioning.TokenService,
	serverSvc provisioning.ServerService,
	clusterSvc provisioning.ClusterService,
	clusterTemplateSvc provisioning.ClusterTemplateService,
	channelSvc provisioning.ChannelService,
	warningSvc warning.WarningService,
	inventoryInventoryAggregateSvc inventory.InventoryAggregateService,
	imageSourceSvc image.IncusImageSourceService,
	incusImageSvc image.ImageIncusService,
	seedImageProgress provisioning.SeedImageProgressPort,
	secureBootMedia provisioning.SecureBootMediaPort,
	membershipSvc clusteringSvc.MembershipService,
	fileMover memberfiles.Mover,
	supportBundleSvc supportbundle.SupportBundleService,
	db *dbtxWrapper,
) (*http.ServeMux, map[domain.ResourceType]provisioning.InventorySyncer, error) {
	// serverClientProvider is a provider of a client to access (Incus) servers
	// or clusters.
	serverClientProvider := serverMiddleware.NewServerClientWithSlog(
		serverMiddleware.NewServerClientWithMetrics(
			serverMiddleware.NewServerClientWithErrorWrapper(
				incusAdapter.New(
					d.clientKeypair,
				),
				domain.RetryableWrapper(),
			),
		),
	)

	serveMux := http.NewServeMux()
	// TODO: Move access log and request ID middlewares here
	router := newRouter(serveMux)

	embeddedUI := ui.FS()

	var uiRoot *os.Root
	if embeddedUI == nil {
		var err error

		uiRoot, err = d.openUIRoot(ctx)
		if err != nil {
			return nil, nil, err
		}
	}

	registerUIHandlers(ctx, router, embeddedUI, uiRoot)
	for p, f := range membershipSvc.HandlerFuncs() {
		router.HandleFunc(p, f)
	}

	registerWellKnownHandler(router)

	const osRouterPrefix = "/os"
	osRouter := router.SubGroup(osRouterPrefix).AddMiddlewares(
		d.authenticator.Middleware(),
	)
	registerOSProxy(osRouter, osRouterPrefix, d.authorizer, d.env)

	requireDatabase := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if db.get() == nil {
				err := response.SmartError(api.StatusErrorf(http.StatusTooEarly, "Database is still initializing")).Render(w)
				if err != nil {
					slog.WarnContext(r.Context(), "Render error response failed", logger.Err(err))
				}

				return
			}

			next(w, r)
		}
	}

	// The files stored on a member are only accessed by the other cluster members and through the local unix socket.
	requireClusterMemberOrLocal := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			protocol, ok := r.Context().Value(authn.CtxProtocol).(string)
			local := ok && protocol == api.AuthenticationMethodUnix
			if !local && !d.isClusterMemberRequest(r) {
				err := response.Forbidden(nil).Render(w)
				if err != nil {
					slog.WarnContext(r.Context(), "Render error response failed", logger.Err(err))
				}

				return
			}

			next(w, r)
		}
	}

	// The internal API is not versioned. It can change at any time.
	internalRouter := router.SubGroup("/internal").AddMiddlewares(
		d.authenticator.Middleware(),
	)
	registerInternalHandler(internalRouter.SubGroup("").AddMiddlewares(requireDatabase), d.authorizer, db)

	debugRouter := internalRouter.SubGroup("/debug")
	registerDebugHandler(debugRouter, d.authorizer)

	internalUpdatesRouter := internalRouter.SubGroup("/updates").AddMiddlewares(requireClusterMemberOrLocal, requireDatabase)
	refreshWarnings := memberRefreshWarnings{emitter: warningSvc, memberName: d.localMemberName}
	registerInternalUpdateFilesHandler(internalUpdatesRouter, d.authorizer, updateSvc, refreshWarnings, d.requestTasks)

	internalImagesRouter := internalRouter.SubGroup("/images").AddMiddlewares(requireClusterMemberOrLocal, requireDatabase)
	registerInternalImageFilesHandler(internalImagesRouter, d.authorizer, incusImageSvc, imageSourceSvc, refreshWarnings, d.requestTasks)

	internalFilesRouter := internalRouter.SubGroup("/files").AddMiddlewares(requireClusterMemberOrLocal)
	isMemberAddress := func(ctx context.Context, address string) (bool, error) {
		members, err := membershipSvc.GetMembersByID(ctx)
		if err != nil {
			return false, err
		}

		for _, member := range members {
			if member.Address == address {
				return true, nil
			}
		}

		return false, nil
	}

	registerInternalMemberFilesHandler(internalFilesRouter, d.authorizer, memberfiles.NewLocal(d.varRoot), membershipSvc.MemberClient, isMemberAddress)

	internalMembershipRouter := router.SubGroup("/internal/membership")
	registerInternalClusterMembershipHandler(internalMembershipRouter, d.authenticator, d.isClusterMemberRequest, membershipSvc, d.requestRestart, serverSvc)

	if d.oidcVerifier != nil {
		registerOIDCHandlers(router, d.oidcVerifier)
	}

	isContentTypeCheckExempt := func(r *http.Request) bool {
		// POST /1.0/images/incus requires multipart/form-data. It relies on the
		// cross-origin check only.
		if r.Method == http.MethodPost && r.URL.Path == "/1.0/images/incus" {
			return true
		}

		// IncusOS registers with a token and sends no Content-Type. The token is
		// not an ambient browser credential.
		if r.Method == http.MethodPost && r.URL.Path == "/1.0/provisioning/servers" && r.URL.Query().Get("token") != "" {
			return true
		}

		// IncusOS updates itself with the server certificate and sends no
		// Content-Type.
		if r.Method == http.MethodPut && r.URL.Path == "/1.0/provisioning/servers/:self" {
			return true
		}

		return false
	}

	forward := forwarder{
		clustered:  d.env.Clustered,
		membership: membershipSvc,
		targets:    memberfiles.NewTargets(func() memberfiles.Cluster { return d.membershipSvc }),
	}

	d.forward.Store(&forward)

	simplestreamsRouter := router.SubGroup("/incus-images")
	simplestreamsRouter.AddMiddlewares(cors.Handler(cors.CORSConfig{
		AllowedOrigins:   "*",
		AllowedMethods:   "GET",
		AllowedHeaders:   "*",
		AllowCredentials: false,
	}))

	// Only the internal API and the IncusOS API are served while starting, the cluster members need them to bring up the database.
	authenticatorMiddleware := d.authenticator.Middleware(
		authn.WithIsAuthenticationRequired(isAuthenticationRequired),
		authn.WithIsContentTypeCheckExempt(isContentTypeCheckExempt),
		authn.WithRefuseWhileStarting(),
		authn.WithHoldWhileStarting(isUpdateRead, startupHoldTimeout, d.stopping),
	)

	api10PreInit := router.SubGroup("/1.0")
	api10PreInitAuth := api10PreInit.SubGroup("").AddMiddlewares(authenticatorMiddleware)
	registerAPI10Handler(api10PreInitAuth, d.serverEnvironment, func() bool { return oidcEnabled(config.GetSecurity().OIDC) })

	api10router := api10PreInitAuth.AddMiddlewares(requireDatabase, requireLeader(forward))

	imageRouter := api10router.SubGroup("/images")
	imageIncusRouter := imageRouter.SubGroup("/incus")
	registerImageIncusHandler(imageIncusRouter, simplestreamsRouter, d.authorizer, incusImageSvc, forward)
	imageIncusSourceRouter := imageIncusRouter.SubGroup("/sources")
	registerImageSourceHandler(imageIncusSourceRouter, d.authorizer, imageSourceSvc)

	metricsRouter := api10router.SubGroup("/metrics")
	registerMetricsHandler(metricsRouter, d.authorizer, metrics.Gatherer())

	membershipRouter := api10router.SubGroup("/membership")
	registerClusterMembershipHandler(membershipRouter, d.authorizer, membershipSvc, d.requestRestart, fileMover, serverSvc)

	provisioningRouter := api10router.SubGroup("/provisioning")

	provisioningTokenRouter := provisioningRouter.SubGroup("/tokens")
	registerProvisioningTokenHandler(provisioningTokenRouter, d.authorizer, tokenSvc, seedImageProgress, forward)

	provisioningSecureBootMediaRouter := provisioningRouter.SubGroup("/secure-boot-media")
	registerSecureBootMediaHandler(provisioningSecureBootMediaRouter, secureBootMedia, forward)

	provisioningClusterRouter := provisioningRouter.SubGroup("/clusters")
	registerProvisioningClusterHandler(provisioningClusterRouter, d.authorizer, clusterSvc, clusterTemplateSvc, forward)

	provisioningClusterTemplateRouter := provisioningRouter.SubGroup("/cluster-templates")
	registerProvisioningClusterTemplateHandler(provisioningClusterTemplateRouter, d.authorizer, clusterTemplateSvc)

	provisioningServerRouter := provisioningRouter.SubGroup("/servers")
	registerProvisioningServerHandler(
		provisioningServerRouter,
		"/1.0/provisioning/servers",
		d.authorizer,
		serverSvc,
		d.clientKeypair,
	)

	provisioningUpdateRouter := provisioningRouter.SubGroup("/updates")
	registerUpdateHandler(provisioningUpdateRouter, d.authorizer, updateSvc, forward, func(ctx context.Context) (context.Context, context.CancelFunc, bool) {
		return d.leaderContext(ctx, taskName(componentTaskRefreshUpdates), slog.Default())
	})

	provisioningChannelRouter := provisioningRouter.SubGroup("/channels")
	registerChannelsHandler(provisioningChannelRouter, d.authorizer, channelSvc)

	systemRouter := api10router.SubGroup("/system")
	registerSystemHandler(systemRouter, d.authorizer, d.systemSvc, func(ctx context.Context) (context.Context, context.CancelFunc, bool) {
		return d.leaderContext(ctx, taskName(componentTaskRenewACMECertificate), slog.Default())
	})

	supportBundleRouter := api10router.SubGroup("/support-bundle")
	registerSupportBundleHandler(supportBundleRouter, d.authorizer, supportBundleSvc)

	warningRouter := api10router.SubGroup("/warnings")
	registerWarningHandler(warningRouter, d.authorizer, warningSvc)

	inventoryRouter := api10router.SubGroup("/inventory")

	inventorySyncers := registerInventoryRoutes(db, clusterSvc, serverClientProvider, d.authorizer, inventoryRouter, inventoryInventoryAggregateSvc)

	return serveMux, inventorySyncers, nil
}

func isAuthenticationRequired(r *http.Request) bool {
	// GET /1.0 signals the available authentication methods
	if r.Method == http.MethodGet && r.URL.Path == "/1.0" {
		return false
	}

	// POST /1.0/provisioning/servers is authenticated using a token.
	if r.Method == http.MethodPost && r.URL.Path == "/1.0/provisioning/servers" {
		return false
	}

	// PUT /1.0/provisioning/servers/:self is authenticated using the servers
	// certificate.
	if r.Method == http.MethodPut && r.URL.Path == "/1.0/provisioning/servers/:self" {
		return false
	}

	// GET /1.0/provisioning/updates no authentication required to get updates.
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/1.0/provisioning/updates") {
		return false
	}

	if r.Pattern == "GET /1.0/provisioning/tokens/{uuid}/seeds/{name}/{params...}" {
		return false
	}

	if r.Pattern == "GET /1.0/provisioning/secure-boot-media/{filename}" {
		return false
	}

	return true
}

// Variables instead of constants, so tests can shorten the delays.
var (
	lifecycleMonitorRetryMin = time.Second
	lifecycleMonitorRetryMax = time.Minute
)

// contactOperationsCenterMembers checks that the other cluster members can be reached.
func (d *Daemon) contactOperationsCenterMembers(ctx context.Context, except string) error {
	if !d.env.Clustered() || d.membershipSvc == nil {
		return nil
	}

	return d.membershipSvc.ContactMembers(ctx, except)
}

// operationsCenterMember returns this cluster member as server of type "operations-center", nil if not clustered.
func (d *Daemon) operationsCenterMember(ctx context.Context) (*provisioning.OperationsCenterMember, error) {
	if !d.env.Clustered() {
		return nil, nil
	}

	if d.membershipSvc == nil {
		//domain-errors:internal The membership is set up, before servers are registered.
		return nil, errors.New("Cluster membership is not available yet")
	}

	memberID, err := d.membershipSvc.LocalMemberID()
	if err != nil {
		return nil, err
	}

	members, err := d.membershipSvc.GetMembersByID(ctx)
	if err != nil {
		return nil, err
	}

	member, ok := members[memberID]
	if !ok {
		//domain-errors:internal The local member is always part of the cluster.
		return nil, fmt.Errorf("Cluster member %d not found", memberID)
	}

	// The member record holds its own certificate while the member presents the cluster certificate.
	certificatePEM, err := d.varRoot.ReadFile(config.ServerCertificateFilename)
	if err != nil {
		return nil, err
	}

	return &provisioning.OperationsCenterMember{
		Name:          member.Name,
		ConnectionURL: "https://" + member.Address,
		Certificate:   string(certificatePEM),
	}, nil
}

// isClusterMemberCertificate reports whether certificatePEM is the certificate of a cluster member.
func (d *Daemon) isClusterMemberCertificate(certificatePEM string) bool {
	if !d.env.Clustered() || d.membershipSvc == nil {
		return false
	}

	return d.membershipSvc.IsMemberCertificate(certificatePEM)
}

// operationsCenterCertificate returns the certificate presented by all cluster members, empty if not clustered.
func (d *Daemon) operationsCenterCertificate() string {
	if !d.env.Clustered() {
		return ""
	}

	d.configReloadMu.Lock()
	defer d.configReloadMu.Unlock()

	if len(d.apiCertificate.Certificate) == 0 {
		return ""
	}

	return certificate.EncodeToPEM(d.apiCertificate.Certificate[0])
}

// selfRegisterClusterMember updates the server record of this cluster member.
func (d *Daemon) selfRegisterClusterMember(ctx context.Context, serverSvc provisioning.ServerService) {
	if !d.env.Clustered() {
		return
	}

	err := serverSvc.SelfRegisterOperationsCenter(ctx)
	if err != nil {
		slog.WarnContext(ctx, "Failed to update the server record of this cluster member", logger.Err(err))
	}
}

// mediaRecords returns the records of the generated media of mediaType, whose lease lasts for ttl.
func (d *Daemon) mediaRecords(db dbdriver.DBTX, mediaType provisioning.MediaType, ttl time.Duration) mediarecord.Records {
	return mediarecord.New(
		provisioningRepoMiddleware.NewMediaRepoWithSlog(
			provisioningRepoMiddleware.NewMediaRepoWithMetrics(
				provisioningSqlite.NewMedia(db),
			),
		),
		memberfiles.NewTargets(func() memberfiles.Cluster { return d.membershipSvc }),
		mediaType,
		ttl,
	)
}

// memberLocalPaths are the endpoints, which are not GET or HEAD and are not forwarded to the leader.
var memberLocalPaths = []string{
	// Only reads, served by the member receiving it to avoid streaming the archive through the leader.
	"/1.0/support-bundle",
	// Local configuration.
	"/1.0/system/network",
	"/1.0/system/settings",
	"/1.0/system/:clean-cache",
	// Backup and restore act on the state of this member.
	"/1.0/system/:backup",
	"/1.0/system/:restore",
	// Cluster bootstrap APIs are local only.
	"/1.0/membership/:enable",
	"/1.0/membership/:join",
	// Only accepted through the unix socket of this member.
	"/1.0/provisioning/servers/:self_register",
}

// requireLeader returns a middleware, which forwards requests changing data to the cluster leader.
func requireLeader(forward forwarder) func(next http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			// IncusOS of this member sends its self updates through the unix socket.
			localSelfUpdate := r.URL.Path == "/1.0/provisioning/servers/:self" && r.TLS == nil

			if !slices.Contains([]string{http.MethodGet, http.MethodHead}, r.Method) && !slices.Contains(memberLocalPaths, r.URL.Path) && !localSelfUpdate {
				resp := forward.toLeader(r)
				if resp != nil {
					response.Render(r.Context(), slog.With(slog.String("method", r.Method), slog.String("path", r.URL.Path)), w, resp)
					return
				}
			}

			next(w, r)
		}
	}
}

// isClusterLeader reports whether this member is the cluster leader.
func (d *Daemon) isClusterLeader(ctx context.Context, leaderLog *slog.Logger) bool {
	leaderCtx, cancel := context.WithTimeout(ctx, time.Second*10)
	defer cancel()

	isLeader, err := d.membershipSvc.Gateway().IsLeader(leaderCtx)
	if err != nil {
		leaderLog.ErrorContext(ctx, "Failed to check for cluster leadership", logger.Err(err))
		return false
	}

	return isLeader
}

// leaderContext returns a context with the values of ctx for work of the leader task name, which ends when this member stops being the leader.
// The work counts as work of the task until the returned function is called.
func (d *Daemon) leaderContext(ctx context.Context, name string, leaderLog *slog.Logger) (context.Context, context.CancelFunc, bool) {
	if !d.isClusterLeader(ctx, leaderLog) {
		return nil, nil, false
	}

	term, workDone, ok := d.membershipSvc.LeaderContext(name)
	if !ok {
		return nil, nil, false
	}

	leaderCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(term, cancel)

	return leaderCtx, func() {
		stop()
		cancel()
		workDone()
	}, true
}

// leaderOnly skips a run of f once this member is no longer the cluster leader, and counts a run as work of the leader task name.
func (d *Daemon) leaderOnly(name string, f task.Func) task.Func {
	return func(ctx context.Context) {
		if !d.isClusterLeader(ctx, slog.Default()) {
			return
		}

		_, done, ok := d.membershipSvc.LeaderContext(name)
		if !ok {
			return
		}

		defer done()

		f(ctx)
	}
}

// leaderTask returns the leader task named after component. It runs f every interval. f logs its errors itself.
func (d *Daemon) leaderTask(component taskComponent, interval time.Duration, stopDeadline time.Duration, f func(context.Context) error, opts ...task.EveryOption) clusteringSvc.LeaderTask {
	name := taskName(component)
	startTask := task.New(d.leaderOnly(name, componentTask(component, f)), task.Every(interval, opts...), stopDeadline)

	return clusteringSvc.LeaderTask{Name: name, Start: trackedTask(component, interval, startTask)}
}

// taskName returns the name of the leader task logging as component.
func taskName(component taskComponent) string {
	return strings.TrimPrefix(string(component.log), "daemon.task.")
}

// localMemberName returns the name of this cluster member, or its cluster address if the name can't be looked up.
func (d *Daemon) localMemberName(ctx context.Context) string {
	address := config.GetLocalNetwork().ClusterAddress

	members, err := d.membershipSvc.GetMembers(ctx)
	if err != nil {
		return address
	}

	for _, member := range members {
		if member.Address == address {
			return member.Name
		}
	}

	return address
}

// serverEnvironment returns the environment of this member, which is shown to trusted clients.
// A member without a known name reports its cluster address as name.
func (d *Daemon) serverEnvironment() api.ServerEnvironment {
	if !d.env.Clustered() {
		return api.ServerEnvironment{ServerName: api.ServerNameOperationsCenter, DeployableApplications: d.deployableApplications}
	}

	address := config.GetLocalNetwork().ClusterAddress

	// Read the name from the in-memory Raft node. The database might be unreachable without quorum.
	name := address
	if d.membershipSvc != nil && d.membershipSvc.Gateway() != nil {
		node := d.membershipSvc.Gateway().RaftNode()
		if node != nil && node.Name != "" {
			name = node.Name
		}
	}

	return api.ServerEnvironment{ServerClustered: true, ServerName: name, ServerAddress: address, DeployableApplications: d.deployableApplications}
}

// isClusterMemberRequest reports whether r is sent by another cluster member.
func (d *Daemon) isClusterMemberRequest(r *http.Request) bool {
	if d.membershipSvc == nil || r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		return false
	}

	// Only the leaf certificate is proven by the TLS handshake, the rest of the chain is unverified.
	_, ok := d.membershipSvc.TrustedClients()[incustls.CertFingerprint(r.TLS.PeerCertificates[0])]

	return ok
}

const seedImageGenerationTaskName = "seed_image_generation"

func seedImageGenerationTask() clusteringSvc.LeaderTask {
	// The task does no work itself. Requests and server deployments start the work it owns.
	// It also runs if the background tasks are disabled, since attaching media needs it.
	return clusteringSvc.LeaderTask{Name: seedImageGenerationTaskName, Start: func(context.Context) func(context.Context) error {
		return func(context.Context) error { return nil }
	}}
}

func idleLeaderTask(component taskComponent) clusteringSvc.LeaderTask {
	return clusteringSvc.LeaderTask{Name: taskName(component), Start: func(context.Context) func(context.Context) error {
		return func(context.Context) error { return nil }
	}}
}

// lifecycleEventsMonitorTask monitors the lifecycle events of the clusters until it is stopped.
func lifecycleEventsMonitorTask(clusterSvc provisioning.ClusterService) clusteringSvc.LeaderTask {
	return clusteringSvc.LeaderTask{Name: "lifecycle_events_monitor", Start: func(ctx context.Context) func(context.Context) error {
		ctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})

		go func() {
			defer close(done)
			startLifecycleEventsMonitor(ctx, clusterSvc)
		}()

		// Only wait for the retry loop. The monitor stops on its own when ctx is canceled.
		return func(stopCtx context.Context) error {
			cancel()

			select {
			case <-done:
				return nil

			case <-stopCtx.Done():
				return fmt.Errorf("Failed to stop lifecycle events monitor: %w", stopCtx.Err())
			}
		}
	}}
}

// startLifecycleEventsMonitor retries with backoff until the start succeeds or ctx is done.
// A transient error must not disable the monitor, because the leader does not call the task again.
func startLifecycleEventsMonitor(ctx context.Context, clusterSvc provisioning.ClusterService) {
	delay := lifecycleMonitorRetryMin

	for {
		err := clusterSvc.StartLifecycleEventsMonitor(ctx)
		if err == nil {
			return
		}

		if ctx.Err() != nil {
			return
		}

		slog.WarnContext(ctx, "Failed to start cluster lifecycle events monitor, retrying", slog.Duration("delay", delay), logger.Err(err))

		select {
		case <-ctx.Done():
			return

		case <-time.After(delay):
		}

		delay = min(delay*2, lifecycleMonitorRetryMax)
	}
}

func clusterHeartbeatTask(ctx context.Context, membershipSvc clusteringSvc.MembershipService) func(time.Duration) error {
	clusterTask := func(ctx context.Context) {
		if membershipSvc.Gateway().HeartbeatCancelFunc() == nil {
			ch := make(chan struct{})
			go func() {
				membershipSvc.Gateway().Heartbeat(ctx, cowsqlheartbeat.HeartbeatNormal)
				close(ch)
			}()
			select {
			case <-ch:
			case <-ctx.Done():
			}
		}
	}

	clusterTaskStop, _ := task.Start(ctx, clusterTask, task.Every(membershipSvc.Gateway().HeartbeatInterval()))

	return clusterTaskStop
}

// memberTasks returns the background tasks every cluster member runs for its own caches.
func (d *Daemon) memberTasks(serverSvc provisioning.ServerService, imageFlasher *flasher.Flasher, secureBootMedia provisioning.SecureBootMediaPort) []task.TaskFunc {
	if config.IsBackgroundTasksDisabled() {
		return []task.TaskFunc{}
	}

	// Background task to prune the cache of generated seed images.
	pruneSeedImageCacheTask := func(ctx context.Context) error {
		slog.InfoContext(ctx, "Seed image cache prune triggered")

		err := imageFlasher.PruneCache(ctx, config.SeedImageCacheTTL)
		if err != nil {
			slog.WarnContext(ctx, "Seed image cache prune failed", logger.Err(err))

			return err
		}

		slog.InfoContext(ctx, "Seed image cache prune completed")

		return nil
	}

	// Background task to prune the generated secure boot enrollment media.
	pruneSecureBootMediaTask := func(ctx context.Context) error {
		slog.InfoContext(ctx, "Secure boot enrollment media prune triggered")

		// A media, that a deployment has attached to a BMC, is kept: the BMC
		// reads it only when the server boots, so it would otherwise be pruned
		// while the server still needs it.
		inUse, err := attachedSecureBootMediaIDs(ctx, serverSvc)
		if err != nil {
			slog.WarnContext(ctx, "Secure boot enrollment media prune failed", logger.Err(err))

			return err
		}

		err = secureBootMedia.Prune(ctx, config.SecureBootMediaCacheTTL, inUse)
		if err != nil {
			slog.WarnContext(ctx, "Secure boot enrollment media prune failed", logger.Err(err))

			return err
		}

		slog.InfoContext(ctx, "Secure boot enrollment media prune completed")

		return nil
	}

	// Background task to reload the shared config. A member misses the push of a change while it counts as offline.
	reloadSharedConfigTask := func(ctx context.Context) error {
		err := d.membershipSvc.ReloadSharedConfig(ctx)
		if err != nil {
			slog.WarnContext(ctx, "Shared config reload failed", logger.Err(err))

			return err
		}

		return nil
	}

	return []task.TaskFunc{
		memberTask(componentTaskReloadSharedConfig, config.SharedConfigReloadInterval, 10*time.Second, reloadSharedConfigTask),
		memberTask(componentTaskPruneSeedImageCache, config.SeedImageCachePruneInterval, 10*time.Second, pruneSeedImageCacheTask),
		memberTask(componentTaskPruneSecureBootMedia, config.SecureBootMediaPruneInterval, 10*time.Second, pruneSecureBootMediaTask),
	}
}

// firstRunDelay runs prepare and waits for delay on the first call, false if the context ends while waiting.
func firstRunDelay(prepare func(context.Context), delay time.Duration) func(context.Context) bool {
	var mu sync.Mutex
	prepared := false
	waited := delay == 0

	return func(ctx context.Context) bool {
		mu.Lock()
		defer mu.Unlock()

		if !prepared && prepare != nil {
			prepare(ctx)
		}

		prepared = true

		if waited {
			return true
		}

		select {
		case <-ctx.Done():
			return false

		case <-time.After(delay):
		}

		waited = true

		return true
	}
}

func (d *Daemon) backgroundTasks(
	updateSvc provisioning.UpdateService,
	imageSourceSvc image.IncusImageSourceService,
	serverSvc provisioning.ServerService,
	clusterSvc provisioning.ClusterService,
	warningSvc warning.WarningEmitter,
) []clusteringSvc.LeaderTask {
	if config.IsBackgroundTasksDisabled() {
		// The work requested by a user or a configuration change is work of these tasks, so the tasks run without their periodic work.
		return []clusteringSvc.LeaderTask{
			idleLeaderTask(componentTaskRenewACMECertificate),
			idleLeaderTask(componentTaskRefreshUpdates),
		}
	}

	// A new leader removes the downloads of a former leader, which are left pending, before it refreshes the updates.
	pruneUpdates := func(ctx context.Context) {
		err := updateSvc.Prune(ctx)
		if err != nil {
			slog.WarnContext(ctx, "Failed to prune pending updates", logger.Err(err))
		}
	}

	// Give IncusOS some time to apply seed data before actually starting to
	// perform the refresh of the updates.
	delayFirstUpdates := firstRunDelay(nil, 0)
	if d.env.HasIncusOSStateDir() {
		delayFirstUpdates = firstRunDelay(func(ctx context.Context) {
			slog.InfoContext(ctx, "Refresh updates delayed for 30s on IncusOS")
		}, 30*time.Second)
	}

	// Background task to refresh updates from the sources.
	refreshUpdatesFromSourcesTask := func(ctx context.Context) error {
		if !delayFirstUpdates(ctx) {
			return nil
		}

		slog.InfoContext(ctx, "Refresh updates triggered")
		err := updateSvc.Refresh(ctx)
		scope := api.WarningScope{
			Scope:      "refresh",
			EntityType: "update",
			Entity:     "-",
		}
		if errors.Is(err, provisioning.ErrUpdateSourceNotConfigured) {
			warningSvc.RemoveStale(ctx, scope, nil)
			slog.InfoContext(ctx, "Refresh updates completed without download, no update source configured")

			return nil
		}

		if err != nil {
			warningSvc.Emit(
				ctx,
				warning.NewWarningFromError(
					api.WarningTypeUpdateRefreshFailed,
					scope,
					err,
					"Refresh update failed",
				),
			)

			return err
		}

		warningSvc.RemoveStale(ctx, scope, nil)

		slog.InfoContext(ctx, "Refresh updates completed")

		return nil
	}

	var updateSourceOptions []task.EveryOption
	if config.SourcePollSkipFirst() {
		updateSourceOptions = append(updateSourceOptions, task.SkipFirst)
	}

	// Give IncusOS some time to download update before starting to refresh
	// image sources.
	delayFirstImageSourcesRefresh := firstRunDelay(nil, 0)
	if d.env.HasIncusOSStateDir() {
		delayFirstImageSourcesRefresh = firstRunDelay(func(ctx context.Context) {
			slog.InfoContext(ctx, "Refresh image sources delayed for 10m on IncusOS")
		}, 10*time.Minute)
	}

	// Background task to refresh images from the sources.
	refreshImageSourcesTask := func(ctx context.Context) error {
		if !delayFirstImageSourcesRefresh(ctx) {
			return nil
		}

		return refreshImageSources(ctx, imageSourceSvc, warningSvc)
	}

	// Background task for cluster update control loop.
	clusterUpdateControlLoop := func(ctx context.Context) error {
		slog.InfoContext(ctx, "Cluster update control loop triggered")
		err := clusterSvc.ClusterUpdateControlLoop(ctx, nil)
		if err != nil {
			logCtx := slog.ErrorContext
			if domain.IsRetryableError(err) {
				logCtx = slog.InfoContext
			}

			logCtx(ctx, "Cluster update control loop failed", logger.Err(err))

			return err
		}

		slog.InfoContext(ctx, "Cluster update control loop completed")

		return nil
	}

	// runServerDeploymentControlLoop advances the automated deployments. A name
	// restricts it to a single server, so an event, that satisfies a wait
	// condition, resolves within seconds instead of on the next tick.
	runServerDeploymentControlLoop := func(ctx context.Context, trigger string, name *string) error {
		slog.DebugContext(ctx, "Server deployment control loop triggered", slog.String("trigger", trigger), slog.String("server", ptr.From(name)))

		err := serverSvc.DeploymentControlLoop(ctx, name)
		if err != nil {
			logCtx := slog.ErrorContext
			if domain.IsRetryableError(err) {
				logCtx = slog.InfoContext
			}

			logCtx(ctx, "Server deployment control loop failed", logger.Err(err), slog.String("trigger", trigger), slog.String("server", ptr.From(name)))

			return err
		}

		slog.DebugContext(ctx, "Server deployment control loop completed", slog.String("trigger", trigger), slog.String("server", ptr.From(name)))

		return nil
	}

	serverDeploymentControlLoopTask := func(ctx context.Context) error {
		return runServerDeploymentControlLoop(ctx, "tick", nil)
	}

	// Trigger the server deployment control loop from the virtual media events,
	// so attaching and detaching the installation media resolves promptly.
	lifecycle.BMCVirtualMediaSignal.AddListener(func(ctx context.Context, msg lifecycle.BMCVirtualMediaMessage) {
		leaderCtx, done, ok := d.leaderContext(ctx, taskName(componentTaskServerDeployment), slog.Default())
		if !ok {
			return
		}

		name := msg.Server

		go func() {
			defer done()

			select {
			case <-time.After(config.ServerDeploymentVirtualMediaTriggerDelay):
			case <-leaderCtx.Done():
				return
			}

			// runServerDeploymentControlLoop already logs failures.
			_ = runServerDeploymentControlLoop(leaderCtx, "virtual media", &name)
		}()
	})

	// Trigger ClusterUpdateControlLoop also from server lifecycle events.
	lifecycle.ServerLifecycleSignal.AddListener(func(ctx context.Context, slm lifecycle.ServerLifecycleMessage) {
		log := slog.With(slog.String("server", slm.Server), slog.String("cluster", ptr.From(slm.Cluster)), slog.String("update_state", slm.ServerUpdateState.String()))
		leaderCtx, done, ok := d.leaderContext(ctx, taskName(componentTaskServerDeployment), log)
		if !ok {
			return
		}

		slog.InfoContext(ctx, "Server lifecycle event triggered", slog.String("server", slm.Server), slog.String("cluster", ptr.From(slm.Cluster)), slog.String("update_state", slm.ServerUpdateState.String()))

		// A server, that just registered itself, ends the installation it was
		// deployed with, so the deployment is advanced right away. It runs on its
		// own goroutine, since it blocks on the BMC of the server.
		name := slm.Server

		go func() {
			defer done()

			// runServerDeploymentControlLoop already logs failures.
			_ = runServerDeploymentControlLoop(leaderCtx, "server lifecycle", &name)
		}()

		// The cluster update loop gets its own term context, since the deployment loop ends leaderCtx when it is done.
		clusterCtx, clusterDone, ok := d.leaderContext(ctx, taskName(componentTaskClusterUpdate), log)
		if !ok {
			return
		}

		defer clusterDone()

		err := clusterSvc.ClusterUpdateControlLoop(clusterCtx, slm.Cluster)
		if err != nil {
			logCtx := slog.ErrorContext
			if domain.IsRetryableError(err) {
				logCtx = slog.InfoContext
			}

			logCtx(ctx, "Failed to handle server lifecycle event", logger.Err(err), slog.String("server", slm.Server), slog.String("cluster", ptr.From(slm.Cluster)), slog.String("update_state", slm.ServerUpdateState.String()))

			return
		}

		slog.InfoContext(ctx, "Server lifecycle event completed", slog.String("server", slm.Server), slog.String("cluster", ptr.From(slm.Cluster)), slog.String("update_state", slm.ServerUpdateState.String()))
	})

	// Background task to test connectivity and update configuration with servers in ready state.
	pollReadyServersTask := func(ctx context.Context) error {
		slog.InfoContext(ctx, "Connectivity test for ready servers triggered")

		// Within the first connectivityInterval of the hour, we also update the configuration.
		updateConfiguration := time.Since(time.Now().Truncate(time.Hour)) <= config.ConnectivityCheckInterval
		err := serverSvc.PollServers(ctx, provisioning.ServerFilter{
			Status: new(api.ServerStatusReady),
		}, updateConfiguration)
		if err != nil {
			logCtx := slog.ErrorContext
			if domain.IsRetryableError(err) {
				logCtx = slog.DebugContext
			}

			logCtx(ctx, "Connectivity test for some servers failed", logger.Err(err))

			return err
		}

		slog.InfoContext(ctx, "Connectivity test for ready servers completed")

		return nil
	}

	// Background task to refresh inventory through polling.
	refreshInventoryTask := func(ctx context.Context) error {
		slog.InfoContext(ctx, "Inventory update triggered")
		err := clusterSvc.ResyncInventory(ctx)
		if err != nil {
			logCtx := slog.ErrorContext
			if domain.IsRetryableError(err) {
				logCtx = slog.DebugContext
			}

			logCtx(ctx, "Inventory update failed", logger.Err(err))

			return err
		}

		slog.InfoContext(ctx, "Inventory update completed")

		return nil
	}

	// Background task to refresh BMC data.
	refreshBMCDataTask := func(ctx context.Context) error {
		slog.InfoContext(ctx, "BMC data resync triggered")
		err := serverSvc.ResyncBMCData(ctx)
		if err != nil {
			logCtx := slog.ErrorContext
			if domain.IsRetryableError(err) {
				logCtx = slog.DebugContext
			}

			logCtx(ctx, "BMC data resync failed", logger.Err(err))

			return err
		}

		slog.InfoContext(ctx, "BMC data resync completed")

		return nil
	}

	// Background task to renew ACME server certificate.
	renewACMEServerCertificateTask := func(ctx context.Context) error {
		slog.InfoContext(ctx, "ACME server certificate renewal triggered")

		scope := warning.ScopeACMECertificateUpdate

		changed, err := d.systemSvc.TriggerCertificateRenew(ctx, false)
		if err != nil {
			warningSvc.Emit(
				ctx,
				warning.NewWarningFromError(
					api.WarningTypeACMECertificateUpdateFailed,
					scope,
					err,
					"ACME server certificate renewal task failed",
				),
			)
			return err
		}

		warningSvc.RemoveStale(ctx, scope, nil)

		if !changed {
			slog.InfoContext(ctx, "ACME server certificate renewal completed, no change")
			return nil
		}

		slog.InfoContext(ctx, "ACME server certificate renewal completed")

		return nil
	}

	// Background task to check certificate validity of server and cluster certificates.
	certificatesValidityCheckTask := func(ctx context.Context) error {
		slog.InfoContext(ctx, "Certificates validity check triggered")

		// An expiring or invalid certificate creates a warning. Only a failure to
		// get the clusters or the servers fails the run.
		clusters, clustersErr := clusterSvc.GetAll(ctx)
		if clustersErr != nil {
			slog.ErrorContext(ctx, "Failed to get clusters during certificates validity check", logger.Err(clustersErr))
		}

		warnings := warning.Warnings{}
		for _, cluster := range clusters {
			if cluster.Certificate == nil {
				continue
			}

			scope := api.WarningScope{
				Scope:      "certificate_validity_check",
				EntityType: "cluster",
				Entity:     cluster.Name,
			}

			valid, err := certificate.Validate(*cluster.Certificate, config.CertificateExpiryWarningThreshold)
			if err != nil {
				if valid {
					warnings = append(warnings, warning.NewWarningFromError(api.WarningTypeCertificateExpiration, scope, err, ""))

					continue
				}

				warnings = append(warnings, warning.NewWarningFromError(api.WarningTypeCertificateInvalid, scope, err, ""))
			}
		}

		warningSvc.RemoveStale(ctx, api.WarningScope{
			Scope:      "certificate_validity_check",
			EntityType: "cluster",
		}, warnings)

		for _, w := range warnings {
			warningSvc.Emit(ctx, w)
		}

		servers, serversErr := serverSvc.GetAll(ctx)
		if serversErr != nil {
			slog.ErrorContext(ctx, "Failed to get servers during certificates validity check", logger.Err(serversErr))
		}

		acmeCfg := config.GetSecurity().ACME
		warnings = warning.Warnings{}

		// Check the cluster certificate presented by all members once.
		clusterCertificate := d.operationsCenterCertificate()
		if clusterCertificate != "" {
			servers = slices.DeleteFunc(servers, func(server provisioning.Server) bool {
				return server.Type == api.ServerTypeOperationsCenter && d.isClusterMemberCertificate(ptr.From(server.Certificate))
			})

			servers = append(servers, provisioning.Server{
				Name:        api.ServerNameOperationsCenter,
				Type:        api.ServerTypeOperationsCenter,
				Certificate: &clusterCertificate,
			})
		}

		for _, server := range servers {
			if server.Certificate == nil {
				continue
			}

			scope := api.WarningScope{
				Scope:      "certificate_validity_check",
				EntityType: "server",
				Entity:     server.Name,
			}

			valid, err := validateServerCertificate(server, acmeCfg)
			if err != nil {
				if valid {
					warnings = append(warnings, warning.NewWarningFromError(api.WarningTypeCertificateExpiration, scope, err, ""))

					continue
				}

				warnings = append(warnings, warning.NewWarningFromError(api.WarningTypeCertificateInvalid, scope, err, ""))
			}
		}

		warningSvc.RemoveStale(ctx, api.WarningScope{
			Scope:      "certificate_validity_check",
			EntityType: "server",
		}, warnings)

		for _, w := range warnings {
			warningSvc.Emit(ctx, w)
		}

		slog.InfoContext(ctx, "Certificates validity check completed")

		return errors.Join(clustersErr, serversErr)
	}

	refreshUpdatesTask := d.leaderTask(componentTaskRefreshUpdates, config.UpdatesSourcePollInterval, 60*time.Second, refreshUpdatesFromSourcesTask, updateSourceOptions...)
	refreshUpdatesTask.BeforeStart = pruneUpdates

	return []clusteringSvc.LeaderTask{
		refreshUpdatesTask,
		d.leaderTask(componentTaskRefreshImageSources, config.ImageSourcePollInterval, 60*time.Second, refreshImageSourcesTask),
		d.leaderTask(componentTaskClusterUpdate, config.PendingServerPollInterval, 5*time.Second, clusterUpdateControlLoop),
		d.leaderTask(componentTaskServerDeployment, config.ServerDeploymentControlLoopInterval, 5*time.Second, serverDeploymentControlLoopTask),
		d.leaderTask(componentTaskPollReadyServers, config.ConnectivityCheckInterval, 1*time.Second, pollReadyServersTask),
		d.leaderTask(componentTaskRefreshInventory, config.InventoryUpdateInterval, 10*time.Second, refreshInventoryTask),
		d.leaderTask(componentTaskRefreshBMCData, config.BMCDataResyncInterval, 10*time.Second, refreshBMCDataTask),
		d.leaderTask(componentTaskRenewACMECertificate, config.ACMEServerCertificateRenewInterval, 10*time.Second, renewACMEServerCertificateTask),
		d.leaderTask(componentTaskCertificatesValidityCheck, config.CertificatesValidityCheckInterval, 10*time.Second, certificatesValidityCheckTask),

		// Start background task to poll servers in pending state to become available.
		d.backgroundPollingTask(
			componentTaskPollPendingServers,
			serverSvc,
			"pending",
			provisioning.ServerFilter{
				Status: new(api.ServerStatusPending),
			},
			true,
			config.PendingServerPollInterval,
		),

		// Start background task to poll servers in updating state to become available.
		d.backgroundPollingTask(
			componentTaskPollUpdatingServers,
			serverSvc,
			"updating",
			provisioning.ServerFilter{
				Status:       new(api.ServerStatusReady),
				StatusDetail: new(api.ServerStatusDetailReadyUpdatingOS),
			},
			true,
			config.UpdatingServerPollInterval,
		),

		// Start background task to poll servers updating an application to become available.
		d.backgroundPollingTask(
			componentTaskPollUpdatingAppServers,
			serverSvc,
			"updating application",
			provisioning.ServerFilter{
				Status:       new(api.ServerStatusReady),
				StatusDetail: new(api.ServerStatusDetailReadyUpdatingApplication),
			},
			true,
			config.UpdatingServerPollInterval,
		),

		// Start background task to poll servers in evacuating state to become available.
		d.backgroundPollingTask(
			componentTaskPollEvacuatingServers,
			serverSvc,
			"evacuating",
			provisioning.ServerFilter{
				Status:       new(api.ServerStatusReady),
				StatusDetail: new(api.ServerStatusDetailReadyEvacuating),
			},
			false,
			config.EvacuatingServerPollInterval,
		),

		// Start background task to poll servers in restoring state to become available.
		d.backgroundPollingTask(
			componentTaskPollRestoringServers,
			serverSvc,
			"restoring",
			provisioning.ServerFilter{
				Status:       new(api.ServerStatusReady),
				StatusDetail: new(api.ServerStatusDetailReadyRestoring),
			},
			false,
			config.RestoringServerPollInterval,
		),

		// Start background task to poll servers in rebooting state to become available.
		d.backgroundPollingTask(
			componentTaskPollRebootingServers,
			serverSvc,
			"rebooting",
			provisioning.ServerFilter{
				Status:       new(api.ServerStatusOffline),
				StatusDetail: new(api.ServerStatusDetailOfflineRebooting),
			},
			true,
			config.RebootingServerPollInterval,
		),

		// Start background task to poll servers in unresponsive state to become available.
		d.backgroundPollingTask(
			componentTaskPollUnresponsiveServers,
			serverSvc,
			"unresponsive",
			provisioning.ServerFilter{
				Status:       new(api.ServerStatusOffline),
				StatusDetail: new(api.ServerStatusDetailOfflineUnresponsive),
			},
			true,
			config.UnresponsiveServerPollInterval,
		),
	}
}

// attachedSecureBootMediaIDs returns the secure boot enrollment media, that the
// deployment of a server still names (including failed deployments), so the
// prune leaves it alone.
func attachedSecureBootMediaIDs(ctx context.Context, serverSvc provisioning.ServerService) ([]string, error) {
	servers, err := serverSvc.GetAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("Failed to get the servers to keep their secure boot enrollment media: %w", err)
	}

	var ids []string

	for _, server := range servers {
		if server.StatusInternal.Deployment == nil {
			continue
		}

		id := server.StatusInternal.Deployment.SecureBootMediaID
		if id == "" || slices.Contains(ids, id) {
			continue
		}

		ids = append(ids, id)
	}

	return ids, nil
}

func (d *Daemon) backgroundPollingTask(
	component taskComponent,
	serverSvc provisioning.ServerService,
	stateDescription string,
	serverFilter provisioning.ServerFilter,
	updateServerConfiguration bool,
	interval time.Duration,
) clusteringSvc.LeaderTask {
	backgroundTask := func(ctx context.Context) error {
		slog.InfoContext(ctx, "Polling servers triggered", slog.String("state_description", stateDescription))
		err := serverSvc.PollServers(ctx, serverFilter, updateServerConfiguration)
		if err != nil {
			logCtx := slog.ErrorContext
			if domain.IsRetryableError(err) {
				logCtx = slog.DebugContext
			}

			logCtx(ctx, "Polling servers failed", slog.String("state_description", stateDescription), logger.Err(err))

			return err
		}

		slog.InfoContext(ctx, "Polling servers completed", slog.String("state_description", stateDescription))

		return nil
	}

	return d.leaderTask(component, interval, time.Second, backgroundTask)
}

func (d *Daemon) setupSocketListener(ctx context.Context) error {
	// TODO: if the socket file already exists, make a connection attempt. If
	// successful, another instance of operations-centerd is already running.
	// If not successful, it is save to delete the socket file.
	if file.PathExists(d.env.GetUnixSocket()) { //nolint:forbidigo // The unix socket is configured by an absolute path.
		err := os.Remove(d.env.GetUnixSocket()) //nolint:forbidigo // The unix socket is configured by an absolute path.
		if err != nil {
			return err
		}
	}

	// The listener is created synchronously, so the socket is guaranteed to accept
	// connections once this function returns.
	unixListener, err := net.Listen("unix", d.env.GetUnixSocket())
	if err != nil {
		return err
	}

	slog.InfoContext(ctx, "Start unix socket listener", slog.Any("addr", unixListener.Addr()))

	d.errgroup.Go(func() error {
		err := d.server.Serve(unixListener)
		if errors.Is(err, http.ErrServerClosed) {
			// Ignore error from graceful shutdown.
			return nil
		}

		return err
	})

	return nil
}

func (d *Daemon) setupTCPListener(ctx context.Context, cfg apisystem.NetworkLocal) error {
	errCh := make(chan error)

	d.errgroup.Go(func() error {
		oldServerListener, oldClusterListener := d.listeners.Listeners()

		if oldServerListener != nil {
			slog.InfoContext(ctx, "Stopping existing https listener", slog.Any("addr", oldServerListener.Addr().String()))
			err := oldServerListener.Close()
			if err != nil {
				errCh <- err
				return err
			}
		}

		lifecycle.ServerCertificateUpdateSignal.RemoveListener("fancyListener")
		lifecycle.SecurityTrustedHTTPSProxiesUpdateSignal.RemoveListener("fancyListener")

		listenerCert := d.apiCertificate

		if cfg.ClusterAddress != "" {
			isCovered := cfg.RestServerAddress != "" && listener.IsAddressCovered(cfg.ClusterAddress, cfg.RestServerAddress)

			// Stop the cluster listener if the https listener covers its address.
			if isCovered && oldClusterListener != nil {
				slog.InfoContext(ctx, "Stopping existing cluster https listener, the https listener covers its address", slog.Any("addr", oldClusterListener.Addr().String()))
				err := oldClusterListener.Close()
				if err != nil {
					errCh <- err
					return err
				}

				d.listeners.SetClusterListener(nil)
			}

			if !isCovered {
				if oldClusterListener != nil {
					slog.InfoContext(ctx, "Stopping existing cluster https listener", slog.Any("addr", oldClusterListener.Addr().String()))
					err := oldClusterListener.Close()
					if err != nil {
						errCh <- err
						return err
					}
				}

				slog.InfoContext(ctx, "Start https cluster listener", slog.Any("addr", cfg.ClusterAddress))
				tcpListener, err := net.Listen("tcp", cfg.ClusterAddress)
				if err != nil {
					errCh <- err
					return err
				}

				clusterListener := listener.NewFancyTLSListener(tcpListener, listenerCert)

				err = clusterListener.TrustedProxy(config.GetSecurity().TrustedHTTPSProxies)
				if err != nil {
					slog.WarnContext(ctx, "Failed to set trusted HTTPS proxies during server startup", logger.Err(err))
				}

				d.listeners.SetClusterListener(clusterListener)
			}
		}

		if cfg.RestServerAddress == "" {
			d.listeners.SetServerListener(nil)
		} else {
			d.configReloadMu.Lock()
			d.server.Addr = cfg.RestServerAddress
			d.configReloadMu.Unlock()

			slog.InfoContext(ctx, "Start https listener", slog.Any("addr", cfg.RestServerAddress))
			tcpListener, err := net.Listen("tcp", cfg.RestServerAddress)
			if err != nil {
				errCh <- err
				return err
			}

			serverListener := listener.NewFancyTLSListener(tcpListener, listenerCert)

			err = serverListener.TrustedProxy(config.GetSecurity().TrustedHTTPSProxies)
			if err != nil {
				slog.WarnContext(ctx, "Failed to set trusted HTTPS proxies during server startup", logger.Err(err))
			}

			d.listeners.SetServerListener(serverListener)
		}

		if !d.listeners.Active() {
			// Unblock the channel here, since we do not start a server.
			errCh <- nil

			return nil
		}

		lifecycle.ServerCertificateUpdateSignal.AddListener(func(_ context.Context, cert tls.Certificate) {
			d.configReloadMu.Lock()
			defer d.configReloadMu.Unlock()

			d.apiCertificate = cert
			d.listeners.UpdateCertificate(cert)
		}, "fancyListener")

		lifecycle.SecurityTrustedHTTPSProxiesUpdateSignal.AddListener(func(_ context.Context, trustedHTTPSProxies []string) {
			d.configReloadMu.Lock()
			defer d.configReloadMu.Unlock()

			d.listeners.UpdateTrustedProxies(ctx, trustedHTTPSProxies)
		}, "fancyListener")

		// Unblock the channel here before we block for the server.
		errCh <- nil

		if d.server != nil {
			return d.listeners.Serve(d.server)
		}

		return nil
	})

	return <-errCh
}

// incusOSSelfRegister changes the provider in IncusOS from images to it self
// (Operations Center). This will trigger IncusOS to register it self with this
// instance of Operations Center.
// For this, the communication goes through the unix socket.
func (d *Daemon) incusOSSelfRegister(ctx context.Context) error {
	if !d.env.HasIncusOSStateDir() {
		return nil
	}

	client := incusOSClient()

	// Special IncusOS provider configuration with provider "operations-center"
	// but without URL, token and certificate.
	// This will be recognized by IncusOS as the special case of it providing
	// Operations Center as application and will then trigger it to hit the
	// self-registration endpoint on the unix socket.
	provider := incusosapi.SystemProvider{
		Config: incusosapi.SystemProviderConfig{
			Name: "operations-center",
		},
	}

	data, err := json.Marshal(provider)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, "http://unix/1.0/system/provider", bytes.NewBuffer(data))
	if err != nil {
		return err
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}

	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	apiResponse := api.Response{}
	err = json.Unmarshal(body, &apiResponse)
	if err != nil {
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("Failed to fetch %s: %s: %s", resp.Request.URL.String(), resp.Status, string(body))
		}

		return err
	}

	if apiResponse.Type == api.ErrorResponse {
		return api.StatusErrorf(resp.StatusCode, "%v", apiResponse.Error)
	}

	return nil
}

// incusOSClient returns a client of the IncusOS API through its unix socket.
func incusOSClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext: func(_ context.Context, _ string, _ string) (net.Conn, error) {
				raddr, err := net.ResolveUnixAddr("unix", internalenvironment.IncusOSSocket)
				if err != nil {
					return nil, err
				}

				return net.DialUnix("unix", nil, raddr)
			},

			DisableKeepAlives: true,
		},
	}
}

// incusOSDisableAutoReboot disables the auto-reboot after IncusOS updates, so cluster members reboot one at a time.
func (d *Daemon) incusOSDisableAutoReboot(ctx context.Context) error {
	if !d.env.HasIncusOSStateDir() || !d.env.Clustered() {
		return nil
	}

	client := incusOSClient()

	var update incusosapi.SystemUpdate

	err := incusOSRequest(ctx, client, http.MethodGet, "http://unix/1.0/system/update", nil, &update)
	if err != nil {
		return err
	}

	if !update.Config.AutoReboot {
		return nil
	}

	update.Config.AutoReboot = false

	return incusOSRequest(ctx, client, http.MethodPut, "http://unix/1.0/system/update", update, nil)
}

// incusOSRequest sends content to the IncusOS API and decodes the response metadata to target, each if not nil.
func incusOSRequest(ctx context.Context, client *http.Client, method string, url string, content any, target any) error {
	var body io.Reader = http.NoBody
	if content != nil {
		data, err := json.Marshal(content)
		if err != nil {
			return err
		}

		body = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}

	defer resp.Body.Close()

	apiResponse := api.Response{}
	err = json.NewDecoder(resp.Body).Decode(&apiResponse)
	if err != nil {
		return fmt.Errorf("Failed to fetch %s: %s: %w", url, resp.Status, err)
	}

	if apiResponse.Type == api.ErrorResponse {
		return api.StatusErrorf(resp.StatusCode, "%v", apiResponse.Error)
	}

	if target == nil {
		return nil
	}

	return json.Unmarshal(apiResponse.Metadata, target)
}

func validateServerCertificate(server provisioning.Server, acmeCfg apisystem.SecurityACME) (valid bool, _ error) {
	// ACME renews late in the validity period. A fixed threshold warns before the renewal starts.
	if server.Type == api.ServerTypeOperationsCenter && config.IsACMEEnabled(acmeCfg) {
		return certificate.ValidateLifetime(*server.Certificate, config.ACMECertificateExpiryWarningLifetimeRatio)
	}

	return certificate.Validate(*server.Certificate, config.CertificateExpiryWarningThreshold)
}

// getLocalServer returns the server record of this Operations Center.
func (d *Daemon) getLocalServer(ctx context.Context, serverSvc provisioning.ServerService) (*provisioning.Server, error) {
	member, err := d.operationsCenterMember(ctx)
	if err != nil {
		return nil, err
	}

	if member != nil {
		return serverSvc.GetByName(ctx, member.Name)
	}

	d.configReloadMu.Lock()
	var leaf []byte
	if len(d.apiCertificate.Certificate) > 0 {
		leaf = d.apiCertificate.Certificate[0]
	}

	d.configReloadMu.Unlock()

	servers, err := serverSvc.GetAllWithFilter(ctx, provisioning.ServerFilter{
		Type: new(api.ServerTypeOperationsCenter),
	})
	if err != nil {
		return nil, err
	}

	for _, server := range servers {
		cert, err := certificate.Decode([]byte(ptr.From(server.Certificate)))
		if err == nil && bytes.Equal(cert.Raw, leaf) {
			return &server, nil
		}
	}

	return nil, domain.NewErrorf(domain.ErrNotFound, "", `No server of type "operations-center" holds the certificate of this Operations Center`)
}

func (d *Daemon) incusOSSelfPoll(ctx context.Context, serverSvc provisioning.ServerService) error {
	if !d.env.HasIncusOSStateDir() {
		return nil
	}

	slog.DebugContext(ctx, "Self poll server status on IncusOS to update own inventory record")

	ocServer, err := d.getLocalServer(ctx, serverSvc)
	if err != nil {
		return fmt.Errorf("Failed to get self server instance: %w", err)
	}

	err = serverSvc.PollServer(ctx, *ocServer, true)
	if err != nil {
		return fmt.Errorf("Failed to self poll server instalce: %w", err)
	}

	return nil
}

// serverShutdownTimeout is the time the running requests get to finish on shutdown.
var serverShutdownTimeout = 10 * time.Second

// shutdownServer waits for the running requests and cuts them off after serverShutdownTimeout, so the remaining shutdown steps keep their time.
func shutdownServer(ctx context.Context, server *http.Server) error {
	shutdownCtx, cancel := context.WithTimeout(ctx, serverShutdownTimeout)
	defer cancel()

	err := server.Shutdown(shutdownCtx)
	if !errors.Is(err, context.DeadlineExceeded) {
		return err
	}

	slog.WarnContext(ctx, "Closing the requests still running on shutdown")

	return server.Close()
}

func (d *Daemon) Stop(ctx context.Context) error {
	ctx = logger.ContextWithComponent(ctx, componentDaemon)

	d.shuttingDown.Store(true)

	if d.stopHolding != nil {
		d.stopHolding()
	}

	d.configReloadMu.Lock()
	if d.securityRetryCancel != nil {
		d.securityRetryCancel()
	}

	d.configReloadMu.Unlock()

	errs := make([]error, 0, len(d.shutdownFuncs)+1)

	for _, shutdown := range d.shutdownFuncs {
		err := shutdown(ctx)
		errs = append(errs, err)
	}

	if d.errgroup != nil {
		errgroupWaitErr := d.errgroup.Wait()
		errs = append(errs, errgroupWaitErr)
	}

	// Close the roots last. The shutdown functions and the background tasks
	// might still access files.
	errs = append(errs, d.closeRoots())

	// Remove all signal listeners.
	lifecycle.ServerCertificateUpdateSignal.Reset()
	lifecycle.ClientKeypairUpdateSignal.Reset()
	lifecycle.NetworkUpdateSignal.Reset()
	lifecycle.SharedNetworkUpdateSignal.Reset()
	lifecycle.SharedSettingsUpdateSignal.Reset()
	lifecycle.SecurityValidateSignal.Reset()
	lifecycle.SecurityUpdateSignal.Reset()
	lifecycle.SecurityTrustedHTTPSProxiesUpdateSignal.Reset()
	lifecycle.SecurityACMEUpdateSignal.Reset()
	lifecycle.UpdatesValidateSignal.Reset()
	lifecycle.UpdatesUpdateSignal.Reset()
	lifecycle.ClusterUpdateSignal.Reset()
	lifecycle.ServerLifecycleSignal.Reset()
	lifecycle.BMCVirtualMediaSignal.Reset()

	return errors.Join(errs...)
}

// refreshImageSources refreshes all image sources and keeps the refresh warning up to date.
func refreshImageSources(ctx context.Context, imageSourceSvc image.IncusImageSourceService, warningSvc warning.WarningEmitter) error {
	slog.InfoContext(ctx, "Refresh image sources triggered")
	skippedSources, err := imageSourceSvc.RefreshAll(ctx)
	scope := api.WarningScope{
		Scope:      "refresh",
		EntityType: "image_sources",
		Entity:     "-",
	}
	if err != nil {
		warningSvc.Emit(
			ctx,
			warning.NewWarningFromError(
				api.WarningTypeUpdateRefreshFailed,
				scope,
				err,
				"Refresh image sources failed",
			),
		)

		return err
	}

	// A skipped source was not refreshed. Keep its warning until a later refresh succeeds.
	if len(skippedSources) > 0 {
		slog.InfoContext(ctx, "Refresh image sources completed with skipped sources", slog.Any("skipped_sources", skippedSources))

		return nil
	}

	warningSvc.RemoveStale(ctx, scope, nil)

	slog.InfoContext(ctx, "Refresh image sources completed")

	return nil
}

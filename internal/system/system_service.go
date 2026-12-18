package system

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/lxc/incus/v7/shared/revert"
	incustls "github.com/lxc/incus/v7/shared/tls"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/lifecycle"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/util/certificate"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/ptr"
	"github.com/FuturFusion/operations-center/shared/api"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

// Matches the threshold of github.com/lxc/incus/v7/shared/tls.CertificateNeedsUpdate.
const acmeRenewalLifetimeRatio = 0.8

type environment interface {
	VarDir() string
	HasIncusOSStateDir() bool
	Clustered() bool
}

type systemService struct {
	env             environment
	serverSvc       ProvisioningServerService
	clusterSvc      ProvisioningClusterService
	cacheRepo       CacheRepo
	databaseRepo    DatabaseRepo
	backupRepo      BackupRepo
	memberFilesRepo MemberFilesRepo
	certificateRepo CertificateRepo

	// updateClusterCertificate persists the cluster certificate on all members.
	updateClusterCertificate func(ctx context.Context, certificatePEM string, keyPEM string) error
	// isMemberCertificate reports if the certificate belongs to a cluster member.
	isMemberCertificate func(certificatePEM string) bool
	// checkMembersOnline fails unless all cluster members are online.
	checkMembersOnline func(ctx context.Context) error

	// requestRestart asks the daemon to restart.
	requestRestart func()

	// restoreMu is held by a restore and never released after a successful one.
	restoreMu sync.Mutex

	acme ACMEPort
}

var _ SystemService = &systemService{}

type SystemServiceOption func(s *systemService)

// WithClusterCertificateUpdater sets the function persisting the cluster certificate on all cluster members.
func WithClusterCertificateUpdater(f func(ctx context.Context, certificatePEM string, keyPEM string) error) SystemServiceOption {
	return func(s *systemService) {
		s.updateClusterCertificate = f
	}
}

// WithClusterMembersOnlineCheck sets the check that all cluster members are online, which an ACME renewal needs.
func WithClusterMembersOnlineCheck(checkMembersOnline func(ctx context.Context) error) SystemServiceOption {
	return func(s *systemService) {
		s.checkMembersOnline = checkMembersOnline
	}
}

// WithClusterMemberCertificates sets the cluster member certificate checker.
func WithClusterMemberCertificates(isMemberCertificate func(certificatePEM string) bool) SystemServiceOption {
	return func(s *systemService) {
		s.isMemberCertificate = isMemberCertificate
	}
}

// WithBackup sets the dependencies of backup and restore. requestRestart asks the daemon to restart, which applies a staged restore.
func WithBackup(clusterSvc ProvisioningClusterService, databaseRepo DatabaseRepo, backupRepo BackupRepo, memberFilesRepo MemberFilesRepo, requestRestart func()) SystemServiceOption {
	return func(s *systemService) {
		s.clusterSvc = clusterSvc
		s.databaseRepo = databaseRepo
		s.backupRepo = backupRepo
		s.memberFilesRepo = memberFilesRepo
		s.requestRestart = requestRestart
	}
}

func NewSystemService(
	env environment,
	serverSvc ProvisioningServerService,
	cacheRepo CacheRepo,
	certificateRepo CertificateRepo,
	acme ACMEPort,
	opts ...SystemServiceOption,
) *systemService {
	systemSvc := &systemService{
		env:             env,
		serverSvc:       serverSvc,
		cacheRepo:       cacheRepo,
		certificateRepo: certificateRepo,

		acme: acme,
	}

	for _, opt := range opts {
		opt(systemSvc)
	}

	return systemSvc
}

func (s *systemService) GetCertificate(ctx context.Context) (system.Certificate, error) {
	certificatePEM, err := s.certificateRepo.GetServerCertificate(ctx)
	if err != nil {
		return system.Certificate{}, fmt.Errorf("Failed to read the server certificate: %w", err)
	}

	return certificateFromPEM(string(certificatePEM))
}

// certificateFromPEM returns the leaf certificate of a PEM encoded certificate
// chain together with its metadata.
func certificateFromPEM(certificatePEM string) (system.Certificate, error) {
	cert, err := certificate.Decode([]byte(certificatePEM))
	if err != nil {
		return system.Certificate{}, err
	}

	ipAddresses := make([]string, 0, len(cert.IPAddresses))
	for _, ip := range cert.IPAddresses {
		ipAddresses = append(ipAddresses, ip.String())
	}

	return system.Certificate{
		Certificate: certificatePEM,
		Fingerprint: incustls.CertFingerprint(cert),
		Subject:     cert.Subject.String(),
		Issuer:      cert.Issuer.String(),
		NotBefore:   cert.NotBefore,
		NotAfter:    cert.NotAfter,
		DNSNames:    cert.DNSNames,
		IPAddresses: ipAddresses,
	}, nil
}

func (s *systemService) UpdateCertificate(ctx context.Context, certificatePEM string, keyPEM string) (err error) {
	serverCertificate, err := tls.X509KeyPair([]byte(certificatePEM), []byte(keyPEM))
	if err != nil {
		return domain.NewValidationErrf("Failed to validate key pair: %v", err)
	}

	err = validateCertificateChain(serverCertificate)
	if err != nil {
		return err
	}

	currentServerCertificate, currentServerKey, err := s.certificateRepo.GetServerKeyPair(ctx)
	if err != nil {
		return fmt.Errorf("Failed to read the server key pair: %w", err)
	}

	currentCertificate, err := tls.X509KeyPair(currentServerCertificate, currentServerKey)
	if err != nil {
		return fmt.Errorf("Failed to validate current key pair: %w", err)
	}

	// Same certificate chain, skip update.
	if slices.EqualFunc(currentCertificate.Certificate, serverCertificate.Certificate, bytes.Equal) {
		return nil
	}

	err = s.storeCertificate(ctx, certificatePEM, keyPEM)
	if err != nil {
		return err
	}

	reverter := revert.New()
	defer reverter.Fail()

	// Rollbacks still run after the client went away.
	revertCtx := context.WithoutCancel(ctx)

	// Put the previous certificate back everywhere it has been replaced.
	reverter.Add(func() {
		revertErr := s.storeCertificate(revertCtx, string(currentServerCertificate), string(currentServerKey))
		if revertErr != nil {
			err = errors.Join(err, fmt.Errorf("Failed to put back the previous certificate: %w", revertErr))
		}
	})

	// Restart openfga application, if it is present as secondary application
	// on IncusOS.
	if s.env.HasIncusOSStateDir() {
		servers, err := s.serverSvc.GetAllWithFilter(ctx, provisioning.ServerFilter{
			Type: new(api.ServerTypeOperationsCenter),
		})
		if err != nil {
			return fmt.Errorf("Failed to get operations-center server entry: %w", err)
		}

		// Every cluster member runs on its own IncusOS.
		for _, server := range servers {
			if !s.isPeerServer(server, currentCertificate) {
				continue
			}

			hasOpenFGA := false
			for _, app := range server.VersionData.Applications {
				if app.Name == "openfga" {
					hasOpenFGA = true
					break
				}
			}

			if !hasOpenFGA {
				continue
			}

			err = s.serverSvc.RestartApplication(ctx, server.Name, "openfga")
			if err != nil {
				return fmt.Errorf("Failed to restart OpenFGA application on %q: %w", server.Name, err)
			}
		}
	}

	reverter.Add(func() {
		revertErr := lifecycle.ServerCertificateUpdateSignal.TryEmit(revertCtx, currentCertificate)
		if revertErr != nil {
			err = errors.Join(err, fmt.Errorf("Failed to revert back to the original certificate: %w ", revertErr))
		}
	})

	// Notify services about new certificate, which also causes the http listener
	// to switch to the new certificate, which is necessary for the the provider
	// updates to be successful.
	err = lifecycle.ServerCertificateUpdateSignal.TryEmit(ctx, serverCertificate)
	if err != nil {
		return fmt.Errorf("Failed to update certificate: %w", err)
	}

	s.pushServerCertificateAll(ctx, certificatePEM)

	reverter.Success()

	return nil
}

// pushServerCertificateAll updates the server certificate in the provider
// config of all servers. Failures do not stop the rollout. The polling of the
// servers retries the update for the servers, that failed.
func (s *systemService) pushServerCertificateAll(ctx context.Context, certificatePEM string) {
	servers, err := s.serverSvc.GetAll(ctx)
	if err != nil {
		slog.WarnContext(ctx, "Failed to get servers for server certificate update, retry on next poll", logger.Err(err))
		return
	}

	for _, server := range servers {
		if server.Type == api.ServerTypeOperationsCenter || server.Status == api.ServerStatusUnregistered {
			continue
		}

		providerConfig, err := s.serverSvc.GetSystemProvider(ctx, server.Name)
		if err != nil {
			slog.WarnContext(ctx, "Failed to get system provider for server certificate update, retry on next poll", slog.String("server", server.Name), logger.Err(err))
			continue
		}

		if providerConfig.Config.Config == nil {
			providerConfig.Config.Config = map[string]string{}
		}

		providerConfig.Config.Config["server_certificate"] = certificatePEM

		err = s.serverSvc.UpdateSystemProvider(ctx, server.Name, providerConfig)
		if err != nil {
			slog.WarnContext(ctx, "Failed to update server certificate in system provider, retry on next poll", slog.String("server", server.Name), logger.Err(err))
		}
	}
}

// isPeerServer returns whether the server record belongs to this system or a cluster member.
func (s *systemService) isPeerServer(server provisioning.Server, current tls.Certificate) bool {
	if s.env.Clustered() {
		return s.isMemberCertificate != nil && s.isMemberCertificate(ptr.From(server.Certificate))
	}

	cert, err := certificate.Decode([]byte(ptr.From(server.Certificate)))
	if err != nil {
		return false
	}

	return len(current.Certificate) > 0 && bytes.Equal(cert.Raw, current.Certificate[0])
}

// storeCertificate persists the certificate presented to API clients on all cluster members, keeping the previous one on failure.
func (s *systemService) storeCertificate(ctx context.Context, certificatePEM string, keyPEM string) (err error) {
	if s.env.Clustered() {
		if s.updateClusterCertificate == nil {
			return errors.New("No cluster certificate updater configured")
		}

		err := s.updateClusterCertificate(ctx, certificatePEM, keyPEM)
		if err != nil {
			return fmt.Errorf("Failed to update cluster certificate: %w", err)
		}

		return nil
	}

	currentCertificate, currentKey, err := s.certificateRepo.GetServerKeyPair(ctx)
	if err != nil {
		return fmt.Errorf("Failed to read the server key pair: %w", err)
	}

	reverter := revert.New()
	defer reverter.Fail()

	// Restore the certificate and the key, even if the update wrote only one of
	// them. This keeps the certificate and the key matching.
	reverter.Add(func() {
		revertErr := s.certificateRepo.UpdateServerKeyPair(ctx, currentCertificate, currentKey)
		if revertErr != nil {
			err = errors.Join(err, fmt.Errorf("Failed to restore the server key pair: %w", revertErr))
		}
	})

	err = s.certificateRepo.UpdateServerKeyPair(ctx, []byte(certificatePEM), []byte(keyPEM))
	if err != nil {
		return fmt.Errorf("Failed to persist the server key pair: %w", err)
	}

	reverter.Success()

	return nil
}

// PropagateCertificate informs the subsystems and the managed servers about a certificate changed outside of UpdateCertificate.
func (s *systemService) PropagateCertificate(ctx context.Context) error {
	certificatePEM, keyPEM, err := s.certificateRepo.GetServerKeyPair(ctx)
	if err != nil {
		return fmt.Errorf("Failed to read the server key pair: %w", err)
	}

	keyPair, err := tls.X509KeyPair(certificatePEM, keyPEM)
	if err != nil {
		return fmt.Errorf("Failed to validate key pair: %w", err)
	}

	err = lifecycle.ServerCertificateUpdateSignal.TryEmit(ctx, keyPair)
	if err != nil {
		return fmt.Errorf("Failed to update certificate: %w", err)
	}

	s.pushServerCertificateAll(ctx, string(certificatePEM))

	return nil
}

func (s *systemService) TriggerCertificateRenew(ctx context.Context, force bool) (changed bool, _ error) {
	cfg := config.GetSecurity().ACME
	if !config.IsACMEEnabled(cfg) {
		slog.InfoContext(ctx, "ACME server certificate renewal skipped, ACME is not configured")
		return false, nil
	}

	certificatePEM, err := s.certificateRepo.GetServerCertificate(ctx)
	if err != nil {
		return false, fmt.Errorf("Failed to read the server certificate: %w", err)
	}

	current, err := certificate.Decode(certificatePEM)
	if err != nil {
		return false, fmt.Errorf("Failed to parse certificate: %w", err)
	}

	if !force && !incustls.CertificateNeedsUpdate(cfg.Domain, current) {
		renewalAfter := current.NotBefore.Add(time.Duration(float64(current.NotAfter.Sub(current.NotBefore)) * acmeRenewalLifetimeRatio))
		slog.InfoContext(ctx, "ACME server certificate renewal skipped, certificate is not due for renewal", slog.String("domain", cfg.Domain), slog.Time("renewal_after", renewalAfter), slog.Time("not_after", current.NotAfter))
		return false, nil
	}

	// An ACME certificate comes with a new key, which only reaches the cluster if all members are online.
	if s.checkMembersOnline != nil {
		err = s.checkMembersOnline(ctx)
		if err != nil {
			return false, fmt.Errorf("ACME server certificate renewal skipped: %w", err)
		}
	}

	newCert, err := s.acme.RequestCertificate(ctx, cfg)
	if err != nil {
		return false, fmt.Errorf("ACME server certificate renewal failed: %w", err)
	}

	err = s.UpdateCertificate(ctx, newCert.Certificate, newCert.Key)
	if err != nil {
		return false, fmt.Errorf("Update server certificate with ACME certificate/key failed: %w", err)
	}

	slog.InfoContext(ctx, "ACME server certificate renewed", slog.String("domain", cfg.Domain))

	return true, nil
}

func (s *systemService) GetNetworkConfig(_ context.Context) system.Network {
	return system.Network{
		NetworkLocal:  config.GetLocalNetwork(),
		NetworkGlobal: config.GetNetwork(),
	}
}

func (s *systemService) UpdateNetworkConfig(ctx context.Context, newConfig system.NetworkPut) error {
	// Make sure the new config is valid.
	newLocalCfg, err := config.NetworkSetDefaults(newConfig.NetworkLocalPut)
	if err != nil {
		return err
	}

	localCfg := system.NetworkLocal{NetworkLocalPut: newLocalCfg}
	err = config.ValidateNetworkConfig(localCfg)
	if err != nil {
		return err
	}

	sharedCfg := system.NetworkGlobal{NetworkGlobalPut: newConfig.NetworkGlobalPut}
	err = config.ValidateSharedNetworkConfig(localCfg, sharedCfg)
	if err != nil {
		return err
	}

	// The whole change is reverted if a part of it fails.
	reverter := revert.New()
	defer reverter.Fail()

	if newConfig.OperationsCenterAddress != config.GetNetwork().OperationsCenterAddress {
		revertProviderConfig, err := s.updateProviderConfigAll(ctx, map[string]string{"server_url": newConfig.OperationsCenterAddress})
		if err != nil {
			return err
		}

		reverter.Add(revertProviderConfig)
	}

	oldLocalCfg := config.GetLocalNetwork()
	err = config.UpdateLocalNetwork(ctx, newLocalCfg)
	if err != nil {
		return fmt.Errorf("Failed to update local network configuration: %w", err)
	}

	reverter.Add(func() {
		err := config.UpdateLocalNetwork(context.WithoutCancel(ctx), oldLocalCfg.NetworkLocalPut)
		if err != nil {
			slog.ErrorContext(ctx, "Failed to revert the local network configuration", logger.Err(err))
		}
	})

	err = config.UpdateNetwork(ctx, newConfig.NetworkGlobalPut)
	if err != nil {
		return fmt.Errorf("Failed to update shared network configuration: %w", err)
	}

	reverter.Success()

	return nil
}

// updateProviderConfigAll merges cfg into the provider config of all servers and returns a function restoring their previous provider config.
func (s *systemService) updateProviderConfigAll(ctx context.Context, cfg map[string]string) (_ func(), deferErr error) {
	servers, err := s.serverSvc.GetAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("Update provider config, failed to get all servers: %w", err)
	}

	var revertErrs []error
	defer func() {
		if deferErr != nil {
			deferErr = errors.Join(append([]error{deferErr}, revertErrs...)...)
		}
	}()

	reverter := revert.New()
	defer reverter.Fail()

	for _, server := range servers {
		// Don't update the system provider config for Operations Center.
		if server.Type == api.ServerTypeOperationsCenter {
			continue
		}

		// Don't update the system provider config for unregistered servers.
		if server.Status == api.ServerStatusUnregistered {
			continue
		}

		oldProviderConfig, err := s.serverSvc.GetSystemProvider(ctx, server.Name)
		if err != nil {
			return nil, fmt.Errorf("Failed to get system provider for %q: %w", server.Name, err)
		}

		providerConfig := oldProviderConfig

		if providerConfig.Config.Config == nil {
			providerConfig.Config.Config = map[string]string{}
		}

		maps.Copy(providerConfig.Config.Config, cfg)

		err = s.serverSvc.UpdateSystemProvider(ctx, server.Name, providerConfig)
		if err != nil {
			return nil, fmt.Errorf("Failed to update provider config of %q: %w", server.Name, err)
		}

		reverter.Add(func() {
			err := s.serverSvc.UpdateSystemProvider(context.WithoutCancel(ctx), server.Name, oldProviderConfig)
			if err != nil {
				revertErrs = append(revertErrs, fmt.Errorf("Failed to revert provider config of %q: %w", server.Name, err))
			}
		})
	}

	revertAll := reverter.Clone().Fail
	reverter.Success()

	return func() {
		revertAll()

		for _, err := range revertErrs {
			slog.ErrorContext(ctx, "Failed to revert the provider config of a server", logger.Err(err))
		}
	}, nil
}

func (s *systemService) GetSecurityConfig(_ context.Context) system.Security {
	return config.GetSecurity()
}

func (s *systemService) UpdateSecurityConfig(ctx context.Context, newConfig system.SecurityPut) error {
	err := config.UpdateSecurity(ctx, newConfig)
	if err != nil {
		return fmt.Errorf("Failed to update security configuration: %w", err)
	}

	return nil
}

func (s *systemService) GetSettingsConfig(_ context.Context) system.Settings {
	return system.Settings{
		SettingsLocal:  config.GetLocalSettings(),
		SettingsGlobal: config.GetSettings(),
	}
}

func (s *systemService) UpdateSettingsConfig(ctx context.Context, newConfig system.SettingsPut) error {
	oldLocalCfg := config.GetLocalSettings()
	err := config.UpdateLocalSettings(ctx, newConfig.SettingsLocalPut)
	if err != nil {
		return fmt.Errorf("Failed to update local settings configuration: %w", err)
	}

	err = config.UpdateSettings(ctx, newConfig.SettingsGlobalPut)
	if err != nil {
		// The whole change is reverted if the shared part fails.
		revertErr := config.UpdateLocalSettings(context.WithoutCancel(ctx), oldLocalCfg.SettingsLocalPut)
		if revertErr != nil {
			slog.ErrorContext(ctx, "Failed to revert the local settings configuration", logger.Err(revertErr))
		}

		return fmt.Errorf("Failed to update shared settings configuration: %w", err)
	}

	return nil
}

func (s *systemService) GetUpdatesConfig(_ context.Context) system.Updates {
	return config.GetUpdates()
}

func (s *systemService) UpdateUpdatesConfig(ctx context.Context, newConfig system.UpdatesPut) error {
	err := config.UpdateUpdates(ctx, newConfig)
	if err != nil {
		return fmt.Errorf("Failed to update updates configuration: %w", err)
	}

	return nil
}

func (s *systemService) GetClusterConfig(_ context.Context) system.Cluster {
	return config.GetCluster()
}

func (s *systemService) UpdateClusterConfig(ctx context.Context, newConfig system.ClusterPut) error {
	err := config.UpdateCluster(ctx, newConfig)
	if err != nil {
		return fmt.Errorf("Failed to update cluster configuration: %w", err)
	}

	return nil
}

func (s *systemService) CleanCache(ctx context.Context) error {
	err := s.cacheRepo.CleanupAll(ctx)
	if err != nil {
		return fmt.Errorf("Failed to clean cache: %w", err)
	}

	return nil
}

// validateCertificateChain verifies, that the certificates are provided leaf
// first, followed by the intermediate certificates in order.
func validateCertificateChain(cert tls.Certificate) error {
	certs := make([]*x509.Certificate, 0, len(cert.Certificate))
	for i, der := range cert.Certificate {
		parsedCert, err := x509.ParseCertificate(der)
		if err != nil {
			return domain.NewValidationErrf("Invalid certificate chain, failed to parse certificate at position %d: %v", i, err)
		}

		certs = append(certs, parsedCert)
	}

	for i := range len(certs) - 1 {
		err := certs[i].CheckSignatureFrom(certs[i+1])
		if err != nil {
			return domain.NewValidationErrf("Invalid certificate chain, certificate %q is not signed by %q: %v", certs[i].Subject, certs[i+1].Subject, err)
		}
	}

	return nil
}

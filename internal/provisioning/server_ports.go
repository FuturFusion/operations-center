package provisioning

import (
	"context"
	"crypto/x509"
	"io"

	"github.com/google/uuid"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/shared/api"
)

type ServerService interface {
	SetClusterService(clusterSvc ClusterService)
	PreRegister(ctx context.Context, server Server) (Server, error)
	Register(ctx context.Context, token uuid.UUID, server Server) (Server, error)
	GetAll(ctx context.Context) (Servers, error)
	GetAllWithFilter(ctx context.Context, filter ServerFilter) (Servers, error)
	GetAllNames(ctx context.Context) ([]string, error)
	GetAllNamesWithFilter(ctx context.Context, filter ServerFilter) ([]string, error)
	GetByName(ctx context.Context, name string) (*Server, error)
	Update(ctx context.Context, server Server, force bool, updateSystem bool, bmcConnectionTest bool) error
	UpdateSystemNetwork(ctx context.Context, name string, networkConfig ServerSystemNetwork) error
	UpdateSystemStorage(ctx context.Context, name string, networkConfig ServerSystemStorage) error
	GetSystemProvider(ctx context.Context, name string) (ServerSystemProvider, error)
	UpdateSystemProvider(ctx context.Context, name string, providerConfig ServerSystemProvider) error
	GetSystemUpdate(ctx context.Context, name string) (ServerSystemUpdate, error)
	UpdateSystemUpdate(ctx context.Context, name string, updateConfig ServerSystemUpdate) error
	SelfUpdate(ctx context.Context, serverUpdate ServerSelfUpdate) error
	SelfRegisterOperationsCenter(ctx context.Context) error
	Rename(ctx context.Context, oldName string, newName string) error
	DeleteByName(ctx context.Context, name string) error
	DetachFromCluster(ctx context.Context, name string) error
	ResyncByName(ctx context.Context, clusterName string, event domain.LifecycleEvent) error
	GetChangelogByName(ctx context.Context, name string) (api.UpdateChangelog, error)
	SyncCluster(ctx context.Context, clusterName string) error

	PollServers(ctx context.Context, serverFilter ServerFilter, updateServerConfiguration bool) error
	PollServer(ctx context.Context, server Server, updateServerConfiguration bool) error
	ReconcileMeshTunnelLocalAddress(ctx context.Context, server Server) error
	ResyncBMCData(ctx context.Context) error

	BeginUpdateRunByCluster(ctx context.Context, clusterName string, rebootPending bool) error
	EndUpdateRunByCluster(ctx context.Context, clusterName string) error

	EvacuateSystemByName(ctx context.Context, name string, clusterUpdate bool, force bool) error
	PoweroffSystemByName(ctx context.Context, name string, force bool) error
	RebootSystemByName(ctx context.Context, name string, force bool) error
	RestoreSystemByName(ctx context.Context, name string, clusterUpdate bool, force bool, restoreModeSkip bool) error
	PostRestoreSystemDoneByName(ctx context.Context, name string) error
	UpdateSystemByName(ctx context.Context, name string, updateRequest api.ServerUpdatePost, force bool) error
	FactoryResetByName(ctx context.Context, name string, tokenID *uuid.UUID, tokenSeedName *string, force bool) error

	GetSystemLogging(ctx context.Context, name string) (ServerSystemLogging, error)
	UpdateSystemLogging(ctx context.Context, name string, loggingConfig ServerSystemLogging) error
	GetSystemKernel(ctx context.Context, name string) (ServerSystemKernel, error)
	UpdateSystemKernel(ctx context.Context, name string, kernelConfig ServerSystemKernel) error
	AddApplication(ctx context.Context, name string, applicationName string) error
	RestartApplication(ctx context.Context, name string, applicationName string) error

	BMCRefreshByName(ctx context.Context, name string) error
	BMCServerPowerOnByName(ctx context.Context, name string, force bool) error
	BMCServerPowerOffByName(ctx context.Context, name string, force bool) error
	BMCServerRestartByName(ctx context.Context, name string, force bool) error
	BMCServerSetLocationIndicatorByName(ctx context.Context, name string, active bool) error
	BMCLogSourcesByName(ctx context.Context, name string) ([]string, error)
	BMCLogEntriesByNameAndLogSource(ctx context.Context, name string, logSource string) ([]api.BMCLogEvent, error)
	BMCDumpByName(ctx context.Context, name string, additionalEndpoints []string, skipPredefined bool, trace bool) (api.BMCDump, error)
	ApplyBIOSAttributesByName(ctx context.Context, name string, attributes map[string]any) error
	BIOSProfileByName(ctx context.Context, name string) (*BIOSProfileResolution, error)
	ValidateBIOSProfileByName(ctx context.Context, name string) (*BIOSProfileResolution, error)
	BMCBIOSAttributesByName(ctx context.Context, name string) ([]api.BIOSAttribute, error)
	BMCBIOSAttributeByName(ctx context.Context, name string, attributeName string) (api.BIOSAttribute, error)
	BMCAttachMediaByName(ctx context.Context, name string, media api.ServerBMCAttachMedia) error
	BMCDetachMediaByName(ctx context.Context, name string, virtualMediaID string) error
	BMCApplySecureBootCertificatesByName(ctx context.Context, name string) error
	BMCResetSecureBootKeysByName(ctx context.Context, name string) error

	GetAllNamesWithActiveDeploymentByTokenSeed(ctx context.Context, tokenUUID uuid.UUID, seed string) ([]string, error)
	DeployByName(ctx context.Context, name string, request ServerDeploymentRequest) error
	CancelDeploymentByName(ctx context.Context, name string, skipCleanup bool) error
	DeploymentControlLoop(ctx context.Context, serverNameFilter *string) error

	GetBMCRecordings(ctx context.Context, name string) ([]api.BMCRecordingManifest, error)
	GetBMCRecording(ctx context.Context, name string, id string) (*api.BMCRecordingManifest, error)
	GetBMCRecordingArchive(ctx context.Context, name string, id string) (_ io.ReadCloser, size int, _ error)
	GetAnonymizedBMCRecordingArchive(ctx context.Context, name string, id string) (_ io.ReadCloser, size int, _ error)
	GetBMCRecordingFile(ctx context.Context, name string, id string, filename string) (_ io.ReadCloser, size int64, _ error)
	DeleteBMCRecording(ctx context.Context, name string, id string) error
	GetBMCRecordingsFromAllMembers(ctx context.Context, name string) (*api.BMCRecordings, error)
	GetBMCRecordingMemberID(ctx context.Context, name string, id string) (int64, error)
	InterruptBMCRecordings(ctx context.Context)
	PruneBMCRecordings(ctx context.Context) error
}

type ServerRepo interface {
	Create(ctx context.Context, server Server) (int64, error)
	GetAll(ctx context.Context) (Servers, error)
	GetAllWithFilter(ctx context.Context, filter ServerFilter) (Servers, error)
	GetAllNames(ctx context.Context) ([]string, error)
	GetAllNamesWithFilter(ctx context.Context, filter ServerFilter) ([]string, error)
	GetAllNamesWithActiveDeployment(ctx context.Context) ([]string, error)
	GetAllNamesWithActiveDeploymentByTokenSeed(ctx context.Context, tokenUUID uuid.UUID, seed string) ([]string, error)
	GetByName(ctx context.Context, name string) (*Server, error)
	GetByCertificate(ctx context.Context, certificatePEM string) (*Server, error)
	GetBySystemUUID(ctx context.Context, systemUUID string) (*Server, error)
	GetByMachineID(ctx context.Context, machineID string) (*Server, error)
	Update(ctx context.Context, server Server) error
	Rename(ctx context.Context, oldName string, newName string) error
	DeleteByName(ctx context.Context, name string) error
}

type ServerClientPort interface {
	Ping(ctx context.Context, endpoint Endpoint) error
	IsReady(ctx context.Context, server Server) error
	GetResources(ctx context.Context, endpoint Endpoint) (api.HardwareData, error)
	GetOSData(ctx context.Context, endpoint Endpoint) (api.OSData, error)
	GetVersionData(ctx context.Context, server Server) (api.ServerVersionData, error)
	GetServerType(ctx context.Context, endpoint Endpoint) (api.ServerType, error)
	GetNetworkConfig(ctx context.Context, server Server) (ServerSystemNetwork, error)
	UpdateNetworkConfig(ctx context.Context, server Server) error
	GetStorageConfig(ctx context.Context, server Server) (ServerSystemStorage, error)
	UpdateStorageConfig(ctx context.Context, server Server) error
	GetProviderConfig(ctx context.Context, server Server) (ServerSystemProvider, error)
	UpdateProviderConfig(ctx context.Context, server Server, providerConfig ServerSystemProvider) error
	GetUpdateConfig(ctx context.Context, server Server) (ServerSystemUpdate, error)
	UpdateUpdateConfig(ctx context.Context, server Server, providerConfig ServerSystemUpdate) error
	Evacuate(ctx context.Context, server Server, callback func(ctx context.Context, err error)) error
	Poweroff(ctx context.Context, server Server) error
	Reboot(ctx context.Context, server Server) error
	Restore(ctx context.Context, server Server, restoreModeSkip bool, callback func(ctx context.Context, err error)) error
	UpdateOS(ctx context.Context, server Server, osOnly bool) error
	SystemFactoryReset(ctx context.Context, endpoint Endpoint, allowTPMResetFailure bool, seeds TokenImageSeedConfigs, providerConfig api.TokenProviderConfig) error
	AddApplication(ctx context.Context, server Server, application string) error
	RestartApplication(ctx context.Context, server Server, application string) error
	UpdateApplication(ctx context.Context, server Server, application string) error
	GetSystemKernel(ctx context.Context, server Server) (ServerSystemKernel, error)
	UpdateSystemKernel(ctx context.Context, server Server, config ServerSystemKernel) error
	GetSystemLogging(ctx context.Context, server Server) (ServerSystemLogging, error)
	UpdateSystemLogging(ctx context.Context, server Server, config ServerSystemLogging) error
	IncusClient(ctx context.Context, endpoint Endpoint) (InstanceServer, error)
	GetPublicCertificate(ctx context.Context, publicURL string) (*x509.Certificate, error)
}

type ServerScriptletPort interface {
	ServerRegistrationRun(ctx context.Context, server *Server) error
}

type BMCServerClientPort interface {
	ConnectionTest(ctx context.Context, server Server) (certificate string, _ error)
	GetData(ctx context.Context, server Server) (api.BMCData, error)
	ServerPowerOn(ctx context.Context, server Server, force bool) (*BMCTaskMonitor, error)
	ServerPowerOff(ctx context.Context, server Server, force bool) (*BMCTaskMonitor, error)
	ServerRestart(ctx context.Context, server Server, force bool) (*BMCTaskMonitor, error)
	ServerSetLocationIndicator(ctx context.Context, server Server, active bool) error
	WaitForTask(ctx context.Context, server Server, taskMonitor *BMCTaskMonitor) error
	TaskState(ctx context.Context, server Server, taskMonitor *BMCTaskMonitor) (api.BMCTaskState, error)
	LogSources(ctx context.Context, server Server) ([]string, error)
	LogEntriesBySource(ctx context.Context, server Server, logSource string) ([]api.BMCLogEvent, error)
	Dump(ctx context.Context, server Server, additionalEndpoints []string, skipPredefined bool, trace bool) (api.BMCDump, error)
	ApplyBIOSAttributes(ctx context.Context, server Server, attributes map[string]any) (*BMCTaskMonitor, error)
	BIOSAttributes(ctx context.Context, server Server) ([]api.BIOSAttribute, error)
	BIOSAttribute(ctx context.Context, server Server, attributeName string) (api.BIOSAttribute, error)
	AttachMedia(ctx context.Context, server Server, virtualMediaID string, mediaURL string, setBootDevice bool) (*BMCTaskMonitor, error)
	DetachMedia(ctx context.Context, server Server, virtualMediaID string) (*BMCTaskMonitor, error)
	ApplySecureBootCertificates(ctx context.Context, server Server, secureBoot api.BIOSSecureBoot) (bool, error)
	SecureBootCertificatesApplied(ctx context.Context, server Server, secureBoot api.BIOSSecureBoot) (bool, error)
	ResetSecureBootKeys(ctx context.Context, server Server) (bool, *BMCTaskMonitor, error)
	EnableSecureBoot(ctx context.Context, server Server) (bool, error)
}

package provisioning

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	incusosapi "github.com/lxc/incus-os/incus-osd/api"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/lifecycle"
	"github.com/FuturFusion/operations-center/internal/util/certificate"
	"github.com/FuturFusion/operations-center/internal/util/ptr"
	"github.com/FuturFusion/operations-center/shared/api"
)

//
//generate-expr: Server

type Server struct {
	ID                   int64                  `json:"-"`
	Cluster              *string                `json:"cluster"                db:"leftjoin=clusters.name"`
	Name                 string                 `json:"name"                   db:"primary=yes"`
	Type                 api.ServerType         `json:"type"`
	ConnectionURL        string                 `json:"connection_url"`
	PublicConnectionURL  string                 `json:"public_connection_url"`
	Certificate          *string                `json:"certificate"`
	Fingerprint          string                 `json:"fingerprint"            db:"ignore"`
	ClusterCertificate   *string                `json:"cluster_certificate"    db:"omit=create,update&leftjoin=clusters.certificate"`
	ClusterConnectionURL *string                `json:"cluster_connection_url" db:"omit=create,update&leftjoin=clusters.connection_url"`
	HardwareData         api.HardwareData       `json:"hardware_data"`
	OSData               api.OSData             `json:"os_data"`
	VersionData          api.ServerVersionData  `json:"version_data"`
	Channel              string                 `json:"channel"                db:"join=channels.name"`
	Status               api.ServerStatus       `json:"status"`
	StatusDetail         api.ServerStatusDetail `json:"status_detail"`
	StatusInternal       ServerStatusInternal   `json:"status_internal"        db:"marshal=json"`
	Description          string                 `json:"description"`
	Properties           api.ConfigMap          `json:"properties"`
	BMCConfig            api.BMCConfig          `json:"bmc_config"             db:"marshal=json"`
	RegistrationToken    *uuid.UUID             `json:"registration_token"`
	SystemUUID           *string                `json:"system_uuid"`
	MachineID            *string                `json:"machine_id"`
	BMCData              api.BMCData            `json:"bmc_data"               db:"marshal=json"`
	LastUpdated          time.Time              `json:"last_updated"           db:"update_timestamp"`
	LastSeen             time.Time              `json:"last_seen"`
	LastStatusUpdated    time.Time              `json:"last_status_updated"`
}

// WithoutSecrets returns a copy of s with the secrets replaced. A filter
// expression runs on this copy, so it cannot test a secret.
func (s Server) WithoutSecrets() Server {
	s.BMCConfig = s.BMCConfig.Redacted()
	s.OSData = s.OSData.Redacted()
	s.BMCData = s.BMCData.Redacted()
	s.RegistrationToken = nil

	if s.StatusInternal.Deployment != nil {
		deployment := *s.StatusInternal.Deployment
		redacted := deployment.ToAPI().Redacted()
		deployment.Request.TokenUUID = uuid.Nil
		deployment.MediaURL = redacted.MediaURL
		deployment.LastError = redacted.LastError
		deployment.History = redacted.History
		s.StatusInternal.Deployment = &deployment
	}

	return s
}

func (s Server) GetConnectionURL() string {
	return s.ConnectionURL
}

func (s Server) GetCertificate() string {
	if s.Cluster != nil {
		if s.ClusterCertificate != nil {
			return *s.ClusterCertificate
		}

		return ""
	}

	return ptr.From(s.Certificate)
}

func (s Server) GetServerName() (string, error) {
	targetURL := s.ConnectionURL
	if s.ClusterConnectionURL != nil {
		targetURL = *s.ClusterConnectionURL
	}

	connectionURL, err := url.Parse(targetURL)
	if err != nil {
		return "", fmt.Errorf("Failed to get server name from connection URL %q: %w", targetURL, err)
	}

	return connectionURL.Hostname(), nil
}

func (s Server) GetName() string {
	return s.Name
}

func (s Server) Clone() Server {
	var server Server

	b, _ := json.Marshal(s)
	_ = json.Unmarshal(b, &server)

	return server
}

// NormalizeIdentifiers lower cases the system UUID and machine ID.
func (s *Server) NormalizeIdentifiers() {
	if s.SystemUUID != nil {
		systemUUID := strings.ToLower(*s.SystemUUID)
		s.SystemUUID = &systemUUID
	}

	if s.MachineID != nil {
		machineID := strings.ToLower(*s.MachineID)
		s.MachineID = &machineID
	}
}

func (s Server) Validate() error {
	if s.Name == "" {
		return domain.NewValidationErrf("Invalid server, name can not be empty")
	}

	if strings.HasPrefix(s.Name, ":") {
		return domain.NewValidationErrf(`Invalid server, prefix ":" is reserved for internal use and not allowed as server name`)
	}

	if s.PublicConnectionURL != "" {
		_, err := url.Parse(s.PublicConnectionURL)
		if err != nil {
			return domain.NewValidationErrf("Invalid server, public connection URL is not valid: %v", err)
		}
	}

	var serverStatus api.ServerStatus
	err := serverStatus.UnmarshalText([]byte(s.Status))
	if s.Status == "" || err != nil {
		return domain.NewValidationErrf("Invalid server, validation of status failed: %v", err)
	}

	var serverStatusDetail api.ServerStatusDetail
	err = serverStatusDetail.UnmarshalText([]byte(s.StatusDetail))
	if err != nil {
		return domain.NewValidationErrf("Invalid server, validation of status detail failed: %v", err)
	}

	if s.Channel == "" {
		return domain.NewValidationErrf("Invalid server, channel can not be empty")
	}

	_, ok := api.BMCAPITypes[s.BMCConfig.APIType]
	if !ok {
		return domain.NewValidationErrf("Invalid server, BMC type is invalid")
	}

	if s.BMCConfig.Password == api.Redacted {
		return domain.NewValidationErrf("Invalid server, BMC password can not be %q, which replaces a hidden password", api.Redacted)
	}

	if s.BMCConfig.HasBMC() {
		if s.BMCConfig.Endpoint == "" {
			return domain.NewValidationErrf(`Invalid server, BMC endpoint can not be empty if BMC type is not "none"`)
		}

		_, err := url.Parse(s.BMCConfig.Endpoint)
		if err != nil {
			return domain.NewValidationErrf("Invalid server, BMC endpoint URL is not valid: %v", err)
		}

		if s.BMCConfig.Certificate != "" {
			_, err := certificate.Decode([]byte(s.BMCConfig.Certificate))
			if err != nil {
				return domain.NewValidationErrf("Invalid certificate PEM for BMC: %v", err)
			}
		}
	}

	if s.Status == api.ServerStatusUnregistered || s.Status == api.ServerStatusDeploying {
		return nil
	}

	var serverType api.ServerType
	err = serverType.UnmarshalText([]byte(s.Type))
	if s.Type == "" || err != nil {
		return domain.NewValidationErrf("Invalid server, validation of type failed: %v", err)
	}

	if s.Type != api.ServerTypeOperationsCenter && s.ConnectionURL == "" {
		return domain.NewValidationErrf("Invalid server, connection URL can not be empty for server type %s", s.Type)
	}

	if s.ConnectionURL != "" {
		requiresHost := s.Type != api.ServerTypeOperationsCenter
		err = validateConnectionURL(s.ConnectionURL, requiresHost)
		if err != nil {
			return domain.NewValidationErrf("Invalid server, connection URL is not valid: %v", err)
		}
	}

	if ptr.From(s.Certificate) == "" {
		return domain.NewValidationErrf("Invalid server, certificate can not be empty")
	}

	return nil
}

// validateConnectionURL requires an absolute https URL. This rejects reserved
// values like "socket.unix", which select the local unix socket of Operations
// Center. The Operations Center record has no host, if the REST listener is
// disabled.
func validateConnectionURL(connectionURL string, requireHost bool) error {
	u, err := url.Parse(connectionURL)
	if err != nil {
		return err
	}

	if u.Scheme != "https" {
		return fmt.Errorf("scheme must be %q, got %q", "https", u.Scheme)
	}

	if requireHost && u.Hostname() == "" {
		return errors.New("host can not be empty")
	}

	return nil
}

func (s Server) UpdateState() api.ServerUpdateState {
	return api.Server{
		Cluster:      ptr.From(s.Cluster),
		Status:       s.Status,
		StatusDetail: s.StatusDetail,
		VersionData:  s.VersionData,
	}.UpdateState()
}

// DefaultSignalLifecycleEventDelay is the default delay before a lifecycle event is signaled.
const DefaultSignalLifecycleEventDelay = 3 * time.Second

// SignalLifecycleEvent signals the lifecycle event after delay.
func (s Server) SignalLifecycleEvent(delay time.Duration) {
	slm := lifecycle.ServerLifecycleMessage{
		Server:            s.Name,
		Cluster:           s.Cluster,
		ServerUpdateState: s.UpdateState(),
	}

	// Defer lifecycle signal a bit, let the triggering event complete first.
	time.AfterFunc(delay, func() {
		// Use a detached context in order to make sure, no existing DB transaction is inherited.
		ctx := context.Background()

		lifecycle.ServerLifecycleSignal.Emit(ctx, slm)
	})
}

// OperationsCenterMember describes the cluster member running the code as server of type "operations-center".
type OperationsCenterMember struct {
	Name          string
	ConnectionURL string
	Certificate   string
}

var ServerSelf = Server{
	Name:          "operations-center",
	Type:          api.ServerTypeOperationsCenter,
	ConnectionURL: "socket.unix",
}

type Servers []Server

type ServerFilter struct {
	ID           *int
	Name         *string
	Cluster      *string
	Status       *api.ServerStatus
	StatusDetail *api.ServerStatusDetail
	Certificate  *string
	Type         *api.ServerType
	SystemUUID   *string
	MachineID    *string
	Expression   *string `db:"ignore"`
}

func (f ServerFilter) IsEmpty() bool {
	return f.Name == nil &&
		f.Cluster == nil &&
		f.Status == nil &&
		f.StatusDetail == nil &&
		f.Certificate == nil &&
		f.Type == nil
}

func (f ServerFilter) String() string {
	query := url.Values{}

	if f.Cluster != nil {
		query.Add("cluster", *f.Cluster)
	}

	if f.Status != nil {
		query.Add("status", string(*f.Status))
	}

	if f.Certificate != nil {
		query.Add("certificate", *f.Certificate)
	}

	if f.Type != nil {
		query.Add("type", f.Type.String())
	}

	if f.Expression != nil {
		query.Add("filter", *f.Expression)
	}

	return query.Encode()
}

type ServerSelfUpdate struct {
	ConnectionURL             string
	AuthenticationCertificate *x509.Certificate
	Cause                     api.ServerSelfUpdateCause

	// Self is set to true, if the self update API has been called through
	// unix socket. This is the case, when IncusOS is serving Operations Center
	// and triggers a self update on its self.
	Self bool
}

type ServerSystemNetwork = api.ServerSystemNetwork

type ServerSystemNetworkVLAN = api.ServerSystemNetworkVLAN

type ServerSystemStorage = api.ServerSystemStorage

type ServerSystemProvider = api.ServerSystemProvider

type ServerSystemUpdate = api.ServerSystemUpdate

type ServerSystemKernel = api.ServerSystemKernel

type ServerSystemLogging = api.ServerSystemLogging

type ServerSystemSecurity = api.ServerSystemSecurity

// ErrSelfUpdateNotification is used as cause when the context is
// canceled while waiting for the update of the network config
// to complete.
var ErrSelfUpdateNotification = errors.New("self update notification")

// ErrAlreadyEvacuating marks the error, which ServerClientPort.Evacuate passes
// to its callback, if an earlier evacuation of the cluster member is still
// running.
var ErrAlreadyEvacuating = errors.New("cluster member is already evacuating")

// ErrAlreadyEvacuated marks the error, which ServerClientPort.Evacuate passes to
// its callback, if the cluster member is evacuated already.
var ErrAlreadyEvacuated = errors.New("cluster member is already evacuated")

// ErrAlreadyRestoring marks the error, which ServerClientPort.Restore passes to
// its callback, if an earlier restore of the cluster member is still running.
var ErrAlreadyRestoring = errors.New("cluster member is already restoring")

// ErrOperationOutcomeUnknown marks the error, which ServerClientPort.Evacuate
// and ServerClientPort.Restore pass to their callback, if the connection to the
// operation is lost or the wait for it times out. The operation can still succeed.
// ServerClientPort.Reboot returns it, if the response to the request is lost.
var ErrOperationOutcomeUnknown = errors.New("outcome of the operation is unknown")

func DetermineManagementRoleURL(osdata api.OSData) (string, error) {
	ip := osdata.Network.State.GetInterfaceAddressByRole(incusosapi.SystemNetworkInterfaceRoleManagement)
	if ip == nil {
		return "", domain.NewErrorf(domain.ErrOperationNotPermitted, "", `The server does not have an IP address on a network interface with the role "management"`)
	}

	return "https://" + net.JoinHostPort(ip.String(), "8443"), nil
}

const (
	// MeshNetworkName is the name of the internal mesh network.
	MeshNetworkName = "meshbr0"

	// MeshTunnelInterfaceKey is the config key for the network interface of the internal mesh network.
	MeshTunnelInterfaceKey = "tunnel.mesh.interface"

	// MeshTunnelLocalKey is the config key for the source address of the internal mesh network.
	MeshTunnelLocalKey = "tunnel.mesh.local"
)

// DetermineMeshTunnelInterface returns the name of the network interface to be used
// for the internal mesh network ("tunnel.mesh.interface").
//
// The first interface with the role "cluster" and at least one IP address assigned
// is returned. If no such interface is present, the interfaces with the role
// "management" are considered as fallback.
func DetermineMeshTunnelInterface(osdata api.OSData) (string, error) {
	roles := []string{
		incusosapi.SystemNetworkInterfaceRoleCluster,
		incusosapi.SystemNetworkInterfaceRoleManagement,
	}

	for _, role := range roles {
		interfaceNames := osdata.Network.State.GetInterfaceNamesByRole(role)
		slices.Sort(interfaceNames)

		for _, name := range interfaceNames {
			if len(osdata.Network.State.Interfaces[name].Addresses) > 0 {
				return name, nil
			}
		}
	}

	return "", domain.NewErrorf(domain.ErrOperationNotPermitted, "", `The server does not have a network interface with the role "cluster" or "management", which is required for the internal mesh network`)
}

// DetermineMeshTunnelLocalAddress returns the address to be used as source address
// of the internal mesh network ("tunnel.mesh.local").
//
// The first usable address of the interface returned by DetermineMeshTunnelInterface
// is returned. An empty string is returned, if no such address is present.
func DetermineMeshTunnelLocalAddress(osdata api.OSData) string {
	name, err := DetermineMeshTunnelInterface(osdata)
	if err != nil {
		return ""
	}

	addresses := MeshTunnelLocalAddresses(osdata, name)
	if len(addresses) == 0 {
		return ""
	}

	return addresses[0]
}

// MeshTunnelLocalAddresses returns the addresses of the given network interface, which
// are usable as source address of the internal mesh network ("tunnel.mesh.local").
//
// Only global unicast IPv4 addresses are returned, since the multicast group of the
// tunnel is IPv4 only.
func MeshTunnelLocalAddresses(osdata api.OSData, interfaceName string) []string {
	var addresses []string

	for _, address := range osdata.Network.State.Interfaces[interfaceName].Addresses {
		ip := net.ParseIP(address)
		if ip == nil || ip.To4() == nil || !ip.IsGlobalUnicast() {
			continue
		}

		addresses = append(addresses, ip.String())
	}

	return addresses
}

type BMCTaskMonitor struct {
	URI string `json:"uri"`
}

// ServerStatusInternal holds status information, which is kept internal to
// Operations Center and is not part of the REST API surface.
type ServerStatusInternal struct {
	// Deployment holds the state of the automated deployment of the server.
	Deployment *ServerDeployment `json:"deployment,omitempty"`

	// Update holds the internal state of a server os or application update,
	// be it the update of a single server or as part of a full rolling cluster
	// update.
	Update *ServerUpdate `json:"update,omitempty"`
}

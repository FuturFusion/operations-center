package api

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	localtls "github.com/lxc/incus/v7/shared/tls"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/security/authn"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	securitytls "github.com/FuturFusion/operations-center/internal/security/tls"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/certificate"
	"github.com/FuturFusion/operations-center/internal/util/ptr"
	"github.com/FuturFusion/operations-center/internal/util/response"
	"github.com/FuturFusion/operations-center/shared/api"
)

type serverHandler struct {
	authorizer    *authz.Authorizer
	service       provisioning.ServerService
	preNamePrefix string
	clientKeypair *securitytls.ClientKeypairHolder
	clientCA      string
}

func registerProvisioningServerHandler(
	router Router,
	preNamePrefix string,
	authorizer *authz.Authorizer,
	service provisioning.ServerService,
	clientKeypair *securitytls.ClientKeypairHolder,
) {
	handler := &serverHandler{
		authorizer:    authorizer,
		preNamePrefix: preNamePrefix,
		service:       service,
		clientKeypair: clientKeypair,
	}

	// Creating new servers (POST requests for servers) supports two ways of
	// authentication:
	// 1. normal user authentication
	// 2. provided registration token
	// Therefore no authorization middleware is used for this handler.
	router.HandleFunc("POST /{$}", response.With(handler.serversPost(authorizer)))

	// Self update of existing servers (PUT request of a server for their own record)
	// is authenticated using the stored certificate of the server or by using
	// the unix socket connection. Therefore no authorization is performed for
	// these requests.
	//
	// Using the unix socket connection for this end point is a special case,
	// since it only allows to update the server record of this Operations Center
	// instance.
	router.HandleFunc("PUT /:self", response.With(handler.serverPutSelf))

	// Self registering of IncusOS which this Operations Center instance is served
	// from (POST by IncusOS serving Operations Center for its own record).
	// This route is only available through unix socket, therefore no
	// authentication and authorization is performed for these requests.
	router.HandleFunc("POST /:self_register", response.With(handler.serverPostSelfRegister))

	router.HandleFunc("GET /{$}", response.With(handler.serversGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanView)))
	router.HandleFunc("GET /{name}", response.With(handler.serverGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanView)))
	router.HandleFunc("PUT /{name}", response.With(handler.serverPut, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("DELETE /{name}", response.With(handler.serverDelete, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanDelete)))
	router.HandleFunc("POST /{name}", response.With(handler.serverPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/:resync", response.With(handler.serverResyncPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/bmc/:dump", response.With(handler.serverBMCDumpPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanDebug)))
	router.HandleFunc("POST /{name}/bmc/:refresh", response.With(handler.serverBMCRefreshPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/bmc/:server-power-on", response.With(handler.serverBMCServerPowerOnPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/bmc/:server-power-off", response.With(handler.serverBMCServerPowerOffPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/bmc/:server-restart", response.With(handler.serverBMCServerRestartPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/bmc/:server-locate", response.With(handler.serverBMCServerLocatePost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/bmc/:apply-bios-attributes", response.With(handler.serverBMCApplyBIOSAttributesPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("GET /{name}/bios-profile", response.With(handler.serverBIOSProfileGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanView)))
	router.HandleFunc("GET /{name}/bmc/bios-attributes", response.With(handler.serverBMCBIOSAttributesGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanView)))
	router.HandleFunc("GET /{name}/bmc/bios-attributes/{attributeName...}", response.With(handler.serverBMCBIOSAttributeGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanView)))
	router.HandleFunc("POST /{name}/bmc/:apply-secure-boot-certificates", response.With(handler.serverBMCApplySecureBootCertificatesPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/bmc/:reset-secure-boot-keys", response.With(handler.serverBMCResetSecureBootKeysPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("GET /{name}/bmc/logs", response.With(handler.serverBMCLogSourcesGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanView)))
	router.HandleFunc("GET /{name}/bmc/logs/{logSource...}", response.With(handler.serverBMCLogEntriesGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanView)))
	router.HandleFunc("POST /{name}/:deploy", response.With(handler.serverDeployPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/:cancel-deploy", response.With(handler.serverCancelDeployPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/bmc/:attach-media", response.With(handler.serverBMCAttachMediaPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/bmc/:detach-media", response.With(handler.serverBMCDetachMediaPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("GET /{name}/changelog", response.With(handler.serverChangelogGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanView)))
	router.HandleFunc("/{name}/os", response.With(handler.serverOSProxy, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("/{name}/os/", response.With(handler.serverOSProxy, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/system/:evacuate", response.With(handler.serverSystemEvacuatePost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/system/:factory-reset", response.With(handler.serverSystemFactoryResetPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/system/:poweroff", response.With(handler.serverSystemPoweroffPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/system/:reboot", response.With(handler.serverSystemRebootPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/system/:restore", response.With(handler.serverSystemRestorePost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/system/:update", response.With(handler.serverSystemUpdatePost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("GET /{name}/system/network", response.With(handler.serverSystemNetworkGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanView)))
	router.HandleFunc("PUT /{name}/system/network", response.With(handler.serverSystemNetworkPut, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("GET /{name}/system/storage", response.With(handler.serverSystemStorageGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanView)))
	router.HandleFunc("PUT /{name}/system/storage", response.With(handler.serverSystemStoragePut, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("GET /{name}/system/update", response.With(handler.serverSystemUpdateGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanView)))
	router.HandleFunc("PUT /{name}/system/update", response.With(handler.serverSystemUpdatePut, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
}

// swagger:operation GET /1.0/provisioning/servers servers servers_get
//
//	Get the servers
//
//	Returns a list of servers (URLs).
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: query
//	    name: cluster
//	    description: Cluster name
//	    type: string
//	    x-example: cluster
//	  - in: query
//	    name: status
//	    description: Status to filter for.
//	    type: string
//	    enum: [unknown, unregistered, deploying, pending, ready, offline]
//	    x-example: ready
//	  - in: query
//	    name: filter
//	    description: Filter expression in the expr language. See the filters reference in the documentation.
//	    type: string
//	    x-example: name == "value"
//	responses:
//	  "200":
//	    $ref: "#/responses/URLsResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"

// swagger:operation GET /1.0/provisioning/servers?recursion=1 servers servers_get_recursion
//
//	Get the servers
//
//	Returns a list of servers.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: query
//	    name: cluster
//	    description: Cluster name
//	    type: string
//	    x-example: cluster
//	  - in: query
//	    name: status
//	    description: Status to filter for.
//	    type: string
//	    enum: [unknown, unregistered, deploying, pending, ready, offline]
//	    x-example: ready
//	  - in: query
//	    name: filter
//	    description: Filter expression in the expr language. See the filters reference in the documentation.
//	    type: string
//	    x-example: name == "value"
//	responses:
//	  "200":
//	    $ref: "#/responses/ServersResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serversGet(r *http.Request) response.Response {
	apiFilter, err := api.ServerFilterFromURLValues(r.URL.Query())
	if err != nil {
		return response.SmartError(err)
	}

	filter := provisioning.ServerFilter{
		Cluster:    apiFilter.Cluster,
		Status:     apiFilter.Status,
		Expression: apiFilter.Expression,
	}

	if isRecursionRequest(r) {
		servers, err := s.service.GetAllWithFilter(r.Context(), filter)
		if err != nil {
			return response.SmartError(err)
		}

		viewSecrets := canViewSecrets(s.authorizer, r)

		result := make([]api.Server, 0, len(servers))
		for _, server := range servers {
			apiServer := api.Server{
				ServerPost: api.ServerPost{
					Name:          server.Name,
					ConnectionURL: server.ConnectionURL,
					SystemUUID:    ptr.From(server.SystemUUID),
					MachineID:     ptr.From(server.MachineID),
					ServerPut: api.ServerPut{
						PublicConnectionURL: server.PublicConnectionURL,
						Channel:             server.Channel,
						Description:         server.Description,
						Properties:          server.Properties,
						BMCConfig:           server.BMCConfig,
					},
				},
				Certificate:          ptr.From(server.Certificate),
				Fingerprint:          server.Fingerprint,
				Cluster:              ptr.From(server.Cluster),
				Type:                 server.Type,
				HardwareData:         server.HardwareData,
				OSData:               server.OSData,
				VersionData:          server.VersionData,
				Status:               server.Status,
				StatusDetail:         server.StatusDetail,
				Deployment:           serverDeploymentStatus(server),
				BMCData:              server.BMCData,
				LastUpdated:          server.LastUpdated,
				LastSeen:             server.LastSeen,
				SystemStateIsTrusted: server.OSData.Security.State.SystemStateIsTrusted,
			}

			if !viewSecrets {
				apiServer = apiServer.Redacted()
			}

			result = append(result, apiServer)
		}

		return response.SyncResponse(true, result)
	}

	serverNames, err := s.service.GetAllNamesWithFilter(r.Context(), filter)
	if err != nil {
		return response.SmartError(err)
	}

	result := make([]string, 0, len(serverNames))
	for _, name := range serverNames {
		result = append(result, fmt.Sprintf("/%s/provisioning/servers/%s", api.APIVersion, name))
	}

	return response.SyncResponse(true, result)
}

// swagger:operation POST /1.0/provisioning/servers servers servers_post
//
//	Add a server
//
//	Adds a server to Operations Center.
//
//	With a registration token, the server registers itself. The token
//	authenticates the request, which also needs a TLS client certificate. The
//	request uses only the fields `name`, `connection_url`,
//	`public_connection_url`, `channel`, `system_uuid` and `machine_id`. If a
//	server with the status `unregistered` has the same system UUID or machine
//	ID, Operations Center updates this server. Otherwise it creates a new
//	server. The response contains the client certificate of Operations Center.
//
//	Without a registration token, the request pre-registers a server and needs
//	the regular authentication. The request uses only the fields `name`,
//	`description`, `properties`, `public_connection_url`, `channel` and
//	`bmc_config`. An empty `channel` means the system setting
//	`updates.server_default_channel`. When the server registers, it gets the
//	channel of the token instead. The server gets the status `unregistered`. The
//	response is empty.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: query
//	    name: token
//	    description: Registration token, authenticates the request when set
//	    type: string
//	    format: uuid
//	  - in: body
//	    name: server
//	    description: Server configuration
//	    required: true
//	    schema:
//	      $ref: "#/definitions/ServerPost"
//	responses:
//	  "201":
//	    $ref: "#/responses/ServerRegistrationResultResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serversPost(authorizer *authz.Authorizer) func(r *http.Request) response.Response {
	return func(r *http.Request) response.Response {
		// If we got a server registration token, this is used to authenticate the request.
		if r.URL.Query().Get("token") != "" {
			return s.serversPostWithToken(r)
		}

		// Without registration token, the request requires proper authentication.
		resp := checkPermission(authorizer, r, authz.ObjectTypeServer, authz.EntitlementCanCreate)
		if resp != nil {
			return resp
		}

		return s.serversPostPreRegister(r)
	}
}

func (s *serverHandler) serversPostWithToken(r *http.Request) response.Response {
	// Parse the token.
	tokenParam := r.URL.Query().Get("token")
	token, err := uuid.Parse(tokenParam)
	if err != nil {
		return response.BadRequest(fmt.Errorf("Invalid token: %v", err))
	}

	var server api.ServerPost

	// Decode into the new server.
	err = json.NewDecoder(r.Body).Decode(&server)
	if err != nil {
		return response.BadRequest(fmt.Errorf("Request decoding: %v", err))
	}

	// Ensure presence of client certificate.
	clientCert := clientCertificate(r)
	if clientCert == nil {
		return response.BadRequest(fmt.Errorf("No client certificate provided"))
	}

	// Encode client certificate in pem format
	certificatePEM := certificate.EncodeToPEM(clientCert.Raw)

	var systemUUID *string
	if server.SystemUUID != "" {
		systemUUID = &server.SystemUUID
	}

	var machineID *string
	if server.MachineID != "" {
		machineID = &server.MachineID
	}

	_, err = s.service.Register(r.Context(), token, provisioning.Server{
		Name:                server.Name,
		ConnectionURL:       server.ConnectionURL,
		PublicConnectionURL: server.PublicConnectionURL,
		Certificate:         &certificatePEM,
		Channel:             server.Channel,
		SystemUUID:          systemUUID,
		MachineID:           machineID,
	})
	if err != nil {
		return response.SmartError(err)
	}

	result := api.ServerRegistrationResponse{
		ClientCertificate: s.clientKeypair.Get().Certificate,
	}

	return response.SyncResponseLocation(true, result, "/"+api.APIVersion+"/provisioning/servers/"+server.Name)
}

func (s *serverHandler) serversPostPreRegister(r *http.Request) response.Response {
	var server api.ServerPost

	// Decode into the new server.
	err := json.NewDecoder(r.Body).Decode(&server)
	if err != nil {
		return response.BadRequest(fmt.Errorf("Request decoding: %v", err))
	}

	_, err = s.service.PreRegister(r.Context(), provisioning.Server{
		Name:                server.Name,
		Status:              api.ServerStatusUnregistered,
		StatusDetail:        api.ServerStatusDetailNone,
		Description:         server.Description,
		Properties:          server.Properties,
		PublicConnectionURL: server.PublicConnectionURL,
		Channel:             server.Channel,
		BMCConfig:           server.BMCConfig,
	})
	if err != nil {
		return response.SmartError(err)
	}

	return response.SyncResponseLocation(true, nil, "/"+api.APIVersion+"/provisioning/servers/"+server.Name)
}

// swagger:operation GET /1.0/provisioning/servers/{name} servers server_get
//
//	Get the server
//
//	Gets a specific server.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/ServerResponse"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverGet(r *http.Request) response.Response {
	name := r.PathValue("name")

	server, err := s.service.GetByName(r.Context(), name)
	if err != nil {
		return response.SmartError(err)
	}

	apiServer := api.Server{
		ServerPost: api.ServerPost{
			Name:          server.Name,
			ConnectionURL: server.ConnectionURL,
			SystemUUID:    ptr.From(server.SystemUUID),
			MachineID:     ptr.From(server.MachineID),
			ServerPut: api.ServerPut{
				PublicConnectionURL: server.PublicConnectionURL,
				Channel:             server.Channel,
				Description:         server.Description,
				Properties:          server.Properties,
				BMCConfig:           server.BMCConfig,
			},
		},
		Certificate:          ptr.From(server.Certificate),
		Fingerprint:          server.Fingerprint,
		Cluster:              ptr.From(server.Cluster),
		Type:                 server.Type,
		HardwareData:         server.HardwareData,
		OSData:               server.OSData,
		VersionData:          server.VersionData,
		Status:               server.Status,
		StatusDetail:         server.StatusDetail,
		Deployment:           serverDeploymentStatus(*server),
		BMCData:              server.BMCData,
		LastUpdated:          server.LastUpdated,
		LastSeen:             server.LastSeen,
		SystemStateIsTrusted: server.OSData.Security.State.SystemStateIsTrusted,
	}

	// The ETag of the full server would let a caller test a guess of a secret.
	var etag any = server
	if !canViewSecrets(s.authorizer, r) {
		apiServer = apiServer.Redacted()
		etag = apiServer
	}

	return response.SyncResponseETag(true, apiServer, etag)
}

// swagger:operation PUT /1.0/provisioning/servers/{name} servers server_put
//
//	Update the server
//
//	Updates the server definition. The field `channel` is required. The request
//	fails if it changes the channel of a server in a cluster. Change the channel
//	of the cluster instead.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: body
//	    name: server
//	    description: Server definition
//	    required: true
//	    schema:
//	      $ref: "#/definitions/ServerPut"
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverPut(r *http.Request) response.Response {
	name := r.PathValue("name")

	var server api.ServerPut

	err := json.NewDecoder(r.Body).Decode(&server)
	if err != nil {
		return response.BadRequest(err)
	}

	ctx := r.Context()

	currentServer, err := s.service.GetByName(ctx, name)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to get server %q: %w", name, err))
	}

	// Validate ETag
	err = response.EtagCheck(r, currentServer)
	if err != nil {
		return response.PreconditionFailed(err)
	}

	currentServer.PublicConnectionURL = server.PublicConnectionURL
	currentServer.Description = server.Description
	currentServer.Properties = server.Properties
	currentServer.BMCConfig = server.BMCConfig

	channelChanged := currentServer.Channel != server.Channel
	currentServer.Channel = server.Channel

	err = s.service.Update(ctx, *currentServer, false, channelChanged, true)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed updating server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation PUT /1.0/provisioning/servers/:self servers server_put_self
//
//	Update a server by itself
//
//	A server updates its own record. The server authenticates with the
//	certificate from its registration.
//
//	Through the local Unix socket, the request updates the server record of
//	this Operations Center.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: body
//	    name: server
//	    description: Server definition
//	    required: true
//	    schema:
//	      $ref: "#/definitions/ServerSelfUpdate"
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverPutSelf(r *http.Request) response.Response {
	// Self update through unix socket from IncusOS serving Operations Center.
	if r.RemoteAddr == "@" && r.TLS == nil {
		return s.serverPutSelfUnixSocket(r)
	}

	// Ensure presence of client certificate.
	clientCert := clientCertificate(r)
	if clientCert == nil {
		return response.Forbidden(fmt.Errorf("No client certificate provided"))
	}

	var serverUpdate api.ServerSelfUpdate
	err := json.NewDecoder(r.Body).Decode(&serverUpdate)
	if err != nil {
		return response.BadRequest(err)
	}

	err = s.service.SelfUpdate(r.Context(), provisioning.ServerSelfUpdate{
		ConnectionURL:             serverUpdate.ConnectionURL,
		AuthenticationCertificate: clientCert,
		Cause:                     serverUpdate.Cause,
	})
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed self-updating from server %q: %w", r.RemoteAddr, err))
	}

	return response.EmptySyncResponse
}

func (s *serverHandler) serverPutSelfUnixSocket(r *http.Request) response.Response {
	var serverUpdate api.ServerSelfUpdate
	err := json.NewDecoder(r.Body).Decode(&serverUpdate)
	if err != nil {
		return response.BadRequest(err)
	}

	err = s.service.SelfUpdate(r.Context(), provisioning.ServerSelfUpdate{
		ConnectionURL: serverUpdate.ConnectionURL,
		Cause:         serverUpdate.Cause,
		Self:          true,
	})
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed self-updating own Operations Center over unix socket: %w", err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/servers/:self_register servers server_post_self_register
//
//	Register this Operations Center as a server
//
//	Registers this Operations Center as a server in its own inventory. Only
//	allowed through the local Unix socket.
//
//	---
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverPostSelfRegister(r *http.Request) response.Response {
	// Self update through unix socket from IncusOS serving Operations Center.
	if r.RemoteAddr != "@" || r.TLS != nil {
		return response.Forbidden(fmt.Errorf("Self register is only possible through unix socket"))
	}

	err := s.service.SelfRegisterOperationsCenter(r.Context())
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed self-updating from server %q: %w", r.RemoteAddr, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation DELETE /1.0/provisioning/servers/{name} servers server_delete
//
//	Delete the server
//
//	Removes the server.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverDelete(r *http.Request) response.Response {
	name := r.PathValue("name")

	err := s.service.DeleteByName(r.Context(), name)
	if err != nil {
		return response.SmartError(err)
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/servers/{name} servers server_post
//
//	Rename the server
//
//	Renames the server.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: body
//	    name: server
//	    description: New name of the server. Only the field `name` is used.
//	    required: true
//	    schema:
//	      $ref: "#/definitions/Server"
//	responses:
//	  "201":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverPost(r *http.Request) response.Response {
	name := r.PathValue("name")

	var server api.Server

	err := json.NewDecoder(r.Body).Decode(&server)
	if err != nil {
		return response.BadRequest(err)
	}

	err = transaction.Do(r.Context(), func(ctx context.Context) error {
		currentServer, err := s.service.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q: %w", name, err)
		}

		// Validate ETag
		err = response.EtagCheck(r, currentServer)
		if err != nil {
			return err
		}

		err = s.service.Rename(ctx, name, server.Name)
		if err != nil {
			return fmt.Errorf("Failed renaming server %q: %w", name, err)
		}

		return nil
	})
	if err != nil {
		return response.SmartError(err)
	}

	return response.SyncResponseLocation(true, nil, "/"+api.APIVersion+"/provisioning/servers/"+server.Name)
}

// swagger:operation POST /1.0/provisioning/servers/{name}/:resync servers server_resync_post
//
//	Resync the server
//
//	Reads the current state of the server from Hypervisor OS and updates the
//	server record.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverResyncPost(r *http.Request) response.Response {
	name := r.PathValue("name")

	err := s.service.ResyncByName(r.Context(), "", domain.LifecycleEvent{
		ResourceType: domain.ResourceTypeServer,
		Operation:    domain.LifecycleOperationUpdate,
		Source: domain.LifecycleSource{
			Name: name,
		},
	})
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to resync server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/servers/{name}/bmc/:refresh servers_bmc server_bmc_refresh_post
//
//	Refresh the BMC data
//
//	Triggers a refresh of the server's BMC data.
//
//	---
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverBMCRefreshPost(r *http.Request) response.Response {
	name := r.PathValue("name")

	err := s.service.BMCRefreshByName(r.Context(), name)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to refresh BMC data for server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/servers/{name}/bmc/:server-power-on servers_bmc server_bmc_server_power_on_post
//
//	Power on server via BMC
//
//	Triggers a server power on via BMC.
//
//	---
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: query
//	    name: force
//	    description: |-
//	      If true, use the Redfish reset type ForceOn instead of On.
//	      Defaults to false.
//	    type: boolean
//	    x-example: true
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverBMCServerPowerOnPost(r *http.Request) response.Response {
	name := r.PathValue("name")
	force, _ := strconv.ParseBool(r.URL.Query().Get("force"))

	err := s.service.BMCServerPowerOnByName(r.Context(), name, force)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to power on server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/servers/{name}/bmc/:server-power-off servers_bmc server_bmc_server_power_off_post
//
//	Power off server via BMC
//
//	Triggers a server power off via BMC.
//
//	---
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: query
//	    name: force
//	    description: |-
//	      If true, turn the power off at once instead of a graceful
//	      shutdown.
//	      Defaults to false.
//	    type: boolean
//	    x-example: true
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverBMCServerPowerOffPost(r *http.Request) response.Response {
	name := r.PathValue("name")
	force, _ := strconv.ParseBool(r.URL.Query().Get("force"))

	err := s.service.BMCServerPowerOffByName(r.Context(), name, force)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to power off server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/servers/{name}/bmc/:server-restart servers_bmc server_bmc_server_restart_post
//
//	Restart server via BMC
//
//	Triggers a server restart via BMC.
//
//	---
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: query
//	    name: force
//	    description: |-
//	      If true, reset the server at once instead of a graceful restart.
//	      Defaults to false.
//	    type: boolean
//	    x-example: true
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverBMCServerRestartPost(r *http.Request) response.Response {
	name := r.PathValue("name")
	force, _ := strconv.ParseBool(r.URL.Query().Get("force"))

	err := s.service.BMCServerRestartByName(r.Context(), name, force)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to restart server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/servers/{name}/bmc/:server-locate servers_bmc server_bmc_server_locate_post
//
//	Set the state of the location indicator LED via BMC
//
//	Turns the location indicator LED of the server on or off via BMC.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: body
//	    name: locationIndicator
//	    description: Desired state of the location indicator LED
//	    required: true
//	    schema:
//	      $ref: "#/definitions/ServerBMCLocatePost"
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverBMCServerLocatePost(r *http.Request) response.Response {
	name := r.PathValue("name")

	var req api.ServerBMCLocatePost

	err := json.NewDecoder(r.Body).Decode(&req)
	if err != nil {
		return response.BadRequest(fmt.Errorf("Request decoding: %v", err))
	}

	err = s.service.BMCServerSetLocationIndicatorByName(r.Context(), name, req.Active)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to set location indicator LED of server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/servers/{name}/bmc/:apply-bios-attributes servers_bmc server_bmc_apply_bios_attributes_post
//
//	Apply BIOS attributes via BMC
//
//	Applies the given BIOS attributes to the server via BMC. The settings are
//	applied on the next reset of the server.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: body
//	    name: attributes
//	    description: BIOS attributes to apply
//	    required: true
//	    schema:
//	      $ref: "#/definitions/ServerBMCApplyBIOSAttributesPost"
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverBMCApplyBIOSAttributesPost(r *http.Request) response.Response {
	name := r.PathValue("name")

	var req api.ServerBMCApplyBIOSAttributesPost

	err := json.NewDecoder(r.Body).Decode(&req)
	if err != nil {
		return response.BadRequest(fmt.Errorf("Request decoding: %v", err))
	}

	err = s.service.ApplyBIOSAttributesByName(r.Context(), name, req.Attributes)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to apply BIOS attributes for server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation GET /1.0/provisioning/servers/{name}/bios-profile servers server_bios_profile_get
//
//	Get the BIOS profiles resolved for the server
//
//	Returns the BIOS attributes and the secure boot configuration, that are
//	applied to the server before Hypervisor OS is installed on it. They are
//	accumulated from all the BIOS profiles matching the data reported by the BMC
//	of the server, processed by priority ascending.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: query
//	    name: validate
//	    description: |-
//	      Validate the resolved attributes against the BIOS attribute registry
//	      published by the BMC of the server.
//	    type: boolean
//	    x-example: true
//	responses:
//	  "200":
//	    $ref: "#/responses/BIOSProfileResolutionResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverBIOSProfileGet(r *http.Request) response.Response {
	name := r.PathValue("name")

	validate, err := strconv.ParseBool(r.FormValue("validate"))
	if err != nil {
		validate = false
	}

	var resolution *provisioning.BIOSProfileResolution

	if validate {
		resolution, err = s.service.ValidateBIOSProfileByName(r.Context(), name)
	} else {
		resolution, err = s.service.BIOSProfileByName(r.Context(), name)
	}

	if err != nil {
		return response.SmartError(err)
	}

	if resolution == nil {
		return response.NotFound(fmt.Errorf("No BIOS profile matches server %q", name))
	}

	return response.SyncResponse(true, api.BIOSProfileResolution{
		Profiles:           resolution.Profiles,
		Attributes:         resolution.Attributes,
		DeferredAttributes: resolution.DeferredAttributes,
		SecureBoot:         resolution.SecureBoot,
		Deployment:         resolution.Deployment,
	})
}

// swagger:operation GET /1.0/provisioning/servers/{name}/bmc/bios-attributes servers_bmc server_bmc_bios_attributes_get
//
//	Get the BIOS attributes known to the BMC
//
//	Returns the BIOS attributes declared by the server's BMC, along with their
//	type and current value.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/ServerBMCBIOSAttributesResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverBMCBIOSAttributesGet(r *http.Request) response.Response {
	name := r.PathValue("name")

	attributes, err := s.service.BMCBIOSAttributesByName(r.Context(), name)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to get BIOS attributes of server %q: %w", name, err))
	}

	return response.SyncResponse(true, attributes)
}

// swagger:operation GET /1.0/provisioning/servers/{name}/bmc/bios-attributes/{attributeName} servers_bmc server_bmc_bios_attribute_get
//
//	Get a BIOS attribute
//
//	Returns the current value of the given BIOS attribute together with its
//	type.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: path
//	    name: attributeName
//	    description: Name of the BIOS attribute
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/ServerBMCBIOSAttributeResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverBMCBIOSAttributeGet(r *http.Request) response.Response {
	name := r.PathValue("name")
	attributeName := r.PathValue("attributeName")

	values, err := s.service.BMCBIOSAttributeByName(r.Context(), name, attributeName)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to get BIOS attribute %q of server %q: %w", attributeName, name, err))
	}

	return response.SyncResponse(true, values)
}

// swagger:operation POST /1.0/provisioning/servers/{name}/bmc/:apply-secure-boot-certificates servers_bmc server_bmc_apply_secure_boot_certificates_post
//
//	Apply the secure boot certificates via BMC
//
//	Wipes the KEK, DB and DBX secure boot databases of the server and
//	reinitializes them with the secure boot certificates of Hypervisor OS.
//
//	The server has to be powered off and its BIOS has to allow the secure boot
//	databases to be modified. The enrolled certificates only take effect once
//	the server is powered on again.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverBMCApplySecureBootCertificatesPost(r *http.Request) response.Response {
	name := r.PathValue("name")

	err := s.service.BMCApplySecureBootCertificatesByName(r.Context(), name)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to apply secure boot certificates for server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/servers/{name}/bmc/:reset-secure-boot-keys servers_bmc server_bmc_reset_secure_boot_keys_post
//
//	Reset the secure boot keys via BMC
//
//	Clears the UEFI secure boot key databases of the server, which puts it into
//	the secure boot setup mode, where the key databases can be written without
//	the firmware checking the updates. It is what the secure boot enrollment
//	media of the automated deployment needs.
//
//	The server has to be powered off. The cleared key databases only take effect
//	once the server is powered on again. A server, that is in setup mode already,
//	is left untouched.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverBMCResetSecureBootKeysPost(r *http.Request) response.Response {
	name := r.PathValue("name")

	err := s.service.BMCResetSecureBootKeysByName(r.Context(), name)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to reset the secure boot keys of server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation GET /1.0/provisioning/servers/{name}/bmc/logs servers_bmc server_bmc_logs_get
//
//	Get the available BMC log sources
//
//	Returns the list of log sources available via the server's BMC.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/ServerBMCLogSourcesResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverBMCLogSourcesGet(r *http.Request) response.Response {
	name := r.PathValue("name")

	logSources, err := s.service.BMCLogSourcesByName(r.Context(), name)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to get BMC log sources of server %q: %w", name, err))
	}

	return response.SyncResponse(true, logSources)
}

// swagger:operation GET /1.0/provisioning/servers/{name}/bmc/logs/{logSource} servers_bmc server_bmc_log_entries_get
//
//	Get the BMC log entries of a log source
//
//	Returns the log entries of the given log source available via the server's
//	BMC. The log source has the structure `service/logService`, e.g.
//	`chassis/Logs`.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: path
//	    name: logSource
//	    description: Name of the BMC log source
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/ServerBMCLogEventsResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverBMCLogEntriesGet(r *http.Request) response.Response {
	name := r.PathValue("name")
	logSource := r.PathValue("logSource")

	logEntries, err := s.service.BMCLogEntriesByNameAndLogSource(r.Context(), name, logSource)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to get BMC log entries of server %q for log source %q: %w", name, logSource, err))
	}

	return response.SyncResponse(true, logEntries)
}

// swagger:operation POST /1.0/provisioning/servers/{name}/bmc/:dump servers_bmc server_bmc_dump_post
//
//	Trigger a dump of the BMC API responses
//
//	Returns the raw responses of a curated set of BMC API (e.g. Redfish) endpoints,
//	keyed by the endpoint name or path they were retrieved from. The dump is best
//	effort: a failing endpoint is recorded with its error instead of stopping
//	the dump.
//
//	---
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: query
//	    name: endpoint
//	    type: array
//	    collectionFormat: multi
//	    items:
//	      type: string
//	    description: |-
//	      Additional BMC API endpoint names or paths to dump alongside the
//	      predefined set. May be given multiple times.
//	  - in: query
//	    name: skip-predefined
//	    description: |-
//	      Boolean indicating, if the predefined endpoint set should be skipped
//	      entirely, so that only the endpoints given via `endpoint` are dumped.
//	      Defaults to false.
//	    type: boolean
//	    x-example: true
//	  - in: query
//	    name: trace
//	    description: |-
//	      Boolean indicating, if the BMC dump should include additional trace
//	      information (e.g. HTTP headers) for each endpoint.
//	      The trace information is opaque and for human inspection only.
//	      Defaults to false.
//	    type: boolean
//	    x-example: true
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/ServerBMCDumpResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverBMCDumpPost(r *http.Request) response.Response {
	name := r.PathValue("name")
	trace, _ := strconv.ParseBool(r.URL.Query().Get("trace"))
	skipPredefined, _ := strconv.ParseBool(r.URL.Query().Get("skip-predefined"))

	var additionalEndpoints []string

	for _, endpoint := range r.URL.Query()["endpoint"] {
		endpoint = strings.TrimSpace(endpoint)
		if endpoint == "" {
			continue
		}

		additionalEndpoints = append(additionalEndpoints, endpoint)
	}

	dump, err := s.service.BMCDumpByName(r.Context(), name, additionalEndpoints, skipPredefined, trace)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to get BMC dump of server %q: %w", name, err))
	}

	return response.SyncResponse(true, dump)
}

func serverDeploymentStatus(server provisioning.Server) *api.ServerDeploymentStatus {
	if server.StatusInternal.Deployment == nil {
		return nil
	}

	return server.StatusInternal.Deployment.ToAPI()
}

// swagger:operation POST /1.0/provisioning/servers/{name}/:deploy servers server_deploy_post
//
//	Deploy Hypervisor OS on a server
//
//	Triggers the automated deployment of Hypervisor OS on a pre-registered
//	server: the BIOS is configured from the BIOS profiles matching the server,
//	the secure boot certificates of Hypervisor OS are enrolled, the installation
//	media generated from the given token seed is attached and booted, and the
//	server is watched until it has registered itself with Operations Center.
//
//	The enrollment of the secure boot certificates is skipped, if the request
//	sets `skip_secure_boot_certificates`, which is what a BMC, that does not
//	support the modification of the UEFI key databases through its Redfish API,
//	requires. The certificates are then expected to have been enrolled by an
//	operator before the deployment is triggered.
//
//	A request, that provides `bios_profiles`, has the BIOS configured from the
//	provided profiles matching the server, the BIOS profiles of Operations
//	Center are not consulted. The profiles are used for this deployment only.
//
//	The progress of the deployment is reported through the server status and, in
//	more detail, through the `deployment` field of the server.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: body
//	    name: deployment
//	    description: Deployment request
//	    required: true
//	    schema:
//	      $ref: "#/definitions/ServerDeploymentPost"
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverDeployPost(r *http.Request) response.Response {
	name := r.PathValue("name")

	var deployment api.ServerDeploymentPost

	err := json.NewDecoder(r.Body).Decode(&deployment)
	if err != nil {
		return response.BadRequest(fmt.Errorf("Request decoding: %v", err))
	}

	request, err := provisioning.NewServerDeploymentRequest(deployment)
	if err != nil {
		return response.SmartError(err)
	}

	err = s.service.DeployByName(r.Context(), name, request)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to deploy server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/servers/{name}/:cancel-deploy servers server_cancel_deploy_post
//
//	Cancel the deployment of a server
//
//	Asks the deployment in progress for the server to stop. By default the
//	installation media is ejected and the server is powered off, which
//	`skip_cleanup` turns off.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: body
//	    name: cancel
//	    description: Cancellation options
//	    required: false
//	    schema:
//	      $ref: "#/definitions/ServerDeploymentCancelPost"
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverCancelDeployPost(r *http.Request) response.Response {
	name := r.PathValue("name")

	var cancel api.ServerDeploymentCancelPost

	// An empty body is accepted, so a client, that does not care about the
	// options, can keep posting nothing at all.
	err := json.NewDecoder(r.Body).Decode(&cancel)
	if err != nil && !errors.Is(err, io.EOF) {
		return response.BadRequest(fmt.Errorf("Request decoding: %v", err))
	}

	err = s.service.CancelDeploymentByName(r.Context(), name, cancel.SkipCleanup)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to cancel the deployment of server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/servers/{name}/bmc/:attach-media servers_bmc server_bmc_attach_media_post
//
//	Attach installation media to a server via BMC
//
//	Attaches installation media, generated from a public token seed, to a virtual
//	media device of the server. The BMC streams the generated image directly from
//	Operations Center, so the referenced token seed must be public.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: body
//	    name: media
//	    description: Installation media to attach
//	    required: true
//	    schema:
//	      $ref: "#/definitions/ServerBMCAttachMedia"
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverBMCAttachMediaPost(r *http.Request) response.Response {
	name := r.PathValue("name")

	var media api.ServerBMCAttachMedia

	err := json.NewDecoder(r.Body).Decode(&media)
	if err != nil {
		return response.BadRequest(fmt.Errorf("Request decoding: %v", err))
	}

	err = s.service.BMCAttachMediaByName(r.Context(), name, media)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to attach media to server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/servers/{name}/bmc/:detach-media servers_bmc server_bmc_detach_media_post
//
//	Detach installation media from a server via BMC
//
//	Detaches (ejects) the installation media currently attached to the given
//	virtual media device of the server.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: body
//	    name: media
//	    description: Installation media to detach
//	    required: true
//	    schema:
//	      $ref: "#/definitions/ServerBMCDetachMedia"
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverBMCDetachMediaPost(r *http.Request) response.Response {
	name := r.PathValue("name")

	var media api.ServerBMCDetachMedia

	err := json.NewDecoder(r.Body).Decode(&media)
	if err != nil {
		return response.BadRequest(fmt.Errorf("Request decoding: %v", err))
	}

	err = s.service.BMCDetachMediaByName(r.Context(), name, media.VirtualMediaID)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to detach media from server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation GET /1.0/provisioning/servers/{name}/changelog servers server_changelog_get
//
//	Get the server's changelog
//
//	Gets the changelog between the update that is installed on the server and
//	the most recent update in its channel.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/UpdateChangelogResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverChangelogGet(r *http.Request) response.Response {
	name := r.PathValue("name")

	changelog, err := s.service.GetChangelogByName(r.Context(), name)
	if err != nil {
		return response.SmartError(err)
	}

	return response.SyncResponse(
		true,
		changelog,
	)
}

func (s *serverHandler) serverOSProxy(r *http.Request) response.Response {
	name := r.PathValue("name")

	server, err := s.service.GetByName(r.Context(), name)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to get server %q: %w", name, err))
	}

	connectionURL, err := url.Parse(server.GetConnectionURL())
	if err != nil {
		return response.SmartError(fmt.Errorf("Invalid connection URL %q for server: %q: %w", server.GetConnectionURL(), name, err))
	}

	clientKeypair := s.clientKeypair.Get()

	tlsConfig, err := localtls.GetTLSConfigMem(clientKeypair.Certificate, clientKeypair.Key, s.clientCA, server.GetCertificate(), false)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to get TLS config for %q: %w", name, err))
	}

	// If we don't have a certificate, the certificate is from a trusted root.
	// Ensure the server name to match in this case.
	if server.GetCertificate() == "" {
		tlsConfig.ServerName = connectionURL.Hostname()
	}

	// Prepare the proxy.
	transport := &http.Transport{
		TLSClientConfig: tlsConfig,

		// Bypass system proxy for communication to IncusOS servers.
		Proxy: func(r *http.Request) (*url.URL, error) {
			return nil, nil
		},
	}

	proxy := newSanitizingProxy(transport, "https", connectionURL.Host)

	// Allow IncusOS to adjust the returned paths to the prefix used by the proxy.
	prefix := path.Join(s.preNamePrefix, name)
	r.Header.Add("X-IncusOS-Proxy", prefix)

	// Handle the request.
	return response.ManualResponse(func(w http.ResponseWriter) error {
		http.StripPrefix(prefix, proxy).ServeHTTP(w, r)

		return nil
	})
}

// swagger:operation POST /1.0/provisioning/servers/{name}/system/:evacuate servers_system server_system_evacuate_post
//
//	Evacuate server
//
//	Triggers an evacuate operation on the server.
//
//	---
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: query
//	    name: force
//	    description: |-
//	      If true, run even if a cluster-wide update or reboot is in
//	      progress.
//	      Defaults to false.
//	    type: boolean
//	    x-example: true
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverSystemEvacuatePost(r *http.Request) response.Response {
	name := r.PathValue("name")
	force, _ := strconv.ParseBool(r.URL.Query().Get("force"))

	err := s.service.EvacuateSystemByName(r.Context(), name, false, force)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to evacuate server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/servers/{name}/system/:factory-reset servers_system server_system_factory_reset_post
//
//	Factory reset server
//
//	Triggers a factory reset operation on the server.
//
//	---
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: query
//	    name: token
//	    description: |-
//	      UUID of the provisioning token that the server uses to register again
//	      after the reset. Without it, Operations Center creates a new token.
//	    type: string
//	    x-example: f1710b8e-cd77-4336-897a-96ff0e0ed529
//	  - in: query
//	    name: tokenSeedName
//	    description: |-
//	      Token seed of the token, which provides the configuration for the new
//	      registration. Requires `token`.
//	    type: string
//	    x-example: token-seed-name
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverSystemFactoryResetPost(r *http.Request) response.Response {
	name := r.PathValue("name")

	var tokenID *uuid.UUID
	var tokenSeedName *string

	if r.URL.Query().Get("tokenSeedName") != "" {
		tokenSeedName = new(r.URL.Query().Get("tokenSeedName"))
	}

	if r.URL.Query().Get("token") != "" {
		token, err := uuid.Parse(r.URL.Query().Get("token"))
		if err != nil {
			return response.BadRequest(fmt.Errorf("Token is not valid: %w", err))
		}

		tokenID = &token
	}

	err := s.service.FactoryResetByName(r.Context(), name, tokenID, tokenSeedName, false)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to factory reset server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/servers/{name}/system/:poweroff servers_system server_system_poweroff_post
//
//	Power off the server
//
//	Powers off the server.
//
//	---
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: query
//	    name: force
//	    description: |-
//	      If true, run even if a cluster-wide update or reboot is in
//	      progress, or a member of the Operations Center cluster is offline.
//	      Defaults to false.
//	    type: boolean
//	    x-example: true
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverSystemPoweroffPost(r *http.Request) response.Response {
	name := r.PathValue("name")
	force, _ := strconv.ParseBool(r.URL.Query().Get("force"))

	err := s.service.PoweroffSystemByName(r.Context(), name, force)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to poweroff server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/servers/{name}/system/:reboot servers_system server_system_reboot_post
//
//	Reboot server
//
//	Triggers a reboot operation on the server.
//
//	---
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: query
//	    name: force
//	    description: |-
//	      If true, run even if a cluster-wide update or reboot is in
//	      progress, or a member of the Operations Center cluster is offline.
//	      Defaults to false.
//	    type: boolean
//	    x-example: true
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverSystemRebootPost(r *http.Request) response.Response {
	name := r.PathValue("name")
	force, _ := strconv.ParseBool(r.URL.Query().Get("force"))

	err := s.service.RebootSystemByName(r.Context(), name, force)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to reboot server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/servers/{name}/system/:restore servers_system server_system_restore_post
//
//	Restore server
//
//	Triggers a restore operation on the server.
//
//	---
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: query
//	    name: force
//	    description: |-
//	      If true, run even if a cluster-wide update or reboot is in
//	      progress.
//	      Defaults to false.
//	    type: boolean
//	    x-example: true
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverSystemRestorePost(r *http.Request) response.Response {
	name := r.PathValue("name")
	force, _ := strconv.ParseBool(r.URL.Query().Get("force"))

	err := s.service.RestoreSystemByName(r.Context(), name, false, force, false)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to restore server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/servers/{name}/system/:update servers_system server_system_update_post
//
//	Update server
//
//	Updates the operating system and the installed applications. Set `os_only`
//	to update only the operating system. Set `applications` to update only
//	these applications.
//
//	---
//	consumes:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: body
//	    name: server_update_post
//	    description: Update request
//	    required: true
//	    schema:
//	      $ref: "#/definitions/ServerUpdatePost"
//	  - in: query
//	    name: force
//	    description: |-
//	      If true, run even if a cluster-wide update or reboot is in progress.
//	      Defaults to false.
//	    type: boolean
//	    x-example: true
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverSystemUpdatePost(r *http.Request) response.Response {
	name := r.PathValue("name")
	force, _ := strconv.ParseBool(r.URL.Query().Get("force"))

	var updateRequest api.ServerUpdatePost

	err := json.NewDecoder(r.Body).Decode(&updateRequest)
	if err != nil {
		return response.BadRequest(fmt.Errorf("Request decoding: %v", err))
	}

	err = s.service.UpdateSystemByName(r.Context(), name, updateRequest, force)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to update server %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation GET /1.0/provisioning/servers/{name}/system/network servers_system server_system_network_get
//
//	Get server network configuration
//
//	Gets the network configuration of a specific server.
//
//	For a caller that cannot change servers, the response contains
//	`[REDACTED]` instead of the WireGuard keys, the proxy passwords and the
//	Wake-on-LAN passwords.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/ServerSystemNetworkResponse"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverSystemNetworkGet(r *http.Request) response.Response {
	name := r.PathValue("name")

	server, err := s.service.GetByName(r.Context(), name)
	if err != nil {
		return response.SmartError(err)
	}

	// The ETag of the full network would let a caller test a guess of a secret.
	network := server.OSData.Network
	if !canViewSecrets(s.authorizer, r) {
		network = api.RedactedSystemNetwork(network)
	}

	// The state changes on its own, only the configuration can be updated.
	return response.SyncResponseETag(true, network, network.Config)
}

// swagger:operation PUT /1.0/provisioning/servers/{name}/system/network servers_system server_system_network_put
//
//	Update server network configuration
//
//	Updates the network configuration of a specific server.
//
//	Operations Center rejects a request that contains `[REDACTED]` as a
//	WireGuard key, a proxy password or a Wake-on-LAN password.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: body
//	    name: server network configuration
//	    description: Server network configuration
//	    required: true
//	    schema:
//	      $ref: "#/definitions/IncusOsdAPISystemNetwork"
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverSystemNetworkPut(r *http.Request) response.Response {
	name := r.PathValue("name")

	var systemNetwork api.ServerSystemNetwork

	err := json.NewDecoder(r.Body).Decode(&systemNetwork)
	if err != nil {
		return response.BadRequest(err)
	}

	err = api.ValidateSystemNetworkNotRedacted(systemNetwork)
	if err != nil {
		return response.BadRequest(err)
	}

	currentServer, err := s.service.GetByName(r.Context(), name)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to get server %q: %w", name, err))
	}

	// Validate ETag
	err = response.EtagCheck(r, currentServer.OSData.Network.Config)
	if err != nil {
		return response.PreconditionFailed(err)
	}

	err = s.service.UpdateSystemNetwork(r.Context(), name, systemNetwork)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to update server network configuration for %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation GET /1.0/provisioning/servers/{name}/system/storage servers_system server_system_storage_get
//
//	Get server storage configuration
//
//	Gets the storage configuration of a specific server.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/ServerSystemStorageResponse"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverSystemStorageGet(r *http.Request) response.Response {
	name := r.PathValue("name")

	server, err := s.service.GetByName(r.Context(), name)
	if err != nil {
		return response.SmartError(err)
	}

	return response.SyncResponseETag(
		true,
		server.OSData.Storage,
		storageETag(server.OSData.Storage),
	)
}

// storageETag returns the part of the storage that can be updated. The state and
// the read-only fields of the pools change on their own.
func storageETag(storage api.ServerSystemStorage) incusosapi.SystemStorageConfig {
	config := storage.Config

	config.Pools = make([]incusosapi.SystemStoragePool, 0, len(storage.Config.Pools))
	for _, pool := range storage.Config.Pools {
		config.Pools = append(config.Pools, incusosapi.SystemStoragePool{
			Name:               pool.Name,
			Type:               pool.Type,
			AllowMixedDevSizes: pool.AllowMixedDevSizes,
			Alignment:          pool.Alignment,
			Devices:            pool.Devices,
			Cache:              pool.Cache,
			Log:                pool.Log,
			Special:            pool.Special,
		})
	}

	// Hypervisor OS returns the pools in random order.
	slices.SortFunc(config.Pools, func(a, b incusosapi.SystemStoragePool) int {
		return strings.Compare(a.Name, b.Name)
	})

	return config
}

// swagger:operation PUT /1.0/provisioning/servers/{name}/system/storage servers_system server_system_storage_put
//
//	Update server storage configuration
//
//	Updates the storage configuration of a specific server.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: body
//	    name: server storage configuration
//	    description: Server storage configuration
//	    required: true
//	    schema:
//	      $ref: "#/definitions/SystemStorage"
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *serverHandler) serverSystemStoragePut(r *http.Request) response.Response {
	name := r.PathValue("name")

	var systemStorage api.ServerSystemStorage

	err := json.NewDecoder(r.Body).Decode(&systemStorage)
	if err != nil {
		return response.BadRequest(err)
	}

	currentServer, err := s.service.GetByName(r.Context(), name)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to get server %q: %w", name, err))
	}

	// Validate ETag
	err = response.EtagCheck(r, storageETag(currentServer.OSData.Storage))
	if err != nil {
		return response.PreconditionFailed(err)
	}

	err = s.service.UpdateSystemStorage(r.Context(), name, systemStorage)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to update server storage configuration for %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation GET /1.0/provisioning/servers/{name}/system/update servers_system server_system_update_get
//
//	Get server update configuration
//
//	Gets the update configuration and state from a specific server. The request
//	fails if Operations Center cannot connect to the server.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/ServerSystemUpdateResponse"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
//	  "503":
//	    $ref: "#/responses/ServiceUnavailable"
func (s *serverHandler) serverSystemUpdateGet(r *http.Request) response.Response {
	name := r.PathValue("name")

	systemUpdate, err := s.service.GetSystemUpdate(r.Context(), name)
	if err != nil {
		return response.SmartError(err)
	}

	// The state changes on its own, only the configuration can be updated.
	return response.SyncResponseETag(
		true,
		systemUpdate,
		systemUpdate.Config,
	)
}

// swagger:operation PUT /1.0/provisioning/servers/{name}/system/update servers_system server_system_update_put
//
//	Update server update configuration
//
//	Sets the update channel of a specific server. The request fails if
//	`config.channel` is empty, if the channel does not exist or if Operations
//	Center cannot connect to the server.
//
//	Only `config.channel` can be changed. Operations Center sets
//	`config.auto_reboot` to `false` and `config.check_frequency` to `never`. It
//	sets the other fields of `config` to their empty value and ignores `state`.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the server
//	    type: string
//	    required: true
//	  - in: body
//	    name: server update configuration
//	    description: Server update configuration
//	    required: true
//	    schema:
//	      $ref: "#/definitions/SystemUpdate"
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
//	  "503":
//	    $ref: "#/responses/ServiceUnavailable"
func (s *serverHandler) serverSystemUpdatePut(r *http.Request) response.Response {
	name := r.PathValue("name")

	var systemUpdate api.ServerSystemUpdate

	err := json.NewDecoder(r.Body).Decode(&systemUpdate)
	if err != nil {
		return response.BadRequest(err)
	}

	// Reading the current configuration needs a request to the server, so skip it without a precondition.
	if r.Header.Get("If-Match") != "" {
		currentSystemUpdate, err := s.service.GetSystemUpdate(r.Context(), name)
		if err != nil {
			return response.SmartError(fmt.Errorf("Failed to get server update configuration for %q: %w", name, err))
		}

		// Validate ETag
		err = response.EtagCheck(r, currentSystemUpdate.Config)
		if err != nil {
			return response.PreconditionFailed(err)
		}
	}

	err = s.service.UpdateSystemUpdate(r.Context(), name, systemUpdate)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to update server update configuration for %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// clientCertificate returns the certificate of the client, either forwarded from a cluster member or directly from the request TLS certificates.
func clientCertificate(r *http.Request) *x509.Certificate {
	cert, ok := r.Context().Value(authn.CtxForwardedCertificate).(*x509.Certificate)
	if ok {
		return cert
	}

	// A forwarded request without certificate is not authenticated by the one of the forwarding member.
	_, forwarded := r.Context().Value(authn.CtxForwardedAddress).(string)
	if forwarded || r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		return nil
	}

	return r.TLS.PeerCertificates[0]
}

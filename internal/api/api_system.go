package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/internal/system"
	"github.com/FuturFusion/operations-center/internal/util/response"
	apisystem "github.com/FuturFusion/operations-center/shared/api/system"
)

type systemHandler struct {
	service       system.SystemService
	leaderContext func(ctx context.Context) (context.Context, context.CancelFunc, bool)
}

func registerSystemHandler(router Router, authorizer *authz.Authorizer, service system.SystemService, leaderContext func(ctx context.Context) (context.Context, context.CancelFunc, bool)) {
	handler := &systemHandler{
		service:       service,
		leaderContext: leaderContext,
	}

	router.HandleFunc("GET /certificate", response.With(handler.certificateGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)))
	router.HandleFunc("POST /certificate", response.With(handler.certificatePost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)))
	router.HandleFunc("POST /certificate/:renew", response.With(handler.certificateRenewPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)))
	router.HandleFunc("GET /network", response.With(handler.networkGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)))
	router.HandleFunc("PUT /network", response.With(handler.networkPut, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)))
	router.HandleFunc("GET /security", response.With(handler.securityGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)))
	router.HandleFunc("PUT /security", response.With(handler.securityPut, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)))
	router.HandleFunc("GET /settings", response.With(handler.settingsGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)))
	router.HandleFunc("PUT /settings", response.With(handler.settingsPut, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)))
	router.HandleFunc("GET /updates", response.With(handler.updatesGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)))
	router.HandleFunc("PUT /updates", response.With(handler.updatesPut, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)))
	router.HandleFunc("GET /cluster", response.With(handler.clusterGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)))
	router.HandleFunc("PUT /cluster", response.With(handler.clusterPut, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)))
	router.HandleFunc("POST /:clean-cache", response.With(handler.cleanCachePost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)))
	router.HandleFunc("POST /:backup", response.With(handler.backupPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)))
	router.HandleFunc("POST /:restore", response.With(handler.restorePost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)))
}

// swagger:operation GET /1.0/system/certificate system system_certificate_get
//
//	Get the system's certificate
//
//	Get the system's certificate. The corresponding private key is never returned.
//
//	---
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/SystemCertificateResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *systemHandler) certificateGet(r *http.Request) response.Response {
	certificate, err := s.service.GetCertificate(r.Context())
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to get system certificate: %w", err))
	}

	return response.SyncResponse(true, certificate)
}

// swagger:operation POST /1.0/system/certificate system system_certificate_post
//
//	Update the system's certificate and key
//
//	Update the system's certificate and key.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: body
//	    name: system_certificate_post
//	    description: System certificate definition
//	    required: true
//	    schema:
//	      $ref: "#/definitions/CertificatePost"
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *systemHandler) certificatePost(r *http.Request) response.Response {
	var request apisystem.CertificatePost

	err := json.NewDecoder(r.Body).Decode(&request)
	if err != nil {
		return response.BadRequest(err)
	}

	err = s.service.UpdateCertificate(r.Context(), request.Certificate, request.Key)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to update system certificate: %w", err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/system/certificate/:renew system system_certificate_renew_post
//
//	Renew the system's ACME certificate
//
//	Renew the system's ACME certificate.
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
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *systemHandler) certificateRenewPost(r *http.Request) response.Response {
	// The renewal ends with the leadership term of this member, a new leader waits for it.
	ctx, done, ok := s.leaderContext(r.Context())
	if !ok {
		return response.SmartError(domain.NewErrorf(domain.ErrUnavailable, "", "The certificate renewal is not available on this member right now").
			WithHintf("Retry the request."))
	}

	defer done()

	_, err := s.service.TriggerCertificateRenew(ctx, true)

	// The push to the servers only logs failures. So the renewal can return without error after the term ended.
	if ctx.Err() != nil && r.Context().Err() == nil && (err == nil || errors.Is(err, context.Canceled)) {
		return response.SmartError(domain.NewErrorf(domain.ErrUnavailable, "", "The certificate renewal was interrupted by a leadership change").
			WithHintf("Retry the request.").
			WithCause(err))
	}

	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to renew system certificate: %w", err))
	}

	return response.EmptySyncResponse
}

// swagger:operation GET /1.0/system/network system system_network_get
//
//	Get the system's network configuration
//
//	Get the system's network configuration.
//
//	---
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/SystemNetworkResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *systemHandler) networkGet(r *http.Request) response.Response {
	networkConfig := s.service.GetNetworkConfig(r.Context())

	// The ETag covers the part shared by the cluster members.
	return response.SyncResponseETag(true, networkConfig, config.GetNetwork())
}

// swagger:operation PUT /1.0/system/network system system_network_put
//
//	Update the system's network configuration
//
//	Update the system's network configuration.
//
//	Replaces the whole section. A field that is missing in the request is set to
//	its empty value.
//
//	The request fails if `address` is empty while `rest_server_address` is set or
//	Operations Center is clustered. In a cluster, the request must contain the
//	current `cluster_address`. On Hypervisor OS, `rest_server_address` cannot be
//	removed.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: body
//	    name: system_network_put
//	    description: System network configuration definition
//	    required: true
//	    schema:
//	      $ref: "#/definitions/NetworkPut"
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
func (s *systemHandler) networkPut(r *http.Request) response.Response {
	var networkConfig apisystem.NetworkPut

	err := json.NewDecoder(r.Body).Decode(&networkConfig)
	if err != nil {
		return response.BadRequest(err)
	}

	// Without an If-Match header the change replaces whatever is stored.
	ctx := config.WithIfMatch(r.Context(), r.Header.Get("If-Match"))

	err = s.service.UpdateNetworkConfig(ctx, networkConfig)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to update network configuration: %w", err))
	}

	return response.EmptySyncResponse
}

// swagger:operation GET /1.0/system/security system system_security_get
//
//	Get the system's security configuration
//
//	Get the system's security configuration.
//
//	---
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/SystemSecurityResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *systemHandler) securityGet(r *http.Request) response.Response {
	securityConfig := s.service.GetSecurityConfig(r.Context())

	// The ETag covers the part shared by the cluster members.
	return response.SyncResponseETag(true, securityConfig, config.GetSecurity())
}

// swagger:operation PUT /1.0/system/security system system_security_put
//
//	Update the system's security configuration
//
//	Update the system's security configuration.
//
//	Replaces the whole section. A field that is missing in the request is set to
//	its empty value.
//
//	If `acme.domain` and `acme.email` are set and `acme.agree_tos` is `true`, these
//	empty fields are set to their default: `acme.challenge` to `HTTP-01`,
//	`acme.http_challenge_address` to `:80` and `acme.ca_url` to
//	`https://acme-v02.api.letsencrypt.org/directory`.
//
//	On Hypervisor OS, the request fails if it removes all trusted TLS clients.
//	At least one of `trusted_tls_client_cert_fingerprints` and
//	`trusted_tls_client_certificates` must contain an entry.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: body
//	    name: system_security_put
//	    description: System security configuration definition
//	    required: true
//	    schema:
//	      $ref: "#/definitions/SecurityPut"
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
func (s *systemHandler) securityPut(r *http.Request) response.Response {
	var securityConfig apisystem.SecurityPut

	err := json.NewDecoder(r.Body).Decode(&securityConfig)
	if err != nil {
		return response.BadRequest(err)
	}

	// Without an If-Match header the change replaces whatever is stored.
	ctx := config.WithIfMatch(r.Context(), r.Header.Get("If-Match"))

	err = s.service.UpdateSecurityConfig(ctx, securityConfig)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to update security configuration: %w", err))
	}

	return response.EmptySyncResponse
}

// swagger:operation GET /1.0/system/settings system system_settings_get
//
//	Get the system's settings configuration
//
//	Get the system's settings configuration.
//
//	---
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/SystemSettingsResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *systemHandler) settingsGet(r *http.Request) response.Response {
	settingsConfig := s.service.GetSettingsConfig(r.Context())

	// The ETag covers the part shared by the cluster members.
	return response.SyncResponseETag(true, settingsConfig, config.GetSettings())
}

// swagger:operation PUT /1.0/system/settings system system_settings_put
//
//	Update the system's settings configuration
//
//	Update the system's settings configuration.
//
//	Replaces the whole section. A field that is missing in the request is set to
//	its empty value.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: body
//	    name: system_settings_put
//	    description: System settings configuration definition
//	    required: true
//	    schema:
//	      $ref: "#/definitions/SettingsPut"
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
func (s *systemHandler) settingsPut(r *http.Request) response.Response {
	var settingsConfig apisystem.SettingsPut

	err := json.NewDecoder(r.Body).Decode(&settingsConfig)
	if err != nil {
		return response.BadRequest(err)
	}

	// Without an If-Match header the change replaces whatever is stored.
	ctx := config.WithIfMatch(r.Context(), r.Header.Get("If-Match"))

	err = s.service.UpdateSettingsConfig(ctx, settingsConfig)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to update settings configuration: %w", err))
	}

	return response.EmptySyncResponse
}

// swagger:operation GET /1.0/system/updates system system_updates_get
//
//	Get the system's updates configuration
//
//	Get the system's updates configuration.
//
//	---
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/SystemUpdatesResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *systemHandler) updatesGet(r *http.Request) response.Response {
	updatesConfig := s.service.GetUpdatesConfig(r.Context())

	// The ETag covers the part shared by the cluster members.
	return response.SyncResponseETag(true, updatesConfig, config.GetUpdates())
}

// swagger:operation PUT /1.0/system/updates system system_updates_put
//
//	Update the system's updates configuration
//
//	Update the system's updates configuration.
//
//	Replaces the whole section. A field that is missing in the request is set to
//	its empty value. An empty default channel is set to `stable`. The request
//	fails if `signature_verification_root_ca` is empty.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: body
//	    name: system_updates_put
//	    description: System updates configuration definition
//	    required: true
//	    schema:
//	      $ref: "#/definitions/UpdatesPut"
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
func (s *systemHandler) updatesPut(r *http.Request) response.Response {
	var updatesConfig apisystem.UpdatesPut

	err := json.NewDecoder(r.Body).Decode(&updatesConfig)
	if err != nil {
		return response.BadRequest(err)
	}

	// Without an If-Match header the change replaces whatever is stored.
	ctx := config.WithIfMatch(r.Context(), r.Header.Get("If-Match"))

	err = s.service.UpdateUpdatesConfig(ctx, updatesConfig)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to update updates configuration: %w", err))
	}

	return response.EmptySyncResponse
}

// swagger:operation GET /1.0/system/cluster system system_cluster_get
//
//	Get the system's cluster configuration
//
//	Get the configuration shared by the cluster members, the offline threshold of the heartbeats.
//
//	---
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/SystemClusterResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *systemHandler) clusterGet(r *http.Request) response.Response {
	clusterConfig := s.service.GetClusterConfig(r.Context())

	// The ETag covers the part shared by the cluster members.
	return response.SyncResponseETag(true, clusterConfig, config.GetCluster())
}

// swagger:operation PUT /1.0/system/cluster system system_cluster_put
//
//	Update the system's cluster configuration
//
//	Update the configuration shared by the cluster members.
//
//	Replaces the whole section. If `offline_threshold_seconds` is missing in the
//	request, it is set to its default.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: body
//	    name: system_cluster_put
//	    description: System cluster configuration definition
//	    required: true
//	    schema:
//	      $ref: "#/definitions/SystemClusterPut"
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
func (s *systemHandler) clusterPut(r *http.Request) response.Response {
	var clusterConfig apisystem.ClusterPut

	err := json.NewDecoder(r.Body).Decode(&clusterConfig)
	if err != nil {
		return response.BadRequest(err)
	}

	// Without an If-Match header the change replaces whatever is stored.
	ctx := config.WithIfMatch(r.Context(), r.Header.Get("If-Match"))

	err = s.service.UpdateClusterConfig(ctx, clusterConfig)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to update cluster configuration: %w", err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/system/:clean-cache system system_clean_cache_post
//
//	Clean the cache of Operations Center
//
//	Removes the cached installation images of the token seeds. Operations
//	Center creates them again when they are needed.
//
//	---
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *systemHandler) cleanCachePost(r *http.Request) response.Response {
	err := s.service.CleanCache(r.Context())
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to clean operations-center's cache: %w", err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/system/:backup system system_backup_post
//
//	Create a system backup
//
//	Create and return a `gzip` compressed tar archive backup of the state and
//	configuration of Operations Center. The inventory is not part of the
//	backup, it is synced again from the clusters after a restore. The images
//	and the cached update files are only included on request.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	  - application/gzip
//	parameters:
//	  - in: body
//	    name: system_backup_post
//	    description: Backup options
//	    required: false
//	    schema:
//	      $ref: "#/definitions/BackupPost"
//	responses:
//	  "200":
//	    description: gzip compressed tar archive
//	    schema:
//	      type: string
//	      format: binary
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *systemHandler) backupPost(r *http.Request) response.Response {
	var request apisystem.BackupPost

	// The body is optional.
	err := json.NewDecoder(r.Body).Decode(&request)
	if err != nil && !errors.Is(err, io.EOF) {
		return response.BadRequest(err)
	}

	rc, err := s.service.Backup(r.Context(), system.BackupOptions{
		Images:  request.Complete || request.WithImages,
		Updates: request.Complete || request.WithUpdates,
	})
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to create backup: %w", err))
	}

	filename := fmt.Sprintf("operations-center-backup-%s.tar.gz", time.Now().UTC().Format("20060102-150405"))

	return response.ReadCloserResponse(r, rc, false, filename, -1, map[string]string{
		"Content-Type": "application/gzip",
	})
}

// swagger:operation POST /1.0/system/:restore system system_restore_post
//
//	Restore a system backup
//
//	Restore a `gzip` compressed tar archive backup created by
//	`POST /1.0/system/:backup`. The backup is validated, before Operations
//	Center restarts to apply it. Operations, which have been in progress when
//	the backup was created, are aborted after the restore.
//
//	A restore is refused, while a server is being deployed, updated, evacuated
//	or restored or while a cluster update is in progress.
//
//	---
//	consumes:
//	  - application/gzip
//	produces:
//	  - application/json
//	parameters:
//	  - in: body
//	    name: gzip tar archive
//	    description: System backup to restore
//	    required: true
//	    schema:
//	      type: string
//	      format: binary
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (s *systemHandler) restorePost(r *http.Request) response.Response {
	err := s.service.Restore(r.Context(), r.Body)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to restore backup: %w", err))
	}

	return response.EmptySyncResponse
}

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	incusosapi "github.com/lxc/incus-os/incus-osd/api"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/ptr"
	"github.com/FuturFusion/operations-center/internal/util/response"
	"github.com/FuturFusion/operations-center/shared/api"
)

type clusterHandler struct {
	authorizer         *authz.Authorizer
	service            provisioning.ClusterService
	clusterTemplateSvc provisioning.ClusterTemplateService
	forward            forwarder
}

func registerProvisioningClusterHandler(router Router, authorizer *authz.Authorizer, service provisioning.ClusterService, clusterTemplateSvc provisioning.ClusterTemplateService, forward forwarder) {
	handler := &clusterHandler{
		authorizer:         authorizer,
		service:            service,
		clusterTemplateSvc: clusterTemplateSvc,
		forward:            forward,
	}

	router.HandleFunc("GET /{$}", response.With(handler.clustersGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanView)))
	router.HandleFunc("POST /{$}", response.With(handler.clustersPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanCreate)))
	router.HandleFunc("GET /{name}", response.With(handler.clusterGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanView)))
	router.HandleFunc("PUT /{name}", response.With(handler.clusterPut, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("DELETE /{name}", response.With(handler.clusterDelete, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanDelete)))
	router.HandleFunc("POST /{name}", response.With(handler.clusterPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/:add-servers", response.With(handler.clusterAddServersPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/:remove-servers", response.With(handler.clusterRemoveServerPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/:bulk-update", response.With(handler.clusterBulkUpdatePost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/:resync-inventory", response.With(handler.clusterResyncInventoryPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/:update", response.With(handler.clusterUpdatePost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/:reboot", response.With(handler.clusterRebootPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("POST /{name}/:cancel-operation", response.With(handler.clusterCancelOperationPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("PUT /{name}/certificate", response.With(handler.clusterCertificatePut, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	router.HandleFunc("GET /{clusterName}/artifacts", response.With(handler.clusterArtifactsGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanView)))
	router.HandleFunc("GET /{clusterName}/artifacts/{artifactName}", response.With(handler.clusterArtifactGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanView)))
	router.HandleFunc("GET /{clusterName}/artifacts/{artifactName}/{filename}", response.With(handler.clusterArtifactFileGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
}

// swagger:operation GET /1.0/provisioning/clusters clusters clusters_get
//
//	Get the clusters
//
//	Returns a list of clusters (URLs).
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: query
//	    name: filter
//	    description: Filter expression in the expr language. See the filters reference in the documentation.
//	    type: string
//	    x-example: name == "value"
//	responses:
//	  "200":
//	    $ref: "#/responses/URLsResponse"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"

// swagger:operation GET /1.0/provisioning/clusters?recursion=1 clusters clusters_get_recursion
//
//	Get the clusters
//
//	Returns a list of clusters.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: query
//	    name: filter
//	    description: Filter expression in the expr language. See the filters reference in the documentation.
//	    type: string
//	    x-example: name == "value"
//	responses:
//	  "200":
//	    $ref: "#/responses/ClustersResponse"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (c *clusterHandler) clustersGet(r *http.Request) response.Response {
	apiFilter := api.ClusterFilterFromURLValues(r.URL.Query())

	filter := provisioning.ClusterFilter{
		Expression: apiFilter.Expression,
	}

	if isRecursionRequest(r) {
		// The leader keeps the progress of the rolling updates.
		resp := c.forward.toLeader(r)
		if resp != nil {
			return resp
		}

		clusters, err := c.service.GetAllWithFilter(r.Context(), filter)
		if err != nil {
			return response.SmartError(err)
		}

		result := make([]api.Cluster, 0, len(clusters))
		for _, cluster := range clusters {
			result = append(result, api.Cluster{
				Name: cluster.Name,
				ClusterPut: api.ClusterPut{
					ConnectionURL: cluster.ConnectionURL,
					Channel:       cluster.Channel,
					Description:   cluster.Description,
					Properties:    cluster.Properties,
					Config:        cluster.Config,
				},
				Certificate:  ptr.From(cluster.Certificate),
				Fingerprint:  cluster.Fingerprint,
				Status:       cluster.Status,
				LastUpdated:  cluster.LastUpdated,
				UpdateStatus: cluster.UpdateStatus,
			})
		}

		return response.SyncResponse(true, result)
	}

	clusterNames, err := c.service.GetAllNamesWithFilter(r.Context(), filter)
	if err != nil {
		return response.SmartError(err)
	}

	result := make([]string, 0, len(clusterNames))
	for _, name := range clusterNames {
		result = append(result, fmt.Sprintf("/%s/provisioning/clusters/%s", api.APIVersion, name))
	}

	return response.SyncResponse(true, result)
}

// swagger:operation POST /1.0/provisioning/clusters clusters clusters_post
//
//	Add a cluster
//
//	Creates a new cluster.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: body
//	    name: cluster
//	    description: Cluster configuration
//	    required: true
//	    schema:
//	      $ref: "#/definitions/ClusterPost"
//	responses:
//	  "201":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (c *clusterHandler) clustersPost(r *http.Request) response.Response {
	var cluster api.ClusterPost

	// Decode into the new cluster.
	err := json.NewDecoder(r.Body).Decode(&cluster)
	if err != nil {
		return response.BadRequest(err)
	}

	if cluster.ClusterTemplate != "" {
		cluster.ServicesConfig, cluster.ApplicationSeedConfig, err = c.clusterTemplateSvc.Apply(r.Context(), cluster.ClusterTemplate, cluster.ClusterTemplateVariableValues)
		if err != nil {
			return response.SmartError(fmt.Errorf("Failed creating cluster from template %q: %w", cluster.ClusterTemplate, err))
		}
	}

	_, err = c.service.Create(r.Context(), provisioning.Cluster{
		Name:                  cluster.Name,
		ConnectionURL:         cluster.ConnectionURL,
		ServerNames:           cluster.ServerNames,
		ServerType:            cluster.ServerType,
		ServicesConfig:        cluster.ServicesConfig,
		ApplicationSeedConfig: cluster.ApplicationSeedConfig,
		Channel:               cluster.Channel,
		Description:           cluster.Description,
		Properties:            cluster.Properties,
		Config:                cluster.Config,
	})
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed creating cluster: %w", err))
	}

	return response.SyncResponseLocation(true, nil, "/"+api.APIVersion+"/provisioning/clusters/"+cluster.Name)
}

// swagger:operation GET /1.0/provisioning/clusters/{name} clusters cluster_get
//
//	Get the cluster
//
//	Gets a specific cluster.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the cluster
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/ClusterResponse"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (c *clusterHandler) clusterGet(r *http.Request) response.Response {
	// The leader keeps the progress of the rolling updates.
	resp := c.forward.toLeader(r)
	if resp != nil {
		return resp
	}

	name := r.PathValue("name")

	cluster, err := c.service.GetByName(r.Context(), name)
	if err != nil {
		return response.SmartError(err)
	}

	return response.SyncResponseETag(
		true,
		api.Cluster{
			Name: cluster.Name,
			ClusterPut: api.ClusterPut{
				ConnectionURL: cluster.ConnectionURL,
				Channel:       cluster.Channel,
				Description:   cluster.Description,
				Properties:    cluster.Properties,
				Config:        cluster.Config,
			},
			Certificate:  ptr.From(cluster.Certificate),
			Fingerprint:  cluster.Fingerprint,
			Status:       cluster.Status,
			LastUpdated:  cluster.LastUpdated,
			UpdateStatus: cluster.UpdateStatus,
		},
		cluster,
	)
}

// swagger:operation PUT /1.0/provisioning/clusters/{name} clusters cluster_put
//
//	Update the cluster
//
//	Updates the cluster definition.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the cluster
//	    type: string
//	    required: true
//	  - in: body
//	    name: cluster
//	    description: Cluster definition
//	    required: true
//	    schema:
//	      $ref: "#/definitions/ClusterPut"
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
func (c *clusterHandler) clusterPut(r *http.Request) response.Response {
	name := r.PathValue("name")

	var cluster api.ClusterPut

	err := json.NewDecoder(r.Body).Decode(&cluster)
	if err != nil {
		return response.BadRequest(err)
	}

	ctx := r.Context()
	currentCluster, err := c.service.GetByName(ctx, name)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to get cluster %q: %w", name, err))
	}

	// Validate ETag
	err = response.EtagCheck(r, currentCluster)
	if err != nil {
		return response.PreconditionFailed(err)
	}

	currentCluster.ConnectionURL = cluster.ConnectionURL
	currentCluster.Channel = cluster.Channel
	currentCluster.Description = cluster.Description
	currentCluster.Properties = cluster.Properties
	currentCluster.Config = cluster.Config

	err = c.service.Update(ctx, *currentCluster, true)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed updating cluster %q: %w", name, err))
	}

	return response.SyncResponse(true, nil)
}

// swagger:operation DELETE /1.0/provisioning/clusters/{name} clusters cluster_delete
//
//	Delete the cluster
//
//	Removes the cluster.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the cluster
//	    type: string
//	    required: true
//	  - in: query
//	    name: mode
//	    description: |
//	      Delete mode. Defaults to `normal`.
//
//	        - normal: removes the cluster from Operations Center. The cluster must have the status `pending` or `unknown` and no servers.
//	        - force: removes the cluster, its servers and its inventory from Operations Center. It does not change the cluster itself.
//	        - factory-reset: does the same as `force`. It also performs a factory reset on each server of the cluster.
//	    type: string
//	    enum: [normal, force, factory-reset]
//	    x-example: normal
//	  - in: query
//	    name: token
//	    description: |-
//	      Only with mode `factory-reset`. UUID of the provisioning token that the
//	      servers use to register again after the reset. Without it, Operations
//	      Center creates a new token.
//	    type: string
//	    x-example: f1710b8e-cd77-4336-897a-96ff0e0ed529
//	  - in: query
//	    name: tokenSeedName
//	    description: |-
//	      Only with mode `factory-reset`. Token seed of the token, which provides
//	      the configuration for the new registration. Requires `token`.
//	    type: string
//	    x-example: token-seed-name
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
func (c *clusterHandler) clusterDelete(r *http.Request) response.Response {
	name := r.PathValue("name")

	deleteMode := api.ClusterDeleteMode(r.URL.Query().Get("mode"))
	if deleteMode == "" {
		deleteMode = api.ClusterDeleteModeNormal
	}

	_, ok := api.ClusterDeleteModes[deleteMode]
	if !ok {
		return response.BadRequest(fmt.Errorf("Delete mode %q is not valid", deleteMode))
	}

	if deleteMode == api.ClusterDeleteModeFactoryReset {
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

		err := c.service.DeleteAndFactoryResetByName(r.Context(), name, tokenID, tokenSeedName)
		if err != nil {
			return response.SmartError(err)
		}

		return response.EmptySyncResponse
	}

	err := c.service.DeleteByName(r.Context(), name, deleteMode == api.ClusterDeleteModeForce)
	if err != nil {
		return response.SmartError(err)
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/clusters/{name} clusters cluster_post
//
//	Rename the cluster
//
//	Renames the cluster.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the cluster
//	    type: string
//	    required: true
//	  - in: body
//	    name: cluster
//	    description: New name of the cluster. Only the field `name` is used.
//	    required: true
//	    schema:
//	      $ref: "#/definitions/Cluster"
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
func (c *clusterHandler) clusterPost(r *http.Request) response.Response {
	name := r.PathValue("name")

	var cluster api.Cluster

	err := json.NewDecoder(r.Body).Decode(&cluster)
	if err != nil {
		return response.BadRequest(err)
	}

	err = transaction.Do(r.Context(), func(ctx context.Context) error {
		currentCluster, err := c.service.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get cluster %q: %w", name, err)
		}

		// Validate ETag
		err = response.EtagCheck(r, currentCluster)
		if err != nil {
			return err
		}

		err = c.service.Rename(ctx, name, cluster.Name)
		if err != nil {
			return fmt.Errorf("Failed renaming cluster %q: %w", name, err)
		}

		return nil
	})
	if err != nil {
		return response.SmartError(err)
	}

	return response.SyncResponseLocation(true, nil, "/"+api.APIVersion+"/provisioning/clusters/"+cluster.Name)
}

// swagger:operation POST /1.0/provisioning/clusters/{name}/:add-servers clusters clusters_add_servers_post
//
//	Add servers to a cluster
//
//	Adds servers to an existing cluster.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the cluster
//	    type: string
//	    required: true
//	  - in: body
//	    name: cluster
//	    description: Add servers request
//	    required: true
//	    schema:
//	      $ref: "#/definitions/ClusterAddServersPost"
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
func (c *clusterHandler) clusterAddServersPost(r *http.Request) response.Response {
	name := r.PathValue("name")

	var addServersRequest api.ClusterAddServersPost

	err := json.NewDecoder(r.Body).Decode(&addServersRequest)
	if err != nil {
		return response.BadRequest(err)
	}

	err = c.service.AddServers(r.Context(), name, addServersRequest.ServerNames, addServersRequest.SkipPostJoinOperations, addServersRequest.CopyServicesConfig)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed adding servers %v to cluster %q: %w", addServersRequest.ServerNames, name, err))
	}

	return response.SyncResponse(true, nil)
}

// swagger:operation POST /1.0/provisioning/clusters/{name}/:remove-servers clusters clusters_remove_servers_post
//
//	Remove servers from a cluster
//
//	Removes servers from a cluster. Without `force`, Operations Center performs
//	a factory reset of the servers and removes their records.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the cluster
//	    type: string
//	    required: true
//	  - in: body
//	    name: cluster
//	    description: Remove servers request
//	    required: true
//	    schema:
//	      $ref: "#/definitions/ClusterRemoveServersPost"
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
func (c *clusterHandler) clusterRemoveServerPost(r *http.Request) response.Response {
	name := r.PathValue("name")

	var removeServersRequest api.ClusterRemoveServersPost

	err := json.NewDecoder(r.Body).Decode(&removeServersRequest)
	if err != nil {
		return response.BadRequest(err)
	}

	err = c.service.RemoveServer(r.Context(), name, removeServersRequest.ServerNames, removeServersRequest.Force)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to remove servers %v from cluster %q: %w", removeServersRequest.ServerNames, name, err))
	}

	return response.SyncResponse(true, nil)
}

// swagger:operation POST /1.0/provisioning/clusters/{name}/:bulk-update clusters cluster_bulk_update_inventory_post
//
//	Apply a configuration change to all servers of the cluster
//
//	Runs one action on all servers of the cluster. The request needs `action`
//	and `arguments`. The cluster reference in the documentation describes the
//	arguments of each action.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the cluster
//	    type: string
//	    required: true
//	  - in: body
//	    name: cluster_bulk_update_post
//	    description: Cluster bulk update request with action and arguments.
//	    required: true
//	    schema:
//	      $ref: "#/definitions/ClusterBulkUpdatePost"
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
func (c *clusterHandler) clusterBulkUpdatePost(r *http.Request) response.Response {
	ctx := r.Context()
	name := r.PathValue("name")

	var request api.ClusterBulkUpdatePost

	err := json.NewDecoder(r.Body).Decode(&request)
	if err != nil {
		return response.BadRequest(err)
	}

	if request.Arguments == nil {
		return response.BadRequest(fmt.Errorf("Missing arguments for action %q", request.Action))
	}

	switch request.Action {
	case api.ClusterBulkUpdateActionAddNetworkInterfaceVLANTags:
		var vlanConfig struct {
			Interface string `json:"interface_name"`
			VLANTags  []int  `json:"vlan_tags"`
		}
		err = json.Unmarshal(*request.Arguments, &vlanConfig)
		if err != nil {
			return response.BadRequest(err)
		}

		err = c.service.AddServerSystemNetworkVLANTags(ctx, name, vlanConfig.Interface, vlanConfig.VLANTags)

	case api.ClusterBulkUpdateActionRemoveNetworkInterfaceVLANTags:
		var removeVLAN struct {
			Interface string `json:"interface_name"`
			VLANTags  []int  `json:"vlan_tags"`
		}
		err = json.Unmarshal(*request.Arguments, &removeVLAN)
		if err != nil {
			return response.BadRequest(err)
		}

		err = c.service.RemoveServerSystemNetworkVLANTags(ctx, name, removeVLAN.Interface, removeVLAN.VLANTags)

	case api.ClusterBulkUpdateActionUpdateSystemLogging:
		var loggingConfig provisioning.ServerSystemLogging
		err = json.Unmarshal(*request.Arguments, &loggingConfig)
		if err != nil {
			return response.BadRequest(err)
		}

		err = c.service.UpdateSystemLogging(ctx, name, loggingConfig)

	case api.ClusterBulkUpdateActionUpdateSystemKernel:
		var kernelConfig provisioning.ServerSystemKernel
		err = json.Unmarshal(*request.Arguments, &kernelConfig)
		if err != nil {
			return response.BadRequest(err)
		}

		err = c.service.UpdateSystemKernel(ctx, name, kernelConfig)

	case api.ClusterBulkUpdateActionAddApplication:
		var addApplication struct {
			Name string `json:"name"`
		}
		err = json.Unmarshal(*request.Arguments, &addApplication)
		if err != nil {
			return response.BadRequest(err)
		}

		err = c.service.AddApplication(ctx, name, addApplication.Name)

	case api.ClusterBulkUpdateActionAddISCSIStorageTarget:
		var iscsiTarget incusosapi.ServiceISCSITarget
		err = json.Unmarshal(*request.Arguments, &iscsiTarget)
		if err != nil {
			return response.BadRequest(err)
		}

		err = c.service.AddStorageTargetISCSI(ctx, name, iscsiTarget)

	case api.ClusterBulkUpdateActionRemoveISCSIStorageTarget:
		var iscsiTarget incusosapi.ServiceISCSITarget
		err = json.Unmarshal(*request.Arguments, &iscsiTarget)
		if err != nil {
			return response.BadRequest(err)
		}

		err = c.service.RemoveStorageTargetISCSI(ctx, name, iscsiTarget)

	case api.ClusterBulkUpdateActionAddMultipathStorageTarget:
		var multipathTarget struct {
			WWN string `json:"wwn"`
		}
		err = json.Unmarshal(*request.Arguments, &multipathTarget)
		if err != nil {
			return response.BadRequest(err)
		}

		err = c.service.AddStorageTargetMultipath(ctx, name, multipathTarget.WWN)

	case api.ClusterBulkUpdateActionRemoveMultipathStorageTarget:
		var multipathTarget struct {
			WWN string `json:"wwn"`
		}
		err = json.Unmarshal(*request.Arguments, &multipathTarget)
		if err != nil {
			return response.BadRequest(err)
		}

		err = c.service.RemoveStorageTargetMultipath(ctx, name, multipathTarget.WWN)

	case api.ClusterBulkUpdateActionAddNVMEStorageTarget:
		var nvmeTarget incusosapi.ServiceNVMETarget
		err = json.Unmarshal(*request.Arguments, &nvmeTarget)
		if err != nil {
			return response.BadRequest(err)
		}

		err = c.service.AddStorageTargetNVME(ctx, name, nvmeTarget)

	case api.ClusterBulkUpdateActionRemoveNVMEStorageTarget:
		var nvmeTarget incusosapi.ServiceNVMETarget
		err = json.Unmarshal(*request.Arguments, &nvmeTarget)
		if err != nil {
			return response.BadRequest(err)
		}

		err = c.service.RemoveStorageTargetNVME(ctx, name, nvmeTarget)

	case api.ClusterBulkUpdateActionUpdateLVMConfig:
		var lvmConfig provisioning.ClusterBulkUpdateLVMConfig

		// Reject other LVM settings. IncusOS restarts the LVM service for them.
		decoder := json.NewDecoder(bytes.NewReader(*request.Arguments))
		decoder.DisallowUnknownFields()

		err = decoder.Decode(&lvmConfig)
		if err != nil {
			return response.BadRequest(err)
		}

		err = c.service.UpdateLVMConfig(ctx, name, lvmConfig)

	default:
		return response.BadRequest(fmt.Errorf("Invalid action %q", request.Action))
	}

	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to bulk update cluster %q: %w", name, err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/clusters/{name}/:resync-inventory clusters cluster_resync_inventory_post
//
//	Resync the inventory of the cluster
//
//	Reads all resources of the cluster from Incus again and replaces the
//	inventory data.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the cluster
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (c *clusterHandler) clusterResyncInventoryPost(r *http.Request) response.Response {
	name := r.PathValue("name")

	err := c.service.ResyncInventoryByName(r.Context(), name)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to resync inventory for cluster: %w", err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/clusters/{name}/:update clusters cluster_update_post
//
//	Perform cluster wide update of servers
//
//	Perform a cluster wide update of OS and applications on all servers of the cluster.
//	The update can be restricted to the OS or to individual applications.
//	A cluster can only run a single cluster wide operation at a time, so the request
//	fails, if an update or a reboot is already ongoing.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the cluster
//	    type: string
//	    required: true
//	  - in: body
//	    name: cluster_update_post
//	    description: Cluster update request.
//	    required: true
//	    schema:
//	      $ref: "#/definitions/ClusterUpdatePost"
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
func (c *clusterHandler) clusterUpdatePost(r *http.Request) response.Response {
	name := r.PathValue("name")

	var request api.ClusterUpdatePost

	err := json.NewDecoder(r.Body).Decode(&request)
	if err != nil {
		return response.BadRequest(err)
	}

	err = c.service.LaunchClusterUpdate(r.Context(), name, request)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to launch cluster wide update: %w", err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/clusters/{name}/:reboot clusters cluster_reboot_post
//
//	Perform cluster wide reboot of servers
//
//	Perform a cluster wide reboot of all servers of the cluster. The servers are
//	evacuated, rebooted and restored one by one. In contrast to a cluster wide
//	update, the reboot is performed independently of whether updates are pending.
//	A cluster can only run a single cluster wide operation at a time, so the request
//	fails, if an update or a reboot is already ongoing.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the cluster
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (c *clusterHandler) clusterRebootPost(r *http.Request) response.Response {
	name := r.PathValue("name")

	err := c.service.LaunchClusterReboot(r.Context(), name)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to launch cluster wide reboot: %w", err))
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/clusters/{name}/:cancel-operation clusters cluster_cancel_operation_post
//
//	Cancel the ongoing cluster wide operation
//
//	Cancel the cluster wide operation, which is currently ongoing on the cluster,
//	either an update or a reboot.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the cluster
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (c *clusterHandler) clusterCancelOperationPost(r *http.Request) response.Response {
	name := r.PathValue("name")

	err := c.service.AbortClusterOperation(r.Context(), name)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to cancel cluster wide operation: %w", err))
	}

	return response.EmptySyncResponse
}

// swagger:operation PUT /1.0/provisioning/clusters/{name}/certificate clusters cluster_certificate_put
//
//	Update the cluster's certificate and key
//
//	Update the cluster's certificate and key.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: name
//	    description: Name of the cluster
//	    type: string
//	    required: true
//	  - in: body
//	    name: cluster_certificate_put
//	    description: Cluster certificate definition
//	    required: true
//	    schema:
//	      $ref: "#/definitions/ClusterCertificatePut"
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (c *clusterHandler) clusterCertificatePut(r *http.Request) response.Response {
	name := r.PathValue("name")

	var request api.ClusterCertificatePut

	err := json.NewDecoder(r.Body).Decode(&request)
	if err != nil {
		return response.BadRequest(err)
	}

	err = c.service.UpdateCertificate(r.Context(), name, request.ClusterCertificate, request.ClusterCertificateKey)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to update certificate for cluster: %w", err))
	}

	return response.EmptySyncResponse
}

// swagger:operation GET /1.0/provisioning/clusters/{clusterName}/artifacts clusters cluster_artifacts_get
//
//	Get the cluster's artifacts
//
//	Returns a list of a cluster's artifacts (URLs).
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: clusterName
//	    description: Name of the cluster
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/URLsResponse"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"

// swagger:operation GET /1.0/provisioning/clusters/{clusterName}/artifacts?recursion=1 clusters cluster_artifacts_get_recursion
//
//	Get the cluster's artifacts
//
//	Returns a list of a cluster's artifacts.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: clusterName
//	    description: Name of the cluster
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/ClusterArtifactsResponse"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (c *clusterHandler) clusterArtifactsGet(r *http.Request) response.Response {
	clusterName := r.PathValue("clusterName")

	if isRecursionRequest(r) {
		clusterArtifacts, err := c.service.GetClusterArtifactAll(r.Context(), clusterName)
		if err != nil {
			return response.SmartError(err)
		}

		result := make([]api.ClusterArtifact, 0, len(clusterArtifacts))
		for _, artifact := range clusterArtifacts {
			files := make([]api.ClusterArtifactFile, 0, len(artifact.Files))
			for _, file := range artifact.Files {
				files = append(files, api.ClusterArtifactFile{
					Name:     file.Name,
					MimeType: file.MimeType,
					Size:     file.Size,
				})
			}

			result = append(result, api.ClusterArtifact{
				Name:        artifact.Name,
				Cluster:     artifact.Cluster,
				Description: artifact.Description,
				Properties:  artifact.Properties,
				Files:       files,
				LastUpdated: artifact.LastUpdated,
			})
		}

		return response.SyncResponse(true, result)
	}

	clusterArtifactNames, err := c.service.GetClusterArtifactAllNames(r.Context(), clusterName)
	if err != nil {
		return response.SmartError(err)
	}

	result := make([]string, 0, len(clusterArtifactNames))
	for _, artifactName := range clusterArtifactNames {
		result = append(result, fmt.Sprintf("/%s/provisioning/clusters/%s/artifacts/%s", api.APIVersion, clusterName, artifactName))
	}

	return response.SyncResponse(true, result)
}

// swagger:operation GET /1.0/provisioning/clusters/{clusterName}/artifacts/{artifactName} clusters cluster_artifact_get
//
//	Get a cluster's artifact
//
//	Gets a specific cluster's artifact.
//
//	With the `archive` query parameter set, the files of the artifact are
//	returned as an archive of that format instead, and the response body is the
//	archive rather than the JSON document described below.
//
//	---
//	produces:
//	  - application/json
//	  - application/zip
//	parameters:
//	  - in: path
//	    name: clusterName
//	    description: Name of the cluster
//	    type: string
//	    required: true
//	  - in: path
//	    name: artifactName
//	    description: Name of the artifact
//	    type: string
//	    required: true
//	  - in: query
//	    name: archive
//	    description: |-
//	      Format of the archive to be returned. As of now, `zip` is the only
//	      format supported.
//	    type: string
//	    enum:
//	      - zip
//	    x-example: zip
//	responses:
//	  "200":
//	    $ref: "#/responses/ClusterArtifactResponse"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (c *clusterHandler) clusterArtifactGet(r *http.Request) response.Response {
	clusterName := r.PathValue("clusterName")
	artifactName := r.PathValue("artifactName")

	// Parse the archive query parameter.
	archive := r.FormValue("archive")
	if archive != "" {
		forbidden := checkPermission(c.authorizer, r, authz.ObjectTypeServer, authz.EntitlementCanEdit)
		if forbidden != nil {
			return forbidden
		}

		archiveType, ok := provisioning.ClusterArtifactArchiveTypes[archive]
		if !ok {
			return response.BadRequest(fmt.Errorf("Archive type %q not supported", archive))
		}

		artifact, err := c.service.GetClusterArtifactByName(r.Context(), clusterName, artifactName)
		if err != nil {
			return response.SmartError(fmt.Errorf("Failed to get artifact %q for cluster %q: %w", artifactName, clusterName, err))
		}

		// The file target of the artifact builds the archive.
		resp := c.forward.toMember(r, artifact.MemberID)
		if resp != nil {
			return resp
		}

		rc, size, err := c.service.GetClusterArtifactArchiveByName(r.Context(), clusterName, artifactName, archiveType)
		if err != nil {
			return response.SmartError(fmt.Errorf("Failed to get archive for artifact %q of cluster %q: %w", artifactName, clusterName, err))
		}

		// Prevent double compression of already compressed archive types.
		if archiveType.Compressed {
			r.Header.Del("Accept-Encoding")
		}

		filename := fmt.Sprintf("%s-%s.%s", clusterName, artifactName, archiveType.Ext)
		headers := map[string]string{
			"Content-Type": archiveType.MimeType,
		}

		return response.ReadCloserResponse(r, rc, false, filename, size, headers)
	}

	artifact, err := c.service.GetClusterArtifactByName(r.Context(), clusterName, artifactName)
	if err != nil {
		return response.SmartError(err)
	}

	files := make([]api.ClusterArtifactFile, 0, len(artifact.Files))
	for _, file := range artifact.Files {
		files = append(files, api.ClusterArtifactFile{
			Name:     file.Name,
			MimeType: file.MimeType,
			Size:     file.Size,
		})
	}

	return response.SyncResponseETag(
		true,
		api.ClusterArtifact{
			Name:        artifact.Name,
			Cluster:     artifact.Cluster,
			Description: artifact.Description,
			Properties:  artifact.Properties,
			Files:       files,
			LastUpdated: artifact.LastUpdated,
		},
		artifact,
	)
}

// swagger:operation GET /1.0/provisioning/clusters/{clusterName}/artifacts/{artifactName}/{filename} clusters cluster_artifact_file_get
//
//	Get a specific file from a cluster's artifact
//
//	Gets a specific file from a cluster's artifact.
//
//	---
//	produces:
//	  - "*/*"
//	parameters:
//	  - in: path
//	    name: clusterName
//	    description: Name of the cluster
//	    type: string
//	    required: true
//	  - in: path
//	    name: artifactName
//	    description: Name of the artifact
//	    type: string
//	    required: true
//	  - in: path
//	    name: filename
//	    description: Name of the file
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    description: File content
//	    schema:
//	      type: file
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (c *clusterHandler) clusterArtifactFileGet(r *http.Request) response.Response {
	clusterName := r.PathValue("clusterName")
	artifactName := r.PathValue("artifactName")
	filename := r.PathValue("filename")

	artifact, err := c.service.GetClusterArtifactByName(r.Context(), clusterName, artifactName)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to get artifact %q for cluster %q: %w", artifactName, clusterName, err))
	}

	found := false
	var file provisioning.ClusterArtifactFile
	for _, file = range artifact.Files {
		if file.Name == filename {
			found = true
			break
		}
	}

	if !found {
		return response.NotFound(fmt.Errorf("File %q not found in artifact %q", filename, fmt.Sprintf("/%s/provisioning/clusters/%s/artifacts/%s", api.APIVersion, clusterName, artifactName)))
	}

	// The file target of the artifact serves its files.
	resp := c.forward.toMember(r, artifact.MemberID)
	if resp != nil {
		return resp
	}

	headers := map[string]string{
		"Content-Type": file.MimeType,
	}

	rc, err := file.Open()
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to open %q for reading: %w", filename, err))
	}

	return response.ReadCloserResponse(r, rc, false, filename, int(file.Size), headers)
}

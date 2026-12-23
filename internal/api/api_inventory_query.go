package api

import (
	"net/http"

	"github.com/FuturFusion/operations-center/internal/inventory"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/internal/util/response"
	"github.com/FuturFusion/operations-center/shared/api"
)

type queryHandler struct {
	authorizer *authz.Authorizer
	service    inventory.InventoryAggregateService
}

func registerInventoryQueryHandler(router Router, authorizer *authz.Authorizer, service inventory.InventoryAggregateService) {
	handler := &queryHandler{
		authorizer: authorizer,
		service:    service,
	}

	router.HandleFunc("GET /{$}", response.With(handler.querysGet, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanView)))
}

// swagger:operation GET /1.0/inventory/query inventory query_get
//
//	Query resources from inventory
//
//	Returns the resources of all kinds from the inventory, grouped by cluster.
//	The parent is the network of a network forward, load balancer or peer, and
//	the storage pool of a storage bucket or volume.
//
//	For a caller that cannot change servers, the response contains
//	`[REDACTED]` instead of the secret values in the configuration and the
//	devices of instances and profiles.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: query
//	    name: cluster
//	    description: Cluster name. Can be repeated.
//	    type: array
//	    items:
//	      type: string
//	    collectionFormat: multi
//	    x-example: cluster
//	  - in: query
//	    name: project
//	    description: Project name. Can be repeated.
//	    type: array
//	    items:
//	      type: string
//	    collectionFormat: multi
//	    x-example: default
//	  - in: query
//	    name: project_include_null
//	    description: If true, also return resources without a project.
//	    type: boolean
//	  - in: query
//	    name: server
//	    description: Server name. Can be repeated.
//	    type: array
//	    items:
//	      type: string
//	    collectionFormat: multi
//	    x-example: server
//	  - in: query
//	    name: server_include_null
//	    description: If true, also return resources without a server.
//	    type: boolean
//	  - in: query
//	    name: parent
//	    description: Name of the parent. Can be repeated.
//	    type: array
//	    items:
//	      type: string
//	    collectionFormat: multi
//	    x-example: default
//	  - in: query
//	    name: parent_include_null
//	    description: If true, also return resources without a parent.
//	    type: boolean
//	  - in: query
//	    name: kind
//	    description: Kind of resources to return. Can be repeated.
//	    type: array
//	    items:
//	      type: string
//	      enum: [image, instance, network, network_acl, network_address_set, network_forward, network_integration, network_load_balancer, network_peer, network_zone, profile, project, storage_bucket, storage_pool, storage_volume]
//	    collectionFormat: multi
//	    x-example: project
//	  - in: query
//	    name: filter
//	    description: Filter expression in the expr language. Operations Center evaluates it without the secret values. See the filters reference in the documentation.
//	    type: string
//	    x-example: name == "value"
//	responses:
//	  "200":
//	    $ref: "#/responses/InventoryAggregatesResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (i *queryHandler) querysGet(r *http.Request) response.Response {
	filter, err := api.InventoryAggregateFilterFromURLValues(r.URL.Query())
	if err != nil {
		return response.SmartError(err)
	}

	// FIXME: Should we require a non empty filter with recursion?
	inventoryAggregates, err := i.service.GetAllWithFilter(r.Context(), filter)
	if err != nil {
		return response.SmartError(err)
	}

	if !canViewSecrets(i.authorizer, r) {
		inventoryAggregates = inventoryAggregates.WithoutSecrets()
	}

	result := mapInventoryAggregateToAPITypes(inventoryAggregates)

	return response.SyncResponse(true, result)
}

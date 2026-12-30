package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
	"github.com/google/uuid"
	incusapi "github.com/lxc/incus/v7/shared/api"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/inventory"
	"github.com/FuturFusion/operations-center/internal/sql/sqlite"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/expropts"
	"github.com/FuturFusion/operations-center/internal/util/maps"
	"github.com/FuturFusion/operations-center/internal/util/ptr"
	"github.com/FuturFusion/operations-center/internal/util/redact"
)

type inventoryAggregate struct {
	db sqlite.DBTX
}

var _ inventory.InventoryAggregateRepo = &inventoryAggregate{}

func NewInventoryAggregate(db sqlite.DBTX) *inventoryAggregate {
	return &inventoryAggregate{
		db: db,
	}
}

type InventoryResource struct {
	Kind        string
	UUID        uuid.UUID
	ClusterName string
	ServerName  *string
	ProjectName *string
	ParentName  *string
	Name        string
	Object      []byte
}

func (r inventoryAggregate) GetAllWithFilter(ctx context.Context, filter inventory.InventoryAggregateFilter) (inventory.InventoryAggregates, error) {
	return transaction.DoAndReturn(ctx, func(ctx context.Context) (inventory.InventoryAggregates, error) {
		const sqlStmt = `
SELECT kind, uuid, cluster_name, server_name, project_name, parent_name, name, object FROM resources
WHERE true
%s
ORDER BY cluster_name, project_name, parent_name, name, server_name
`
		var err error
		var filterExpression *vm.Program
		var whereClause []string
		var args []any

		type Env struct {
			Kind        string         `expr:"kind"`
			ClusterName string         `expr:"cluster_name"`
			ServerName  string         `expr:"server_name"`
			ProjectName string         `expr:"project_name"`
			ParentName  string         `expr:"parent_name"`
			Name        string         `expr:"name"`
			Object      map[string]any `expr:"object"`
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

		if filter.Kinds != nil {
			kinds := make([]string, 0, len(filter.Kinds))
			for _, kind := range filter.Kinds {
				kinds = append(kinds, "?")
				args = append(args, kind)
			}

			whereClause = append(whereClause, fmt.Sprintf(` AND kind IN (%s)`, strings.Join(kinds, ", ")))
		}

		if len(filter.Clusters) > 0 {
			clusters := make([]string, 0, len(filter.Clusters))
			for _, cluster := range filter.Clusters {
				clusters = append(clusters, "?")
				args = append(args, cluster)
			}

			whereClause = append(whereClause, fmt.Sprintf(` AND cluster_name IN (%s)`, strings.Join(clusters, ", ")))
		}

		if len(filter.Servers) > 0 {
			servers := make([]string, 0, len(filter.Servers))
			for _, server := range filter.Servers {
				servers = append(servers, "?")
				args = append(args, server)
			}

			serverIsNil := ``
			if filter.ServerIncludeNull {
				serverIsNil += ` OR server_name IS NULL`
			}

			whereClause = append(whereClause, fmt.Sprintf(` AND (server_name IN (%s)%s)`, strings.Join(servers, ", "), serverIsNil))
		}

		if len(filter.Projects) > 0 {
			projects := make([]string, 0, len(filter.Projects))
			for _, project := range filter.Projects {
				projects = append(projects, "?")
				args = append(args, project)
			}

			projectIsNil := ``
			if filter.ProjectIncludeNull {
				projectIsNil += ` OR project_name IS NULL`
			}

			whereClause = append(whereClause, fmt.Sprintf(` AND (project_name IN (%s)%s)`, strings.Join(projects, ", "), projectIsNil))
		}

		if len(filter.Parents) > 0 {
			parents := make([]string, 0, len(filter.Parents))
			for _, parent := range filter.Parents {
				parents = append(parents, "?")
				args = append(args, parent)
			}

			parentIsNil := ``
			if filter.ParentIncludeNull {
				parentIsNil += ` OR parent_name IS NULL`
			}

			whereClause = append(whereClause, fmt.Sprintf(` AND (parent_name IN (%s)%s)`, strings.Join(parents, ", "), parentIsNil))
		}

		sqlStmtComplete := fmt.Sprintf(sqlStmt, strings.Join(whereClause, " "))

		rows, err := r.db.QueryContext(ctx, sqlStmtComplete, args...)
		if err != nil {
			return nil, sqlite.MapErr(err)
		}

		defer func() { _ = rows.Close() }()

		inventoryAggregatesMap := make(map[string]inventory.InventoryAggregate)
		serversMap := make(map[string]map[string]struct{})
		for rows.Next() {
			var ok bool

			inventoryResource, err := scanInventoryResource(rows)
			if err != nil {
				return nil, sqlite.MapErr(err)
			}

			if filter.Expression != nil {
				object := map[string]any{}
				err = json.Unmarshal(inventoryResource.Object, &object)
				if err != nil {
					return nil, err
				}

				// The result of a filter on a secret would reveal the secret.
				redact.Value(object)

				result, err := expr.Run(
					filterExpression,
					Env{
						Kind:        inventoryResource.Kind,
						ClusterName: inventoryResource.ClusterName,
						ServerName:  ptr.From(inventoryResource.ServerName),
						ProjectName: ptr.From(inventoryResource.ProjectName),
						ParentName:  ptr.From(inventoryResource.ParentName),
						Name:        inventoryResource.Name,
						Object:      object,
					},
				)
				if err != nil {
					return nil, err
				}

				if !result.(bool) {
					continue
				}
			}

			inventoryAggregate, ok := inventoryAggregatesMap[inventoryResource.ClusterName]
			if !ok {
				inventoryAggregate.Cluster = inventoryResource.ClusterName
				serversMap[inventoryResource.ClusterName] = make(map[string]struct{})
			}

			if inventoryResource.ServerName != nil {
				serversMap[inventoryResource.ClusterName][ptr.From(inventoryResource.ServerName)] = struct{}{}
			}

			switch inventoryResource.Kind {
			case "image":
				var object incusapi.Image
				err := json.Unmarshal(inventoryResource.Object, &object)
				if err != nil {
					return nil, err
				}

				image := inventory.Image{
					UUID:        inventoryResource.UUID,
					Cluster:     inventoryResource.ClusterName,
					ProjectName: ptr.From(inventoryResource.ProjectName),
					Name:        inventoryResource.Name,
					Object: inventory.IncusImageWrapper{
						Image: object,
					},
				}

				inventoryAggregate.Images = append(inventoryAggregate.Images, image)

			case "instance":
				var object incusapi.InstanceFull
				err := json.Unmarshal(inventoryResource.Object, &object)
				if err != nil {
					return nil, err
				}

				instance := inventory.Instance{
					UUID:        inventoryResource.UUID,
					Cluster:     inventoryResource.ClusterName,
					ProjectName: ptr.From(inventoryResource.ProjectName),
					Server:      ptr.From(inventoryResource.ServerName),
					Name:        inventoryResource.Name,
					Object: inventory.IncusInstanceFullWrapper{
						InstanceFull: object,
					},
				}

				inventoryAggregate.Instances = append(inventoryAggregate.Instances, instance)

			case "network":
				var object incusapi.Network
				err := json.Unmarshal(inventoryResource.Object, &object)
				if err != nil {
					return nil, err
				}

				network := inventory.Network{
					UUID:        inventoryResource.UUID,
					Cluster:     inventoryResource.ClusterName,
					ProjectName: ptr.From(inventoryResource.ProjectName),
					Name:        inventoryResource.Name,
					Object: inventory.IncusNetworkWrapper{
						Network: object,
					},
				}

				inventoryAggregate.Networks = append(inventoryAggregate.Networks, network)

			case "network_acl":
				var object incusapi.NetworkACL
				err := json.Unmarshal(inventoryResource.Object, &object)
				if err != nil {
					return nil, err
				}

				networkACL := inventory.NetworkACL{
					UUID:        inventoryResource.UUID,
					Cluster:     inventoryResource.ClusterName,
					ProjectName: ptr.From(inventoryResource.ProjectName),
					Name:        inventoryResource.Name,
					Object: inventory.IncusNetworkACLWrapper{
						NetworkACL: object,
					},
				}

				inventoryAggregate.NetworkACLs = append(inventoryAggregate.NetworkACLs, networkACL)

			case "network_address_set":
				var object incusapi.NetworkAddressSet
				err := json.Unmarshal(inventoryResource.Object, &object)
				if err != nil {
					return nil, err
				}

				networkAddressSet := inventory.NetworkAddressSet{
					UUID:        inventoryResource.UUID,
					Cluster:     inventoryResource.ClusterName,
					ProjectName: ptr.From(inventoryResource.ProjectName),
					Name:        inventoryResource.Name,
					Object: inventory.IncusNetworkAddressSetWrapper{
						NetworkAddressSet: object,
					},
				}

				inventoryAggregate.NetworkAddressSets = append(inventoryAggregate.NetworkAddressSets, networkAddressSet)

			case "network_forward":
				var object incusapi.NetworkForward
				err := json.Unmarshal(inventoryResource.Object, &object)
				if err != nil {
					return nil, err
				}

				networkForward := inventory.NetworkForward{
					UUID:        inventoryResource.UUID,
					Cluster:     inventoryResource.ClusterName,
					ProjectName: ptr.From(inventoryResource.ProjectName),
					NetworkName: ptr.From(inventoryResource.ParentName),
					Name:        inventoryResource.Name,
					Object: inventory.IncusNetworkForwardWrapper{
						NetworkForward: object,
					},
				}

				inventoryAggregate.NetworkForwards = append(inventoryAggregate.NetworkForwards, networkForward)

			case "network_integration":
				var object incusapi.NetworkIntegration
				err := json.Unmarshal(inventoryResource.Object, &object)
				if err != nil {
					return nil, err
				}

				networkIntegration := inventory.NetworkIntegration{
					UUID:    inventoryResource.UUID,
					Cluster: inventoryResource.ClusterName,
					Name:    inventoryResource.Name,
					Object: inventory.IncusNetworkIntegrationWrapper{
						NetworkIntegration: object,
					},
				}

				inventoryAggregate.NetworkIntegrations = append(inventoryAggregate.NetworkIntegrations, networkIntegration)

			case "network_load_balancer":
				var object incusapi.NetworkLoadBalancer
				err := json.Unmarshal(inventoryResource.Object, &object)
				if err != nil {
					return nil, err
				}

				networkLoadBalancer := inventory.NetworkLoadBalancer{
					UUID:        inventoryResource.UUID,
					Cluster:     inventoryResource.ClusterName,
					ProjectName: ptr.From(inventoryResource.ProjectName),
					NetworkName: ptr.From(inventoryResource.ParentName),
					Name:        inventoryResource.Name,
					Object: inventory.IncusNetworkLoadBalancerWrapper{
						NetworkLoadBalancer: object,
					},
				}

				inventoryAggregate.NetworkLoadBalancers = append(inventoryAggregate.NetworkLoadBalancers, networkLoadBalancer)

			case "network_peer":
				var object incusapi.NetworkPeer
				err := json.Unmarshal(inventoryResource.Object, &object)
				if err != nil {
					return nil, err
				}

				networkPeer := inventory.NetworkPeer{
					UUID:        inventoryResource.UUID,
					Cluster:     inventoryResource.ClusterName,
					ProjectName: ptr.From(inventoryResource.ProjectName),
					NetworkName: ptr.From(inventoryResource.ParentName),
					Name:        inventoryResource.Name,
					Object: inventory.IncusNetworkPeerWrapper{
						NetworkPeer: object,
					},
				}

				inventoryAggregate.NetworkPeers = append(inventoryAggregate.NetworkPeers, networkPeer)

			case "network_zone":
				var object incusapi.NetworkZone
				err := json.Unmarshal(inventoryResource.Object, &object)
				if err != nil {
					return nil, err
				}

				networkZone := inventory.NetworkZone{
					UUID:        inventoryResource.UUID,
					Cluster:     inventoryResource.ClusterName,
					ProjectName: ptr.From(inventoryResource.ProjectName),
					Name:        inventoryResource.Name,
					Object: inventory.IncusNetworkZoneWrapper{
						NetworkZone: object,
					},
				}

				inventoryAggregate.NetworkZones = append(inventoryAggregate.NetworkZones, networkZone)

			case "profile":
				var object incusapi.Profile
				err := json.Unmarshal(inventoryResource.Object, &object)
				if err != nil {
					return nil, err
				}

				profile := inventory.Profile{
					UUID:        inventoryResource.UUID,
					Cluster:     inventoryResource.ClusterName,
					ProjectName: ptr.From(inventoryResource.ProjectName),
					Name:        inventoryResource.Name,
					Object: inventory.IncusProfileWrapper{
						Profile: object,
					},
				}

				inventoryAggregate.Profiles = append(inventoryAggregate.Profiles, profile)

			case "project":
				var object incusapi.Project
				err := json.Unmarshal(inventoryResource.Object, &object)
				if err != nil {
					return nil, err
				}

				project := inventory.Project{
					UUID:    inventoryResource.UUID,
					Cluster: inventoryResource.ClusterName,
					Name:    inventoryResource.Name,
					Object: inventory.IncusProjectWrapper{
						Project: object,
					},
				}

				inventoryAggregate.Projects = append(inventoryAggregate.Projects, project)

			case "storage_bucket":
				var object incusapi.StorageBucketFull
				err := json.Unmarshal(inventoryResource.Object, &object)
				if err != nil {
					return nil, err
				}

				storageBucket := inventory.StorageBucket{
					UUID:            inventoryResource.UUID,
					Cluster:         inventoryResource.ClusterName,
					ProjectName:     ptr.From(inventoryResource.ProjectName),
					StoragePoolName: ptr.From(inventoryResource.ParentName),
					Server:          inventoryResource.ServerName,
					Name:            inventoryResource.Name,
					Object: inventory.IncusStorageBucketFullWrapper{
						StorageBucketFull: object,
					},
				}

				inventoryAggregate.StorageBuckets = append(inventoryAggregate.StorageBuckets, storageBucket)

			case "storage_pool":
				var object incusapi.StoragePool
				err := json.Unmarshal(inventoryResource.Object, &object)
				if err != nil {
					return nil, err
				}

				storagePool := inventory.StoragePool{
					UUID:    inventoryResource.UUID,
					Cluster: inventoryResource.ClusterName,
					Name:    inventoryResource.Name,
					Object: inventory.IncusStoragePoolWrapper{
						StoragePool: object,
					},
				}

				inventoryAggregate.StoragePools = append(inventoryAggregate.StoragePools, storagePool)

			case "storage_volume":
				var object incusapi.StorageVolumeFull
				err := json.Unmarshal(inventoryResource.Object, &object)
				if err != nil {
					return nil, err
				}

				storageVolume := inventory.StorageVolume{
					UUID:            inventoryResource.UUID,
					Cluster:         inventoryResource.ClusterName,
					ProjectName:     ptr.From(inventoryResource.ProjectName),
					StoragePoolName: ptr.From(inventoryResource.ParentName),
					Server:          inventoryResource.ServerName,
					Name:            inventoryResource.Name,
					Object: inventory.IncusStorageVolumeFullWrapper{
						StorageVolumeFull: object,
					},
				}

				inventoryAggregate.StorageVolumes = append(inventoryAggregate.StorageVolumes, storageVolume)

			default:
				return nil, fmt.Errorf("Unknown inventory resource kind %q", inventoryResource.Kind)
			}

			inventoryAggregatesMap[inventoryResource.ClusterName] = inventoryAggregate
		}

		if rows.Err() != nil {
			return nil, sqlite.MapErr(rows.Err())
		}

		inventoryAggregates := make(inventory.InventoryAggregates, 0, len(inventoryAggregatesMap))
		for _, inventoryAgregate := range maps.OrderedByKey(inventoryAggregatesMap) {
			servers := make([]string, 0, len(serversMap[inventoryAgregate.Cluster]))
			for server := range maps.OrderedByKey(serversMap[inventoryAgregate.Cluster]) {
				servers = append(servers, server)
			}

			inventoryAgregate.Servers = servers
			inventoryAggregates = append(inventoryAggregates, inventoryAgregate)
		}

		return inventoryAggregates, nil
	})
}

func scanInventoryResource(row interface{ Scan(dest ...any) error }) (InventoryResource, error) {
	var resourceItem InventoryResource

	err := row.Scan(
		&resourceItem.Kind,
		&resourceItem.UUID,
		&resourceItem.ClusterName,
		&resourceItem.ServerName,
		&resourceItem.ProjectName,
		&resourceItem.ParentName,
		&resourceItem.Name,
		&resourceItem.Object,
	)
	if err != nil {
		return InventoryResource{}, sqlite.MapErr(err)
	}

	return resourceItem, nil
}

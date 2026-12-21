package inventory

import (
	"slices"

	incusapi "github.com/lxc/incus/v7/shared/api"

	"github.com/FuturFusion/operations-center/internal/util/redact"
)

// Every caller can read the inventory. So Operations Center replaces the
// secrets of a resource before it stores the resource.

func networkWithoutSecrets(network incusapi.Network) incusapi.Network {
	network.Config = redact.Config(network.Config)

	return network
}

func networkIntegrationWithoutSecrets(networkIntegration incusapi.NetworkIntegration) incusapi.NetworkIntegration {
	networkIntegration.Config = redact.Config(networkIntegration.Config)

	return networkIntegration
}

func networkZoneWithoutSecrets(networkZone incusapi.NetworkZone) incusapi.NetworkZone {
	networkZone.Config = redact.Config(networkZone.Config)

	return networkZone
}

func storagePoolWithoutSecrets(storagePool incusapi.StoragePool) incusapi.StoragePool {
	storagePool.Config = redact.Config(storagePool.Config)

	return storagePool
}

func storageBucketWithoutSecrets(storageBucket incusapi.StorageBucketFull) incusapi.StorageBucketFull {
	storageBucket.Config = redact.Config(storageBucket.Config)

	storageBucket.Keys = slices.Clone(storageBucket.Keys)
	for i := range storageBucket.Keys {
		storageBucket.Keys[i].SecretKey = redact.ConfigValue("secret-key", storageBucket.Keys[i].SecretKey)
	}

	return storageBucket
}

// WithoutSecrets returns a copy of m with the secret values in the config and
// the devices of the instance and its snapshots replaced.
func (m Instance) WithoutSecrets() Instance {
	instance := m.Object.InstanceFull

	instance.Config = redact.Config(instance.Config)
	instance.ExpandedConfig = redact.Config(instance.ExpandedConfig)
	instance.Devices = devicesWithoutSecrets(instance.Devices)
	instance.ExpandedDevices = devicesWithoutSecrets(instance.ExpandedDevices)

	instance.Snapshots = slices.Clone(instance.Snapshots)
	for i, snapshot := range instance.Snapshots {
		snapshot.Config = redact.Config(snapshot.Config)
		snapshot.ExpandedConfig = redact.Config(snapshot.ExpandedConfig)
		snapshot.Devices = devicesWithoutSecrets(snapshot.Devices)
		snapshot.ExpandedDevices = devicesWithoutSecrets(snapshot.ExpandedDevices)
		instance.Snapshots[i] = snapshot
	}

	m.Object = IncusInstanceFullWrapper{instance}

	return m
}

// WithoutSecrets returns a copy of m with the secret values in the config and
// the devices of the profile replaced.
func (m Profile) WithoutSecrets() Profile {
	profile := m.Object.Profile

	profile.Config = redact.Config(profile.Config)
	profile.Devices = devicesWithoutSecrets(profile.Devices)

	m.Object = IncusProfileWrapper{profile}

	return m
}

// WithoutSecrets returns a copy of a with the secret values of the instances
// and the profiles replaced.
func (a InventoryAggregates) WithoutSecrets() InventoryAggregates {
	result := make(InventoryAggregates, 0, len(a))
	for _, aggregate := range a {
		aggregate.Instances = withoutSecrets(aggregate.Instances, Instance.WithoutSecrets)
		aggregate.Profiles = withoutSecrets(aggregate.Profiles, Profile.WithoutSecrets)
		result = append(result, aggregate)
	}

	return result
}

func withoutSecrets[S ~[]E, E any](items S, withoutSecrets func(E) E) S {
	if items == nil {
		return nil
	}

	result := make(S, 0, len(items))
	for _, item := range items {
		result = append(result, withoutSecrets(item))
	}

	return result
}

func devicesWithoutSecrets(devices incusapi.DevicesMap) incusapi.DevicesMap {
	if devices == nil {
		return nil
	}

	result := make(incusapi.DevicesMap, len(devices))
	for name, device := range devices {
		result[name] = redact.Config(device)
	}

	return result
}

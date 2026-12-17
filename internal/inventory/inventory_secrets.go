package inventory

import (
	"slices"

	incusapi "github.com/lxc/incus/v7/shared/api"

	"github.com/FuturFusion/operations-center/internal/util/redact"
)

// The inventory is readable for every caller, so secrets are replaced before a
// resource is stored.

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

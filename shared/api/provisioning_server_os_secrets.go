package api

import (
	"errors"
	"maps"
	"slices"

	incusosapi "github.com/lxc/incus-os/incus-osd/api"
)

// Redacted returns a copy of h with the secrets replaced by [Redacted].
func (h OSData) Redacted() OSData {
	h.Network = RedactedSystemNetwork(h.Network)

	h.Security.Config.EncryptionRecoveryKeys = slices.Clone(h.Security.Config.EncryptionRecoveryKeys)
	h.Security.State.DriveRecoveryKeys = maps.Clone(h.Security.State.DriveRecoveryKeys)
	h.Security.State.PoolRecoveryKeys = maps.Clone(h.Security.State.PoolRecoveryKeys)
	walkSystemSecuritySecrets(&h.Security, redactString)

	return h
}

// RedactedSystemNetwork returns a copy of n with the secrets replaced by
// [Redacted].
func RedactedSystemNetwork(n ServerSystemNetwork) ServerSystemNetwork {
	n = cloneSystemNetworkSecrets(n)
	walkSystemNetworkSecrets(&n, redactString)

	return n
}

// cloneSystemNetworkSecrets returns a copy of n, which shares no secret with n.
func cloneSystemNetworkSecrets(n ServerSystemNetwork) ServerSystemNetwork {
	if n.Config == nil {
		return n
	}

	config := *n.Config
	n.Config = &config

	config.Interfaces = slices.Clone(config.Interfaces)
	for i := range config.Interfaces {
		config.Interfaces[i].Ethernet = clonePointer(config.Interfaces[i].Ethernet)
	}

	config.Bonds = slices.Clone(config.Bonds)
	for i := range config.Bonds {
		config.Bonds[i].Ethernet = clonePointer(config.Bonds[i].Ethernet)
	}

	config.Wireguard = slices.Clone(config.Wireguard)
	for i := range config.Wireguard {
		config.Wireguard[i].Peers = slices.Clone(config.Wireguard[i].Peers)
	}

	config.Proxy = clonePointer(config.Proxy)
	if config.Proxy != nil {
		config.Proxy.Servers = maps.Clone(config.Proxy.Servers)
	}

	return n
}

// ValidateSystemNetworkNotRedacted returns an error, if a secret of n is
// [Redacted].
func ValidateSystemNetworkNotRedacted(n ServerSystemNetwork) error {
	n = cloneSystemNetworkSecrets(n)

	var redacted bool
	walkSystemNetworkSecrets(&n, func(value string) string {
		redacted = redacted || value == Redacted
		return value
	})

	if redacted {
		return errors.New("A secret of the network configuration is " + Redacted + ", which replaces a hidden secret")
	}

	return nil
}

// walkSystemNetworkSecrets replaces every secret of n with the result of fn.
func walkSystemNetworkSecrets(n *ServerSystemNetwork, fn func(value string) string) {
	if n.Config == nil {
		return
	}

	for _, iface := range n.Config.Interfaces {
		walkEthernetSecrets(iface.Ethernet, fn)
	}

	for _, bond := range n.Config.Bonds {
		walkEthernetSecrets(bond.Ethernet, fn)
	}

	for i := range n.Config.Wireguard {
		wireguard := &n.Config.Wireguard[i]
		wireguard.PrivateKey = fn(wireguard.PrivateKey)

		for j := range wireguard.Peers {
			wireguard.Peers[j].PresharedKey = fn(wireguard.Peers[j].PresharedKey)
		}
	}

	if n.Config.Proxy != nil {
		for name, server := range n.Config.Proxy.Servers {
			server.Password = fn(server.Password)
			n.Config.Proxy.Servers[name] = server
		}
	}
}

func walkEthernetSecrets(ethernet *incusosapi.SystemNetworkEthernet, fn func(value string) string) {
	if ethernet == nil {
		return
	}

	ethernet.WakeOnLANPassword = fn(ethernet.WakeOnLANPassword)
}

// walkSystemSecuritySecrets replaces every secret of s with the result of fn.
func walkSystemSecuritySecrets(s *ServerSystemSecurity, fn func(value string) string) {
	for i, key := range s.Config.EncryptionRecoveryKeys {
		s.Config.EncryptionRecoveryKeys[i] = fn(key)
	}

	for name, key := range s.State.DriveRecoveryKeys {
		s.State.DriveRecoveryKeys[name] = fn(key)
	}

	for name, key := range s.State.PoolRecoveryKeys {
		s.State.PoolRecoveryKeys[name] = fn(key)
	}
}

func clonePointer[T any](p *T) *T {
	if p == nil {
		return nil
	}

	clone := *p

	return &clone
}

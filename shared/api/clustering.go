package api

import (
	"encoding/base64"
	"encoding/json"
	"time"
)

// ClusterMember is a member of the Operations Center cluster.
type ClusterMember struct {
	// Name of the member.
	// Example: m1
	Name string `json:"name" yaml:"name"`

	// Address for the communication between the members.
	// Example: 192.0.2.11:8443
	Address string `json:"address" yaml:"address"`

	// Roles of the member in the database cluster.
	// Example: ["voter"]
	Roles []string `json:"roles" yaml:"roles"`

	// Time of the last heartbeat of the member.
	LastHeartbeat time.Time `json:"last_heartbeat" yaml:"last_heartbeat"`

	// True if the member is the leader.
	Leader bool `json:"leader" yaml:"leader"`

	// True if the member missed its heartbeats for longer than the offline
	// threshold.
	Offline bool `json:"offline" yaml:"offline"`

	// Number of file sets that only this member stores. A file set is the files of
	// an update, an image version or a cluster artifact.
	FileSets int `json:"file_sets" yaml:"file_sets"`
}

// ClusterMemberMoveFilesPost moves the files of a cluster member to another one.
//
// swagger:model
type ClusterMemberMoveFilesPost struct {
	// Name of the member that takes over the files.
	Target string `json:"target" yaml:"target"`
}

// ClusterBootstrapPost enables clustering with this Operations Center as the first member.
//
// swagger:model
type ClusterBootstrapPost struct {
	// Name of this member.
	// Example: m1
	ServerName string `json:"server_name" yaml:"server_name"`

	// Address for the communication between the members, in the form `<ip>:<port>`.
	// If empty, the `cluster_address` of the network settings is used.
	// It cannot be changed later.
	// Example: 192.0.2.11:8443
	ClusterAddress string `json:"cluster_address" yaml:"cluster_address"`
}

// ClusterJoinPost joins this Operations Center to an existing Operations Center cluster.
//
// swagger:model
type ClusterJoinPost struct {
	// Name of this member. It must match the name of the join token.
	// Example: m2
	ServerName string `json:"server_name" yaml:"server_name"`

	// Encoded join token.
	Token string `json:"token" yaml:"token"`

	// Address for the communication between the members, in the form `<ip>:<port>`.
	// If empty, the `cluster_address` of the network settings is used.
	// Example: 192.0.2.12:8443
	ClusterAddress string `json:"cluster_address" yaml:"cluster_address"`

	// Join even if this Operations Center manages servers or clusters. The join
	// discards them.
	Force bool `json:"force" yaml:"force"`
}

// ClusterTokenPost issues a join token for a new member.
//
// swagger:model
type ClusterTokenPost struct {
	// Name of the new member.
	// Example: m2
	ServerName string `json:"server_name" yaml:"server_name"`

	// Time until the token expires, as a Go duration. Defaults to 3h.
	// Example: 24h
	Expiry string `json:"expiry" yaml:"expiry"`
}

// ClusterJoinToken is a join token for a new member.
type ClusterJoinToken struct {
	// Name of the new member.
	// Example: m2
	ServerName string `json:"server_name" yaml:"server_name"`

	// Secret of the token.
	Secret string `json:"secret" yaml:"secret"`

	// Fingerprint of the certificate of the Operations Center cluster.
	ClusterFingerprint string `json:"cluster_fingerprint" yaml:"cluster_fingerprint"`

	// Addresses of the members.
	// Example: ["192.0.2.11:8443"]
	ClusterAddresses []string `json:"cluster_addresses" yaml:"cluster_addresses"`

	// Time when the token expires.
	ExpirationDate time.Time `json:"expiration_date" yaml:"expiration_date"`
}

type ClusterAcceptPost struct {
	ServerName    string      `json:"server_name" yaml:"server_name"`
	Address       string      `json:"address" yaml:"address"`
	SchemaVersion int         `json:"schema_version" yaml:"schema_version"`
	APIVersion    int         `json:"api_version" yaml:"api_version"`
	Architecture  int         `json:"architecture" yaml:"architecture"`
	Certificate   Certificate `json:"certificate" yaml:"certificate"`
}

type ServerCertificate struct {
	ServerName  string      `json:"server_name" yaml:"server_name"`
	Certificate Certificate `json:"certificate" yaml:"certificate"`
}

func (c ClusterJoinToken) String() (string, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}

	return base64.RawURLEncoding.EncodeToString(b), nil
}

func DecodeJoinToken(token string) (*ClusterJoinToken, error) {
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return nil, err
	}

	var obj ClusterJoinToken
	err = json.Unmarshal(b, &obj)
	if err != nil {
		return nil, err
	}

	return &obj, nil
}

type ClusterTrustPost struct {
	CandidateServerCertificate string `json:"candidate_server_certificate" yaml:"candidate_server_certificate"`
	ClusterJoinToken           string `json:"cluster_join_token" yaml:"cluster_join_token"`
}

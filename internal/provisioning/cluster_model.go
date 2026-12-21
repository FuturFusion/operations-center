package provisioning

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	incusapi "github.com/lxc/incus/v7/shared/api"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/shared/api"
)

//
//generate-expr: Cluster

type Cluster struct {
	ID                    int64                   `json:"-"`
	UUID                  uuid.UUID               `json:"-"                       db:"omit=update"`
	Name                  string                  `json:"name"                    db:"primary=yes"`
	ConnectionURL         string                  `json:"connection_url"`
	Certificate           *string                 `json:"certificate"`
	Fingerprint           string                  `json:"fingerprint"             db:"ignore"`
	Status                api.ClusterStatus       `json:"status"`
	UpdateStatus          api.ClusterUpdateStatus `json:"update_status"`
	ServerNames           []string                `json:"server_names"            db:"ignore"`
	ServerType            api.ServerType          `json:"server_type"             db:"ignore"`
	ServicesConfig        map[string]any          `json:"services_config"         db:"ignore"`
	ApplicationSeedConfig map[string]any          `json:"application_seed_config" db:"ignore"`
	Channel               string                  `json:"channel"                 db:"join=channels.name"`
	Description           string                  `json:"description"`
	Properties            api.ConfigMap           `json:"properties"`
	Config                api.ClusterConfig       `json:"config"`
	LastUpdated           time.Time               `json:"last_updated"            db:"update_timestamp"`
}

const nameProhibitedCharacters = `\/:*?"<>|`

// ValidateClusterName checks, that name is a valid cluster name.
// The name is used as directory name, so "." and ".." are not allowed.
func ValidateClusterName(name string) error {
	if name == "" {
		return domain.NewValidationErrf("Invalid cluster, name can not be empty")
	}

	if strings.ContainsAny(name, nameProhibitedCharacters) {
		return domain.NewValidationErrf("Invalid cluster, name can not contain any of %q", nameProhibitedCharacters)
	}

	if name == "." || name == ".." {
		return domain.NewValidationErrf("Invalid cluster, name can not be %q", name)
	}

	return nil
}

func (c Cluster) Validate() error {
	err := ValidateClusterName(c.Name)
	if err != nil {
		return err
	}

	_, err = url.Parse(c.ConnectionURL)
	if err != nil {
		return domain.NewValidationErrf("Invalid cluster, connection URL is not valid: %v", err)
	}

	if c.Channel == "" {
		return domain.NewValidationErrf("Invalid cluster, channel can not be empty")
	}

	if c.Config.RollingRestart.PostRestoreDelay != "" {
		_, err = time.ParseDuration(c.Config.RollingRestart.PostRestoreDelay)
		if err != nil {
			return domain.NewValidationErrf("Invalid cluster, cluster config for rolling restart post restore delay needs to be a valid time duration")
		}
	}

	if c.Config.RollingRestart.RestoreMode != "" && c.Config.RollingRestart.RestoreMode != "skip" {
		return domain.NewValidationErrf(`Invalid cluster, cluster config for rolling restart restore mode is invalid, only "" and "skip" are supported.`)
	}

	return nil
}

func (c Cluster) ValidateCreate() error {
	err := c.Validate()
	if err != nil {
		return err
	}

	if len(c.ServerNames) == 0 {
		return domain.NewValidationErrf("Invalid cluster, list of server names can not be empty")
	}

	// Cluster create accepts every server type, also the `incus` application on Hypervisor OS.
	// TODO: Revisit. Operations Center may only manage servers with the same OS as itself in the future.
	if c.ServerType == api.ServerTypeUnknown || c.ServerType == "" {
		return domain.NewValidationErrf("Invalid cluster definition, server type can not be %q", c.ServerType)
	}

	body, err := json.Marshal(c.ApplicationSeedConfig)
	if err != nil {
		return domain.NewValidationErrf("Invalid cluster definition, failed to marshal application seed config: %v", err)
	}

	preseed := incusapi.InitLocalPreseed{
		ServerPut: incusapi.ServerPut{
			Config: map[string]string{},
		},
	}

	err = json.Unmarshal(body, &preseed)
	if err != nil {
		return domain.NewValidationErrf("Invalid cluster definition, failed to unmarshal application seed config as Incus local init preseed: %v", err)
	}

	err = ValidatePreseedIdentifiers(preseed)
	if err != nil {
		return fmt.Errorf("Invalid cluster definition, application seed config is not valid: %w", err)
	}

	err = validateProfileDevices(preseed.Profiles)
	if err != nil {
		return fmt.Errorf("Invalid cluster definition, application seed config is not valid: %w", err)
	}

	return nil
}

func validateProfileDevices(profiles []incusapi.InitProfileProjectPost) error {
	for _, profile := range profiles {
		// Sort the names to always return the same error.
		for _, name := range slices.Sorted(maps.Keys(profile.Devices)) {
			if profile.Devices[name]["type"] == "" {
				return domain.NewValidationErrf("Invalid device %q in profile %q, type can not be empty", name, profile.Name)
			}
		}
	}

	return nil
}

// ValidateIdentifier returns a validation error if name is not a valid
// OpenTofu identifier. The Terraform provisioner uses these names in resource
// labels and in unquoted references.
func ValidateIdentifier(kind string, name string) error {
	if !hclsyntax.ValidIdentifier(name) {
		return domain.NewValidationErrf("Invalid %s name %q, the name must start with a letter or underscore and contain only letters, digits, underscores or dashes", kind, name)
	}

	return nil
}

// validatePrefixedIdentifier checks the resource label "<prefix>_<name>". The
// name itself can start with a digit, because the prefix comes first.
func validatePrefixedIdentifier(kind string, prefix string, name string) error {
	if prefix == "" {
		return ValidateIdentifier(kind, name)
	}

	if name == "" || !hclsyntax.ValidIdentifier(prefix+"_"+name) {
		return domain.NewValidationErrf("Invalid %s name %q, the name must not be empty. It can contain only letters, digits, underscores or dashes", kind, name)
	}

	return nil
}

// ValidatePreseedIdentifiers checks all names in the preseed, which the
// Terraform provisioner uses in resource labels. It returns the first error.
func ValidatePreseedIdentifiers(preseed incusapi.InitLocalPreseed) error {
	type entity struct {
		kind   string
		prefix string
		name   string
	}

	var entities []entity
	add := func(kind string, name string) {
		entities = append(entities, entity{kind: kind, name: name})
	}

	// Validate the prefix first. Otherwise, the error blames the wrong name.
	addInProject := func(kind string, project string, name string) {
		if project != "" {
			add(kind+" project", project)
		}

		entities = append(entities, entity{kind: kind, prefix: project, name: name})
	}

	for _, project := range preseed.Projects {
		add("project", project.Name)
	}

	for _, network := range preseed.Networks {
		addInProject("network", network.Project, network.Name)
	}

	for _, pool := range preseed.StoragePools {
		add("storage pool", pool.Name)
	}

	for _, volume := range preseed.StorageVolumes {
		addInProject("storage volume", volume.Project, volume.Name)
	}

	for _, profile := range preseed.Profiles {
		addInProject("profile", profile.Project, profile.Name)
	}

	for _, clusterGroup := range preseed.ClusterGroups {
		add("cluster group", clusterGroup.Name)
	}

	for _, certificate := range preseed.Certificates {
		add("certificate", certificate.Name)
	}

	for _, e := range entities {
		err := validatePrefixedIdentifier(e.kind, e.prefix, e.name)
		if err != nil {
			return err
		}
	}

	return validateClusterGroupMembers(preseed.ClusterGroups)
}

// Members are server names, which can contain characters that are not valid
// in a resource label. Resource labels must be unique across all cluster
// groups, because a label is "<group>_<member>".
func validateClusterGroupMembers(clusterGroups []incusapi.ClusterGroupsPost) error {
	type groupMember struct {
		group  string
		member string
	}

	labels := map[string]groupMember{}
	for _, clusterGroup := range clusterGroups {
		for _, member := range clusterGroup.Members {
			if member == "" {
				return domain.NewValidationErrf("Invalid cluster group member name %q in cluster group %q, the name must not be empty", member, clusterGroup.Name)
			}

			current := groupMember{group: clusterGroup.Name, member: member}
			label := ClusterGroupMemberLabel(clusterGroup.Name, member)
			other, ok := labels[label]
			switch {
			case ok && other == current:
				return domain.NewValidationErrf("Member %q is listed more than once in cluster group %q", member, clusterGroup.Name)

			case ok:
				return domain.NewValidationErrf("Invalid cluster group member %q in cluster group %q and member %q in cluster group %q, they map to the same resource label %q", other.member, other.group, member, clusterGroup.Name, label)
			}

			labels[label] = current
		}
	}

	return nil
}

// ClusterGroupMemberLabel returns the Terraform resource label for a member
// of a cluster group. It replaces every character that is not a letter, a
// digit, an underscore or a dash with an underscore.
func ClusterGroupMemberLabel(group string, member string) string {
	sanitized := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			return r

		default:
			return '_'
		}
	}, member)

	return group + "_" + sanitized
}

func (c Cluster) IsUpdateInProgress() bool {
	return c.UpdateStatus.InProgressStatus.InProgress != api.ClusterUpdateInProgressInactive
}

// IsUpdateRunning reports, if an operation is being carried out, unlike IsUpdateInProgress a failed one is not.
func (c Cluster) IsUpdateRunning() bool {
	return c.IsUpdateInProgress() && c.UpdateStatus.InProgressStatus.InProgress != api.ClusterUpdateInProgressError
}

type Clusters []Cluster

type ClusterFilter struct {
	Name       *string
	Expression *string `db:"ignore"`
}

func (f ClusterFilter) IsEmpty() bool {
	return f.Name == nil
}

func (f ClusterFilter) String() string {
	query := url.Values{}

	if f.Expression != nil {
		query.Add("filter", *f.Expression)
	}

	return query.Encode()
}

type ClusterEndpoint []Server

func (c ClusterEndpoint) GetConnectionURL() string {
	if len(c) == 0 {
		return ""
	}

	return c[0].GetConnectionURL()
}

func (c ClusterEndpoint) GetCertificate() string {
	if len(c) == 0 {
		return ""
	}

	return c[0].GetCertificate()
}

func (c ClusterEndpoint) GetServerName() (string, error) {
	if len(c) == 0 {
		return "", domain.NewErrorf(domain.ErrOperationNotPermitted, "", "The cluster does not have any servers")
	}

	return c[0].GetServerName()
}

func (c ClusterEndpoint) GetName() string {
	if len(c) == 0 {
		return ""
	}

	if c[0].Cluster == nil {
		return c[0].Name
	}

	return *c[0].Cluster
}

func (c ClusterEndpoint) GetEndpoints() iter.Seq[Endpoint] {
	return func(yield func(Endpoint) bool) {
		for _, server := range c {
			cont := yield(server)
			if !cont {
				return
			}
		}
	}
}

type ClusterProvisioningConfig struct {
	ClusterEndpoint ClusterEndpoint
	Servers         []Server

	Cluster Cluster

	NodeSpecificConfigKeys map[string]map[string]bool

	// TrustedClientCertificates holds the X509 PEM encoded client certificates
	// trusted by Operations Center, which the cluster does not yet trust. They
	// are added to the cluster, if the user did not provide their own set of
	// certificates in the application seed config of the cluster.
	TrustedClientCertificates []string

	// KnownTrustedClientCertificates holds the X509 PEM encoded client
	// certificates trusted by Operations Center, which the cluster does already
	// trust.
	KnownTrustedClientCertificates []string
}

type ClusterArtifact struct {
	ID          int64
	Cluster     string    `db:"primary=yes&join=clusters.name"`
	ClusterUUID uuid.UUID `db:"omit=create,update&join=clusters.uuid"`
	Name        string    `db:"primary=yes"`
	Description string
	Properties  api.ConfigMap
	Files       ClusterArtifactFiles
	MemberID    int64
	LastUpdated time.Time `db:"update_timestamp"`
}

type ClusterArtifactFile struct {
	Name     string
	MimeType string
	Size     int64
	Open     func() (io.ReadCloser, error) `db:"ignore"`
}

type ClusterArtifactFiles []ClusterArtifactFile

// Value implements the sql driver.Valuer interface.
func (c ClusterArtifactFiles) Value() (driver.Value, error) {
	files := make([]map[string]any, 0, len(c))

	for _, file := range c {
		files = append(files, map[string]any{
			"Name":     file.Name,
			"MimeType": file.MimeType,
			"Size":     file.Size,
		})
	}

	return json.Marshal(files)
}

// Scan implements the sql.Scanner interface.
func (c *ClusterArtifactFiles) Scan(value any) error {
	if value == nil {
		return fmt.Errorf("null is not a valid cluster artifact files")
	}

	switch v := value.(type) {
	case string:
		if len(v) == 0 {
			*c = ClusterArtifactFiles{}
			return nil
		}

		return json.Unmarshal([]byte(v), c)

	case []byte:
		if len(v) == 0 {
			*c = ClusterArtifactFiles{}
			return nil
		}

		return json.Unmarshal(v, c)

	default:
		return fmt.Errorf("type %T is not supported for cluster artifact files", value)
	}
}

type ClusterArtifacts []ClusterArtifact

type ClusterArtifactArchiveType struct {
	Ext        string
	MimeType   string
	Compressed bool
}

const (
	ClusterArtifactArchiveTypeExtZip = "zip"
)

var ClusterArtifactArchiveTypes = map[string]ClusterArtifactArchiveType{
	ClusterArtifactArchiveTypeExtZip: {
		Ext:        ClusterArtifactArchiveTypeExtZip,
		MimeType:   "application/zip",
		Compressed: true,
	},
}

type ClusterBulkUpdateLVMConfig = api.ClusterBulkUpdateLVMConfig

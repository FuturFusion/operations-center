package terraform

import (
	"testing"

	incusapi "github.com/lxc/incus/v7/shared/api"
	"github.com/stretchr/testify/require"

	securitytls "github.com/FuturFusion/operations-center/internal/security/tls"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
)

func Test_validateIdentifiers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		preseed           incusapi.InitLocalPreseed
		knownCertificates []securitytls.TrustedClientCertificate

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success - all valid",
			preseed: incusapi.InitLocalPreseed{
				Projects:       []incusapi.ProjectsPost{{Name: "internal"}},
				Networks:       []incusapi.InitNetworksProjectPost{{NetworksPost: incusapi.NetworksPost{Name: "incusbr0"}, Project: "internal"}},
				StoragePools:   []incusapi.StoragePoolsPost{{Name: "local"}},
				StorageVolumes: []incusapi.InitStorageVolumesProjectPost{{StorageVolumesPost: incusapi.StorageVolumesPost{Name: "backups"}}},
				Profiles:       []incusapi.InitProfileProjectPost{{ProfilesPost: incusapi.ProfilesPost{Name: "default"}}},
				ClusterGroups:  []incusapi.ClusterGroupsPost{{Name: "_group-1", ClusterGroupPut: incusapi.ClusterGroupPut{Members: []string{"server-1"}}}},
				Certificates:   []incusapi.CertificatesPost{{CertificatePut: incusapi.CertificatePut{Name: "oc-trusted-abc"}}},
			},
			knownCertificates: []securitytls.TrustedClientCertificate{{CertificatesPost: incusapi.CertificatesPost{CertificatePut: incusapi.CertificatePut{Name: "oc-trusted-def"}}}},

			assertErr: require.NoError,
		},
		{
			name: "error - preseed project name with quote",
			preseed: incusapi.InitLocalPreseed{
				Projects: []incusapi.ProjectsPost{{Name: `a"b`}},
			},
			knownCertificates: nil,

			assertErr: errassert.ValidationErrorContains(`Invalid project name "a\"b"`),
		},
		{
			name:              "error - known certificate name with quote",
			preseed:           incusapi.InitLocalPreseed{},
			knownCertificates: []securitytls.TrustedClientCertificate{{CertificatesPost: incusapi.CertificatesPost{CertificatePut: incusapi.CertificatePut{Name: `a"`}}}},

			assertErr: errassert.ValidationErrorContains(`Invalid certificate name "a\""`),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			err := validateIdentifiers(tc.preseed, tc.knownCertificates)

			// Assert
			tc.assertErr(t, err)
		})
	}
}

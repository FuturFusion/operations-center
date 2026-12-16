package provisioning

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
)

func TestCmdTokenGetImage_validateArgsAndFlags(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		applications []string

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:         "no applications",
			applications: []string{},

			assertErr: require.NoError,
		},
		{
			name:         "incus",
			applications: []string{"incus"},

			assertErr: require.NoError,
		},
		{
			name:         "incus-lts-7.0 with non-primary application",
			applications: []string{"incus-lts-7.0", "debug"},

			assertErr: require.NoError,
		},
		{
			name:         "migration-manager",
			applications: []string{"migration-manager"},

			assertErr: require.NoError,
		},
		{
			name:         "error - operations-center",
			applications: []string{"operations-center"},

			assertErr: errassert.Contains("Deploying operations-center through operations-center is not supported"),
		},
		{
			name:         "error - unknown application",
			applications: []string{"incus-lts-7.0", "invalid"},

			assertErr: errassert.Contains(`Invalid value for flag "--application": "invalid"`),
		},
		{
			name:         "error - no primary application",
			applications: []string{"debug"},

			assertErr: errassert.Contains("Exactly one primary application"),
		},
		{
			name:         "error - two primary applications",
			applications: []string{"incus", "incus-lts-7.0"},

			assertErr: errassert.Contains("Exactly one primary application"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			c := &cmdTokenGetImage{
				flagImageType:    "iso",
				flagArchitecture: "x86_64",
				flagApplications: tc.applications,
			}

			// Run test
			err := c.validateArgsAndFlags(&cobra.Command{}, []string{"id", "target"})

			// Assert
			tc.assertErr(t, err, "applications %v", tc.applications)
		})
	}
}

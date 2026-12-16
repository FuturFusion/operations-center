package domain_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
)

func TestIsApplicationNameIncusKind(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		want bool
	}{
		{
			name: "incus",

			want: true,
		},
		{
			name: "incus-lts-7.0",

			want: true,
		},
		{
			name: "operations-center",

			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := domain.IsApplicationNameIncusKind(tc.name)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestIsPrimaryApplication(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		want bool
	}{
		{
			name: "incus",

			want: true,
		},
		{
			name: "incus-lts-7.0",

			want: true,
		},
		{
			name: "operations-center",

			want: true,
		},
		{
			name: "migration-manager",

			want: true,
		},
		{
			name: "debug",

			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := domain.IsPrimaryApplication(tc.name)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestDeployablePrimaryApplications(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		applications func() []string

		want []string
	}{
		{
			name:         "not HypervisorOS",
			applications: domain.DeployablePrimaryApplications,

			want: []string{"incus", "incus-lts-7.0", "migration-manager", "operations-center"},
		},
		{
			name:         "HypervisorOS",
			applications: domain.DeployablePrimaryApplicationsHypervisorOS,

			want: []string{"incus-lts-7.0", "migration-manager", "operations-center"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := tc.applications()

			require.Equal(t, tc.want, got, "the first application is the default")
		})
	}
}

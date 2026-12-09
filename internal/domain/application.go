package domain

import "slices"

func IsApplicationNameIncusKind(name string) bool {
	switch name {
	case "incus", "incus-lts-7.0":
		return true

	default:
		return false
	}
}

var primaryApplications = []string{"incus", "incus-lts-7.0", "operations-center", "migration-manager"}

func IsPrimaryApplication(name string) bool {
	return slices.Contains(primaryApplications, name)
}

// DeployablePrimaryApplicationsIncusOS returns the primary applications, that
// Operations Center deploys if it runs on IncusOS. The first one is the default.
func DeployablePrimaryApplicationsIncusOS() []string {
	return []string{"incus", "incus-lts-7.0", "migration-manager", "operations-center"}
}

// DeployablePrimaryApplications returns the primary applications, that
// Operations Center deploys if it does not run on IncusOS. HypervisorOS does
// not provide incus. The first one is the default.
func DeployablePrimaryApplications() []string {
	return []string{"incus-lts-7.0", "migration-manager", "operations-center"}
}

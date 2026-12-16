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

// DeployablePrimaryApplications returns the primary applications that
// Operations Center deploys if it does not run on Hypervisor OS. The first one
// is the default.
func DeployablePrimaryApplications() []string {
	return []string{"incus", "incus-lts-7.0", "migration-manager", "operations-center"}
}

// DeployablePrimaryApplicationsHypervisorOS returns the primary applications
// that Operations Center deploys if it runs on Hypervisor OS. Hypervisor OS does
// not provide the `incus` application. The first one is the default.
func DeployablePrimaryApplicationsHypervisorOS() []string {
	return []string{"incus-lts-7.0", "migration-manager", "operations-center"}
}

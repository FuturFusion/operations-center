package api

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	hostenv "github.com/FuturFusion/operations-center/internal/environment"
	"github.com/FuturFusion/operations-center/internal/environment/mock"
)

func TestNewDaemon_deployableApplications(t *testing.T) {
	tests := []struct {
		name string
		os   hostenv.OS

		wantDeployableApplications []string
	}{
		{
			name: "IncusOS",
			os:   hostenv.OSIncusOS,

			wantDeployableApplications: []string{"incus", "incus-lts-7.0", "migration-manager", "operations-center"},
		},
		{
			name: "HypervisorOS",
			os:   hostenv.OSHypervisorOS,

			wantDeployableApplications: []string{"incus-lts-7.0", "migration-manager", "operations-center"},
		},
		{
			name: "other OS",
			os:   hostenv.OSOther,

			wantDeployableApplications: []string{"incus", "incus-lts-7.0", "migration-manager", "operations-center"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			tmpDir := t.TempDir()

			env := &mock.EnvironmentMock{
				OSFunc:                 func() hostenv.OS { return tc.os },
				HasIncusOSStateDirFunc: func() bool { return false },
				GetUnixSocketFunc:      func() string { return filepath.Join(tmpDir, "unix.socket") },
				VarDirFunc:             func() string { return tmpDir },
				CacheDirFunc:           func() string { return tmpDir },
				UsrShareDirFunc:        func() string { return tmpDir },
				ClusteredFunc:          func() bool { return false },
			}

			config.InitTest(t, env, nil)

			// Run test
			d := NewDaemon(t.Context(), env)

			// Assert
			require.Equal(t, tc.wantDeployableApplications, d.serverEnvironment().DeployableApplications, "deployable applications shown to clients")
		})
	}
}

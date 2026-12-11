package api

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/environment/mock"
)

func TestNewDaemon_deployableApplications(t *testing.T) {
	tests := []struct {
		name      string
		isIncusOS bool

		wantDeployableApplications []string
	}{
		{
			name:      "IncusOS",
			isIncusOS: true,

			wantDeployableApplications: []string{"incus", "incus-lts-7.0", "migration-manager", "operations-center"},
		},
		{
			name:      "other OS",
			isIncusOS: false,

			wantDeployableApplications: []string{"incus-lts-7.0", "migration-manager", "operations-center"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			tmpDir := t.TempDir()

			env := &mock.EnvironmentMock{
				IsIncusOSFunc:          func() bool { return tc.isIncusOS },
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

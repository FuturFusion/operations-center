package server_test

import (
	"context"
	"crypto/tls"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	repoMock "github.com/FuturFusion/operations-center/internal/provisioning/repo/mock"
	provisioningServer "github.com/FuturFusion/operations-center/internal/provisioning/server"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestServerService_BeginUpdateRunByCluster(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	// storedServer returns the server, as the repository returns it: without the
	// calculated fields of the version data.
	storedServer := func(inMaintenance api.InMaintenanceState, osNeedsReboot bool) provisioning.Server {
		return provisioning.Server{
			Name:         "one",
			Status:       api.ServerStatusReady,
			StatusDetail: api.ServerStatusDetailNone,
			VersionData: api.ServerVersionData{
				OS: api.OSVersionData{
					Version:     "1",
					VersionNext: "1",
					NeedsReboot: osNeedsReboot,
				},
				Applications: []api.ApplicationVersionData{
					{
						Name:          "incus",
						InMaintenance: inMaintenance,
					},
				},
			},
		}
	}

	evacuatedByRun := func(server provisioning.Server) provisioning.Server {
		server.StatusInternal.Update = &provisioning.ServerUpdate{EvacuatedByRun: true}

		return server
	}

	tests := []struct {
		name             string
		argRebootPending bool
		repoServer       provisioning.Server

		wantServerUpdate *provisioning.ServerUpdate
	}{
		{
			name:             "in service",
			argRebootPending: false,
			repoServer:       storedServer(api.NotInMaintenance, false),

			wantServerUpdate: &provisioning.ServerUpdate{StartedAt: now, RebootPending: false, KeepEvacuated: false, EvacuatedByRun: false},
		},
		{
			name:             "evacuated",
			argRebootPending: false,
			repoServer:       storedServer(api.InMaintenanceEvacuated, false),

			wantServerUpdate: &provisioning.ServerUpdate{StartedAt: now, RebootPending: false, KeepEvacuated: true, EvacuatedByRun: false},
		},
		{
			name:             "evacuated by an earlier run",
			argRebootPending: false,
			repoServer:       evacuatedByRun(storedServer(api.InMaintenanceEvacuated, false)),

			wantServerUpdate: &provisioning.ServerUpdate{StartedAt: now, RebootPending: false, KeepEvacuated: false, EvacuatedByRun: true},
		},
		{
			name:             "evacuated by an earlier run, back in service",
			argRebootPending: false,
			repoServer:       evacuatedByRun(storedServer(api.NotInMaintenance, false)),

			wantServerUpdate: &provisioning.ServerUpdate{StartedAt: now, RebootPending: false, KeepEvacuated: false, EvacuatedByRun: false},
		},
		{
			name:             "reboot reported by the OS",
			argRebootPending: false,
			repoServer:       storedServer(api.NotInMaintenance, true),

			wantServerUpdate: &provisioning.ServerUpdate{StartedAt: now, RebootPending: true, KeepEvacuated: false, EvacuatedByRun: false},
		},
		{
			name:             "rolling reboot",
			argRebootPending: true,
			repoServer:       storedServer(api.NotInMaintenance, false),

			wantServerUpdate: &provisioning.ServerUpdate{StartedAt: now, RebootPending: true, KeepEvacuated: false, EvacuatedByRun: false},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var updated []provisioning.Server
			repo := &repoMock.ServerRepoMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return provisioning.Servers{tc.repoServer}, nil
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
					updated = append(updated, server)
					return nil
				},
			}

			serverSvc := provisioningServer.New(
				repo, nil, nil, nil, nil, nil, nil, tls.Certificate{},
				provisioningServer.WithNow(func() time.Time { return now }),
			)

			// Run test
			err := serverSvc.BeginUpdateRunByCluster(t.Context(), "cluster", tc.argRebootPending)

			// Assert
			require.NoError(t, err)
			require.Len(t, updated, 1, "every server of the cluster is stored")
			require.Equal(t, tc.wantServerUpdate, updated[0].StatusInternal.Update, "the run takes the maintenance state and the pending reboot from the stored version data")
		})
	}
}

func TestServerService_KeepEvacuatedByCluster(t *testing.T) {
	t.Parallel()

	startedAt := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	// storedServer returns the server, as the repository returns it: without the
	// calculated fields of the version data.
	storedServer := func(inMaintenance api.InMaintenanceState, update *provisioning.ServerUpdate) provisioning.Server {
		return provisioning.Server{
			Name: "one",
			VersionData: api.ServerVersionData{
				Applications: []api.ApplicationVersionData{
					{
						Name:          "incus",
						InMaintenance: inMaintenance,
					},
				},
			},
			StatusInternal: provisioning.ServerStatusInternal{Update: update},
		}
	}

	tests := []struct {
		name                    string
		repoGetAllWithFilter    provisioning.Servers
		repoGetAllWithFilterErr error
		repoUpdateErr           error

		assertErr         require.ErrorAssertionFunc
		wantServerUpdates []*provisioning.ServerUpdate
	}{
		{
			name: "evacuated by the user",
			repoGetAllWithFilter: provisioning.Servers{
				storedServer(api.InMaintenanceEvacuated, &provisioning.ServerUpdate{StartedAt: startedAt, RebootPending: true}),
			},
			repoGetAllWithFilterErr: nil,
			repoUpdateErr:           nil,

			assertErr: require.NoError,
			wantServerUpdates: []*provisioning.ServerUpdate{
				{StartedAt: startedAt, RebootPending: true, KeepEvacuated: true, EvacuatedByRun: false},
			},
		},
		{
			name: "nothing to record",
			repoGetAllWithFilter: provisioning.Servers{
				// In service.
				storedServer(api.NotInMaintenance, &provisioning.ServerUpdate{StartedAt: startedAt}),
				// Evacuated by an earlier run.
				storedServer(api.InMaintenanceEvacuated, &provisioning.ServerUpdate{StartedAt: startedAt, EvacuatedByRun: true}),
				// Already recorded.
				storedServer(api.InMaintenanceEvacuated, &provisioning.ServerUpdate{StartedAt: startedAt, KeepEvacuated: true}),
				// Not part of the run.
				storedServer(api.InMaintenanceEvacuated, nil),
			},
			repoGetAllWithFilterErr: nil,
			repoUpdateErr:           nil,

			assertErr:         require.NoError,
			wantServerUpdates: nil,
		},
		{
			name:                    "error - repo.GetAllWithFilter",
			repoGetAllWithFilter:    nil,
			repoGetAllWithFilterErr: boom.Error,
			repoUpdateErr:           nil,

			assertErr:         boom.ErrorIs,
			wantServerUpdates: nil,
		},
		{
			name: "error - repo.Update",
			repoGetAllWithFilter: provisioning.Servers{
				storedServer(api.InMaintenanceEvacuated, &provisioning.ServerUpdate{StartedAt: startedAt}),
			},
			repoGetAllWithFilterErr: nil,
			repoUpdateErr:           boom.Error,

			assertErr: boom.ErrorIs,
			wantServerUpdates: []*provisioning.ServerUpdate{
				{StartedAt: startedAt, RebootPending: false, KeepEvacuated: true, EvacuatedByRun: false},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var serverUpdates []*provisioning.ServerUpdate
			repo := &repoMock.ServerRepoMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return tc.repoGetAllWithFilter, tc.repoGetAllWithFilterErr
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
					serverUpdates = append(serverUpdates, server.StatusInternal.Update)
					return tc.repoUpdateErr
				},
			}

			serverSvc := provisioningServer.New(repo, nil, nil, nil, nil, nil, nil, tls.Certificate{})

			// Run test
			err := serverSvc.KeepEvacuatedByCluster(t.Context(), "cluster")

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantServerUpdates, serverUpdates, "only a server evacuated by the user is stored")
		})
	}
}

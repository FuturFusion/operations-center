package server_test

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lxc/incus-os/incus-osd/api/images"
	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	envMock "github.com/FuturFusion/operations-center/internal/environment/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	adapterMock "github.com/FuturFusion/operations-center/internal/provisioning/adapter/mock"
	svcMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	repoMock "github.com/FuturFusion/operations-center/internal/provisioning/repo/mock"
	provisioningServer "github.com/FuturFusion/operations-center/internal/provisioning/server"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/ptr"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
	"github.com/FuturFusion/operations-center/internal/util/testing/queue"
	"github.com/FuturFusion/operations-center/internal/util/testing/testcert"
	"github.com/FuturFusion/operations-center/internal/util/testing/uuidgen"
	"github.com/FuturFusion/operations-center/internal/warning"
	"github.com/FuturFusion/operations-center/shared/api"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

func TestServerService_GetChangelogByName(t *testing.T) {
	t.Parallel()

	updateV1UUID := uuidgen.FromPattern(t, "1")
	updateV2UUID := uuidgen.FromPattern(t, "2")

	tests := []struct {
		name                      string
		nameArg                   string
		repoGetByName             []queue.Item[*provisioning.Server]
		updateSvcGetAllWithFilter []queue.Item[provisioning.Updates]
		updateSvcGetChangelog     api.UpdateChangelog
		updateSvcGetChangelogErr  error

		assertErr     require.ErrorAssertionFunc
		wantChangelog api.UpdateChangelog
	}{
		{
			name:    "success",
			nameArg: "one",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Channel: "stable",
						VersionData: api.ServerVersionData{
							OS: api.OSVersionData{
								Name:    "IncusOS",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			updateSvcGetAllWithFilter: []queue.Item[provisioning.Updates]{
				// GetByName
				{
					Value: provisioning.Updates{
						{
							UUID:     updateV2UUID,
							Version:  "2",
							Channels: []string{"stable"},
							Files: provisioning.UpdateFiles{
								{
									Filename: "x86_64/IncusOS_20260610.img.gz",
								},
								{
									Filename: "x86_64/incus.raw.gz",
								},
							},
						},
						{
							UUID:     updateV1UUID,
							Version:  "1",
							Channels: []string{"stable"},
							Files: provisioning.UpdateFiles{
								{
									Filename: "x86_64/IncusOS_20260610.img.gz",
								},
								{
									Filename: "x86_64/incus.raw.gz",
								},
							},
						},
					},
				},
				// updateSvc.GetAllWithFilter
				{
					Value: provisioning.Updates{
						{
							UUID:     updateV2UUID,
							Version:  "2",
							Channels: []string{"stable"},
							Files: provisioning.UpdateFiles{
								{
									Filename: "x86_64/IncusOS_20260610.img.gz",
								},
								{
									Filename: "x86_64/incus.raw.gz",
								},
							},
						},
						{
							UUID:     updateV1UUID,
							Version:  "1",
							Channels: []string{"stable"},
							Files: provisioning.UpdateFiles{
								{
									Filename: "x86_64/IncusOS_20260610.img.gz",
								},
								{
									Filename: "x86_64/incus.raw.gz",
								},
							},
						},
					},
				},
			},
			updateSvcGetChangelog: api.UpdateChangelog{
				CurrentVersion: "2",
				PriorVersion:   "1",
				Components: map[string]images.ChangelogEntries{
					"IncusOS": {
						Updated: []string{"file version 1 to version 2"},
					},
					"incus": {
						Updated: []string{"file version 1 to version 2"},
					},
				},
			},

			assertErr: require.NoError,
			wantChangelog: images.Changelog{
				CurrentVersion: "2",
				PriorVersion:   "1",
				Channel:        "stable",
				Components: map[string]images.ChangelogEntries{
					"IncusOS": {
						Updated: []string{"file version 1 to version 2"},
					},
					"incus": {
						Updated: []string{"file version 1 to version 2"},
					},
				},
			},
		},
		{
			name:    "success - no update available",
			nameArg: "one",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Channel: "stable",
						VersionData: api.ServerVersionData{
							OS: api.OSVersionData{
								Name:    "IncusOS",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			updateSvcGetAllWithFilter: []queue.Item[provisioning.Updates]{
				// GetByName
				{
					Value: provisioning.Updates{
						// No update available.
						{
							UUID:     updateV1UUID,
							Version:  "1",
							Channels: []string{"stable"},
							Files: provisioning.UpdateFiles{
								{
									Filename: "x86_64/IncusOS_20260610.img.gz",
								},
								{
									Filename: "x86_64/incus.raw.gz",
								},
							},
						},
					},
				},
			},

			assertErr: require.NoError,
		},

		{
			name:    "error - GetByName",
			nameArg: "one",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:    "error - updateSvc.GetAllWithFitler",
			nameArg: "one",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Channel: "stable",
						VersionData: api.ServerVersionData{
							OS: api.OSVersionData{
								Name:    "IncusOS",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			updateSvcGetAllWithFilter: []queue.Item[provisioning.Updates]{
				// GetByName
				{
					Value: provisioning.Updates{
						{
							UUID:     updateV2UUID,
							Version:  "2",
							Channels: []string{"stable"},
							Files: provisioning.UpdateFiles{
								{
									Filename: "x86_64/IncusOS_20260610.img.gz",
								},
								{
									Filename: "x86_64/incus.raw.gz",
								},
							},
						},
						{
							UUID:     updateV1UUID,
							Version:  "1",
							Channels: []string{"stable"},
							Files: provisioning.UpdateFiles{
								{
									Filename: "x86_64/IncusOS_20260610.img.gz",
								},
								{
									Filename: "x86_64/incus.raw.gz",
								},
							},
						},
					},
				},
				// updateSvc.GetAllWithFilter
				{
					Err: boom.Error,
				},
			},

			assertErr: boom.ErrorIs,
		},
		{
			name:    "error - updateSvc.GetChangelog",
			nameArg: "one",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Channel: "stable",
						VersionData: api.ServerVersionData{
							OS: api.OSVersionData{
								Name:    "IncusOS",
								Version: "1",
							},
							Applications: []api.ApplicationVersionData{
								{
									Name:    "incus",
									Version: "1",
								},
							},
						},
					},
				},
			},
			updateSvcGetAllWithFilter: []queue.Item[provisioning.Updates]{
				// GetByName
				{
					Value: provisioning.Updates{
						{
							UUID:     updateV2UUID,
							Version:  "2",
							Channels: []string{"stable"},
							Files: provisioning.UpdateFiles{
								{
									Filename: "x86_64/IncusOS_20260610.img.gz",
								},
								{
									Filename: "x86_64/incus.raw.gz",
								},
							},
						},
						{
							UUID:     updateV1UUID,
							Version:  "1",
							Channels: []string{"stable"},
							Files: provisioning.UpdateFiles{
								{
									Filename: "x86_64/IncusOS_20260610.img.gz",
								},
								{
									Filename: "x86_64/incus.raw.gz",
								},
							},
						},
					},
				},
				// updateSvc.GetAllWithFilter
				{
					Value: provisioning.Updates{
						{
							UUID:     updateV2UUID,
							Version:  "2",
							Channels: []string{"stable"},
							Files: provisioning.UpdateFiles{
								{
									Filename: "x86_64/IncusOS_20260610.img.gz",
								},
								{
									Filename: "x86_64/incus.raw.gz",
								},
							},
						},
						{
							UUID:     updateV1UUID,
							Version:  "1",
							Channels: []string{"stable"},
							Files: provisioning.UpdateFiles{
								{
									Filename: "x86_64/IncusOS_202606100326.img.gz",
								},
								{
									Filename: "x86_64/incus.raw.gz",
								},
							},
						},
					},
				},
			},
			updateSvcGetChangelogErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return queue.Pop(t, &tc.repoGetByName)
				},
			}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					return queue.Pop(t, &tc.updateSvcGetAllWithFilter)
				},
				GetChangelogFunc: func(ctx context.Context, currentID, priorID uuid.UUID, architecture images.UpdateFileArchitecture) (api.UpdateChangelog, error) {
					require.Equal(t, updateV2UUID, currentID)
					require.Equal(t, updateV1UUID, priorID)
					return tc.updateSvcGetChangelog, tc.updateSvcGetChangelogErr
				},
			}

			serverSvc := provisioningServer.New(repo, nil, nil, nil, nil, nil, updateSvc, tls.Certificate{})

			// Run test
			changelog, err := serverSvc.GetChangelogByName(t.Context(), tc.nameArg)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantChangelog, changelog)
			require.Empty(t, tc.repoGetByName)
		})
	}
}

var lifecycleOperationWarningScope = api.WarningScope{Scope: "lifecycle_operation", EntityType: "server", Entity: "one"}

func TestServerService_EvacuateSystemByName(t *testing.T) {
	t.Parallel()

	stepTriggeredAt := time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC)

	tests := []struct {
		name                                            string
		argClusterUpdate                                bool
		argForce                                        bool
		repoGetByName                                   []queue.Item[*provisioning.Server]
		repoUpdateErrs                                  queue.Errs
		clientEvacuateErr                               error
		clusterSvcGetByName                             *provisioning.Cluster
		clusterSvcGetByNameErr                          error
		clusterSvcUpdateErr                             error
		clusterSvcIsInstanceLifecycleOperationPermitted bool
		doCallback                                      func(ctx context.Context, f func(ctx context.Context, err error))

		assertErr                    require.ErrorAssertionFunc
		assertLog                    log.MatcherFunc
		wantLastUpdatedStatusDetail  api.ServerStatusDetail
		wantLastUpdatedInMaintenance api.InMaintenanceState
		wantEmittedWarningTypes      []api.WarningType
		wantWarningRemoveStaleCalls  int
		wantLastUpdatedServerUpdate  *provisioning.ServerUpdate
		wantRepoUpdateCalls          int
	}{
		{
			name: "success - lifecycle operation permitted",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, nil)
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          1,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailReadyEvacuating,
			wantLastUpdatedInMaintenance: api.InMaintenanceEvacuating,
			wantWarningRemoveStaleCalls:  1,
		},
		{
			name:             "success - cluster update",
			argClusterUpdate: true,
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						StatusInternal: provisioning.ServerStatusInternal{
							Update: &provisioning.ServerUpdate{
								StartedAt: stepTriggeredAt,
							},
						},
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, nil)
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          1,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailReadyEvacuating,
			wantLastUpdatedInMaintenance: api.InMaintenanceEvacuating,
			wantWarningRemoveStaleCalls:  1,
			wantLastUpdatedServerUpdate: &provisioning.ServerUpdate{
				StartedAt:       stepTriggeredAt,
				Step:            provisioning.ServerUpdateStepEvacuate,
				StepTriggeredAt: stepTriggeredAt,
				EvacuatedByRun:  true,
				Retries:         1,
			},
		},
		{
			name:     "success - force",
			argForce: true,
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, nil)
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          1,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailReadyEvacuating,
			wantLastUpdatedInMaintenance: api.InMaintenanceEvacuating,
			wantWarningRemoveStaleCalls:  1,
		},
		{
			name:             "error - cluster update - no active run",
			argClusterUpdate: true,
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
					},
				},
			},
			doCallback: func(context.Context, func(context.Context, error)) {},

			assertErr:                    errassert.TerminalErrorContains(`Server "one" does not take part in a cluster operation`),
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          0,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailNone,
			wantLastUpdatedInMaintenance: api.NotInMaintenance,
			wantEmittedWarningTypes:      nil,
			wantWarningRemoveStaleCalls:  0,
			wantLastUpdatedServerUpdate:  nil,
		},
		{
			name:             "success - cluster update - operation in flight",
			argClusterUpdate: true,
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						StatusInternal: provisioning.ServerStatusInternal{
							Update: &provisioning.ServerUpdate{
								StartedAt:       time.Now(),
								Step:            provisioning.ServerUpdateStepEvacuate,
								StepTriggeredAt: time.Now(),
							},
						},
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
			},
			doCallback: func(_ context.Context, _ func(ctx context.Context, err error)) {
				// don't perform the callback
			},

			assertErr:           errassert.RetryableErrorContains(`Step "evacuate" for server "one" is in flight`),
			assertLog:           log.Noop,
			wantRepoUpdateCalls: 0,
		},
		{
			name:             "success - cluster update - attempt limit reached",
			argClusterUpdate: true,
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						StatusInternal: provisioning.ServerStatusInternal{
							Update: &provisioning.ServerUpdate{
								StartedAt: time.Now(),
								Step:      provisioning.ServerUpdateStepEvacuate,
								Retries:   3,
								LastError: "boom!",
							},
						},
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
			},
			doCallback: func(_ context.Context, _ func(ctx context.Context, err error)) {
				// don't perform the callback
			},

			assertErr:           errassert.TerminalErrorContains(`Failed to evacuate server "one" in 3 attempts`),
			assertLog:           log.Noop,
			wantRepoUpdateCalls: 0,
		},
		{
			name: "error - callback error",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
				// Check, if the server still exists, after the warning is emitted.
				{
					Value: &provisioning.Server{
						Name: "one",
					},
				},
				{
					Value: &provisioning.Server{
						Name:         "one",
						Cluster:      new("cluster"),
						Status:       api.ServerStatusReady,
						StatusDetail: api.ServerStatusDetailReadyEvacuating,
						Type:         api.ServerTypeIncus,
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:          "incus",
									InMaintenance: api.InMaintenanceEvacuating,
								},
							},
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, boom.Error)
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailNone,
			wantLastUpdatedInMaintenance: api.NotInMaintenance,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
		},
		{
			name: "error - callback error - status detail changed meanwhile",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
				// Check, if the server still exists, after the warning is emitted.
				{
					Value: &provisioning.Server{
						Name: "one",
					},
				},
				{
					Value: &provisioning.Server{
						Name:         "one",
						Cluster:      new("cluster"),
						Status:       api.ServerStatusReady,
						StatusDetail: api.ServerStatusDetailNone,
						Type:         api.ServerTypeIncus,
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:          "incus",
									InMaintenance: api.InMaintenanceEvacuated,
								},
							},
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, boom.Error)
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailNone,
			wantLastUpdatedInMaintenance: api.InMaintenanceEvacuated,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
		},
		{
			name: "error - callback error - polling reported evacuated meanwhile",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
				// Check, if the server still exists, after the warning is emitted.
				{
					Value: &provisioning.Server{
						Name: "one",
					},
				},
				{
					Value: &provisioning.Server{
						Name:         "one",
						Cluster:      new("cluster"),
						Status:       api.ServerStatusReady,
						StatusDetail: api.ServerStatusDetailReadyEvacuating,
						Type:         api.ServerTypeIncus,
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:          "incus",
									InMaintenance: api.InMaintenanceEvacuated,
								},
							},
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, boom.Error)
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailNone,
			wantLastUpdatedInMaintenance: api.InMaintenanceEvacuated,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
		},
		{
			name: "error - callback error - previous state transient",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:          "incus",
									InMaintenance: api.InMaintenanceEvacuating,
								},
							},
						},
					},
				},
				// Check, if the server still exists, after the warning is emitted.
				{
					Value: &provisioning.Server{
						Name: "one",
					},
				},
				{
					Value: &provisioning.Server{
						Name:         "one",
						Cluster:      new("cluster"),
						Status:       api.ServerStatusReady,
						StatusDetail: api.ServerStatusDetailReadyEvacuating,
						Type:         api.ServerTypeIncus,
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:          "incus",
									InMaintenance: api.InMaintenanceEvacuating,
								},
							},
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, boom.Error)
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailNone,
			wantLastUpdatedInMaintenance: api.NotInMaintenance,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
		},
		{
			name:     "error - force - callback error - rolling update step not failed",
			argForce: true,
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						StatusInternal: provisioning.ServerStatusInternal{
							Update: &provisioning.ServerUpdate{
								StartedAt:       stepTriggeredAt,
								Step:            provisioning.ServerUpdateStepEvacuate,
								StepTriggeredAt: stepTriggeredAt,
							},
						},
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
				// Check, if the server still exists, after the warning is emitted.
				{
					Value: &provisioning.Server{
						Name: "one",
					},
				},
				{
					Value: &provisioning.Server{
						Name:         "one",
						Cluster:      new("cluster"),
						Status:       api.ServerStatusReady,
						StatusDetail: api.ServerStatusDetailReadyEvacuating,
						Type:         api.ServerTypeIncus,
						StatusInternal: provisioning.ServerStatusInternal{
							Update: &provisioning.ServerUpdate{
								StartedAt:       stepTriggeredAt,
								Step:            provisioning.ServerUpdateStepEvacuate,
								StepTriggeredAt: stepTriggeredAt,
							},
						},
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:          "incus",
									InMaintenance: api.InMaintenanceEvacuating,
								},
							},
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, boom.Error)
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailNone,
			wantLastUpdatedInMaintenance: api.NotInMaintenance,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
			wantLastUpdatedServerUpdate: &provisioning.ServerUpdate{
				StartedAt:       stepTriggeredAt,
				Step:            provisioning.ServerUpdateStepEvacuate,
				StepTriggeredAt: stepTriggeredAt,
			},
		},
		{
			name:             "error - cluster update - callback error - status update successful",
			argClusterUpdate: true,
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						StatusInternal: provisioning.ServerStatusInternal{
							Update: &provisioning.ServerUpdate{
								StartedAt: stepTriggeredAt,
							},
						},
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
				// Check, if the server still exists, after the warning is emitted.
				{
					Value: &provisioning.Server{
						Name: "one",
					},
				},
				{
					Value: &provisioning.Server{
						Name:         "one",
						Cluster:      new("cluster"),
						Status:       api.ServerStatusReady,
						StatusDetail: api.ServerStatusDetailReadyEvacuating,
						Type:         api.ServerTypeIncus,
						StatusInternal: provisioning.ServerStatusInternal{
							Update: &provisioning.ServerUpdate{
								StartedAt: stepTriggeredAt,
							},
						},
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:          "incus",
									InMaintenance: api.InMaintenanceEvacuating,
								},
							},
						},
					},
				},
			},
			clusterSvcGetByName: &provisioning.Cluster{},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, boom.Error)
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailNone,
			wantLastUpdatedInMaintenance: api.NotInMaintenance,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
			wantLastUpdatedServerUpdate: &provisioning.ServerUpdate{
				StartedAt: stepTriggeredAt,
			},
		},
		{
			name:             "error - cluster update - callback error - GetByName",
			argClusterUpdate: true,
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						StatusInternal: provisioning.ServerStatusInternal{
							Update: &provisioning.ServerUpdate{
								StartedAt: stepTriggeredAt,
							},
						},
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
				// Check, if the server still exists, after the warning is emitted.
				{
					Value: &provisioning.Server{
						Name: "one",
					},
				},
				{
					Err: boom.Error,
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, boom.Error)
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Contains(`Failed to record the failure of a step server=one step=evacuate err="Failed to get server \"one\" by name:`),
			wantRepoUpdateCalls:          1,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailReadyEvacuating,
			wantLastUpdatedInMaintenance: api.InMaintenanceEvacuating,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
			wantLastUpdatedServerUpdate: &provisioning.ServerUpdate{
				StartedAt:       stepTriggeredAt,
				Step:            provisioning.ServerUpdateStepEvacuate,
				StepTriggeredAt: stepTriggeredAt,
				EvacuatedByRun:  true,
				Retries:         1,
			},
		},
		{
			name:             "error - cluster update - callback error - repo.Update",
			argClusterUpdate: true,
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						StatusInternal: provisioning.ServerStatusInternal{
							Update: &provisioning.ServerUpdate{
								StartedAt: stepTriggeredAt,
							},
						},
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
				// Check, if the server still exists, after the warning is emitted.
				{
					Value: &provisioning.Server{
						Name: "one",
					},
				},
				{
					Value: &provisioning.Server{
						Name:         "one",
						Cluster:      new("cluster"),
						Status:       api.ServerStatusReady,
						StatusDetail: api.ServerStatusDetailReadyEvacuating,
						Type:         api.ServerTypeIncus,
						StatusInternal: provisioning.ServerStatusInternal{
							Update: &provisioning.ServerUpdate{
								StartedAt: stepTriggeredAt,
							},
						},
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:          "incus",
									InMaintenance: api.InMaintenanceEvacuating,
								},
							},
						},
					},
				},
			},
			repoUpdateErrs: queue.Errs{
				nil,
				boom.Error,
			},
			clusterSvcGetByName: &provisioning.Cluster{},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, boom.Error)
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Contains(`Failed to record the failure of a step server=one step=evacuate err=boom!`),
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailNone,
			wantLastUpdatedInMaintenance: api.NotInMaintenance,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
			wantLastUpdatedServerUpdate: &provisioning.ServerUpdate{
				StartedAt: stepTriggeredAt,
			},
		},
		{
			name: "error - repo.GetByName",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Err: boom.Error,
				},
			},

			assertErr:           boom.ErrorIs,
			assertLog:           log.Noop,
			wantRepoUpdateCalls: 0,
		},
		{
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeOperationsCenter,
					},
				},
			},
			name: "error - not type incus",

			assertErr:           errassert.OperationNotPermittedError,
			assertLog:           log.Noop,
			wantRepoUpdateCalls: 0,
		},
		{
			name: "error - not type incus - not a cluster member",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:   "one",
						Status: api.ServerStatusReady,
						Type:   api.ServerTypeOperationsCenter,
					},
				},
			},

			assertErr:           errassert.OperationNotPermittedErrorContains(`Server "one" is not of type "incus"`),
			assertLog:           log.Noop,
			wantRepoUpdateCalls: 0,
		},
		{
			name: "error - not a cluster member",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:   "one",
						Status: api.ServerStatusReady,
						Type:   api.ServerTypeIncus,
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			doCallback: func(context.Context, func(context.Context, error)) {},

			assertErr:           errassert.OperationNotPermittedErrorContains(`Server "one" is not a cluster member`),
			assertLog:           log.Noop,
			wantRepoUpdateCalls: 0,
		},
		{
			name:     "error - not a cluster member - force",
			argForce: true,
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:   "one",
						Status: api.ServerStatusReady,
						Type:   api.ServerTypeIncus,
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: false,
			doCallback: func(context.Context, func(context.Context, error)) {},

			assertErr:           errassert.OperationNotPermittedErrorContains(`Server "one" is not a cluster member`),
			assertLog:           log.Noop,
			wantRepoUpdateCalls: 0,
		},
		{
			name: "error - cluster lifecycle operation not permitted",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: false,

			assertErr:           errassert.OperationNotPermittedErrorContains("Lifecycle operations for server"),
			assertLog:           log.Noop,
			wantRepoUpdateCalls: 0,
		},
		{
			name: "error - repo.Update",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
			},
			repoUpdateErrs: queue.Errs{
				boom.Error,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr:                    boom.ErrorIs,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          1,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailReadyEvacuating,
			wantLastUpdatedInMaintenance: api.InMaintenanceEvacuating,
		},
		{
			name:             "success - cluster update - callback reports already evacuating - error while recording",
			argClusterUpdate: true,
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						StatusInternal: provisioning.ServerStatusInternal{
							Update: &provisioning.ServerUpdate{
								StartedAt: stepTriggeredAt,
							},
						},
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
				// Check, if the server still exists, after the warning is emitted.
				{
					Value: &provisioning.Server{
						Name: "one",
					},
				},
				{
					Err: boom.Error,
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, fmt.Errorf("operation failed: %w", provisioning.ErrAlreadyEvacuating))
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Contains("Failed to record that a step is already running server=one step=evacuate"),
			wantRepoUpdateCalls:          1,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailReadyEvacuating,
			wantLastUpdatedInMaintenance: api.InMaintenanceEvacuating,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
			wantWarningRemoveStaleCalls:  0,
			wantLastUpdatedServerUpdate: &provisioning.ServerUpdate{
				StartedAt:       stepTriggeredAt,
				Step:            provisioning.ServerUpdateStepEvacuate,
				StepTriggeredAt: stepTriggeredAt,
				Retries:         1,
				EvacuatedByRun:  true,
			},
		},
		{
			name:             "success - cluster update - callback reports already evacuating",
			argClusterUpdate: true,
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						StatusInternal: provisioning.ServerStatusInternal{
							Update: &provisioning.ServerUpdate{
								StartedAt: stepTriggeredAt,
							},
						},
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
				// Check, if the server still exists, after the warning is emitted.
				{
					Value: &provisioning.Server{
						Name: "one",
					},
				},
				{
					Value: &provisioning.Server{
						Name:         "one",
						Cluster:      new("cluster"),
						Status:       api.ServerStatusReady,
						StatusDetail: api.ServerStatusDetailReadyEvacuating,
						Type:         api.ServerTypeIncus,
						StatusInternal: provisioning.ServerStatusInternal{
							Update: &provisioning.ServerUpdate{
								StartedAt:       stepTriggeredAt,
								Step:            provisioning.ServerUpdateStepEvacuate,
								StepTriggeredAt: stepTriggeredAt,
								Retries:         1,
								FirstError:      "earlier error",
							},
						},
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name:          "incus",
									InMaintenance: api.InMaintenanceEvacuating,
								},
							},
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, fmt.Errorf("operation failed: %w", provisioning.ErrAlreadyEvacuating))
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Contains("An earlier attempt of the step is still running on the server server=one step=evacuate"),
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailReadyEvacuating,
			wantLastUpdatedInMaintenance: api.InMaintenanceEvacuating,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
			wantWarningRemoveStaleCalls:  0,
			wantLastUpdatedServerUpdate: &provisioning.ServerUpdate{
				StartedAt:              stepTriggeredAt,
				Step:                   provisioning.ServerUpdateStepEvacuate,
				StepTriggeredAt:        stepTriggeredAt,
				Retries:                1,
				FirstError:             "earlier error",
				LastError:              "operation failed: cluster member is already evacuating",
				AlreadyRunningAccepted: true,
			},
		},
		{
			name:             "error - cluster update - callback reports already evacuating a second time",
			argClusterUpdate: true,
			repoGetByName: []queue.Item[*provisioning.Server]{
				// Evacuate.
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						StatusInternal: provisioning.ServerStatusInternal{
							Update: &provisioning.ServerUpdate{
								StartedAt:              stepTriggeredAt,
								Step:                   provisioning.ServerUpdateStepEvacuate,
								StepTriggeredAt:        stepTriggeredAt.Add(-provisioning.ServerUpdateStepEvacuate.Timeout() - time.Second),
								Retries:                1,
								LastError:              "operation failed: cluster member is already evacuating",
								AlreadyRunningAccepted: true,
							},
						},
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
				// Check, if the server still exists, after the warning is emitted.
				{
					Value: &provisioning.Server{
						Name: "one",
					},
				},
				// Accept the earlier attempt.
				{
					Value: stuckEvacuatingServer(stepTriggeredAt),
				},
				// Record the failure.
				{
					Value: stuckEvacuatingServer(stepTriggeredAt),
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, fmt.Errorf("operation failed: %w", provisioning.ErrAlreadyEvacuating))
			},

			assertErr:                    require.NoError,
			assertLog:                    log.NotContains("An earlier attempt of the step is still running on the server"),
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailNone,
			wantLastUpdatedInMaintenance: api.NotInMaintenance,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
			wantWarningRemoveStaleCalls:  0,
			wantLastUpdatedServerUpdate: &provisioning.ServerUpdate{
				StartedAt:              stepTriggeredAt,
				Step:                   provisioning.ServerUpdateStepEvacuate,
				Retries:                2,
				FirstError:             "operation failed: cluster member is already evacuating",
				LastError:              "operation failed: cluster member is already evacuating",
				FailedAt:               stepTriggeredAt,
				AlreadyRunningAccepted: true,
			},
		},
		{
			name: "success - callback reports already evacuating outside of a cluster update",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
				// Check, if the server still exists, after the warning is emitted.
				{
					Value: &provisioning.Server{
						Name: "one",
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, fmt.Errorf("operation failed: %w", provisioning.ErrAlreadyEvacuating))
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Contains("An earlier attempt of the step is still running on the server server=one step=evacuate"),
			wantRepoUpdateCalls:          1,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailReadyEvacuating,
			wantLastUpdatedInMaintenance: api.InMaintenanceEvacuating,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
			wantWarningRemoveStaleCalls:  0,
		},
		{
			name: "error - client.Evacuate",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			clientEvacuateErr: boom.Error,
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, nil)
			},

			assertErr:                   boom.ErrorIs,
			assertLog:                   log.Noop,
			wantRepoUpdateCalls:         2,
			wantWarningRemoveStaleCalls: 1,
		},
		{
			name: "error - client.Evacuate - reverter error",
			repoGetByName: []queue.Item[*provisioning.Server]{
				{
					Value: &provisioning.Server{
						Name:    "one",
						Cluster: new("cluster"),
						Status:  api.ServerStatusReady,
						Type:    api.ServerTypeIncus,
						VersionData: api.ServerVersionData{
							Applications: []api.ApplicationVersionData{
								{
									Name: "incus",
								},
							},
						},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			repoUpdateErrs: queue.Errs{
				nil,
				boom.Error,
			},
			clientEvacuateErr: boom.Error,
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, nil)
			},

			assertErr:           boom.ErrorIs,
			assertLog:           log.Contains("Failed to restore previous server state after failed to trigger evacuation server=one err=boom!"),
			wantRepoUpdateCalls: 2,

			wantWarningRemoveStaleCalls: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// if tc.name != "error - cluster update - callback error" {
			// 	t.SkipNow()
			// }
			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, true)

			var lastUpdated provisioning.Server
			repo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return queue.Pop(t, &tc.repoGetByName)
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
					lastUpdated = server
					return tc.repoUpdateErrs.PopOrNil(t)
				},
			}

			client := &adapterMock.ServerClientPortMock{
				EvacuateFunc: func(ctx context.Context, server provisioning.Server, callback func(ctx context.Context, err error)) error {
					tc.doCallback(logger.DetachedContext(ctx), callback)
					return tc.clientEvacuateErr
				},
			}

			clusterSvc := &svcMock.ClusterServiceMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return tc.clusterSvcGetByName, tc.clusterSvcGetByNameErr
				},
				UpdateFunc: func(ctx context.Context, cluster provisioning.Cluster, updateServers bool) error {
					return tc.clusterSvcUpdateErr
				},
				IsInstanceLifecycleOperationPermittedFunc: func(ctx context.Context, name string) bool {
					return tc.clusterSvcIsInstanceLifecycleOperationPermitted
				},
			}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					return provisioning.Updates{}, nil
				},
			}

			var emittedWarningTypes []api.WarningType
			warningSvc := &adapterMock.WarningServicePortMock{
				EmitFunc: func(ctx context.Context, w warning.Warning) {
					gotScope := api.WarningScope{Scope: w.Scope, EntityType: w.EntityType, Entity: w.Entity}
					require.Equal(t, lifecycleOperationWarningScope, gotScope, "scope of the emitted warning")
					emittedWarningTypes = append(emittedWarningTypes, w.Type)
				},
				RemoveStaleFunc: func(ctx context.Context, scope api.WarningScope, newWarnings warning.Warnings) {
					require.Equal(t, lifecycleOperationWarningScope, scope, "scope of the removed warnings")
				},
			}

			serverSvc := provisioningServer.New(
				repo, client, nil, nil, clusterSvc, nil, updateSvc, tls.Certificate{},
				provisioningServer.WithWarningEmitter(warningSvc),
				provisioningServer.WithNow(func() time.Time { return stepTriggeredAt }),
			)

			// Run test
			err := serverSvc.EvacuateSystemByName(ctx, "one", tc.argClusterUpdate, tc.argForce)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)

			require.Empty(t, tc.repoGetByName)
			require.Empty(t, tc.repoUpdateErrs)
			require.Equal(t, tc.wantLastUpdatedStatusDetail, lastUpdated.StatusDetail, "status detail of the last stored server")
			require.Equal(t, tc.wantLastUpdatedInMaintenance, incusInMaintenance(lastUpdated), "maintenance state of Incus of the last stored server")
			require.Equal(t, tc.wantEmittedWarningTypes, emittedWarningTypes, "types of the emitted warnings")
			require.Len(t, warningSvc.RemoveStaleCalls(), tc.wantWarningRemoveStaleCalls, "calls to remove stale warnings")
			require.Len(t, repo.UpdateCalls(), tc.wantRepoUpdateCalls, "servers stored in the repository")
			require.Equal(t, tc.wantLastUpdatedServerUpdate, lastUpdated.StatusInternal.Update, "a manual step does not fail the step of a rolling update")
		})
	}
}

func TestServerService_EvacuateSystemByName_evacuatedByRun(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC)

	reportOutcome := func(outcome error) func(ctx context.Context, callback func(ctx context.Context, err error)) error {
		return func(ctx context.Context, callback func(ctx context.Context, err error)) error {
			callback(ctx, outcome)
			return nil
		}
	}

	tests := []struct {
		name             string
		argClusterUpdate bool
		serverUpdate     *provisioning.ServerUpdate
		inMaintenance    api.InMaintenanceState
		clientEvacuate   func(ctx context.Context, callback func(ctx context.Context, err error)) error

		assertErr          require.ErrorAssertionFunc
		wantEvacuatedByRun bool
	}{
		{
			name:             "run - success",
			argClusterUpdate: true,
			serverUpdate:     &provisioning.ServerUpdate{StartedAt: now},
			inMaintenance:    api.NotInMaintenance,
			clientEvacuate:   reportOutcome(nil),

			assertErr:          require.NoError,
			wantEvacuatedByRun: true,
		},
		{
			name:             "run - failure",
			argClusterUpdate: true,
			serverUpdate:     &provisioning.ServerUpdate{StartedAt: now},
			inMaintenance:    api.NotInMaintenance,
			clientEvacuate:   reportOutcome(boom.Error),

			assertErr:          require.NoError,
			wantEvacuatedByRun: false,
		},
		{
			name:             "run - outcome unknown",
			argClusterUpdate: true,
			serverUpdate:     &provisioning.ServerUpdate{StartedAt: now},
			inMaintenance:    api.NotInMaintenance,
			clientEvacuate:   reportOutcome(fmt.Errorf("%w: connection lost", provisioning.ErrOperationOutcomeUnknown)),

			assertErr:          require.NoError,
			wantEvacuatedByRun: true,
		},
		{
			name:             "run - already evacuating",
			argClusterUpdate: true,
			serverUpdate: &provisioning.ServerUpdate{
				StartedAt:              now,
				Step:                   provisioning.ServerUpdateStepEvacuate,
				Retries:                1,
				AlreadyRunningAccepted: true,
			},
			inMaintenance:  api.NotInMaintenance,
			clientEvacuate: reportOutcome(fmt.Errorf("%w: requested state", provisioning.ErrAlreadyEvacuating)),

			assertErr:          require.NoError,
			wantEvacuatedByRun: true,
		},
		{
			name:             "run - already evacuated by an attempt with an unknown outcome",
			argClusterUpdate: true,
			serverUpdate:     &provisioning.ServerUpdate{StartedAt: now},
			inMaintenance:    api.NotInMaintenance,
			clientEvacuate:   reportOutcome(fmt.Errorf("%w: evacuated", provisioning.ErrAlreadyEvacuated)),

			assertErr:          require.NoError,
			wantEvacuatedByRun: true,
		},
		{
			name:             "user - success",
			argClusterUpdate: false,
			serverUpdate:     &provisioning.ServerUpdate{EvacuatedByRun: true},
			inMaintenance:    api.InMaintenanceEvacuated,
			clientEvacuate:   reportOutcome(nil),

			assertErr:          require.NoError,
			wantEvacuatedByRun: false,
		},
		{
			name:             "user - failure of a server evacuated by a run",
			argClusterUpdate: false,
			serverUpdate:     &provisioning.ServerUpdate{EvacuatedByRun: true},
			inMaintenance:    api.InMaintenanceEvacuated,
			clientEvacuate:   reportOutcome(boom.Error),

			assertErr:          require.NoError,
			wantEvacuatedByRun: true,
		},
		{
			name:             "user - failure of a server back in service",
			argClusterUpdate: false,
			serverUpdate:     &provisioning.ServerUpdate{EvacuatedByRun: true},
			inMaintenance:    api.NotInMaintenance,
			clientEvacuate:   reportOutcome(boom.Error),

			assertErr:          require.NoError,
			wantEvacuatedByRun: false,
		},
		{
			name:             "user - failure of a server not evacuated by a run",
			argClusterUpdate: false,
			serverUpdate:     nil,
			inMaintenance:    api.InMaintenanceEvacuated,
			clientEvacuate:   reportOutcome(boom.Error),

			assertErr:          require.NoError,
			wantEvacuatedByRun: false,
		},
		{
			name:             "user - failed trigger",
			argClusterUpdate: false,
			serverUpdate:     &provisioning.ServerUpdate{EvacuatedByRun: true},
			inMaintenance:    api.InMaintenanceEvacuated,
			clientEvacuate: func(ctx context.Context, callback func(ctx context.Context, err error)) error {
				return boom.Error
			},

			assertErr:          boom.ErrorIs,
			wantEvacuatedByRun: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			stored := provisioning.Server{
				Name:           "one",
				Cluster:        new("cluster"),
				Status:         api.ServerStatusReady,
				Type:           api.ServerTypeIncus,
				StatusInternal: provisioning.ServerStatusInternal{Update: tc.serverUpdate},
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name:          "incus",
							InMaintenance: tc.inMaintenance,
						},
					},
				},
			}

			repo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return new(stored.Clone()), nil
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
					stored = server.Clone()
					return nil
				},
			}

			client := &adapterMock.ServerClientPortMock{
				EvacuateFunc: func(ctx context.Context, server provisioning.Server, callback func(ctx context.Context, err error)) error {
					return tc.clientEvacuate(ctx, callback)
				},
			}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					return provisioning.Updates{}, nil
				},
			}

			serverSvc := provisioningServer.New(
				repo, client, nil, nil, nil, nil, updateSvc, tls.Certificate{},
				provisioningServer.WithWarningEmitter(provisioning.NoopWarningService{}),
				provisioningServer.WithNow(func() time.Time { return now }),
			)

			// Run test
			err := serverSvc.EvacuateSystemByName(t.Context(), "one", tc.argClusterUpdate, true)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantEvacuatedByRun, stored.StatusInternal.Update.WasEvacuatedByRun(), "evacuation belongs to a run")
		})
	}
}

// stuckEvacuatingServer returns the server after the second attempt of an
// evacuation is triggered. The first attempt found an earlier one still running.
func stuckEvacuatingServer(stepTriggeredAt time.Time) *provisioning.Server {
	return &provisioning.Server{
		Name:         "one",
		Cluster:      new("cluster"),
		Status:       api.ServerStatusReady,
		StatusDetail: api.ServerStatusDetailReadyEvacuating,
		Type:         api.ServerTypeIncus,
		StatusInternal: provisioning.ServerStatusInternal{
			Update: &provisioning.ServerUpdate{
				StartedAt:              stepTriggeredAt,
				Step:                   provisioning.ServerUpdateStepEvacuate,
				StepTriggeredAt:        stepTriggeredAt,
				Retries:                2,
				LastError:              "operation failed: cluster member is already evacuating",
				AlreadyRunningAccepted: true,
			},
		},
		VersionData: api.ServerVersionData{
			Applications: []api.ApplicationVersionData{
				{
					Name:          "incus",
					InMaintenance: api.InMaintenanceEvacuating,
				},
			},
		},
	}
}

func TestServerService_PoweroffSystemByName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                                            string
		argForce                                        bool
		repoGetByName                                   provisioning.Server
		repoGetByNameErr                                error
		repoUpdateErrs                                  queue.Errs
		clientPoweroffErr                               error
		clusterSvcIsInstanceLifecycleOperationPermitted bool
		contactMembersErr                               error

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name: "success - lifecycle operation permitted",
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr: require.NoError,
			assertLog: log.Noop,
		},
		{
			name: "error - another Operations Center cluster member can not be reached",
			repoGetByName: provisioning.Server{
				Name:          "m1",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			contactMembersErr: domain.NewErrorf(domain.ErrUnavailable, "", `Cluster member "m2" can not be reached`),
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrOperationNotPermitted, a...)
				require.ErrorContains(tt, err, `Taking down "one" could lose the quorum of the Operations Center cluster: Cluster member "m2" can not be reached`, a...)
			},
			assertLog: log.Noop,
		},
		{
			name: "success - deployed Operations Center, which is not a cluster member",
			repoGetByName: provisioning.Server{
				Name:          "m1",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("remote-certificate"),
				Status:        api.ServerStatusReady,
			},
			contactMembersErr: domain.NewErrorf(domain.ErrUnavailable, "", `Cluster member "m2" can not be reached`),
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr: require.NoError,
			assertLog: log.Noop,
		},
		{
			name:     "success - force",
			argForce: true,
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},

			assertErr: require.NoError,
			assertLog: log.Noop,
		},
		{
			name:             "error - repo.GetByName",
			repoGetByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Noop,
		},
		{
			name: "error - cluster lifecycle operation not permitted",
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: false,

			assertErr: errassert.OperationNotPermittedErrorContains("Lifecycle operations for server"),
			assertLog: log.Noop,
		},
		{
			name: "error - repo.Update",
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			repoUpdateErrs: queue.Errs{
				boom.Error,
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Noop,
		},
		{
			name: "error - client.Poweroff",
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			clientPoweroffErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Noop,
		},
		{
			name: "error - client.Poweroff and reverter error",
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			repoUpdateErrs: queue.Errs{
				nil,
				boom.Error,
			},
			clientPoweroffErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Match("Failed to restore previous server state after failed to trigger poweroff server=one err=boom!"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, true)

			repo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return &tc.repoGetByName, tc.repoGetByNameErr
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
					return tc.repoUpdateErrs.PopOrNil(t)
				},
			}

			client := &adapterMock.ServerClientPortMock{
				PoweroffFunc: func(ctx context.Context, server provisioning.Server) error {
					return tc.clientPoweroffErr
				},
			}

			clusterSvc := &svcMock.ClusterServiceMock{
				IsInstanceLifecycleOperationPermittedFunc: func(ctx context.Context, name string) bool {
					return tc.clusterSvcIsInstanceLifecycleOperationPermitted
				},
			}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					return provisioning.Updates{}, nil
				},
			}

			serverSvc := provisioningServer.New(
				repo, client, nil, nil, clusterSvc, nil, updateSvc, tls.Certificate{},
				provisioningServer.WithWarningEmitter(provisioning.NoopWarningService{}),
				provisioningServer.WithOperationsCenterMembersContact(func(ctx context.Context, except string) error {
					require.Equal(t, "one", except)
					return tc.contactMembersErr
				}),
				provisioningServer.WithOperationsCenterMemberCertificates(func(certificatePEM string) bool {
					return certificatePEM == "certificate"
				}),
			)

			// Run test
			err := serverSvc.PoweroffSystemByName(ctx, "one", tc.argForce)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)

			require.Empty(t, tc.repoUpdateErrs)
		})
	}
}

func TestServerService_RebootSystemByName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                                            string
		argForce                                        bool
		repoGetByName                                   provisioning.Server
		repoGetByNameErr                                error
		repoUpdateErrs                                  queue.Errs
		clientRebootErr                                 error
		clusterSvcIsInstanceLifecycleOperationPermitted bool

		assertErr require.ErrorAssertionFunc
		assertLog log.MatcherFunc
	}{
		{
			name: "success - lifecycle operation permitted",
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr: require.NoError,
			assertLog: log.Noop,
		},
		{
			name:     "success - force",
			argForce: true,
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},

			assertErr: require.NoError,
			assertLog: log.Noop,
		},
		{
			name:     "success - operation in flight",
			argForce: true,
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
				StatusInternal: provisioning.ServerStatusInternal{
					Update: &provisioning.ServerUpdate{
						StartedAt:       time.Now(),
						Step:            provisioning.ServerUpdateStepReboot,
						StepTriggeredAt: time.Now(),
					},
				},
			},

			assertErr: errassert.RetryableErrorContains(`Step "reboot" for server "operations-center" is in flight`),
			assertLog: log.Noop,
		},
		{
			name:             "error - repo.GetByName",
			repoGetByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Noop,
		},
		{
			name: "error - cluster lifecycle operation not permitted",
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: false,

			assertErr: errassert.OperationNotPermittedErrorContains("Lifecycle operations for server"),
			assertLog: log.Noop,
		},
		{
			name: "error - repo.Update",
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			repoUpdateErrs: queue.Errs{
				boom.Error,
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Noop,
		},
		{
			name: "error - client.Reboot",
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			clientRebootErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Noop,
		},
		{
			name: "error - client.Reboot and reverter error",
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			repoUpdateErrs: queue.Errs{
				nil,
				boom.Error,
			},
			clientRebootErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Match("Failed to restore previous server state after failed to trigger reboot server=one err=boom!"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, true)

			repo := &repoMock.ServerRepoMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return nil, nil
				},
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return &tc.repoGetByName, tc.repoGetByNameErr
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
					return tc.repoUpdateErrs.PopOrNil(t)
				},
			}

			client := &adapterMock.ServerClientPortMock{
				RebootFunc: func(ctx context.Context, server provisioning.Server) error {
					return tc.clientRebootErr
				},
			}

			clusterSvc := &svcMock.ClusterServiceMock{
				IsInstanceLifecycleOperationPermittedFunc: func(ctx context.Context, name string) bool {
					return tc.clusterSvcIsInstanceLifecycleOperationPermitted
				},
			}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					return provisioning.Updates{}, nil
				},
			}

			serverSvc := provisioningServer.New(
				repo, client, nil, nil, clusterSvc, nil, updateSvc, tls.Certificate{},
				provisioningServer.WithWarningEmitter(provisioning.NoopWarningService{}),
			)

			// Run test
			err := serverSvc.RebootSystemByName(ctx, "one", tc.argForce)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
			require.Empty(t, tc.repoUpdateErrs)
		})
	}
}

func TestServerService_RebootSystemByName_clusterUpdate(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC)

	tests := []struct {
		name            string
		clientRebootErr error

		assertErr        require.ErrorAssertionFunc
		wantServerUpdate *provisioning.ServerUpdate
	}{
		{
			name:            "success",
			clientRebootErr: nil,

			assertErr: require.NoError,
			wantServerUpdate: &provisioning.ServerUpdate{
				StartedAt:       now,
				RebootPending:   false,
				EvacuatedByRun:  true,
				Step:            provisioning.ServerUpdateStepReboot,
				StepTriggeredAt: now,
				Retries:         1,
				FirstError:      "",
				LastError:       "",
				FailedAt:        time.Time{},
			},
		},
		{
			name:            "error - client.Reboot",
			clientRebootErr: boom.Error,

			assertErr: boom.ErrorIs,
			wantServerUpdate: &provisioning.ServerUpdate{
				StartedAt:       now,
				RebootPending:   true,
				EvacuatedByRun:  true,
				Step:            provisioning.ServerUpdateStepReboot,
				StepTriggeredAt: time.Time{},
				Retries:         1,
				FirstError:      "boom!",
				LastError:       "boom!",
				FailedAt:        now,
			},
		},
		{
			name:            "response of client.Reboot is lost",
			clientRebootErr: fmt.Errorf("%w: EOF", provisioning.ErrOperationOutcomeUnknown),

			assertErr: require.NoError,
			wantServerUpdate: &provisioning.ServerUpdate{
				StartedAt:       now,
				RebootPending:   false,
				EvacuatedByRun:  true,
				Step:            provisioning.ServerUpdateStepReboot,
				StepTriggeredAt: now,
				Retries:         1,
				FirstError:      "",
				LastError:       "",
				FailedAt:        time.Time{},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			server := provisioning.Server{
				Name:   "one",
				Type:   api.ServerTypeIncus,
				Status: api.ServerStatusReady,
				StatusInternal: provisioning.ServerStatusInternal{
					Update: &provisioning.ServerUpdate{
						StartedAt:      now,
						RebootPending:  true,
						EvacuatedByRun: true,
					},
				},
			}

			var lastUpdated provisioning.Server
			repo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return &server, nil
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
					lastUpdated = server.Clone()
					return nil
				},
			}

			client := &adapterMock.ServerClientPortMock{
				RebootFunc: func(ctx context.Context, server provisioning.Server) error {
					return tc.clientRebootErr
				},
			}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					return provisioning.Updates{}, nil
				},
			}

			serverSvc := provisioningServer.New(
				repo, client, nil, nil, nil, nil, updateSvc, tls.Certificate{},
				provisioningServer.WithWarningEmitter(provisioning.NoopWarningService{}),
				provisioningServer.WithNow(func() time.Time { return now }),
			)

			// Run test
			err := serverSvc.RebootSystemByName(t.Context(), "one", true)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantServerUpdate, lastUpdated.StatusInternal.Update, "the run still owes the reboot, if the trigger failed")
		})
	}
}

func TestServerService_RestoreSystemByName(t *testing.T) {
	t.Parallel()

	stepTriggeredAt := time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC)

	tests := []struct {
		name                                            string
		argClusterUpdate                                bool
		argForce                                        bool
		argRestoreModeSkip                              bool
		repoGetByName                                   provisioning.Server
		repoGetByNameErr                                error
		repoUpdateErrs                                  queue.Errs
		clientRestoreErr                                error
		clusterSvcIsInstanceLifecycleOperationPermitted bool
		doCallback                                      func(ctx context.Context, f func(ctx context.Context, err error))

		assertErr                    require.ErrorAssertionFunc
		assertLog                    log.MatcherFunc
		wantLastUpdatedStatusDetail  api.ServerStatusDetail
		wantLastUpdatedInMaintenance api.InMaintenanceState
		wantEmittedWarningTypes      []api.WarningType
		wantWarningRemoveStaleCalls  int
		wantLastUpdatedServerUpdate  *provisioning.ServerUpdate
		wantRepoUpdateCalls          int
	}{
		{
			name: "success - lifecycle operation permitted",
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name: "incus",
						},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, nil)
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          1,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailReadyRestoring,
			wantLastUpdatedInMaintenance: api.InMaintenanceRestoring,
			wantWarningRemoveStaleCalls:  1,
		},
		{
			name:             "success - cluster update",
			argClusterUpdate: true,
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				StatusInternal: provisioning.ServerStatusInternal{
					Update: &provisioning.ServerUpdate{
						StartedAt: stepTriggeredAt,
					},
				},
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name: "incus",
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, nil)
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailReadyRestoring,
			wantLastUpdatedInMaintenance: api.InMaintenanceRestoring,
			wantWarningRemoveStaleCalls:  1,
			wantLastUpdatedServerUpdate: &provisioning.ServerUpdate{
				StartedAt:          stepTriggeredAt,
				Step:               provisioning.ServerUpdateStepRestore,
				StepTriggeredAt:    stepTriggeredAt,
				Retries:            1,
				RestoreSucceededAt: stepTriggeredAt,
			},
		},
		{
			name:     "success - force",
			argForce: true,
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name: "incus",
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, nil)
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          1,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailReadyRestoring,
			wantLastUpdatedInMaintenance: api.InMaintenanceRestoring,
			wantWarningRemoveStaleCalls:  1,
		},
		{
			name:             "success - cluster update - operation in flight",
			argClusterUpdate: true,
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				StatusInternal: provisioning.ServerStatusInternal{
					Update: &provisioning.ServerUpdate{
						StartedAt:       time.Now(),
						Step:            provisioning.ServerUpdateStepRestore,
						StepTriggeredAt: time.Now(),
					},
				},
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name: "incus",
						},
					},
				},
			},
			doCallback: func(_ context.Context, _ func(ctx context.Context, err error)) {
				// don't perform the callback
			},

			assertErr:           errassert.RetryableErrorContains(`Step "restore" for server "one" is in flight`),
			assertLog:           log.Noop,
			wantRepoUpdateCalls: 0,
		},
		{
			name:             "success - cluster update - attempt limit reached",
			argClusterUpdate: true,
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				StatusInternal: provisioning.ServerStatusInternal{
					Update: &provisioning.ServerUpdate{
						StartedAt: time.Now(),
						Step:      provisioning.ServerUpdateStepRestore,
						Retries:   3,
						LastError: "boom!",
					},
				},
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name: "incus",
						},
					},
				},
			},
			doCallback: func(_ context.Context, _ func(ctx context.Context, err error)) {
				// don't perform the callback
			},

			assertErr:           errassert.TerminalErrorContains(`Failed to restore server "one" in 3 attempts`),
			assertLog:           log.Noop,
			wantRepoUpdateCalls: 0,
		},
		{
			name: "error - callback error",
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name:          "incus",
							InMaintenance: api.InMaintenanceEvacuated,
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, boom.Error)
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailNone,
			wantLastUpdatedInMaintenance: api.InMaintenanceEvacuated,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
		},
		{
			name: "error - callback error - previous state transient",
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name:          "incus",
							InMaintenance: api.InMaintenanceRestoring,
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, boom.Error)
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailNone,
			wantLastUpdatedInMaintenance: api.InMaintenanceEvacuated,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
		},
		{
			name:             "error - cluster update - callback error",
			argClusterUpdate: true,
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				StatusInternal: provisioning.ServerStatusInternal{
					Update: &provisioning.ServerUpdate{
						StartedAt: stepTriggeredAt,
					},
				},
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name:          "incus",
							InMaintenance: api.InMaintenanceEvacuated,
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, boom.Error)
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailNone,
			wantLastUpdatedInMaintenance: api.InMaintenanceEvacuated,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
			wantLastUpdatedServerUpdate: &provisioning.ServerUpdate{
				StartedAt:    stepTriggeredAt,
				Step:         provisioning.ServerUpdateStepRestore,
				Retries:      1,
				FirstError:   "boom!",
				LastError:    "boom!",
				FailedAt:     stepTriggeredAt,
				RestoreError: "boom!",
			},
		},
		{
			name:             "error - repo.GetByName",
			repoGetByNameErr: boom.Error,

			assertErr:           boom.ErrorIs,
			assertLog:           log.Noop,
			wantRepoUpdateCalls: 0,
		},
		{
			name: "error - not type incus",
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeOperationsCenter,
			},

			assertErr:           errassert.OperationNotPermittedError,
			assertLog:           log.Noop,
			wantRepoUpdateCalls: 0,
		},
		{
			name: "error - not type incus - not a cluster member",
			repoGetByName: provisioning.Server{
				Name:   "one",
				Status: api.ServerStatusReady,
				Type:   api.ServerTypeOperationsCenter,
			},

			assertErr:           errassert.OperationNotPermittedErrorContains(`Server "one" is not of type "incus"`),
			assertLog:           log.Noop,
			wantRepoUpdateCalls: 0,
		},
		{
			name: "error - not a cluster member",
			repoGetByName: provisioning.Server{
				Name:   "one",
				Status: api.ServerStatusReady,
				Type:   api.ServerTypeIncus,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name: "incus",
						},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			doCallback: func(context.Context, func(context.Context, error)) {},

			assertErr:           errassert.OperationNotPermittedErrorContains(`Server "one" is not a cluster member`),
			assertLog:           log.Noop,
			wantRepoUpdateCalls: 0,
		},
		{
			name:     "error - not a cluster member - force",
			argForce: true,
			repoGetByName: provisioning.Server{
				Name:   "one",
				Status: api.ServerStatusReady,
				Type:   api.ServerTypeIncus,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name: "incus",
						},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: false,
			doCallback: func(context.Context, func(context.Context, error)) {},

			assertErr:           errassert.OperationNotPermittedErrorContains(`Server "one" is not a cluster member`),
			assertLog:           log.Noop,
			wantRepoUpdateCalls: 0,
		},
		{
			name: "error - cluster lifecycle operation not permitted",
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name: "incus",
						},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: false,

			assertErr:           errassert.OperationNotPermittedErrorContains("Lifecycle operations for server"),
			assertLog:           log.Noop,
			wantRepoUpdateCalls: 0,
		},
		{
			name: "error - repo.Update",
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name: "incus",
						},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			repoUpdateErrs: queue.Errs{
				boom.Error,
			},

			assertErr:                    boom.ErrorIs,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          1,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailReadyRestoring,
			wantLastUpdatedInMaintenance: api.InMaintenanceRestoring,
		},
		{
			name:             "error - cluster update - no active run",
			argClusterUpdate: true,
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				StatusInternal: provisioning.ServerStatusInternal{
					Update: &provisioning.ServerUpdate{
						EvacuatedByRun: true,
					},
				},
			},
			doCallback: func(context.Context, func(context.Context, error)) {},

			assertErr:                    errassert.TerminalErrorContains(`Server "one" does not take part in a cluster operation`),
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          0,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailNone,
			wantLastUpdatedInMaintenance: api.NotInMaintenance,
			wantEmittedWarningTypes:      nil,
			wantWarningRemoveStaleCalls:  0,
			wantLastUpdatedServerUpdate:  nil,
		},
		{
			name:             "success - cluster update - callback reports already restoring",
			argClusterUpdate: true,
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				StatusInternal: provisioning.ServerStatusInternal{
					Update: &provisioning.ServerUpdate{
						StartedAt: stepTriggeredAt,
					},
				},
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name:          "incus",
							InMaintenance: api.InMaintenanceEvacuated,
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, fmt.Errorf("operation failed: %w", provisioning.ErrAlreadyRestoring))
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Contains("An earlier attempt of the step is still running on the server server=one step=restore"),
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailReadyRestoring,
			wantLastUpdatedInMaintenance: api.InMaintenanceRestoring,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
			wantWarningRemoveStaleCalls:  0,
			wantLastUpdatedServerUpdate: &provisioning.ServerUpdate{
				StartedAt:              stepTriggeredAt,
				Step:                   provisioning.ServerUpdateStepRestore,
				StepTriggeredAt:        stepTriggeredAt,
				Retries:                1,
				LastError:              "operation failed: cluster member is already restoring",
				AlreadyRunningAccepted: true,
				RestoreTriggeredAt:     stepTriggeredAt,
			},
		},
		{
			name:             "success - cluster update - active run - callback success",
			argClusterUpdate: true,
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				StatusInternal: provisioning.ServerStatusInternal{
					Update: &provisioning.ServerUpdate{
						StartedAt:    stepTriggeredAt,
						RestoreError: "earlier restore failed",
					},
				},
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name:          "incus",
							InMaintenance: api.InMaintenanceEvacuated,
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, nil)
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailReadyRestoring,
			wantLastUpdatedInMaintenance: api.InMaintenanceRestoring,
			wantEmittedWarningTypes:      nil,
			wantWarningRemoveStaleCalls:  1,
			wantLastUpdatedServerUpdate: &provisioning.ServerUpdate{
				StartedAt:          stepTriggeredAt,
				Step:               provisioning.ServerUpdateStepRestore,
				StepTriggeredAt:    stepTriggeredAt,
				Retries:            1,
				RestoreSucceededAt: stepTriggeredAt,
			},
		},
		{
			name:             "error - cluster update - active run - callback error",
			argClusterUpdate: true,
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				StatusInternal: provisioning.ServerStatusInternal{
					Update: &provisioning.ServerUpdate{
						StartedAt: stepTriggeredAt,
					},
				},
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name:          "incus",
							InMaintenance: api.InMaintenanceEvacuated,
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, boom.Error)
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailNone,
			wantLastUpdatedInMaintenance: api.InMaintenanceEvacuated,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
			wantWarningRemoveStaleCalls:  0,
			wantLastUpdatedServerUpdate: &provisioning.ServerUpdate{
				StartedAt:    stepTriggeredAt,
				Step:         provisioning.ServerUpdateStepRestore,
				Retries:      1,
				FirstError:   boom.Error.Error(),
				LastError:    boom.Error.Error(),
				FailedAt:     stepTriggeredAt,
				RestoreError: boom.Error.Error(),
			},
		},
		{
			name:             "error - cluster update - active run - callback without an outcome",
			argClusterUpdate: true,
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				StatusInternal: provisioning.ServerStatusInternal{
					Update: &provisioning.ServerUpdate{
						StartedAt: stepTriggeredAt,
					},
				},
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name:          "incus",
							InMaintenance: api.InMaintenanceEvacuated,
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, fmt.Errorf("%w: %w", provisioning.ErrOperationOutcomeUnknown, boom.Error))
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailNone,
			wantLastUpdatedInMaintenance: api.InMaintenanceEvacuated,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
			wantWarningRemoveStaleCalls:  0,
			wantLastUpdatedServerUpdate: &provisioning.ServerUpdate{
				StartedAt:          stepTriggeredAt,
				Step:               provisioning.ServerUpdateStepRestore,
				Retries:            1,
				FirstError:         provisioning.ErrOperationOutcomeUnknown.Error() + ": " + boom.Error.Error(),
				LastError:          provisioning.ErrOperationOutcomeUnknown.Error() + ": " + boom.Error.Error(),
				FailedAt:           stepTriggeredAt,
				RestoreTriggeredAt: stepTriggeredAt,
			},
		},
		{
			name:             "error - cluster update - active run - callback already restoring for the second time",
			argClusterUpdate: true,
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				StatusInternal: provisioning.ServerStatusInternal{
					Update: &provisioning.ServerUpdate{
						StartedAt:              stepTriggeredAt,
						Step:                   provisioning.ServerUpdateStepRestore,
						StepTriggeredAt:        stepTriggeredAt.Add(-provisioning.ServerUpdateStepRestore.Timeout() - time.Second),
						Retries:                1,
						AlreadyRunningAccepted: true,
					},
				},
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name:          "incus",
							InMaintenance: api.InMaintenanceEvacuated,
						},
					},
				},
			},
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, provisioning.ErrAlreadyRestoring)
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailNone,
			wantLastUpdatedInMaintenance: api.InMaintenanceEvacuated,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
			wantWarningRemoveStaleCalls:  0,
			wantLastUpdatedServerUpdate: &provisioning.ServerUpdate{
				StartedAt:              stepTriggeredAt,
				Step:                   provisioning.ServerUpdateStepRestore,
				Retries:                2,
				FirstError:             provisioning.ErrAlreadyRestoring.Error(),
				LastError:              provisioning.ErrAlreadyRestoring.Error(),
				FailedAt:               stepTriggeredAt,
				AlreadyRunningAccepted: true,
				RestoreTriggeredAt:     stepTriggeredAt,
			},
		},
		{
			name:             "error - cluster update - active run - client.Restore",
			argClusterUpdate: true,
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				StatusInternal: provisioning.ServerStatusInternal{
					Update: &provisioning.ServerUpdate{
						StartedAt: stepTriggeredAt,
					},
				},
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name:          "incus",
							InMaintenance: api.InMaintenanceEvacuated,
						},
					},
				},
			},
			clientRestoreErr: boom.Error,
			doCallback: func(_ context.Context, _ func(ctx context.Context, err error)) {
				// The operation is not started, so there is no outcome to report.
			},

			assertErr:                    boom.ErrorIs,
			assertLog:                    log.Noop,
			wantRepoUpdateCalls:          2,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailNone,
			wantLastUpdatedInMaintenance: api.InMaintenanceEvacuated,
			wantEmittedWarningTypes:      nil,
			wantWarningRemoveStaleCalls:  0,
			wantLastUpdatedServerUpdate: &provisioning.ServerUpdate{
				StartedAt:          stepTriggeredAt,
				Step:               provisioning.ServerUpdateStepRestore,
				Retries:            1,
				FirstError:         boom.Error.Error(),
				LastError:          boom.Error.Error(),
				FailedAt:           stepTriggeredAt,
				RestoreTriggeredAt: stepTriggeredAt,
			},
		},
		{
			name: "success - callback reports already restoring outside of a cluster update",
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name:          "incus",
							InMaintenance: api.InMaintenanceEvacuated,
						},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, fmt.Errorf("operation failed: %w", provisioning.ErrAlreadyRestoring))
			},

			assertErr:                    require.NoError,
			assertLog:                    log.Contains("An earlier attempt of the step is still running on the server server=one step=restore"),
			wantRepoUpdateCalls:          1,
			wantLastUpdatedStatusDetail:  api.ServerStatusDetailReadyRestoring,
			wantLastUpdatedInMaintenance: api.InMaintenanceRestoring,
			wantEmittedWarningTypes:      []api.WarningType{api.WarningTypeServerLifecycleOperationFailed},
			wantWarningRemoveStaleCalls:  0,
		},
		{
			name: "error - client.Restore",
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name: "incus",
						},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			clientRestoreErr: boom.Error,
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, nil)
			},

			assertErr:                   boom.ErrorIs,
			assertLog:                   log.Noop,
			wantRepoUpdateCalls:         2,
			wantWarningRemoveStaleCalls: 1,
		},
		{
			name: "error - client.Restore and reverter error",
			repoGetByName: provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Status:  api.ServerStatusReady,
				Type:    api.ServerTypeIncus,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name: "incus",
						},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			repoUpdateErrs: queue.Errs{
				nil,
				boom.Error,
			},
			clientRestoreErr: boom.Error,
			doCallback: func(ctx context.Context, f func(ctx context.Context, err error)) {
				f(ctx, nil)
			},

			assertErr:           boom.ErrorIs,
			assertLog:           log.Match("Failed to restore previous server state after failed to trigger restore server=one err=boom!"),
			wantRepoUpdateCalls: 2,

			wantWarningRemoveStaleCalls: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, true)

			var lastUpdated provisioning.Server
			repo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return &tc.repoGetByName, tc.repoGetByNameErr
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
					lastUpdated = server
					return tc.repoUpdateErrs.PopOrNil(t)
				},
			}

			client := &adapterMock.ServerClientPortMock{
				RestoreFunc: func(ctx context.Context, server provisioning.Server, restoreModeSkip bool, callback func(ctx context.Context, err error)) error {
					tc.doCallback(logger.DetachedContext(ctx), callback)
					return tc.clientRestoreErr
				},
			}

			clusterSvc := &svcMock.ClusterServiceMock{
				IsInstanceLifecycleOperationPermittedFunc: func(ctx context.Context, name string) bool {
					return tc.clusterSvcIsInstanceLifecycleOperationPermitted
				},
			}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					return provisioning.Updates{}, nil
				},
			}

			var emittedWarningTypes []api.WarningType
			warningSvc := &adapterMock.WarningServicePortMock{
				EmitFunc: func(ctx context.Context, w warning.Warning) {
					gotScope := api.WarningScope{Scope: w.Scope, EntityType: w.EntityType, Entity: w.Entity}
					require.Equal(t, lifecycleOperationWarningScope, gotScope, "scope of the emitted warning")
					emittedWarningTypes = append(emittedWarningTypes, w.Type)
				},
				RemoveStaleFunc: func(ctx context.Context, scope api.WarningScope, newWarnings warning.Warnings) {
					require.Equal(t, lifecycleOperationWarningScope, scope, "scope of the removed warnings")
				},
			}

			serverSvc := provisioningServer.New(
				repo, client, nil, nil, clusterSvc, nil, updateSvc, tls.Certificate{},
				provisioningServer.WithWarningEmitter(warningSvc),
				provisioningServer.WithNow(func() time.Time { return stepTriggeredAt }),
			)

			// Run test
			err := serverSvc.RestoreSystemByName(ctx, "one", tc.argClusterUpdate, tc.argForce, tc.argRestoreModeSkip)

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)
			require.Empty(t, tc.repoUpdateErrs)
			require.Equal(t, tc.wantLastUpdatedStatusDetail, lastUpdated.StatusDetail, "status detail of the last stored server")
			require.Equal(t, tc.wantLastUpdatedInMaintenance, incusInMaintenance(lastUpdated), "maintenance state of Incus of the last stored server")
			require.Equal(t, tc.wantEmittedWarningTypes, emittedWarningTypes, "types of the emitted warnings")
			require.Len(t, warningSvc.RemoveStaleCalls(), tc.wantWarningRemoveStaleCalls, "calls to remove stale warnings")
			require.Len(t, repo.UpdateCalls(), tc.wantRepoUpdateCalls, "servers stored in the repository")
			require.Equal(t, tc.wantLastUpdatedServerUpdate, lastUpdated.StatusInternal.Update, "the step of the rolling update and its recorded errors")
		})
	}
}

func TestServerService_RestoreSystemByName_recordsSuccessBeforeRemovingWarnings(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

	// Setup
	stored := provisioning.Server{
		Name:    "one",
		Cluster: new("cluster"),
		Type:    api.ServerTypeIncus,
		Status:  api.ServerStatusReady,
		StatusInternal: provisioning.ServerStatusInternal{
			Update: &provisioning.ServerUpdate{StartedAt: now},
		},
	}

	repo := &repoMock.ServerRepoMock{
		GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
			server := stored.Clone()
			return &server, nil
		},
		UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
			stored = server.Clone()
			return nil
		},
	}

	client := &adapterMock.ServerClientPortMock{
		RestoreFunc: func(ctx context.Context, server provisioning.Server, restoreModeSkip bool, callback func(ctx context.Context, err error)) error {
			callback(ctx, nil)
			return nil
		},
	}

	updateSvc := &svcMock.UpdateServiceMock{
		GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
			return provisioning.Updates{}, nil
		},
	}

	var succeededAt []time.Time
	warningSvc := &adapterMock.WarningServicePortMock{
		RemoveStaleFunc: func(ctx context.Context, scope api.WarningScope, newWarnings warning.Warnings) {
			succeededAt = append(succeededAt, stored.StatusInternal.Update.RestoreSucceededAt)
		},
	}

	serverSvc := provisioningServer.New(
		repo, client, nil, nil, nil, nil, updateSvc, tls.Certificate{},
		provisioningServer.WithWarningEmitter(warningSvc),
		provisioningServer.WithNow(func() time.Time { return now }),
	)

	// Run test
	err := serverSvc.RestoreSystemByName(t.Context(), "one", true, false, false)

	// Assert
	require.NoError(t, err)
	require.Equal(t, []time.Time{now}, succeededAt, "the control loop sees the success, before the warnings are removed")
}

func TestServerService_PostRestoreSystemDoneByName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		argRestoreModeSkip bool
		repoGetByName      provisioning.Server
		repoGetByNameErr   error
		repoUpdateErr      error

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success",
			repoGetByName: provisioning.Server{
				Name:   "one",
				Status: api.ServerStatusReady,
				Type:   api.ServerTypeIncus,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name: "incus",
						},
					},
				},
			},

			assertErr: require.NoError,
		},
		{
			name:             "error - repo.GetByName",
			repoGetByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - not type incus",
			repoGetByName: provisioning.Server{
				Name:   "one",
				Status: api.ServerStatusReady,
				Type:   api.ServerTypeOperationsCenter,
			},

			assertErr: errassert.OperationNotPermittedError,
		},
		{
			name: "error - repo.Update",
			repoGetByName: provisioning.Server{
				Name:   "one",
				Status: api.ServerStatusReady,
				Type:   api.ServerTypeIncus,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name: "incus",
						},
					},
				},
			},
			repoUpdateErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			repo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return &tc.repoGetByName, tc.repoGetByNameErr
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
					return tc.repoUpdateErr
				},
			}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					return provisioning.Updates{}, nil
				},
			}

			serverSvc := provisioningServer.New(
				repo, nil, nil, nil, nil, nil, updateSvc, tls.Certificate{},
				provisioningServer.WithWarningEmitter(provisioning.NoopWarningService{}),
			)

			// Run test
			err := serverSvc.PostRestoreSystemDoneByName(t.Context(), "one")

			// Assert
			tc.assertErr(t, err)
		})
	}
}

func TestServerService_PostRestoreSystemDoneByName_storedServer(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC)
	lastStatusUpdated := now.Add(-10 * time.Minute)

	tests := []struct {
		name         string
		status       api.ServerStatus
		statusDetail api.ServerStatusDetail

		wantStatus            api.ServerStatus
		wantStatusDetail      api.ServerStatusDetail
		wantLastStatusUpdated time.Time
	}{
		{
			name:         "restoring",
			status:       api.ServerStatusReady,
			statusDetail: api.ServerStatusDetailReadyRestoring,

			wantStatus:            api.ServerStatusReady,
			wantStatusDetail:      api.ServerStatusDetailNone,
			wantLastStatusUpdated: now,
		},
		{
			name:         "ready without a status detail",
			status:       api.ServerStatusReady,
			statusDetail: api.ServerStatusDetailNone,

			wantStatus:            api.ServerStatusReady,
			wantStatusDetail:      api.ServerStatusDetailNone,
			wantLastStatusUpdated: lastStatusUpdated,
		},
		{
			name:         "unresponsive",
			status:       api.ServerStatusOffline,
			statusDetail: api.ServerStatusDetailOfflineUnresponsive,

			wantStatus:            api.ServerStatusOffline,
			wantStatusDetail:      api.ServerStatusDetailOfflineUnresponsive,
			wantLastStatusUpdated: lastStatusUpdated,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var stored provisioning.Server
			repo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return &provisioning.Server{
						Name:              "one",
						Type:              api.ServerTypeIncus,
						Status:            tc.status,
						StatusDetail:      tc.statusDetail,
						LastStatusUpdated: lastStatusUpdated,
						StatusInternal: provisioning.ServerStatusInternal{
							Update: &provisioning.ServerUpdate{
								StartedAt:          lastStatusUpdated,
								RestoreSucceededAt: lastStatusUpdated,
							},
						},
					}, nil
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
					stored = server.Clone()
					return nil
				},
			}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					return provisioning.Updates{}, nil
				},
			}

			serverSvc := provisioningServer.New(
				repo, nil, nil, nil, nil, nil, updateSvc, tls.Certificate{},
				provisioningServer.WithWarningEmitter(provisioning.NoopWarningService{}),
				provisioningServer.WithNow(func() time.Time { return now }),
			)

			// Run test
			err := serverSvc.PostRestoreSystemDoneByName(t.Context(), "one")

			// Assert
			require.NoError(t, err)
			require.Equal(t, tc.wantStatus, stored.Status, "status")
			require.Equal(t, tc.wantStatusDetail, stored.StatusDetail, "only the status detail of the restore is reset")
			require.Equal(t, tc.wantLastStatusUpdated, stored.LastStatusUpdated, "time of the last status change")
			require.Equal(t, &provisioning.ServerUpdate{StartedAt: lastStatusUpdated}, stored.StatusInternal.Update, "the restore is settled")
		})
	}
}

func TestServerService_UpdateSystemByName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                                            string
		argUpdateRequest                                api.ServerUpdatePost
		argForce                                        bool
		repoGetByName                                   provisioning.Server
		repoGetByNameErr                                error
		repoUpdateErrs                                  queue.Errs
		clientUpdateOSErr                               error
		clientUpdateApplicationErr                      error
		channelSvcGetByNameErr                          error
		clusterSvcIsInstanceLifecycleOperationPermitted bool
		registerUnreachableBMCClient                    bool

		updateSvcGetAllWithFilter provisioning.Updates

		assertErr               require.ErrorAssertionFunc
		assertLog               log.MatcherFunc
		wantUpdatedApplications []string
		wantStatusDetail        *api.ServerStatusDetail
		wantTriggeredUpdate     *provisioning.ServerTriggeredUpdate
		wantOSOnly              *bool
	}{
		{
			name: "success - no update triggered",
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr: require.NoError,
			assertLog: log.Noop,
		},
		{
			name: "success - trigger OS update - lifecycle operation permitted",
			argUpdateRequest: api.ServerUpdatePost{
				OS: api.ServerUpdateApplication{
					Name:          "os",
					TriggerUpdate: true,
				},
			},
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr: require.NoError,
			assertLog: log.Noop,
		},
		{
			name:     "success - trigger OS update - force",
			argForce: true,
			argUpdateRequest: api.ServerUpdatePost{
				OS: api.ServerUpdateApplication{
					Name:          "os",
					TriggerUpdate: true,
				},
			},
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},

			assertErr: require.NoError,
			assertLog: log.Noop,
		},
		{
			name:             "error - repo.GetByName",
			repoGetByNameErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Noop,
		},
		{
			name: "error - server not ready",
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusPending, // server not ready
			},

			assertErr: errassert.OperationNotPermittedError,
			assertLog: log.Noop,
		},
		{
			name: "error - cluster lifecycle operation not permitted",
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: false,

			assertErr: errassert.OperationNotPermittedErrorContains("Lifecycle operations for server"),
			assertLog: log.Noop,
		},
		{
			name: "error - repo.Update",
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			repoUpdateErrs: queue.Errs{
				boom.Error,
			},

			assertErr: boom.ErrorIs,
			assertLog: log.Noop,
		},
		{
			name: "error - UpdateSystemUpdate - channelSvc.GetByName",
			argUpdateRequest: api.ServerUpdatePost{
				OS: api.ServerUpdateApplication{
					Name:          "os",
					TriggerUpdate: true,
				},
			},
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			channelSvcGetByNameErr:                          boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Noop,
		},
		{
			name: "error - client.UpdateOS",
			argUpdateRequest: api.ServerUpdatePost{
				OS: api.ServerUpdateApplication{
					Name:          "os",
					TriggerUpdate: true,
				},
			},
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			clientUpdateOSErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Noop,
		},
		{
			name: "error - client.UpdateOS and reverter error",
			argUpdateRequest: api.ServerUpdatePost{
				OS: api.ServerUpdateApplication{
					Name:          "os",
					TriggerUpdate: true,
				},
			},
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			repoUpdateErrs: queue.Errs{
				nil,
				boom.Error,
			},
			clientUpdateOSErr: boom.Error,

			assertErr: boom.ErrorIs,
			assertLog: log.Match("Failed to restore previous server state after failed to update the system server=one err=.*boom!"),
		},
		{
			name: "success - trigger OS update - unreachable BMC",
			argUpdateRequest: api.ServerUpdatePost{
				OS: api.ServerUpdateApplication{
					Name:          "os",
					TriggerUpdate: true,
				},
			},
			repoGetByName: provisioning.Server{
				Name:          "operations-center",
				Type:          api.ServerTypeOperationsCenter,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
				BMCConfig: api.BMCConfig{
					APIType:            api.BMCAPITypeRedfishV1Generic,
					Endpoint:           "https://bmc.example.com/",
					AutoPinCertificate: true,
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			registerUnreachableBMCClient:                    true,

			assertErr: require.NoError,
			assertLog: log.Noop,
		},
		{
			name: "success - trigger application update only",
			argUpdateRequest: api.ServerUpdatePost{
				Applications: []api.ServerUpdateApplication{
					{
						Name:          "incus",
						TriggerUpdate: true,
					},
					{
						Name:          "openfga",
						TriggerUpdate: false,
					},
				},
			},
			repoGetByName: provisioning.Server{
				Name:          "one",
				Type:          api.ServerTypeIncus,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{Name: "incus"},
						{Name: "openfga"},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr:               require.NoError,
			assertLog:               log.Noop,
			wantUpdatedApplications: []string{"incus"},
			wantStatusDetail:        new(api.ServerStatusDetailReadyUpdatingApplication),
		},
		{
			// The versions the triggered components are expected to reach are taken
			// from the update channel and recorded, so that polling can tell which of
			// them the update is waiting for.
			name: "success - trigger application update, expected versions are recorded",
			argUpdateRequest: api.ServerUpdatePost{
				Applications: []api.ServerUpdateApplication{
					{
						Name:          "incus",
						TriggerUpdate: true,
					},
					{
						Name:          "openfga",
						TriggerUpdate: false,
					},
				},
			},
			repoGetByName: provisioning.Server{
				Name:          "one",
				Type:          api.ServerTypeIncus,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
				VersionData: api.ServerVersionData{
					OS: api.OSVersionData{
						Name:    "IncusOS",
						Version: "1",
					},
					Applications: []api.ApplicationVersionData{
						{Name: "incus", Version: "1"},
						{Name: "openfga", Version: "1"},
					},
				},
			},
			updateSvcGetAllWithFilter: provisioning.Updates{
				{
					ID:      2,
					UUID:    uuidgen.FromPattern(t, "2"),
					Version: "2",
					Files: provisioning.UpdateFiles{
						{
							Filename: "x86_64/IncusOS_20260610.img.gz",
						},
						{
							Filename: "x86_64/incus.raw.gz",
						},
						{
							Filename: "x86_64/openfga.raw.gz",
						},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr:               require.NoError,
			assertLog:               log.Noop,
			wantUpdatedApplications: []string{"incus"},
			wantStatusDetail:        new(api.ServerStatusDetailReadyUpdatingApplication),
			wantTriggeredUpdate: &provisioning.ServerTriggeredUpdate{
				Applications: map[string]string{
					"incus": "2",
				},
			},
		},
		{
			name: "success - trigger OS update, covered applications are recorded",
			argUpdateRequest: api.ServerUpdatePost{
				OS: api.ServerUpdateApplication{
					Name:          "os",
					TriggerUpdate: true,
				},
			},
			repoGetByName: provisioning.Server{
				Name:          "one",
				Type:          api.ServerTypeIncus,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
				VersionData: api.ServerVersionData{
					OS: api.OSVersionData{
						Name:    "IncusOS",
						Version: "1",
					},
					Applications: []api.ApplicationVersionData{
						{Name: "incus", Version: "1"},
						{Name: "openfga", Version: "2"},
					},
				},
			},
			updateSvcGetAllWithFilter: provisioning.Updates{
				{
					ID:      2,
					UUID:    uuidgen.FromPattern(t, "2"),
					Version: "2",
					Files: provisioning.UpdateFiles{
						{
							Filename: "x86_64/IncusOS_20260610.img.gz",
						},
						{
							Filename: "x86_64/incus.raw.gz",
						},
						{
							Filename: "x86_64/openfga.raw.gz",
						},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr:               require.NoError,
			assertLog:               log.Noop,
			wantUpdatedApplications: nil,
			wantStatusDetail:        new(api.ServerStatusDetailReadyUpdatingOS),
			wantTriggeredUpdate: &provisioning.ServerTriggeredUpdate{
				OS: "2",
				Applications: map[string]string{
					"incus": "2",
				},
			},
		},
		{
			name: "success - trigger OS only update, no application is recorded",
			argUpdateRequest: api.ServerUpdatePost{
				OS: api.ServerUpdateApplication{
					Name:          "os",
					TriggerUpdate: true,
				},
				OSOnly: true,
			},
			repoGetByName: provisioning.Server{
				Name:          "one",
				Type:          api.ServerTypeIncus,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
				VersionData: api.ServerVersionData{
					OS: api.OSVersionData{
						Name:    "IncusOS",
						Version: "1",
					},
					Applications: []api.ApplicationVersionData{
						{Name: "incus", Version: "1"},
						{Name: "openfga", Version: "2"},
					},
				},
			},
			updateSvcGetAllWithFilter: provisioning.Updates{
				{
					ID:      2,
					UUID:    uuidgen.FromPattern(t, "2"),
					Version: "2",
					Files: provisioning.UpdateFiles{
						{
							Filename: "x86_64/IncusOS_20260610.img.gz",
						},
						{
							Filename: "x86_64/incus.raw.gz",
						},
						{
							Filename: "x86_64/openfga.raw.gz",
						},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr:               require.NoError,
			assertLog:               log.Noop,
			wantUpdatedApplications: nil,
			wantStatusDetail:        new(api.ServerStatusDetailReadyUpdatingOS),
			wantTriggeredUpdate: &provisioning.ServerTriggeredUpdate{
				OS: "2",
			},
			wantOSOnly: new(true),
		},
		{
			name: "error - OS only update without an OS update",
			argUpdateRequest: api.ServerUpdatePost{
				OS: api.ServerUpdateApplication{
					Name:          "os",
					TriggerUpdate: false,
				},
				OSOnly: true,
			},
			repoGetByName: provisioning.Server{
				Name:          "one",
				Type:          api.ServerTypeIncus,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr: errassert.ValidationErrorContains(`An update restricted to the OS requires an update of the OS`),
			assertLog: log.Noop,
		},
		{
			name: "error - OS update combined with application update",
			argUpdateRequest: api.ServerUpdatePost{
				OS: api.ServerUpdateApplication{
					Name:          "os",
					TriggerUpdate: true,
				},
				Applications: []api.ServerUpdateApplication{
					{
						Name:          "incus",
						TriggerUpdate: true,
					},
				},
			},
			repoGetByName: provisioning.Server{
				Name:          "one",
				Type:          api.ServerTypeIncus,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{Name: "incus"},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr:               errassert.ValidationErrorContains(`An update of the OS covers the applications as well`),
			assertLog:               log.Noop,
			wantUpdatedApplications: nil,
		},
		{
			name: "error - application not installed on server",
			argUpdateRequest: api.ServerUpdatePost{
				Applications: []api.ServerUpdateApplication{
					{
						Name:          "not-installed",
						TriggerUpdate: true,
					},
				},
			},
			repoGetByName: provisioning.Server{
				Name:          "one",
				Type:          api.ServerTypeIncus,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{Name: "incus"},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,

			assertErr:               errassert.ValidationErrorContains(`Application "not-installed" is not installed on server "one"`),
			assertLog:               log.Noop,
			wantUpdatedApplications: nil,
		},
		{
			name: "error - client.UpdateApplication",
			argUpdateRequest: api.ServerUpdatePost{
				Applications: []api.ServerUpdateApplication{
					{
						Name:          "incus",
						TriggerUpdate: true,
					},
				},
			},
			repoGetByName: provisioning.Server{
				Name:          "one",
				Type:          api.ServerTypeIncus,
				Channel:       "stable",
				ConnectionURL: "https://one/",
				Certificate:   new("certificate"),
				Status:        api.ServerStatusReady,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{Name: "incus"},
					},
				},
			},
			clusterSvcIsInstanceLifecycleOperationPermitted: true,
			clientUpdateApplicationErr:                      boom.Error,

			assertErr:               boom.ErrorIs,
			assertLog:               log.Noop,
			wantUpdatedApplications: []string{"incus"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, true)

			var gotStatusDetail *api.ServerStatusDetail
			var gotTriggeredUpdate *provisioning.ServerTriggeredUpdate

			repo := &repoMock.ServerRepoMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return nil, nil
				},
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					// Return a copy, since the server is also queried by the background
					// poll, which would otherwise share the same instance.
					server := tc.repoGetByName
					return &server, tc.repoGetByNameErr
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
					// The background poll marks the server as unresponsive, since the
					// connection test is mocked to fail. Such updates are not subject of
					// this test and must not consume from the queue.
					if server.StatusDetail == api.ServerStatusDetailOfflineUnresponsive {
						return nil
					}

					// Record the status detail the update has been started with. Later
					// updates are the reverter restoring the previous state.
					if gotStatusDetail == nil {
						gotStatusDetail = &server.StatusDetail

						if server.StatusInternal.Update != nil {
							gotTriggeredUpdate = server.StatusInternal.Update.Triggered
						}
					}

					return tc.repoUpdateErrs.PopOrNil(t)
				},
			}

			client := &adapterMock.ServerClientPortMock{
				UpdateOSFunc: func(ctx context.Context, server provisioning.Server, osOnly bool) error {
					return tc.clientUpdateOSErr
				},
				UpdateApplicationFunc: func(ctx context.Context, server provisioning.Server, application string) error {
					return tc.clientUpdateApplicationErr
				},
				PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
					return errors.New("") // short circuit pollServer, since we don't care about this part in this test.
				},
				IsReadyFunc: func(ctx context.Context, server provisioning.Server) error {
					return nil
				},
				UpdateUpdateConfigFunc: func(ctx context.Context, server provisioning.Server, providerConfig provisioning.ServerSystemUpdate) error {
					return nil
				},
			}

			clusterSvc := &svcMock.ClusterServiceMock{
				IsInstanceLifecycleOperationPermittedFunc: func(ctx context.Context, name string) bool {
					return tc.clusterSvcIsInstanceLifecycleOperationPermitted
				},
			}

			channelSvc := &svcMock.ChannelServiceMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Channel, error) {
					return &provisioning.Channel{}, tc.channelSvcGetByNameErr
				},
			}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					return tc.updateSvcGetAllWithFilter, nil
				},
			}

			opts := []provisioningServer.Option{
				provisioningServer.WithWarningEmitter(provisioning.NoopWarningService{}),
			}
			if tc.registerUnreachableBMCClient {
				bmcClient := &adapterMock.BMCServerClientPortMock{
					ConnectionTestFunc: func(ctx context.Context, server provisioning.Server) (string, error) {
						return "", boom.Error
					},
				}

				opts = append(opts, provisioningServer.AddBMCServerClient(api.BMCAPITypeRedfishV1Generic, bmcClient))
			}

			serverSvc := provisioningServer.New(
				repo, client, nil, nil, clusterSvc, channelSvc, updateSvc, tls.Certificate{},
				opts...,
			)

			// Run test
			err := serverSvc.UpdateSystemByName(ctx, "one", tc.argUpdateRequest, tc.argForce)

			serverSvc.WaitBackgroundTasks()

			// Assert
			tc.assertErr(t, err)
			tc.assertLog(t, logBuf)

			require.Empty(t, tc.repoUpdateErrs)

			var updatedApplications []string
			for _, call := range client.UpdateApplicationCalls() {
				updatedApplications = append(updatedApplications, call.Application)
			}

			require.Equal(t, tc.wantUpdatedApplications, updatedApplications)

			if tc.wantOSOnly != nil {
				updateOSCalls := client.UpdateOSCalls()
				require.Len(t, updateOSCalls, 1)
				require.Equal(t, *tc.wantOSOnly, updateOSCalls[0].OsOnly)
			}

			if tc.wantStatusDetail != nil {
				require.Equal(t, *tc.wantStatusDetail, ptr.From(gotStatusDetail))
			}

			if tc.wantTriggeredUpdate != nil {
				require.NotNil(t, gotTriggeredUpdate)
				require.Equal(t, tc.wantTriggeredUpdate.OS, gotTriggeredUpdate.OS)
				require.Equal(t, tc.wantTriggeredUpdate.Applications, gotTriggeredUpdate.Applications)
				require.False(t, gotTriggeredUpdate.TriggeredAt.IsZero())
			}
		})
	}
}

func TestServerService_FactoryResetByName(t *testing.T) {
	tests := []struct {
		name                              string
		argName                           string
		argTokenID                        *uuid.UUID
		argTokenSeedName                  *string
		repoGetByName                     provisioning.Server
		repoGetByNameErr                  error
		clientPingErr                     error
		clientSystemFactoryResetErr       error
		tokenSvcGetTokenSeedByName        *provisioning.TokenSeed
		tokenSvcGetTokenSeedByNameErr     error
		tokenSvcCreate                    provisioning.Token
		tokenSvcCreateErr                 error
		tokenSvcGetTokenProviderConfig    *api.TokenProviderConfig
		tokenSvcGetTokenProviderConfigErr error
		repoDeleteByNameErr               error
		trustedClientCertificates         []string

		assertErr                   require.ErrorAssertionFunc
		wantApplicationsSeed        api.SeedApplications
		wantSystemFactoryResetCalls int
	}{
		{
			name:    "success - without tokenID and without tokenSeedName",
			argName: "one",
			repoGetByName: provisioning.Server{
				Name: "server01",
				Type: api.ServerTypeIncus,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name: "debug",
						},
						{
							Name: "incus-lts-7.0",
						},
					},
				},
			},
			tokenSvcGetTokenProviderConfig: &api.TokenProviderConfig{},

			assertErr: require.NoError,
			wantApplicationsSeed: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "incus-lts-7.0",
					},
				},
			},
			wantSystemFactoryResetCalls: 1,
		},
		{
			name:             "success - with tokenID and tokenSeedName",
			argName:          "one",
			argTokenID:       new(uuidgen.FromPattern(t, "1")),
			argTokenSeedName: new("some_seed"),
			repoGetByName: provisioning.Server{
				Name: "server01",
				Type: api.ServerTypeIncus,
			},
			tokenSvcGetTokenSeedByName:     &provisioning.TokenSeed{},
			tokenSvcGetTokenProviderConfig: &api.TokenProviderConfig{},

			assertErr: require.NoError,
			wantApplicationsSeed: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "incus",
					},
				},
			},
			wantSystemFactoryResetCalls: 1,
		},
		{
			name:             "success - with tokenID and tokenSeedName with applications and without version",
			argName:          "one",
			argTokenID:       new(uuidgen.FromPattern(t, "1")),
			argTokenSeedName: new("some_seed"),
			repoGetByName: provisioning.Server{
				Name: "server01",
				Type: api.ServerTypeIncus,
			},
			tokenSvcGetTokenSeedByName: &provisioning.TokenSeed{
				Seeds: provisioning.TokenImageSeedConfigs{
					Applications: api.SeedApplications{
						Version: "",
						Applications: []api.SeedApplication{
							{
								Name: "incus-lts-7.0",
							},
							{
								Name: "debug",
							},
						},
					},
				},
			},
			tokenSvcGetTokenProviderConfig: &api.TokenProviderConfig{},

			assertErr: require.NoError,
			wantApplicationsSeed: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "incus-lts-7.0",
					},
					{
						Name: "debug",
					},
				},
			},
			wantSystemFactoryResetCalls: 1,
		},
		{
			name:    "success - with trusted client certificates",
			argName: "one",
			repoGetByName: provisioning.Server{
				Name: "server01",
				Type: api.ServerTypeIncus,
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name: "incus-lts-7.0",
						},
					},
				},
			},
			tokenSvcGetTokenProviderConfig: &api.TokenProviderConfig{},
			trustedClientCertificates:      []string{testcert.ClientCertificate},

			assertErr: require.NoError,
			wantApplicationsSeed: api.SeedApplications{
				Version: "1",
				Applications: []api.SeedApplication{
					{
						Name: "incus-lts-7.0",
					},
				},
			},
			wantSystemFactoryResetCalls: 1,
		},
		{
			name:    "error - empty name",
			argName: "",

			assertErr:                   errassert.OperationNotPermittedError,
			wantApplicationsSeed:        api.SeedApplications{},
			wantSystemFactoryResetCalls: 0,
		},
		{
			name:    "error - repo.GetByName",
			argName: "one",
			repoGetByName: provisioning.Server{
				Name: "server01",
				Type: api.ServerTypeIncus,
			},
			repoGetByNameErr: boom.Error,

			assertErr:                   boom.ErrorIs,
			wantApplicationsSeed:        api.SeedApplications{},
			wantSystemFactoryResetCalls: 0,
		},
		{
			name:    "error - operations center",
			argName: "one",
			repoGetByName: provisioning.Server{
				Name: "operations-center",
				Type: api.ServerTypeOperationsCenter,
			},

			assertErr:                   errassert.OperationNotPermittedError,
			wantApplicationsSeed:        api.SeedApplications{},
			wantSystemFactoryResetCalls: 0,
		},
		{
			name:    "error - incus clustered",
			argName: "one",
			repoGetByName: provisioning.Server{
				Name:    "server01",
				Cluster: new("cluster"),
				Type:    api.ServerTypeIncus,
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				errassert.DomainError(domain.ErrOperationNotPermitted, api.ErrorReasonServerIsClusterMember)(tt, err, a...)
				errassert.HintIs("Remove the server from the cluster first. This also factory resets the server.")(tt, err, a...)
			},
			wantApplicationsSeed:        api.SeedApplications{},
			wantSystemFactoryResetCalls: 0,
		},
		{
			name:    "error - client.Ping",
			argName: "one",
			repoGetByName: provisioning.Server{
				Name: "server01",
				Type: api.ServerTypeIncus,
			},
			clientPingErr: boom.Error,

			assertErr:                   boom.ErrorIs,
			wantApplicationsSeed:        api.SeedApplications{},
			wantSystemFactoryResetCalls: 0,
		},
		{
			name:             "error - tokenSeedName without tokenID",
			argName:          "one",
			argTokenSeedName: new("some_seed"),
			repoGetByName: provisioning.Server{
				Name: "server01",
				Type: api.ServerTypeIncus,
			},

			assertErr:                   errassert.ValidationErrorContains("requires a token"),
			wantApplicationsSeed:        api.SeedApplications{},
			wantSystemFactoryResetCalls: 0,
		},
		{
			name:             "error - tokenSvc.GetTokenSeedByName",
			argName:          "one",
			argTokenID:       new(uuidgen.FromPattern(t, "1")),
			argTokenSeedName: new("some_seed"),
			repoGetByName: provisioning.Server{
				Name: "server01",
				Type: api.ServerTypeIncus,
			},
			tokenSvcGetTokenSeedByNameErr: boom.Error,

			assertErr:                   boom.ErrorIs,
			wantApplicationsSeed:        api.SeedApplications{},
			wantSystemFactoryResetCalls: 0,
		},
		{
			name:    "error - tokenSvc.Create",
			argName: "one",
			repoGetByName: provisioning.Server{
				Name: "server01",
				Type: api.ServerTypeIncus,
			},
			tokenSvcGetTokenProviderConfig: &api.TokenProviderConfig{},
			tokenSvcCreateErr:              boom.Error,

			assertErr:                   boom.ErrorIs,
			wantApplicationsSeed:        api.SeedApplications{},
			wantSystemFactoryResetCalls: 0,
		},
		{
			name:    "error - tokenSvc.GetTokenProviderConfig",
			argName: "one",
			repoGetByName: provisioning.Server{
				Name: "server01",
				Type: api.ServerTypeIncus,
			},
			tokenSvcGetTokenProviderConfigErr: boom.Error,

			assertErr:                   boom.ErrorIs,
			wantApplicationsSeed:        api.SeedApplications{},
			wantSystemFactoryResetCalls: 0,
		},
		{
			name:    "error - client.SystemFactoryReset",
			argName: "one",
			repoGetByName: provisioning.Server{
				Name: "server01",
				Type: api.ServerTypeIncus,
			},
			tokenSvcGetTokenProviderConfig: &api.TokenProviderConfig{},
			clientSystemFactoryResetErr:    boom.Error,

			assertErr: boom.ErrorIs,
			wantApplicationsSeed: api.SeedApplications{
				Version:      "1",
				Applications: []api.SeedApplication{},
			},
			wantSystemFactoryResetCalls: 1,
		},
		{
			name:    "error - repo.DeleteByName",
			argName: "one",
			repoGetByName: provisioning.Server{
				Name: "server01",
				Type: api.ServerTypeIncus,
			},
			tokenSvcGetTokenProviderConfig: &api.TokenProviderConfig{},
			repoDeleteByNameErr:            boom.Error,

			assertErr: boom.ErrorIs,
			wantApplicationsSeed: api.SeedApplications{
				Version:      "1",
				Applications: []api.SeedApplication{},
			},
			wantSystemFactoryResetCalls: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{
				HasIncusOSStateDirFunc: func() bool { return false },
				ClusteredFunc:          func() bool { return false },
			}, nil)

			err := config.UpdateSecurity(t.Context(), system.SecurityPut{
				TrustedTLSClientCertificates: tc.trustedClientCertificates,
			})
			require.NoError(t, err)

			t.Cleanup(func() {
				config.InitTest(t, &envMock.EnvironmentMock{}, nil)
			})

			repo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return &tc.repoGetByName, tc.repoGetByNameErr
				},
				DeleteByNameFunc: func(ctx context.Context, name string) error {
					return tc.repoDeleteByNameErr
				},
			}

			client := &adapterMock.ServerClientPortMock{
				PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
					return tc.clientPingErr
				},
				SystemFactoryResetFunc: func(ctx context.Context, endpoint provisioning.Endpoint, allowTPMResetFailure bool, seeds provisioning.TokenImageSeedConfigs, providerConfig api.TokenProviderConfig) error {
					// The server is deployed again, so it trusts the same clients as
					// any other system deployed by Operations Center.
					require.Equal(t, tc.trustedClientCertificates, seeds.OperationsCenter.TrustedClientCertificates)
					require.Equal(t, tc.trustedClientCertificates, seeds.MigrationManager.TrustedClientCertificates)

					for i, certificate := range tc.trustedClientCertificates {
						require.Equal(t, certificate, seeds.Incus.Preseed.Certificates[i].Certificate)
					}

					return tc.clientSystemFactoryResetErr
				},
			}

			tokenSvc := &svcMock.TokenServiceMock{
				GetTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) (*provisioning.TokenSeed, error) {
					return tc.tokenSvcGetTokenSeedByName, tc.tokenSvcGetTokenSeedByNameErr
				},
				CreateFunc: func(ctx context.Context, token provisioning.Token) (provisioning.Token, error) {
					return tc.tokenSvcCreate, tc.tokenSvcCreateErr
				},
				GetTokenProviderConfigFunc: func(ctx context.Context, id uuid.UUID) (*api.TokenProviderConfig, error) {
					return tc.tokenSvcGetTokenProviderConfig, tc.tokenSvcGetTokenProviderConfigErr
				},
			}

			serverSvc := provisioningServer.New(repo, client, nil, tokenSvc, nil, nil, nil, tls.Certificate{}, provisioningServer.WithDeployableApplications(domain.DeployablePrimaryApplications()))

			// Run test
			err = serverSvc.FactoryResetByName(t.Context(), tc.argName, tc.argTokenID, tc.argTokenSeedName, false)

			// Assert
			tc.assertErr(t, err)
			require.Len(t, client.SystemFactoryResetCalls(), tc.wantSystemFactoryResetCalls, "SystemFactoryReset call count")
			for _, call := range client.SystemFactoryResetCalls() {
				require.Equal(t, tc.wantApplicationsSeed, call.Seeds.Applications, "applications seed sent to the factory reset")
			}
		})
	}
}

func TestServerService_FactoryResetByName_deployableApplications(t *testing.T) {
	tests := []struct {
		name                   string
		deployableApplications []string
		seedApplications       []api.SeedApplication

		assertErr                   require.ErrorAssertionFunc
		wantSystemFactoryResetCalls int
		wantApplications            []api.SeedApplication
	}{
		{
			name:                   "success - default application on HypervisorOS",
			deployableApplications: domain.DeployablePrimaryApplicationsHypervisorOS(),
			seedApplications:       nil,

			assertErr:                   require.NoError,
			wantSystemFactoryResetCalls: 1,
			wantApplications:            []api.SeedApplication{{Name: "incus-lts-7.0"}},
		},
		{
			name:                   "success - incus if not on HypervisorOS",
			deployableApplications: domain.DeployablePrimaryApplications(),
			seedApplications:       []api.SeedApplication{{Name: "incus"}},

			assertErr:                   require.NoError,
			wantSystemFactoryResetCalls: 1,
			wantApplications:            []api.SeedApplication{{Name: "incus"}},
		},
		{
			name:                   "error - stored token seed with incus on HypervisorOS",
			deployableApplications: domain.DeployablePrimaryApplicationsHypervisorOS(),
			seedApplications:       []api.SeedApplication{{Name: "incus"}},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorIs(tt, err, domain.ErrInvalidArgument, a...)
				require.ErrorContains(tt, err, `Application "incus" can not be deployed by this Operations Center`, a...)
			},
			wantSystemFactoryResetCalls: 0,
			wantApplications:            nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			config.InitTest(t, &envMock.EnvironmentMock{}, nil)

			repo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return &provisioning.Server{Name: "server01", Type: api.ServerTypeIncus}, nil
				},
				DeleteByNameFunc: func(ctx context.Context, name string) error {
					return nil
				},
			}

			client := &adapterMock.ServerClientPortMock{
				PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
					return nil
				},
				SystemFactoryResetFunc: func(ctx context.Context, endpoint provisioning.Endpoint, allowTPMResetFailure bool, seeds provisioning.TokenImageSeedConfigs, providerConfig api.TokenProviderConfig) error {
					return nil
				},
			}

			tokenSvc := &svcMock.TokenServiceMock{
				GetTokenSeedByNameFunc: func(ctx context.Context, id uuid.UUID, name string) (*provisioning.TokenSeed, error) {
					return &provisioning.TokenSeed{
						Seeds: provisioning.TokenImageSeedConfigs{
							Applications: api.SeedApplications{
								Version:      "1",
								Applications: tc.seedApplications,
							},
						},
					}, nil
				},
				GetTokenProviderConfigFunc: func(ctx context.Context, id uuid.UUID) (*api.TokenProviderConfig, error) {
					return &api.TokenProviderConfig{}, nil
				},
			}

			serverSvc := provisioningServer.New(repo, client, nil, tokenSvc, nil, nil, nil, tls.Certificate{}, provisioningServer.WithDeployableApplications(tc.deployableApplications))

			// Run test
			err := serverSvc.FactoryResetByName(t.Context(), "server01", new(uuidgen.FromPattern(t, "1")), new("some_seed"), false)

			// Assert
			tc.assertErr(t, err)
			calls := client.SystemFactoryResetCalls()
			require.Len(t, calls, tc.wantSystemFactoryResetCalls, "SystemFactoryReset call count")
			for _, call := range calls {
				require.Equal(t, tc.wantApplications, call.Seeds.Applications.Applications, "applications sent to the factory reset")
			}
		})
	}
}

func incusInMaintenance(server provisioning.Server) api.InMaintenanceState {
	for _, application := range server.VersionData.Applications {
		if application.Name == "incus" {
			return application.InMaintenance
		}
	}

	return api.NotInMaintenance
}

func TestServerService_ResyncByName_restoreOutcomeDuringEvent(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name       string
		restoreErr error

		wantServerUpdate *provisioning.ServerUpdate
	}{
		{
			name:       "restore succeeded",
			restoreErr: nil,

			wantServerUpdate: &provisioning.ServerUpdate{StartedAt: now, RestoreError: "", RestoreTriggeredAt: time.Time{}, RestoreSucceededAt: now},
		},
		{
			name:       "restore failed",
			restoreErr: errors.New("Failed to restore instances"),

			wantServerUpdate: &provisioning.ServerUpdate{StartedAt: now, RestoreError: "Failed to restore instances", RestoreTriggeredAt: time.Time{}, RestoreSucceededAt: time.Time{}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			stored := provisioning.Server{
				Name:    "one",
				Cluster: new("cluster"),
				Type:    api.ServerTypeIncus,
				Status:  api.ServerStatusReady,
				StatusInternal: provisioning.ServerStatusInternal{
					Update: &provisioning.ServerUpdate{StartedAt: now},
				},
				VersionData: api.ServerVersionData{
					Applications: []api.ApplicationVersionData{
						{
							Name:          "incus",
							InMaintenance: api.InMaintenanceEvacuated,
						},
					},
				},
			}

			repo := &repoMock.ServerRepoMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					server := stored.Clone()
					return &server, nil
				},
				UpdateFunc: func(ctx context.Context, server provisioning.Server) error {
					stored = server.Clone()
					return nil
				},
			}

			var reportOutcome func(ctx context.Context, err error)
			client := &adapterMock.ServerClientPortMock{
				RestoreFunc: func(ctx context.Context, server provisioning.Server, restoreModeSkip bool, callback func(ctx context.Context, err error)) error {
					reportOutcome = callback
					return nil
				},
			}

			// The event handler has already read the server, when it asks for the cluster.
			clusterSvc := &svcMock.ClusterServiceMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					reportOutcome(ctx, tc.restoreErr)

					return &provisioning.Cluster{
						UpdateStatus: api.ClusterUpdateStatus{
							InProgressStatus: api.ClusterUpdateInProgressStatus{
								InProgress: api.ClusterUpdateInProgressRollingReboot,
							},
						},
					}, nil
				},
			}

			updateSvc := &svcMock.UpdateServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.UpdateFilter) (provisioning.Updates, error) {
					return provisioning.Updates{}, nil
				},
			}

			serverSvc := provisioningServer.New(
				repo, client, nil, nil, clusterSvc, nil, updateSvc, tls.Certificate{},
				provisioningServer.WithNow(func() time.Time { return now }),
				provisioningServer.WithWarningEmitter(provisioning.NoopWarningService{}),
			)

			err := serverSvc.RestoreSystemByName(t.Context(), "one", true, false, false)
			require.NoError(t, err)

			// Run test
			err = serverSvc.ResyncByName(t.Context(), "cluster", domain.LifecycleEvent{
				ResourceType: domain.ResourceTypeServer,
				Operation:    domain.LifecycleOperationRestore,
				Source:       domain.LifecycleSource{Name: "one"},
			})

			// Assert
			require.NoError(t, err)
			require.Equal(t, tc.wantServerUpdate, stored.StatusInternal.Update, "the restored event keeps the outcome of the restore")
			require.Equal(t, api.NotInMaintenance, stored.VersionData.Applications[0].InMaintenance, "the restored event puts the server back into service")
		})
	}
}

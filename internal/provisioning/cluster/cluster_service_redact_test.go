package cluster_test

import (
	"context"
	"testing"

	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus-os/incus-osd/api/images"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	adapterMock "github.com/FuturFusion/operations-center/internal/provisioning/adapter/mock"
	provisioningCluster "github.com/FuturFusion/operations-center/internal/provisioning/cluster"
	serviceMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/mock"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestClusterService_redactConfigOfFailedRevert(t *testing.T) {
	t.Parallel()

	servers := provisioning.Servers{
		{ID: 1, Name: "one", Cluster: new("one"), Status: api.ServerStatusReady, VersionData: api.ServerVersionData{
			InMaintenance: new(api.NotInMaintenance),
			Applications:  []api.ApplicationVersionData{{Name: string(images.UpdateFileComponentIncusCeph)}, {Name: string(images.UpdateFileComponentIncusLinstor)}},
		}},
		{ID: 2, Name: "two", Cluster: new("one"), Status: api.ServerStatusReady, VersionData: api.ServerVersionData{
			InMaintenance: new(api.NotInMaintenance),
			Applications:  []api.ApplicationVersionData{{Name: string(images.UpdateFileComponentIncusCeph)}, {Name: string(images.UpdateFileComponentIncusLinstor)}},
		}},
	}

	tests := []struct {
		name string
		call func(ctx context.Context) error

		wantLogs []string
	}{
		{
			name: "services config",
			call: func(ctx context.Context) error {
				// All updates fail from server two on, so the reverts of server one fail too.
				failed := false

				client := &adapterMock.ClusterClientPortMock{
					GetOSServiceLVMFunc: func(_ context.Context, _ provisioning.Server) (incusosapi.ServiceLVM, error) {
						return incusosapi.ServiceLVM{}, nil
					},
					GetOSServiceISCSIFunc: func(_ context.Context, _ provisioning.Server) (incusosapi.ServiceISCSI, error) {
						return incusosapi.ServiceISCSI{}, nil
					},
					GetOSServiceMultipathFunc: func(_ context.Context, _ provisioning.Server) (incusosapi.ServiceMultipath, error) {
						return incusosapi.ServiceMultipath{}, nil
					},
					GetOSServiceNVMEFunc: func(_ context.Context, _ provisioning.Server) (incusosapi.ServiceNVME, error) {
						return incusosapi.ServiceNVME{}, nil
					},
					GetOSServiceCephFunc: func(_ context.Context, _ provisioning.Server) (incusosapi.ServiceCeph, error) {
						return incusosapi.ServiceCeph{Config: incusosapi.ServiceCephConfig{Clusters: map[string]incusosapi.ServiceCephCluster{
							"ceph": {FSID: "fsid-ceph", Keyrings: map[string]incusosapi.ServiceCephKeyring{"admin": {Key: "secret-ceph"}}},
						}}}, nil
					},
					GetOSServiceLinstorFunc: func(_ context.Context, _ provisioning.Server) (incusosapi.ServiceLinstor, error) {
						return incusosapi.ServiceLinstor{Config: incusosapi.ServiceLinstorConfig{TLSServerCertificate: "linstor-certificate", TLSServerKey: "secret-linstor"}}, nil
					},
					GetOSServiceOVNFunc: func(_ context.Context, _ provisioning.Server) (incusosapi.ServiceOVN, error) {
						return incusosapi.ServiceOVN{Config: incusosapi.ServiceOVNConfig{TLSClientCertificate: "ovn-certificate", TLSClientKey: "secret-ovn"}}, nil
					},
					UpdateOSServiceFunc: func(_ context.Context, server provisioning.Server, _ string, _ any) error {
						failed = failed || server.Name == "two"
						if failed {
							return boom.Error
						}

						return nil
					},
				}

				clusterSvc := provisioningCluster.New(nil, nil, client, nil, nil, nil, nil, nil)

				return clusterSvc.CopyServicesConfigFromClusterMember(ctx, servers[0], servers)
			},

			wantLogs: []string{"Failed to revert previously copied service config", "fsid-ceph", "linstor-certificate", "ovn-certificate"},
		},
		{
			name: "logging config",
			call: func(ctx context.Context) error {
				failed := false

				repo := &mock.ClusterRepoMock{
					GetByNameFunc: func(_ context.Context, name string) (*provisioning.Cluster, error) {
						return &provisioning.Cluster{Name: name, Status: api.ClusterStatusReady}, nil
					},
				}

				serverSvc := &serviceMock.ServerServiceMock{
					PollServersFunc: func(_ context.Context, _ provisioning.ServerFilter, _ bool) error { return nil },
					GetAllWithFilterFunc: func(_ context.Context, _ provisioning.ServerFilter) (provisioning.Servers, error) {
						return servers, nil
					},
					GetSystemLoggingFunc: func(_ context.Context, _ string) (provisioning.ServerSystemLogging, error) {
						return incusosapi.SystemLogging{Config: incusosapi.SystemLoggingConfig{
							JournalUpload: incusosapi.SystemLoggingJournalUpload{TLSClientCertificate: "journal-certificate", TLSClientKey: "secret-journal"},
						}}, nil
					},
					UpdateSystemLoggingFunc: func(_ context.Context, name string, _ provisioning.ServerSystemLogging) error {
						failed = failed || name == "two"
						if failed {
							return boom.Error
						}

						return nil
					},
				}

				clusterSvc := provisioningCluster.New(repo, nil, nil, serverSvc, nil, nil, nil, nil)

				return clusterSvc.UpdateSystemLogging(ctx, "one", incusosapi.SystemLogging{})
			},

			wantLogs: []string{"Failed to revert previously updated logging config", "journal-certificate"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, false, false)

			// Run test
			err := tc.call(ctx)

			// Assert
			boom.ErrorIs(t, err)

			for _, want := range tc.wantLogs {
				require.Contains(t, logBuf.String(), want)
			}

			require.Contains(t, logBuf.String(), "[REDACTED]")
			require.NotContains(t, logBuf.String(), "secret-", "expect no secret of the config in the log")
		})
	}
}

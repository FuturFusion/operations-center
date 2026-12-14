package supportbundle_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	incusclient "github.com/lxc/incus/v7/client"
	incusapi "github.com/lxc/incus/v7/shared/api"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	provisioningMock "github.com/FuturFusion/operations-center/internal/provisioning/adapter/mock"
	"github.com/FuturFusion/operations-center/internal/supportbundle"
	adapterMock "github.com/FuturFusion/operations-center/internal/supportbundle/adapter/mock"
	"github.com/FuturFusion/operations-center/internal/supportbundle/mock"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/task"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestSupportBundleService_Create(t *testing.T) {
	servers := provisioning.Servers{
		{Name: "reachable", Cluster: new("one"), Type: api.ServerTypeIncus},
		{Name: "unreachable", Cluster: new("one"), Type: api.ServerTypeIncus},
	}

	clusterSvc := &mock.ProvisioningClusterServiceMock{
		GetRecordByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
			return &provisioning.Cluster{Name: name}, nil
		},
	}

	serverSvc := &mock.ProvisioningServerServiceMock{
		GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
			return servers, nil
		},
	}

	client := &adapterMock.SupportBundleClientPortMock{
		PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
			if endpoint.GetName() == "unreachable" {
				return boom.Error
			}

			return nil
		},
		IncusClientFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (provisioning.InstanceServer, error) {
			return nil, boom.Error
		},
		GetOSFunc: func(ctx context.Context, server provisioning.Server) (json.RawMessage, error) {
			return json.RawMessage(`{"environment":{"os_name":"IncusOS"}}`), nil
		},
		GetSystemFunc: func(ctx context.Context, server provisioning.Server, resource string) (map[string]any, error) {
			return map[string]any{"config": map[string]any{"encryption_recovery_keys": []any{"secret"}}}, nil
		},
		GetOSApplicationNamesFunc: func(ctx context.Context, server provisioning.Server) ([]string, error) {
			return []string{"incus"}, nil
		},
		GetOSApplicationFunc: func(ctx context.Context, server provisioning.Server, name string) (json.RawMessage, error) {
			return json.RawMessage(`{}`), nil
		},
		GetOSDebugLogFunc: func(ctx context.Context, server provisioning.Server, entries int) ([]map[string]any, error) {
			return []map[string]any{
				{"__REALTIME_TIMESTAMP": "1760600000000000", "SYSLOG_IDENTIFIER": "incus-osd", "_PID": "1", "MESSAGE": "System is ready"},
				{"__REALTIME_TIMESTAMP": "1760600000000001", "SYSLOG_IDENTIFIER": "incus-osd", "_PID": "1", "MESSAGE": "-----BEGIN PRIVATE KEY-----"},
			}, nil
		},
		GetOSDebugKernelFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.DebugKernel, error) {
			return incusosapi.DebugKernel{}, boom.Error
		},
		GetOSDebugProcessesFunc: func(ctx context.Context, server provisioning.Server) (string, error) {
			return "PID COMMAND\n", nil
		},
		GetOSApplicationDebugLogsFunc: func(ctx context.Context, server provisioning.Server, application string) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("logs")), nil
		},
	}

	svc := supportbundle.New(clusterSvc, serverSvc, client, task.NewDetached())

	_, _, err := svc.Create(t.Context(), api.SupportBundlePost{Type: api.SupportBundleTypeInstance, Cluster: "one", Project: "default", Name: "../../evil"})
	require.ErrorContains(t, err, `name "../../evil" is not a valid name`)

	filename, rc, err := svc.Create(t.Context(), api.SupportBundlePost{Type: api.SupportBundleTypeCluster, Cluster: "one"})
	require.NoError(t, err)

	files := readBundle(t, filename, rc)

	require.Equal(t, "logs", files["servers/reachable/os/debug/incus-logs.tar.gz"])
	require.Contains(t, files["servers/reachable/os/debug/journal.txt"], "incus-osd[1]: System is ready")
	require.Contains(t, files["servers/reachable/os/debug/journal.txt"], "incus-osd[1]: [REDACTED]", "private keys in the journal are redacted")
	require.NotContains(t, files["servers/reachable/os/debug/journal.txt"], "PRIVATE KEY", "private keys in the journal are redacted")
	require.Contains(t, files["servers/reachable/os/system/security.json"], `"[REDACTED]"`)
	require.Contains(t, files["servers/reachable/os/debug/kernel.json.error.txt"], boom.Error.Error())
	require.Contains(t, files["cluster/members.json.error.txt"], boom.Error.Error())
	require.Contains(t, files["servers/unreachable/unreachable.error.txt"], boom.Error.Error())
	require.NotContains(t, files, "servers/unreachable/os/os.json")

	var m struct {
		Sections []struct {
			Path   string `json:"path"`
			Status string `json:"status"`
		} `json:"sections"`
	}

	err = json.Unmarshal([]byte(files["manifest.json"]), &m)
	require.NoError(t, err)

	statuses := map[string]string{}
	for _, section := range m.Sections {
		statuses[section.Path] = section.Status
	}

	require.Equal(t, "ok", statuses["servers/reachable/os/os.json"])
	require.Equal(t, "error", statuses["servers/reachable/os/debug/kernel.json"])
	require.Equal(t, "skipped", statuses["servers/unreachable/unreachable"])
}

func TestSupportBundleService_Create_projectAndInstance(t *testing.T) {
	servers := provisioning.Servers{
		{Name: "reachable", Cluster: new("one"), Type: api.ServerTypeIncus},
		{Name: "unreachable", Cluster: new("one"), Type: api.ServerTypeIncus},
	}

	clusterSvc := &mock.ProvisioningClusterServiceMock{
		GetRecordByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
			return &provisioning.Cluster{Name: name}, nil
		},
	}

	serverSvc := &mock.ProvisioningServerServiceMock{
		GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
			return servers, nil
		},
	}

	// The instance is located on the unreachable server, so no server data is collected.
	instance := incusapi.InstanceFull{
		Instance: incusapi.Instance{
			Name:     "c1",
			Type:     string(incusapi.InstanceTypeVM),
			Location: "unreachable",
			ExpandedDevices: map[string]map[string]string{
				"root": {"type": "disk", "pool": "default", "path": "/"},
				"data": {"type": "disk", "pool": "default", "source": "missing"},
				"eth0": {"type": "nic", "network": "incusbr0"},
				"eth1": {"type": "nic", "nictype": "macvlan", "parent": "enp5s0"},
			},
		},
	}

	incusClient := &provisioningMock.InstanceServerMock{
		GetServerFunc: func() (*incusapi.Server, string, error) {
			return nil, "", boom.Error
		},
		GetClusterFunc: func() (*incusapi.Cluster, string, error) {
			return nil, "", boom.Error
		},
		GetClusterMembersFunc: func() ([]incusapi.ClusterMember, error) {
			return []incusapi.ClusterMember{{ServerName: "reachable"}, {ServerName: "foreign"}, {ServerName: "../../../evil"}}, nil
		},
		GetClusterMemberStateFunc: func(name string) (*incusapi.ClusterMemberState, string, error) {
			return &incusapi.ClusterMemberState{}, "", nil
		},
		GetWarningsFunc: func() ([]incusapi.Warning, error) {
			return nil, nil
		},
		GetProjectFunc: func(name string) (*incusapi.Project, string, error) {
			return &incusapi.Project{Name: name}, "", nil
		},
		GetProjectStateFunc: func(name string) (*incusapi.ProjectState, error) {
			return &incusapi.ProjectState{}, nil
		},
		GetInstancesFullFunc: func(instanceType incusapi.InstanceType) ([]incusapi.InstanceFull, error) {
			return []incusapi.InstanceFull{instance}, nil
		},
		GetProfilesFunc: func() ([]incusapi.Profile, error) {
			return nil, nil
		},
		GetNetworksFunc: func() ([]incusapi.Network, error) {
			return nil, nil
		},
		GetStoragePoolsFunc: func() ([]incusapi.StoragePool, error) {
			return []incusapi.StoragePool{{Name: "default"}}, nil
		},
		GetStoragePoolVolumesFunc: func(pool string) ([]incusapi.StorageVolume, error) {
			return nil, boom.Error
		},
		GetImagesFunc: func() ([]incusapi.Image, error) {
			return nil, nil
		},
		GetInstanceFullFunc: func(name string) (*incusapi.InstanceFull, string, error) {
			return &instance, "", nil
		},
		GetInstanceSnapshotsFunc: func(instanceName string) ([]incusapi.InstanceSnapshot, error) {
			return nil, nil
		},
		GetStoragePoolVolumeFunc: func(pool string, volType string, name string) (*incusapi.StorageVolume, string, error) {
			if name == "missing" {
				return nil, "", boom.Error
			}

			return &incusapi.StorageVolume{Name: name, Type: volType}, "", nil
		},
		GetNetworkFunc: func(name string) (*incusapi.Network, string, error) {
			return &incusapi.Network{Name: name}, "", nil
		},
		GetInstanceLogfilesFunc: func(name string) ([]string, error) {
			return []string{"/1.0/instances/c1/logs/qemu.log"}, nil
		},
	}

	incusClient.UseProjectFunc = func(name string) incusclient.InstanceServer { return incusClient }
	incusClient.UseTargetFunc = func(name string) incusclient.InstanceServer { return incusClient }

	client := &adapterMock.SupportBundleClientPortMock{
		PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
			if endpoint.GetName() == "unreachable" {
				return boom.Error
			}

			return nil
		},
		IncusClientFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (provisioning.InstanceServer, error) {
			return incusClient, nil
		},
		GetProjectByNameFunc: func(ctx context.Context, endpoint provisioning.Endpoint, projectName string) (incusapi.Project, error) {
			return incusapi.Project{Name: projectName}, nil
		},
		GetInstanceLocationFunc: func(ctx context.Context, endpoint provisioning.Endpoint, project string, name string) (string, error) {
			if name != instance.Name {
				return "", domain.ErrNotFound
			}

			return instance.Location, nil
		},
		GetInstanceLogfileFunc: func(ctx context.Context, server provisioning.Server, project string, name string, filename string) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("qemu log")), nil
		},
		GetInstanceConsoleLogFunc: func(ctx context.Context, server provisioning.Server, project string, name string) (io.ReadCloser, error) {
			return nil, boom.Error
		},
	}

	svc := supportbundle.New(clusterSvc, serverSvc, client, task.NewDetached())

	t.Run("project", func(t *testing.T) {
		filename, rc, err := svc.Create(t.Context(), api.SupportBundlePost{Type: api.SupportBundleTypeProject, Cluster: "one", Project: "default"})
		require.NoError(t, err)

		files := readBundle(t, filename, rc)

		require.Contains(t, files["cluster/members/foreign/state.json"], "{")
		require.Contains(t, files["manifest.json"], `Cluster member \"foreign\" is not known to Operations Center`)
		require.Contains(t, files["manifest.json"], "Invalid section path")
		require.Contains(t, files["projects/default/project.json"], `"name": "default"`)
		require.Contains(t, files["projects/default/instances.json"], `"name": "c1"`)
		require.Contains(t, files["projects/default/storage-volumes.json.error.txt"], `Failed to get volumes of storage pool "default"`)
		require.Contains(t, files["servers/unreachable/unreachable.error.txt"], boom.Error.Error())
		require.NotContains(t, files, "servers/reachable/os/os.json")
	})

	t.Run("instance", func(t *testing.T) {
		filename, rc, err := svc.Create(t.Context(), api.SupportBundlePost{Type: api.SupportBundleTypeInstance, Cluster: "one", Project: "default", Name: "c1"})
		require.NoError(t, err)

		files := readBundle(t, filename, rc)

		require.Contains(t, files["instances/default/c1/instance.json"], `"name": "c1"`)
		require.Contains(t, files["instances/default/c1/volumes.json"], `"type": "virtual-machine"`)
		require.Contains(t, files["instances/default/c1/volumes.json"], `"error": "boom!"`)
		require.Contains(t, files["instances/default/c1/networks.json"], `"name": "incusbr0"`)
		require.NotContains(t, files["instances/default/c1/networks.json"], "eth1")
		require.Equal(t, "qemu log", files["instances/default/c1/logs/qemu.log"])
		require.Contains(t, files["instances/default/c1/console.log.error.txt"], boom.Error.Error())
		require.Contains(t, files["servers/unreachable/unreachable.error.txt"], boom.Error.Error())
		require.NotContains(t, files, "servers/reachable/os/os.json")
	})

	t.Run("instance not found", func(t *testing.T) {
		_, _, err := svc.Create(t.Context(), api.SupportBundlePost{Type: api.SupportBundleTypeInstance, Cluster: "one", Project: "default", Name: "c2"})
		require.ErrorIs(t, err, domain.ErrNotFound)
	})
}

func TestSupportBundleService_Create_stopWithStalledClient(t *testing.T) {
	clusterSvc := &mock.ProvisioningClusterServiceMock{
		GetRecordByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
			return &provisioning.Cluster{Name: name}, nil
		},
	}

	serverSvc := &mock.ProvisioningServerServiceMock{
		GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
			return provisioning.Servers{{Name: "unreachable", Cluster: new("one"), Type: api.ServerTypeIncus}}, nil
		},
	}

	client := &adapterMock.SupportBundleClientPortMock{
		PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
			return boom.Error
		},
		IncusClientFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (provisioning.InstanceServer, error) {
			return nil, boom.Error
		},
	}

	tasks := task.NewDetached()
	svc := supportbundle.New(clusterSvc, serverSvc, client, tasks)

	_, rc, err := svc.Create(t.Context(), api.SupportBundlePost{Type: api.SupportBundleTypeCluster, Cluster: "one"})
	require.NoError(t, err)

	// Nothing reads the bundle, so the producer blocks in a write until the stop aborts it.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	require.NoError(t, tasks.Stop(ctx))

	_, err = io.ReadAll(rc)
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, rc.Close())
}

func TestSupportBundleService_Create_panic(t *testing.T) {
	t.Parallel()

	// Setup
	clusterSvc := &mock.ProvisioningClusterServiceMock{
		GetRecordByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
			return &provisioning.Cluster{Name: name}, nil
		},
	}

	serverSvc := &mock.ProvisioningServerServiceMock{
		GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
			return provisioning.Servers{{Name: "reachable", Cluster: new("one"), Type: api.ServerTypeIncus}}, nil
		},
	}

	client := &adapterMock.SupportBundleClientPortMock{
		PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
			return nil
		},
		IncusClientFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (provisioning.InstanceServer, error) {
			return nil, boom.Error
		},
		GetOSFunc: func(ctx context.Context, server provisioning.Server) (json.RawMessage, error) {
			panic("collection bug")
		},
	}

	logBuf := &bytes.Buffer{}
	ctx := logger.ContextWithTestLogger(t, logBuf, true, true)

	svc := supportbundle.New(clusterSvc, serverSvc, client, task.NewDetached())

	// Run test
	_, rc, err := svc.Create(ctx, api.SupportBundlePost{Type: api.SupportBundleTypeCluster, Cluster: "one"})
	require.NoError(t, err)

	_, readErr := io.ReadAll(rc)
	closeErr := rc.Close()

	// Assert
	require.ErrorContains(t, readErr, "Support bundle collection panicked: collection bug", "the panic aborts the stream of the archive")
	require.NoError(t, closeErr)
	require.Contains(t, logBuf.String(), "Support bundle collection panicked", "the panic is logged")
	require.Contains(t, logBuf.String(), "collection bug", "the log contains the value of the panic")
	require.Contains(t, logBuf.String(), "supportbundle.(*collector).collectServer", "the log contains the stack trace of the panic")
}

func TestSupportBundleService_Create_probePanic(t *testing.T) {
	t.Parallel()

	// Setup
	clusterSvc := &mock.ProvisioningClusterServiceMock{
		GetRecordByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
			return &provisioning.Cluster{Name: name}, nil
		},
	}

	serverSvc := &mock.ProvisioningServerServiceMock{
		GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
			return provisioning.Servers{{Name: "panicking", Cluster: new("one"), Type: api.ServerTypeIncus}}, nil
		},
	}

	client := &adapterMock.SupportBundleClientPortMock{
		PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
			panic("probe bug")
		},
	}

	logBuf := &bytes.Buffer{}
	ctx := logger.ContextWithTestLogger(t, logBuf, true, true)

	svc := supportbundle.New(clusterSvc, serverSvc, client, task.NewDetached())

	// Run test
	filename, rc, err := svc.Create(ctx, api.SupportBundlePost{Type: api.SupportBundleTypeCluster, Cluster: "one"})
	require.NoError(t, err)

	files := readBundle(t, filename, rc)

	// Assert
	require.Equal(t, "Probe panicked: probe bug\n", files["servers/panicking/unreachable.error.txt"], "the panic marks the server as unreachable")
	require.Contains(t, logBuf.String(), "Support bundle probe panicked", "the panic is logged")
	require.Contains(t, logBuf.String(), "supportbundle.probe", "the log contains the stack trace of the panic")
}

func TestSupportBundleService_Create_timeout(t *testing.T) {
	t.Parallel()

	// Setup
	clusterSvc := &mock.ProvisioningClusterServiceMock{
		GetRecordByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
			return &provisioning.Cluster{Name: name}, nil
		},
	}

	serverSvc := &mock.ProvisioningServerServiceMock{
		GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
			return provisioning.Servers{{Name: "stalled", Cluster: new("one"), Type: api.ServerTypeIncus}}, nil
		},
	}

	client := &adapterMock.SupportBundleClientPortMock{
		PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
			<-ctx.Done()
			return ctx.Err()
		},
	}

	svc := supportbundle.New(clusterSvc, serverSvc, client, task.NewDetached())
	svc.SetTimeout(10 * time.Millisecond)

	// Run test
	filename, rc, err := svc.Create(t.Context(), api.SupportBundlePost{Type: api.SupportBundleTypeCluster, Cluster: "one"})
	require.NoError(t, err)

	files := readBundle(t, filename, rc)

	// Assert
	require.Contains(t, manifestNotes(t, files), "The collection timed out after 10ms. The sections after the timeout are reported as errors", "the manifest reports the timeout of the collection")
	require.Equal(t, "context deadline exceeded\n", files["servers/stalled/unreachable.error.txt"], "the server is not probed after the timeout")
}

func TestSupportBundleService_Create_serverIncusData(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		serverType       api.ServerType
		applicationNames func(ctx context.Context, server provisioning.Server) ([]string, error)

		wantIncusServer bool
		wantIncusLogs   string
		wantNotes       []string
	}{
		{
			name:       "unknown type with Incus application",
			serverType: api.ServerTypeUnknown,
			applicationNames: func(ctx context.Context, server provisioning.Server) ([]string, error) {
				return []string{"incus-lts-7.0"}, nil
			},

			wantIncusServer: true,
			wantIncusLogs:   "incus-lts-7.0",
			wantNotes:       nil,
		},
		{
			name:       "Incus type with applications unknown",
			serverType: api.ServerTypeIncus,
			applicationNames: func(ctx context.Context, server provisioning.Server) ([]string, error) {
				return nil, boom.Error
			},

			wantIncusServer: true,
			wantIncusLogs:   "incus",
			wantNotes:       nil,
		},
		{
			name:       "unknown type with applications unknown",
			serverType: api.ServerTypeUnknown,
			applicationNames: func(ctx context.Context, server provisioning.Server) ([]string, error) {
				return nil, boom.Error
			},

			wantIncusServer: false,
			wantIncusLogs:   "",
			wantNotes:       []string{`The type of server "s1" is unknown, its Incus data is not included`},
		},
		{
			name:       "Incus type without Incus application",
			serverType: api.ServerTypeIncus,
			applicationNames: func(ctx context.Context, server provisioning.Server) ([]string, error) {
				return []string{"migration-manager"}, nil
			},

			wantIncusServer: false,
			wantIncusLogs:   "",
			wantNotes:       nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			clusterSvc := &mock.ProvisioningClusterServiceMock{
				GetRecordByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return &provisioning.Cluster{Name: name}, nil
				},
			}

			serverSvc := &mock.ProvisioningServerServiceMock{
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return provisioning.Servers{{Name: "s1", Cluster: new("one"), Type: tc.serverType}}, nil
				},
			}

			client := osClient()
			client.GetOSApplicationNamesFunc = tc.applicationNames

			svc := supportbundle.New(clusterSvc, serverSvc, client, task.NewDetached())

			// Run test
			filename, rc, err := svc.Create(t.Context(), api.SupportBundlePost{Type: api.SupportBundleTypeCluster, Cluster: "one"})
			require.NoError(t, err)

			files := readBundle(t, filename, rc)

			// Assert
			_, gotIncusServer := files["servers/s1/incus/server.json.error.txt"]
			require.Equal(t, tc.wantIncusServer, gotIncusServer, "the Incus server data is collected")
			require.Equal(t, tc.wantIncusLogs, files["servers/s1/os/debug/incus-logs.tar.gz"], "the Incus logs are collected from the Incus application")
			require.Equal(t, tc.wantNotes, manifestNotes(t, files), "the manifest notes")
		})
	}
}

func TestSupportBundleService_Create_server(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		server         provisioning.Server
		clusterServers provisioning.Servers

		wantFiles   []string
		wantMissing []string
	}{
		{
			name:           "standalone server",
			server:         provisioning.Server{Name: "s1", Type: api.ServerTypeIncus},
			clusterServers: nil,

			wantFiles: []string{
				"operations-center/servers/s1.json",
				"servers/s1/os/os.json",
				"servers/s1/incus/server.json.error.txt",
				"servers/s1/os/debug/incus-logs.tar.gz",
			},
			wantMissing: []string{
				"operations-center/cluster.json",
				"cluster/server.json.error.txt",
			},
		},
		{
			name:   "clustered server",
			server: provisioning.Server{Name: "s1", Cluster: new("one"), Type: api.ServerTypeIncus},
			clusterServers: provisioning.Servers{
				{Name: "s1", Cluster: new("one"), Type: api.ServerTypeIncus},
				{Name: "s2", Cluster: new("one"), Type: api.ServerTypeIncus},
			},

			wantFiles: []string{
				"operations-center/cluster.json",
				"operations-center/servers/s1.json",
				"operations-center/servers/s2.json",
				"cluster/server.json.error.txt",
				"servers/s1/os/os.json",
				"servers/s1/incus/server.json.error.txt",
				"servers/s1/os/debug/incus-logs.tar.gz",
			},
			wantMissing: []string{
				"servers/s2/os/os.json",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			clusterSvc := &mock.ProvisioningClusterServiceMock{
				GetRecordByNameFunc: func(ctx context.Context, name string) (*provisioning.Cluster, error) {
					return &provisioning.Cluster{Name: name}, nil
				},
			}

			serverSvc := &mock.ProvisioningServerServiceMock{
				GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
					return &tc.server, nil
				},
				GetAllWithFilterFunc: func(ctx context.Context, filter provisioning.ServerFilter) (provisioning.Servers, error) {
					return tc.clusterServers, nil
				},
			}

			svc := supportbundle.New(clusterSvc, serverSvc, osClient(), task.NewDetached())

			// Run test
			filename, rc, err := svc.Create(t.Context(), api.SupportBundlePost{Type: api.SupportBundleTypeServer, Server: "s1"})
			require.NoError(t, err)

			files := readBundle(t, filename, rc)

			// Assert
			for _, name := range tc.wantFiles {
				require.Contains(t, files, name, "the bundle contains the file")
			}

			for _, name := range tc.wantMissing {
				require.NotContains(t, files, name, "the bundle does not contain the file")
			}
		})
	}
}

func TestSupportBundleService_Create_serverNotFound(t *testing.T) {
	t.Parallel()

	// Setup
	serverSvc := &mock.ProvisioningServerServiceMock{
		GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
			return nil, domain.ErrNotFound
		},
	}

	svc := supportbundle.New(&mock.ProvisioningClusterServiceMock{}, serverSvc, osClient(), task.NewDetached())

	// Run test
	_, _, err := svc.Create(t.Context(), api.SupportBundlePost{Type: api.SupportBundleTypeServer, Server: "s1"})

	// Assert
	require.ErrorIs(t, err, domain.ErrNotFound, "an unknown server is reported")
}

// osClient returns a client, whose IncusOS calls succeed. Its Incus calls fail.
func osClient() *adapterMock.SupportBundleClientPortMock {
	return &adapterMock.SupportBundleClientPortMock{
		PingFunc: func(ctx context.Context, endpoint provisioning.Endpoint) error {
			return nil
		},
		IncusClientFunc: func(ctx context.Context, endpoint provisioning.Endpoint) (provisioning.InstanceServer, error) {
			return nil, boom.Error
		},
		GetOSFunc: func(ctx context.Context, server provisioning.Server) (json.RawMessage, error) {
			return json.RawMessage(`{}`), nil
		},
		GetSystemFunc: func(ctx context.Context, server provisioning.Server, resource string) (map[string]any, error) {
			return map[string]any{}, nil
		},
		GetOSApplicationNamesFunc: func(ctx context.Context, server provisioning.Server) ([]string, error) {
			return []string{"incus"}, nil
		},
		GetOSApplicationFunc: func(ctx context.Context, server provisioning.Server, name string) (json.RawMessage, error) {
			return json.RawMessage(`{}`), nil
		},
		GetOSDebugLogFunc: func(ctx context.Context, server provisioning.Server, entries int) ([]map[string]any, error) {
			return []map[string]any{}, nil
		},
		GetOSDebugKernelFunc: func(ctx context.Context, server provisioning.Server) (incusosapi.DebugKernel, error) {
			return incusosapi.DebugKernel{}, nil
		},
		GetOSDebugProcessesFunc: func(ctx context.Context, server provisioning.Server) (string, error) {
			return "", nil
		},
		GetOSApplicationDebugLogsFunc: func(ctx context.Context, server provisioning.Server, application string) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(application)), nil
		},
	}
}

// manifestNotes returns the notes of the manifest of a support bundle.
func manifestNotes(t *testing.T, files map[string]string) []string {
	t.Helper()

	var m struct {
		Notes []string `json:"notes"`
	}

	err := json.Unmarshal([]byte(files["manifest.json"]), &m)
	require.NoError(t, err)

	return m.Notes
}

// readBundle returns the content of the files of a support bundle by their path below the root of the archive.
func readBundle(t *testing.T, filename string, rc io.ReadCloser) map[string]string {
	t.Helper()

	content, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())

	archive, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	require.NoError(t, err)

	files := map[string]string{}
	for _, f := range archive.File {
		require.True(t, strings.HasPrefix(f.Name, strings.TrimSuffix(filename, ".zip")+"/"))
		_, name, _ := strings.Cut(f.Name, "/")

		r, err := f.Open()
		require.NoError(t, err)

		data, err := io.ReadAll(r)
		require.NoError(t, err)

		files[name] = string(data)
	}

	return files
}

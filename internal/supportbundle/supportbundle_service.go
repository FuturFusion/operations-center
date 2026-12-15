package supportbundle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/task"
	"github.com/FuturFusion/operations-center/internal/version"
	"github.com/FuturFusion/operations-center/shared/api"
)

const (
	bundleTimeout      = 10 * time.Minute
	probeTimeout       = 10 * time.Second
	existsTimeout      = 10 * time.Second
	sectionTimeout     = 30 * time.Second
	journalTimeout     = 60 * time.Second
	incusLogsTimeout   = 3 * time.Minute
	journalEntries     = 5000
	instanceLogLimit   = 16 << 20
	incusLogsSizeLimit = 512 << 20
)

// errBundleTimeout ends the collection, the remaining sections are reported as errors in the bundle.
var errBundleTimeout = errors.New("Support bundle collection timed out")

type supportBundleService struct {
	clusterSvc ProvisioningClusterService
	serverSvc  ProvisioningServerService
	client     SupportBundleClientPort
	tasks      *task.Detached
	now        func() time.Time
	timeout    time.Duration
}

var _ SupportBundleService = &supportBundleService{}

// New returns the service, which collects the bundles in tasks.
func New(clusterSvc ProvisioningClusterService, serverSvc ProvisioningServerService, client SupportBundleClientPort, tasks *task.Detached) *supportBundleService {
	return &supportBundleService{
		clusterSvc: clusterSvc,
		serverSvc:  serverSvc,
		client:     client,
		tasks:      tasks,
		now:        time.Now,
		timeout:    bundleTimeout,
	}
}

func (s *supportBundleService) Create(ctx context.Context, req api.SupportBundlePost) (string, io.ReadCloser, error) {
	err := validateRequest(req)
	if err != nil {
		return "", nil, err
	}

	// Resolve upfront, errors can not be reported once the archive is streamed.
	sc, err := s.resolve(ctx, req)
	if err != nil {
		return "", nil, err
	}

	createdAt := s.now().UTC()
	subject := strings.Join(slices.DeleteFunc([]string{req.Cluster, req.Project, req.Name, req.Server}, func(s string) bool { return s == "" }), "_")
	name := fmt.Sprintf("support-bundle-%s-%s-%s", req.Type, subject, createdAt.Format("20060102T150405Z"))

	pr, pw := io.Pipe()
	done := make(chan struct{})

	// Closing the reader early stops the collection.
	ctx, cancel := context.WithTimeoutCause(ctx, s.timeout, errBundleTimeout)

	started := s.tasks.Go(ctx, func(ctx context.Context) {
		defer close(done)
		defer cancel()

		// A panic in the collection must not crash the daemon.
		defer func() {
			recovered := recover()
			if recovered != nil {
				// The client might be gone, so the log is the only trace of the panic.
				slog.ErrorContext(ctx, "Support bundle collection panicked", slog.Any("panic", recovered), logger.AddStacktrace())

				//domain-errors:internal a bug, it aborts the stream of the archive
				_ = pw.CloseWithError(fmt.Errorf("Support bundle collection panicked: %v", recovered))
			}
		}()

		// Closing the pipe unblocks a write to a client, which stopped reading.
		stopAbort := context.AfterFunc(ctx, func() {
			err := abortCause(ctx)
			if err != nil {
				_ = pw.CloseWithError(err)
			}
		})
		defer stopAbort()

		b := newBundle(pw, name, manifest{
			FormatVersion: manifestFormatVersion,
			Version:       version.Version,
			CreatedAt:     createdAt,
			Request:       req,
		})

		c := &collector{
			client: s.client,
			b:      b,
			req:    req,
			scope:  sc,
		}

		c.collect(ctx)

		err := abortCause(ctx)
		if err == nil {
			if errors.Is(context.Cause(ctx), errBundleTimeout) {
				b.note("The collection timed out after %s. The sections after the timeout are reported as errors", s.timeout)
			}

			err = b.close()
		}

		_ = pw.CloseWithError(err)
	})
	if !started {
		cancel()

		return "", nil, domain.NewErrorf(domain.ErrUnavailable, "", "Operations Center is shutting down")
	}

	return name + ".zip", &bundleReader{PipeReader: pr, cancel: cancel, done: done}, nil
}

// abortCause returns why the bundle is aborted: the request ended or the daemon stops. Nil while it runs or timed out.
func abortCause(ctx context.Context) error {
	if ctx.Err() == nil || errors.Is(context.Cause(ctx), errBundleTimeout) {
		return nil
	}

	//domain-errors:internal the stream of the archive is aborted, the client gets no response to report it in
	return fmt.Errorf("Support bundle collection aborted: %w", context.Cause(ctx))
}

// bundleReader streams a support bundle, stops and waits for its producer on Close.
type bundleReader struct {
	*io.PipeReader

	cancel context.CancelFunc
	done   chan struct{}
}

func (b *bundleReader) Close() error {
	err := b.PipeReader.Close()
	b.cancel()
	<-b.done

	return err
}

func (s *supportBundleService) resolve(ctx context.Context, req api.SupportBundlePost) (scope, error) {
	sc := scope{}

	clusterName := req.Cluster
	if req.Type == api.SupportBundleTypeServer {
		server, err := s.serverSvc.GetByName(ctx, req.Server)
		if err != nil {
			return scope{}, fmt.Errorf("Failed to get server %q: %w", req.Server, err)
		}

		sc.server = server
		if server.Cluster == nil {
			return sc, nil
		}

		clusterName = *server.Cluster
	}

	cluster, err := s.clusterSvc.GetRecordByName(ctx, clusterName)
	if err != nil {
		return scope{}, fmt.Errorf("Failed to get cluster %q: %w", clusterName, err)
	}

	sc.cluster = cluster

	servers, err := s.serverSvc.GetAllWithFilter(ctx, provisioning.ServerFilter{Cluster: &clusterName})
	if err != nil {
		return scope{}, fmt.Errorf("Failed to get servers of cluster %q: %w", clusterName, err)
	}

	slices.SortFunc(servers, func(a, b provisioning.Server) int { return strings.Compare(a.Name, b.Name) })
	sc.clusterServers = servers

	if req.Type == api.SupportBundleTypeProject || req.Type == api.SupportBundleTypeInstance {
		err = s.checkExists(ctx, req, &sc)
		if err != nil {
			return scope{}, err
		}
	}

	return sc, nil
}

// checkExists reports a project or instance, which does not exist, a cluster, which can not be reached, is tolerated.
func (s *supportBundleService) checkExists(ctx context.Context, req api.SupportBundlePost, sc *scope) error {
	ctx, cancel := context.WithTimeout(ctx, existsTimeout)
	defer cancel()

	for _, server := range sc.clusterServers {
		var err error
		if req.Type == api.SupportBundleTypeProject {
			_, err = s.client.GetProjectByName(ctx, server, req.Project)
		} else {
			var location string
			location, err = s.client.GetInstanceLocation(ctx, server, req.Project, req.Name)
			if err == nil {
				sc.instanceLocation = location
			}
		}

		if err == nil {
			return nil
		}

		if errors.Is(err, domain.ErrNotFound) {
			if req.Type == api.SupportBundleTypeProject {
				return domain.NewErrorf(domain.ErrNotFound, "", "Project %q not found in cluster %q", req.Project, req.Cluster)
			}

			return domain.NewErrorf(domain.ErrNotFound, "", "Instance %q not found in project %q of cluster %q", req.Name, req.Project, req.Cluster)
		}

		if ctx.Err() != nil {
			return nil
		}
	}

	return nil
}

// probe pings the servers in parallel and returns the error for each unreachable one.
func probe(ctx context.Context, client SupportBundleClientPort, servers provisioning.Servers) map[string]error {
	var mu sync.Mutex
	var wg sync.WaitGroup
	unreachable := map[string]error{}

	for _, server := range servers {
		setUnreachable := func(err error) {
			mu.Lock()
			unreachable[server.Name] = err
			mu.Unlock()
		}

		wg.Go(func() {
			// The recover of the collection does not cover this goroutine.
			defer func() {
				recovered := recover()
				if recovered != nil {
					slog.ErrorContext(ctx, "Support bundle probe panicked", slog.String("server", server.Name), slog.Any("panic", recovered), logger.AddStacktrace())

					//domain-errors:internal a bug, it is reported in the bundle
					setUnreachable(fmt.Errorf("Probe panicked: %v", recovered))
				}
			}()

			ctx, cancel := context.WithTimeout(ctx, probeTimeout)
			defer cancel()

			err := client.Ping(ctx, server)
			if err != nil {
				setUnreachable(err)
			}
		})
	}

	wg.Wait()

	return unreachable
}

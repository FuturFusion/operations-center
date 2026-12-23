package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/image"
	imageMock "github.com/FuturFusion/operations-center/internal/image/mock"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	provisioningMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/security/authn"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/internal/util/task"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/warning"
	warningMock "github.com/FuturFusion/operations-center/internal/warning/mock"
	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_memberRefresh_warnings(t *testing.T) {
	t.Parallel()

	id := uuid.MustParse("b32d0079-c48b-4957-b1cb-bef54125c861")

	tests := []struct {
		name        string
		register    func(router Router, authorizer *authz.Authorizer, warnings memberRefreshWarnings, background *task.Detached, refreshErr error)
		target      string
		requestBody string
		refreshErr  error

		wantScope    api.WarningScope
		wantNoReport bool
	}{
		{
			name: "update refresh fails",
			register: func(router Router, authorizer *authz.Authorizer, warnings memberRefreshWarnings, background *task.Detached, refreshErr error) {
				registerInternalUpdateFilesHandler(router, authorizer, &provisioningMock.UpdateServiceMock{
					RefreshLocalFilesFunc: func(ctx context.Context, id uuid.UUID) error {
						return refreshErr
					},
				}, warnings, background)
			},
			target:     "/" + id.String() + "/:refresh",
			refreshErr: boom.Error,

			wantScope: api.WarningScope{Scope: "member_refresh", EntityType: "update", Entity: id.String()},
		},
		{
			name: "update refresh succeeds",
			register: func(router Router, authorizer *authz.Authorizer, warnings memberRefreshWarnings, background *task.Detached, refreshErr error) {
				registerInternalUpdateFilesHandler(router, authorizer, &provisioningMock.UpdateServiceMock{
					RefreshLocalFilesFunc: func(ctx context.Context, id uuid.UUID) error {
						return refreshErr
					},
				}, warnings, background)
			},
			target: "/" + id.String() + "/:refresh",

			wantScope: api.WarningScope{Scope: "member_refresh", EntityType: "update", Entity: id.String()},
		},
		{
			name: "update refresh runs already",
			register: func(router Router, authorizer *authz.Authorizer, warnings memberRefreshWarnings, background *task.Detached, refreshErr error) {
				registerInternalUpdateFilesHandler(router, authorizer, &provisioningMock.UpdateServiceMock{
					RefreshLocalFilesFunc: func(ctx context.Context, id uuid.UUID) error {
						return refreshErr
					},
				}, warnings, background)
			},
			target:     "/" + id.String() + "/:refresh",
			refreshErr: provisioning.ErrRefreshRunning,

			wantNoReport: true,
		},
		{
			name: "image refresh runs already",
			register: func(router Router, authorizer *authz.Authorizer, warnings memberRefreshWarnings, background *task.Detached, refreshErr error) {
				registerInternalImageFilesHandler(router, authorizer, &imageMock.ImageIncusServiceMock{
					SyncLocalImageFunc: func(ctx context.Context, source image.IncusImageSource, img image.IncusImage) error {
						return refreshErr
					},
				}, &imageMock.IncusImageSourceServiceMock{
					GetByNameFunc: func(ctx context.Context, name string) (*image.IncusImageSource, error) {
						return &image.IncusImageSource{Name: name}, nil
					},
				}, warnings, background)
			},
			target:      "/debian:13:amd64:default/:refresh?source=images",
			requestBody: `{"name": "debian:13:amd64:default"}`,
			refreshErr:  image.ErrSyncRunning,

			wantNoReport: true,
		},
		{
			name: "image refresh fails",
			register: func(router Router, authorizer *authz.Authorizer, warnings memberRefreshWarnings, background *task.Detached, refreshErr error) {
				registerInternalImageFilesHandler(router, authorizer, &imageMock.ImageIncusServiceMock{
					SyncLocalImageFunc: func(ctx context.Context, source image.IncusImageSource, img image.IncusImage) error {
						return refreshErr
					},
				}, &imageMock.IncusImageSourceServiceMock{
					GetByNameFunc: func(ctx context.Context, name string) (*image.IncusImageSource, error) {
						return &image.IncusImageSource{Name: name}, nil
					},
				}, warnings, background)
			},
			target:      "/debian:13:amd64:default/:refresh?source=images",
			requestBody: `{"name": "debian:13:amd64:default"}`,
			refreshErr:  boom.Error,

			wantScope: api.WarningScope{Scope: "member_refresh", EntityType: "image", Entity: "images:debian:13:amd64:default"},
		},
		{
			name: "image refresh of another source with the same image name succeeds",
			register: func(router Router, authorizer *authz.Authorizer, warnings memberRefreshWarnings, background *task.Detached, refreshErr error) {
				registerInternalImageFilesHandler(router, authorizer, &imageMock.ImageIncusServiceMock{
					SyncLocalImageFunc: func(ctx context.Context, source image.IncusImageSource, img image.IncusImage) error {
						return refreshErr
					},
				}, &imageMock.IncusImageSourceServiceMock{
					GetByNameFunc: func(ctx context.Context, name string) (*image.IncusImageSource, error) {
						return &image.IncusImageSource{Name: name}, nil
					},
				}, warnings, background)
			},
			target:      "/debian:13:amd64:default/:refresh?source=other",
			requestBody: `{"source": "images", "name": "debian:13:amd64:default"}`,
			refreshErr:  nil,

			wantScope: api.WarningScope{Scope: "member_refresh", EntityType: "image", Entity: "other:debian:13:amd64:default"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			emitted := make(chan warning.Warning, 1)
			removed := make(chan api.WarningScope, 1)
			warnings := memberRefreshWarnings{
				emitter: &warningMock.WarningServiceMock{
					EmitFunc: func(ctx context.Context, w warning.Warning) {
						emitted <- w
					},
					RemoveStaleFunc: func(ctx context.Context, scope api.WarningScope, newWarnings warning.Warnings) {
						removed <- scope
					},
				},
				memberName: func(ctx context.Context) string { return "member2" },
			}

			authenticator := authn.New([]authn.Auther{dummyAuthenticator{}})

			serveMux := http.NewServeMux()
			router := newRouter(serveMux).AddMiddlewares(authenticator.Middleware())

			var authorizer authz.Authorizer = noopAuthorizer{}
			background := task.NewDetached()
			tc.register(router, &authorizer, warnings, background, tc.refreshErr)

			rec := httptest.NewRecorder()

			// Run test
			req := httptest.NewRequest(http.MethodPost, tc.target, strings.NewReader(tc.requestBody))
			req.Header.Set("Content-Type", "application/json")
			serveMux.ServeHTTP(rec, req)

			// Assert
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

			if tc.wantNoReport {
				require.NoError(t, background.Stop(t.Context()))
				require.Empty(t, emitted, "a refresh running already neither raises a warning")
				require.Empty(t, removed, "nor removes it, the running refresh reports its own result")

				return
			}

			if tc.refreshErr == nil {
				require.Equal(t, tc.wantScope, <-removed, "a successful refresh removes the warning of the member")
				return
			}

			w := <-emitted
			require.Equal(t, api.WarningTypeUpdateRefreshFailed, w.Type)
			require.Equal(t, tc.wantScope, api.WarningScope{Scope: w.Scope, EntityType: w.EntityType, Entity: w.Entity})
			require.Contains(t, strings.Join(w.Messages, " "), `cluster member "member2"`)
		})
	}
}

func Test_memberRefresh_shutdown(t *testing.T) {
	t.Parallel()

	id := uuid.MustParse("b32d0079-c48b-4957-b1cb-bef54125c861")

	tests := []struct {
		name string

		// afterShutdown returns the result of the refresh once the shutdown canceled ctx.
		afterShutdown func(ctx context.Context) error

		wantEmitted int
		wantRemoved int
	}{
		{
			name:          "the refresh stops with the shutdown",
			afterShutdown: func(ctx context.Context) error { return ctx.Err() },

			wantEmitted: 0,
			wantRemoved: 0,
		},
		{
			name:          "the refresh fails during the shutdown",
			afterShutdown: func(context.Context) error { return boom.Error },

			wantEmitted: 1,
			wantRemoved: 0,
		},
		{
			name:          "the refresh succeeds during the shutdown",
			afterShutdown: func(context.Context) error { return nil },

			wantEmitted: 0,
			wantRemoved: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			started := make(chan struct{})
			ended := make(chan struct{})
			emitted := make(chan error, 1)
			removed := make(chan error, 1)

			warnings := memberRefreshWarnings{
				emitter: &warningMock.WarningServiceMock{
					EmitFunc: func(ctx context.Context, w warning.Warning) {
						emitted <- ctx.Err()
					},
					RemoveStaleFunc: func(ctx context.Context, scope api.WarningScope, newWarnings warning.Warnings) {
						removed <- ctx.Err()
					},
				},
				memberName: func(ctx context.Context) string { return "member2" },
			}

			background := task.NewDetached()

			authenticator := authn.New([]authn.Auther{dummyAuthenticator{}})
			serveMux := http.NewServeMux()
			router := newRouter(serveMux).AddMiddlewares(authenticator.Middleware())

			var authorizer authz.Authorizer = noopAuthorizer{}
			registerInternalUpdateFilesHandler(router, &authorizer, &provisioningMock.UpdateServiceMock{
				RefreshLocalFilesFunc: func(ctx context.Context, id uuid.UUID) error {
					close(started)
					<-ctx.Done()
					close(ended)

					return tc.afterShutdown(ctx)
				},
			}, warnings, background)

			refresh := func() *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/"+id.String()+"/:refresh", nil)
				req.Header.Set("Content-Type", "application/json")
				serveMux.ServeHTTP(rec, req)

				return rec
			}

			rec := refresh()
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			<-started

			// Run test
			err := background.Stop(t.Context())

			// Assert
			require.NoError(t, err, "The shutdown stops the background tasks")

			select {
			case <-ended:
			default:
				t.Fatal("The shutdown waits for the refresh it canceled")
			}

			require.Len(t, emitted, tc.wantEmitted, "A warning is only raised for a refresh that failed")
			require.Len(t, removed, tc.wantRemoved, "A warning is only removed by a refresh that succeeded")

			close(emitted)
			close(removed)

			for ctxErr := range emitted {
				require.NoError(t, ctxErr, "The warning is raised with a context the shutdown did not cancel")
			}

			for ctxErr := range removed {
				require.NoError(t, ctxErr, "The warning is removed with a context the shutdown did not cancel")
			}

			rec = refresh()
			require.Equal(t, http.StatusServiceUnavailable, rec.Code, "No refresh starts once the shutdown stopped the background tasks")
		})
	}
}

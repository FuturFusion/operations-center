package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	"github.com/FuturFusion/operations-center/internal/domain"
	provisioningMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/security/authn"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/shared/api"
)

// entitlementAuthorizer records the checked entitlements and answers every
// check with err.
type entitlementAuthorizer struct {
	err error

	mu           sync.Mutex
	entitlements []authz.Entitlement
}

func (a *entitlementAuthorizer) CheckPermission(ctx context.Context, details *authz.RequestDetails, object authz.Object, entitlement authz.Entitlement) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.entitlements = append(a.entitlements, entitlement)

	return a.err
}

func Test_internalBMCRecordingHandler(t *testing.T) {
	t.Parallel()

	const id = "20261027T081500Z"

	tests := []struct {
		name          string
		method        string
		target        string
		permissionErr error
		serviceErr    error

		wantStatus                 int
		wantBody                   string
		wantContentType            string
		wantContentDisposition     string
		wantCompressed             bool
		wantArchiveCalls           int
		wantAnonymizedArchiveCalls int
		wantDeleteCalls            int
	}{
		{
			name:   "success - list",
			method: http.MethodGet,
			target: "/bmc-recordings/one",

			wantStatus:                 http.StatusOK,
			wantBody:                   `"recording_id":"` + id + `"`,
			wantContentType:            "application/json",
			wantContentDisposition:     "",
			wantCompressed:             false,
			wantArchiveCalls:           0,
			wantAnonymizedArchiveCalls: 0,
			wantDeleteCalls:            0,
		},
		{
			name:   "success - list names the unavailable members",
			method: http.MethodGet,
			target: "/bmc-recordings/one",

			wantStatus:                 http.StatusOK,
			wantBody:                   `"unavailable_members":["m2"]`,
			wantContentType:            "application/json",
			wantContentDisposition:     "",
			wantCompressed:             false,
			wantArchiveCalls:           0,
			wantAnonymizedArchiveCalls: 0,
			wantDeleteCalls:            0,
		},
		{
			name:   "success - local list",
			method: http.MethodGet,
			target: "/bmc-recordings/one?local=true",

			wantStatus:                 http.StatusOK,
			wantBody:                   `"unavailable_members":[]`,
			wantContentType:            "application/json",
			wantContentDisposition:     "",
			wantCompressed:             false,
			wantArchiveCalls:           0,
			wantAnonymizedArchiveCalls: 0,
			wantDeleteCalls:            0,
		},
		{
			name:       "error - local list of an unknown server",
			method:     http.MethodGet,
			target:     "/bmc-recordings/one?local=true",
			serviceErr: domain.NewErrorf(domain.ErrNotFound, "", "Server not found"),

			wantStatus:                 http.StatusNotFound,
			wantBody:                   "Server not found",
			wantContentType:            "application/json",
			wantContentDisposition:     "",
			wantCompressed:             false,
			wantArchiveCalls:           0,
			wantAnonymizedArchiveCalls: 0,
			wantDeleteCalls:            0,
		},
		{
			name:   "error - local invalid",
			method: http.MethodGet,
			target: "/bmc-recordings/one?local=maybe",

			wantStatus:                 http.StatusBadRequest,
			wantBody:                   "local",
			wantContentType:            "application/json",
			wantContentDisposition:     "",
			wantCompressed:             false,
			wantArchiveCalls:           0,
			wantAnonymizedArchiveCalls: 0,
			wantDeleteCalls:            0,
		},
		{
			name:       "error - list of an unknown server",
			method:     http.MethodGet,
			target:     "/bmc-recordings/one",
			serviceErr: domain.NewErrorf(domain.ErrNotFound, "", "Server not found"),

			wantStatus:                 http.StatusNotFound,
			wantBody:                   "Server not found",
			wantContentType:            "application/json",
			wantContentDisposition:     "",
			wantCompressed:             false,
			wantArchiveCalls:           0,
			wantAnonymizedArchiveCalls: 0,
			wantDeleteCalls:            0,
		},
		{
			name:   "success - manifest",
			method: http.MethodGet,
			target: "/bmc-recordings/one/" + id,

			wantStatus:                 http.StatusOK,
			wantBody:                   `"server":"one"`,
			wantContentType:            "application/json",
			wantContentDisposition:     "",
			wantCompressed:             false,
			wantArchiveCalls:           0,
			wantAnonymizedArchiveCalls: 0,
			wantDeleteCalls:            0,
		},
		{
			name:   "success - archive",
			method: http.MethodGet,
			target: "/bmc-recordings/one/" + id + "?archive=zip",

			wantStatus:                 http.StatusOK,
			wantBody:                   "zip content",
			wantContentType:            "application/zip",
			wantContentDisposition:     `attachment; filename="one-` + id + `.zip"`,
			wantCompressed:             false,
			wantArchiveCalls:           1,
			wantAnonymizedArchiveCalls: 0,
			wantDeleteCalls:            0,
		},
		{
			name:   "success - anonymized archive",
			method: http.MethodGet,
			target: "/bmc-recordings/one/" + id + "?archive=zip&anonymize=true",

			wantStatus:                 http.StatusOK,
			wantBody:                   "zip content",
			wantContentType:            "application/zip",
			wantContentDisposition:     `attachment; filename="server01-` + id + `.zip"`,
			wantCompressed:             false,
			wantArchiveCalls:           0,
			wantAnonymizedArchiveCalls: 1,
			wantDeleteCalls:            0,
		},
		{
			name:   "error - archive type not supported",
			method: http.MethodGet,
			target: "/bmc-recordings/one/" + id + "?archive=tar",

			wantStatus:                 http.StatusBadRequest,
			wantBody:                   `Archive type \"tar\" not supported`,
			wantContentType:            "application/json",
			wantContentDisposition:     "",
			wantCompressed:             false,
			wantArchiveCalls:           0,
			wantAnonymizedArchiveCalls: 0,
			wantDeleteCalls:            0,
		},
		{
			name:   "error - anonymize invalid",
			method: http.MethodGet,
			target: "/bmc-recordings/one/" + id + "?archive=zip&anonymize=maybe",

			wantStatus:                 http.StatusBadRequest,
			wantBody:                   "anonymize",
			wantContentType:            "application/json",
			wantContentDisposition:     "",
			wantCompressed:             false,
			wantArchiveCalls:           0,
			wantAnonymizedArchiveCalls: 0,
			wantDeleteCalls:            0,
		},
		{
			name:   "success - exchanges file",
			method: http.MethodGet,
			target: "/bmc-recordings/one/" + id + "/exchanges.jsonl",

			wantStatus:                 http.StatusOK,
			wantBody:                   "exchanges.jsonl",
			wantContentType:            "application/x-ndjson",
			wantContentDisposition:     `attachment; filename="exchanges.jsonl"`,
			wantCompressed:             true,
			wantArchiveCalls:           0,
			wantAnonymizedArchiveCalls: 0,
			wantDeleteCalls:            0,
		},
		{
			name:   "success - manifest file",
			method: http.MethodGet,
			target: "/bmc-recordings/one/" + id + "/manifest.json",

			wantStatus:                 http.StatusOK,
			wantBody:                   "manifest.json",
			wantContentType:            "application/json; charset=utf-8",
			wantContentDisposition:     `attachment; filename="manifest.json"`,
			wantCompressed:             true,
			wantArchiveCalls:           0,
			wantAnonymizedArchiveCalls: 0,
			wantDeleteCalls:            0,
		},
		{
			name:       "error - file not allowed",
			method:     http.MethodGet,
			target:     "/bmc-recordings/one/" + id + "/other.txt",
			serviceErr: domain.NewValidationErrf("Invalid BMC recording file"),

			wantStatus:                 http.StatusBadRequest,
			wantBody:                   "Invalid BMC recording file",
			wantContentType:            "application/json",
			wantContentDisposition:     "",
			wantCompressed:             false,
			wantArchiveCalls:           0,
			wantAnonymizedArchiveCalls: 0,
			wantDeleteCalls:            0,
		},
		{
			name:   "success - delete",
			method: http.MethodDelete,
			target: "/bmc-recordings/one/" + id,

			wantStatus:                 http.StatusOK,
			wantBody:                   "",
			wantContentType:            "application/json",
			wantContentDisposition:     "",
			wantCompressed:             false,
			wantArchiveCalls:           0,
			wantAnonymizedArchiveCalls: 0,
			wantDeleteCalls:            1,
		},
		{
			name:          "error - no admin permission",
			method:        http.MethodDelete,
			target:        "/bmc-recordings/one/" + id,
			permissionErr: api.StatusErrorf(http.StatusForbidden, "Permission denied"),

			wantStatus:                 http.StatusForbidden,
			wantBody:                   "Permission denied",
			wantContentType:            "application/json",
			wantContentDisposition:     "",
			wantCompressed:             false,
			wantArchiveCalls:           0,
			wantAnonymizedArchiveCalls: 0,
			wantDeleteCalls:            0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			service := &provisioningMock.ServerServiceMock{
				GetBMCRecordingsFunc: func(ctx context.Context, name string) ([]api.BMCRecordingManifest, error) {
					return []api.BMCRecordingManifest{{Server: name, RecordingID: id}}, tc.serviceErr
				},
				GetBMCRecordingsFromAllMembersFunc: func(ctx context.Context, name string) (*api.BMCRecordings, error) {
					return &api.BMCRecordings{
						Recordings:         []api.BMCRecordingManifest{{Server: name, RecordingID: id}},
						UnavailableMembers: []string{"m2"},
					}, tc.serviceErr
				},
				GetBMCRecordingFunc: func(ctx context.Context, name string, id string) (*api.BMCRecordingManifest, error) {
					return &api.BMCRecordingManifest{Server: name, RecordingID: id}, tc.serviceErr
				},
				GetBMCRecordingArchiveFunc: func(ctx context.Context, name string, id string) (io.ReadCloser, int, error) {
					return io.NopCloser(strings.NewReader("zip content")), len("zip content"), tc.serviceErr
				},
				GetAnonymizedBMCRecordingArchiveFunc: func(ctx context.Context, name string, id string) (io.ReadCloser, int, error) {
					return io.NopCloser(strings.NewReader("zip content")), len("zip content"), tc.serviceErr
				},
				GetBMCRecordingFileFunc: func(ctx context.Context, name string, id string, filename string) (io.ReadCloser, int64, error) {
					return io.NopCloser(strings.NewReader(filename)), int64(len(filename)), tc.serviceErr
				},
				DeleteBMCRecordingFunc: func(ctx context.Context, name string, id string) error {
					return tc.serviceErr
				},
			}

			authenticator := authn.New([]authn.Auther{dummyAuthenticator{}})

			serveMux := http.NewServeMux()
			router := newRouter(serveMux).AddMiddlewares(
				authenticator.Middleware(),
			)

			recordingAuthorizer := &entitlementAuthorizer{err: tc.permissionErr}

			var authorizer authz.Authorizer = recordingAuthorizer
			registerInternalBMCRecordingHandler(router, &authorizer, service, forwarder{clustered: func() bool { return false }})

			server := httptest.NewServer(serveMux)
			t.Cleanup(server.Close)

			req, err := http.NewRequestWithContext(t.Context(), tc.method, server.URL+tc.target, http.NoBody)
			require.NoError(t, err)

			// The transport asks for gzip and decompresses transparently.
			client := &http.Client{Transport: &http.Transport{}}

			// Run test
			resp, err := client.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()

			// Assert
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)

			require.Equal(t, tc.wantStatus, resp.StatusCode, "body: %s", body)
			require.Contains(t, string(body), tc.wantBody)
			require.Equal(t, tc.wantContentType, resp.Header.Get("Content-Type"))
			require.Equal(t, tc.wantContentDisposition, resp.Header.Get("Content-Disposition"))
			require.Equal(t, tc.wantCompressed, resp.Uncompressed, "the files are compressed for the transfer, the zip is not compressed again")
			require.Equal(t, []authz.Entitlement{authz.EntitlementCanAdmin}, recordingAuthorizer.entitlements, "every route requires admin")

			require.Len(t, service.GetBMCRecordingArchiveCalls(), tc.wantArchiveCalls)
			require.Len(t, service.GetAnonymizedBMCRecordingArchiveCalls(), tc.wantAnonymizedArchiveCalls, "anonymize is forwarded")
			require.Len(t, service.DeleteBMCRecordingCalls(), tc.wantDeleteCalls)
		})
	}
}

func Test_internalBMCRecordingHandler_onMember(t *testing.T) {
	t.Parallel()

	const id = "20261027T081500Z"

	routes := []struct {
		name   string
		method string
		target string
	}{
		{
			name:   "manifest",
			method: http.MethodGet,
			target: "/bmc-recordings/one/" + id,
		},
		{
			name:   "file",
			method: http.MethodGet,
			target: "/bmc-recordings/one/" + id + "/exchanges.jsonl",
		},
		{
			name:   "delete",
			method: http.MethodDelete,
			target: "/bmc-recordings/one/" + id,
		},
	}

	memberCert := generateCert(t)
	clientCert := generateCert(t)

	tests := []struct {
		name      string
		cert      *x509.Certificate
		memberID  int64
		memberErr error

		wantStatus     int
		wantFindCalls  int
		wantLocalCalls int
	}{
		{
			name:     "this member stores the recording",
			cert:     clientCert,
			memberID: 1,

			wantStatus:     http.StatusOK,
			wantFindCalls:  1,
			wantLocalCalls: 1,
		},
		{
			name:     "member that stores the recording is no longer known",
			cert:     clientCert,
			memberID: 2,

			wantStatus:     http.StatusNotFound,
			wantFindCalls:  1,
			wantLocalCalls: 0,
		},
		{
			name:      "members could not be asked",
			cert:      clientCert,
			memberErr: domain.NewErrorf(domain.ErrUnavailable, "", "Not asked"),

			wantStatus:     http.StatusServiceUnavailable,
			wantFindCalls:  1,
			wantLocalCalls: 0,
		},
		{
			name: "request forwarded by a member is handled here",
			cert: memberCert,

			wantStatus:     http.StatusOK,
			wantFindCalls:  0,
			wantLocalCalls: 1,
		},
	}

	for _, route := range routes {
		for _, tc := range tests {
			t.Run(route.name+" - "+tc.name, func(t *testing.T) {
				t.Parallel()

				// Setup
				service := &provisioningMock.ServerServiceMock{
					GetBMCRecordingMemberIDFunc: func(ctx context.Context, name string, id string) (int64, error) {
						return tc.memberID, tc.memberErr
					},
					GetBMCRecordingFunc: func(ctx context.Context, name string, id string) (*api.BMCRecordingManifest, error) {
						return &api.BMCRecordingManifest{}, nil
					},
					GetBMCRecordingFileFunc: func(ctx context.Context, name string, id string, filename string) (io.ReadCloser, int64, error) {
						return http.NoBody, 0, nil
					},
					DeleteBMCRecordingFunc: func(ctx context.Context, name string, id string) error {
						return nil
					},
				}

				forward := forwarder{
					clustered:  func() bool { return true },
					membership: trustedClientsStub{members: map[string]x509.Certificate{"member": *memberCert}},
					targets:    memberfiles.NewTargets(func() memberfiles.Cluster { return nil }),
				}

				authenticator := authn.New([]authn.Auther{dummyAuthenticator{}})

				serveMux := http.NewServeMux()
				router := newRouter(serveMux).AddMiddlewares(
					authenticator.Middleware(),
				)

				var authorizer authz.Authorizer = &entitlementAuthorizer{}

				registerInternalBMCRecordingHandler(router, &authorizer, service, forward)

				// A client can also set the header, but has no member certificate.
				req := httptest.NewRequest(route.method, route.target, http.NoBody)
				req.Header.Set(headerForwardedToMember, "1")
				req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{tc.cert}}
				rec := httptest.NewRecorder()

				// Run test
				serveMux.ServeHTTP(rec, req)

				// Assert
				localCalls := len(service.GetBMCRecordingCalls()) + len(service.GetBMCRecordingFileCalls()) + len(service.DeleteBMCRecordingCalls())

				require.Equal(t, tc.wantStatus, rec.Code, "body: %s", rec.Body)
				require.Len(t, service.GetBMCRecordingMemberIDCalls(), tc.wantFindCalls)
				require.Equal(t, tc.wantLocalCalls, localCalls)
			})
		}
	}
}

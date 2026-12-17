package api

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/security/authn"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	systemMock "github.com/FuturFusion/operations-center/internal/system/mock"
	"github.com/FuturFusion/operations-center/internal/util/response"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	apisystem "github.com/FuturFusion/operations-center/shared/api/system"
)

func Test_systemHandler_certificateGet(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                           string
		systemServiceGetCertificate    apisystem.Certificate
		systemServiceGetCertificateErr error

		wantStatus              int
		wantResponseBodyContain string
	}{
		{
			name: "success",
			systemServiceGetCertificate: apisystem.Certificate{
				Certificate: "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----",
				Fingerprint: "fd200419b271f1dc2a5591b693cc5774b7f234e1ff8c6b78ad703b6888fe2b69",
			},

			wantStatus:              http.StatusOK,
			wantResponseBodyContain: "fd200419b271f1dc2a5591b693cc5774b7f234e1ff8c6b78ad703b6888fe2b69",
		},
		{
			name:                           "error - systemService.GetCertificate",
			systemServiceGetCertificateErr: boom.Error,

			wantStatus:              http.StatusInternalServerError,
			wantResponseBodyContain: response.InternalErrorMessage,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			authenticator := authn.New([]authn.Auther{dummyAuthenticator{}})

			serveMux := http.NewServeMux()
			router := newRouter(serveMux).AddMiddlewares(
				authenticator.Middleware(),
			)

			systemService := &systemMock.SystemServiceMock{
				GetCertificateFunc: func(ctx context.Context) (apisystem.Certificate, error) {
					return tc.systemServiceGetCertificate, tc.systemServiceGetCertificateErr
				},
			}

			var authorizer authz.Authorizer = noopAuthorizer{}
			registerSystemHandler(router, &authorizer, systemService, nil)

			server := httptest.NewServer(serveMux)
			t.Cleanup(func() {
				server.Close()
			})

			// Execute http request
			req, err := http.NewRequest(http.MethodGet, server.URL+"/certificate", nil)
			require.NoError(t, err)

			client := &http.Client{}
			resp, err := client.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()

			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)

			// Assert results
			require.Equal(t, tc.wantStatus, resp.StatusCode)
			require.Contains(t, string(body), tc.wantResponseBodyContain)

			// The private key is never part of the response.
			require.NotContains(t, string(body), "PRIVATE KEY")
		})
	}
}

func Test_systemHandler_certificatePut(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                              string
		requestContentType                string
		requestBody                       string
		systemServiceUpdateCertificateErr error

		wantStatus              int
		wantResponseBodyContain string
	}{
		{
			name:               "success",
			requestContentType: "application/json",
			requestBody:        `{"certificate": "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----", "key": "-----BEGIN PRIVATE KEY-----\n...\n-----END PRIVATE KEY-----"}`,

			wantStatus:              http.StatusOK,
			wantResponseBodyContain: "Success",
		},
		{
			name:               "error - text/plain content type",
			requestContentType: "text/plain;charset=UTF-8",
			requestBody:        `{"certificate": "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----", "key": "-----BEGIN PRIVATE KEY-----\n...\n-----END PRIVATE KEY-----"}`,

			wantStatus:              http.StatusUnsupportedMediaType,
			wantResponseBodyContain: `Unsupported Content-Type \"text/plain;charset=UTF-8\"`,
		},
		{
			name:               "error - invalid request body",
			requestContentType: "application/json",
			requestBody:        `invalid`,

			wantStatus:              http.StatusBadRequest,
			wantResponseBodyContain: "invalid character 'i'",
		},
		{
			name:                              "error - systemService.UpdateCertificate",
			requestContentType:                "application/json",
			requestBody:                       `{"certificate": "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----", "key": "-----BEGIN PRIVATE KEY-----\n...\n-----END PRIVATE KEY-----"}`,
			systemServiceUpdateCertificateErr: boom.Error,

			wantStatus:              http.StatusInternalServerError,
			wantResponseBodyContain: response.InternalErrorMessage,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			authenticator := authn.New([]authn.Auther{dummyAuthenticator{}})

			serveMux := http.NewServeMux()
			router := newRouter(serveMux).AddMiddlewares(
				authenticator.Middleware(),
			)

			systemService := &systemMock.SystemServiceMock{
				UpdateCertificateFunc: func(ctx context.Context, cert, key string) error {
					return tc.systemServiceUpdateCertificateErr
				},
			}

			var authorizer authz.Authorizer = noopAuthorizer{}
			registerSystemHandler(router, &authorizer, systemService, nil)

			server := httptest.NewServer(serveMux)
			t.Cleanup(func() {
				server.Close()
			})

			// Execute http request
			req, err := http.NewRequest(http.MethodPost, server.URL+"/certificate", bytes.NewBufferString(tc.requestBody))
			require.NoError(t, err)

			req.Header.Set("Content-Type", tc.requestContentType)

			client := &http.Client{}
			resp, err := client.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()

			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)

			// Assert results
			require.Equal(t, tc.wantStatus, resp.StatusCode)
			require.Contains(t, string(body), tc.wantResponseBodyContain)
		})
	}
}

func Test_systemHandler_certificateRenewPost(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                                 string
		isLeader                             bool
		systemServiceTriggerCertificateRenew func(endTerm func()) error

		wantStatus                 int
		wantResponseBodyContain    string
		wantRenewCalls             int
		wantRenewContextFromLeader bool
		wantLeaderWorkDone         bool
	}{
		{
			name:     "success",
			isLeader: true,
			systemServiceTriggerCertificateRenew: func(func()) error {
				return nil
			},

			wantStatus:                 http.StatusOK,
			wantResponseBodyContain:    "Success",
			wantRenewCalls:             1,
			wantRenewContextFromLeader: true,
			wantLeaderWorkDone:         true,
		},
		{
			name:     "error - renewal not available",
			isLeader: false,
			systemServiceTriggerCertificateRenew: func(func()) error {
				return nil
			},

			wantStatus:                 http.StatusServiceUnavailable,
			wantResponseBodyContain:    "The certificate renewal is not available on this member right now",
			wantRenewCalls:             0,
			wantRenewContextFromLeader: false,
			wantLeaderWorkDone:         false,
		},
		{
			name:     "error - systemService.TriggerCertificateRenew",
			isLeader: true,
			systemServiceTriggerCertificateRenew: func(func()) error {
				return boom.Error
			},

			wantStatus:                 http.StatusInternalServerError,
			wantResponseBodyContain:    response.InternalErrorMessage,
			wantRenewCalls:             1,
			wantRenewContextFromLeader: true,
			wantLeaderWorkDone:         true,
		},
		{
			name:     "error - term ended during the renewal",
			isLeader: true,
			systemServiceTriggerCertificateRenew: func(endTerm func()) error {
				endTerm()
				return fmt.Errorf("Failed to get ACME certificate: %w", context.Canceled)
			},

			wantStatus:                 http.StatusServiceUnavailable,
			wantResponseBodyContain:    "The certificate renewal was interrupted by a leadership change",
			wantRenewCalls:             1,
			wantRenewContextFromLeader: true,
			wantLeaderWorkDone:         true,
		},
		{
			name:     "error - term ended during the renewal without error",
			isLeader: true,
			systemServiceTriggerCertificateRenew: func(endTerm func()) error {
				endTerm()
				return nil
			},

			wantStatus:                 http.StatusServiceUnavailable,
			wantResponseBodyContain:    "The certificate renewal was interrupted by a leadership change",
			wantRenewCalls:             1,
			wantRenewContextFromLeader: true,
			wantLeaderWorkDone:         true,
		},
		{
			name:     "error - term ended during the renewal with other error",
			isLeader: true,
			systemServiceTriggerCertificateRenew: func(endTerm func()) error {
				endTerm()
				return boom.Error
			},

			wantStatus:                 http.StatusInternalServerError,
			wantResponseBodyContain:    response.InternalErrorMessage,
			wantRenewCalls:             1,
			wantRenewContextFromLeader: true,
			wantLeaderWorkDone:         true,
		},
	}

	type leaderKey struct{}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			authenticator := authn.New([]authn.Auther{dummyAuthenticator{}})

			serveMux := http.NewServeMux()
			router := newRouter(serveMux).AddMiddlewares(
				authenticator.Middleware(),
			)

			var endTerm context.CancelFunc
			renewContextFromLeader := false
			systemService := &systemMock.SystemServiceMock{
				TriggerCertificateRenewFunc: func(ctx context.Context, force bool) (bool, error) {
					renewContextFromLeader = ctx.Value(leaderKey{}) != nil
					return true, tc.systemServiceTriggerCertificateRenew(endTerm)
				},
			}

			leaderWorkDone := false
			leaderContext := func(ctx context.Context) (context.Context, context.CancelFunc, bool) {
				if !tc.isLeader {
					return nil, nil, false
				}

				ctx, endTerm = context.WithCancel(context.WithValue(context.WithoutCancel(ctx), leaderKey{}, true))

				return ctx, func() {
					leaderWorkDone = true
					endTerm()
				}, true
			}

			var authorizer authz.Authorizer = noopAuthorizer{}
			registerSystemHandler(router, &authorizer, systemService, leaderContext)

			server := httptest.NewServer(serveMux)
			t.Cleanup(func() {
				server.Close()
			})

			// Execute http request
			req, err := http.NewRequest(http.MethodPost, server.URL+"/certificate/:renew", nil)
			require.NoError(t, err)

			req.Header.Set("Content-Type", "application/json")

			client := &http.Client{}
			resp, err := client.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()

			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)

			// Assert results
			require.Equal(t, tc.wantStatus, resp.StatusCode)
			require.Contains(t, string(body), tc.wantResponseBodyContain)
			require.Len(t, systemService.TriggerCertificateRenewCalls(), tc.wantRenewCalls)
			require.Equal(t, tc.wantRenewContextFromLeader, renewContextFromLeader, "renewal must run in the leader context")
			require.Equal(t, tc.wantLeaderWorkDone, leaderWorkDone, "leader work must be marked done after the renewal")
		})
	}
}

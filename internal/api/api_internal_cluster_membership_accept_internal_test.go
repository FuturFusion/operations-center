package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	incustls "github.com/lxc/incus/v7/shared/tls"
	"github.com/stretchr/testify/require"

	membershipapi "github.com/FuturFusion/operations-center/internal/cluster/api"
	clusterMock "github.com/FuturFusion/operations-center/internal/cluster/mock"
	"github.com/FuturFusion/operations-center/internal/cluster/repo/sqlite/entities"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	provisioningMock "github.com/FuturFusion/operations-center/internal/provisioning/mock"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_membershipHandler_acceptPost(t *testing.T) {
	t.Parallel()

	certPEM, keyPEM, err := incustls.GenerateMemCert(false, true)
	require.NoError(t, err)

	keyPair, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)

	body, err := json.Marshal(api.ClusterAcceptPost{ServerName: "m2", Certificate: api.Certificate{Certificate: keyPair.Leaf}})
	require.NoError(t, err)

	tests := []struct {
		name      string
		acceptErr error

		wantStatus int
	}{
		{
			name:      "success",
			acceptErr: nil,

			wantStatus: http.StatusOK,
		},
		{
			name:      "error - rejected",
			acceptErr: domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Another version"),

			wantStatus: http.StatusBadRequest,
		},
		{
			name:      "error - leader changed",
			acceptErr: domain.NewErrorf(domain.ErrUnavailable, "", "Not the leader"),

			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name:      "error - internal",
			acceptErr: boom.Error,

			wantStatus: http.StatusInternalServerError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			handler := &membershipHandler{
				service: &clusterMock.MembershipServiceMock{
					GetTokenByServerNameFunc: func(ctx context.Context, serverName string) (*entities.ClusterJoinToken, error) {
						return &entities.ClusterJoinToken{ServerName: serverName, JoinerFingerprint: incustls.CertFingerprint(keyPair.Leaf)}, nil
					},
					AcceptFunc: func(ctx context.Context, cfg api.ClusterAcceptPost) (*membershipapi.InternalClusterAcceptResponse, error) {
						return &membershipapi.InternalClusterAcceptResponse{}, tc.acceptErr
					},
				},
				serverSvc: &provisioningMock.ServerServiceMock{
					GetByNameFunc: func(ctx context.Context, name string) (*provisioning.Server, error) {
						return nil, domain.ErrNotFound
					},
				},
			}
			request := httptest.NewRequest(http.MethodPost, "/internal/membership/:accept", bytes.NewReader(body))
			request.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{keyPair.Leaf}}
			recorder := httptest.NewRecorder()

			// Run test
			err := handler.acceptPost(request).Render(recorder)

			// Assert
			require.NoError(t, err)
			require.Equal(t, tc.wantStatus, recorder.Code, recorder.Body.String())
		})
	}
}

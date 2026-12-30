package cluster

import (
	"context"
	"testing"

	cowsqldb "github.com/cowsql/go-cowsql/cluster/db"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/shared/api"
)

// failingNodes is a global database failing to return the members.
type failingNodes struct {
	GlobalRaftRepo
}

func (failingNodes) GetNodes(context.Context) ([]cowsqldb.NodeInfo, error) { return nil, boom.Error }

func TestMembership_Accept_rejected(t *testing.T) {
	t.Parallel()

	members := &memberNodes{nodes: []cowsqldb.NodeInfo{{Name: "m1", Address: "192.0.2.1:8443", Schema: 2, APIExtensions: 0}}}

	tests := []struct {
		name string
		repo GlobalRaftRepo
		req  api.ClusterAcceptPost

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "invalid name",
			repo: members,
			req:  api.ClusterAcceptPost{ServerName: "", Address: "192.0.2.2:8443", SchemaVersion: 2, APIVersion: 0},

			assertErr: errassert.ValidationError,
		},
		{
			name: "empty address",
			repo: members,
			req:  api.ClusterAcceptPost{ServerName: "m2", Address: "", SchemaVersion: 2, APIVersion: 0},

			assertErr: errassert.ValidationErrorContains("cannot be empty"),
		},
		{
			name: "name in use",
			repo: members,
			req:  api.ClusterAcceptPost{ServerName: "m1", Address: "192.0.2.2:8443", SchemaVersion: 2, APIVersion: 0},

			assertErr: errassert.DomainError(domain.ErrConstraintViolation, ""),
		},
		{
			name: "address in use",
			repo: members,
			req:  api.ClusterAcceptPost{ServerName: "m2", Address: "192.0.2.1:8443", SchemaVersion: 2, APIVersion: 0},

			assertErr: errassert.DomainError(domain.ErrConstraintViolation, ""),
		},
		{
			name: "other schema version",
			repo: members,
			req:  api.ClusterAcceptPost{ServerName: "m2", Address: "192.0.2.2:8443", SchemaVersion: 1, APIVersion: 0},

			assertErr: errassert.OperationNotPermittedErrorContains("another version"),
		},
		{
			name: "other API version",
			repo: members,
			req:  api.ClusterAcceptPost{ServerName: "m2", Address: "192.0.2.2:8443", SchemaVersion: 2, APIVersion: 1},

			assertErr: errassert.OperationNotPermittedErrorContains("another version"),
		},
		{
			name: "members not available",
			repo: failingNodes{},
			req:  api.ClusterAcceptPost{ServerName: "m2", Address: "192.0.2.2:8443", SchemaVersion: 2, APIVersion: 0},

			assertErr: boom.ErrorIs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			gateway := &leaderGateway{}
			gateway.isLeader.Store(true)
			m := &membership{gateway: gateway}
			m.globalRepo.Store(&tc.repo)

			// Run test
			resp, err := m.Accept(t.Context(), tc.req)

			// Assert
			tc.assertErr(t, err)
			require.Nil(t, resp)
		})
	}
}

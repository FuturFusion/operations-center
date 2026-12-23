package cluster

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
)

func Test_joinRequestError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error

		wantKind    error
		wantMessage string
		wantHint    string
	}{
		{
			name: "rejected by the cluster",
			err:  &client.ServerError{StatusCode: http.StatusForbidden, Message: "Unknown join token", Hint: "Issue a new join token."},

			wantKind:    domain.ErrInvalidArgument,
			wantMessage: "The cluster rejected the join: Unknown join token",
			wantHint:    "Issue a new join token.",
		},
		{
			name: "failure of the cluster",
			err:  &client.ServerError{StatusCode: http.StatusInternalServerError, Message: "Internal server error"},

			wantKind:    domain.ErrUnavailable,
			wantMessage: "The cluster could not process the join",
			wantHint:    "Check the state of the cluster and join it again.",
		},
		{
			name: "cluster not reachable",
			err:  boom.Error,

			wantKind:    domain.ErrUnavailable,
			wantMessage: "The cluster could not process the join",
			wantHint:    "Check the state of the cluster and join it again.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			err := joinRequestError(tc.err)

			// Assert
			var domainErr *domain.Error
			require.ErrorAs(t, err, &domainErr)
			require.Equal(t, tc.wantKind, domainErr.Kind())
			require.Equal(t, tc.wantMessage, domainErr.Message())
			require.Equal(t, tc.wantHint, domainErr.Hint())
			require.ErrorIs(t, err, tc.err, "the cause is kept for the log")
		})
	}
}

func Test_validateMemberName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		memberName string

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:       "success",
			memberName: "oc01",

			assertErr: require.NoError,
		},
		{
			name:       "error - white space",
			memberName: "oc 01",

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var verr domain.ErrValidation
				require.ErrorAs(tt, err, &verr, a...)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := validateMemberName(tc.memberName)

			tc.assertErr(t, err)
		})
	}
}

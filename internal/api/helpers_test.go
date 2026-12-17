package api

import (
	"context"
	"net/http"
	"slices"

	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/shared/api"
)

type dummyAuthenticator struct{}

func (d dummyAuthenticator) Auth(w http.ResponseWriter, r *http.Request) (bool, string, string, error) {
	return true, "testuser", "testprotocol", nil
}

type noopAuthorizer struct{}

func (n noopAuthorizer) CheckPermission(ctx context.Context, details *authz.RequestDetails, object authz.Object, entitlement authz.Entitlement) error {
	return nil
}

// grantingAuthorizer grants only the listed entitlements.
type grantingAuthorizer []authz.Entitlement

func (g grantingAuthorizer) CheckPermission(ctx context.Context, details *authz.RequestDetails, object authz.Object, entitlement authz.Entitlement) error {
	if slices.Contains(g, entitlement) {
		return nil
	}

	return api.StatusErrorf(http.StatusForbidden, "User does not have entitlement %q on object %q", entitlement, object)
}

var (
	viewer = grantingAuthorizer{authz.EntitlementCanView}
	editor = grantingAuthorizer{authz.EntitlementCanView, authz.EntitlementCanEdit}
)

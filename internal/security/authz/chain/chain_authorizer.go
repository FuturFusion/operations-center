package chain

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"

	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/shared/api"
)

// Chain represents a chain of authorizers. They are probed in order.
// Processing is stopped after the first authorizer returns without error
// and access is granted.
// Processing is also stopped after a final denial, see [authz.Deny].
// If all authorizers fail, an error is returned and access is forbidden.
type Chain struct {
	authorizers []authz.Authorizer
}

func New(authorizers ...authz.Authorizer) *Chain {
	return &Chain{
		authorizers: authorizers,
	}
}

func (c *Chain) Add(authorizers ...authz.Authorizer) {
	c.authorizers = append(c.authorizers, authorizers...)
}

func (c Chain) CheckPermission(ctx context.Context, details *authz.RequestDetails, object authz.Object, entitlement authz.Entitlement) error {
	errs := make([]error, 0, len(c.authorizers))

	for _, authorizer := range c.authorizers {
		err := authorizer.CheckPermission(ctx, details, object, entitlement)
		if err == nil {
			return nil
		}

		errs = append(errs, err)

		if authz.IsDenied(err) {
			break
		}
	}

	// A failing authorizer stays a warning for a probe as well, since the
	// caller then misses values it is allowed to see.
	level := slog.LevelWarn
	if authz.IsProbe(ctx) && allForbidden(errs) {
		level = slog.LevelDebug
	}

	slog.Log(ctx, level, "chain authorizer failed", logger.Err(errors.Join(errs...)), slog.String("user", details.Username), slog.String("entitlement", entitlement.String()), slog.String("object", object.String()))

	return api.StatusErrorf(http.StatusForbidden, "User does not have entitlement %q on object %q", entitlement, object)
}

func allForbidden(errs []error) bool {
	return !slices.ContainsFunc(errs, func(err error) bool {
		return !api.StatusErrorCheck(err, http.StatusForbidden)
	})
}

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/internal/util/response"
	"github.com/FuturFusion/operations-center/internal/util/task"
	"github.com/FuturFusion/operations-center/internal/warning"
	"github.com/FuturFusion/operations-center/shared/api"
)

// memberRefreshWarnings records a failed refresh of the files stored on this member as a warning, which its next successful refresh removes.
type memberRefreshWarnings struct {
	emitter    warning.WarningEmitter
	memberName func(ctx context.Context) string
}

// report records err of the refresh of the files of entity, or removes the warning if the refresh succeeded.
func (w memberRefreshWarnings) report(ctx context.Context, entityType string, entity string, err error) {
	// The leader's own refresh uses another scope, so its success doesn't remove this warning.
	scope := api.WarningScope{Scope: "member_refresh", EntityType: entityType, Entity: entity}

	// A refresh stopped by the shutdown did not fail. The next refresh of the leader repeats it.
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return
	}

	// Report the result of a refresh that ended during the shutdown.
	ctx = context.WithoutCancel(ctx)

	if err != nil {
		w.emitter.Emit(ctx, warning.NewWarningFromError(api.WarningTypeUpdateRefreshFailed, scope, err, "Refresh of the files of %s %q on cluster member %q failed", entityType, entity, w.memberName(ctx)))
		return
	}

	w.emitter.RemoveStale(ctx, scope, nil)
}

// internalUpdateFilesHandler lets other cluster members manage the update files stored on this member.
type internalUpdateFilesHandler struct {
	service    provisioning.UpdateService
	warnings   memberRefreshWarnings
	background *task.Detached
}

func registerInternalUpdateFilesHandler(router Router, authorizer *authz.Authorizer, service provisioning.UpdateService, warnings memberRefreshWarnings, background *task.Detached) {
	handler := &internalUpdateFilesHandler{
		service:    service,
		warnings:   warnings,
		background: background,
	}

	// Download any missing files of an update and delete the files it no longer needs, in the background.
	router.HandleFunc("POST /{uuid}/:refresh", response.With(handler.refreshPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
	// Return the updates whose files are missing or incomplete.
	router.HandleFunc("POST /:check", response.With(handler.checkPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanView)))
}

func (h *internalUpdateFilesHandler) refreshPost(r *http.Request) response.Response {
	id, err := uuid.Parse(r.PathValue("uuid"))
	if err != nil {
		return response.BadRequest(err)
	}

	// The refresh outlives the request and ends with the shutdown, the next refresh of the leader picks up any failure.
	started := h.background.GoDetached(r.Context(), func(ctx context.Context) {
		err := h.service.RefreshLocalFiles(ctx, id)

		// The running refresh reports its own result.
		if errors.Is(err, provisioning.ErrRefreshRunning) {
			return
		}

		h.warnings.report(ctx, "update", id.String(), err)
	})
	if !started {
		return response.SmartError(errShuttingDown)
	}

	return response.EmptySyncResponse
}

func (h *internalUpdateFilesHandler) checkPost(r *http.Request) response.Response {
	var ids []uuid.UUID
	err := json.NewDecoder(r.Body).Decode(&ids)
	if err != nil {
		return response.BadRequest(err)
	}

	updates := make(provisioning.Updates, 0, len(ids))
	for _, id := range ids {
		update, err := h.service.GetByUUID(r.Context(), id)
		if err != nil {
			return response.SmartError(err)
		}

		updates = append(updates, *update)
	}

	incomplete, err := h.service.CheckLocalFiles(r.Context(), updates)
	if err != nil {
		return response.SmartError(err)
	}

	return response.SyncResponse(true, incomplete)
}

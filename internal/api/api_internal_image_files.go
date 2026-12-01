package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/image"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/internal/util/response"
	"github.com/FuturFusion/operations-center/internal/util/task"
)

// internalImageFilesHandler lets other cluster members manage the image files stored on this member.
type internalImageFilesHandler struct {
	service       image.ImageIncusService
	sourceService image.IncusImageSourceService
	warnings      memberRefreshWarnings
	background    *task.Detached
}

func registerInternalImageFilesHandler(router Router, authorizer *authz.Authorizer, service image.ImageIncusService, sourceService image.IncusImageSourceService, warnings memberRefreshWarnings, background *task.Detached) {
	handler := &internalImageFilesHandler{
		service:       service,
		sourceService: sourceService,
		background:    background,
		warnings:      warnings,
	}

	// Download any missing files of an image from an image source and delete the files it no longer needs, in the background.
	router.HandleFunc("POST /{name}/:refresh", response.With(handler.syncPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
}

func (h *internalImageFilesHandler) syncPost(r *http.Request) response.Response {
	sourceName := r.URL.Query().Get("source")
	if sourceName == "" {
		return response.SmartError(domain.NewValidationErrf(`Query parameter "source" is required`))
	}

	var img image.IncusImage
	err := json.NewDecoder(r.Body).Decode(&img)
	if err != nil {
		return response.BadRequest(err)
	}

	source, err := h.sourceService.GetByName(r.Context(), sourceName)
	if err != nil {
		return response.SmartError(err)
	}

	// The synchronization outlives the request and ends with the shutdown, the next refresh of the leader picks up any failure.
	started := h.background.GoDetached(r.Context(), func(ctx context.Context) {
		err := h.service.SyncLocalImage(ctx, *source, img)

		// The running synchronization reports its own result.
		if errors.Is(err, image.ErrSyncRunning) {
			return
		}

		// Images of different sources can have the same name.
		h.warnings.report(ctx, "image", source.Name+":"+img.Name, err)
	})
	if !started {
		return response.SmartError(errShuttingDown)
	}

	return response.EmptySyncResponse
}

package api

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"

	"github.com/google/uuid"
	"github.com/lxc/incus-os/incus-osd/api/images"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/response"
	"github.com/FuturFusion/operations-center/shared/api"
)

type updateHandler struct {
	service       provisioning.UpdateService
	forward       forwarder
	leaderContext func(ctx context.Context) (context.Context, context.CancelFunc, bool)
}

func registerUpdateHandler(router Router, authorizer *authz.Authorizer, service provisioning.UpdateService, forward forwarder, leaderContext func(ctx context.Context) (context.Context, context.CancelFunc, bool)) {
	handler := &updateHandler{
		service:       service,
		forward:       forward,
		leaderContext: leaderContext,
	}

	// no authentication required for all GET routes
	router.HandleFunc("GET /{$}", response.With(handler.updatesGet))
	router.HandleFunc("GET /{uuid}", response.With(handler.updateGet))
	router.HandleFunc("GET /{uuid}/archive", response.With(handler.updateArchiveGet))
	router.HandleFunc("GET /{uuid}/changelog", response.With(handler.updateChangelogGet))
	router.HandleFunc("GET /{uuid}/files", response.With(handler.updateFilesGet))
	router.HandleFunc("GET /{uuid}/files/{filename...}", response.With(handler.updateFileGet))

	// authentication and authorization required to upload updates.
	router.HandleFunc("POST /{$}", response.With(handler.updatesPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanCreate)))
	router.HandleFunc("DELETE /{$}", response.With(handler.updatesDelete, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanDelete)))
	router.HandleFunc("POST /:refresh", response.With(handler.updatesRefreshPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanCreate)))
	router.HandleFunc("POST /:download", response.With(handler.updatesDownloadPost, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanCreate)))
	router.HandleFunc("PUT /{uuid}", response.With(handler.updatePut, assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanEdit)))
}

// swagger:operation GET /1.0/provisioning/updates updates updates_get
//
//	Get the updates
//
//	Returns a list of updates (URLs) sorted by version.
//	Versions are date strings of the form yyyymmddHHMM, most recent date first.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: query
//	    name: channel
//	    description: Upstream channel to filter for. This is the channel of the update source, not a channel of Operations Center.
//	    type: string
//	    x-example: stable
//	  - in: query
//	    name: update_channel
//	    description: Update channel of Operations Center to filter for.
//	    type: string
//	    x-example: stable
//	  - in: query
//	    name: origin
//	    description: Origin to filter for.
//	    type: string
//	    x-example: images.linuxcontainers.org
//	  - in: query
//	    name: status
//	    description: Status to filter for.
//	    type: string
//	    enum: [unknown, pending, ready]
//	    x-example: ready
//	responses:
//	  "200":
//	    $ref: "#/responses/URLsResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "500":
//	    $ref: "#/responses/InternalServerError"

// swagger:operation GET /1.0/provisioning/updates?recursion=1 updates updates_get_recursion
//
//	Get the updates
//
//	Returns a list of updates sorted by version.
//	Versions are date strings of the form yyyymmddHHMM, most recent date first.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: query
//	    name: channel
//	    description: Upstream channel to filter for. This is the channel of the update source, not a channel of Operations Center.
//	    type: string
//	    x-example: stable
//	  - in: query
//	    name: update_channel
//	    description: Update channel of Operations Center to filter for.
//	    type: string
//	    x-example: stable
//	  - in: query
//	    name: origin
//	    description: Origin to filter for.
//	    type: string
//	    x-example: images.linuxcontainers.org
//	  - in: query
//	    name: status
//	    description: Status to filter for.
//	    type: string
//	    enum: [unknown, pending, ready]
//	    x-example: ready
//	responses:
//	  "200":
//	    $ref: "#/responses/UpdatesResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (u *updateHandler) updatesGet(r *http.Request) response.Response {
	apiFilter, err := api.UpdateFilterFromURLValues(r.URL.Query())
	if err != nil {
		return response.SmartError(err)
	}

	filter := provisioning.UpdateFilter{
		UpstreamChannel: apiFilter.UpstreamChannel,
		Channel:         apiFilter.Channel,
		Origin:          apiFilter.Origin,
		Status:          apiFilter.Status,
	}

	if isRecursionRequest(r) {
		updates, err := u.service.GetAllWithFilter(r.Context(), filter)
		if err != nil {
			return response.SmartError(err)
		}

		result := make([]api.Update, 0, len(updates))
		for _, update := range updates {
			result = append(result, api.Update{
				UpdatePut: api.UpdatePut{
					Channels: update.Channels,
				},
				UUID:             update.UUID,
				Version:          update.Version,
				PublishedAt:      update.PublishedAt,
				Severity:         update.Severity,
				Origin:           update.Origin,
				URL:              update.URL,
				UpstreamChannels: update.UpstreamChannels,
				Status:           update.Status,
			})
		}

		sort.Slice(result, func(i, j int) bool {
			// Versions are date strings of the form yyyymmddHHMM,
			// so they are save to be just sorted alphabetically.
			// Reverse order, since the highest date is the most recent one, which
			// should come first.
			return result[i].Version > result[j].Version
		})

		return response.SyncResponse(true, result)
	}

	updateIDs, err := u.service.GetAllUUIDsWithFilter(r.Context(), filter)
	if err != nil {
		return response.SmartError(err)
	}

	result := make([]string, 0, len(updateIDs))
	for _, id := range updateIDs {
		result = append(result, fmt.Sprintf("/%s/provisioning/updates/%s", api.APIVersion, id))
	}

	return response.SyncResponse(true, result)
}

// swagger:operation POST /1.0/provisioning/updates updates updates_post
//
//	Add an update
//
//	Creates a new update from an update archive. The request body is a tar
//	archive with one update. Use this to provide updates without internet
//	access.
//
//	---
//	consumes:
//	  - application/octet-stream
//	produces:
//	  - application/json
//	responses:
//	  "201":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (u *updateHandler) updatesPost(r *http.Request) response.Response {
	defer r.Body.Close()

	tr := tar.NewReader(r.Body)

	id, err := u.service.CreateFromArchive(r.Context(), tr)
	if err != nil {
		return response.SmartError(err)
	}

	return response.SyncResponseLocation(true, nil, "/"+api.APIVersion+"/provisioning/updates/"+id.String())
}

// swagger:operation DELETE /1.0/provisioning/updates updates updates_delete
//
//	Remove updates
//
//	Remove updates and their files to free up disk space.
//
//	By default, the cleanup keeps protected updates. An update is protected if
//	a server uses its version or if it was uploaded. A server uses the versions
//	of its operating system and its applications. It also uses the operating
//	system version that is staged for the next reboot.
//
//	The cleanup also keeps updates that are pending for at most 24 hours,
//	because their download might still be in progress.
//
//	With `force=true`, the cleanup removes all updates, including the protected
//	and pending ones. Use it only if the disk is full and the default cleanup
//	fails.
//
//	---
//	parameters:
//	  - in: query
//	    name: force
//	    description: If `true`, remove all updates, including the protected and pending ones. The default `false` keeps them.
//	    type: boolean
//	    x-example: true
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (u *updateHandler) updatesDelete(r *http.Request) response.Response {
	var force bool

	if r.FormValue("force") != "" {
		var err error
		force, err = strconv.ParseBool(r.FormValue("force"))
		if err != nil {
			return response.BadRequest(err)
		}
	}

	cleanup := u.service.Cleanup
	if force {
		cleanup = u.service.CleanupAll
	}

	err := cleanup(r.Context())
	if err != nil {
		return response.SmartError(err)
	}

	return response.EmptySyncResponse
}

// swagger:operation POST /1.0/provisioning/updates/:refresh updates updates_refresh_post
//
//	Trigger a refresh of the updates
//
//	Refresh the updates provided by Operations Center.
//
//	With `wait=true`, the response is sent after the refresh has completed.
//	The status code is 200.
//
//	Without `wait`, the refresh runs in the background.
//	The status code is 202.
//
//	If no update source is configured, the request fails.
//	The status code is 400.
//
//	---
//	parameters:
//	  - in: query
//	    name: wait
//	    description: If set, refresh operation is executed synchronously and waited for the result.
//	    type: boolean
//	    x-example: true
//	produces:
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "202":
//	    $ref: "#/responses/AsyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (u *updateHandler) updatesRefreshPost(r *http.Request) response.Response {
	var wait bool

	if r.FormValue("wait") != "" {
		var err error
		wait, err = strconv.ParseBool(r.FormValue("wait"))
		if err != nil {
			return response.SmartError(err)
		}
	}

	// Check before the refresh starts. A background refresh can not report errors to the user.
	if config.GetUpdates().Source == "" {
		return response.SmartError(provisioning.ErrUpdateSourceNotConfigured)
	}

	// The refresh ends with the leadership term of this member, also on shutdown.
	ctx, done, ok := u.leaderContext(r.Context())
	if !ok {
		return response.SmartError(domain.NewErrorf(domain.ErrUnavailable, "", "This member is not the cluster leader"))
	}

	if wait {
		defer done()

		// The refresh also ends when the client goes away.
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()

		stop := context.AfterFunc(r.Context(), cancel)
		defer stop()

		err := u.service.Refresh(ctx)

		// Refresh skips unreachable members. So it can return without error after the term ended.
		// The leadership change did not cause other errors. Report them as they are.
		if ctx.Err() != nil && r.Context().Err() == nil && (err == nil || errors.Is(err, context.Canceled)) {
			return response.SmartError(domain.NewErrorf(domain.ErrUnavailable, "", "The refresh was interrupted by a leadership change").
				WithHintf("Retry the request.").
				WithCause(err))
		}

		if err != nil {
			return response.SmartError(err)
		}

		return response.EmptySyncResponse
	}

	go func() {
		defer done()

		err := u.service.Refresh(ctx)
		switch {
		case errors.Is(err, provisioning.ErrUpdateSourceNotConfigured):
			// The update source has been removed after the check above.
			slog.InfoContext(ctx, "Refresh updates completed without download, no update source configured")

		case err != nil:
			slog.ErrorContext(ctx, "Refresh updates failed", logger.Err(err))

		default:
			slog.InfoContext(ctx, "Refresh updates completed")
		}
	}()

	// TODO: We do not yet have proper operations as in Incus, but returning a
	// SyncResponse also feels wrong.
	return response.ManualResponse(func(w http.ResponseWriter) error {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)

		body := api.ResponseRaw{
			Type:   api.AsyncResponse,
			Status: "Started",
		}

		return json.NewEncoder(w).Encode(body)
	})
}

// swagger:operation GET /1.0/provisioning/updates/{uuid} updates update_get
//
//	Get the update
//
//	Gets a specific update.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: uuid
//	    description: UUID of the update
//	    type: string
//	    format: uuid
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/UpdateResponse"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (u *updateHandler) updateGet(r *http.Request) response.Response {
	UUIDString := r.PathValue("uuid")

	UUID, err := uuid.Parse(UUIDString)
	if err != nil {
		return response.BadRequest(err)
	}

	update, err := u.service.GetByUUID(r.Context(), UUID)
	if err != nil {
		return response.SmartError(err)
	}

	return response.SyncResponseETag(
		true,
		api.Update{
			UpdatePut: api.UpdatePut{
				Channels: update.Channels,
			},
			UUID:             update.UUID,
			Version:          update.Version,
			PublishedAt:      update.PublishedAt,
			Severity:         update.Severity,
			Origin:           update.Origin,
			URL:              update.URL,
			UpstreamChannels: update.UpstreamChannels,
			Status:           update.Status,
		},
		update,
	)
}

// swagger:operation PUT /1.0/provisioning/updates/{uuid} updates update_put
//
//	Update an update
//
//	Updates the definition of an update.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: uuid
//	    description: UUID of the update
//	    type: string
//	    format: uuid
//	    required: true
//	  - in: body
//	    name: update
//	    description: Update definition
//	    required: true
//	    schema:
//	      $ref: "#/definitions/UpdatePut"
//	responses:
//	  "200":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "412":
//	    $ref: "#/responses/PreconditionFailed"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (u *updateHandler) updatePut(r *http.Request) response.Response {
	UUIDString := r.PathValue("uuid")

	UUID, err := uuid.Parse(UUIDString)
	if err != nil {
		return response.BadRequest(err)
	}

	var update api.UpdatePut

	err = json.NewDecoder(r.Body).Decode(&update)
	if err != nil {
		return response.BadRequest(err)
	}

	err = transaction.Do(r.Context(), func(ctx context.Context) error {
		currentUpdate, err := u.service.GetByUUID(ctx, UUID)
		if err != nil {
			return fmt.Errorf("Failed to get update %q: %w", UUID.String(), err)
		}

		// Validate ETag
		err = response.EtagCheck(r, currentUpdate)
		if err != nil {
			return err
		}

		currentUpdate.Channels = update.Channels

		err = u.service.Update(ctx, *currentUpdate)
		if err != nil {
			return fmt.Errorf("Failed updating update %q: %w", UUID.String(), err)
		}

		return nil
	})
	if err != nil {
		return response.SmartError(err)
	}

	return response.EmptySyncResponse
}

// swagger:operation GET /1.0/provisioning/updates/{uuid}/changelog updates update_changelog_get
//
//	Get the update changelog
//
//	Gets the changelog for a specific update.
//
//	---
//	parameters:
//	  - in: path
//	    name: uuid
//	    description: UUID of the update
//	    type: string
//	    format: uuid
//	    required: true
//	  - in: query
//	    name: architecture
//	    description: |-
//	      Architecture the changelog is generated for. Defaults to `x86_64`.
//	    type: string
//	    enum: [x86_64, aarch64]
//	    x-example: aarch64
//	  - in: query
//	    name: channel
//	    description: |-
//	      Channel the changelog should be generated for. Defaults to `stable`.
//	    type: string
//	    x-example: stable
//	  - in: query
//	    name: upstream
//	    type: boolean
//	    description: |-
//	      If true, `channel` names an upstream channel. Otherwise it names a
//	      channel of Operations Center. Defaults to false.
//	produces:
//	  - text/plain
//	  - application/json
//	responses:
//	  "200":
//	    $ref: "#/responses/UpdateChangelogResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (u *updateHandler) updateChangelogGet(r *http.Request) response.Response {
	UUIDString := r.PathValue("uuid")
	UUID, err := uuid.Parse(UUIDString)
	if err != nil {
		return response.BadRequest(err)
	}

	channelName := r.URL.Query().Get("channel")
	if channelName == "" {
		channelName = "stable"
	}

	upstream := false
	upstreamParam := r.URL.Query().Get("upstream")
	if upstreamParam != "" {
		upstream, err = strconv.ParseBool(upstreamParam)
		if err != nil {
			return response.BadRequest(fmt.Errorf("Value %q for upstream is not valid", upstreamParam))
		}
	}

	architecture, err := changelogArchitecture(r)
	if err != nil {
		return response.BadRequest(err)
	}

	changelog, err := u.service.GetChangelogByChannel(r.Context(), UUID, channelName, upstream, architecture)
	if err != nil {
		return response.SmartError(err)
	}

	return response.SyncResponse(
		true,
		changelog,
	)
}

// changelogArchitecture returns the requested architecture of a changelog.
func changelogArchitecture(r *http.Request) (images.UpdateFileArchitecture, error) {
	architecture := images.UpdateFileArchitecture(r.URL.Query().Get("architecture"))
	if architecture == images.UpdateFileArchitectureUndefined {
		return images.UpdateFileArchitecture64BitX86, nil
	}

	_, ok := images.UpdateFileArchitectures[architecture]
	if !ok {
		return "", fmt.Errorf("Architecture %q is not valid", architecture)
	}

	return architecture, nil
}

// swagger:operation GET /1.0/provisioning/updates/{uuid}/files updates updates_files_get
//
//	Get the update files
//
//	Returns a list of update files.
//
//	---
//	produces:
//	  - application/json
//	parameters:
//	  - in: path
//	    name: uuid
//	    description: UUID of the update
//	    type: string
//	    format: uuid
//	    required: true
//	responses:
//	  "200":
//	    $ref: "#/responses/UpdateFilesResponse"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (u *updateHandler) updateFilesGet(r *http.Request) response.Response {
	UUIDString := r.PathValue("uuid")

	UUID, err := uuid.Parse(UUIDString)
	if err != nil {
		return response.BadRequest(err)
	}

	updateFiles, err := u.service.GetUpdateAllFiles(r.Context(), UUID)
	if err != nil {
		return response.SmartError(err)
	}

	result := make([]api.UpdateFile, 0, len(updateFiles))
	for _, updateFile := range updateFiles {
		result = append(result, api.UpdateFile{
			Filename:     updateFile.Filename,
			Size:         updateFile.Size,
			Sha256:       updateFile.Sha256,
			Component:    updateFile.Component,
			Type:         updateFile.Type,
			Architecture: updateFile.Architecture,
		})
	}

	return response.SyncResponse(true, result)
}

// swagger:operation GET /1.0/provisioning/updates/{uuid}/files/{filename} updates update_file_get
//
//	Get the update file
//
//	Gets a specific update file.
//
//	---
//	produces:
//	  - application/octet-stream
//	parameters:
//	  - in: path
//	    name: uuid
//	    description: UUID of the update
//	    type: string
//	    format: uuid
//	    required: true
//	  - in: path
//	    name: filename
//	    description: Name of the file
//	    type: string
//	    required: true
//	responses:
//	  "200":
//	    description: Raw file data
//	    schema:
//	      type: file
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (u *updateHandler) updateFileGet(r *http.Request) response.Response {
	UUIDString := r.PathValue("uuid")
	filename := r.PathValue("filename")

	UUID, err := uuid.Parse(UUIDString)
	if err != nil {
		return response.BadRequest(err)
	}

	update, err := u.service.GetByUUID(r.Context(), UUID)
	if err != nil {
		return response.SmartError(err)
	}

	// The file target of the update serves its files.
	resp := u.forward.toMember(r, update.MemberID)
	if resp != nil {
		return resp
	}

	rc, fileSize, err := u.service.GetUpdateFileByFilename(r.Context(), UUID, filename)
	if err != nil {
		return response.SmartError(err)
	}

	return response.ReadCloserResponse(r, rc, false, filename, fileSize, nil)
}

// swagger:operation GET /1.0/provisioning/updates/{uuid}/archive updates update_archive_get
//
//	Get the update archive
//
//	Gets the update as tar archive. The archive contains the signed manifest
//	and all files of the update. Use the archive to add the update to another
//	Operations Center with POST /1.0/provisioning/updates.
//
//	---
//	produces:
//	  - application/octet-stream
//	parameters:
//	  - in: path
//	    name: uuid
//	    description: UUID of the update
//	    type: string
//	    format: uuid
//	    required: true
//	responses:
//	  "200":
//	    description: Tar archive of the update
//	    schema:
//	      type: file
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (u *updateHandler) updateArchiveGet(r *http.Request) response.Response {
	UUID, err := uuid.Parse(r.PathValue("uuid"))
	if err != nil {
		return response.BadRequest(err)
	}

	update, err := u.service.GetByUUID(r.Context(), UUID)
	if err != nil {
		return response.SmartError(err)
	}

	// The member storing the files of the update builds the archive.
	resp := u.forward.toMember(r, update.MemberID)
	if resp != nil {
		return resp
	}

	rc, size, err := u.service.GetArchive(r.Context(), UUID)
	if err != nil {
		return response.SmartError(err)
	}

	return response.ReadCloserResponse(r, rc, false, UUID.String()+".tar", size, nil)
}

// swagger:operation POST /1.0/provisioning/updates/:download updates updates_download_post
//
//	Download an update
//
//	Downloads the update with the given version from the update source. The
//	update source might provide versions that are no longer listed in its
//	index. The request completes after the download is complete.
//
//	The update is assigned to the given channels, or to the default channel.
//	A refresh removes updates that are neither in use by a server nor among
//	the most recent updates of a channel.
//
//	The filter_expression does not apply to this download. The
//	file_filter_expression still applies and selects the architectures.
//
//	---
//	consumes:
//	  - application/json
//	produces:
//	  - application/json
//	parameters:
//	  - in: body
//	    name: update
//	    description: Update to download
//	    required: true
//	    schema:
//	      $ref: "#/definitions/UpdateDownloadPost"
//	responses:
//	  "201":
//	    $ref: "#/responses/EmptySyncResponse"
//	  "400":
//	    $ref: "#/responses/BadRequest"
//	  "403":
//	    $ref: "#/responses/Forbidden"
//	  "404":
//	    $ref: "#/responses/NotFound"
//	  "500":
//	    $ref: "#/responses/InternalServerError"
func (u *updateHandler) updatesDownloadPost(r *http.Request) response.Response {
	var request api.UpdateDownloadPost

	err := json.NewDecoder(r.Body).Decode(&request)
	if err != nil {
		return response.BadRequest(err)
	}

	// The download ends with the leadership term of this member, also on shutdown.
	ctx, done, ok := u.leaderContext(r.Context())
	if !ok {
		return response.SmartError(domain.NewErrorf(domain.ErrUnavailable, "", "This member is not the cluster leader"))
	}

	defer done()

	// The download also ends when the client goes away.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	stop := context.AfterFunc(r.Context(), cancel)
	defer stop()

	id, err := u.service.Download(ctx, request.Version, request.Channels)
	if err != nil {
		return response.SmartError(err)
	}

	return response.SyncResponseLocation(true, nil, "/"+api.APIVersion+"/provisioning/updates/"+id.String())
}

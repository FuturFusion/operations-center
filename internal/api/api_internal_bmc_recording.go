package api

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/internal/util/response"
	"github.com/FuturFusion/operations-center/shared/api"
)

type internalBMCRecordingHandler struct {
	service provisioning.ServerService
	forward forwarder
}

func registerInternalBMCRecordingHandler(router Router, authorizer *authz.Authorizer, service provisioning.ServerService, forward forwarder) {
	handler := &internalBMCRecordingHandler{
		service: service,
		forward: forward,
	}

	canAdmin := assertPermission(authorizer, authz.ObjectTypeServer, authz.EntitlementCanAdmin)

	router.HandleFunc("GET /bmc-recordings/{server}", response.With(handler.recordingsGet, canAdmin))
	router.HandleFunc("GET /bmc-recordings/{server}/{id}", response.With(handler.recordingGet, canAdmin, handler.onMember))
	router.HandleFunc("DELETE /bmc-recordings/{server}/{id}", response.With(handler.recordingDelete, canAdmin, handler.onMember))
	router.HandleFunc("GET /bmc-recordings/{server}/{id}/{filename}", response.With(handler.recordingFileGet, canAdmin, handler.onMember))
}

// onMember forwards the request to the member that stores the recording. The
// database does not know this member, so all members are asked.
func (h *internalBMCRecordingHandler) onMember(next response.HandlerFunc) response.HandlerFunc {
	return func(r *http.Request) response.Response {
		if !h.forward.clustered() || h.forward.forwarded(r) {
			return next(r)
		}

		name := r.PathValue("server")
		id := r.PathValue("id")

		memberID, err := h.service.GetBMCRecordingMemberID(r.Context(), name, id)
		if err != nil {
			return response.SmartError(fmt.Errorf("Failed to find BMC recording %q of server %q: %w", id, name, err))
		}

		resp := h.forward.toMember(r, memberID)
		if resp != nil {
			return resp
		}

		return next(r)
	}
}

func (h *internalBMCRecordingHandler) recordingsGet(r *http.Request) response.Response {
	name := r.PathValue("server")

	local, err := parseBoolQuery(r, "local")
	if err != nil {
		return response.BadRequest(err)
	}

	// The other members ask for the local recordings only. Otherwise, the
	// members would ask each other without end.
	if local {
		manifests, err := h.service.GetBMCRecordings(r.Context(), name)
		if err != nil {
			return response.SmartError(fmt.Errorf("Failed to get BMC recordings of server %q: %w", name, err))
		}

		return response.SyncResponse(true, api.BMCRecordings{Recordings: manifests, UnavailableMembers: []string{}})
	}

	recordings, err := h.service.GetBMCRecordingsFromAllMembers(r.Context(), name)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to get BMC recordings of server %q: %w", name, err))
	}

	return response.SyncResponse(true, recordings)
}

// parseBoolQuery returns the value of a boolean query parameter, false if it is not set.
func parseBoolQuery(r *http.Request, name string) (bool, error) {
	value := r.FormValue(name)
	if value == "" {
		return false, nil
	}

	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("Invalid value %q for query parameter %q: %w", value, name, err)
	}

	return parsed, nil
}

func (h *internalBMCRecordingHandler) recordingGet(r *http.Request) response.Response {
	name := r.PathValue("server")
	id := r.PathValue("id")

	archive := r.FormValue("archive")
	if archive != "" {
		if archive != "zip" {
			return response.BadRequest(fmt.Errorf("Archive type %q not supported", archive))
		}

		anonymize, err := parseBoolQuery(r, "anonymize")
		if err != nil {
			return response.BadRequest(err)
		}

		getArchive := h.service.GetBMCRecordingArchive
		filenameServer := name
		if anonymize {
			getArchive = h.service.GetAnonymizedBMCRecordingArchive
			// The filename matches the server name in the anonymized manifest.
			filenameServer = provisioning.BMCRecordingServerPlaceholder
		}

		rc, size, err := getArchive(r.Context(), name, id)
		if err != nil {
			return response.SmartError(fmt.Errorf("Failed to get archive of BMC recording %q of server %q: %w", id, name, err))
		}

		headers := map[string]string{
			"Content-Type": "application/zip",
		}

		// The zip is compressed already.
		return response.ReadCloserResponse(r, rc, false, fmt.Sprintf("%s-%s.zip", filenameServer, id), size, headers)
	}

	manifest, err := h.service.GetBMCRecording(r.Context(), name, id)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to get BMC recording %q of server %q: %w", id, name, err))
	}

	return response.SyncResponse(true, manifest)
}

func (h *internalBMCRecordingHandler) recordingFileGet(r *http.Request) response.Response {
	name := r.PathValue("server")
	id := r.PathValue("id")
	filename := r.PathValue("filename")

	rc, size, err := h.service.GetBMCRecordingFile(r.Context(), name, id, filename)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to get file %q of BMC recording %q of server %q: %w", filename, id, name, err))
	}

	// ReadCloserResponse replaces a plain "application/json" as its default.
	contentType := "application/json; charset=utf-8"
	if strings.HasSuffix(filename, ".jsonl") {
		contentType = "application/x-ndjson"
	}

	headers := map[string]string{
		"Content-Type": contentType,
	}

	return response.ReadCloserResponse(r, rc, true, filename, int(size), headers)
}

func (h *internalBMCRecordingHandler) recordingDelete(r *http.Request) response.Response {
	name := r.PathValue("server")
	id := r.PathValue("id")

	err := h.service.DeleteBMCRecording(r.Context(), name, id)
	if err != nil {
		return response.SmartError(fmt.Errorf("Failed to delete BMC recording %q of server %q: %w", id, name, err))
	}

	return response.EmptySyncResponse
}

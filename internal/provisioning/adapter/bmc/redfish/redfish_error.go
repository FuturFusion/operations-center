package redfish

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/stmcginnis/gofish/schemas"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/shared/api"
)

// redfishError renders the extended error information of a Redfish error
// response in a human readable form.
type redfishError struct {
	message    string
	statusCode int
	err        error
}

func (e redfishError) Error() string {
	return e.message
}

// Unwrap exposes the original error and, for a request the BMC turned down,
// the status the API answers with.
func (e redfishError) Unwrap() []error {
	if isClientError(e.statusCode) {
		return []error{e.err, api.StatusErrorf(http.StatusBadRequest, "%s", e.message)}
	}

	return []error{e.err}
}

// ErrorWrapper returns an error wrapper, which classifies the errors, that are
// answered by issuing the request again rather than by giving up on it: a BMC,
// that turned the request down because the server is not settled yet, and the
// errors worth retrying, which is everything domain.RetryableWrapper covers,
// plus a BMC answering a request with a server side error, asking to slow down
// or turning a write down over a stale ETag.
func ErrorWrapper() func(error) error {
	wrapDomainError := domain.RetryableWrapper()

	return func(err error) error {
		if err == nil {
			return nil
		}

		classified := err

		collected := collectionErrorFrom(err, nil)
		if collected != nil {
			classified = collected
		}

		if isNotSettledRedfishError(classified) {
			return domain.NewNotSettledErr(err)
		}

		if isRetryableRedfishError(classified) {
			return domain.NewRetryableErr(err)
		}

		if domain.IsRetryableError(wrapDomainError(classified)) {
			return domain.NewRetryableErr(err)
		}

		return err
	}
}

func isRetryableRedfishError(err error) bool {
	var collectionErr collectionError
	if errors.As(err, &collectionErr) {
		return slices.ContainsFunc(collectionErr.failures, isRetryableRedfishError)
	}

	var redfishErr *schemas.Error

	return errors.As(err, &redfishErr) && isRetryableStatus(redfishErr.HTTPReturnedStatusCode)
}

// isNotSettledRedfishError reports whether the BMC turned the request down
// because the server is not in a state to accept it yet, e.g. because it is
// running through its power on self test. It is a request issued too early,
// which the server accepts once it has settled.
func isNotSettledRedfishError(err error) bool {
	var collectionErr collectionError
	if errors.As(err, &collectionErr) {
		return slices.ContainsFunc(collectionErr.failures, isNotSettledRedfishError)
	}

	return redfishErrorHasMessageID(err, "UnableToModifyDuringSystemPOST", "ResourceInStandby")
}

// isRetryableStatus reports, whether issuing the request again can get it
// done.
func isRetryableStatus(statusCode int) bool {
	switch statusCode {
	case http.StatusTooManyRequests, http.StatusPreconditionFailed:
		return true
	}

	return statusCode >= http.StatusInternalServerError
}

type collectionError struct {
	failures []error
}

func (e collectionError) Error() string {
	messages := make([]string, 0, len(e.failures))

	for _, failure := range e.failures {
		messages = append(messages, failure.Error())
	}

	return strings.Join(messages, "; ")
}

func (e collectionError) Unwrap() []error {
	return e.failures
}

func collectionErrorFrom(err error, registry *messageRegistry) error {
	var gofishErr *schemas.CollectionError
	if !errors.As(err, &gofishErr) {
		return nil
	}

	links := slices.Sorted(maps.Keys(gofishErr.Failures))

	failures := make([]error, 0, len(links))
	for _, link := range links {
		failures = append(failures, fmt.Errorf("%s: %w", link, wrapRedfishErrorWithRegistry(gofishErr.Failures[link], registry)))
	}

	return collectionError{
		failures: failures,
	}
}

// wrapRedfishError renders the Redfish error response carried by err, if there
// is one. Errors without a Redfish error response are returned unchanged.
func wrapRedfishError(err error) error {
	return wrapRedfishErrorWithRegistry(err, nil)
}

// wrapRedfishErrorWithRegistry renders the Redfish error response carried by
// err, expanding messages the BMC reported by their registry ID alone.
func wrapRedfishErrorWithRegistry(err error, registry *messageRegistry) error {
	var wrapped redfishError
	if errors.As(err, &wrapped) {
		return err
	}

	var wrappedCollection collectionError
	if errors.As(err, &wrappedCollection) {
		return err
	}

	collected := collectionErrorFrom(err, registry)
	if collected != nil {
		return collected
	}

	var redfishErr *schemas.Error
	if !errors.As(err, &redfishErr) {
		return err
	}

	return redfishError{
		message:    formatRedfishError(redfishErr, registry),
		statusCode: redfishErr.HTTPReturnedStatusCode,
		err:        err,
	}
}

// redfishRequestError renders the Redfish error response carried by err and
// prefixes it with the request which triggered it.
func redfishRequestError(err error, registry *messageRegistry, method string, uri string, payload any) error {
	if err == nil {
		return nil
	}

	request := method + " " + uri

	body, marshalErr := json.Marshal(payload)
	if marshalErr == nil && payload != nil {
		request += " " + string(body)
	}

	wrapped := fmt.Errorf("%s: %w", request, wrapRedfishErrorWithRegistry(err, registry))

	image := imageOf(body)
	if image == "" {
		return wrapped
	}

	return withoutImageError{
		err:      wrapped,
		replacer: imageReplacer(image),
	}
}

// withoutImageError leaves the image out of the error text. The image URL of
// the installation media contains the token. The BMC can repeat it in its
// answer, and the error ends up in the warnings and in the deployment status.
type withoutImageError struct {
	err      error
	replacer *strings.Replacer
}

func (e withoutImageError) Error() string {
	return e.replacer.Replace(e.err.Error())
}

func (e withoutImageError) Unwrap() error {
	return e.err
}

func imageOf(body []byte) string {
	var fields struct {
		Image string
	}

	err := json.Unmarshal(body, &fields)
	if err != nil {
		return ""
	}

	return fields.Image
}

// imageReplacer also covers the image as JSON encodes it, since json.Marshal
// escapes characters like "&".
func imageReplacer(image string) *strings.Replacer {
	oldnew := []string{image, api.Redacted}

	encoded, err := json.Marshal(image)
	if err == nil {
		escaped := strings.Trim(string(encoded), `"`)
		if escaped != image {
			oldnew = append(oldnew, escaped, api.Redacted)
		}
	}

	return strings.NewReplacer(oldnew...)
}

// formatRedfishError renders a Redfish error response, preferring the extended
// info entries, which carry the details, over the generic top level message. The
// registry is optional and only consulted for messages the BMC reported by their
// registry ID alone.
func formatRedfishError(redfishErr *schemas.Error, registry *messageRegistry) string {
	details := make([]string, 0, len(redfishErr.ExtendedInfos))

	for _, extendedInfo := range redfishErr.ExtendedInfos {
		detail := formatRedfishMessage(schemas.Message(extendedInfo), registry)
		if detail != "" {
			details = append(details, detail)
		}
	}

	// Not every BMC reports extended info. Fall back to the top level code and
	// message of the error response, which for responses not following the
	// Redfish error format at all holds the raw body.
	if len(details) == 0 {
		switch {
		case redfishErr.Code != "" && redfishErr.Message != "":
			details = append(details, redfishErr.Code+": "+redfishErr.Message)

		case redfishErr.Message != "":
			details = append(details, redfishErr.Message)

		default:
			details = append(details, "no error details reported")
		}
	}

	return fmt.Sprintf("BMC returned HTTP %d: %s", redfishErr.HTTPReturnedStatusCode, strings.Join(details, "; "))
}

// formatRedfishMessage renders a single message object of a Redfish error
// response. Only the message registry ID is guaranteed to be reported by a BMC,
// everything else is added if present or, for the message text and the
// resolution, looked up in the message registry of the BMC.
func formatRedfishMessage(message schemas.Message, registry *messageRegistry) string {
	if message.Message == "" && message.MessageID == "" {
		return ""
	}

	text := message.Message
	resolution := message.Resolution

	if text == "" {
		text, resolution = expandFromRegistry(message, registry)
	}

	switch {
	case text == "":
		// Neither the BMC nor its registry has anything to say about the
		// message, so the registry ID and its arguments are all there is to
		// report.
		text = message.MessageID
		if len(message.MessageArgs) > 0 {
			text += " [" + strings.Join(message.MessageArgs, ", ") + "]"
		}

	case message.MessageID != "":
		text = message.MessageID + ": " + text
	}

	severity := messageSeverity(message)
	if severity != "" {
		text += " (severity: " + severity + ")"
	}

	// RelatedProperties are RFC6901 JSON pointers into the request body, so
	// they name the exact properties the BMC took offense at.
	if len(message.RelatedProperties) > 0 {
		text += " (related properties: " + strings.Join(message.RelatedProperties, ", ") + ")"
	}

	if resolution != "" {
		text += " Resolution: " + resolution
	}

	return text
}

// messageSeverity returns how severe the BMC considers the message. Severity was
// superseded by MessageSeverity in Message v1.1.0, BMCs report either one or
// both.
func messageSeverity(message schemas.Message) string {
	if message.MessageSeverity != "" {
		return string(message.MessageSeverity)
	}

	return message.Severity //nolint:staticcheck // Reported by BMCs implementing Message before v1.1.0.
}

// expandFromRegistry looks the message up in the message registry of the BMC
// and fills its arguments in.
func expandFromRegistry(message schemas.Message, registry *messageRegistry) (text string, resolution string) {
	entry := registry.lookup(message.MessageID)
	if entry == nil {
		return "", message.Resolution
	}

	resolution = message.Resolution
	if resolution == "" {
		resolution = entry.Resolution
	}

	return expandMessageArgs(entry.Message, message.MessageArgs), resolution
}

func isParameterMissing(err error, parameter string) bool {
	return redfishErrorHasMessageID(err, "ActionParameterMissing", "PropertyMissing", "CreateFailedMissingReqProperties", "GeneralError") &&
		redfishErrorMentions(err, parameter)
}

func isHintRejected(err error, name string) bool {
	return redfishErrorHasMessageID(err,
		"ActionParameterUnknown", "ActionParameterNotSupported", "ActionParameterValueError",
		"ActionParameterValueFormatError", "ActionParameterValueNotInList", "ActionParameterValueTypeError",
		"PropertyUnknown", "PropertyNotWritable", "PropertyUnknownOrUnwritable",
		"PropertyValueNotInList", "PropertyValueNotSupported", "PropertyValueError",
		"PropertyValueTypeError", "PropertyValueOutOfRange", "PropertyValueConflict",
		"GeneralError") &&
		redfishErrorMentions(err, name)
}

func isPropertyRejected(err error, property string) bool {
	return redfishErrorHasMessageID(err, "PropertyUnknown", "PropertyNotWritable", "PropertyUnknownOrUnwritable") &&
		redfishErrorMentions(err, property)
}

// isApplyTimeRejected reports whether the BMC turned the request down because it
// does not know the settings apply time annotation, although it declared the
// apply time as supported on the resource.
func isApplyTimeRejected(err error) bool {
	return isPropertyRejected(err, "@Redfish.SettingsApplyTime") || isPropertyRejected(err, "ApplyTime")
}

func isValueRejected(err error, property string, value string) bool {
	return redfishErrorHasMessageID(err, "PropertyValueNotInList", "PropertyValueNotSupported", "PropertyValueTypeError", "PropertyValueError", "PropertyValueOutOfRange", "PropertyValueConflict", "PropertyNotWritable", "GeneralError") &&
		(redfishErrorMentions(err, property) || redfishErrorMentions(err, value))
}

func isTaskMonitorGone(err error) bool {
	var redfishErr *schemas.Error
	if !errors.As(err, &redfishErr) {
		return false
	}

	return redfishErr.HTTPReturnedStatusCode == http.StatusNotFound ||
		redfishErr.HTTPReturnedStatusCode == http.StatusGone
}

// isPreconditionFailed reports whether the BMC turned the request down because
// the ETag it carried is stale.
func isPreconditionFailed(err error) bool {
	var redfishErr *schemas.Error

	return errors.As(err, &redfishErr) && redfishErr.HTTPReturnedStatusCode == http.StatusPreconditionFailed
}

func isPreconditionRejected(err error) bool {
	var redfishErr *schemas.Error
	if !errors.As(err, &redfishErr) {
		return false
	}

	if redfishErr.HTTPReturnedStatusCode == http.StatusPreconditionFailed ||
		redfishErr.HTTPReturnedStatusCode == http.StatusPreconditionRequired {
		return true
	}

	if redfishErrorHasMessageID(err, "PreconditionFailed", "PreconditionRequired") {
		return true
	}

	// BMCs rejecting a header they do not understand answer with a plain client
	// error naming it.
	return redfishErrorHasMessageID(err, "HeaderMissing", "HeaderInvalid", "GeneralError") &&
		redfishErrorMentions(err, "If-Match")
}

// isRequestRejected reports whether the BMC turned the request down with a client
// error, which establishes it did not act on the request. A lost connection, a
// timeout, a server error or a response which could not even be read all leave
// open whether the BMC carried the request out.
func isRequestRejected(err error) bool {
	var redfishErr *schemas.Error
	if !errors.As(err, &redfishErr) {
		return false
	}

	return isClientError(redfishErr.HTTPReturnedStatusCode)
}

// isInvalidForSystemState reports whether the BMC turned the request down
// because the state the server is in does not allow it.
func isInvalidForSystemState(err error) bool {
	return isRequestRejected(err) && redfishErrorHasMessageID(err, "InvalidOperationForSystemState")
}

func isClientError(statusCode int) bool {
	return statusCode >= 400 && statusCode < 500
}

func redfishErrorHasMessageID(err error, ids ...string) bool {
	var redfishErr *schemas.Error
	if !errors.As(err, &redfishErr) {
		return false
	}

	messageIDs := make([]string, 0, len(redfishErr.ExtendedInfos)+1)
	messageIDs = append(messageIDs, redfishErr.Code)

	for _, extendedInfo := range redfishErr.ExtendedInfos {
		messageIDs = append(messageIDs, extendedInfo.MessageID)
	}

	for _, messageID := range messageIDs {
		_, id, found := lastCut(messageID, ".")
		if found && slices.Contains(ids, id) {
			return true
		}
	}

	return false
}

func redfishErrorMentions(err error, name string) bool {
	var redfishErr *schemas.Error
	if !errors.As(err, &redfishErr) {
		return false
	}

	if mentionsName(redfishErr.Message, name) {
		return true
	}

	for _, extendedInfo := range redfishErr.ExtendedInfos {
		if slices.Contains(extendedInfo.MessageArgs, name) || mentionsName(extendedInfo.Message, name) {
			return true
		}

		for _, relatedProperty := range extendedInfo.RelatedProperties {
			if strings.TrimPrefix(relatedProperty, "#") == "/"+name {
				return true
			}
		}
	}

	return false
}

// mentionsName reports whether text names the given property or parameter, rather
// than merely containing its name as part of a longer one, e.g. "MediaType" in
// "MediaTypes".
func mentionsName(text string, name string) bool {
	if name == "" {
		return false
	}

	for offset := 0; offset <= len(text)-len(name); {
		index := strings.Index(text[offset:], name)
		if index < 0 {
			return false
		}

		index += offset

		if !isNameByte(text, index-1) && !isNameByte(text, index+len(name)) {
			return true
		}

		offset = index + 1
	}

	return false
}

// isNameByte reports whether the byte at index is one a property or parameter name
// is made of. Out of bounds counts as a boundary.
func isNameByte(text string, index int) bool {
	if index < 0 || index >= len(text) {
		return false
	}

	c := text[index]

	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func lastCut(s string, sep string) (before string, after string, found bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}

	return s[:i], s[i+len(sep):], true
}

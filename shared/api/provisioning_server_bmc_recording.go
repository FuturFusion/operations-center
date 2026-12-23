package api

import (
	"fmt"
	"time"
)

// BMCRecordingFormatVersion is the version of the on disk recording format.
const BMCRecordingFormatVersion = 1

// BMCRecordingBodyEncodingBase64 marks a body in a BMC recording that is not
// valid UTF-8. Such a body is base64 encoded.
const BMCRecordingBodyEncodingBase64 = "base64"

// BMCRecordingStatus tells if a BMC recording holds every exchange of the deployment.
type BMCRecordingStatus string

const (
	// BMCRecordingStatusRecording is the status while the deployment is recorded
	// and until the recording is finalized.
	BMCRecordingStatusRecording BMCRecordingStatus = "recording"

	// BMCRecordingStatusComplete is the status of a recording that covers the
	// deployment up to its end. The deployment itself can have failed.
	BMCRecordingStatusComplete BMCRecordingStatus = "complete"

	// BMCRecordingStatusIncomplete is the status of a recording that misses
	// exchanges, or that is not known to be complete.
	BMCRecordingStatusIncomplete BMCRecordingStatus = "incomplete"
)

var bmcRecordingStatuses = map[BMCRecordingStatus]struct{}{
	BMCRecordingStatusRecording:  {},
	BMCRecordingStatusComplete:   {},
	BMCRecordingStatusIncomplete: {},
}

// MarshalText implements the encoding.TextMarshaler interface.
func (s BMCRecordingStatus) MarshalText() ([]byte, error) {
	return []byte(s), nil
}

// UnmarshalText implements the encoding.TextUnmarshaler interface.
func (s *BMCRecordingStatus) UnmarshalText(text []byte) error {
	_, ok := bmcRecordingStatuses[BMCRecordingStatus(text)]
	if !ok {
		return fmt.Errorf("%q is not a valid BMC recording status", string(text))
	}

	*s = BMCRecordingStatus(text)

	return nil
}

// BMCRecordings holds the BMC recordings of a server.
type BMCRecordings struct {
	// Recordings holds the manifests of the recordings, the newest first.
	Recordings []BMCRecordingManifest `json:"recordings" yaml:"recordings"`

	// UnavailableMembers holds the names of the cluster members that could not
	// be asked for their recordings.
	// Example: ["m2"]
	UnavailableMembers []string `json:"unavailable_members" yaml:"unavailable_members"`
}

// BMCRecordingExchange is one HTTP exchange between Operations Center and a BMC.
type BMCRecordingExchange struct {
	// Sequence is the position of the exchange within the recording. The
	// exchanges are in the order in which they were completed.
	// Example: 42
	Sequence int64 `json:"sequence" yaml:"sequence"`

	// Timestamp is the start of the attempt in RFC3339 format.
	// Example: 2026-10-27T08:15:00Z
	Timestamp time.Time `json:"timestamp" yaml:"timestamp"`

	// Duration of the attempt in nanoseconds. It ends when the caller has read
	// or closed the response body.
	// Example: 250000000
	Duration time.Duration `json:"duration" yaml:"duration"`

	// DeploymentState is the state of the deployment step that issued the request.
	// Example: apply-bios
	DeploymentState ServerDeploymentState `json:"deployment_state" yaml:"deployment_state"`

	// StepRetries is the retry count of the deployment step.
	// Example: 0
	StepRetries int `json:"step_retries" yaml:"step_retries"`

	// Attempt is the attempt within the retry transport. 0 is the first attempt.
	// Example: 0
	Attempt int `json:"attempt" yaml:"attempt"`

	// Method is the HTTP method of the request.
	// Example: PATCH
	Method string `json:"method" yaml:"method"`

	// URL is the full URL of the request.
	// Example: https://bmc.example.com/redfish/v1/Systems/1/Bios/Settings
	URL string `json:"url" yaml:"url"`

	// RequestHeaders holds the redacted headers of the request.
	// Example: {"Content-Type": ["application/json"]}
	RequestHeaders map[string][]string `json:"request_headers" yaml:"request_headers"`

	// RequestBody holds the body of the request, up to the size limit.
	// Example: {"Attributes": {"BootMode": "Uefi"}}
	RequestBody string `json:"request_body" yaml:"request_body"`

	// RequestBodyEncoding is empty for a UTF-8 body and "base64" for a body
	// that is not valid UTF-8.
	// Example: base64
	RequestBodyEncoding string `json:"request_body_encoding,omitempty" yaml:"request_body_encoding,omitempty"`

	// RequestSize is the size of the request body in bytes.
	// Example: 38
	RequestSize int64 `json:"request_size" yaml:"request_size"`

	// RequestTruncated is true if the request body exceeds the size limit or
	// could not be read to the end.
	// Example: false
	RequestTruncated bool `json:"request_truncated,omitempty" yaml:"request_truncated,omitempty"`

	// RequestError is set if reading the request body failed.
	// Example: unexpected EOF
	RequestError string `json:"request_error,omitempty" yaml:"request_error,omitempty"`

	// Status is the HTTP status code of the response.
	// Example: 200
	Status int `json:"status" yaml:"status"`

	// ResponseHeaders holds the redacted headers of the response.
	// Example: {"Content-Type": ["application/json"]}
	ResponseHeaders map[string][]string `json:"response_headers" yaml:"response_headers"`

	// ResponseBody holds the body of the response, up to the size limit.
	// Example: {"@odata.id": "/redfish/v1/Systems/1/Bios/Settings"}
	ResponseBody string `json:"response_body" yaml:"response_body"`

	// ResponseBodyEncoding is empty for a UTF-8 body and "base64" for a body
	// that is not valid UTF-8.
	// Example: base64
	ResponseBodyEncoding string `json:"response_body_encoding,omitempty" yaml:"response_body_encoding,omitempty"`

	// ResponseSize is the size of the response body in bytes. If the caller
	// closed the body before the end, it counts only the bytes that were read.
	// Example: 56
	ResponseSize int64 `json:"response_size" yaml:"response_size"`

	// ResponseTruncated is true if the response body exceeds the size limit,
	// the caller closed it before the end or reading it failed.
	// Example: false
	ResponseTruncated bool `json:"response_truncated,omitempty" yaml:"response_truncated,omitempty"`

	// ResponseError is set if reading the response body failed.
	// Example: unexpected EOF
	ResponseError string `json:"response_error,omitempty" yaml:"response_error,omitempty"`

	// TransportError is set if the round trip failed. The response fields stay
	// empty in this case.
	// Example: connection reset by peer
	TransportError string `json:"transport_error,omitempty" yaml:"transport_error,omitempty"`
}

// BMCRecordingManifest describes one recording.
type BMCRecordingManifest struct {
	// FormatVersion is the version of the recording format.
	// Example: 1
	FormatVersion int `json:"format_version" yaml:"format_version"`

	// Server is the name of the recorded server.
	// Example: server01
	Server string `json:"server" yaml:"server"`

	// RecordingID identifies the recording within the server.
	// Example: 20261027T081500Z
	RecordingID string `json:"recording_id" yaml:"recording_id"`

	// Member is the name of the cluster member that stores the recording. It is
	// empty if Operations Center is not clustered and in an anonymized archive.
	// Example: m1
	Member string `json:"member,omitempty" yaml:"member,omitempty"`

	// Status tells if the recording is complete.
	// Example: complete
	Status BMCRecordingStatus `json:"status" yaml:"status"`

	// IncompleteReason tells why the recording is incomplete.
	// Example: The cluster leader changed or restarted its background tasks
	IncompleteReason string `json:"incomplete_reason,omitempty" yaml:"incomplete_reason,omitempty"`

	// OperationsCenterVersion is the version of Operations Center that made
	// the recording.
	// Example: 0.4.0
	OperationsCenterVersion string `json:"operations_center_version" yaml:"operations_center_version"`

	// StartedAt is the start of the deployment in RFC3339 format.
	// Example: 2026-10-27T08:15:00Z
	StartedAt time.Time `json:"started_at" yaml:"started_at"`

	// FinishedAt is the end of the deployment in RFC3339 format. It is only set
	// for a complete recording.
	// Example: 2026-10-27T08:45:00Z
	FinishedAt time.Time `json:"finished_at,omitzero" yaml:"finished_at,omitempty"`

	// FinalState is the state the deployment has ended in. It is only set for a
	// complete recording.
	// Example: completed
	FinalState ServerDeploymentState `json:"final_state,omitempty" yaml:"final_state,omitempty"`

	// Request is the deployment request.
	Request ServerDeploymentPost `json:"request" yaml:"request"`

	// BMCData is the data of the BMC at the start of the recording.
	BMCData BMCData `json:"bmc_data" yaml:"bmc_data"`

	// BMCEndpoint is the endpoint of the BMC.
	// Example: https://bmc.example.com
	BMCEndpoint string `json:"bmc_endpoint" yaml:"bmc_endpoint"`

	// OperationsCenterAddress is the address of Operations Center at the start
	// of the recording.
	// Example: https://operations-center.example.com:7443
	OperationsCenterAddress string `json:"operations_center_address,omitempty" yaml:"operations_center_address,omitempty"`

	// MediaURLs holds the URLs of the media that are attached to the server.
	// Example: ["https://operations-center.example.com/media/seed.iso"]
	MediaURLs []string `json:"media_urls,omitempty" yaml:"media_urls,omitempty"`

	// History holds the states the deployment has gone through.
	History []ServerDeploymentStep `json:"history,omitempty" yaml:"history,omitempty"`

	// Exchanges is the number of recorded exchanges. It is set when the
	// recording is finalized.
	// Example: 1250
	Exchanges int64 `json:"exchanges" yaml:"exchanges"`

	// Bytes is the size of the recorded exchanges in bytes. It is set when the
	// recording is finalized.
	// Example: 18350080
	Bytes int64 `json:"bytes" yaml:"bytes"`

	// TruncatedExchanges is the number of exchanges with a truncated body. It
	// is set when the recording is finalized.
	// Example: 0
	TruncatedExchanges int64 `json:"truncated_exchanges" yaml:"truncated_exchanges"`
}

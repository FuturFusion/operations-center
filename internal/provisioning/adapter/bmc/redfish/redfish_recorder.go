package redfish

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/shared/api"
)

const redactedValue = "<redacted>"

// redactedJSONKeyParts are parts of the keys of a JSON body, in lower case.
// The string value of a key that contains one of them is replaced in a
// recording. This also covers keys like SetupPassword or NewPassword.
var redactedJSONKeyParts = []string{"password", "token"}

// newExchangeObserver returns the observer that hands the exchanges of one
// adapter call to the recorder of the scope.
func newExchangeObserver(ctx context.Context, scope provisioning.BMCRecordingScope) func(api.BMCRecordingExchange) {
	return func(exchange api.BMCRecordingExchange) {
		exchange.DeploymentState = scope.State
		exchange.StepRetries = scope.Retries

		scope.Recorder.Record(ctx, exchange)
	}
}

// recordedHeaders returns a copy of the headers with the credentials redacted.
func recordedHeaders(header http.Header) map[string][]string {
	if header == nil {
		return nil
	}

	recorded := make(map[string][]string, len(header))
	for name, values := range header {
		if slices.ContainsFunc(redactedHeaders, func(redacted string) bool {
			return strings.EqualFold(name, redacted)
		}) {
			recorded[name] = []string{redactedValue}
			continue
		}

		recorded[name] = slices.Clone(values)
	}

	return recorded
}

// recordedBody returns the body as text, or base64 encoded if it is not
// valid UTF-8.
func recordedBody(data []byte, truncated bool) (body string, encoding string) {
	text := data
	if truncated {
		// The cut at the limit can split a multi byte character.
		text = trimIncompleteRune(data)
	}

	if utf8.Valid(text) {
		return string(text), ""
	}

	return base64.StdEncoding.EncodeToString(data), api.BMCRecordingBodyEncodingBase64
}

func trimIncompleteRune(data []byte) []byte {
	for i := len(data) - 1; i >= 0 && i >= len(data)-utf8.UTFMax; i-- {
		if utf8.RuneStart(data[i]) {
			if !utf8.FullRune(data[i:]) {
				return data[:i]
			}

			break
		}
	}

	return data
}

// jsonUnicodeEscapePattern matches a JSON unicode escape. JSON inside of a
// JSON string has more than one backslash.
var jsonUnicodeEscapePattern = regexp.MustCompile(`\\+u([0-9a-fA-F]{4})`)

// jsonCutEscapePattern matches an escape that is cut off at the end.
var jsonCutEscapePattern = regexp.MustCompile(`\\(u[0-9a-fA-F]{0,3})?$`)

// redactJSONKeys replaces the string values of the keys that contain one of
// the parts at any depth of a JSON body. This includes the strings directly in
// an array. The match ignores case. A body that
// is not valid JSON, for example a truncated one, is replaced as a whole if it
// can hold such a key. The end of a credential is not known there.
func redactJSONKeys(data []byte, keyParts ...string) []byte {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()

	var value any

	err := decoder.Decode(&value)
	if err != nil {
		return redactInvalidJSON(data, keyParts)
	}

	// Only the end of the data proves that there is no second value.
	_, err = decoder.Token()
	if !errors.Is(err, io.EOF) {
		return redactInvalidJSON(data, keyParts)
	}

	// Encoding changes the order of the keys, so it is only done if needed.
	if !redactJSONValue(value, keyParts) {
		return data
	}

	var buf bytes.Buffer

	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)

	err = encoder.Encode(value)
	if err != nil {
		return []byte(redactedValue)
	}

	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

func redactInvalidJSON(data []byte, keyParts []string) []byte {
	if jsonCutEscapePattern.Match(data) {
		return []byte(redactedValue)
	}

	text := jsonUnicodeEscapePattern.ReplaceAllStringFunc(string(data), func(escape string) string {
		char, err := strconv.ParseUint(escape[len(escape)-4:], 16, 16)
		if err != nil {
			return escape
		}

		return string(rune(char))
	})

	if containsAny(strings.ToLower(text), keyParts) {
		return []byte(redactedValue)
	}

	return data
}

func containsAny(text string, parts []string) bool {
	return slices.ContainsFunc(parts, func(part string) bool {
		return strings.Contains(text, part)
	})
}

// redactStrings replaces the strings directly in values.
func redactStrings(values []any) bool {
	redacted := false

	for i, value := range values {
		_, isString := value.(string)
		if isString {
			values[i] = redactedValue
			redacted = true
		}
	}

	return redacted
}

func redactJSONValue(value any, keyParts []string) bool {
	redacted := false

	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			if containsAny(strings.ToLower(key), keyParts) {
				switch child := child.(type) {
				case string:
					value[key] = redactedValue
					redacted = true

				case []any:
					redacted = redactStrings(child) || redacted
				}
			}

			redacted = redactJSONValue(child, keyParts) || redacted
		}

	case []any:
		for _, child := range value {
			redacted = redactJSONValue(child, keyParts) || redacted
		}
	}

	return redacted
}

// bodyCapture keeps the first bytes of a body up to the limit and counts all
// of them. It also keeps the first error of reading the body.
type bodyCapture struct {
	limit int
	data  []byte
	size  int64
	err   error
}

func (c *bodyCapture) Write(p []byte) (int, error) {
	c.size += int64(len(p))

	room := c.limit - len(c.data)
	if room > 0 {
		c.data = append(c.data, p[:min(room, len(p))]...)
	}

	return len(p), nil
}

func (c *bodyCapture) truncated() bool {
	return c.err != nil || c.size > int64(len(c.data))
}

func (c *bodyCapture) errorText() string {
	if c.err == nil {
		return ""
	}

	return c.err.Error()
}

// captureRequest captures the body of the request. The request that is to
// be sent carries the full body.
func captureRequest(req *http.Request, limit int) (*http.Request, *bodyCapture) {
	capture := &bodyCapture{limit: limit}

	if req.Body == nil || req.Body == http.NoBody {
		return req, capture
	}

	// GetBody returns an independent copy, so the request stays untouched.
	if req.GetBody != nil {
		body, err := req.GetBody()
		if err == nil {
			_, err = io.Copy(capture, body)
			_ = body.Close()
		}

		capture.err = err
		capture.completeSize(req)

		return req, capture
	}

	prefix, err := io.ReadAll(io.LimitReader(req.Body, int64(limit)+1))
	_, _ = capture.Write(prefix)
	capture.err = err
	capture.completeSize(req)

	// The body may not return its error again, so the request keeps it.
	rest := io.Reader(req.Body)
	if err != nil {
		rest = errorReader{err: err}
	}

	sent := req.Clone(req.Context())
	sent.Body = struct {
		io.Reader
		io.Closer
	}{
		Reader: io.MultiReader(bytes.NewReader(prefix), rest),
		Closer: req.Body,
	}

	return sent, capture
}

// completeSize uses the announced size for a body that was not read to the end.
func (c *bodyCapture) completeSize(req *http.Request) {
	if c.truncated() && req.ContentLength > c.size {
		c.size = req.ContentLength
	}
}

type errorReader struct {
	err error
}

func (r errorReader) Read([]byte) (int, error) {
	return 0, r.err
}

// recordedBodyReader captures a response body, while the caller reads it. It
// emits the exchange once, on EOF or on Close, whichever comes first.
type recordedBodyReader struct {
	body io.ReadCloser
	emit func(capture *bodyCapture, complete bool)

	mu      sync.Mutex
	capture *bodyCapture
	done    bool
}

func (r *recordedBodyReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)

	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.done {
		_, _ = r.capture.Write(p[:n])

		if err != nil && !errors.Is(err, io.EOF) && r.capture.err == nil {
			r.capture.err = err
		}
	}

	if errors.Is(err, io.EOF) {
		r.finish(true)
	}

	return n, err
}

func (r *recordedBodyReader) Close() error {
	err := r.body.Close()

	r.mu.Lock()
	defer r.mu.Unlock()

	r.finish(false)

	return err
}

func (r *recordedBodyReader) finish(complete bool) {
	if r.done {
		return
	}

	r.done = true
	r.emit(r.capture, complete)
}

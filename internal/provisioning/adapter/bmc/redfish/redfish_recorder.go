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
// an array and JSON inside of a string. The match ignores case. A body that
// is not valid JSON, for example a truncated one, is replaced as a whole if it
// can hold such a key. The end of a credential is not known there. The
// replaced values are returned.
func redactJSONKeys(data []byte, keyParts ...string) ([]byte, []string) {
	value, ok := decodeJSON(data)
	if !ok {
		return redactInvalidJSON(data, keyParts), nil
	}

	var secrets []string

	// Encoding changes the order of the keys, so it is only done if needed.
	value, redacted := redactJSONValue(value, keyParts, &secrets)
	if !redacted {
		return data, nil
	}

	encoded, err := encodeJSON(value)
	if err != nil {
		return []byte(redactedValue), secrets
	}

	return encoded, secrets
}

func decodeJSON(data []byte) (any, bool) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()

	var value any

	err := decoder.Decode(&value)
	if err != nil {
		return nil, false
	}

	// Only the end of the data proves that there is no second value.
	_, err = decoder.Token()
	if !errors.Is(err, io.EOF) {
		return nil, false
	}

	return value, true
}

func encodeJSON(value any) ([]byte, error) {
	var buf bytes.Buffer

	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)

	err := encoder.Encode(value)
	if err != nil {
		return nil, err
	}

	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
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
func redactStrings(values []any, secrets *[]string) bool {
	redacted := false

	for i, value := range values {
		text, isString := value.(string)
		if isString {
			values[i] = redactedValue
			*secrets = append(*secrets, text)
			redacted = true
		}
	}

	return redacted
}

// redactJSONValue returns the value with the credentials redacted. Objects and
// arrays are changed in place.
func redactJSONValue(value any, keyParts []string, secrets *[]string) (any, bool) {
	redacted := false

	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			if containsAny(strings.ToLower(key), keyParts) {
				switch child := child.(type) {
				case string:
					value[key] = redactedValue
					*secrets = append(*secrets, child)
					redacted = true

					continue

				case []any:
					redacted = redactStrings(child, secrets) || redacted
				}
			}

			child, childRedacted := redactJSONValue(child, keyParts, secrets)
			if childRedacted {
				value[key] = child
				redacted = true
			}
		}

	case []any:
		for i, child := range value {
			child, childRedacted := redactJSONValue(child, keyParts, secrets)
			if childRedacted {
				value[i] = child
				redacted = true
			}
		}

	case string:
		// A BMC can echo a request body as a string, for example in the
		// payload of a task.
		nested, jsonLike := nestedJSON(value)
		if !jsonLike {
			return value, false
		}

		if nested == nil {
			text := string(redactInvalidJSON([]byte(value), keyParts))
			return text, text != value
		}

		nested, redacted = redactJSONValue(nested, keyParts, secrets)
		if !redacted {
			return value, false
		}

		encoded, err := encodeJSON(nested)
		if err != nil {
			return redactedValue, true
		}

		return string(encoded), true
	}

	return value, redacted
}

// nestedJSON returns the object or array a string holds. It reports if the
// string looks like one. The value is nil if it is no valid JSON.
func nestedJSON(text string) (value any, jsonLike bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		return nil, false
	}

	value, ok := decodeJSON([]byte(text))
	if !ok {
		return nil, true
	}

	return value, true
}

// sentSecrets holds the credentials of one client, the BMC password and the
// ones redacted in its request bodies. A BMC can echo them, for example in the
// message of an error, so they are replaced in every later body of the client.
type sentSecrets struct {
	mu sync.Mutex

	// spellings holds the secrets as they are written in plain text and in
	// JSON strings. The longest come first.
	spellings []string
}

func (s *sentSecrets) remember(secrets ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, secret := range secrets {
		if secret == "" || strings.Contains(redactedValue, secret) {
			continue
		}

		for _, spelling := range secretSpellings(secret) {
			if !slices.Contains(s.spellings, spelling) {
				s.spellings = append(s.spellings, spelling)
			}
		}
	}

	slices.SortStableFunc(s.spellings, func(a string, b string) int {
		return len(b) - len(a)
	})
}

func (s *sentSecrets) redactRequestBody(data []byte) []byte {
	redacted, secrets := redactJSONKeys(data, redactedJSONKeyParts...)
	s.remember(secrets...)

	return s.replace(redacted)
}

func (s *sentSecrets) redactResponseBody(data []byte) []byte {
	redacted, _ := redactJSONKeys(data, redactedJSONKeyParts...)

	return s.replace(redacted)
}

// replace replaces the secrets in the strings of a JSON body, so every escape
// of them is covered. The spellings are replaced in the result as well, which
// covers keys, numbers, duplicate keys and any other body.
func (s *sentSecrets) replace(data []byte) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.spellings) == 0 {
		return data
	}

	value, ok := decodeJSON(data)
	if ok {
		value, replaced := s.replaceInStrings(value)
		if replaced {
			encoded, err := encodeJSON(value)
			if err != nil {
				return []byte(redactedValue)
			}

			data = encoded
		}
	}

	return []byte(s.replaceText(string(data)))
}

// replaceInStrings returns the value with the secrets replaced in every
// string, also in JSON inside of a string. Objects and arrays are changed in
// place.
func (s *sentSecrets) replaceInStrings(value any) (any, bool) {
	replaced := false

	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			child, childReplaced := s.replaceInStrings(child)
			if childReplaced {
				value[key] = child
				replaced = true
			}
		}

	case []any:
		for i, child := range value {
			child, childReplaced := s.replaceInStrings(child)
			if childReplaced {
				value[i] = child
				replaced = true
			}
		}

	case string:
		nested, _ := nestedJSON(value)
		if nested == nil {
			text := s.replaceText(value)
			return text, text != value
		}

		nested, replaced = s.replaceInStrings(nested)
		if !replaced {
			return value, false
		}

		encoded, err := encodeJSON(nested)
		if err != nil {
			return redactedValue, true
		}

		return string(encoded), true
	}

	return value, replaced
}

func (s *sentSecrets) replaceText(text string) string {
	for _, spelling := range s.spellings {
		text = strings.ReplaceAll(text, spelling, redactedValue)
	}

	return text
}

var jsonLowerHexEscapePattern = regexp.MustCompile(`\\u[0-9a-f]{4}`)

// secretSpellings returns the secret as it is written in plain text, within a
// JSON string and within JSON inside of a JSON string.
func secretSpellings(secret string) []string {
	var spellings []string

	for _, escapeHTML := range []bool{false, true} {
		escaped := jsonStringContent(secret, escapeHTML)
		spellings = append(spellings,
			escaped,
			strings.ReplaceAll(escaped, "/", `\/`),
			jsonLowerHexEscapePattern.ReplaceAllStringFunc(escaped, func(escape string) string {
				return `\u` + strings.ToUpper(escape[2:])
			}),
			jsonStringContent(escaped, escapeHTML),
		)
	}

	return append(spellings, secret)
}

// jsonStringContent returns the text as it is written within a JSON string.
func jsonStringContent(text string, escapeHTML bool) string {
	var buf bytes.Buffer

	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(escapeHTML)

	// Encoding a string does not fail.
	_ = encoder.Encode(text)

	return strings.TrimSuffix(strings.TrimPrefix(strings.TrimSuffix(buf.String(), "\n"), `"`), `"`)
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

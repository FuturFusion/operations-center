package redfish

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_recordedHeaders(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		header http.Header

		want map[string][]string
	}{
		{
			name:   "nil",
			header: nil,

			want: nil,
		},
		{
			name: "credentials are redacted, other headers are copied",
			header: http.Header{
				"Authorization": {"Basic YWRtaW46c2VjcmV0"},
				"X-Auth-Token":  {"token"},
				"cookie":        {"session=1"},
				"Set-Cookie":    {"session=1", "other=2"},
				"Content-Type":  {"application/json"},
				"Allow":         {"GET", "PATCH"},
			},

			want: map[string][]string{
				"Authorization": {"<redacted>"},
				"X-Auth-Token":  {"<redacted>"},
				"cookie":        {"<redacted>"},
				"Set-Cookie":    {"<redacted>"},
				"Content-Type":  {"application/json"},
				"Allow":         {"GET", "PATCH"},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := recordedHeaders(tc.header)

			// Assert
			require.Equal(t, tc.want, got, "credential headers are redacted")
		})
	}
}

func Test_recordedHeaders_copy(t *testing.T) {
	t.Parallel()

	// Setup
	header := http.Header{"Allow": {"GET"}}

	// Run test
	got := recordedHeaders(header)
	header["Allow"][0] = "PATCH"

	// Assert
	require.Equal(t, []string{"GET"}, got["Allow"], "the recorded headers do not share memory with the request")
}

func Test_recordedBody(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		data      []byte
		truncated bool

		wantBody     string
		wantEncoding string
	}{
		{
			name: "empty",
			data: nil,

			wantBody:     "",
			wantEncoding: "",
		},
		{
			name: "text",
			data: []byte(`{"Id":"é"}`),

			wantBody:     `{"Id":"é"}`,
			wantEncoding: "",
		},
		{
			name: "binary",
			data: []byte{0xff, 0xfe, 0x00},

			wantBody:     "//4A",
			wantEncoding: api.BMCRecordingBodyEncodingBase64,
		},
		{
			name: "complete body ending in an incomplete character is binary",
			data: []byte("abc\xc3"),

			wantBody:     "YWJjww==",
			wantEncoding: api.BMCRecordingBodyEncodingBase64,
		},
		{
			name:      "truncated text cut inside a character",
			data:      []byte("abc\xe2\x82"),
			truncated: true,

			wantBody:     "abc",
			wantEncoding: "",
		},
		{
			name:      "truncated text cut after a complete character",
			data:      []byte("abc€"),
			truncated: true,

			wantBody:     "abc€",
			wantEncoding: "",
		},
		{
			name:      "truncated binary",
			data:      []byte{0xff, 0xfe, 0xfd, 0xfc, 0xfb},
			truncated: true,

			wantBody:     "//79/Ps=",
			wantEncoding: api.BMCRecordingBodyEncodingBase64,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			body, encoding := recordedBody(tc.data, tc.truncated)

			// Assert
			require.Equal(t, tc.wantBody, body, "body as text or base64")
			require.Equal(t, tc.wantEncoding, encoding, "encoding is set for a body that is not valid UTF-8")
		})
	}
}

func Test_redactJSONKeys(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		data string

		want        string
		wantSecrets []string
	}{
		{
			name: "top level",
			data: `{"UserName":"admin","Password":"secret"}`,

			want:        `{"Password":"<redacted>","UserName":"admin"}`,
			wantSecrets: []string{"secret"},
		},
		{
			name: "nested object",
			data: `{"Oem":{"Vendor":{"Token":"abc"}}}`,

			want:        `{"Oem":{"Vendor":{"Token":"<redacted>"}}}`,
			wantSecrets: []string{"abc"},
		},
		{
			name: "array of objects",
			data: `[{"password":"one"},{"Name":"two"}]`,

			want:        `[{"password":"<redacted>"},{"Name":"two"}]`,
			wantSecrets: []string{"one"},
		},
		{
			name: "keys that contain a part",
			data: `{"Attributes":{"SetupPassword":"one","SysPassword":"two"},"NewPassword":"three","OldPassword":"four","AccessToken":"five","PasswordChangeRequired":true}`,

			want:        `{"AccessToken":"<redacted>","Attributes":{"SetupPassword":"<redacted>","SysPassword":"<redacted>"},"NewPassword":"<redacted>","OldPassword":"<redacted>","PasswordChangeRequired":true}`,
			wantSecrets: []string{"one", "two", "three", "four", "five"},
		},
		{
			name: "non string value stays",
			data: `{"Password":null,"Token":{"Id":"1"}}`,

			want:        `{"Password":null,"Token":{"Id":"1"}}`,
			wantSecrets: nil,
		},
		{
			name: "no match returns the original bytes",
			data: "{ \"Name\": \"x\", \"Count\": 12345678901234567890 }",

			want:        "{ \"Name\": \"x\", \"Count\": 12345678901234567890 }",
			wantSecrets: nil,
		},
		{
			name: "numbers keep their precision",
			data: `{"Count":12345678901234567890,"Password":"secret"}`,

			want:        `{"Count":12345678901234567890,"Password":"<redacted>"}`,
			wantSecrets: []string{"secret"},
		},
		{
			name: "strings directly in an array",
			data: `{"Tokens":["one",2,true,null,["three"],{"Id":"4"}]}`,

			want:        `{"Tokens":["<redacted>",2,true,null,["three"],{"Id":"4"}]}`,
			wantSecrets: []string{"one"},
		},
		{
			name: "key with escapes",
			data: `{"Pass\u0077ord":"secret"}`,

			want:        `{"Password":"<redacted>"}`,
			wantSecrets: []string{"secret"},
		},
		{
			name: "invalid UTF-8 in valid JSON",
			data: "{\"Name\":\"\xff\",\"Password\":\"secret\"}",

			want:        "{\"Name\":\"\ufffd\",\"Password\":\"<redacted>\"}",
			wantSecrets: []string{"secret"},
		},
		{
			name: "JSON in a string",
			data: `{"Payload":{"JsonBody":"{\"Attributes\":{\"AdminPassword\":\"s3cret\"}}"}}`,

			want:        `{"Payload":{"JsonBody":"{\"Attributes\":{\"AdminPassword\":\"<redacted>\"}}"}}`,
			wantSecrets: []string{"s3cret"},
		},
		{
			name: "invalid JSON in a string that can hold a key is redacted",
			data: `{"Name":"x","Payload":"{\"Password\":\"sec"}`,

			want:        `{"Name":"x","Payload":"<redacted>"}`,
			wantSecrets: nil,
		},
		{
			name: "string that holds no JSON object or array stays",
			data: `{"Name":"\"Password\"","Message":"Password must be changed","Count":"[1"}`,

			want:        `{"Name":"\"Password\"","Message":"Password must be changed","Count":"[1"}`,
			wantSecrets: nil,
		},
		{
			name: "empty",
			data: ``,

			want:        ``,
			wantSecrets: nil,
		},
		{
			name: "not JSON with a match",
			data: `Password=secret`,

			want:        `<redacted>`,
			wantSecrets: nil,
		},
		{
			name: "not JSON without a match",
			data: `Service unavailable`,

			want:        `Service unavailable`,
			wantSecrets: nil,
		},
		{
			name: "truncated after a complete secret",
			data: `{"Password":"secret","Name":"cut`,

			want:        `<redacted>`,
			wantSecrets: nil,
		},
		{
			name: "truncated inside a secret",
			data: `{"Password":"sec`,

			want:        `<redacted>`,
			wantSecrets: nil,
		},
		{
			name: "truncated with an escaped key",
			data: `{"Pass\u0077ord":"sec`,

			want:        `<redacted>`,
			wantSecrets: nil,
		},
		{
			name: "truncated with an escaped key in nested JSON",
			data: `{"Data":"{\"Pass\\u0077ord\":\"sec`,

			want:        `<redacted>`,
			wantSecrets: nil,
		},
		{
			name: "truncated inside an escape",
			data: `{"Name":"cut\u00`,

			want:        `<redacted>`,
			wantSecrets: nil,
		},
		{
			name: "truncated after a backslash",
			data: `{"Name":"cut\`,

			want:        `<redacted>`,
			wantSecrets: nil,
		},
		{
			name: "truncated without a match",
			data: `{"Name":"cut`,

			want:        `{"Name":"cut`,
			wantSecrets: nil,
		},
		{
			name: "truncated with invalid UTF-8",
			data: "{\"Password\":\"secret\",\"Name\":\"\xff",

			want:        `<redacted>`,
			wantSecrets: nil,
		},
		{
			name: "two JSON values",
			data: `{} {"Password":"secret"}`,

			want:        `<redacted>`,
			wantSecrets: nil,
		},
		{
			name: "closing bracket before a second value",
			data: `{}]{"Password":"secret"}`,

			want:        `<redacted>`,
			wantSecrets: nil,
		},
		{
			name: "two JSON values without a match",
			data: `{"Name":"one"} {}`,

			want:        `{"Name":"one"} {}`,
			wantSecrets: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got, gotSecrets := redactJSONKeys([]byte(tc.data), redactedJSONKeyParts...)

			// Assert
			require.Equal(t, tc.want, string(got), "credentials are redacted at any depth")
			require.ElementsMatch(t, tc.wantSecrets, gotSecrets, "the redacted values are returned")
		})
	}
}

func Test_sentSecrets(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		known        []string
		requestBody  string
		responseBody string

		wantRequestBody  string
		wantResponseBody string
	}{
		{
			name:         "a secret echoed in an error is redacted",
			known:        nil,
			requestBody:  `{"Attributes":{"AdminPassword":"s3cret"}}`,
			responseBody: `{"error":{"@Message.ExtendedInfo":[{"MessageArgs":["s3cret","AdminPassword"]}]}}`,

			wantRequestBody:  `{"Attributes":{"AdminPassword":"<redacted>"}}`,
			wantResponseBody: `{"error":{"@Message.ExtendedInfo":[{"MessageArgs":["<redacted>","AdminPassword"]}]}}`,
		},
		{
			name:         "a secret echoed elsewhere in the request is redacted",
			known:        nil,
			requestBody:  `{"Password":"s3cret","Note":"s3cret"}`,
			responseBody: `ok`,

			wantRequestBody:  `{"Note":"<redacted>","Password":"<redacted>"}`,
			wantResponseBody: `ok`,
		},
		{
			name:         "an escaped secret is redacted",
			known:        nil,
			requestBody:  `{"Password":"s\"3<"}`,
			responseBody: `{"Message":"s\"3\u003c","Nested":"{\"Args\":[\"s\\\"3<\"]}"}`,

			wantRequestBody:  `{"Password":"<redacted>"}`,
			wantResponseBody: `{"Message":"<redacted>","Nested":"{\"Args\":[\"<redacted>\"]}"}`,
		},
		{
			name:         "a binary body is redacted",
			known:        nil,
			requestBody:  `{"Password":"s3cret"}`,
			responseBody: "\xffs3cret",

			wantRequestBody:  `{"Password":"<redacted>"}`,
			wantResponseBody: "\xff<redacted>",
		},
		{
			name:         "a known secret is redacted without a request",
			known:        []string{"s3cret"},
			requestBody:  `{}`,
			responseBody: `{"Message":"Login with s3cret failed"}`,

			wantRequestBody:  `{}`,
			wantResponseBody: `{"Message":"Login with <redacted> failed"}`,
		},
		{
			name:         "any escape of a secret in valid JSON is redacted",
			known:        nil,
			requestBody:  `{"Password":"a/b<"}`,
			responseBody: `{"Message":"\u0061\/b\u003C","Nested":"[\"a\\/b\\u003c\"]"}`,

			wantRequestBody:  `{"Password":"<redacted>"}`,
			wantResponseBody: `{"Message":"<redacted>","Nested":"[\"<redacted>\"]"}`,
		},
		{
			name:         "an escaped slash in a truncated body is redacted",
			known:        nil,
			requestBody:  `{"Password":"a/b"}`,
			responseBody: `{"Message":"a\/b`,

			wantRequestBody:  `{"Password":"<redacted>"}`,
			wantResponseBody: `{"Message":"<redacted>`,
		},
		{
			name:         "an upper case escape in a truncated body is redacted",
			known:        nil,
			requestBody:  `{"Password":"a<b"}`,
			responseBody: `{"Message":"a\u003Cb`,

			wantRequestBody:  `{"Password":"<redacted>"}`,
			wantResponseBody: `{"Message":"<redacted>`,
		},
		{
			name:         "a secret in JSON inside of a string that is not valid is redacted",
			known:        nil,
			requestBody:  `{"Password":"a\"b"}`,
			responseBody: `{"Payload":"{\"Args\":[\"a\\\"b\"]"}`,

			wantRequestBody:  `{"Password":"<redacted>"}`,
			wantResponseBody: `{"Payload":"{\"Args\":[\"<redacted>\"]"}`,
		},
		{
			name:         "a secret as a key, a number or in a duplicate key is redacted",
			known:        []string{"s3cret", "1234"},
			requestBody:  `{}`,
			responseBody: `{"s3cret":true,"Pin":1234,"Message":"s3cret","Message":"ok"}`,

			wantRequestBody:  `{}`,
			wantResponseBody: `{"<redacted>":true,"Pin":<redacted>,"Message":"<redacted>","Message":"ok"}`,
		},
		{
			name:         "an empty secret is not replaced",
			known:        nil,
			requestBody:  `{"Password":""}`,
			responseBody: `{"Name":"x"}`,

			wantRequestBody:  `{"Password":"<redacted>"}`,
			wantResponseBody: `{"Name":"x"}`,
		},
		{
			name:         "a secret within the placeholder is not replaced",
			known:        nil,
			requestBody:  `{"Password":"act"}`,
			responseBody: `{"Password":"<redacted>"}`,

			wantRequestBody:  `{"Password":"<redacted>"}`,
			wantResponseBody: `{"Password":"<redacted>"}`,
		},
		{
			name:         "a response without the secret stays",
			known:        nil,
			requestBody:  `{"Password":"s3cret"}`,
			responseBody: `{"Name":"s3cre"}`,

			wantRequestBody:  `{"Password":"<redacted>"}`,
			wantResponseBody: `{"Name":"s3cre"}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var secrets sentSecrets

			secrets.remember(tc.known...)

			// Run test
			gotRequestBody := secrets.redactRequestBody([]byte(tc.requestBody))
			gotResponseBody := secrets.redactResponseBody([]byte(tc.responseBody))

			// Assert
			require.Equal(t, tc.wantRequestBody, string(gotRequestBody), "the request body is redacted")
			require.Equal(t, tc.wantResponseBody, string(gotResponseBody), "the secrets of the request are redacted in the response")
		})
	}
}

type fakeBMCRecorder struct {
	ctx       context.Context
	exchanges []api.BMCRecordingExchange
}

func (f *fakeBMCRecorder) Record(ctx context.Context, exchange api.BMCRecordingExchange) {
	f.ctx = ctx
	f.exchanges = append(f.exchanges, exchange)
}

func (f *fakeBMCRecorder) Stats() provisioning.BMCRecordingStats {
	return provisioning.BMCRecordingStats{Exchanges: int64(len(f.exchanges))}
}

type testContextKey struct{}

func Test_newExchangeObserver(t *testing.T) {
	t.Parallel()

	// Setup
	recorder := &fakeBMCRecorder{}
	ctx := context.WithValue(t.Context(), testContextKey{}, "call")

	observe := newExchangeObserver(ctx, provisioning.BMCRecordingScope{
		Recorder: recorder,
		State:    api.ServerDeploymentStateApplyBIOS,
		Retries:  2,
	})

	// Run test
	observe(api.BMCRecordingExchange{Method: http.MethodGet, Attempt: 1})

	// Assert
	require.Equal(t, []api.BMCRecordingExchange{
		{
			DeploymentState: api.ServerDeploymentStateApplyBIOS,
			StepRetries:     2,
			Method:          http.MethodGet,
			Attempt:         1,
		},
	}, recorder.exchanges, "the exchange carries the state and the retries of the step")
	require.Equal(t, "call", recorder.ctx.Value(testContextKey{}), "the recorder gets the context of the adapter call")
}

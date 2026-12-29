package logger_test

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/util/logger"
)

type logValuer struct {
	Password string
}

func (logValuer) LogValue() slog.Value {
	return slog.StringValue("own value")
}

type secretHider struct {
	Name     string `json:"name"`
	Template string `json:"template"`
	Password string `json:"password"`
}

func (s secretHider) WithoutSecrets() any {
	s.Template = "hidden"

	return s
}

type text string

func TestRedacted(t *testing.T) {
	t.Parallel()

	type nested struct {
		Name     string `json:"name"`
		Password string `json:"password"`
	}

	tests := []struct {
		name  string
		value any

		want string
	}{
		{
			name:  "struct",
			value: nested{Name: "<one>", Password: "secret"},

			want: `{"name":"<one>","password":"[REDACTED]"}`,
		},
		{
			name:  "nested pointer in slice",
			value: []*nested{{Name: "one", Password: "secret"}},

			want: `[{"name":"one","password":"[REDACTED]"}]`,
		},
		{
			name:  "map",
			value: map[string]string{"server_token": "secret", "server_url": "https://localhost"},

			want: `{"server_token":"[REDACTED]","server_url":"https://localhost"}`,
		},
		{
			name:  "string type is not quoted",
			value: text("raw"),

			want: "raw",
		},
		{
			name:  "private key",
			value: text("-----BEGIN PRIVATE KEY-----"),

			want: "[REDACTED]",
		},
		{
			name:  "large number keeps its precision",
			value: []uint64{18446744073709551615},

			want: "[18446744073709551615]",
		},
		{
			name:  "nil",
			value: nil,

			want: "null",
		},
		{
			name:  "bytes",
			value: []byte("secret"),

			want: "6 bytes",
		},
		{
			name:  "own LogValue",
			value: logValuer{Password: "secret"},

			want: "own value",
		},
		{
			name:  "own WithoutSecrets",
			value: secretHider{Name: "one", Template: "secret", Password: "secret"},

			want: `{"name":"one","template":"hidden","password":"[REDACTED]"}`,
		},
		{
			name:  "pointer with own WithoutSecrets",
			value: &secretHider{Name: "one", Template: "secret", Password: "secret"},

			want: `{"name":"one","template":"hidden","password":"[REDACTED]"}`,
		},
		{
			name:  "nil pointer with own WithoutSecrets",
			value: (*secretHider)(nil),

			want: "null",
		},
		{
			name:  "function has no JSON representation",
			value: func() error { return nil },

			want: "func() error",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := logger.Redacted(tc.value).LogValue()

			// Assert
			require.Equal(t, tc.want, got.String())
		})
	}
}

func TestRedactedConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config map[string]string

		want string
	}{
		{name: "values", config: map[string]string{"LVM_PASS": "secret", "NAME": "one"}, want: `{"LVM_PASS":"[REDACTED]","NAME":"[REDACTED]"}`},
		{name: "nil", config: nil, want: "{}"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := logger.RedactedConfig(tc.config).LogValue()

			// Assert
			require.Equal(t, tc.want, got.String(), "the keys are kept")
		})
	}
}

func TestRedactedString(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		arg   string
		value string

		want string
	}{
		{
			name:  "no secret",
			arg:   "clusterName",
			value: "cluster01",

			want: "cluster01",
		},
		{
			name:  "secret name",
			arg:   "joinToken",
			value: "secret",

			want: "[REDACTED]",
		},
		{
			name:  "private key",
			arg:   "keyPEM",
			value: "-----BEGIN PRIVATE KEY-----",

			want: "[REDACTED]",
		},
		{
			name:  "media URL",
			arg:   "mediaURL",
			value: "https://localhost/1.0/provisioning/tokens/b5e2c1a4-6f0d-4c39-9a53-0f1f6f3e7a11/seeds/default",

			want: "https://localhost/1.0/provisioning/tokens/[REDACTED]/seeds/default",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := logger.RedactedString(tc.arg, tc.value)

			// Assert
			require.Equal(t, tc.want, got)
		})
	}
}

func TestRedactedUUID(t *testing.T) {
	t.Parallel()

	id := uuid.MustParse("b5e2c1a4-6f0d-4c39-9a53-0f1f6f3e7a11")

	tests := []struct {
		name  string
		value slog.LogValuer

		want string
	}{
		{name: "token", value: logger.RedactedUUID("tokenID", id), want: "[REDACTED]"},
		{name: "token pointer", value: logger.RedactedUUID("tokenID", &id), want: "[REDACTED]"},
		{name: "nil token pointer", value: logger.RedactedUUID("tokenID", (*uuid.UUID)(nil)), want: "null"},
		{name: "tokens", value: logger.RedactedUUID("tokenIDs", []uuid.UUID{id}), want: "[REDACTED]"},
		{name: "other UUID", value: logger.RedactedUUID("id", id), want: id.String()},
		{name: "other UUIDs", value: logger.RedactedUUID("ids", []uuid.UUID{id}), want: `["` + id.String() + `"]`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := tc.value.LogValue()

			// Assert
			require.Equal(t, tc.want, got.String())
		})
	}
}

func TestRedactedURL(t *testing.T) {
	t.Parallel()

	const token = "b5e2c1a4-6f0d-4c39-9a53-0f1f6f3e7a11"

	// The limit cuts the token in the middle.
	prefix := "/" + strings.Repeat("a", logger.MaximumValueLength-len("/?token=")-10) + "?token="

	tests := []struct {
		name string
		url  string

		want string
	}{
		{name: "short", url: "/1.0/provisioning/tokens/" + token, want: "/1.0/provisioning/tokens/[REDACTED]"},
		{name: "long", url: strings.Repeat("a", 1<<20), want: strings.Repeat("a", logger.MaximumValueLength) + "... (truncated)"},
		{name: "cut in the token", url: prefix + token, want: prefix + "[REDACTED] (truncated)"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := logger.RedactedURL(tc.url).LogValue()

			// Assert
			require.Equal(t, tc.want, got.String())
		})
	}
}

func TestErr_redactsToken(t *testing.T) {
	t.Parallel()

	const token = "b5e2c1a4-6f0d-4c39-9a53-0f1f6f3e7a11"

	tests := []struct {
		name  string
		err   error
		debug bool

		wantLog string
	}{
		{
			name:  "token in message",
			err:   fmt.Errorf("Failed to get token %q: %w", token, errors.New("Not found")),
			debug: false,

			wantLog: "Failed to get token",
		},
		{
			name:  "token in message with debug",
			err:   fmt.Errorf("Failed to get token %q: %w", token, errors.New("Not found")),
			debug: true,

			wantLog: "Failed to get token",
		},
		{
			name:  "token in URL",
			err:   fmt.Errorf("Get %q: EOF", "https://localhost/1.0/provisioning/tokens/"+token+"/seeds/default"),
			debug: false,

			wantLog: "/1.0/provisioning/tokens/[REDACTED]/seeds/default",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			logBuf := &bytes.Buffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, true, tc.debug)

			// Run test
			slog.ErrorContext(ctx, "Failed", logger.Err(tc.err))
			slog.With(logger.Err(tc.err)).ErrorContext(ctx, "Failed with")

			// Assert
			require.Equal(t, 2, strings.Count(logBuf.String(), tc.wantLog), "both records contain the error")
			require.Equal(t, 2, strings.Count(logBuf.String(), "[REDACTED]"))
			require.NotContains(t, logBuf.String(), token)
		})
	}
}

func TestErr_typedNil(t *testing.T) {
	t.Parallel()

	// Setup
	var err *fs.PathError
	logBuf := &bytes.Buffer{}
	ctx := logger.ContextWithTestLogger(t, logBuf, false, false)

	// Run test
	require.NotPanics(t, func() { slog.ErrorContext(ctx, "Failed", logger.Err(err)) })

	// Assert
	require.Contains(t, logBuf.String(), "Failed")
}

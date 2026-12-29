package logger

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"

	"github.com/google/uuid"

	"github.com/FuturFusion/operations-center/internal/util/redact"
)

type redacted struct {
	value any
}

// SecretHider is implemented by values with secrets that their keys do not identify.
type SecretHider interface {
	// WithoutSecrets returns a copy of the value with these secrets replaced.
	WithoutSecrets() any
}

// Redacted returns a log value that renders v as JSON with the values of secret
// keys replaced. A [SecretHider] also replaces its other secrets, unless it is
// nested in v. If v has a LogValue method, its result is used as is. A []byte
// renders as its length.
func Redacted(v any) slog.LogValuer {
	return redacted{value: v}
}

// RedactedString returns value with its secrets replaced. The name of the
// argument identifies a secret value.
func RedactedString(name string, value string) string {
	return redact.ConfigValue(name, value)
}

// RedactedConfig returns a log value that renders config with all values
// replaced. Use it if the keys do not identify the secrets.
func RedactedConfig[M ~map[string]string](config M) slog.LogValuer {
	result := make(map[string]string, len(config))
	for key := range config {
		result[key] = redact.Placeholder
	}

	return redacted{value: result}
}

// RedactedUUID returns a log value that renders the UUIDs in v. The name of the
// argument identifies a secret value.
func RedactedUUID[T uuid.UUID | *uuid.UUID | []uuid.UUID](name string, v T) slog.LogValuer {
	id, ok := any(v).(*uuid.UUID)
	isNil := ok && id == nil

	if redact.IsSecretKey(name) && !isNil {
		return redacted{value: redact.Placeholder}
	}

	return redacted{value: v}
}

type redactedURL string

// RedactedURL returns a log value that renders url with its secrets replaced.
// It limits the length, since clients can send long URLs without authentication.
func RedactedURL(url string) slog.LogValuer {
	return redactedURL(url)
}

// LogValue implements the slog.LogValuer interface.
func (r redactedURL) LogValue() slog.Value {
	return slog.StringValue(RedactedString("url", truncate(string(r), MaximumValueLength)))
}

// LogValue implements the slog.LogValuer interface.
func (r redacted) LogValue() slog.Value {
	content := r.value

	switch value := r.value.(type) {
	case slog.LogValuer:
		return value.LogValue()

	case SecretHider:
		// A nil pointer can not be dereferenced for the method call.
		v := reflect.ValueOf(value)
		if v.Kind() != reflect.Pointer || !v.IsNil() {
			content = value.WithoutSecrets()
		}

	case []byte:
		// The content has no keys that identify a secret.
		return slog.StringValue(fmt.Sprintf("%d bytes", len(value)))
	}

	encoded, err := redact.CompactJSON(content)
	if err != nil {
		// Values without a JSON representation, e.g. functions.
		return slog.StringValue(fmt.Sprintf("%T", r.value))
	}

	var text string
	err = json.Unmarshal(encoded, &text)
	if err == nil && string(encoded) != "null" {
		return slog.StringValue(text)
	}

	return slog.StringValue(string(encoded))
}

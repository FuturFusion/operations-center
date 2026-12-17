// Package redact replaces secrets in values, which are encoded as JSON.
package redact

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/FuturFusion/operations-center/shared/api"
)

// Placeholder replaces a secret value.
const Placeholder = api.Redacted

// secretKeyPattern matches the keys of values, which are replaced in the bundle.
var secretKeyPattern = regexp.MustCompile(`(?i)(password|secret|token|hmac|private_key|client_key|server_key|platform_key|api_key|access_key|tls_.*_key|recovery_keys|encryption_key|auth_key|setup_key|preshared_key|keyring|(^|\.)key$|^cloud-init\.(user|vendor)-data$|^user\.(user|vendor)-data$|^environment\.|^acme\.provider\.environment$|^systemd\.credential(-binary)?\.)`)

// publicKeyPattern matches the keys of values, which are kept, although they match secretKeyPattern.
var publicKeyPattern = regexp.MustCompile(`(?i)(_expiry|_status)$`)

// JSON returns v as indented JSON with the values of secret keys replaced.
func JSON(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()

	var decoded any
	err = decoder.Decode(&decoded)
	if err != nil {
		return nil, err
	}

	return json.MarshalIndent(Value(decoded), "", "  ")
}

// Value replaces the secrets in v, which is a value decoded from JSON, in place
// and returns v.
func Value(v any) any {
	switch value := v.(type) {
	case map[string]any:
		for key, item := range value {
			if IsSecretKey(key) && isSecretValue(item) {
				value[key] = Placeholder
				continue
			}

			value[key] = Value(item)
		}

	case []any:
		for i, item := range value {
			value[i] = Value(item)
		}

	case string:
		// Catches private keys stored under arbitrary keys, e.g. user.*.
		if strings.Contains(value, "PRIVATE KEY-----") {
			return Placeholder
		}
	}

	return v
}

// Config returns a copy of config with the secret values replaced.
func Config[M ~map[string]string](config M) M {
	if config == nil {
		return nil
	}

	result := make(M, len(config))
	for key, value := range config {
		result[key] = ConfigValue(key, value)
	}

	return result
}

// ConfigValue returns [Placeholder], if value of the config key is a secret, and
// value otherwise.
func ConfigValue(key string, value string) string {
	if value == "" {
		return value
	}

	if IsSecretKey(key) || strings.Contains(value, "PRIVATE KEY-----") {
		return Placeholder
	}

	return value
}

// IsSecretKey reports whether the value of key is a secret.
func IsSecretKey(key string) bool {
	return secretKeyPattern.MatchString(key) && !publicKeyPattern.MatchString(key)
}

// isSecretValue keeps flags and numbers, e.g. whether the recovery keys have been retrieved.
func isSecretValue(v any) bool {
	switch value := v.(type) {
	case string:
		return value != ""

	case []any:
		return len(value) > 0

	case map[string]any:
		return len(value) > 0

	default:
		return false
	}
}

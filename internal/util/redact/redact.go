// Package redact replaces secrets in JSON values and text.
package redact

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/FuturFusion/operations-center/shared/api"
)

// Placeholder replaces a secret value.
const Placeholder = api.Redacted

// secretKeyPattern matches the keys of secret values.
var secretKeyPattern = regexp.MustCompile(`(?i)(password|secret|token|hmac|private_key|client_key|server_key|platform_key|api_key|access_key|tls_.*_key|recovery_keys|encryption_key|auth_key|setup_key|preshared_key|keyring|(^|\.)key$|^cloud-init\.(user|vendor)-data$|^user\.(user|vendor)-data$|^environment\.|^acme\.provider\.environment$|^provider_environment$|^systemd\.credential(-binary)?\.)`)

// publicKeyPattern matches the keys of values, which are kept, although they match secretKeyPattern.
var publicKeyPattern = regexp.MustCompile(`(?i)(_expiry|_status)$`)

// uuidPattern allows any character before the UUID, because uuid.Parse accepts, for example, a leading quote.
const uuidPattern = `.?[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}`

// tokenURLPattern matches a registration token in the path or the query of a URL, e.g. in the URL of an installation media.
// It matches the token by its position, since uuid.Parse accepts more than the canonical format.
// JSON can escape the slash and the ampersand.
var tokenURLPattern = regexp.MustCompile(
	`((?:\\?/)+` + percentEncoded("provisioning") + `(?:\\?/)+` + percentEncoded("tokens") + `(?:\\?/)+)(` + uuidPattern + `|[^/?#\s"\\]+)` +
		`|((?:^|[?&]|\\u0026)` + percentEncoded("token") + `=)(?:` + uuidPattern + `|[^&#\s"\\]+)`,
)

// tokenTextPattern matches the UUID of a registration token in a message, e.g. of an error, or in the filename of a pre-seeded image.
var tokenTextPattern = regexp.MustCompile(`(?i)(\btoken(?: \w+){0,2}[ \\"]+|\bpre-seed-)[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}`)

// percentEncoded returns a pattern that matches text with any of its characters percent-encoded.
func percentEncoded(text string) string {
	var pattern strings.Builder
	for _, char := range []byte(text) {
		fmt.Fprintf(&pattern, "(?:%c|%%(?i:%02x))", char, char)
	}

	return pattern.String()
}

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

// Value replaces the secrets in v in place and returns v. v is a value decoded
// from JSON.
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
		return text(value)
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

// ConfigValue returns [Placeholder] if value of the config key is a secret.
// Otherwise it returns value with the tokens in URLs and messages replaced.
func ConfigValue(key string, value string) string {
	if value == "" {
		return value
	}

	if IsSecretKey(key) {
		return Placeholder
	}

	return text(value)
}

// text replaces the secrets in value that are identified by their format.
func text(value string) string {
	// Catches private keys stored under arbitrary keys, e.g. user.*.
	if strings.Contains(value, "PRIVATE KEY-----") {
		return Placeholder
	}

	value = tokenTextPattern.ReplaceAllString(value, "${1}"+Placeholder)

	return tokenURLPattern.ReplaceAllStringFunc(value, func(match string) string {
		groups := tokenURLPattern.FindStringSubmatch(match)
		path, token, query := groups[1], groups[2], groups[3]

		// The location of a pre-seeded image has no token.
		if token == "image" {
			return match
		}

		return path + query + Placeholder
	})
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

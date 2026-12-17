package api

// Redacted replaces a secret value in a response to a caller that must not see
// the secret. Operations Center rejects a request that contains Redacted as the
// value of a secret.
const Redacted = "[REDACTED]"

// redactString returns Redacted, if value is not empty.
func redactString(value string) string {
	if value == "" {
		return value
	}

	return Redacted
}

package api

// Redacted replaces a secret value in a response to a caller, who must not see
// the secret. A request, which contains Redacted as the value of a secret, is
// rejected.
const Redacted = "[REDACTED]"

// redactString returns Redacted, if value is not empty.
func redactString(value string) string {
	if value == "" {
		return value
	}

	return Redacted
}

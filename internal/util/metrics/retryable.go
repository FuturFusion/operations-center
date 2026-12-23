package metrics

import (
	"strconv"
)

// RetryableLabel returns the value of the retryable label for err. The value
// is "true" if IsRetryable reports err as retryable and "false" otherwise.
func RetryableLabel(err error) string {
	return strconv.FormatBool(IsRetryable(err))
}

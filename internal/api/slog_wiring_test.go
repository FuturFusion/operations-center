package api_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const certificateRepoConstructor = modulePath + "/internal/system/repo/middleware.NewCertificateRepoWithMetrics"

var slogConstructorRegexp = regexp.MustCompile(`^New\w+WithSlog$`)

func TestSlogDecoratorsWired(t *testing.T) {
	t.Parallel()

	// Setup
	// .mockery-slog.yaml excludes these interfaces, because they handle secrets.
	wantWithoutSlog := map[string]int{
		// The membership service and the system service have their own ACME port.
		acmeConstructor:            2,
		certificateRepoConstructor: 1,
	}

	// Run test
	defined, calls := parseConstructors(t, slogConstructorRegexp)

	// Assert
	require.NotEmpty(t, defined, "the code base contains generated slog decorators")
	require.Empty(t, uncalledConstructors(defined, calls), "wire each decorator in the daemon or exclude its interface in .mockery-slog.yaml, otherwise its component never logs")
	require.Equal(t, wantWithoutSlog, metricsWithoutSlog(calls), "nest each metrics decorator directly in its slog decorator, otherwise its calls are not logged")
}

func uncalledConstructors(defined []string, calls []constructorCall) []string {
	called := map[string]bool{}
	for _, call := range calls {
		called[call.name] = true
	}

	var uncalled []string
	for _, constructor := range defined {
		if !called[constructor] {
			uncalled = append(uncalled, constructor)
		}
	}

	return uncalled
}

// metricsWithoutSlog counts the metrics decorators that are not nested directly in their slog decorator.
func metricsWithoutSlog(calls []constructorCall) map[string]int {
	counts := countMetricsCalls(calls)
	for _, call := range calls {
		base, ok := strings.CutSuffix(call.name, "WithSlog")
		if !ok || len(call.args) == 0 || call.args[0] != base+"WithMetrics" {
			continue
		}

		counts[call.args[0]]--
		if counts[call.args[0]] == 0 {
			delete(counts, call.args[0])
		}
	}

	return counts
}

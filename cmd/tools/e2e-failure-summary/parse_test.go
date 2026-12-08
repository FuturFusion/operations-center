package main

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The runner in this workspace created the fixtures.
const workspace = "/home/runner/work/operations-center/operations-center"

func notEqual(expected string, actual string) string {
	return "Not equal: \nexpected: " + expected + "\nactual  : " + actual
}

// notEqualLines is the error of the parallel tests. They compare three lines
// of "a" with three lines of actual.
func notEqualLines(actual string) string {
	return notEqual(`"a\na\na\n"`, `"`+actual+`\n`+actual+`\n`+actual+`\n"`) +
		"\n\nDiff:\n--- Expected\n+++ Actual\n@@ -1,4 +1,4 @@\n-a\n-a\n-a\n+" + actual + "\n+" + actual + "\n+" + actual
}

func readFixture(t *testing.T, name string) string {
	t.Helper()

	content, err := os.ReadFile("testdata/" + name)
	require.NoError(t, err, "read the fixture %s", name)

	return string(content)
}

func TestParse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string

		assertErr require.ErrorAssertionFunc
		want      report
	}{
		{
			name:  "failures - parallel tests, parents, EventuallyWithT and a long line",
			input: readFixture(t, "failures.json"),

			assertErr: require.NoError,
			want: report{
				Events: 184,
				Tests: []failedTest{
					{
						Name:       "TestPlainError",
						Duration:   "0.00s",
						Assertions: nil,
					},
					{
						Name:     "TestLongMessage",
						Duration: "0.00s",
						Assertions: []assertion{
							{Location: workspace + "/e2e_tests/x_test.go:20", Error: notEqual("1", "2"), Messages: strings.Repeat("x", 5000)},
						},
					},
					{
						Name:     "TestParentOwn/sub",
						Duration: "0.00s",
						Assertions: []assertion{
							{Location: workspace + "/e2e_tests/x_test.go:26", Error: notEqual("5", "6"), Messages: "check the subtest"},
						},
					},
					{
						Name:     "TestParentOwn",
						Duration: "0.00s",
						Assertions: []assertion{
							{Location: workspace + "/e2e_tests/x_test.go:24", Error: notEqual("3", "4"), Messages: "check the parent"},
						},
					},
					{
						Name:     "TestParentOnlySub/sub",
						Duration: "0.00s",
						Assertions: []assertion{
							{Location: workspace + "/e2e_tests/x_test.go:32", Error: notEqual("7", "8"), Messages: "check the only subtest"},
						},
					},
					{
						Name:     "TestEventually",
						Duration: "0.05s",
						Assertions: []assertion{
							{
								Location: workspace + "/e2e_tests/x_test.go:38",
								Error:    notEqual(`"ready"`, `"pending"`) + "\n\nDiff:\n--- Expected\n+++ Actual\n@@ -1 +1 @@\n-ready\n+pending",
								Messages: "check the state",
							},
							{Location: workspace + "/e2e_tests/x_test.go:37", Error: "Condition never satisfied", Messages: ""},
						},
					},
					{
						Name:     "TestParallelA",
						Duration: "0.00s",
						Assertions: []assertion{
							{Location: workspace + "/e2e_tests/x_test.go:50", Error: notEqualLines("b"), Messages: "check b"},
							{Location: workspace + "/e2e_tests/x_test.go:50", Error: notEqualLines("b"), Messages: "check b"},
						},
					},
					{
						Name:     "TestParallelB",
						Duration: "0.00s",
						Assertions: []assertion{
							{Location: workspace + "/e2e_tests/x_test.go:50", Error: notEqualLines("c"), Messages: "check c"},
							{Location: workspace + "/e2e_tests/x_test.go:50", Error: notEqualLines("c"), Messages: "check c"},
						},
					},
				},
				Panic: "",
			},
		},
		{
			name:  "timeout - a running test with a failed assertion",
			input: readFixture(t, "timeout.json"),

			assertErr: require.NoError,
			want: report{
				Events: 21,
				Tests: []failedTest{
					{
						Name:     "TestHang",
						Duration: didNotFinish,
						Assertions: []assertion{
							{Location: workspace + "/e2e_tests/y_test.go:11", Error: notEqual("1", "2"), Messages: "check before the hang"},
						},
					},
				},
				Panic: "panic: test timed out after 2s\n\trunning tests:\n\t\tTestHang (2s)",
			},
		},
		{
			name: "timeout - a running test without a failed assertion",
			input: `{"Action":"run","Test":"TestHang"}
{"Action":"output","Test":"TestHang","Output":"panic: test timed out after 2s\n"}
{"Action":"fail"}
`,

			assertErr: require.NoError,
			want: report{
				Events: 3,
				Tests:  nil,
				Panic:  "panic: test timed out after 2s",
			},
		},
		{
			name:  "no output",
			input: "",

			assertErr: require.NoError,
			want: report{
				Events: 0,
				Tests:  nil,
				Panic:  "",
			},
		},
		{
			name: "build failure - the package fails without a test",
			input: `{"Action":"output","Output":"FAIL\tgithub.com/FuturFusion/operations-center/e2e_tests [build failed]\n"}
{"Action":"fail"}
`,

			assertErr: require.NoError,
			want: report{
				Events: 2,
				Tests:  nil,
				Panic:  "",
			},
		},
		{
			name:  "error - invalid event",
			input: "not json\n",

			assertErr: require.Error,
			want:      report{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := parse(strings.NewReader(tc.input))

			tc.assertErr(t, err, "parse the events")
			require.Equal(t, tc.want, got, "report of the events")
		})
	}
}

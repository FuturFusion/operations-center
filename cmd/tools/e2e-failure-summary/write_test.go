package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var (
	failedInWorkspace = failedTest{
		Name:     "TestA/sub,1",
		Duration: "1.50s",
		Assertions: []assertion{
			{Location: workspace + "/e2e_tests/a_test.go:12", Error: "Not equal: \nexpected: 1\nactual  : 2", Messages: "100% done"},
			{Location: workspace + "/e2e_tests/a_test.go:13", Error: "Condition never satisfied", Messages: ""},
		},
	}

	failedOutsideWorkspace = failedTest{
		Name:     "TestB",
		Duration: didNotFinish,
		Assertions: []assertion{
			{Location: "/usr/lib/go/src/testing/testing.go:10", Error: "Should be true", Messages: ""},
		},
	}

	failedWithoutAssertion = failedTest{
		Name:       "TestC",
		Duration:   "0.00s",
		Assertions: nil,
	}
)

func failedTests(count int) []failedTest {
	tests := make([]failedTest, 0, count)
	for i := range count {
		tests = append(tests, failedTest{Name: fmt.Sprintf("Test%d", i), Duration: "0.00s", Assertions: nil})
	}

	return tests
}

func TestWriteSummary(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		result report

		want string
	}{
		{
			name: "failed tests and a panic",
			result: report{
				Events: 10,
				Tests:  []failedTest{failedInWorkspace, failedOutsideWorkspace, failedWithoutAssertion},
				Panic:  "panic: test timed out after 2s\n\trunning tests:\n\t\tTestB (2s)",
			},

			want: "### E2E tests\n\n" +
				"- `TestA/sub,1` (1.50s) at `e2e_tests/a_test.go:12`\n\n" +
				"  ~~~text\n  Error: Not equal: \n  expected: 1\n  actual  : 2\n  Messages: 100% done\n  Error: Condition never satisfied\n  ~~~\n\n" +
				"- `TestB` (did not finish) at `/usr/lib/go/src/testing/testing.go:10`\n\n" +
				"  ~~~text\n  Error: Should be true\n  ~~~\n\n" +
				"- `TestC` (0.00s)\n\n" +
				"  ~~~text\n  No testify assertion found. See the log.\n  ~~~\n\n" +
				"- Panic:\n\n" +
				"  ~~~text\n  panic: test timed out after 2s\n  \trunning tests:\n  \t\tTestB (2s)\n  ~~~\n\n",
		},
		{
			name: "long assertion - shortened",
			result: report{
				Events: 3,
				Tests: []failedTest{{
					Name:       "TestLong",
					Duration:   "0.00s",
					Assertions: []assertion{{Location: "", Error: strings.Repeat("e", 600), Messages: strings.Repeat("m", 400)}},
				}},
				Panic: "",
			},

			want: "### E2E tests\n\n" +
				"- `TestLong` (0.00s)\n\n" +
				"  ~~~text\n  Error: " + strings.Repeat("e", 500) + " [...]\n  Messages: " + strings.Repeat("m", 300) + " [...]\n  ~~~\n\n",
		},
		{
			name: "go test failed without a failed test",
			result: report{
				Events: 2,
				Tests:  nil,
				Panic:  "",
			},

			want: "### E2E tests\n\ngo test failed, but no failed test was found. See the log.\n",
		},
		{
			name: "no output",
			result: report{
				Events: 0,
				Tests:  nil,
				Panic:  "",
			},

			want: "### E2E tests\n\nNo test output.\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var got strings.Builder

			err := writeSummary(&got, "E2E tests", workspace, tc.result)

			require.NoError(t, err, "write the summary")
			require.Equal(t, tc.want, got.String(), "summary of the report")
		})
	}
}

func TestWriteAnnotations(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		result report

		want string
	}{
		{
			name: "failed tests and a panic - escaped, only a path in the workspace links to a file",
			result: report{
				Events: 10,
				Tests:  []failedTest{failedInWorkspace, failedOutsideWorkspace, failedWithoutAssertion},
				Panic:  "panic: test timed out after 2s\n\trunning tests:\n\t\tTestB (2s)",
			},

			want: "::error title=FAIL%3A TestA/sub%2C1,file=e2e_tests/a_test.go,line=12::Error: Not equal: %0Aexpected: 1%0Aactual  : 2%0AMessages: 100%25 done%0AError: Condition never satisfied\n" +
				"::error title=FAIL%3A TestB::Error: Should be true\n" +
				"::error title=FAIL%3A TestC::No testify assertion found. See the log.\n" +
				"::error title=E2E tests%3A panic::panic: test timed out after 2s%0A\trunning tests:%0A\t\tTestB (2s)\n",
		},
		{
			name: "more failed tests than annotations",
			result: report{
				Events: 30,
				Tests:  failedTests(10),
				Panic:  "",
			},

			want: "::error title=FAIL%3A Test0::No testify assertion found. See the log.\n" +
				"::error title=FAIL%3A Test1::No testify assertion found. See the log.\n" +
				"::error title=FAIL%3A Test2::No testify assertion found. See the log.\n" +
				"::error title=FAIL%3A Test3::No testify assertion found. See the log.\n" +
				"::error title=FAIL%3A Test4::No testify assertion found. See the log.\n" +
				"::error title=FAIL%3A Test5::No testify assertion found. See the log.\n" +
				"::error title=FAIL%3A Test6::No testify assertion found. See the log.\n" +
				"::error title=FAIL%3A Test7::No testify assertion found. See the log.\n" +
				"::error title=E2E tests::2 more failed tests. See the step summary.\n",
		},
		{
			name: "go test failed without a failed test",
			result: report{
				Events: 2,
				Tests:  nil,
				Panic:  "",
			},

			want: "::error title=E2E tests::go test failed, but no failed test was found. See the log.\n",
		},
		{
			name: "no output",
			result: report{
				Events: 0,
				Tests:  nil,
				Panic:  "",
			},

			want: "::warning title=E2E tests::No test output.\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var got strings.Builder

			err := writeAnnotations(&got, "E2E tests", workspace, tc.result)

			require.NoError(t, err, "write the annotations")
			require.Equal(t, tc.want, got.String(), "annotations of the report")
		})
	}
}

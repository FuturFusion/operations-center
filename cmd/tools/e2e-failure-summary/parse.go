package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// didNotFinish replaces the duration of a test that was still running at the
// timeout.
const didNotFinish = "did not finish"

// maxPanicLines limits the lines after the panic line. A timeout panic lists
// the running tests there.
const maxPanicLines = 10

var (
	// A testify field line looks like "        \tError:      \tvalue".
	fieldPattern = regexp.MustCompile(`^ *\t([A-Za-z][A-Za-z ]*):\s*\t(.*)$`)
	// A continuation line of a testify field has no label.
	continuationPattern = regexp.MustCompile(`^ *\t +\t(.*)$`)
	failPattern         = regexp.MustCompile(`^\s*--- FAIL: (\S+) \(([^)]*)\)`)
)

type event struct {
	Action string
	Test   string
	Output string
}

type assertion struct {
	Location string
	Error    string
	Messages string
}

type failedTest struct {
	Name       string
	Duration   string
	Assertions []assertion
}

type report struct {
	Events int
	Tests  []failedTest
	Panic  string
}

func parse(r io.Reader) (report, error) {
	var result report

	// test2json assigns every output line to its test. This keeps the output
	// of parallel tests apart. Keep the output of every test, in the order of
	// the first output.
	var names []string
	output := map[string]*strings.Builder{}

	var started []string
	var failed []string
	finished := map[string]bool{}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, 1024*1024)
	for scanner.Scan() {
		var e event
		err := json.Unmarshal(scanner.Bytes(), &e)
		if err != nil {
			return report{}, fmt.Errorf("Failed to decode the test2json event %q: %w", scanner.Text(), err)
		}

		result.Events++

		switch e.Action {
		case "output":
			_, ok := output[e.Test]
			if !ok {
				names = append(names, e.Test)
				output[e.Test] = &strings.Builder{}
			}

			// test2json splits long lines into several events.
			output[e.Test].WriteString(e.Output)

		case "run":
			started = append(started, e.Test)

		case "pass", "skip":
			finished[e.Test] = true

		case "fail":
			if e.Test == "" {
				continue
			}

			finished[e.Test] = true
			failed = append(failed, e.Test)
		}
	}

	err := scanner.Err()
	if err != nil {
		return report{}, fmt.Errorf("Failed to read the test2json events: %w", err)
	}

	lines := map[string][]string{}
	durations := map[string]string{}
	for _, name := range names {
		lines[name] = strings.Split(output[name].String(), "\n")

		for _, line := range lines[name] {
			// test2json reads no duration from "go test -v" output.
			match := failPattern.FindStringSubmatch(line)
			if match != nil {
				durations[match[1]] = match[2]
			}
		}

		if result.Panic == "" {
			result.Panic = panicText(lines[name])
		}
	}

	var candidates []failedTest
	for _, name := range failed {
		candidates = append(candidates, failedTest{
			Name:       name,
			Duration:   durations[name],
			Assertions: parseAssertions(lines[name]),
		})
	}

	// A test that runs when the test binary times out has no result. Report
	// it only if it has failed assertions.
	for _, name := range started {
		assertions := parseAssertions(lines[name])
		if finished[name] || len(assertions) == 0 {
			continue
		}

		candidates = append(candidates, failedTest{
			Name:       name,
			Duration:   didNotFinish,
			Assertions: assertions,
		})
	}

	// A parent test fails if a subtest fails. Report the parent only if it
	// has failed assertions of its own.
	for _, test := range candidates {
		hasFailedSubtest := slices.ContainsFunc(candidates, func(other failedTest) bool {
			return strings.HasPrefix(other.Name, test.Name+"/")
		})

		if hasFailedSubtest && len(test.Assertions) == 0 {
			continue
		}

		result.Tests = append(result.Tests, test)
	}

	return result, nil
}

func parseAssertions(lines []string) []assertion {
	var assertions []assertion

	inBlock := false
	field := ""
	for _, line := range lines {
		// go test adds these lines when the output switches to another test.
		if strings.HasPrefix(line, "=== ") {
			continue
		}

		// A block of fields starts with "Error Trace". The "Test" field does
		// not start it, because the assertions of EventuallyWithT have none.
		match := fieldPattern.FindStringSubmatch(line)
		if match != nil && match[1] == "Error Trace" {
			assertions = append(assertions, assertion{Location: match[2]})
			inBlock = true
			field = match[1]
			continue
		}

		if !inBlock {
			continue
		}

		current := &assertions[len(assertions)-1]

		if match != nil {
			field = match[1]
			switch field {
			case "Error":
				current.Error = match[2]

			case "Messages":
				current.Messages = match[2]
			}

			continue
		}

		continuation := continuationPattern.FindStringSubmatch(line)
		if continuation == nil {
			inBlock = false
			continue
		}

		switch field {
		case "Error":
			current.Error += "\n" + continuation[1]

		case "Messages":
			current.Messages += "\n" + continuation[1]
		}
	}

	for i := range assertions {
		assertions[i].Error = strings.TrimRight(assertions[i].Error, " \t\n")
		assertions[i].Messages = strings.TrimRight(assertions[i].Messages, " \t\n")
	}

	return assertions
}

func panicText(lines []string) string {
	start := slices.IndexFunc(lines, func(line string) bool {
		return strings.HasPrefix(line, "panic: ")
	})

	if start < 0 {
		return ""
	}

	end := start + 1
	for end < len(lines) && end <= start+maxPanicLines && strings.HasPrefix(lines[end], "\t") {
		end++
	}

	return strings.Join(lines[start:end], "\n")
}

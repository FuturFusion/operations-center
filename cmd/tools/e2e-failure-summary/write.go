package main

import (
	"fmt"
	"io"
	"strings"
)

const (
	// GitHub shows at most 10 error annotations per step. Keep room for the
	// annotation of the remaining tests and the one of a panic.
	maxAnnotations = 8

	// Keep annotations and the summary short. Some log lines are very long.
	maxErrorLength    = 500
	maxMessagesLength = 300
	maxTextLength     = 2000

	noAssertion = "No testify assertion found. See the log."
	noTest      = "go test failed, but no failed test was found. See the log."
)

func writeSummary(w io.Writer, title string, workspace string, result report) error {
	var b strings.Builder

	fmt.Fprintf(&b, "### %s\n\n", title)

	if result.Events == 0 {
		b.WriteString("No test output.\n")
	}

	for _, test := range result.Tests {
		fmt.Fprintf(&b, "- `%s` (%s)", test.Name, test.Duration)

		location := relativeLocation(test, workspace)
		if location != "" {
			fmt.Fprintf(&b, " at `%s`", location)
		}

		b.WriteString("\n\n")
		writeCodeBlock(&b, text(test))
	}

	if result.Panic != "" {
		b.WriteString("- Panic:\n\n")
		writeCodeBlock(&b, shorten(result.Panic, maxTextLength))
	}

	if result.Events > 0 && len(result.Tests) == 0 && result.Panic == "" {
		fmt.Fprintln(&b, noTest)
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func writeAnnotations(w io.Writer, title string, workspace string, result report) error {
	var b strings.Builder

	if result.Events == 0 {
		fmt.Fprintf(&b, "::warning title=%s::No test output.\n", escapeProperty(title))
	}

	for i, test := range result.Tests {
		if i == maxAnnotations {
			fmt.Fprintf(&b, "::error title=%s::%d more failed tests. See the step summary.\n", escapeProperty(title), len(result.Tests)-maxAnnotations)
			break
		}

		fileProperty := ""
		// Only a path inside the repository links the annotation to the code.
		file, line, ok := strings.Cut(relativeLocation(test, workspace), ":")
		if ok && !strings.HasPrefix(file, "/") {
			fileProperty = ",file=" + escapeProperty(file) + ",line=" + escapeProperty(line)
		}

		fmt.Fprintf(&b, "::error title=%s%s::%s\n", escapeProperty("FAIL: "+test.Name), fileProperty, escapeData(text(test)))
	}

	if result.Panic != "" {
		fmt.Fprintf(&b, "::error title=%s::%s\n", escapeProperty(title+": panic"), escapeData(shorten(result.Panic, maxTextLength)))
	}

	// The tool runs only if go test failed. A killed test binary leaves no
	// failed test in the output.
	if result.Events > 0 && len(result.Tests) == 0 && result.Panic == "" {
		fmt.Fprintf(&b, "::error title=%s::%s\n", escapeProperty(title), noTest)
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func text(test failedTest) string {
	if len(test.Assertions) == 0 {
		return noAssertion
	}

	parts := make([]string, 0, len(test.Assertions))
	for _, a := range test.Assertions {
		part := "Error: " + shorten(a.Error, maxErrorLength)
		if a.Messages != "" {
			part += "\nMessages: " + shorten(a.Messages, maxMessagesLength)
		}

		parts = append(parts, part)
	}

	return shorten(strings.Join(parts, "\n"), maxTextLength)
}

func relativeLocation(test failedTest, workspace string) string {
	if len(test.Assertions) == 0 {
		return ""
	}

	location := test.Assertions[0].Location
	relative, ok := strings.CutPrefix(location, workspace+"/")
	if ok {
		return relative
	}

	return location
}

func writeCodeBlock(b *strings.Builder, s string) {
	b.WriteString("  ~~~text\n")
	for line := range strings.SplitSeq(s, "\n") {
		fmt.Fprintf(b, "  %s\n", line)
	}

	b.WriteString("  ~~~\n\n")
}

func shorten(s string, maxLength int) string {
	runes := []rune(s)
	if len(runes) <= maxLength {
		return s
	}

	return string(runes[:maxLength]) + " [...]"
}

func escapeData(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(s)
}

func escapeProperty(s string) string {
	return strings.NewReplacer(":", "%3A", ",", "%2C").Replace(escapeData(s))
}

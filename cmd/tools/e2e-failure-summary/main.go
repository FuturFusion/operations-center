// Command e2e-failure-summary summarizes the failed tests of the E2E tests.
//
// It reads the events of "go tool test2json" from stdin. It prints one GitHub
// error annotation per failed test to stdout. It appends a Markdown summary to
// the file in GITHUB_STEP_SUMMARY. Without GITHUB_STEP_SUMMARY, it prints the
// summary to stdout.
//
// The full log is very long. The summary makes the failures easy to find.
//
// Usage:
//
//	go tool test2json < e2e_tests.out | go run ./cmd/tools/e2e-failure-summary <title>
package main

import (
	"fmt"
	"io"
	"os"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "Usage: go tool test2json < <go test -v output> | e2e-failure-summary <title>")
		os.Exit(2)
	}

	err := run(os.Args[1])
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e-failure-summary: %v\n", err)
		os.Exit(1)
	}
}

func run(title string) error {
	result, err := parse(os.Stdin)
	if err != nil {
		return err
	}

	// GitHub links an annotation to a file only by a path relative to the
	// repository.
	workspace := os.Getenv("GITHUB_WORKSPACE")
	if workspace == "" {
		workspace, err = os.Getwd()
		if err != nil {
			return fmt.Errorf("Failed to get the working directory: %w", err)
		}
	}

	var summary io.Writer = os.Stdout

	summaryPath := os.Getenv("GITHUB_STEP_SUMMARY")
	if summaryPath != "" {
		f, err := os.OpenFile(summaryPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) //nolint:forbidigo
		if err != nil {
			return fmt.Errorf("Failed to open the step summary: %w", err)
		}

		defer f.Close()

		summary = f
	}

	err = writeSummary(summary, title, workspace, result)
	if err != nil {
		return fmt.Errorf("Failed to write the step summary: %w", err)
	}

	err = writeAnnotations(os.Stdout, title, workspace, result)
	if err != nil {
		return fmt.Errorf("Failed to write the annotations: %w", err)
	}

	return nil
}

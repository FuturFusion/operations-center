# Legal

 - All contributions to this repository must be compatible with the Apache 2.0 license.
 - Specifically (but not limited to), contributions cannot include code licensed under the terms of the GPL, AGPL or LGPL licenses.
 - Only human beings are allowed to sign the Developer Certificate of Ownership (DCO / Signed-off-by).
 - Only human beings can ever be credited within commit messages.

# Formatting

 - Code comments should be no longer than one line, unless they are required to cover complex unintuitive logic.
 - Commit messages should similarly be kept as short and to the point as possible, no need to summarize the whole issue.
 - We don't use the define and test one line `if` syntax, instead splitting definition and testing across two lines.

# Architecture

- Layer rules and type placement: `doc/development/architecture-rules.md`.
- Rules for code that runs in an Operations Center cluster: `doc/development/operations-center-clustering.md`.

# Error handling

 - User facing errors are reported with `domain.NewErrorf`, which carries the kind, the message for the user and optionally a reason, a hint and details.
 - An error is either returned or logged, never both. A failed request is logged once by the response middleware.
 - See `doc/development/error-handling.md` for the conventions.
 - `make lint` runs `cmd/tools/domain-errors`, which reports the places not following them. An error, which is internal by design, says so with a `//domain-errors:internal <why>` comment on the line above.

# Documentation and user-facing text

 - The rules for all user-facing text (docs, CLI help, web UI, REST API descriptions) and code comments are in `doc/development/writing-style.md`.
 - Use the terms from `doc/reference/glossary.md`. Add new terms there.
 - Use simple American English, short sentences and the active voice. Do not use dashes as punctuation.
 - Use sentence case in the web UI, except for product and feature names.
 - A change that affects users updates the docs, the CLI help and the web UI text in the same commit.

# Testing / validation

 - The commit structure described in `CONTRIBUTING.md` should generally be followed.
 - All branches are expected to pass `make static-analysis` and `go test -v ./...`.
 - Excessive unit tests are generally discouraged.
 - When possible, existing system tests should be extended to cover new features.
 - A full local system test run isn't required prior to contribution, all tests get run in our CI.

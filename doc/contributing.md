% Include content from [../CONTRIBUTING.md](../CONTRIBUTING.md)
```{include} ../CONTRIBUTING.md
```

## Build locally

To build Operations Center, you need:

* A recent Go toolchain.
* cowsql and raft for the daemon. Run `make deps` to build them. `make deps`
  prints the environment variables that you need to build or run the daemon
  without `make`. Or set `COWSQL_AUTO_DEPS=1` to let `make` build them.
* Node.js and `yarn` for the web UI.
* OpenTofu for `make static-analysis`.

The development container in `.devcontainer/` provides a ready build
environment.

To build the daemon for the host platform and the CLI for all supported
platforms:

    make

To build the web UI:

    make build-ui

The daemon is `bin/operations-centerd`. The CLI binaries are
`bin/operations-center.<os>.<arch>`, for example
`bin/operations-center.linux.amd64`.

The daemon stores its data in `/var/lib/operations-center` by default. The
environment variable `OPERATIONS_CENTER_DIR` overrides this directory.

## Test

To run the tests:

    make test

## Static analysis

To run the static analysis tools:

    make static-analysis

To run only the lint checks:

    make lint

## Go tools

Third-party Go tools have their own module in `tools/go.mod`. This keeps their
dependencies out of the `go.mod` of Operations Center. To run a tool:

    go tool -modfile=tools/go.mod <tool>

To update the tools:

    make update-tools

The tools `generate-database` and `goimports` stay in the main `go.mod`, since
Operations Center depends on their modules anyway.

## Documentation

To build the documentation, check it and view it locally:

    make doc
    make doc-lint
    make doc-spellcheck
    make doc-serve

See the [Development](development.md) section for the architecture and the
writing style.

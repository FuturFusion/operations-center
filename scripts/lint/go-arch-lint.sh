#!/bin/sh -eu

# Checks the layer rules of .go-arch-lint.yml. See doc/development/architecture-rules.md.

cd "$(dirname "$0")/../.."
go tool -modfile=tools/go.mod go-arch-lint check --project-path .

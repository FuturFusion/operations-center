#!/bin/sh -eu

go generate ./...

if [ -n "$(git status --porcelain -- '**/*_gen.go' '**/*_gen_test.go' '**/*_gen.tsx' '**/*_gen.d.ts' '**/*.mapper.go' 'doc/reference/settings_log_components.md' 'doc/reference/settings_metrics_components.md' 'doc/development/server-deployment-states.md' 'doc/development/database-schema-diagram-*.md' 'doc/images/architecture-*.svg')" ]; then
  git status -- '**/*_gen.go' '**/*_gen_test.go' '**/*_gen.tsx' '**/*_gen.d.ts' '**/*.mapper.go' 'doc/reference/settings_log_components.md' 'doc/reference/settings_metrics_components.md' 'doc/development/server-deployment-states.md' 'doc/development/database-schema-diagram-*.md' 'doc/images/architecture-*.svg'
  exit 1
fi

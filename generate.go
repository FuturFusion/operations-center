package tools

//go:generate go run github.com/FuturFusion/operations-center/cmd/tools/generate-inventory

//go:generate go tool -modfile=tools/go.mod mockery --log-level WARN
//go:generate go tool -modfile=tools/go.mod mockery --log-level WARN --config .mockery-slog.yaml
//go:generate go tool -modfile=tools/go.mod mockery --log-level WARN --config .mockery-metrics.yaml
//go:generate go tool -modfile=tools/go.mod mockery --log-level WARN --config .mockery-error-wrapper.yaml

//go:generate go run github.com/FuturFusion/operations-center/cmd/tools/generate-components
//go:generate go run github.com/FuturFusion/operations-center/cmd/tools/generate-deployment-diagram
//go:generate go run github.com/FuturFusion/operations-center/cmd/tools/generate-schema-diagram
//go:generate go run github.com/FuturFusion/operations-center/cmd/tools/generate-filtered-architecture-def
//go:generate go tool -modfile=tools/go.mod go-arch-lint graph --arch-file .go-arch-lint-overview_gen.yml --out doc/images/architecture-daemon.svg --focus daemon
//go:generate go tool -modfile=tools/go.mod go-arch-lint graph --arch-file .go-arch-lint-overview_gen.yml --out doc/images/architecture-cli.svg --focus cli
//go:generate go run github.com/FuturFusion/operations-center/cmd/tools/normalize-svg-font doc/images/architecture-daemon.svg doc/images/architecture-cli.svg

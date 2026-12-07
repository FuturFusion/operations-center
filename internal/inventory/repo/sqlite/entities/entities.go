package entities

//go:generate go run github.com/lxc/incus/v7/cmd/generate-database db mapper generate -b mapper_boilerplate.go -p "github.com/FuturFusion/operations-center/internal/inventory/repo/sqlite/entities" -p "github.com/FuturFusion/operations-center/internal/inventory" -p "github.com/FuturFusion/operations-center/internal/provisioning"
//go:generate go run github.com/FuturFusion/operations-center/cmd/tools/generate-format *.mapper.go

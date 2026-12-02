package entities

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/FuturFusion/operations-center/internal/provisioning"
)

// Code generation directives.
//
//generate-database:mapper target token_seed.mapper.go
//generate-database:mapper reset
//
//generate-database:mapper stmt -e token_seed objects
//generate-database:mapper stmt -e token_seed objects-by-Token
//generate-database:mapper stmt -e token_seed objects-by-Name-and-Token
//generate-database:mapper stmt -e token_seed id
//generate-database:mapper stmt -e token_seed create
//generate-database:mapper stmt -e token_seed update
//generate-database:mapper stmt -e token_seed delete-by-Name-and-Token
//
//generate-database:mapper method -e token_seed ID
//generate-database:mapper method -e token_seed Exists
//generate-database:mapper method -e token_seed GetOne
//generate-database:mapper method -e token_seed GetMany
//generate-database:mapper method -e token_seed Create
//generate-database:mapper method -e token_seed Update
//generate-database:mapper method -e token_seed DeleteOne-by-Name-and-Token

type TokenSeedFilter struct {
	Name  *string
	Token *uuid.UUID
}

// The query does not read the seeds, because it runs for every request of a
// seed image.
var tokenSeedImageAccess = RegisterStmt(`
SELECT tokens_seeds.public, tokens_seeds.image_revision
  FROM tokens_seeds
  JOIN tokens ON tokens_seeds.token_id = tokens.id
  WHERE tokens.uuid = ? AND tokens_seeds.name = ?
`)

// GetTokenSeedImageAccess returns whether the images of the token seed may be
// served without authorization and their image revision.
func GetTokenSeedImageAccess(ctx context.Context, db dbtx, token uuid.UUID, name string) (_ provisioning.TokenSeedImageAccess, _err error) {
	defer func() {
		_err = mapErr(_err, "Token_seed")
	}()

	// The prepared statement is shared. The transaction closes its copy.
	stmt, err := StmtContext(ctx, db, tokenSeedImageAccess) //nolint:sqlclosecheck
	if err != nil {
		return provisioning.TokenSeedImageAccess{}, fmt.Errorf("Failed to get \"tokenSeedImageAccess\" prepared statement: %w", err)
	}

	var access provisioning.TokenSeedImageAccess

	err = stmt.QueryRowContext(ctx, token, name).Scan(&access.Public, &access.ImageRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return provisioning.TokenSeedImageAccess{}, ErrNotFound
	}

	if err != nil {
		return provisioning.TokenSeedImageAccess{}, fmt.Errorf("Failed to get the image access of \"tokens_seeds\": %w", err)
	}

	return access, nil
}

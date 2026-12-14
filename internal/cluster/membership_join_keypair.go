package cluster

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"

	incustls "github.com/lxc/incus/v7/shared/tls"

	"github.com/FuturFusion/operations-center/internal/util/file"
	"github.com/FuturFusion/operations-center/internal/util/logger"
)

// joinKeypairFilename stores the keypair of a join until the join succeeds.
// The leader binds a join token to the first certificate presented with it, so a retry must present the same one.
const joinKeypairFilename = "join-keypair.json"

type storedJoinKeypair struct {
	// TokenHash is the SHA-256 hash of the secret of the join token, so the secret is not stored.
	TokenHash   string `json:"token_hash"`
	Certificate string `json:"certificate"`
	Key         string `json:"key"`
}

// joinKeypair returns the keypair stored for the join token with secret.
// It generates and stores a new keypair if none is stored for this token.
func (m *membership) joinKeypair(ctx context.Context, secret string) (certPEM []byte, keyPEM []byte, _ error) {
	sum := sha256.Sum256([]byte(secret))
	tokenHash := hex.EncodeToString(sum[:])

	content, err := m.varRoot.ReadFile(joinKeypairFilename)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("Failed to read the keypair of the join: %w", err)
	}

	if err == nil {
		var stored storedJoinKeypair
		err = json.Unmarshal(content, &stored)
		if err != nil {
			slog.WarnContext(ctx, "Replacing the invalid keypair of the join", logger.Err(err))
		}

		if err == nil && stored.TokenHash == tokenHash {
			return []byte(stored.Certificate), []byte(stored.Key), nil
		}
	}

	certPEM, keyPEM, err = incustls.GenerateMemCert(false, true)
	if err != nil {
		return nil, nil, fmt.Errorf("Failed to generate self-signed server certificate: %w", err)
	}

	content, err = json.Marshal(storedJoinKeypair{TokenHash: tokenHash, Certificate: string(certPEM), Key: string(keyPEM)})
	if err != nil {
		return nil, nil, err
	}

	err = file.WriteFileAtomicIn(m.varRoot, joinKeypairFilename, content, 0o600)
	if err != nil {
		return nil, nil, fmt.Errorf("Failed to store the keypair of the join: %w", err)
	}

	return certPEM, keyPEM, nil
}

// removeJoinKeypair removes the stored keypair of a join, once its token is used up.
func (m *membership) removeJoinKeypair(ctx context.Context) {
	err := m.varRoot.Remove(joinKeypairFilename)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.ErrorContext(ctx, "Failed to remove the keypair of the join", logger.Err(err))
	}
}

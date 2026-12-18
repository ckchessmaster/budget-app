package receipts

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/ckchessmaster/budget-app/backend/pkg/crypto"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// VisionConfig is the global receipt-vision configuration loaded from
// receipt_vision_settings. APIKey is plaintext and must only ever exist in the
// worker's memory: never log it, never put it in a Temporal workflow input,
// result, or error string, and never return it through an API response.
type VisionConfig struct {
	Enabled        bool
	BaseURL        string
	Model          string
	APIKey         string
	HasAPIKey      bool
	TimeoutSeconds int
}

// Configured reports whether the settings are complete enough to attempt a
// vision extraction (enabled plus a base URL and a model).
func (c *VisionConfig) Configured() bool {
	return c != nil && c.Enabled &&
		strings.TrimSpace(c.BaseURL) != "" &&
		strings.TrimSpace(c.Model) != ""
}

// LoadVisionConfigTx reads the singleton receipt_vision_settings row and
// decrypts the API key in memory. A missing row (or a vault failure) degrades
// to disabled rather than erroring: vision is opt-in and the local OCR pipeline
// must keep working when the config table is unreachable or the key cannot be
// decrypted.
func LoadVisionConfigTx(ctx context.Context, tx pgx.Tx, vault crypto.Vault) (*VisionConfig, error) {
	cfg := &VisionConfig{}
	var encryptedAPIKey *string
	err := tx.QueryRow(ctx, `
		SELECT enabled, base_url, model, encrypted_api_key, timeout_seconds
		FROM receipt_vision_settings
		WHERE id = 1
	`).Scan(&cfg.Enabled, &cfg.BaseURL, &cfg.Model, &encryptedAPIKey, &cfg.TimeoutSeconds)
	if errors.Is(err, pgx.ErrNoRows) {
		return cfg, nil
	}
	if err != nil {
		return nil, err
	}
	cfg.HasAPIKey = encryptedAPIKey != nil && strings.TrimSpace(*encryptedAPIKey) != ""
	if cfg.HasAPIKey {
		if vault == nil {
			slog.Warn("receipt vision API key is stored but no vault is configured; continuing without it")
		} else if plain, decErr := vault.Decrypt(*encryptedAPIKey); decErr == nil {
			cfg.APIKey = plain
		} else {
			// Deliberately vague: the error never names or echoes the ciphertext.
			slog.Warn("failed to decrypt receipt vision API key; continuing without it", "error", "decryption_failed")
		}
	}
	return cfg, nil
}

// LoadVisionConfigForUser is the worker-side convenience wrapper: it reads the
// config inside a short RLS-scoped transaction (the SELECT policy allows any
// authenticated app user) and returns nil when vision is disabled or
// unconfigured so callers skip the extractor entirely.
func LoadVisionConfigForUser(ctx context.Context, pool *pgxpool.Pool, userID, wsID uuid.UUID, vault crypto.Vault) (*VisionConfig, error) {
	scopedCtx := db.WithWorkspaceID(ctx, wsID)
	var cfg *VisionConfig
	err := db.WithWorkspaceTx(scopedCtx, pool, userID, func(tx pgx.Tx) error {
		c, lErr := LoadVisionConfigTx(scopedCtx, tx, vault)
		if lErr != nil {
			return lErr
		}
		cfg = c
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !cfg.Configured() {
		return nil, nil
	}
	return cfg, nil
}

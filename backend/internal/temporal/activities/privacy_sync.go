package activities

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/privacy"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/crypto"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/temporal"
)

// PrivacyActivities runs RLS-scoped Privacy.com synchronization, webhook processing,
// and envelope guardrail updates. API keys are decrypted from Postgres inside each
// activity and are never passed in workflow arguments or returned in results.
type PrivacyActivities struct {
	Pool   *pgxpool.Pool
	Vault  crypto.Vault
	Client *privacy.Client
}

type PrivacySyncActivityResult struct {
	CardsSynced         int         `json:"cards_synced"`
	TransactionsSynced  int         `json:"transactions_synced"`
	TransfersMatched    int         `json:"transfers_matched"`
	AffectedCategoryIDs []uuid.UUID `json:"affected_category_ids,omitempty"`
}

type ProcessPrivacyWebhookInput struct {
	temporalinternal.SyncScope
	EventID uuid.UUID `json:"event_id"`
}

type SyncPrivacyGuardrailsInput struct {
	temporalinternal.SyncScope
	CategoryIDs []uuid.UUID `json:"category_ids"`
}

type PrivacyGuardrailSyncResult struct {
	CardsUpdated int `json:"cards_updated"`
	CardsPaused  int `json:"cards_paused"`
	CardsResumed int `json:"cards_resumed"`
}

func (a *PrivacyActivities) apiClient() *privacy.Client {
	if a.Client != nil {
		return a.Client
	}
	return privacy.NewClient("", nil)
}

func (a *PrivacyActivities) loadDecryptedAPIKey(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID) (string, uuid.UUID, bool, *time.Time, error) {
	var encKey []byte
	var isEnabled bool
	var cursor *time.Time
	err := tx.QueryRow(ctx, `
		SELECT encrypted_api_key, is_enabled, sync_cursor_begin
		FROM privacy_connections
		WHERE workspace_id = $1
	`, workspaceID).Scan(&encKey, &isEnabled, &cursor)
	if errors.Is(err, pgx.ErrNoRows) || !isEnabled {
		return "", uuid.Nil, false, nil, nil
	}
	if err != nil {
		return "", uuid.Nil, false, nil, err
	}
	keyPlain, err := a.Vault.Decrypt(string(encKey))
	if err != nil {
		return "", uuid.Nil, false, nil, temporal.NewNonRetryableApplicationError("failed to decrypt privacy api key", "privacy_vault_error", err)
	}
	clearingID, err := privacy.EnsureClearingAccount(ctx, tx, workspaceID)
	if err != nil {
		return "", uuid.Nil, false, nil, err
	}
	return keyPlain, clearingID, true, cursor, nil
}

// CheckPrivacyEnabledActivity returns true when the workspace has an active Privacy connection.
func (a *PrivacyActivities) CheckPrivacyEnabledActivity(ctx context.Context, scope temporalinternal.SyncScope) (bool, error) {
	ctx = db.WithWorkspaceID(ctx, scope.WorkspaceID)
	enabled := false
	err := db.WithWorkspaceTx(ctx, a.Pool, scope.UserID, func(tx pgx.Tx) error {
		var isEnabled bool
		err := tx.QueryRow(ctx, `
			SELECT is_enabled FROM privacy_connections WHERE workspace_id = $1
		`, scope.WorkspaceID).Scan(&isEnabled)
		if errors.Is(err, pgx.ErrNoRows) {
			enabled = false
			return nil
		}
		if err != nil {
			return err
		}
		enabled = isEnabled
		return nil
	})
	return enabled, err
}

// SyncPrivacyWorkspaceActivity pulls cards and transactions from Privacy.com API v1,
// ingests them into Privacy Clearing with hybrid categorization, and runs the transfer matcher.
func (a *PrivacyActivities) SyncPrivacyWorkspaceActivity(ctx context.Context, scope temporalinternal.SyncScope) (*PrivacySyncActivityResult, error) {
	ctx = db.WithWorkspaceID(ctx, scope.WorkspaceID)
	res := &PrivacySyncActivityResult{}

	var apiKey string
	var clearingID uuid.UUID
	var enabled bool
	var beginDate string

	err := db.WithWorkspaceTx(ctx, a.Pool, scope.UserID, func(tx pgx.Tx) error {
		var cursor *time.Time
		var lErr error
		apiKey, clearingID, enabled, cursor, lErr = a.loadDecryptedAPIKey(ctx, tx, scope.WorkspaceID)
		if lErr != nil || !enabled {
			return lErr
		}
		if cursor != nil {
			// Overlap 3 days so PENDING -> SETTLED updates are always re-fetched.
			beginDate = cursor.AddDate(0, 0, -3).UTC().Format("2006-01-02")
		} else {
			beginDate = time.Now().UTC().AddDate(0, 0, -90).Format("2006-01-02")
		}
		return nil
	})
	if err != nil {
		a.recordSyncStatus(ctx, scope, "ERROR", err.Error())
		return nil, err
	}
	if !enabled {
		return res, nil
	}

	cards, err := a.apiClient().ListCards(ctx, apiKey)
	if err != nil {
		a.recordSyncStatus(ctx, scope, "ERROR", err.Error())
		return nil, err
	}
	txs, err := a.apiClient().ListTransactions(ctx, apiKey, beginDate)
	if err != nil {
		a.recordSyncStatus(ctx, scope, "ERROR", err.Error())
		return nil, err
	}

	affectedSet := make(map[uuid.UUID]struct{})
	err = db.WithWorkspaceTx(ctx, a.Pool, scope.UserID, func(tx pgx.Tx) error {
		for _, rc := range cards {
			if err := privacy.UpsertCard(ctx, tx, scope.WorkspaceID, rc); err != nil {
				return err
			}
			res.CardsSynced++
		}
		for _, rt := range txs {
			raw, _ := json.Marshal(rt)
			ingRes, err := privacy.IngestTransaction(ctx, tx, scope.WorkspaceID, clearingID, rt, raw)
			if err != nil {
				return err
			}
			res.TransactionsSynced++
			for _, catID := range ingRes.AffectedCategoryIDs {
				affectedSet[catID] = struct{}{}
			}
		}

		matched, err := privacy.MatchPrivacyBankDebits(ctx, tx, scope.WorkspaceID)
		if err != nil {
			return err
		}
		res.TransfersMatched = matched

		nowDate := time.Now().UTC().Format("2006-01-02")
		_, err = tx.Exec(ctx, `
			UPDATE privacy_connections
			SET last_synced_at = NOW(),
			    last_sync_status = 'OK',
			    last_sync_error = NULL,
			    sync_cursor_begin = $2::date,
			    updated_at = NOW()
			WHERE workspace_id = $1
		`, scope.WorkspaceID, nowDate)
		return err
	})
	if err != nil {
		a.recordSyncStatus(ctx, scope, "ERROR", err.Error())
		return nil, err
	}

	for id := range affectedSet {
		res.AffectedCategoryIDs = append(res.AffectedCategoryIDs, id)
	}
	return res, nil
}

func (a *PrivacyActivities) recordSyncStatus(ctx context.Context, scope temporalinternal.SyncScope, status, errMsg string) {
	_ = db.WithWorkspaceTx(ctx, a.Pool, scope.UserID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE privacy_connections
			SET last_sync_status = $2,
			    last_sync_error = NULLIF($3, ''),
			    updated_at = NOW()
			WHERE workspace_id = $1
		`, scope.WorkspaceID, status, strings.TrimSpace(errMsg))
		return err
	})
}

// ProcessPrivacyWebhookEventActivity processes a single queued privacy_webhook_events row idempotently.
func (a *PrivacyActivities) ProcessPrivacyWebhookEventActivity(ctx context.Context, input ProcessPrivacyWebhookInput) (*PrivacySyncActivityResult, error) {
	ctx = db.WithWorkspaceID(ctx, input.WorkspaceID)
	res := &PrivacySyncActivityResult{}
	affectedSet := make(map[uuid.UUID]struct{})

	err := db.WithWorkspaceTx(ctx, a.Pool, input.UserID, func(tx pgx.Tx) error {
		var eventType string
		var rawPayload []byte
		var processedAt *time.Time
		err := tx.QueryRow(ctx, `
			SELECT event_type, payload, processed_at
			FROM privacy_webhook_events
			WHERE id = $1 AND workspace_id = $2
		`, input.EventID, input.WorkspaceID).Scan(&eventType, &rawPayload, &processedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if processedAt != nil {
			return nil
		}

		clearingID, err := privacy.EnsureClearingAccount(ctx, tx, input.WorkspaceID)
		if err != nil {
			return err
		}

		var rt privacy.RemoteTransaction
		if err := json.Unmarshal(rawPayload, &rt); err == nil && strings.TrimSpace(rt.Token) != "" && strings.TrimSpace(rt.Card.Token) != "" {
			ingRes, err := privacy.IngestTransaction(ctx, tx, input.WorkspaceID, clearingID, rt, rawPayload)
			if err != nil {
				return err
			}
			res.TransactionsSynced = 1
			for _, catID := range ingRes.AffectedCategoryIDs {
				affectedSet[catID] = struct{}{}
			}
			matched, err := privacy.MatchPrivacyBankDebits(ctx, tx, input.WorkspaceID)
			if err != nil {
				return err
			}
			res.TransfersMatched = matched
		} else {
			// Check if event payload is a card event or wrapped in {"data": ...}.
			var wrapped struct {
				Data json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(rawPayload, &wrapped); err == nil && len(wrapped.Data) > 0 {
				var wrt privacy.RemoteTransaction
				if err := json.Unmarshal(wrapped.Data, &wrt); err == nil && strings.TrimSpace(wrt.Token) != "" && strings.TrimSpace(wrt.Card.Token) != "" {
					ingRes, err := privacy.IngestTransaction(ctx, tx, input.WorkspaceID, clearingID, wrt, wrapped.Data)
					if err != nil {
						return err
					}
					res.TransactionsSynced = 1
					for _, catID := range ingRes.AffectedCategoryIDs {
						affectedSet[catID] = struct{}{}
					}
					matched, err := privacy.MatchPrivacyBankDebits(ctx, tx, input.WorkspaceID)
					if err != nil {
						return err
					}
					res.TransfersMatched = matched
				} else {
					var rc privacy.RemoteCard
					if err := json.Unmarshal(wrapped.Data, &rc); err == nil && strings.TrimSpace(rc.Token) != "" {
						if err := privacy.UpsertCard(ctx, tx, input.WorkspaceID, rc); err != nil {
							return err
						}
						res.CardsSynced = 1
					}
				}
			}
		}

		_, err = tx.Exec(ctx, `
			UPDATE privacy_webhook_events
			SET processed_at = NOW(), processing_error = NULL
			WHERE id = $1 AND workspace_id = $2
		`, input.EventID, input.WorkspaceID)
		return err
	})
	if err != nil {
		_ = db.WithWorkspaceTx(ctx, a.Pool, input.UserID, func(tx pgx.Tx) error {
			_, uErr := tx.Exec(ctx, `
				UPDATE privacy_webhook_events
				SET processing_error = $3
				WHERE id = $1 AND workspace_id = $2
			`, input.EventID, input.WorkspaceID, err.Error())
			return uErr
		})
		return nil, err
	}

	for id := range affectedSet {
		res.AffectedCategoryIDs = append(res.AffectedCategoryIDs, id)
	}
	return res, nil
}

// cardTarget is one guardrail-enabled Privacy.com card selected for enforcement.
type cardTarget struct {
	cardToken          string
	cardType           string
	state              string
	limitCents         int64
	spendLimitDuration string
	pausedByApp        bool
	syncLimit          bool
	autoPause          bool
	availableCnt       int64
	categoryID         uuid.UUID
}

// isNonRetryablePrivacyErr reports whether err is a Privacy.com client-side rejection
// (HTTP 4xx other than 429 Too Many Requests). Those will not succeed on retry, so the
// activity marks them non-retryable; 429, 5xx, network, and non-API errors stay retryable.
func isNonRetryablePrivacyErr(err error) bool {
	var apiErr *privacy.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 && apiErr.StatusCode != http.StatusTooManyRequests
}

// guardrailStateSent renders the state field of a guardrail patch for logging:
// empty string when the patch omits state.
func guardrailStateSent(patch privacy.UpdateRemoteCardRequest) string {
	if patch.State == nil {
		return ""
	}
	return *patch.State
}

// ListGuardrailCategoryIDsActivity returns the distinct category IDs in the workspace that
// have at least one active guardrail-enabled Privacy card. Returns nil when the workspace
// has no enabled Privacy connection or no guardrail-enabled cards, letting the caller skip
// the guardrail sync entirely. Runs under FORCE RLS via db.WithWorkspaceTx.
func (a *PrivacyActivities) ListGuardrailCategoryIDsActivity(ctx context.Context, scope temporalinternal.SyncScope) ([]uuid.UUID, error) {
	ctx = db.WithWorkspaceID(ctx, scope.WorkspaceID)
	var ids []uuid.UUID
	err := db.WithWorkspaceTx(ctx, a.Pool, scope.UserID, func(tx pgx.Tx) error {
		var qErr error
		ids, qErr = privacy.ListGuardrailCategoryIDs(ctx, tx, scope.WorkspaceID)
		return qErr
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// SyncPrivacyCategoryGuardrailsActivity enforces whole-dollar round-up (ceiling) spend
// limits and paused_by_app auto-pause/auto-resume for guardrail-enabled cards bound to
// input.CategoryIDs. spend_limit is never sent when the current-month Remaining balance
// is <= $0.00; auto-pause blocks spend instead.
func (a *PrivacyActivities) SyncPrivacyCategoryGuardrailsActivity(ctx context.Context, input SyncPrivacyGuardrailsInput) (*PrivacyGuardrailSyncResult, error) {
	ctx = db.WithWorkspaceID(ctx, input.WorkspaceID)
	out := &PrivacyGuardrailSyncResult{}
	if len(input.CategoryIDs) == 0 {
		return out, nil
	}

	var apiKey string
	var enabled bool
	var targets []cardTarget

	err := db.WithWorkspaceTx(ctx, a.Pool, input.UserID, func(tx pgx.Tx) error {
		var lErr error
		apiKey, _, enabled, _, lErr = a.loadDecryptedAPIKey(ctx, tx, input.WorkspaceID)
		if lErr != nil || !enabled {
			return lErr
		}

		availByCat := make(map[uuid.UUID]int64, len(input.CategoryIDs))
		now := time.Now().UTC()
		for _, catID := range input.CategoryIDs {
			if _, seen := availByCat[catID]; seen {
				continue
			}
			cents, err := privacy.CategoryRemainingCents(ctx, tx, catID, now)
			if err != nil {
				return err
			}
			availByCat[catID] = cents
		}

		rows, err := tx.Query(ctx, `
			SELECT card_token, card_type, state, spend_limit_cents, spend_limit_duration,
			       paused_by_app, sync_envelope_limit, auto_pause_when_depleted, category_id
			FROM privacy_cards
			WHERE workspace_id = $1
			  AND category_id = ANY($2)
			  AND state <> 'CLOSED'
			  AND card_type <> 'SINGLE_USE'
			  AND (sync_envelope_limit = TRUE OR auto_pause_when_depleted = TRUE)
		`, input.WorkspaceID, input.CategoryIDs)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t cardTarget
			if err := rows.Scan(
				&t.cardToken, &t.cardType, &t.state, &t.limitCents, &t.spendLimitDuration,
				&t.pausedByApp, &t.syncLimit, &t.autoPause, &t.categoryID,
			); err != nil {
				return err
			}
			t.availableCnt = availByCat[t.categoryID]
			targets = append(targets, t)
		}
		return rows.Err()
	})
	if err != nil || !enabled || len(targets) == 0 {
		return out, err
	}

	persist := func(ctx context.Context, t cardTarget, updatedCard *privacy.RemoteCard, nextPausedByApp bool) error {
		return db.WithWorkspaceTx(ctx, a.Pool, input.UserID, func(tx pgx.Tx) error {
			_, uErr := tx.Exec(ctx, `
				UPDATE privacy_cards
				SET state = $3,
				    spend_limit_cents = $4,
				    paused_by_app = $5,
				    updated_at = NOW()
				WHERE card_token = $1 AND workspace_id = $2
			`, t.cardToken, input.WorkspaceID, updatedCard.State, updatedCard.SpendLimit, nextPausedByApp)
			return uErr
		})
	}
	return a.applyGuardrailTargets(ctx, input.WorkspaceID, apiKey, targets, persist)
}

// applyGuardrailTargets enforces the guardrail patch for each target card in isolation:
// a failing card is logged with sanitized diagnostics, classified (Privacy 4xx other than
// 429 is non-retryable), recorded, and does not abort the remaining cards. persist, when
// non-nil, writes the new remote state to privacy_cards immediately after each successful
// update so a retried activity stays idempotent; a persist failure aborts because the
// local projection is what makes the whole run safe to retry.
//
// Error aggregation: no errors returns nil; if every card error is non-retryable the
// joined error is wrapped in a non-retryable ApplicationError; otherwise the raw joined
// error is returned so Temporal retries the transient failure (429, 5xx, network).
func (a *PrivacyActivities) applyGuardrailTargets(
	ctx context.Context,
	workspaceID uuid.UUID,
	apiKey string,
	targets []cardTarget,
	persist func(ctx context.Context, t cardTarget, updatedCard *privacy.RemoteCard, nextPausedByApp bool) error,
) (*PrivacyGuardrailSyncResult, error) {
	out := &PrivacyGuardrailSyncResult{}
	var cardErrs []error
	sawRetryable := false

	for _, t := range targets {
		patch, nextPausedByApp, changed := privacy.ComputeGuardrailAction(
			t.cardType, t.state, t.limitCents,
			t.pausedByApp, t.syncLimit, t.autoPause, t.availableCnt,
		)
		if !changed {
			continue
		}

		updatedCard, err := a.apiClient().UpdateCard(ctx, apiKey, t.cardToken, t.state, patch)
		if err != nil {
			var apiErr *privacy.APIError
			httpStatus := 0
			if errors.As(err, &apiErr) {
				httpStatus = apiErr.StatusCode
			}
			spendLimitSent := any(nil)
			if patch.SpendLimit != nil {
				spendLimitSent = *patch.SpendLimit
			}
			// Never log credentials: only card metadata, the patch fields, and the
			// upstream error message are recorded.
			slog.Warn("privacy guardrail card update failed",
				"workspace_id", workspaceID,
				"card_token", t.cardToken,
				"card_type", t.cardType,
				"spend_limit_duration", t.spendLimitDuration,
				"current_state", t.state,
				"current_limit_cents", t.limitCents,
				"available_cents", t.availableCnt,
				"spend_limit_sent", spendLimitSent,
				"state_sent", guardrailStateSent(patch),
				"http_status", httpStatus,
				"error", err)

			cardErr := fmt.Errorf("update privacy card %s guardrail: %w", t.cardToken, err)
			if isNonRetryablePrivacyErr(err) {
				cardErr = temporal.NewNonRetryableApplicationError(cardErr.Error(), "privacy_validation_error", err)
			} else {
				sawRetryable = true
			}
			cardErrs = append(cardErrs, cardErr)
			continue
		}

		if persist != nil {
			if pErr := persist(ctx, t, updatedCard, nextPausedByApp); pErr != nil {
				return out, pErr
			}
		}

		out.CardsUpdated++
		if patch.State != nil {
			if *patch.State == privacy.CardStatePaused {
				out.CardsPaused++
			} else if *patch.State == privacy.CardStateOpen {
				out.CardsResumed++
			}
		}
	}

	if len(cardErrs) == 0 {
		return out, nil
	}
	joined := errors.Join(cardErrs...)
	if !sawRetryable {
		return out, temporal.NewNonRetryableApplicationError(joined.Error(), "privacy_validation_error", joined)
	}
	return out, joined
}

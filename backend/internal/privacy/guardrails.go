package privacy

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/budget"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// GuardrailAction captures the desired remote PATCH for a Privacy.com card.
type GuardrailAction struct {
	CardToken      string
	CardType       string
	CurrentState   string
	CurrentLimit   int64
	PausedByApp    bool
	SyncLimit      bool
	AutoPause      bool
	AvailableCents int64
	NextLimit      *int64
	NextState      *string
	NextPausedBy   bool
}

// ComputeGuardrailAction decides whether to update spend_limit and/or pause/resume a card.
// Rules:
//   - Skips CLOSED and SINGLE_USE cards.
//   - Rounds positive available amounts up to whole dollars (CeilWholeDollarCents).
//   - Updates spend_limit only when different from current spend_limit_cents, and skips
//     the spend_limit patch entirely when available <= 0 (never sends 0, which
//     Privacy.com can treat as no limit or reject); auto-pause blocks spend instead.
//   - Auto-pauses when available <= 0 and card is OPEN (setting paused_by_app = true).
//   - Auto-resumes ONLY when available > 0, card is PAUSED, AND paused_by_app = true.
func ComputeGuardrailAction(
	cardType, currentState string,
	currentLimitCents int64,
	pausedByApp, syncLimit, autoPause bool,
	availableCents int64,
) (patch UpdateRemoteCardRequest, nextPausedByApp bool, changed bool) {
	nextPausedByApp = pausedByApp
	if cardType == CardTypeClosedOrInvalid() || currentState == CardStateClosed || cardType == CardTypeSingleUse {
		return UpdateRemoteCardRequest{}, pausedByApp, false
	}

	if syncLimit {
		if availableCents > 0 {
			rounded := CeilWholeDollarCents(availableCents)
			if rounded != currentLimitCents {
				patch.SpendLimit = &rounded
				changed = true
			}
		}
		// When availableCents <= 0, leave spend_limit untouched rather than sending 0
		// (which Privacy.com can treat as no limit or reject). Auto-pause below
		// blocks spend when depleted.
	}

	if autoPause {
		if availableCents <= 0 && currentState == CardStateOpen {
			st := CardStatePaused
			patch.State = &st
			nextPausedByApp = true
			changed = true
		} else if availableCents > 0 && currentState == CardStatePaused && pausedByApp {
			st := CardStateOpen
			patch.State = &st
			nextPausedByApp = false
			changed = true
		}
	}

	return patch, nextPausedByApp, changed
}

func CardTypeClosedOrInvalid() string {
	return CardStateClosed
}

// ListGuardrailCategoryIDs returns the distinct category IDs in the workspace that have at
// least one active guardrail-enabled Privacy card (sync_envelope_limit or
// auto_pause_when_depleted, not CLOSED, not SINGLE_USE). Returns nil when the workspace has
// no enabled Privacy.com connection, so callers can skip guardrail work entirely. The
// caller must run this inside an RLS-scoped transaction (db.WithWorkspaceTx).
func ListGuardrailCategoryIDs(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID) ([]uuid.UUID, error) {
	var enabled bool
	err := tx.QueryRow(ctx, `
		SELECT is_enabled FROM privacy_connections WHERE workspace_id = $1
	`, workspaceID).Scan(&enabled)
	if errors.Is(err, pgx.ErrNoRows) || !enabled {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `
		SELECT DISTINCT category_id
		FROM privacy_cards
		WHERE workspace_id = $1
		  AND category_id IS NOT NULL
		  AND state <> 'CLOSED'
		  AND card_type <> 'SINGLE_USE'
		  AND (sync_envelope_limit = TRUE OR auto_pause_when_depleted = TRUE)
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var cid uuid.UUID
		if err := rows.Scan(&cid); err != nil {
			return nil, err
		}
		ids = append(ids, cid)
	}
	return ids, rows.Err()
}

// CategoryRemainingCents returns the current calendar month's Remaining balance in cents
// for categoryID, using budget.ComputeMonthDetails so it matches the UI exactly.
func CategoryRemainingCents(ctx context.Context, tx pgx.Tx, categoryID uuid.UUID, now time.Time) (int64, error) {
	ym := time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	details, err := budget.ComputeMonthDetails(ctx, tx, ym)
	if err != nil {
		return 0, fmt.Errorf("compute month details for guardrail: %w", err)
	}
	for _, cat := range details.Categories {
		if cat.ID == categoryID {
			cents := cat.Remaining.Mul(decimal.NewFromInt(100)).Round(0).IntPart()
			return cents, nil
		}
	}
	return 0, nil
}

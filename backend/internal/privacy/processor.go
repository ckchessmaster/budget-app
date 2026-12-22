package privacy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/categorization"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// EnsureClearingAccount returns the workspace's Privacy Clearing account ID,
// creating a virtual on-budget cash account if none is linked yet.
func EnsureClearingAccount(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID) (uuid.UUID, error) {
	var existing *uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT clearing_account_id
		FROM privacy_connections
		WHERE workspace_id = $1
	`, workspaceID).Scan(&existing)
	if err != nil {
		return uuid.Nil, fmt.Errorf("lookup privacy clearing account: %w", err)
	}
	if existing != nil && *existing != uuid.Nil {
		var exists bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM accounts WHERE id = $1 AND workspace_id = $2)
		`, *existing, workspaceID).Scan(&exists); err == nil && exists {
			return *existing, nil
		}
	}

	var acctID uuid.UUID
	err = tx.QueryRow(ctx, `
		SELECT id
		FROM accounts
		WHERE workspace_id = $1 AND LOWER(TRIM(name)) = 'privacy clearing'
		LIMIT 1
	`, workspaceID).Scan(&acctID)
	if errors.Is(err, pgx.ErrNoRows) {
		acctID = uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO accounts (
				id, workspace_id, name, type, current_balance, is_on_budget
			)
			VALUES ($1, $2, 'Privacy Clearing', 'cash', 0.00, TRUE)
		`, acctID, workspaceID); err != nil {
			return uuid.Nil, fmt.Errorf("create privacy clearing account: %w", err)
		}
	} else if err != nil {
		return uuid.Nil, fmt.Errorf("find privacy clearing account: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE privacy_connections
		SET clearing_account_id = $2, updated_at = NOW()
		WHERE workspace_id = $1
	`, workspaceID, acctID); err != nil {
		return uuid.Nil, fmt.Errorf("link privacy clearing account: %w", err)
	}

	return acctID, nil
}

// UpsertCard inserts or updates a synced Privacy.com card without clobbering
// user-owned local bindings (category_id, sync_envelope_limit, auto_pause_when_depleted).
// If the card transitioned to PAUSED externally, paused_by_app is cleared.
func UpsertCard(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID, rc RemoteCard) error {
	cardToken := strings.TrimSpace(rc.Token)
	if cardToken == "" {
		return nil
	}
	cardType := strings.ToUpper(strings.TrimSpace(rc.Type))
	if cardType == "" {
		cardType = CardTypeMerchantLocked
	}
	state := strings.ToUpper(strings.TrimSpace(rc.State))
	if state == "" {
		state = CardStateOpen
	}
	duration := strings.ToUpper(strings.TrimSpace(rc.SpendLimitDuration))
	if duration == "" {
		duration = DurationForever
	}

	_, err := tx.Exec(ctx, `
		INSERT INTO privacy_cards (
			workspace_id, card_token, last_four, memo, hostname,
			card_type, state, spend_limit_cents, spend_limit_duration
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (card_token) DO UPDATE SET
			last_four            = CASE WHEN EXCLUDED.last_four <> '' THEN EXCLUDED.last_four ELSE privacy_cards.last_four END,
			memo                 = CASE WHEN EXCLUDED.memo <> '' THEN EXCLUDED.memo ELSE privacy_cards.memo END,
			hostname             = CASE WHEN EXCLUDED.hostname <> '' THEN EXCLUDED.hostname ELSE privacy_cards.hostname END,
			card_type            = EXCLUDED.card_type,
			state                = EXCLUDED.state,
			spend_limit_cents    = EXCLUDED.spend_limit_cents,
			spend_limit_duration = EXCLUDED.spend_limit_duration,
			paused_by_app        = CASE WHEN EXCLUDED.state <> 'PAUSED' THEN FALSE ELSE privacy_cards.paused_by_app END,
			updated_at           = NOW()
		WHERE privacy_cards.workspace_id = EXCLUDED.workspace_id
	`, workspaceID, cardToken, strings.TrimSpace(rc.LastFour), strings.TrimSpace(rc.Memo),
		strings.TrimSpace(rc.Hostname), cardType, state, rc.SpendLimit, duration)
	return err
}

// IngestResult summarizes side effects from ingesting a Privacy.com transaction.
type IngestResult struct {
	AffectedCategoryIDs []uuid.UUID
	LedgerTransactionID *uuid.UUID
	TransferMatched     bool
}

func parsePrivacyTime(s string) time.Time {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return time.Now().UTC()
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, trimmed); err == nil {
			return t.UTC()
		}
	}
	return time.Now().UTC()
}

func normalizeMCC(raw string) *string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 4 {
		allDigits := true
		for i := 0; i < 4; i++ {
			if trimmed[i] < '0' || trimmed[i] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			return &trimmed
		}
	}
	return nil
}

// IngestTransaction persists a Privacy.com transaction, maintains its Privacy Clearing
// ledger projection (handling PENDING -> SETTLED deltas, VOIDED reversals, and DECLINED
// exclusion), applies hybrid categorization, and runs the reverse transfer matcher.
func IngestTransaction(ctx context.Context, tx pgx.Tx, workspaceID, clearingAccountID uuid.UUID, rt RemoteTransaction, rawPayload []byte) (IngestResult, error) {
	var res IngestResult
	txToken := strings.TrimSpace(rt.Token)
	cardToken := strings.TrimSpace(rt.Card.Token)
	if txToken == "" || cardToken == "" {
		return res, nil
	}

	// Ensure parent card row exists before FK insert.
	if err := UpsertCard(ctx, tx, workspaceID, rt.Card); err != nil {
		return res, fmt.Errorf("upsert parent privacy card: %w", err)
	}

	result := strings.ToUpper(strings.TrimSpace(rt.Result))
	if result == "" {
		result = TxResultApproved
	}
	status := strings.ToUpper(strings.TrimSpace(rt.Status))
	if status == "" {
		status = TxStatusPending
	}
	descriptor := strings.TrimSpace(rt.Merchant.Descriptor)
	if descriptor == "" {
		descriptor = strings.TrimSpace(rt.Card.Memo)
	}
	if descriptor == "" {
		descriptor = "Privacy Card Purchase"
	}
	mcc := normalizeMCC(rt.Merchant.MCC)
	transactedAt := parsePrivacyTime(rt.Created)
	var settledAt *time.Time
	if rt.Settled != nil && strings.TrimSpace(*rt.Settled) != "" {
		t := parsePrivacyTime(*rt.Settled)
		settledAt = &t
	}

	if len(rawPayload) == 0 {
		rawPayload, _ = json.Marshal(rt)
	}

	var existingLedgerID *uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT ledger_transaction_id
		FROM privacy_transactions
		WHERE privacy_tx_token = $1 AND workspace_id = $2
	`, txToken, workspaceID).Scan(&existingLedgerID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return res, fmt.Errorf("lookup privacy transaction: %w", err)
	}

	var settledAmtPtr *int64
	if rt.SettledAmount > 0 || status == TxStatusSettled {
		v := rt.SettledAmount
		settledAmtPtr = &v
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO privacy_transactions (
			workspace_id, privacy_tx_token, card_token, amount_cents, settled_amount_cents,
			result, status, merchant_descriptor, merchant_mcc, transacted_at, settled_at, raw_payload
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::jsonb)
		ON CONFLICT (privacy_tx_token) DO UPDATE SET
			amount_cents         = EXCLUDED.amount_cents,
			settled_amount_cents = EXCLUDED.settled_amount_cents,
			result               = EXCLUDED.result,
			status               = EXCLUDED.status,
			merchant_descriptor  = EXCLUDED.merchant_descriptor,
			merchant_mcc         = COALESCE(EXCLUDED.merchant_mcc, privacy_transactions.merchant_mcc),
			transacted_at        = EXCLUDED.transacted_at,
			settled_at           = COALESCE(EXCLUDED.settled_at, privacy_transactions.settled_at),
			raw_payload          = EXCLUDED.raw_payload,
			updated_at           = NOW()
		WHERE privacy_transactions.workspace_id = EXCLUDED.workspace_id
	`, workspaceID, txToken, cardToken, rt.Amount, settledAmtPtr, result, status,
		descriptor, mcc, transactedAt, settledAt, string(rawPayload)); err != nil {
		return res, fmt.Errorf("upsert privacy transaction: %w", err)
	}

	// Non-approved (declined) authorizations never touch the ledger or budget totals.
	if result != TxResultApproved {
		return res, nil
	}

	// VOIDED approved transactions remove their clearing ledger row and reverse balance delta.
	if status == TxStatusVoided {
		if existingLedgerID != nil && *existingLedgerID != uuid.Nil {
			var oldAmt decimal.Decimal
			var oldCatID *uuid.UUID
			err := tx.QueryRow(ctx, `
				SELECT amount, category_id
				FROM transactions
				WHERE id = $1 AND workspace_id = $2
			`, *existingLedgerID, workspaceID).Scan(&oldAmt, &oldCatID)
			if err == nil {
				if _, err := tx.Exec(ctx, `
					DELETE FROM transactions
					WHERE id = $1 AND workspace_id = $2
				`, *existingLedgerID, workspaceID); err != nil {
					return res, fmt.Errorf("delete voided privacy ledger tx: %w", err)
				}
				if _, err := tx.Exec(ctx, `
					UPDATE accounts
					SET current_balance = current_balance - $2, updated_at = NOW()
					WHERE id = $1 AND workspace_id = $3
				`, clearingAccountID, oldAmt, workspaceID); err != nil {
					return res, fmt.Errorf("reverse clearing balance for void: %w", err)
				}
				if oldCatID != nil && *oldCatID != uuid.Nil {
					res.AffectedCategoryIDs = append(res.AffectedCategoryIDs, *oldCatID)
				}
			}
			if _, err := tx.Exec(ctx, `
				UPDATE privacy_transactions
				SET ledger_transaction_id = NULL, updated_at = NOW()
				WHERE privacy_tx_token = $1 AND workspace_id = $2
			`, txToken, workspaceID); err != nil {
				return res, err
			}
		}
		return res, nil
	}

	// PENDING or SETTLED approved charge -> negative outflow on Privacy Clearing.
	effectiveCents := rt.EffectiveAmountCents()
	newAmt := decimal.New(effectiveCents, -2).Neg().Round(2)
	txStatus := "PENDING"
	isCleared := false
	if status == TxStatusSettled {
		txStatus = "POSTED"
		isCleared = true
	}
	txDate := transactedAt.Format("2006-01-02")

	if existingLedgerID != nil && *existingLedgerID != uuid.Nil {
		var oldAmt decimal.Decimal
		var oldCatID *uuid.UUID
		err := tx.QueryRow(ctx, `
			SELECT amount, category_id
			FROM transactions
			WHERE id = $1 AND workspace_id = $2
		`, *existingLedgerID, workspaceID).Scan(&oldAmt, &oldCatID)
		if err == nil {
			delta := newAmt.Sub(oldAmt)
			if _, err := tx.Exec(ctx, `
				UPDATE transactions
				SET amount = $3,
				    status = $4,
				    is_cleared = $5,
				    merchant_raw = $6,
				    merchant_mcc = COALESCE($7, merchant_mcc),
				    updated_at = NOW()
				WHERE id = $1 AND workspace_id = $2
			`, *existingLedgerID, workspaceID, newAmt, txStatus, isCleared, descriptor, mcc); err != nil {
				return res, fmt.Errorf("update privacy ledger tx: %w", err)
			}
			if !delta.IsZero() {
				if _, err := tx.Exec(ctx, `
					UPDATE accounts
					SET current_balance = current_balance + $2, updated_at = NOW()
					WHERE id = $1 AND workspace_id = $3
				`, clearingAccountID, delta, workspaceID); err != nil {
					return res, fmt.Errorf("adjust clearing balance delta: %w", err)
				}
			}
			if oldCatID != nil && *oldCatID != uuid.Nil {
				res.AffectedCategoryIDs = append(res.AffectedCategoryIDs, *oldCatID)
			}
			res.LedgerTransactionID = existingLedgerID
			return res, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return res, err
		}
	}

	// New ledger transaction: determine hybrid categorization.
	var cardType string
	var cardCatID *uuid.UUID
	if err := tx.QueryRow(ctx, `
		SELECT card_type, category_id
		FROM privacy_cards
		WHERE card_token = $1 AND workspace_id = $2
	`, cardToken, workspaceID).Scan(&cardType, &cardCatID); err != nil {
		return res, fmt.Errorf("load privacy card binding: %w", err)
	}

	assignedCatID, appliedRuleID, categorizedBy, needsReview := resolveHybridCategory(
		ctx, tx, workspaceID, clearingAccountID, cardType, cardCatID, descriptor, mcc, newAmt,
	)

	ledgerID := uuid.New()
	if _, err := tx.Exec(ctx, `
		INSERT INTO transactions (
			id, workspace_id, account_id, origin, status, amount,
			merchant_raw, merchant_clean, merchant_mcc, category_id,
			transaction_date, is_cleared, categorized_by, applied_rule_id, needs_review
		)
		VALUES ($1, $2, $3, 'BANK_FEED', $4, $5, $6, $6, $7, $8, $9, $10, $11, $12, $13)
	`, ledgerID, workspaceID, clearingAccountID, txStatus, newAmt,
		descriptor, mcc, assignedCatID, txDate, isCleared, categorizedBy, appliedRuleID, needsReview); err != nil {
		return res, fmt.Errorf("insert privacy ledger tx: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE accounts
		SET current_balance = current_balance + $2, updated_at = NOW()
		WHERE id = $1 AND workspace_id = $3
	`, clearingAccountID, newAmt, workspaceID); err != nil {
		return res, fmt.Errorf("adjust clearing balance: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE privacy_transactions
		SET ledger_transaction_id = $3, updated_at = NOW()
		WHERE privacy_tx_token = $1 AND workspace_id = $2
	`, txToken, workspaceID, ledgerID); err != nil {
		return res, err
	}

	res.LedgerTransactionID = &ledgerID
	if assignedCatID != nil && *assignedCatID != uuid.Nil {
		res.AffectedCategoryIDs = append(res.AffectedCategoryIDs, *assignedCatID)
	}
	return res, nil
}

// resolveHybridCategory applies the agreed hybrid categorization order:
//   - DIGITAL_WALLET / UNLOCKED (and CATEGORY_LOCKED when a rule matches): evaluate workspace rules first.
//   - Fallback (or primary for MERCHANT_LOCKED / SINGLE_USE): privacy_cards.category_id.
//   - Otherwise uncategorized with needs_review = true (enters Catch Up).
func resolveHybridCategory(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID, clearingAccountID uuid.UUID,
	cardType string,
	cardCatID *uuid.UUID,
	descriptor string,
	mcc *string,
	amount decimal.Decimal,
) (catID *uuid.UUID, ruleID *uuid.UUID, categorizedBy string, needsReview bool) {
	preferRules := cardType == CardTypeDigitalWallet || cardType == CardTypeUnlocked || cardType == CardTypeCategoryLocked

	if preferRules {
		rules, err := categorization.ListRules(ctx, tx)
		if err == nil {
			mtx := categorization.MatchableTx{
				MerchantRaw: descriptor,
				MerchantMCC: mcc,
				AccountID:   clearingAccountID,
				Amount:      amount,
			}
			for i := range rules {
				r := &rules[i]
				if r.MarkAsTransfer || r.CategoryID == nil || r.IsOrphaned {
					continue
				}
				if categorization.RuleMatches(*r, mtx) {
					idCopy := *r.CategoryID
					rIDCopy := r.ID
					return &idCopy, &rIDCopy, "RULE", r.RequireReview
				}
			}
		}
	}

	if cardCatID != nil && *cardCatID != uuid.Nil {
		idCopy := *cardCatID
		return &idCopy, nil, "MANUAL", false
	}

	return nil, nil, "MANUAL", true
}

// ListDeclinedNotices returns undismissed declined Privacy authorizations for Catch Up.
func ListDeclinedNotices(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID, limit int) ([]DeclinedNotice, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	var show bool
	err := tx.QueryRow(ctx, `
		SELECT show_declined_in_catchup
		FROM privacy_connections
		WHERE workspace_id = $1 AND is_enabled = TRUE
	`, workspaceID).Scan(&show)
	if errors.Is(err, pgx.ErrNoRows) || !show {
		return []DeclinedNotice{}, nil
	}
	if err != nil {
		return nil, err
	}

	rows, err := tx.Query(ctx, `
		SELECT pt.id, pt.privacy_tx_token, pt.card_token,
		       COALESCE(pc.memo, ''), COALESCE(pc.last_four, ''),
		       pt.amount_cents, pt.result, pt.merchant_descriptor,
		       pt.merchant_mcc, pt.transacted_at
		FROM privacy_transactions pt
		LEFT JOIN privacy_cards pc ON pc.card_token = pt.card_token AND pc.workspace_id = pt.workspace_id
		WHERE pt.workspace_id = $1
		  AND pt.result <> 'APPROVED'
		  AND pt.dismissed_at IS NULL
		ORDER BY pt.transacted_at DESC
		LIMIT $2
	`, workspaceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []DeclinedNotice{}
	for rows.Next() {
		var n DeclinedNotice
		if err := rows.Scan(
			&n.ID, &n.PrivacyTxToken, &n.CardToken,
			&n.CardMemo, &n.CardLastFour,
			&n.AmountCents, &n.Result, &n.MerchantDescriptor,
			&n.MerchantMCC, &n.TransactedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

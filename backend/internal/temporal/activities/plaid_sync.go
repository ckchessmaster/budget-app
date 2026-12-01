package activities

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/ckchessmaster/budget-app/backend/internal/plaid"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/crypto"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/ckchessmaster/budget-app/backend/pkg/merchant"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"go.temporal.io/sdk/temporal"
)

const maxPlaidSyncPages = 50

type PlaidActivities struct {
	Pool   *pgxpool.Pool
	Client plaid.Client
	Vault  crypto.Vault
	Now    func() time.Time
}

func (a *PlaidActivities) currentTime() time.Time {
	if a != nil && a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

type SyncPlaidItemInput struct {
	temporalinternal.SyncScope
	PlaidItemID uuid.UUID
}

type PlaidSyncResult struct {
	FetchedCount       int      `json:"fetched_count"`
	AddedCount         int      `json:"added_count"`
	ModifiedCount      int      `json:"modified_count"`
	RemovedCount       int      `json:"removed_count"`
	SettledCount       int      `json:"settled_count"`
	ManualMatchedCount int      `json:"manual_matched_count"`
	Warnings           []string `json:"warnings,omitempty"`
}

// ListActivePlaidItemsActivity returns all active plaid_items IDs for a workspace when
// workspace_plaid_quotas.plaid_enabled is true.
func (a *PlaidActivities) ListActivePlaidItemsActivity(ctx context.Context, scope temporalinternal.SyncScope) ([]uuid.UUID, error) {
	if a == nil || a.Client == nil {
		return nil, nil
	}
	ctx = db.WithWorkspaceID(ctx, scope.WorkspaceID)
	var ids []uuid.UUID
	err := db.WithWorkspaceTx(ctx, a.Pool, scope.UserID, func(tx pgx.Tx) error {
		var enabled bool
		err := tx.QueryRow(ctx, `
			SELECT COALESCE(
				(SELECT plaid_enabled FROM workspace_plaid_quotas WHERE workspace_id = $1),
				FALSE
			)
		`, scope.WorkspaceID).Scan(&enabled)
		if err != nil {
			return err
		}
		if !enabled {
			return nil
		}

		rows, err := tx.Query(ctx, `
			SELECT id
			FROM plaid_items
			WHERE workspace_id = $1 AND status = 'active'
			ORDER BY created_at ASC
		`, scope.WorkspaceID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	return ids, err
}

func plaidExternalTxID(plaidTxID string) string {
	return "plaid:" + strings.TrimSpace(plaidTxID)
}

func plaidMerchantRaw(dto plaid.PlaidTransactionDTO) string {
	if name := strings.TrimSpace(dto.Name); name != "" {
		return name
	}
	if dto.MerchantName != nil {
		if mn := strings.TrimSpace(*dto.MerchantName); mn != "" {
			return mn
		}
	}
	return "Unknown"
}

func parsePlaidDate(dateStr string, authDate *string, fallback time.Time) time.Time {
	for _, raw := range []string{dateStr, ptrStrVal(authDate)} {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if t, err := time.Parse("2006-01-02", raw); err == nil {
			return t.UTC()
		}
	}
	return fallback.UTC()
}

func ptrStrVal(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// SyncPlaidItemActivity runs /transactions/sync in a loop while has_more is true,
// persisting next_cursor atomically inside the same workspace transaction as each batch.
func (a *PlaidActivities) SyncPlaidItemActivity(ctx context.Context, input SyncPlaidItemInput) (PlaidSyncResult, error) {
	var result PlaidSyncResult
	if a == nil || a.Client == nil {
		return result, nil
	}
	ctx = db.WithWorkspaceID(ctx, input.WorkspaceID)

	var encryptedToken string
	var status string
	var cursor string
	var plaidEnabled bool
	var found bool
	var mappedCount int

	if err := db.WithWorkspaceTx(ctx, a.Pool, input.UserID, func(tx pgx.Tx) error {
		var cursorPtr *string
		err := tx.QueryRow(ctx, `
			SELECT pi.access_token_encrypted, pi.status, pi.sync_cursor,
			       COALESCE((SELECT q.plaid_enabled FROM workspace_plaid_quotas q WHERE q.workspace_id = pi.workspace_id), FALSE),
			       (SELECT COUNT(*)::INT FROM plaid_accounts pa WHERE pa.plaid_item_id = pi.id AND pa.workspace_id = pi.workspace_id AND pa.budget_account_id IS NOT NULL)
			FROM plaid_items pi
			WHERE pi.id = $1 AND pi.workspace_id = $2
		`, input.PlaidItemID, input.WorkspaceID).Scan(&encryptedToken, &status, &cursorPtr, &plaidEnabled, &mappedCount)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if cursorPtr != nil {
			cursor = *cursorPtr
		}
		return nil
	}); err != nil {
		return result, err
	}

	if !found || status != "active" || !plaidEnabled || strings.TrimSpace(encryptedToken) == "" || mappedCount == 0 {
		return result, nil
	}

	accessToken, err := a.Vault.Decrypt(encryptedToken)
	if err != nil {
		return result, temporal.NewNonRetryableApplicationError("failed to decrypt plaid access token", "PlaidDecryptError", err)
	}

	normalizer := merchant.NewStandardNormalizer()

	for page := 0; page < maxPlaidSyncPages; page++ {
		syncResp, syncErr := a.Client.TransactionsSync(ctx, accessToken, cursor)
		if syncErr != nil {
			a.recordSyncError(ctx, input, syncErr)
			var apiErr *plaid.APIError
			if errors.As(syncErr, &apiErr) {
				if apiErr.IsItemLoginRequired() {
					return result, temporal.NewNonRetryableApplicationError("item_login_required", "PlaidItemLoginRequired", syncErr)
				}
				if apiErr.IsItemNotFound() {
					return result, temporal.NewNonRetryableApplicationError("item_revoked", "PlaidItemRevoked", syncErr)
				}
			}
			return result, syncErr
		}

		if err := a.persistPlaidSyncPage(ctx, input, syncResp, normalizer, &result); err != nil {
			return result, err
		}

		cursor = syncResp.NextCursor
		if !syncResp.HasMore {
			break
		}
		if page == maxPlaidSyncPages-1 {
			result.Warnings = append(result.Warnings, "plaid sync pagination cap reached; remaining updates will continue on next sync")
		}
	}

	return result, nil
}

func (a *PlaidActivities) recordSyncError(ctx context.Context, input SyncPlaidItemInput, syncErr error) {
	newStatus := ""
	errText := "Plaid sync failed"
	var apiErr *plaid.APIError
	if errors.As(syncErr, &apiErr) {
		if apiErr.IsItemLoginRequired() {
			newStatus = "login_required"
			errText = "ITEM_LOGIN_REQUIRED"
		} else if apiErr.IsItemNotFound() {
			newStatus = "revoked"
			errText = apiErr.ErrorCode
		} else if apiErr.ErrorCode != "" {
			errText = apiErr.ErrorCode
		}
	}

	_ = db.WithWorkspaceTx(ctx, a.Pool, input.UserID, func(tx pgx.Tx) error {
		if newStatus != "" {
			_, err := tx.Exec(ctx, `
				UPDATE plaid_items
				SET status = $3,
				    last_sync_status = 'ERROR',
				    last_sync_error = $4
				WHERE id = $1 AND workspace_id = $2 AND status <> 'removed'
			`, input.PlaidItemID, input.WorkspaceID, newStatus, errText)
			return err
		}
		_, err := tx.Exec(ctx, `
			UPDATE plaid_items
			SET last_sync_status = 'ERROR',
			    last_sync_error = $3
			WHERE id = $1 AND workspace_id = $2 AND status <> 'removed'
		`, input.PlaidItemID, input.WorkspaceID, errText)
		return err
	})
}

type linkedPlaidAccount struct {
	budgetAccountID uuid.UUID
	acctType        account.AccountType
}

func (a *PlaidActivities) persistPlaidSyncPage(
	ctx context.Context,
	input SyncPlaidItemInput,
	resp *plaid.TransactionsSyncResponse,
	normalizer merchant.Normalizer,
	result *PlaidSyncResult,
) error {
	if resp == nil {
		return nil
	}
	tx, err := db.BeginWorkspaceTx(ctx, a.Pool, input.UserID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Update plaid_accounts balances & linked budget account balances.
	for _, pa := range resp.Accounts {
		var curBal, availBal *decimal.Decimal
		if pa.Balances.Current != nil {
			d := decimal.NewFromFloat(*pa.Balances.Current).Round(2)
			curBal = &d
		}
		if pa.Balances.Available != nil {
			d := decimal.NewFromFloat(*pa.Balances.Available).Round(2)
			availBal = &d
		}
		iso := "USD"
		if pa.Balances.IsoCurrencyCode != nil && strings.TrimSpace(*pa.Balances.IsoCurrencyCode) != "" {
			iso = strings.TrimSpace(*pa.Balances.IsoCurrencyCode)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE plaid_accounts
			SET name = $3,
			    mask = $4,
			    account_type = $5,
			    account_subtype = $6,
			    current_balance = COALESCE($7, current_balance),
			    available_balance = $8,
			    iso_currency_code = $9,
			    updated_at = NOW()
			WHERE plaid_item_id = $1 AND plaid_account_id = $2 AND workspace_id = $10
		`, input.PlaidItemID, pa.AccountID, pa.Name, pa.Mask, pa.Type, pa.Subtype,
			curBal, availBal, iso, input.WorkspaceID); err != nil {
			return err
		}
	}

	acctMap := make(map[string]linkedPlaidAccount)
	rows, err := tx.Query(ctx, `
		SELECT pa.plaid_account_id, a.id, a.type::text
		FROM plaid_accounts pa
		JOIN accounts a ON a.id = pa.budget_account_id AND a.workspace_id = pa.workspace_id
		WHERE pa.plaid_item_id = $1 AND pa.workspace_id = $2 AND pa.budget_account_id IS NOT NULL
	`, input.PlaidItemID, input.WorkspaceID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var extID string
		var budgetID uuid.UUID
		var tStr string
		if err := rows.Scan(&extID, &budgetID, &tStr); err != nil {
			rows.Close()
			return err
		}
		acctMap[extID] = linkedPlaidAccount{
			budgetAccountID: budgetID,
			acctType:        account.AccountType(tStr),
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	for _, pa := range resp.Accounts {
		linked, ok := acctMap[pa.AccountID]
		if !ok || pa.Balances.Current == nil {
			continue
		}
		bal := plaid.LedgerBalanceFromPlaid(linked.acctType, *pa.Balances.Current)
		if _, err := tx.Exec(ctx, `
			UPDATE accounts SET current_balance = $2, updated_at = NOW()
			WHERE id = $1 AND workspace_id = $3
		`, linked.budgetAccountID, bal, input.WorkspaceID); err != nil {
			return err
		}
	}

	closedMonths, err := loadClosedMonths(ctx, tx, input.WorkspaceID)
	if err != nil {
		return err
	}
	manualPool, err := loadTxPool(ctx, tx, input.WorkspaceID, "origin = 'MANUAL_OFFLINE'")
	if err != nil {
		return err
	}
	tombstones, err := loadPendingTombstones(ctx, tx, input.WorkspaceID)
	if err != nil {
		return err
	}

	now := a.currentTime().UTC()

	// Process added & modified transactions.
	upserts := make([]plaid.PlaidTransactionDTO, 0, len(resp.Added)+len(resp.Modified))
	upserts = append(upserts, resp.Added...)
	upserts = append(upserts, resp.Modified...)
	result.FetchedCount += len(upserts) + len(resp.Removed)

	for idx, dto := range upserts {
		isModified := idx >= len(resp.Added)
		linked, ok := acctMap[dto.AccountID]
		if !ok {
			continue
		}

		extID := plaidExternalTxID(dto.TransactionID)
		amt := plaid.LedgerAmountFromPlaid(dto.Amount)
		txDate := parsePlaidDate(dto.Date, dto.AuthorizedDate, now)
		status := "POSTED"
		if dto.Pending {
			status = "PENDING"
		}
		isCleared := !dto.Pending
		mRaw := plaidMerchantRaw(dto)
		cleanName := normalizer.Clean(mRaw)
		var pfcPtr *string
		if dto.PersonalFinanceCategory != nil && strings.TrimSpace(dto.PersonalFinanceCategory.Primary) != "" {
			p := strings.TrimSpace(dto.PersonalFinanceCategory.Primary)
			pfcPtr = &p
		}

		existing, found, err := findTxByExternalID(ctx, tx, input.WorkspaceID, extID)
		if err != nil {
			return err
		}
		if found {
			if closedMonths[effectiveMonthKey(existing.TransactionDate, existing.BudgetMonth)] {
				continue
			}
			var cleanPtr *string
			uneditedMerchant := strings.TrimSpace(existing.MerchantClean) == "" ||
				existing.MerchantClean == normalizer.Clean(existing.MerchantRaw)
			if uneditedMerchant && cleanName != "" {
				cleanPtr = &cleanName
			}
			if _, err := tx.Exec(ctx, `
				UPDATE transactions
				SET amount = $2,
				    merchant_raw = $3,
				    merchant_clean = COALESCE($4::text, merchant_clean),
				    transaction_date = $5,
				    status = $6,
				    is_cleared = $7,
				    plaid_personal_finance_category = COALESCE($8::text, plaid_personal_finance_category)
				WHERE id = $1 AND workspace_id = $9
			`, existing.ID, amt, mRaw, cleanPtr, txDate.Format("2006-01-02"), status, isCleared, pfcPtr, input.WorkspaceID); err != nil {
				return err
			}
			if err := reconcileSplitsOnSettle(
				ctx, tx, input.WorkspaceID, existing.ID,
				existing.Amount, amt, status, isCleared, mRaw, cleanName, txDate, existing.BudgetMonth,
			); err != nil {
				return err
			}
			if isModified {
				result.ModifiedCount++
			}
			continue
		}

		// Settle pending Plaid row when Plaid provides pending_transaction_id.
		if dto.PendingTransactionID != nil && strings.TrimSpace(*dto.PendingTransactionID) != "" {
			pendingExtID := plaidExternalTxID(*dto.PendingTransactionID)
			pendingRec, pFound, err := findTxByExternalID(ctx, tx, input.WorkspaceID, pendingExtID)
			if err != nil {
				return err
			}
			if pFound && pendingRec.Status == "PENDING" {
				delta := amt.Abs().Sub(pendingRec.Amount.Abs()).Round(2)
				if err := settlePendingRow(
					ctx, tx, input.WorkspaceID, pendingRec,
					extID, amt, mRaw, cleanName, txDate, delta, normalizer, closedMonths,
				); err != nil {
					return err
				}
				if err := recordPendingTombstone(ctx, tx, input.WorkspaceID, pendingExtID, "SETTLED"); err != nil {
					return err
				}
				tombstones[pendingExtID] = true
				if pfcPtr != nil {
					if _, err := tx.Exec(ctx, `
						UPDATE transactions SET plaid_personal_finance_category = $2 WHERE id = $1 AND workspace_id = $3
					`, pendingRec.ID, pfcPtr, input.WorkspaceID); err != nil {
						return err
					}
				}
				result.SettledCount++
				continue
			}
		}

		if status == "PENDING" && tombstones[extID] {
			continue
		}

		// Manual-to-bank deduplication.
		incoming := TxRecord{
			AccountID:       linked.budgetAccountID,
			ExternalID:      extID,
			Amount:          amt,
			MerchantRaw:     mRaw,
			MerchantClean:   cleanName,
			TransactionDate: txDate,
			Status:          status,
		}
		manualMatch := MatchIncomingBankToManual(incoming, manualPool)
		if manualMatch.Matched {
			var existingManual TxRecord
			for _, m := range manualPool {
				if m.ID == manualMatch.ManualTxID {
					existingManual = m
					break
				}
			}
			if _, err := tx.Exec(ctx, `
				UPDATE transactions
				SET external_transaction_id = $2,
				    origin = 'BANK_FEED',
				    status = $3,
				    is_cleared = $4,
				    merchant_clean = COALESCE(NULLIF(merchant_clean, ''), $5),
				    amount = $6,
				    plaid_personal_finance_category = COALESCE($7::text, plaid_personal_finance_category)
				WHERE id = $1 AND workspace_id = $8
			`, manualMatch.ManualTxID, extID, status, isCleared, cleanName, amt, pfcPtr, input.WorkspaceID); err != nil {
				return err
			}
			if err := reconcileSplitsOnSettle(
				ctx, tx, input.WorkspaceID, manualMatch.ManualTxID,
				existingManual.Amount, amt, status, isCleared,
				existingManual.MerchantRaw, cleanName, existingManual.TransactionDate, existingManual.BudgetMonth,
			); err != nil {
				return err
			}
			manualPool = removePoolItem(manualPool, manualMatch.ManualTxID)
			result.ManualMatchedCount++
			continue
		}

		var cleanPtr *string
		if cleanName != "" {
			cleanPtr = &cleanName
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (
				workspace_id, account_id, external_transaction_id, origin, status,
				amount, merchant_raw, merchant_clean, transaction_date, is_cleared,
				plaid_personal_finance_category
			)
			VALUES ($1, $2, $3, 'BANK_FEED', $4, $5, $6, $7, $8, $9, $10)
		`, input.WorkspaceID, linked.budgetAccountID, extID, status, amt, mRaw, cleanPtr,
			txDate.Format("2006-01-02"), isCleared, pfcPtr); err != nil {
			return err
		}
		result.AddedCount++
	}

	// Process removed transactions.
	for _, rem := range resp.Removed {
		extID := plaidExternalTxID(rem.TransactionID)
		existing, found, err := findTxByExternalID(ctx, tx, input.WorkspaceID, extID)
		if err != nil {
			return err
		}
		if !found || closedMonths[effectiveMonthKey(existing.TransactionDate, existing.BudgetMonth)] {
			continue
		}
		if existing.TransferLinkedID != nil {
			var counterpartSynthetic bool
			_ = tx.QueryRow(ctx, `
				SELECT is_synthetic_transfer FROM transactions WHERE id = $1 AND workspace_id = $2
			`, *existing.TransferLinkedID, input.WorkspaceID).Scan(&counterpartSynthetic)
			if _, err := tx.Exec(ctx, `
				UPDATE transactions SET transfer_linked_transaction_id = NULL WHERE id = $1 AND workspace_id = $2
			`, *existing.TransferLinkedID, input.WorkspaceID); err != nil {
				return err
			}
			if counterpartSynthetic {
				if _, err := tx.Exec(ctx, `
					DELETE FROM transactions WHERE id = $1 AND workspace_id = $2 AND is_synthetic_transfer = TRUE
				`, *existing.TransferLinkedID, input.WorkspaceID); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM transactions WHERE id = $1 AND workspace_id = $2
		`, existing.ID, input.WorkspaceID); err != nil {
			return err
		}
		result.RemovedCount++
	}

	// Persist cursor & sync status atomically with the batch.
	if resp.HasMore {
		if _, err := tx.Exec(ctx, `
			UPDATE plaid_items
			SET sync_cursor = $3
			WHERE id = $1 AND workspace_id = $2
		`, input.PlaidItemID, input.WorkspaceID, resp.NextCursor); err != nil {
			return err
		}
	} else {
		if _, err := tx.Exec(ctx, `
			UPDATE plaid_items
			SET sync_cursor = $3,
			    last_synced_at = NOW(),
			    last_sync_status = 'OK',
			    last_sync_error = NULL
			WHERE id = $1 AND workspace_id = $2
		`, input.PlaidItemID, input.WorkspaceID, resp.NextCursor); err != nil {
			return err
		}
	}

	return tx.Commit(ctx)
}

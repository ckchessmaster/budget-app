package activities

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/stripefc"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/ckchessmaster/budget-app/backend/pkg/merchant"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

type StripeActivities struct {
	Pool   *pgxpool.Pool
	Client stripefc.Client
	Now    func() time.Time
}

func (a *StripeActivities) currentTime() time.Time {
	if a != nil && a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

type SyncStripeAccountInput struct {
	temporalinternal.SyncScope
	StripeAccountID uuid.UUID
}

type StripeSyncResult struct {
	FetchedCount        int      `json:"fetched_count"`
	AddedCount          int      `json:"added_count"`
	UpdatedCount        int      `json:"updated_count"`
	VoidedCount         int      `json:"voided_count"`
	SettledCount        int      `json:"settled_count"`
	ManualMatchedCount  int      `json:"manual_matched_count"`
	AdoptedCount        int      `json:"adopted_count,omitempty"`
	SkippedCutoverCount int      `json:"skipped_cutover_count,omitempty"`
	Warnings            []string `json:"warnings,omitempty"`
}

// ListActiveStripeAccountsActivity returns all active mapped stripe_fc_accounts IDs
// for a workspace when workspace_stripe_quotas.stripe_enabled is true.
func (a *StripeActivities) ListActiveStripeAccountsActivity(ctx context.Context, scope temporalinternal.SyncScope) ([]uuid.UUID, error) {
	if a == nil || a.Client == nil {
		return nil, nil
	}
	ctx = db.WithWorkspaceID(ctx, scope.WorkspaceID)
	var ids []uuid.UUID
	err := db.WithWorkspaceTx(ctx, a.Pool, scope.UserID, func(tx pgx.Tx) error {
		var enabled bool
		err := tx.QueryRow(ctx, `
			SELECT COALESCE(
				(SELECT stripe_enabled FROM workspace_stripe_quotas WHERE workspace_id = $1),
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
			FROM stripe_fc_accounts
			WHERE workspace_id = $1
			  AND status IN ('active', 'upcoming_deactivation')
			  AND budget_account_id IS NOT NULL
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

func stripeExternalTxID(stripeTxID string) string {
	return "stripe:" + strings.TrimSpace(stripeTxID)
}

func stripeTxDate(dto stripefc.TransactionDTO, fallback time.Time) time.Time {
	if dto.PostedAt > 0 {
		return time.Unix(dto.PostedAt, 0).UTC()
	}
	if dto.TransactedAt > 0 {
		return time.Unix(dto.TransactedAt, 0).UTC()
	}
	return fallback.UTC()
}

func stripeCountsTowardBalance(txTimestamp time.Time, anchor *time.Time) bool {
	if anchor == nil {
		return true
	}
	return txTimestamp.After(*anchor)
}

type RefreshStripeBalanceInput struct {
	temporalinternal.SyncScope
	StripeAccountID uuid.UUID `json:"stripe_account_id"`
	Force           bool      `json:"force,omitempty"`
}

type RefreshStripeBalanceResult struct {
	Status  string `json:"status"`
	Warning string `json:"warning,omitempty"`
}

// RefreshStripeBalanceActivity triggers a paid ($0.10) Stripe balance refresh for an
// active account, guarded by a 25-day dedup window unless Force is true. Missing
// "balances" permission on legacy accounts is returned as a non-fatal warning.
func (a *StripeActivities) RefreshStripeBalanceActivity(ctx context.Context, input RefreshStripeBalanceInput) (RefreshStripeBalanceResult, error) {
	var result RefreshStripeBalanceResult
	if a == nil || a.Client == nil {
		result.Status = "skipped_inactive"
		return result, nil
	}
	ctx = db.WithWorkspaceID(ctx, input.WorkspaceID)

	var fcaID string
	var institutionName string
	var budgetAccountID uuid.UUID
	var status string
	var lastRefreshedAt *time.Time
	var stripeEnabled bool
	var found bool

	if err := db.WithWorkspaceTx(ctx, a.Pool, input.UserID, func(tx pgx.Tx) error {
		var budgetIDPtr *uuid.UUID
		err := tx.QueryRow(ctx, `
			SELECT sa.stripe_account_id, COALESCE(sa.institution_name, ''), sa.budget_account_id, sa.status, sa.last_balance_refreshed_at,
			       COALESCE((SELECT q.stripe_enabled FROM workspace_stripe_quotas q WHERE q.workspace_id = sa.workspace_id), FALSE)
			FROM stripe_fc_accounts sa
			WHERE sa.id = $1 AND sa.workspace_id = $2
		`, input.StripeAccountID, input.WorkspaceID).Scan(&fcaID, &institutionName, &budgetIDPtr, &status, &lastRefreshedAt, &stripeEnabled)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if budgetIDPtr != nil {
			budgetAccountID = *budgetIDPtr
		}
		return nil
	}); err != nil {
		return result, err
	}

	if !found || !stripeEnabled || (status != "active" && status != "upcoming_deactivation") {
		result.Status = "skipped_inactive"
		return result, nil
	}

	if !input.Force && lastRefreshedAt != nil && a.currentTime().UTC().Sub(*lastRefreshedAt) < 25*24*time.Hour {
		result.Status = "skipped_recent"
		return result, nil
	}

	res, err := a.Client.RefreshBalance(ctx, fcaID)
	if err != nil {
		if stripefc.IsMissingBalancesPermissionError(err) {
			result.Status = "warning"
			result.Warning = "balances_permission_missing"
			return result, nil
		}
		return result, err
	}

	if res != nil && strings.EqualFold(res.Status, "succeeded") {
		snap := res.Snapshot
		if snap == nil {
			snap, _ = a.Client.GetAccountBalance(ctx, fcaID)
		}
		if snap != nil {
			if err := db.WithWorkspaceTx(ctx, a.Pool, input.UserID, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, `
					UPDATE stripe_fc_accounts
					SET last_known_balance = $2,
					    last_balance_as_of = $3,
					    last_balance_refreshed_at = NOW(),
					    updated_at = NOW()
					WHERE id = $1 AND workspace_id = $4
				`, input.StripeAccountID, snap.LedgerBalance, snap.AsOf, input.WorkspaceID); err != nil {
					return err
				}
				if budgetAccountID != uuid.Nil {
					if _, err := tx.Exec(ctx, `
						UPDATE accounts
						SET current_balance = $2, updated_at = NOW()
						WHERE id = $1 AND workspace_id = $3
					`, budgetAccountID, snap.LedgerBalance, input.WorkspaceID); err != nil {
						return err
					}
				}
				_, err := tx.Exec(ctx, `
					INSERT INTO stripe_balance_refresh_events (
						workspace_id, stripe_account_id, stripe_fca_id, institution_name, source, unit_cost_cents
					)
					VALUES ($1, $2, $3, $4, 'month_end', 10)
				`, input.WorkspaceID, input.StripeAccountID, fcaID, institutionName)
				return err
			}); err != nil {
				return result, err
			}
			result.Status = "refreshed"
			return result, nil
		}
	}

	if err := db.WithWorkspaceTx(ctx, a.Pool, input.UserID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			UPDATE stripe_fc_accounts
			SET last_balance_refreshed_at = NOW(), updated_at = NOW()
			WHERE id = $1 AND workspace_id = $2
		`, input.StripeAccountID, input.WorkspaceID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO stripe_balance_refresh_events (
				workspace_id, stripe_account_id, stripe_fca_id, institution_name, source, unit_cost_cents
			)
			VALUES ($1, $2, $3, $4, 'month_end', 10)
		`, input.WorkspaceID, input.StripeAccountID, fcaID, institutionName)
		return err
	}); err != nil {
		return result, err
	}

	result.Status = "pending"
	return result, nil
}

// SyncStripeAccountActivity pages Stripe Financial Connections transactions.list
// (zero extra refresh charge; never calls balance-refresh APIs), reconciles into
// the mapped budget account, and updates last_refresh_id atomically.
func (a *StripeActivities) SyncStripeAccountActivity(ctx context.Context, input SyncStripeAccountInput) (StripeSyncResult, error) {
	var result StripeSyncResult
	if a == nil || a.Client == nil {
		return result, nil
	}
	ctx = db.WithWorkspaceID(ctx, input.WorkspaceID)

	var fcaID string
	var budgetAccountID uuid.UUID
	var status string
	var lastRefreshID string
	var lastBalanceAsOf *time.Time
	var stripeEnabled bool
	var found bool

	if err := db.WithWorkspaceTx(ctx, a.Pool, input.UserID, func(tx pgx.Tx) error {
		var budgetIDPtr *uuid.UUID
		var refreshPtr *string
		err := tx.QueryRow(ctx, `
			SELECT sa.stripe_account_id, sa.budget_account_id, sa.status, sa.last_refresh_id,
			       sa.last_balance_as_of,
			       COALESCE((SELECT q.stripe_enabled FROM workspace_stripe_quotas q WHERE q.workspace_id = sa.workspace_id), FALSE)
			FROM stripe_fc_accounts sa
			WHERE sa.id = $1 AND sa.workspace_id = $2
		`, input.StripeAccountID, input.WorkspaceID).Scan(&fcaID, &budgetIDPtr, &status, &refreshPtr, &lastBalanceAsOf, &stripeEnabled)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if budgetIDPtr != nil {
			budgetAccountID = *budgetIDPtr
		}
		if refreshPtr != nil {
			lastRefreshID = *refreshPtr
		}
		return nil
	}); err != nil {
		return result, err
	}

	if !found || !stripeEnabled || budgetAccountID == uuid.Nil || (status != "active" && status != "upcoming_deactivation") {
		return result, nil
	}

	txs, err := a.Client.ListTransactions(ctx, fcaID, lastRefreshID)
	if err != nil {
		_ = db.WithWorkspaceTx(ctx, a.Pool, input.UserID, func(tx pgx.Tx) error {
			_, dbErr := tx.Exec(ctx, `
				UPDATE stripe_fc_accounts
				SET last_sync_status = 'ERROR', last_sync_error = $2, updated_at = NOW()
				WHERE id = $1 AND workspace_id = $3
			`, input.StripeAccountID, err.Error(), input.WorkspaceID)
			return dbErr
		})
		return result, err
	}

	result.FetchedCount = len(txs)
	newestRefreshID := lastRefreshID

	if err := db.WithWorkspaceTx(ctx, a.Pool, input.UserID, func(tx pgx.Tx) error {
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
		pendingPool, err := loadTxPool(ctx, tx, input.WorkspaceID, "status = 'PENDING' AND origin = 'BANK_FEED'")
		if err != nil {
			return err
		}
		cutoverDates, err := loadFeedCutoverDates(ctx, tx, input.WorkspaceID, []uuid.UUID{budgetAccountID})
		if err != nil {
			return err
		}

		normalizer := merchant.NewStandardNormalizer()
		now := a.currentTime().UTC()

		var crossIncomings []TxRecord
		for _, dto := range txs {
			if strings.EqualFold(dto.Status, "pending") || strings.EqualFold(dto.Status, "void") {
				continue
			}
			extID := stripeExternalTxID(dto.ID)
			txDate := stripeTxDate(dto, now)
			if tombstones[extID] || ShouldSkipBeforeCutover(txDate, cutoverDates[budgetAccountID]) {
				continue
			}
			mRaw := strings.TrimSpace(dto.Description)
			if mRaw == "" {
				mRaw = "Unknown"
			}
			crossIncomings = append(crossIncomings, TxRecord{
				AccountID:       budgetAccountID,
				ExternalID:      extID,
				Amount:          stripefc.LedgerAmountFromStripe(dto.Amount),
				MerchantRaw:     mRaw,
				MerchantClean:   normalizer.Clean(mRaw),
				TransactionDate: txDate,
				Status:          "POSTED",
			})
		}
		crossPool, err := loadCrossProviderPostedPool(ctx, tx, input.WorkspaceID, crossIncomings)
		if err != nil {
			return err
		}
		adoptedIDs := make(map[uuid.UUID]bool)
		balanceDelta := decimal.Zero

		for _, dto := range txs {
			if strings.TrimSpace(dto.TransactionRefresh) != "" {
				newestRefreshID = strings.TrimSpace(dto.TransactionRefresh)
			}

			extID := stripeExternalTxID(dto.ID)
			if strings.EqualFold(dto.Status, "void") {
				existing, exFound, exErr := findTxByExternalID(ctx, tx, input.WorkspaceID, extID)
				if exErr != nil {
					return exErr
				}
				if exFound && !closedMonths[effectiveMonthKey(existing.TransactionDate, existing.BudgetMonth)] {
					if _, delErr := tx.Exec(ctx, `
						DELETE FROM transactions WHERE id = $1 AND workspace_id = $2
					`, existing.ID, input.WorkspaceID); delErr != nil {
						return delErr
					}
					if stripeCountsTowardBalance(stripeTxDate(dto, existing.TransactionDate), lastBalanceAsOf) {
						balanceDelta = balanceDelta.Sub(existing.Amount)
					}
					result.VoidedCount++
				}
				continue
			}

			amt := stripefc.LedgerAmountFromStripe(dto.Amount)
			txDate := stripeTxDate(dto, now)
			isPending := strings.EqualFold(dto.Status, "pending")
			txStatus := "POSTED"
			isCleared := true
			if isPending {
				txStatus = "PENDING"
				isCleared = false
			}
			mRaw := strings.TrimSpace(dto.Description)
			if mRaw == "" {
				mRaw = "Unknown"
			}
			cleanName := normalizer.Clean(mRaw)

			incoming := TxRecord{
				AccountID:       budgetAccountID,
				ExternalID:      extID,
				Amount:          amt,
				MerchantRaw:     mRaw,
				MerchantClean:   cleanName,
				TransactionDate: txDate,
				Status:          txStatus,
			}

			if txStatus == "POSTED" {
				if tombstones[extID] {
					continue
				}
				if ShouldSkipBeforeCutover(txDate, cutoverDates[budgetAccountID]) {
					result.SkippedCutoverCount++
					continue
				}
			}

			existing, exFound, exErr := findTxByExternalID(ctx, tx, input.WorkspaceID, extID)
			if exErr != nil {
				return exErr
			}
			if exFound {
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
					    is_cleared = $7
					WHERE id = $1 AND workspace_id = $8
				`, existing.ID, amt, mRaw, cleanPtr, txDate.Format("2006-01-02"), txStatus, isCleared, input.WorkspaceID); err != nil {
					return err
				}
				if err := reconcileSplitsOnSettle(
					ctx, tx, input.WorkspaceID, existing.ID,
					existing.Amount, amt, txStatus, isCleared, mRaw, cleanName, txDate, existing.BudgetMonth,
				); err != nil {
					return err
				}
				if stripeCountsTowardBalance(txDate, lastBalanceAsOf) {
					balanceDelta = balanceDelta.Add(amt.Sub(existing.Amount))
				}
				result.UpdatedCount++
				continue
			}

			if txStatus == "POSTED" && len(crossPool) > 0 {
				if match := MatchIncomingPostedCrossProvider(incoming, crossPool, crossIncomings, adoptedIDs); match.IsMatched {
					var existingCross TxRecord
					for _, p := range crossPool {
						if p.ID == match.ExistingID {
							existingCross = p
							break
						}
					}
					if closedMonths[effectiveMonthKey(existingCross.TransactionDate, existingCross.BudgetMonth)] {
						continue
					}
					if err := adoptCrossProviderPostedTx(
						ctx, tx, input.WorkspaceID, existingCross.ID, extID, nil,
					); err != nil {
						return err
					}
					if existingCross.ExternalID != "" && existingCross.ExternalID != extID {
						if err := recordPendingTombstone(ctx, tx, input.WorkspaceID, existingCross.ExternalID, "MERGED"); err != nil {
							return err
						}
						tombstones[existingCross.ExternalID] = true
					}
					adoptedIDs[existingCross.ID] = true
					result.AdoptedCount++
					continue
				}
			}

			if txStatus == "POSTED" && len(pendingPool) > 0 {
				if match := MatchPostedToPendingExact(incoming, pendingPool, nil); match.IsMatched {
					var pendingRec TxRecord
					for _, p := range pendingPool {
						if p.ID == match.ExistingID {
							pendingRec = p
							break
						}
					}
					delta := amt.Abs().Sub(pendingRec.Amount.Abs()).Round(2)
					if err := settlePendingRow(
						ctx, tx, input.WorkspaceID, pendingRec,
						extID, amt, mRaw, cleanName, txDate, delta, normalizer, closedMonths,
					); err != nil {
						return err
					}
					if err := dismissPendingUnmergedAlertsForTx(ctx, tx, input.WorkspaceID, pendingRec.ID); err != nil {
						return err
					}
					if pendingRec.ExternalID != "" && pendingRec.ExternalID != extID {
						if err := recordPendingTombstone(ctx, tx, input.WorkspaceID, pendingRec.ExternalID, "SETTLED"); err != nil {
							return err
						}
						tombstones[pendingRec.ExternalID] = true
					}
					pendingPool = removePoolItem(pendingPool, match.ExistingID)
					if stripeCountsTowardBalance(txDate, lastBalanceAsOf) {
						balanceDelta = balanceDelta.Add(amt.Sub(pendingRec.Amount))
					}
					result.SettledCount++
					continue
				}
			}

			if isPending && tombstones[extID] {
				continue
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
					    amount = $6
					WHERE id = $1 AND workspace_id = $7
				`, manualMatch.ManualTxID, extID, txStatus, isCleared, cleanName, amt, input.WorkspaceID); err != nil {
					return err
				}
				if err := reconcileSplitsOnSettle(
					ctx, tx, input.WorkspaceID, manualMatch.ManualTxID,
					existingManual.Amount, amt, txStatus, isCleared,
					existingManual.MerchantRaw, cleanName, existingManual.TransactionDate, existingManual.BudgetMonth,
				); err != nil {
					return err
				}
				manualPool = removePoolItem(manualPool, manualMatch.ManualTxID)
				if stripeCountsTowardBalance(txDate, lastBalanceAsOf) {
					balanceDelta = balanceDelta.Add(amt.Sub(existingManual.Amount))
				}
				result.ManualMatchedCount++
				continue
			}

			if closedMonths[txDate.UTC().Format("2006-01")] {
				continue
			}

			var cleanArg *string
			if strings.TrimSpace(cleanName) != "" {
				c := cleanName
				cleanArg = &c
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO transactions (
					workspace_id, account_id, external_transaction_id, origin, status,
					amount, merchant_raw, merchant_clean, transaction_date, is_cleared
				)
				VALUES ($1, $2, $3, 'BANK_FEED', $4, $5, $6, $7, $8, $9)
			`, input.WorkspaceID, budgetAccountID, extID, txStatus, amt, mRaw, cleanArg, txDate.Format("2006-01-02"), isCleared); err != nil {
				return err
			}
			if stripeCountsTowardBalance(txDate, lastBalanceAsOf) {
				balanceDelta = balanceDelta.Add(amt)
			}
			result.AddedCount++
		}

		if !balanceDelta.IsZero() {
			if _, err := tx.Exec(ctx, `
				UPDATE accounts SET current_balance = current_balance + $2, updated_at = NOW()
				WHERE id = $1 AND workspace_id = $3
			`, budgetAccountID, balanceDelta.Round(2), input.WorkspaceID); err != nil {
				return err
			}
		}

		var refreshArg *string
		if strings.TrimSpace(newestRefreshID) != "" {
			r := strings.TrimSpace(newestRefreshID)
			refreshArg = &r
		}
		_, err = tx.Exec(ctx, `
			UPDATE stripe_fc_accounts
			SET last_refresh_id = COALESCE($2, last_refresh_id),
			    last_synced_at = NOW(),
			    last_sync_status = 'SUCCESS',
			    last_sync_error = NULL,
			    updated_at = NOW()
			WHERE id = $1 AND workspace_id = $3
		`, input.StripeAccountID, refreshArg, input.WorkspaceID)
		return err
	}); err != nil {
		return result, err
	}

	return result, nil
}

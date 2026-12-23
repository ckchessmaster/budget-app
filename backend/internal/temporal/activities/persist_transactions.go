package activities

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/simplefin"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/ckchessmaster/budget-app/backend/pkg/merchant"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type PersistTransactionsInput struct {
	temporalinternal.SyncScope

	Data *simplefin.DataResponse
}

type PersistTransactionsResult struct {
	FetchedCount            int      `json:"fetched_count"`
	InsertedCount           int      `json:"inserted_count"`
	SettledCount            int      `json:"settled_count"`
	RetroactiveMergedCount  int      `json:"retroactive_merged_count,omitempty"`
	ReissuedMergedCount     int      `json:"reissued_merged_count,omitempty"`
	PrunedPendingCount      int      `json:"pruned_pending_count,omitempty"`
	ManualMatchedCount      int      `json:"manual_matched_count"`
	AdoptedCount            int      `json:"adopted_count,omitempty"`
	SkippedCutoverCount     int      `json:"skipped_cutover_count,omitempty"`
	SkippedBalanceOnlyCount int      `json:"skipped_balance_only_count,omitempty"`
	Warnings                []string `json:"warnings,omitempty"`
}

// Provider and kind values for pending_unmerged_alerts rows.
const (
	pendingAlertProviderSimpleFIN = "SIMPLEFIN"
	pendingAlertProviderPlaid     = "PLAID"
	pendingAlertKindDropped       = "DROPPED"
	pendingAlertKindPruned        = "PRUNED"
)

// alertMerchantName picks the most user-readable merchant label for an alert snapshot.
func alertMerchantName(p TxRecord) string {
	if name := strings.TrimSpace(p.MerchantClean); name != "" {
		return name
	}
	return strings.TrimSpace(p.MerchantRaw)
}

// recordPendingUnmergedAlert records a pending_unmerged_alerts row so the Budget page can
// surface an actionable banner and EvaluateNotificationsActivity can send one grouped Web Push.
//
// DROPPED alerts are idempotent per transaction: the open-dropped partial unique index backs a
// NOT EXISTS pre-check, so a sync retry (or a row re-flagged on a later sync) never stacks a
// duplicate. PRUNED alerts reference a row that is about to be deleted and therefore store no
// transaction_id — they are informational snapshots keyed on merchant/amount/date/account.
func recordPendingUnmergedAlert(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	provider, kind string,
	accountID uuid.UUID,
	transactionID *uuid.UUID,
	merchantName string,
	amount decimal.Decimal,
	txDate time.Time,
) error {
	if kind == pendingAlertKindDropped && transactionID != nil {
		var exists bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM pending_unmerged_alerts
				WHERE workspace_id = $1 AND transaction_id = $2
				  AND kind = $3 AND dismissed_at IS NULL
			)
		`, workspaceID, *transactionID, pendingAlertKindDropped).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return nil
		}
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO pending_unmerged_alerts (
			workspace_id, account_id, transaction_id, provider, kind,
			merchant_name, amount, transaction_date
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`, workspaceID, accountID, transactionID, provider, kind,
		merchantName, amount.Round(2), txDate.UTC().Format("2006-01-02"))
	return err
}

// dismissPendingUnmergedAlertsForTx closes any open DROPPED alert for a transaction that has
// since settled in place, been retroactively merged, been re-issued into, or been manually
// resolved. PRUNED alerts carry no transaction_id and are untouched.
func dismissPendingUnmergedAlertsForTx(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID, transactionID uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		UPDATE pending_unmerged_alerts
		SET dismissed_at = NOW()
		WHERE workspace_id = $1 AND transaction_id = $2
		  AND kind = $3 AND dismissed_at IS NULL
	`, workspaceID, transactionID, pendingAlertKindDropped)
	return err
}

// hasPendingManualEdits reports whether a pending row carries user work that must not be
// deleted automatically: splits, a receipt link, notes, a manual category/income assignment,
// a budget-month override, or a hand-renamed merchant.
func hasPendingManualEdits(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	p TxRecord,
	normalizer merchant.Normalizer,
) (bool, error) {
	var hasReceiptLink bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM transaction_receipt_links
			WHERE transaction_id = $1 AND workspace_id = $2
		)
	`, p.ID, workspaceID).Scan(&hasReceiptLink); err != nil {
		return false, err
	}
	return p.HasSplits ||
		hasReceiptLink ||
		(p.UserNotes != nil && strings.TrimSpace(*p.UserNotes) != "") ||
		((p.CategoryID != nil || p.PlannedIncomeID != nil) && p.CategorizedBy == "MANUAL") ||
		p.BudgetMonth != nil ||
		(strings.TrimSpace(p.MerchantClean) != "" &&
			p.MerchantClean != normalizer.Clean(p.MerchantRaw) &&
			p.AppliedRuleID == nil), nil
}

// flagPendingDropped marks a pending row as dropped (kept for manual resolution) and records a
// DROPPED alert. Idempotent: re-flagging an already-alerted row does not duplicate the alert.
func flagPendingDropped(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	p TxRecord,
	now time.Time,
	provider string,
) error {
	nextSyncs := p.PendingMissingSyncs + 1
	missingSince := now
	if p.PendingMissingSince != nil && !p.PendingMissingSince.IsZero() {
		missingSince = p.PendingMissingSince.UTC()
	}
	if _, err := tx.Exec(ctx, `
		UPDATE transactions
		SET pending_missing_since = $3,
		    pending_missing_syncs = $4,
		    pending_dropped = TRUE
		WHERE id = $1 AND workspace_id = $2
	`, p.ID, workspaceID, missingSince, nextSyncs); err != nil {
		return err
	}
	// Only a fresh drop records an alert. A row already flagged on an earlier sync just
	// advances its missing-counter, so a user who dismissed the alert is not re-notified on
	// every sync while the row stays unresolved. A genuinely new drop event (the row was
	// re-seen by the bank, which clears the flag, and dropped again) flags afresh and alerts.
	if p.PendingDropped {
		return nil
	}
	txID := p.ID
	return recordPendingUnmergedAlert(ctx, tx, workspaceID, provider, pendingAlertKindDropped,
		p.AccountID, &txID, alertMerchantName(p), p.Amount, p.TransactionDate)
}

// pruneOrFlagPending resolves a missing pending row that Step 3a could not merge: unedited rows
// in open months are deleted immediately (with a PRUNED alert), edited or closed-month rows are
// flagged dropped (with a DROPPED alert) so the user can resolve them by hand.
func pruneOrFlagPending(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	p TxRecord,
	closedMonths map[string]bool,
	normalizer merchant.Normalizer,
	now time.Time,
	result *PersistTransactionsResult,
	provider string,
) error {
	hasManualEdits, err := hasPendingManualEdits(ctx, tx, workspaceID, p, normalizer)
	if err != nil {
		return err
	}
	inClosedMonth := closedMonths[effectiveMonthKey(p.TransactionDate, p.BudgetMonth)]

	if !hasManualEdits && !inClosedMonth {
		if err := recordPendingUnmergedAlert(ctx, tx, workspaceID, provider, pendingAlertKindPruned,
			p.AccountID, nil, alertMerchantName(p), p.Amount, p.TransactionDate); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM transactions
			WHERE id = $1 AND workspace_id = $2
		`, p.ID, workspaceID); err != nil {
			return err
		}
		result.PrunedPendingCount++
		return nil
	}

	return flagPendingDropped(ctx, tx, workspaceID, p, now, provider)
}

func removePoolItem(pool []TxRecord, id uuid.UUID) []TxRecord {
	for i := range pool {
		if pool[i].ID == id {
			return append(pool[:i], pool[i+1:]...)
		}
	}
	return pool
}

func effectiveMonthKey(txDate time.Time, budgetMonth *time.Time) string {
	if budgetMonth != nil && !budgetMonth.IsZero() {
		return budgetMonth.UTC().Format("2006-01")
	}
	return txDate.UTC().Format("2006-01")
}

func formatBudgetMonthPtr(m *time.Time) *string {
	if m == nil || m.IsZero() {
		return nil
	}
	s := time.Date(m.UTC().Year(), m.UTC().Month(), 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
	return &s
}

type incomingSyncItem struct {
	dto       simplefin.TransactionDTO
	incoming  TxRecord
	cleanName string
}

// PersistTransactionsActivity upserts SimpleFIN transactions into the ledger,
// applying manual-to-bank deduplication, pending-to-posted reconciliation,
// retroactive duplicate merging, and grace-period cleanup for dropped pending rows.
func (a *BankActivities) PersistTransactionsActivity(ctx context.Context, input PersistTransactionsInput) (PersistTransactionsResult, error) {
	if input.Data == nil {
		return PersistTransactionsResult{}, nil
	}
	ctx = db.WithWorkspaceID(ctx, input.SyncScope.WorkspaceID)

	result := PersistTransactionsResult{
		FetchedCount: len(input.Data.Transactions),
		Warnings:     input.Data.Errors,
	}

	normalizer := merchant.NewStandardNormalizer()
	// RLS-scoped: see FetchSimpleFINDataActivity. A plain pool transaction sees no tenant
	// rows, and every INSERT/UPDATE below would be rejected by the WITH CHECK clauses.
	tx, err := db.BeginWorkspaceTx(ctx, a.Pool, input.UserID)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Map external_account_id -> internal account_id, plus rollup & balance-only settings.
	acctMap := make(map[string]uuid.UUID)
	balanceOnlyAccounts := make(map[uuid.UUID]bool)
	rollupByOrgKey := make(map[string]uuid.UUID)

	rows, err := tx.Query(ctx, `
		SELECT id, external_account_id, simplefin_org_key, simplefin_balance_only
		FROM accounts
		WHERE workspace_id = $1
	`, input.SyncScope.WorkspaceID)
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var id uuid.UUID
		var extID, orgKey *string
		var balanceOnly bool
		if err := rows.Scan(&id, &extID, &orgKey, &balanceOnly); err != nil {
			rows.Close()
			return result, err
		}
		if extID != nil && *extID != "" {
			acctMap[*extID] = id
		}
		if orgKey != nil && *orgKey != "" {
			rollupByOrgKey[*orgKey] = id
		}
		if balanceOnly {
			balanceOnlyAccounts[id] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return result, err
	}

	linkRows, err := tx.Query(ctx, `
		SELECT budget_account_id, external_account_id
		FROM simplefin_account_links
		WHERE workspace_id = $1
	`, input.SyncScope.WorkspaceID)
	if err != nil {
		return result, err
	}
	for linkRows.Next() {
		var budgetID uuid.UUID
		var extID string
		if err := linkRows.Scan(&budgetID, &extID); err != nil {
			linkRows.Close()
			return result, err
		}
		acctMap[extID] = budgetID
	}
	linkRows.Close()
	if err := linkRows.Err(); err != nil {
		return result, err
	}

	ignoredExtIDs := make(map[string]bool)
	igRows, err := tx.Query(ctx, `
		SELECT external_account_id
		FROM simplefin_ignored_accounts
		WHERE workspace_id = $1
	`, input.SyncScope.WorkspaceID)
	if err != nil {
		return result, err
	}
	for igRows.Next() {
		var extID string
		if err := igRows.Scan(&extID); err != nil {
			igRows.Close()
			return result, err
		}
		ignoredExtIDs[extID] = true
	}
	igRows.Close()
	if err := igRows.Err(); err != nil {
		return result, err
	}

	// Auto-enroll new wallets matching a rollup org key, upsert per-wallet balances,
	// and recompute summed account balances.
	syncedAccountIDs := make(map[uuid.UUID]bool)
	affectedBalanceAccounts := make(map[uuid.UUID]bool)
	for _, extAcct := range input.Data.Accounts {
		internalID, ok := acctMap[extAcct.ID]
		if !ok && !ignoredExtIDs[extAcct.ID] && extAcct.Org != nil {
			orgKey := simplefin.NormalizeOrgKey(extAcct.Org.Domain, extAcct.Org.Name)
			if orgKey != "" {
				if rollupID, matched := rollupByOrgKey[orgKey]; matched {
					internalID = rollupID
					acctMap[extAcct.ID] = rollupID
					ok = true
				}
			}
		}
		if !ok {
			continue
		}
		if !balanceOnlyAccounts[internalID] {
			syncedAccountIDs[internalID] = true
		}
		if bal, err := decimal.NewFromString(extAcct.Balance); err == nil {
			var orgDomain, orgName string
			if extAcct.Org != nil {
				orgDomain = strings.TrimSpace(extAcct.Org.Domain)
				orgName = strings.TrimSpace(extAcct.Org.Name)
			}
			curr := strings.TrimSpace(extAcct.Currency)
			if curr == "" {
				curr = "USD"
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO simplefin_account_links (
					workspace_id, budget_account_id, external_account_id, external_name,
					org_domain, org_name, currency, last_balance, last_synced_at
				)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW())
				ON CONFLICT (workspace_id, external_account_id) DO UPDATE SET
					external_name = COALESCE(NULLIF(EXCLUDED.external_name, ''), simplefin_account_links.external_name),
					org_domain = COALESCE(NULLIF(EXCLUDED.org_domain, ''), simplefin_account_links.org_domain),
					org_name = COALESCE(NULLIF(EXCLUDED.org_name, ''), simplefin_account_links.org_name),
					currency = COALESCE(NULLIF(EXCLUDED.currency, ''), simplefin_account_links.currency),
					last_balance = EXCLUDED.last_balance,
					last_synced_at = NOW(),
					updated_at = NOW()
			`, input.SyncScope.WorkspaceID, internalID, extAcct.ID, strings.TrimSpace(extAcct.Name),
				orgDomain, orgName, curr, bal.Round(2),
			); err != nil {
				return result, err
			}
			affectedBalanceAccounts[internalID] = true
		}
	}

	for internalID := range affectedBalanceAccounts {
		var summedBal decimal.Decimal
		if err := tx.QueryRow(ctx, `
			SELECT COALESCE(SUM(last_balance), 0.00)
			FROM simplefin_account_links
			WHERE workspace_id = $1 AND budget_account_id = $2
		`, input.SyncScope.WorkspaceID, internalID).Scan(&summedBal); err != nil {
			return result, err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE accounts SET current_balance = $2, updated_at = NOW()
			WHERE id = $1 AND workspace_id = $3
		`, internalID, summedBal.Round(2), input.SyncScope.WorkspaceID); err != nil {
			return result, err
		}
	}

	closedMonths, err := loadClosedMonths(ctx, tx, input.SyncScope.WorkspaceID)
	if err != nil {
		return result, err
	}

	// Feed cutover dates guard a SimpleFIN <-> Plaid migration: POSTED transactions
	// strictly before an account's cutover are skipped, and overlapping rows are adopted
	// in place instead of duplicated (see MatchIncomingPostedCrossProvider).
	mappedAccountIDs := make([]uuid.UUID, 0, len(acctMap))
	for _, id := range acctMap {
		mappedAccountIDs = append(mappedAccountIDs, id)
	}
	cutoverDates, err := loadFeedCutoverDates(ctx, tx, input.SyncScope.WorkspaceID, mappedAccountIDs)
	if err != nil {
		return result, err
	}

	manualPool, err := loadTxPool(ctx, tx, input.SyncScope.WorkspaceID, "origin = 'MANUAL_OFFLINE'")
	if err != nil {
		return result, err
	}
	pendingPool, err := loadTxPool(ctx, tx, input.SyncScope.WorkspaceID, "status = 'PENDING' AND origin = 'BANK_FEED'")
	if err != nil {
		return result, err
	}
	tombstones, err := loadPendingTombstones(ctx, tx, input.SyncScope.WorkspaceID)
	if err != nil {
		return result, err
	}

	seenPendingIDs := make(map[uuid.UUID]bool)
	settledPendingIDs := make(map[uuid.UUID]bool)
	var newPosted []incomingSyncItem
	var newPending []incomingSyncItem
	var skippedUnlinked, alreadySyncedCount, tombstonedCount int

	// Pass 1: handle DTOs whose external_transaction_id already exists in Postgres.
	for _, dto := range input.Data.Transactions {
		acctID, ok := acctMap[dto.AccountID]
		if !ok {
			skippedUnlinked++
			continue
		}
		if balanceOnlyAccounts[acctID] {
			result.SkippedBalanceOnlyCount++
			continue
		}

		amt, err := decimal.NewFromString(dto.Amount)
		if err != nil {
			continue
		}
		amt = amt.Round(2)

		txDate := transactionDate(dto)
		status := "POSTED"
		if dto.Pending {
			status = "PENDING"
		}
		cleanName := normalizer.Clean(dto.Description)

		existing, found, err := findTxByExternalID(ctx, tx, input.SyncScope.WorkspaceID, dto.ID)
		if err != nil {
			return result, err
		}
		if found {
			alreadySyncedCount++
			if existing.Status == "PENDING" {
				if dto.Pending {
					seenPendingIDs[existing.ID] = true
					if existing.PendingMissingSince != nil || existing.PendingMissingSyncs > 0 || existing.PendingDropped {
						if _, err := tx.Exec(ctx, `
							UPDATE transactions
							SET pending_missing_since = NULL,
							    pending_missing_syncs = 0,
							    pending_dropped = FALSE
							WHERE id = $1 AND workspace_id = $2
						`, existing.ID, input.SyncScope.WorkspaceID); err != nil {
							return result, err
						}
						// The bank reports this authorization again, so any open
						// "dropped" alert for it is stale.
						if err := dismissPendingUnmergedAlertsForTx(ctx, tx, input.SyncScope.WorkspaceID, existing.ID); err != nil {
							return result, err
						}
					}
				} else {
					delta := amt.Abs().Sub(existing.Amount.Abs()).Round(2)
					if err := settlePendingRow(
						ctx, tx, input.SyncScope.WorkspaceID, existing,
						dto.ID, amt, dto.Description, cleanName, txDate, delta,
						normalizer, closedMonths,
					); err != nil {
						return result, err
					}
					if err := dismissPendingUnmergedAlertsForTx(ctx, tx, input.SyncScope.WorkspaceID, existing.ID); err != nil {
						return result, err
					}
					pendingPool = removePoolItem(pendingPool, existing.ID)
					settledPendingIDs[existing.ID] = true
					result.SettledCount++
				}
			}
			continue
		}

		if status == "PENDING" && tombstones[dto.ID] {
			tombstonedCount++
			continue
		}

		// A row already adopted into another provider is tombstoned under its old
		// external ID; re-inserting it here would recreate the duplicate the migration
		// just merged away.
		if status == "POSTED" && tombstones[dto.ID] {
			tombstonedCount++
			continue
		}
		if status == "POSTED" && ShouldSkipBeforeCutover(txDate, cutoverDates[acctID]) {
			result.SkippedCutoverCount++
			continue
		}

		item := incomingSyncItem{
			dto:       dto,
			cleanName: cleanName,
			incoming: TxRecord{
				AccountID:       acctID,
				ExternalID:      dto.ID,
				Amount:          amt,
				MerchantRaw:     dto.Description,
				MerchantClean:   cleanName,
				TransactionDate: txDate,
				Status:          status,
			},
		}
		if status == "POSTED" {
			newPosted = append(newPosted, item)
		} else {
			newPending = append(newPending, item)
		}
	}

	// Pass 2a: promote matching MANUAL_OFFLINE rows and reconcile Tier 1 exact posted->pending matches.
	//
	// Cross-provider adoption runs before any pending matching: when the same real-world
	// charge already exists as a POSTED row from the other provider, adopting it in place
	// is more correct than settling an unrelated same-amount pending against the incoming
	// row and leaving the existing posted row behind as a duplicate.
	crossPool, err := loadCrossProviderPostedPool(ctx, tx, input.SyncScope.WorkspaceID, postedRecordsForPool(newPosted))
	if err != nil {
		return result, err
	}
	crossBatchRecords := make([]TxRecord, 0, len(newPosted))
	for _, item := range newPosted {
		crossBatchRecords = append(crossBatchRecords, item.incoming)
	}
	adoptedIDs := make(map[uuid.UUID]bool)
	var tier4OrInsertPosted []incomingSyncItem
	for _, item := range newPosted {
		if matched, err := tryPromoteManualTx(ctx, tx, input.SyncScope.WorkspaceID, item, &manualPool, &result); err != nil {
			return result, err
		} else if matched {
			continue
		}

		if len(crossPool) > 0 {
			if match := MatchIncomingPostedCrossProvider(item.incoming, crossPool, crossBatchRecords, adoptedIDs); match.IsMatched {
				var existingCross TxRecord
				for _, p := range crossPool {
					if p.ID == match.ExistingID {
						existingCross = p
						break
					}
				}
				if closedMonths[effectiveMonthKey(existingCross.TransactionDate, existingCross.BudgetMonth)] {
					// A closed month is immutable: neither adopt into nor insert beside
					// it. The overlap is reported by the migration dry-run instead.
					continue
				}
				if err := adoptCrossProviderPostedTx(
					ctx, tx, input.SyncScope.WorkspaceID, existingCross.ID, item.dto.ID, nil,
				); err != nil {
					return result, err
				}
				if existingCross.ExternalID != "" && existingCross.ExternalID != item.dto.ID {
					if err := recordPendingTombstone(ctx, tx, input.SyncScope.WorkspaceID, existingCross.ExternalID, "MERGED"); err != nil {
						return result, err
					}
					tombstones[existingCross.ExternalID] = true
				}
				adoptedIDs[existingCross.ID] = true
				result.AdoptedCount++
				continue
			}
		}

		if pendingMatch := matchPostedTier1Exact(item.incoming, pendingPool); pendingMatch.IsMatched {
			if err := applyPendingMatchSettle(
				ctx, tx, input.SyncScope.WorkspaceID, item, pendingMatch,
				&pendingPool, settledPendingIDs, tombstones, normalizer, closedMonths, &result,
			); err != nil {
				return result, err
			}
			continue
		}

		tier4OrInsertPosted = append(tier4OrInsertPosted, item)
	}

	// Pass 2b: evaluate Tier 4 unambiguous exact-amount fallback against remaining unmatched posted items.
	unmatchedRecords := make([]TxRecord, len(tier4OrInsertPosted))
	for i := range tier4OrInsertPosted {
		unmatchedRecords[i] = tier4OrInsertPosted[i].incoming
	}
	for _, item := range tier4OrInsertPosted {
		if pendingMatch := MatchPostedToPendingExact(item.incoming, pendingPool, unmatchedRecords); pendingMatch.IsMatched {
			if err := applyPendingMatchSettle(
				ctx, tx, input.SyncScope.WorkspaceID, item, pendingMatch,
				&pendingPool, settledPendingIDs, tombstones, normalizer, closedMonths, &result,
			); err != nil {
				return result, err
			}
			continue
		}

		if err := insertBankFeedTx(ctx, tx, input.SyncScope.WorkspaceID, item); err != nil {
			return result, err
		}
		result.InsertedCount++
	}

	// Pass 2c: process new pending transactions (manual promotion, re-issue dedup, or insert).
	//
	// A bank that drops a pending authorization and re-emits it under a new
	// external_transaction_id must not produce a second PENDING row: the re-issue adopts the
	// existing missing/dropped row in place. The whole incoming pending batch is passed to the
	// matcher so two identical re-issues in one sync cannot adopt the same row.
	incomingPendingRecords := make([]TxRecord, 0, len(newPending))
	for _, item := range newPending {
		incomingPendingRecords = append(incomingPendingRecords, item.incoming)
	}
	for _, item := range newPending {
		if matched, err := tryPromoteManualTx(ctx, tx, input.SyncScope.WorkspaceID, item, &manualPool, &result); err != nil {
			return result, err
		} else if matched {
			continue
		}

		if dedupPool := unseenPendingCandidates(pendingPool, seenPendingIDs, settledPendingIDs); len(dedupPool) > 0 {
			if match := MatchPendingToPending(item.incoming, dedupPool, incomingPendingRecords); match.IsMatched {
				var existing TxRecord
				for _, p := range pendingPool {
					if p.ID == match.ExistingID {
						existing = p
						break
					}
				}
				if err := reissuePendingRow(ctx, tx, input.SyncScope.WorkspaceID, existing, item, normalizer); err != nil {
					return result, err
				}
				if existing.ExternalID != "" && existing.ExternalID != item.dto.ID {
					if err := recordPendingTombstone(ctx, tx, input.SyncScope.WorkspaceID, existing.ExternalID, "MERGED"); err != nil {
						return result, err
					}
					tombstones[existing.ExternalID] = true
				}
				if err := dismissPendingUnmergedAlertsForTx(ctx, tx, input.SyncScope.WorkspaceID, existing.ID); err != nil {
					return result, err
				}
				pendingPool = removePoolItem(pendingPool, match.ExistingID)
				seenPendingIDs[match.ExistingID] = true
				result.ReissuedMergedCount++
				continue
			}
		}

		if err := insertBankFeedTx(ctx, tx, input.SyncScope.WorkspaceID, item); err != nil {
			return result, err
		}
		result.InsertedCount++
	}

	// Pass 3: retroactive reconciliation & grace-period cleanup.
	//
	// Step 3a (retroactive pending->posted merge) runs on every sync so a dropped pending row
	// still merges into an already-posted transaction even when an unrelated SimpleFIN warning
	// is present in this batch. Step 3b (immediate prune / flag dropped) deletes or flags rows
	// and stays gated on a clean feed.
	if len(syncedAccountIDs) > 0 {
		now := a.currentTime().UTC()
		if err := a.reconcileMissingPending(
			ctx, tx, input.SyncScope.WorkspaceID, pendingPool, syncedAccountIDs,
			seenPendingIDs, settledPendingIDs, closedMonths, normalizer, now, &result,
			len(input.Data.Errors) == 0,
		); err != nil {
			return result, err
		}
	}

	warningsSlice := input.Data.Errors
	if warningsSlice == nil {
		warningsSlice = []string{}
	}
	warningsJSON, err := json.Marshal(warningsSlice)
	if err != nil {
		warningsJSON = []byte("[]")
	}

	if _, err := tx.Exec(ctx, `
		UPDATE simplefin_connections
		SET last_synced_at = NOW(),
		    last_sync_warnings = $2::jsonb,
		    last_sync_status = 'OK',
		    last_sync_error = NULL
		WHERE workspace_id = $1
	`, input.SyncScope.WorkspaceID, string(warningsJSON)); err != nil {
		return result, err
	}

	if err := tx.Commit(ctx); err != nil {
		return result, err
	}
	slog.Info("simplefin transactions persisted",
		"workspace_id", input.SyncScope.WorkspaceID,
		"fetched_count", result.FetchedCount,
		"inserted_count", result.InsertedCount,
		"settled_count", result.SettledCount,
		"retroactive_merged_count", result.RetroactiveMergedCount,
		"reissued_merged_count", result.ReissuedMergedCount,
		"pruned_pending_count", result.PrunedPendingCount,
		"manual_matched_count", result.ManualMatchedCount,
		"adopted_count", result.AdoptedCount,
		"skipped_cutover_count", result.SkippedCutoverCount,
		"already_synced_count", alreadySyncedCount,
		"tombstoned_count", tombstonedCount,
		"skipped_unlinked_accounts", skippedUnlinked,
		"warnings_count", len(result.Warnings),
	)
	return result, nil
}

func matchPostedTier1Exact(posted TxRecord, pendingPool []TxRecord) MatchCandidate {
	var best *scoredPair
	for _, pending := range pendingPool {
		sp, ok := scorePendingPostedPair(pending, posted)
		if !ok || sp.tier != 1 {
			continue
		}
		sp.transactionDate = pending.TransactionDate
		sp.candidateID = pending.ID
		if best == nil || betterScoredPair(sp, *best) {
			cp := sp
			best = &cp
		}
	}
	if best == nil {
		return MatchCandidate{IsMatched: false}
	}
	return MatchCandidate{
		ExistingID: best.candidateID,
		IsMatched:  true,
		TipDelta:   best.tipDelta,
	}
}

func tryPromoteManualTx(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	item incomingSyncItem,
	manualPool *[]TxRecord,
	result *PersistTransactionsResult,
) (bool, error) {
	manualMatch := MatchIncomingBankToManual(item.incoming, *manualPool)
	if !manualMatch.Matched {
		return false, nil
	}
	var existing TxRecord
	for _, m := range *manualPool {
		if m.ID == manualMatch.ManualTxID {
			existing = m
			break
		}
	}
	isCleared := item.incoming.Status == "POSTED"
	if _, err := tx.Exec(ctx, `
		UPDATE transactions
		SET external_transaction_id = $2,
		    origin = 'BANK_FEED',
		    status = $3,
		    is_cleared = $4,
		    merchant_clean = COALESCE(NULLIF(merchant_clean, ''), $5),
		    amount = $6
		WHERE id = $1 AND workspace_id = $7
	`, manualMatch.ManualTxID, item.dto.ID, item.incoming.Status, isCleared, item.cleanName, item.incoming.Amount, workspaceID); err != nil {
		return false, err
	}
	if err := reconcileSplitsOnSettle(
		ctx, tx, workspaceID, manualMatch.ManualTxID,
		existing.Amount, item.incoming.Amount, item.incoming.Status, isCleared,
		existing.MerchantRaw, item.cleanName, existing.TransactionDate, existing.BudgetMonth,
	); err != nil {
		return false, err
	}
	*manualPool = removePoolItem(*manualPool, manualMatch.ManualTxID)
	result.ManualMatchedCount++
	return true, nil
}

func applyPendingMatchSettle(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	item incomingSyncItem,
	pendingMatch MatchCandidate,
	pendingPool *[]TxRecord,
	settledPendingIDs map[uuid.UUID]bool,
	tombstones map[string]bool,
	normalizer merchant.Normalizer,
	closedMonths map[string]bool,
	result *PersistTransactionsResult,
) error {
	var existing TxRecord
	for _, p := range *pendingPool {
		if p.ID == pendingMatch.ExistingID {
			existing = p
			break
		}
	}
	if err := settlePendingRow(
		ctx, tx, workspaceID, existing,
		item.dto.ID, item.incoming.Amount, item.dto.Description, item.cleanName,
		item.incoming.TransactionDate, pendingMatch.TipDelta, normalizer, closedMonths,
	); err != nil {
		return err
	}
	if err := dismissPendingUnmergedAlertsForTx(ctx, tx, workspaceID, pendingMatch.ExistingID); err != nil {
		return err
	}
	if existing.ExternalID != "" && existing.ExternalID != item.dto.ID {
		if err := recordPendingTombstone(ctx, tx, workspaceID, existing.ExternalID, "SETTLED"); err != nil {
			return err
		}
		tombstones[existing.ExternalID] = true
	}
	*pendingPool = removePoolItem(*pendingPool, pendingMatch.ExistingID)
	settledPendingIDs[pendingMatch.ExistingID] = true
	result.SettledCount++
	return nil
}

func insertBankFeedTx(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID, item incomingSyncItem) error {
	isCleared := item.incoming.Status == "POSTED"
	_, err := tx.Exec(ctx, `
		INSERT INTO transactions (
			workspace_id, account_id, external_transaction_id, origin, status,
			amount, merchant_raw, merchant_clean, transaction_date, is_cleared
		)
		VALUES ($1, $2, $3, 'BANK_FEED', $4, $5, $6, $7, $8, $9)
	`, workspaceID, item.incoming.AccountID, item.dto.ID, item.incoming.Status,
		item.incoming.Amount, item.dto.Description, item.cleanName,
		item.incoming.TransactionDate.Format("2006-01-02"), isCleared)
	return err
}

func settlePendingRow(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	existing TxRecord,
	extID string,
	amt decimal.Decimal,
	merchantRaw string,
	cleanName string,
	txDate time.Time,
	delta decimal.Decimal,
	normalizer merchant.Normalizer,
	closedMonths map[string]bool,
) error {
	uneditedMerchant := strings.TrimSpace(existing.MerchantClean) == "" ||
		existing.MerchantClean == normalizer.Clean(existing.MerchantRaw)

	finalClean := existing.MerchantClean
	if uneditedMerchant && cleanName != "" {
		finalClean = cleanName
	}
	var finalCleanPtr *string
	if strings.TrimSpace(finalClean) != "" {
		c := finalClean
		finalCleanPtr = &c
	}

	budgetMonthToWrite := existing.BudgetMonth
	origMonth := existing.TransactionDate.UTC().Format("2006-01")
	if budgetMonthToWrite == nil && closedMonths[origMonth] {
		m := time.Date(existing.TransactionDate.UTC().Year(), existing.TransactionDate.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
		budgetMonthToWrite = &m
	}

	var settledDelta *decimal.Decimal
	if !delta.IsZero() {
		d := delta.Round(2)
		settledDelta = &d
	}

	uncategorizedPending := existing.CategoryID == nil && existing.PlannedIncomeID == nil && !existing.HasSplits

	if _, err := tx.Exec(ctx, `
		UPDATE transactions
		SET external_transaction_id = $2,
		    status = 'POSTED',
		    is_cleared = TRUE,
		    amount = $3,
		    merchant_raw = $4,
		    merchant_clean = $5,
		    transaction_date = $6,
		    budget_month = $7,
		    settled_delta = $8,
		    review_ignored = CASE WHEN $10 THEN FALSE ELSE review_ignored END,
		    pending_missing_since = NULL,
		    pending_missing_syncs = 0,
		    pending_dropped = FALSE
		WHERE id = $1 AND workspace_id = $9
	`, existing.ID, extID, amt, merchantRaw, finalCleanPtr,
		txDate.UTC().Format("2006-01-02"), formatBudgetMonthPtr(budgetMonthToWrite), settledDelta, workspaceID, uncategorizedPending); err != nil {
		return err
	}

	return reconcileSplitsOnSettle(
		ctx, tx, workspaceID, existing.ID,
		existing.Amount, amt, "POSTED", true,
		merchantRaw, finalClean, txDate, budgetMonthToWrite,
	)
}

// unseenPendingCandidates returns the pending rows that were not seen in this sync and were
// not settled — i.e. rows the bank no longer reports (missing) or that were flagged dropped.
// These are the only existing pending rows a re-issued authorization or a retroactive merge is
// allowed to adopt; a row the bank still reports is an active pending, not a stale duplicate.
func unseenPendingCandidates(pool []TxRecord, seenPendingIDs, settledPendingIDs map[uuid.UUID]bool) []TxRecord {
	var out []TxRecord
	for _, p := range pool {
		if seenPendingIDs[p.ID] || settledPendingIDs[p.ID] {
			continue
		}
		out = append(out, p)
	}
	return out
}

// reissuePendingRow adopts a re-issued pending authorization into an existing pending row: it
// takes the new external_transaction_id, refreshes the date and (when unedited) the merchant,
// and clears any missing/dropped tracking. The row keeps its category, notes, and splits.
func reissuePendingRow(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	existing TxRecord,
	item incomingSyncItem,
	normalizer merchant.Normalizer,
) error {
	uneditedMerchant := strings.TrimSpace(existing.MerchantClean) == "" ||
		existing.MerchantClean == normalizer.Clean(existing.MerchantRaw)

	finalClean := existing.MerchantClean
	if uneditedMerchant && item.cleanName != "" {
		finalClean = item.cleanName
	}
	var finalCleanPtr *string
	if strings.TrimSpace(finalClean) != "" {
		c := finalClean
		finalCleanPtr = &c
	}

	_, err := tx.Exec(ctx, `
		UPDATE transactions
		SET external_transaction_id = $2,
		    transaction_date = $3,
		    merchant_clean = $4,
		    pending_missing_since = NULL,
		    pending_missing_syncs = 0,
		    pending_dropped = FALSE
		WHERE id = $1 AND workspace_id = $5
	`, existing.ID, item.dto.ID, item.incoming.TransactionDate.UTC().Format("2006-01-02"), finalCleanPtr, workspaceID)
	return err
}

// reconcileMissingPending resolves pending rows the bank no longer reports.
//
// Step 3a retroactively merges a missing or dropped pending row into an already-posted
// transaction and runs on every sync, so an unrelated SimpleFIN warning elsewhere in the batch
// cannot block the merge. Step 3b deletes unedited rows in open months or flags edited and
// closed-month rows as dropped; it only runs on a clean feed (runPrune) because it destroys
// data. Both steps record pending_unmerged_alerts rows so the user is told what happened.
func (a *BankActivities) reconcileMissingPending(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	pendingPool []TxRecord,
	syncedAccountIDs map[uuid.UUID]bool,
	seenPendingIDs map[uuid.UUID]bool,
	settledPendingIDs map[uuid.UUID]bool,
	closedMonths map[string]bool,
	normalizer merchant.Normalizer,
	now time.Time,
	result *PersistTransactionsResult,
	runPrune bool,
) error {
	// Step 3a candidates: unseen pending rows on synced accounts, plus rows already flagged
	// dropped (even on accounts that did not sync this round). A row the bank re-reported this
	// sync is excluded: Pass 1 cleared its dropped flag, so it is active again, not stale.
	var mergeCandidates []TxRecord
	candidateSet := make(map[uuid.UUID]bool)
	for _, p := range pendingPool {
		if settledPendingIDs[p.ID] || candidateSet[p.ID] || seenPendingIDs[p.ID] {
			continue
		}
		if syncedAccountIDs[p.AccountID] || p.PendingDropped {
			mergeCandidates = append(mergeCandidates, p)
			candidateSet[p.ID] = true
		}
	}
	if len(mergeCandidates) == 0 {
		return nil
	}

	minDate := mergeCandidates[0].TransactionDate
	maxDate := mergeCandidates[0].TransactionDate
	acctSet := make(map[uuid.UUID]bool)
	for _, p := range mergeCandidates {
		acctSet[p.AccountID] = true
		if p.TransactionDate.Before(minDate) {
			minDate = p.TransactionDate
		}
		if p.TransactionDate.After(maxDate) {
			maxDate = p.TransactionDate
		}
	}
	acctIDs := make([]uuid.UUID, 0, len(acctSet))
	for id := range acctSet {
		acctIDs = append(acctIDs, id)
	}

	postedPool, err := loadPostedPoolForAccounts(
		ctx, tx, workspaceID, acctIDs,
		minDate.AddDate(0, 0, -10), maxDate.AddDate(0, 0, 10),
	)
	if err != nil {
		return err
	}

	usedPostedIDs := make(map[uuid.UUID]bool)
	handledPendingIDs := make(map[uuid.UUID]bool)

	// Step 3a: retroactive match against existing POSTED rows.
	for _, p := range mergeCandidates {
		cand := MatchPendingToPosted(p, postedPool, mergeCandidates, usedPostedIDs)
		if !cand.IsMatched {
			continue
		}
		var posted TxRecord
		for _, o := range postedPool {
			if o.ID == cand.ExistingID {
				posted = o
				break
			}
		}

		pClosed := closedMonths[effectiveMonthKey(p.TransactionDate, p.BudgetMonth)]
		postedClosed := closedMonths[effectiveMonthKey(posted.TransactionDate, posted.BudgetMonth)]
		if pClosed || postedClosed {
			// A closed month cannot be mutated; keep the row for manual resolution.
			if err := flagPendingDropped(ctx, tx, workspaceID, p, now, pendingAlertProviderSimpleFIN); err != nil {
				return err
			}
			handledPendingIDs[p.ID] = true
			continue
		}

		if err := mergePendingIntoPostedDB(ctx, tx, workspaceID, p, posted, normalizer); err != nil {
			return err
		}
		if err := dismissPendingUnmergedAlertsForTx(ctx, tx, workspaceID, p.ID); err != nil {
			return err
		}
		usedPostedIDs[posted.ID] = true
		handledPendingIDs[p.ID] = true
		result.RetroactiveMergedCount++
	}

	if !runPrune {
		return nil
	}

	// Step 3b: immediate cleanup for unedited missing pending rows; flag edited or
	// closed-month ones as dropped.
	for _, p := range pendingPool {
		if settledPendingIDs[p.ID] || handledPendingIDs[p.ID] {
			continue
		}
		if !syncedAccountIDs[p.AccountID] || seenPendingIDs[p.ID] {
			continue
		}
		if err := pruneOrFlagPending(
			ctx, tx, workspaceID, p, closedMonths, normalizer, now, result, pendingAlertProviderSimpleFIN,
		); err != nil {
			return err
		}
	}

	return nil
}

func mergePendingIntoPostedDB(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	pending TxRecord,
	posted TxRecord,
	normalizer merchant.Normalizer,
) error {
	postedUncategorized := posted.CategoryID == nil && posted.PlannedIncomeID == nil && !posted.HasSplits

	if postedUncategorized && pending.HasSplits {
		postedCleanPtr := (*string)(nil)
		if strings.TrimSpace(posted.MerchantClean) != "" {
			c := posted.MerchantClean
			postedCleanPtr = &c
		}
		if _, err := tx.Exec(ctx, `
			UPDATE transactions
			SET parent_transaction_id = $2,
			    status = 'POSTED',
			    is_cleared = TRUE,
			    transaction_date = $3,
			    budget_month = COALESCE(budget_month, $4::date),
			    merchant_raw = $5,
			    merchant_clean = COALESCE(NULLIF($6::text, ''), merchant_clean)
			WHERE parent_transaction_id = $1 AND workspace_id = $7
		`, pending.ID, posted.ID, posted.TransactionDate.UTC().Format("2006-01-02"),
			formatBudgetMonthPtr(posted.BudgetMonth), posted.MerchantRaw, postedCleanPtr, workspaceID); err != nil {
			return err
		}

		diff := posted.Amount.Sub(pending.Amount).Round(2)
		if !diff.IsZero() {
			if _, err := tx.Exec(ctx, `
				INSERT INTO transactions (
					workspace_id, account_id, parent_transaction_id, origin, status,
					amount, merchant_raw, merchant_clean, category_id, transaction_date,
					budget_month, user_notes, is_cleared
				)
				SELECT workspace_id, account_id, id, origin, 'POSTED',
				       $3, merchant_raw, merchant_clean, NULL, transaction_date,
				       budget_month, 'Settled amount adjustment', TRUE
				FROM transactions
				WHERE id = $1 AND workspace_id = $2
			`, posted.ID, workspaceID, diff); err != nil {
				return err
			}
		}

		if _, err := tx.Exec(ctx, `
			UPDATE transactions
			SET category_id = NULL,
			    planned_income_id = NULL,
			    categorized_by = 'MANUAL',
			    applied_rule_id = NULL,
			    needs_review = FALSE
			WHERE id = $1 AND workspace_id = $2
		`, posted.ID, workspaceID); err != nil {
			return err
		}
	} else if postedUncategorized && (pending.CategoryID != nil || pending.PlannedIncomeID != nil) {
		catBy := pending.CategorizedBy
		if catBy == "" {
			catBy = "MANUAL"
		}
		if _, err := tx.Exec(ctx, `
			UPDATE transactions
			SET category_id = $2,
			    planned_income_id = $3,
			    categorized_by = $4,
			    applied_rule_id = $5,
			    needs_review = $6
			WHERE id = $1 AND workspace_id = $7
		`, posted.ID, pending.CategoryID, pending.PlannedIncomeID, catBy, pending.AppliedRuleID, pending.NeedsReview, workspaceID); err != nil {
			return err
		}
	}

	var notesToSet *string
	if (posted.UserNotes == nil || strings.TrimSpace(*posted.UserNotes) == "") &&
		pending.UserNotes != nil && strings.TrimSpace(*pending.UserNotes) != "" {
		notesToSet = pending.UserNotes
	}

	var budgetMonthToSet *time.Time
	if posted.BudgetMonth == nil && pending.BudgetMonth != nil {
		budgetMonthToSet = pending.BudgetMonth
	}

	var merchantCleanToSet *string
	pendingManualRename := strings.TrimSpace(pending.MerchantClean) != "" &&
		pending.MerchantClean != normalizer.Clean(pending.MerchantRaw)
	postedUneditedMerchant := strings.TrimSpace(posted.MerchantClean) == "" ||
		posted.MerchantClean == normalizer.Clean(posted.MerchantRaw)
	if pendingManualRename && postedUneditedMerchant {
		c := pending.MerchantClean
		merchantCleanToSet = &c
	}

	var settledDeltaToSet *decimal.Decimal
	if !posted.Amount.Equal(pending.Amount) {
		d := posted.Amount.Abs().Sub(pending.Amount.Abs()).Round(2)
		if !d.IsZero() {
			settledDeltaToSet = &d
		}
	}

	if notesToSet != nil || budgetMonthToSet != nil || merchantCleanToSet != nil || settledDeltaToSet != nil {
		if _, err := tx.Exec(ctx, `
			UPDATE transactions
			SET user_notes = COALESCE(NULLIF(TRIM(user_notes), ''), $2::text),
			    budget_month = COALESCE(budget_month, $3::date),
			    merchant_clean = COALESCE($4::text, merchant_clean),
			    settled_delta = COALESCE(settled_delta, $5::numeric)
			WHERE id = $1 AND workspace_id = $6
		`, posted.ID, notesToSet, formatBudgetMonthPtr(budgetMonthToSet), merchantCleanToSet, settledDeltaToSet, workspaceID); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO transaction_receipt_links (transaction_id, receipt_id, workspace_id)
		SELECT $1, receipt_id, workspace_id
		FROM transaction_receipt_links
		WHERE transaction_id = $2 AND workspace_id = $3
		ON CONFLICT (transaction_id) DO NOTHING
	`, posted.ID, pending.ID, workspaceID); err != nil {
		return err
	}

	// Recalculate status/splits_applied for any receipt whose link to pending
	// could not be migrated because posted is already linked to a different receipt.
	if _, err := tx.Exec(ctx, `
		WITH unmigrated AS (
			SELECT src.receipt_id
			FROM transaction_receipt_links src
			WHERE src.transaction_id = $2
			  AND src.workspace_id = $3
			  AND NOT EXISTS (
				  SELECT 1 FROM transaction_receipt_links dst
				  WHERE dst.transaction_id = $1
				    AND dst.receipt_id = src.receipt_id
				    AND dst.workspace_id = $3
			  )
		),
		link_counts AS (
			SELECT
				u.receipt_id,
				COUNT(trl.transaction_id) AS remaining_links
			FROM unmigrated u
			LEFT JOIN transaction_receipt_links trl
				ON trl.receipt_id = u.receipt_id
				AND trl.workspace_id = $3
				AND trl.transaction_id <> $2
			GROUP BY u.receipt_id
		)
		UPDATE receipts r
		SET
			status = CASE
				WHEN lc.remaining_links = 0 THEN 'UNMATCHED'::receipt_status
				WHEN lc.remaining_links = 1 AND r.status = 'MATCHED_MULTI' THEN 'MATCHED_SINGLE'::receipt_status
				ELSE r.status
			END,
			splits_applied = CASE
				WHEN lc.remaining_links = 0 THEN FALSE
				ELSE r.splits_applied
			END,
			updated_at = NOW()
		FROM link_counts lc
		WHERE r.id = lc.receipt_id AND r.workspace_id = $3
	`, posted.ID, pending.ID, workspaceID); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, `
		UPDATE receipt_line_items
		SET matched_transaction_id = $1
		WHERE matched_transaction_id = $2
		  AND workspace_id = $3
		  AND receipt_id IN (
		      SELECT receipt_id
		      FROM transaction_receipt_links
		      WHERE transaction_id = $1 AND workspace_id = $3
		  )
	`, posted.ID, pending.ID, workspaceID); err != nil {
		return err
	}

	if err := recordPendingTombstone(ctx, tx, workspaceID, pending.ExternalID, "MERGED"); err != nil {
		return err
	}

	_, err := tx.Exec(ctx, `
		DELETE FROM transactions
		WHERE id = $1 AND workspace_id = $2
	`, pending.ID, workspaceID)
	return err
}

func loadPendingTombstones(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `
		SELECT external_transaction_id
		FROM pending_external_tombstones
		WHERE workspace_id = $1
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	tombstones := make(map[string]bool)
	for rows.Next() {
		var extID string
		if err := rows.Scan(&extID); err != nil {
			return nil, err
		}
		tombstones[extID] = true
	}
	return tombstones, rows.Err()
}

func recordPendingTombstone(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID, externalID, reason string) error {
	externalID = strings.TrimSpace(externalID)
	if externalID == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO pending_external_tombstones (workspace_id, external_transaction_id, reason)
		VALUES ($1, $2, $3)
		ON CONFLICT (workspace_id, external_transaction_id) DO NOTHING
	`, workspaceID, externalID, reason)
	return err
}

func loadClosedMonths(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `
		SELECT to_char(source_month, 'YYYY-MM')
		FROM month_end_rollover_runs
		WHERE workspace_id = $1
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	closed := make(map[string]bool)
	for rows.Next() {
		var ym string
		if err := rows.Scan(&ym); err != nil {
			return nil, err
		}
		closed[ym] = true
	}
	return closed, rows.Err()
}

func findTxByExternalID(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID, extID string) (TxRecord, bool, error) {
	var r TxRecord
	err := tx.QueryRow(ctx, `
		SELECT id, account_id, COALESCE(external_transaction_id, ''), amount, merchant_raw,
		       COALESCE(merchant_clean, ''), transaction_date, status, origin,
		       budget_month, category_id, planned_income_id, categorized_by, applied_rule_id,
		       user_notes, needs_review, review_ignored, pending_missing_since,
		       pending_missing_syncs, pending_dropped, transfer_linked_transaction_id,
		       EXISTS(
		           SELECT 1 FROM transactions c
		           WHERE c.parent_transaction_id = transactions.id AND c.workspace_id = $1
		       ) AS has_splits
		FROM transactions
		WHERE workspace_id = $1
		  AND parent_transaction_id IS NULL
		  AND external_transaction_id = $2
		LIMIT 1
	`, workspaceID, extID).Scan(
		&r.ID, &r.AccountID, &r.ExternalID, &r.Amount, &r.MerchantRaw,
		&r.MerchantClean, &r.TransactionDate, &r.Status, &r.Origin,
		&r.BudgetMonth, &r.CategoryID, &r.PlannedIncomeID, &r.CategorizedBy, &r.AppliedRuleID,
		&r.UserNotes, &r.NeedsReview, &r.ReviewIgnored, &r.PendingMissingSince,
		&r.PendingMissingSyncs, &r.PendingDropped, &r.TransferLinkedID, &r.HasSplits,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TxRecord{}, false, nil
		}
		return TxRecord{}, false, err
	}
	return r, true, nil
}

func loadTxPool(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID, cond string) ([]TxRecord, error) {
	rows, err := tx.Query(ctx, `
		SELECT id, account_id, COALESCE(external_transaction_id, ''), amount, merchant_raw,
		       COALESCE(merchant_clean, ''), transaction_date, status, origin,
		       budget_month, category_id, planned_income_id, categorized_by, applied_rule_id,
		       user_notes, needs_review, review_ignored, pending_missing_since,
		       pending_missing_syncs, pending_dropped, transfer_linked_transaction_id,
		       EXISTS(
		           SELECT 1 FROM transactions c
		           WHERE c.parent_transaction_id = transactions.id AND c.workspace_id = $1
		       ) AS has_splits
		FROM transactions
		WHERE workspace_id = $1
		  AND parent_transaction_id IS NULL
		  AND `+cond+`
		ORDER BY transaction_date ASC, id ASC`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var pool []TxRecord
	for rows.Next() {
		var r TxRecord
		if err := rows.Scan(
			&r.ID, &r.AccountID, &r.ExternalID, &r.Amount, &r.MerchantRaw,
			&r.MerchantClean, &r.TransactionDate, &r.Status, &r.Origin,
			&r.BudgetMonth, &r.CategoryID, &r.PlannedIncomeID, &r.CategorizedBy, &r.AppliedRuleID,
			&r.UserNotes, &r.NeedsReview, &r.ReviewIgnored, &r.PendingMissingSince,
			&r.PendingMissingSyncs, &r.PendingDropped, &r.TransferLinkedID, &r.HasSplits,
		); err != nil {
			return nil, err
		}
		pool = append(pool, r)
	}
	return pool, rows.Err()
}

func loadPostedPoolForAccounts(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	accountIDs []uuid.UUID,
	fromDate, toDate time.Time,
) ([]TxRecord, error) {
	rows, err := tx.Query(ctx, `
		SELECT id, account_id, COALESCE(external_transaction_id, ''), amount, merchant_raw,
		       COALESCE(merchant_clean, ''), transaction_date, status, origin,
		       budget_month, category_id, planned_income_id, categorized_by, applied_rule_id,
		       user_notes, needs_review, review_ignored, pending_missing_since,
		       pending_missing_syncs, pending_dropped, transfer_linked_transaction_id,
		       EXISTS(
		           SELECT 1 FROM transactions c
		           WHERE c.parent_transaction_id = transactions.id AND c.workspace_id = $1
		       ) AS has_splits
		FROM transactions
		WHERE workspace_id = $1
		  AND parent_transaction_id IS NULL
		  AND status = 'POSTED'
		  AND account_id = ANY($2)
		  AND transaction_date >= $3::date
		  AND transaction_date <= $4::date
		ORDER BY transaction_date ASC, id ASC
	`, workspaceID, accountIDs, fromDate.UTC().Format("2006-01-02"), toDate.UTC().Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var pool []TxRecord
	for rows.Next() {
		var r TxRecord
		if err := rows.Scan(
			&r.ID, &r.AccountID, &r.ExternalID, &r.Amount, &r.MerchantRaw,
			&r.MerchantClean, &r.TransactionDate, &r.Status, &r.Origin,
			&r.BudgetMonth, &r.CategoryID, &r.PlannedIncomeID, &r.CategorizedBy, &r.AppliedRuleID,
			&r.UserNotes, &r.NeedsReview, &r.ReviewIgnored, &r.PendingMissingSince,
			&r.PendingMissingSyncs, &r.PendingDropped, &r.TransferLinkedID, &r.HasSplits,
		); err != nil {
			return nil, err
		}
		pool = append(pool, r)
	}
	return pool, rows.Err()
}

// reconcileSplitsOnSettle keeps split child rows consistent when a parent settles or is promoted.
// If the settled amount changed (e.g. restaurant tip added or hold adjusted), an uncategorized
// remainder split is appended so child splits continue summing to the parent amount.
func reconcileSplitsOnSettle(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID, parentID uuid.UUID,
	prevAmount, newAmount decimal.Decimal,
	status string,
	isCleared bool,
	merchantRaw string,
	cleanName string,
	txDate time.Time,
	budgetMonth *time.Time,
) error {
	var hasSplits bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM transactions
			WHERE parent_transaction_id = $1 AND workspace_id = $2
		)
	`, parentID, workspaceID).Scan(&hasSplits); err != nil {
		return err
	}
	if !hasSplits {
		return nil
	}

	var cleanPtr *string
	if strings.TrimSpace(cleanName) != "" {
		c := cleanName
		cleanPtr = &c
	}

	if _, err := tx.Exec(ctx, `
		UPDATE transactions
		SET status = $3,
		    is_cleared = $4,
		    merchant_raw = $5,
		    merchant_clean = COALESCE($6::text, merchant_clean),
		    transaction_date = $7,
		    budget_month = COALESCE($8::date, budget_month)
		WHERE parent_transaction_id = $1 AND workspace_id = $2
	`, parentID, workspaceID, status, isCleared, merchantRaw, cleanPtr,
		txDate.UTC().Format("2006-01-02"), formatBudgetMonthPtr(budgetMonth)); err != nil {
		return err
	}

	diff := newAmount.Sub(prevAmount).Round(2)
	if !diff.IsZero() {
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (
				workspace_id, account_id, parent_transaction_id, origin, status,
				amount, merchant_raw, merchant_clean, category_id, transaction_date,
				budget_month, user_notes, is_cleared
			)
			SELECT workspace_id, account_id, id, origin, status,
			       $3, merchant_raw, merchant_clean, NULL, transaction_date,
			       budget_month, 'Settled amount adjustment', is_cleared
			FROM transactions
			WHERE id = $1 AND workspace_id = $2
		`, parentID, workspaceID, diff); err != nil {
			return err
		}
	}
	return nil
}

// transactionDate resolves the effective date for a SimpleFIN transaction.
// SimpleFIN sets posted=0 for pending authorizations and may provide transacted_at instead.
func transactionDate(dto simplefin.TransactionDTO) time.Time {
	if dto.Posted > 0 {
		return time.Unix(dto.Posted, 0).UTC()
	}
	if dto.TransactedAt > 0 {
		return time.Unix(dto.TransactedAt, 0).UTC()
	}
	return time.Now().UTC()
}

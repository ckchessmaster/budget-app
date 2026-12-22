package activities

import (
	"context"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/privacy"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type TransferPair struct {
	OutflowID uuid.UUID
	InflowID  uuid.UUID
}

type TransferCandidateRecord struct {
	ID                  uuid.UUID
	AccountID           uuid.UUID
	AccountName         string
	InstitutionName     string
	Amount              decimal.Decimal
	MerchantRaw         string
	PlaidPFC            string
	TransactionDate     time.Time
	IsSyntheticTransfer bool
	TransferLinkedTxID  *uuid.UUID
}

type PassThroughMatch struct {
	BankOutflowID  uuid.UUID
	BankAcctName   string
	VenmoAccountID uuid.UUID
	VenmoP2PTxID   uuid.UUID
	Amount         decimal.Decimal
	Date           time.Time
}

type SyntheticReplacement struct {
	SyntheticTxID uuid.UUID
	BankOutflowID uuid.UUID
	RealVenmoTxID uuid.UUID
}

// businessDaysBetween counts weekday (Mon-Fri) steps between two calendar dates.
func businessDaysBetween(a, b time.Time) int {
	da := time.Date(a.UTC().Year(), a.UTC().Month(), a.UTC().Day(), 0, 0, 0, 0, time.UTC)
	db := time.Date(b.UTC().Year(), b.UTC().Month(), b.UTC().Day(), 0, 0, 0, 0, time.UTC)
	if da.After(db) {
		da, db = db, da
	}
	days := 0
	for cur := da.AddDate(0, 0, 1); !cur.After(db); cur = cur.AddDate(0, 0, 1) {
		wd := cur.Weekday()
		if wd != time.Saturday && wd != time.Sunday {
			days++
		}
	}
	return days
}

func isVenmoAccount(acctName, institutionName string) bool {
	return strings.Contains(strings.ToLower(acctName), "venmo") ||
		strings.Contains(strings.ToLower(institutionName), "venmo")
}

func isVenmoACHPattern(merchantRaw string) bool {
	upper := strings.ToUpper(merchantRaw)
	return strings.Contains(upper, "VENMO")
}

func isVenmoTransferDescription(merchantRaw string) bool {
	upper := strings.ToUpper(merchantRaw)
	for _, pat := range []string{"STANDARD TRANSFER", "INSTANT TRANSFER", "BANK TRANSFER", "CASHOUT", "CASH OUT", "RELOAD", "ADD FUNDS"} {
		if strings.Contains(upper, pat) {
			return true
		}
	}
	return false
}

var offerBookkeepingRe = regexp.MustCompile(`(?i)\bOFFER\s+\d+\b.*(PROMO|APR|STANDARD\s+PURCH|ENDED|MOVED|RECLASS)`)

// isInternalBookkeepingPattern matches credit-card issuer internal reclassification
// descriptions (such as expired promo-APR buckets moving to standard purchase APR).
// Requiring this on both legs prevents false-linking legitimate same-day merchant refunds.
func isInternalBookkeepingPattern(merchantRaw string) bool {
	upper := strings.ToUpper(strings.TrimSpace(merchantRaw))
	if upper == "" {
		return false
	}
	for _, pat := range []string{
		"PROMOTIONAL APR ENDED",
		"PROMO APR ENDED",
		"MOVED TO STANDARD PURCH",
		"BALANCE RECLASSIFICATION",
		"APR RECLASSIFICATION",
	} {
		if strings.Contains(upper, pat) {
			return true
		}
	}
	return offerBookkeepingRe.MatchString(upper)
}

func isTransferCandidate(rec TransferCandidateRecord) bool {
	if isVenmoAccount(rec.AccountName, rec.InstitutionName) {
		return true
	}
	if isVenmoACHPattern(rec.MerchantRaw) || isVenmoTransferDescription(rec.MerchantRaw) {
		return true
	}
	pfc := strings.ToUpper(strings.TrimSpace(rec.PlaidPFC))
	return pfc == "TRANSFER_IN" || pfc == "TRANSFER_OUT"
}

func withinTransferWindow(a, b TransferCandidateRecord) bool {
	if isTransferCandidate(a) || isTransferCandidate(b) {
		return businessDaysBetween(a.TransactionDate, b.TransactionDate) <= 5
	}
	daysDiff := math.Abs(a.TransactionDate.Sub(b.TransactionDate).Hours() / 24.0)
	return daysDiff <= 3.0
}

// FindTransferPairs identifies pairs of unlinked transactions across different accounts
// with exact offsetting amounts (Amount_A = -Amount_B) within +-3 days.
func FindTransferPairs(txs []TxRecord) []TransferPair {
	recs := make([]TransferCandidateRecord, len(txs))
	for i, t := range txs {
		recs[i] = TransferCandidateRecord{
			ID:              t.ID,
			AccountID:       t.AccountID,
			Amount:          t.Amount,
			MerchantRaw:     t.MerchantRaw,
			TransactionDate: t.TransactionDate,
		}
	}
	pairs, _ := FindTransferAndPassThroughMatches(recs)
	return pairs
}

// FindSyntheticReplacements matches newly arrived real Venmo funding legs (+X) against
// existing synthetic transfer legs (+X) in the same Venmo account so the real leg replaces
// the synthetic placeholder without leaving duplicates.
func FindSyntheticReplacements(unlinked []TransferCandidateRecord, synthetics []TransferCandidateRecord) []SyntheticReplacement {
	usedReal := make(map[uuid.UUID]bool)
	usedSynth := make(map[uuid.UUID]bool)
	var replacements []SyntheticReplacement

	for _, syn := range synthetics {
		if usedSynth[syn.ID] || !syn.IsSyntheticTransfer || syn.TransferLinkedTxID == nil {
			continue
		}
		bestIdx := -1
		bestDiff := math.MaxFloat64
		for i, realTx := range unlinked {
			if usedReal[realTx.ID] || realTx.IsSyntheticTransfer || realTx.TransferLinkedTxID != nil {
				continue
			}
			if realTx.AccountID != syn.AccountID || !realTx.Amount.Equal(syn.Amount) {
				continue
			}
			if businessDaysBetween(realTx.TransactionDate, syn.TransactionDate) > 5 {
				continue
			}
			diff := math.Abs(realTx.TransactionDate.Sub(syn.TransactionDate).Hours())
			if bestIdx == -1 || diff < bestDiff {
				bestIdx = i
				bestDiff = diff
			}
		}
		if bestIdx != -1 {
			realTx := unlinked[bestIdx]
			usedReal[realTx.ID] = true
			usedSynth[syn.ID] = true
			replacements = append(replacements, SyntheticReplacement{
				SyntheticTxID: syn.ID,
				BankOutflowID: *syn.TransferLinkedTxID,
				RealVenmoTxID: realTx.ID,
			})
		}
	}
	return replacements
}

// FindTransferAndPassThroughMatches finds:
// 1) Opposite-sign cross-account pairs (within +-3 calendar days, or +-5 business days for Venmo/transfer candidates).
// 2) Same-sign bank-funded Venmo pass-through P2P debits where no explicit +$X funding leg exists on Venmo.
func FindTransferAndPassThroughMatches(txs []TransferCandidateRecord) ([]TransferPair, []PassThroughMatch) {
	used := make(map[uuid.UUID]bool)
	var pairs []TransferPair

	// Pass 1: exact opposite-sign pairs (prefer closest date).
	for i := 0; i < len(txs); i++ {
		a := txs[i]
		if used[a.ID] || a.Amount.IsZero() || a.TransferLinkedTxID != nil {
			continue
		}
		bestIdx := -1
		bestDiff := math.MaxFloat64
		for j := i + 1; j < len(txs); j++ {
			b := txs[j]
			if used[b.ID] || b.AccountID == a.AccountID || b.TransferLinkedTxID != nil {
				continue
			}
			if !a.Amount.Add(b.Amount).IsZero() {
				continue
			}
			if !withinTransferWindow(a, b) {
				continue
			}
			diff := math.Abs(a.TransactionDate.Sub(b.TransactionDate).Hours())
			if bestIdx == -1 || diff < bestDiff {
				bestIdx = j
				bestDiff = diff
			}
		}
		if bestIdx != -1 {
			b := txs[bestIdx]
			used[a.ID] = true
			used[b.ID] = true
			if a.Amount.IsNegative() {
				pairs = append(pairs, TransferPair{OutflowID: a.ID, InflowID: b.ID})
			} else {
				pairs = append(pairs, TransferPair{OutflowID: b.ID, InflowID: a.ID})
			}
		}
	}

	// Pass 1b: same-account exact-offsetting issuer bookkeeping pairs (e.g., promo APR expiration) within +-1 day.
	for i := 0; i < len(txs); i++ {
		a := txs[i]
		if used[a.ID] || a.Amount.IsZero() || a.TransferLinkedTxID != nil || !isInternalBookkeepingPattern(a.MerchantRaw) {
			continue
		}
		bestIdx := -1
		bestDiff := math.MaxFloat64
		for j := i + 1; j < len(txs); j++ {
			b := txs[j]
			if used[b.ID] || b.AccountID != a.AccountID || b.TransferLinkedTxID != nil {
				continue
			}
			if !a.Amount.Add(b.Amount).IsZero() {
				continue
			}
			if !isInternalBookkeepingPattern(b.MerchantRaw) {
				continue
			}
			daysDiff := math.Abs(a.TransactionDate.Sub(b.TransactionDate).Hours() / 24.0)
			if daysDiff > 1.0 {
				continue
			}
			diff := math.Abs(a.TransactionDate.Sub(b.TransactionDate).Hours())
			if bestIdx == -1 || diff < bestDiff {
				bestIdx = j
				bestDiff = diff
			}
		}
		if bestIdx != -1 {
			b := txs[bestIdx]
			used[a.ID] = true
			used[b.ID] = true
			if a.Amount.IsNegative() {
				pairs = append(pairs, TransferPair{OutflowID: a.ID, InflowID: b.ID})
			} else {
				pairs = append(pairs, TransferPair{OutflowID: b.ID, InflowID: a.ID})
			}
		}
	}

	// Pass 2: same-sign bank-funded Venmo P2P pass-through edge case.
	var passThroughs []PassThroughMatch
	usedVenmoP2P := make(map[uuid.UUID]bool)

	for _, bankTx := range txs {
		if used[bankTx.ID] || bankTx.TransferLinkedTxID != nil || !bankTx.Amount.IsNegative() {
			continue
		}
		if isVenmoAccount(bankTx.AccountName, bankTx.InstitutionName) {
			continue
		}
		if !isVenmoACHPattern(bankTx.MerchantRaw) {
			continue
		}

		bestIdx := -1
		bestDiff := math.MaxFloat64
		for j, venmoTx := range txs {
			if used[venmoTx.ID] || usedVenmoP2P[venmoTx.ID] || venmoTx.TransferLinkedTxID != nil {
				continue
			}
			if venmoTx.AccountID == bankTx.AccountID || !isVenmoAccount(venmoTx.AccountName, venmoTx.InstitutionName) {
				continue
			}
			if !venmoTx.Amount.Equal(bankTx.Amount) {
				continue
			}
			if isVenmoTransferDescription(venmoTx.MerchantRaw) {
				continue
			}
			if businessDaysBetween(bankTx.TransactionDate, venmoTx.TransactionDate) > 5 {
				continue
			}
			diff := math.Abs(bankTx.TransactionDate.Sub(venmoTx.TransactionDate).Hours())
			if bestIdx == -1 || diff < bestDiff {
				bestIdx = j
				bestDiff = diff
			}
		}
		if bestIdx != -1 {
			venmoTx := txs[bestIdx]
			used[bankTx.ID] = true
			usedVenmoP2P[venmoTx.ID] = true
			passThroughs = append(passThroughs, PassThroughMatch{
				BankOutflowID:  bankTx.ID,
				BankAcctName:   bankTx.AccountName,
				VenmoAccountID: venmoTx.AccountID,
				VenmoP2PTxID:   venmoTx.ID,
				Amount:         bankTx.Amount.Abs().Round(2),
				Date:           bankTx.TransactionDate,
			})
		}
	}

	return pairs, passThroughs
}

// DetectAndLinkTransfersActivity scans recent unlinked transactions for a workspace
// and links offsetting cross-account transfers (including Venmo pass-throughs) with category_id = NULL.
func (a *BankActivities) DetectAndLinkTransfersActivity(ctx context.Context, scope temporalinternal.SyncScope) (int, error) {
	ctx = db.WithWorkspaceID(ctx, scope.WorkspaceID)
	// RLS-scoped: see FetchSimpleFINDataActivity.
	tx, err := db.BeginWorkspaceTx(ctx, a.Pool, scope.UserID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		SELECT t.id, t.account_id, a.name, COALESCE(pi.institution_name, ''), t.amount,
		       t.merchant_raw, COALESCE(t.plaid_personal_finance_category, ''),
		       t.transaction_date, t.is_synthetic_transfer, t.transfer_linked_transaction_id
		FROM transactions t
		INNER JOIN accounts a ON a.id = t.account_id AND a.workspace_id = t.workspace_id
		LEFT JOIN plaid_accounts pa ON pa.budget_account_id = a.id AND pa.workspace_id = a.workspace_id
		LEFT JOIN plaid_items pi ON pi.id = pa.plaid_item_id AND pi.status <> 'removed'
		WHERE t.workspace_id = $1
		  AND t.parent_transaction_id IS NULL
		  AND t.status = 'POSTED'
		  AND a.is_on_budget = TRUE
		  AND t.transaction_date >= CURRENT_DATE - INTERVAL '45 days'
		  AND (t.transfer_linked_transaction_id IS NULL OR t.is_synthetic_transfer = TRUE)
		ORDER BY t.transaction_date ASC, t.id ASC
	`, scope.WorkspaceID)
	if err != nil {
		return 0, err
	}

	var unlinked []TransferCandidateRecord
	var synthetics []TransferCandidateRecord
	for rows.Next() {
		var r TransferCandidateRecord
		if err := rows.Scan(
			&r.ID, &r.AccountID, &r.AccountName, &r.InstitutionName, &r.Amount,
			&r.MerchantRaw, &r.PlaidPFC, &r.TransactionDate, &r.IsSyntheticTransfer, &r.TransferLinkedTxID,
		); err != nil {
			rows.Close()
			return 0, err
		}
		if r.IsSyntheticTransfer {
			synthetics = append(synthetics, r)
		} else if r.TransferLinkedTxID == nil {
			unlinked = append(unlinked, r)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	linkedCount := 0

	// 1. Replace synthetic transfer placeholders if the real funding leg arrived later.
	replacements := FindSyntheticReplacements(unlinked, synthetics)
	replacedRealIDs := make(map[uuid.UUID]bool, len(replacements))
	for _, rep := range replacements {
		if err := linkTransferPair(ctx, tx, rep.BankOutflowID, rep.RealVenmoTxID); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM transactions WHERE id = $1 AND workspace_id = $2 AND is_synthetic_transfer = TRUE
		`, rep.SyntheticTxID, scope.WorkspaceID); err != nil {
			return 0, err
		}
		replacedRealIDs[rep.RealVenmoTxID] = true
		linkedCount++
	}

	if len(replacedRealIDs) > 0 {
		filtered := make([]TransferCandidateRecord, 0, len(unlinked))
		for _, r := range unlinked {
			if !replacedRealIDs[r.ID] {
				filtered = append(filtered, r)
			}
		}
		unlinked = filtered
	}

	// 2. Pair opposite-sign transfers and Venmo pass-through transfers.
	pairs, passThroughs := FindTransferAndPassThroughMatches(unlinked)
	for _, p := range pairs {
		if err := linkTransferPair(ctx, tx, p.OutflowID, p.InflowID); err != nil {
			return 0, err
		}
		linkedCount++
	}

	for _, pt := range passThroughs {
		syntheticID := uuid.New()
		merchantRaw := "Transfer from " + pt.BankAcctName
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (
				id, workspace_id, account_id, origin, status, amount,
				merchant_raw, merchant_clean, category_id, transaction_date,
				is_cleared, needs_review, is_synthetic_transfer
			)
			VALUES ($1, $2, $3, 'BANK_FEED', 'POSTED', $4, $5, $5, NULL, $6, TRUE, FALSE, TRUE)
		`, syntheticID, scope.WorkspaceID, pt.VenmoAccountID, pt.Amount,
			merchantRaw, pt.Date.UTC().Format("2006-01-02")); err != nil {
			return 0, err
		}
		if err := linkTransferPair(ctx, tx, pt.BankOutflowID, syntheticID); err != nil {
			return 0, err
		}
		linkedCount++
	}

	// 3. Match PRIVACY.COM* / PWP* bank debits against unmatched Privacy.com transactions.
	if privacyMatched, pErr := privacy.MatchPrivacyBankDebits(ctx, tx, scope.WorkspaceID); pErr == nil {
		linkedCount += privacyMatched
	} else {
		return 0, pErr
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return linkedCount, nil
}

func linkTransferPair(ctx context.Context, tx pgx.Tx, aID, bID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `
		UPDATE transactions
		SET transfer_linked_transaction_id = $1,
		    category_id = NULL,
		    planned_income_id = NULL,
		    needs_review = FALSE
		WHERE id = $2
	`, bID, aID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE transactions
		SET transfer_linked_transaction_id = $1,
		    category_id = NULL,
		    planned_income_id = NULL,
		    needs_review = FALSE
		WHERE id = $2
	`, aID, bID); err != nil {
		return err
	}
	return nil
}

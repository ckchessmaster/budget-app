package privacy

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

var privacyBankDebitPattern = regexp.MustCompile(`(?i)^(PRIVACY\.COM\*|PWP\*)`)

// IsPrivacyBankDebit reports whether a bank-feed merchant descriptor matches Privacy.com ACH/debit charges.
func IsPrivacyBankDebit(merchantRaw string) bool {
	return privacyBankDebitPattern.MatchString(merchantRaw)
}

type bankDebitCandidate struct {
	ID              uuid.UUID
	AccountName     string
	Amount          decimal.Decimal // negative
	TransactionDate time.Time
}

type privacyTxCandidate struct {
	ID              uuid.UUID
	Amount          decimal.Decimal // positive effective amount
	EffectiveDate   time.Time
	MerchantDesc    string
}

type privacyTransferPair struct {
	BankTxID    uuid.UUID
	BankAcct    string
	PrivacyTxID uuid.UUID
	Amount      decimal.Decimal // positive
	Date        time.Time
}

// selectUniquePrivacyMatches returns only unambiguous 1:1 matches within +-4 calendar days
// where ABS(bank_tx.amount) == effective_privacy_amount.
func selectUniquePrivacyMatches(banks []bankDebitCandidate, privs []privacyTxCandidate) []privacyTransferPair {
	usedPriv := make(map[uuid.UUID]bool)
	var pairs []privacyTransferPair

	for _, b := range banks {
		if !b.Amount.IsNegative() {
			continue
		}
		absAmt := b.Amount.Abs().Round(2)
		var matches []privacyTxCandidate
		for _, p := range privs {
			if usedPriv[p.ID] {
				continue
			}
			if !p.Amount.Equal(absAmt) {
				continue
			}
			days := math.Abs(b.TransactionDate.UTC().Truncate(24*time.Hour).Sub(p.EffectiveDate.UTC().Truncate(24*time.Hour)).Hours() / 24.0)
			if days <= 4.0 {
				matches = append(matches, p)
			}
		}
		if len(matches) == 1 {
			m := matches[0]
			usedPriv[m.ID] = true
			pairs = append(pairs, privacyTransferPair{
				BankTxID:    b.ID,
				BankAcct:    b.AccountName,
				PrivacyTxID: m.ID,
				Amount:      absAmt,
				Date:        b.TransactionDate,
			})
		}
	}
	return pairs
}

// MatchPrivacyBankDebits pairs unlinked PRIVACY.COM* / PWP* checking outflows with
// unmatched approved Privacy transactions within +-4 days, creating a synthetic clearing
// inflow on Privacy Clearing so Checking -> Privacy Clearing nets to $0 with zero double-counting.
// Safe to run in either arrival order (bank debit before or after Privacy transaction ingestion).
func MatchPrivacyBankDebits(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID) (int, error) {
	var clearingAccountID *uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT clearing_account_id
		FROM privacy_connections
		WHERE workspace_id = $1 AND is_enabled = TRUE
	`, workspaceID).Scan(&clearingAccountID)
	if errors.Is(err, pgx.ErrNoRows) || clearingAccountID == nil || *clearingAccountID == uuid.Nil {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("lookup privacy clearing account for transfer match: %w", err)
	}

	bRows, err := tx.Query(ctx, `
		SELECT t.id, a.name, t.amount, t.transaction_date
		FROM transactions t
		INNER JOIN accounts a ON a.id = t.account_id AND a.workspace_id = t.workspace_id
		WHERE t.workspace_id = $1
		  AND t.account_id <> $2
		  AND t.parent_transaction_id IS NULL
		  AND t.transfer_linked_transaction_id IS NULL
		  AND t.amount < 0
		  AND t.transaction_date >= CURRENT_DATE - INTERVAL '60 days'
		  AND (t.merchant_raw ~* '^(PRIVACY\.COM\*|PWP\*)')
		ORDER BY t.transaction_date ASC, t.id ASC
	`, workspaceID, *clearingAccountID)
	if err != nil {
		return 0, err
	}
	var banks []bankDebitCandidate
	for bRows.Next() {
		var b bankDebitCandidate
		if err := bRows.Scan(&b.ID, &b.AccountName, &b.Amount, &b.TransactionDate); err != nil {
			bRows.Close()
			return 0, err
		}
		banks = append(banks, b)
	}
	bRows.Close()
	if err := bRows.Err(); err != nil {
		return 0, err
	}
	if len(banks) == 0 {
		return 0, nil
	}

	pRows, err := tx.Query(ctx, `
		SELECT id,
		       CASE WHEN status = 'SETTLED' AND COALESCE(settled_amount_cents, 0) > 0
		            THEN settled_amount_cents ELSE amount_cents END AS effective_cents,
		       COALESCE(settled_at, transacted_at) AS eff_date,
		       merchant_descriptor
		FROM privacy_transactions
		WHERE workspace_id = $1
		  AND matched_bank_transaction_id IS NULL
		  AND result = 'APPROVED'
		  AND status IN ('SETTLED', 'PENDING')
		  AND transacted_at >= NOW() - INTERVAL '65 days'
		ORDER BY transacted_at ASC, id ASC
	`, workspaceID)
	if err != nil {
		return 0, err
	}
	var privs []privacyTxCandidate
	for pRows.Next() {
		var p privacyTxCandidate
		var cents int64
		if err := pRows.Scan(&p.ID, &cents, &p.EffectiveDate, &p.MerchantDesc); err != nil {
			pRows.Close()
			return 0, err
		}
		p.Amount = decimal.New(cents, -2).Round(2)
		privs = append(privs, p)
	}
	pRows.Close()
	if err := pRows.Err(); err != nil {
		return 0, err
	}
	if len(privs) == 0 {
		return 0, nil
	}

	pairs := selectUniquePrivacyMatches(banks, privs)
	matched := 0
	for _, pair := range pairs {
		syntheticID := uuid.New()
		merchantRaw := "Privacy Clearing Transfer from " + pair.BankAcct
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (
				id, workspace_id, account_id, origin, status, amount,
				merchant_raw, merchant_clean, category_id, transaction_date,
				is_cleared, needs_review, is_synthetic_transfer
			)
			VALUES ($1, $2, $3, 'BANK_FEED', 'POSTED', $4, $5, $5, NULL, $6, TRUE, FALSE, TRUE)
		`, syntheticID, workspaceID, *clearingAccountID, pair.Amount, merchantRaw, pair.Date.UTC().Format("2006-01-02")); err != nil {
			return matched, fmt.Errorf("insert synthetic privacy clearing inflow: %w", err)
		}

		if _, err := tx.Exec(ctx, `
			UPDATE transactions
			SET transfer_linked_transaction_id = $1,
			    category_id = NULL,
			    planned_income_id = NULL,
			    needs_review = FALSE
			WHERE id = $2 AND workspace_id = $3
		`, syntheticID, pair.BankTxID, workspaceID); err != nil {
			return matched, err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE transactions
			SET transfer_linked_transaction_id = $1,
			    category_id = NULL,
			    planned_income_id = NULL,
			    needs_review = FALSE
			WHERE id = $2 AND workspace_id = $3
		`, pair.BankTxID, syntheticID, workspaceID); err != nil {
			return matched, err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE accounts
			SET current_balance = current_balance + $2, updated_at = NOW()
			WHERE id = $1 AND workspace_id = $3
		`, *clearingAccountID, pair.Amount, workspaceID); err != nil {
			return matched, err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE privacy_transactions
			SET matched_bank_transaction_id = $2, updated_at = NOW()
			WHERE id = $1 AND workspace_id = $3
		`, pair.PrivacyTxID, pair.BankTxID, workspaceID); err != nil {
			return matched, err
		}
		matched++
	}

	return matched, nil
}

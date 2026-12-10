package activities

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// loadFeedCutoverDates returns the per-account feed_cutover_date for the given accounts.
// Accounts without a cutover date are absent from the map (a nil lookup means "no cutover").
func loadFeedCutoverDates(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	accountIDs []uuid.UUID,
) (map[uuid.UUID]*time.Time, error) {
	rows, err := tx.Query(ctx, `
		SELECT id, feed_cutover_date
		FROM accounts
		WHERE workspace_id = $1 AND id = ANY($2) AND feed_cutover_date IS NOT NULL
	`, workspaceID, accountIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	cutover := make(map[uuid.UUID]*time.Time)
	for rows.Next() {
		var id uuid.UUID
		var cutoverDate *time.Time
		if err := rows.Scan(&id, &cutoverDate); err != nil {
			return nil, err
		}
		cutover[id] = cutoverDate
	}
	return cutover, rows.Err()
}

// loadCrossProviderPostedPool loads every POSTED bank-feed row for the accounts and date
// span touched by the incoming POSTED batch, widened by the adoption window on both ends.
// The pool intentionally spans providers: MatchIncomingPostedCrossProvider decides which
// rows may be adopted.
func loadCrossProviderPostedPool(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	posted []TxRecord,
) ([]TxRecord, error) {
	if len(posted) == 0 {
		return nil, nil
	}
	accountSeen := make(map[uuid.UUID]bool, len(posted))
	var accountIDs []uuid.UUID
	minDate, maxDate := posted[0].TransactionDate, posted[0].TransactionDate
	for _, p := range posted {
		if !accountSeen[p.AccountID] {
			accountSeen[p.AccountID] = true
			accountIDs = append(accountIDs, p.AccountID)
		}
		if p.TransactionDate.Before(minDate) {
			minDate = p.TransactionDate
		}
		if p.TransactionDate.After(maxDate) {
			maxDate = p.TransactionDate
		}
	}
	from := minDate.AddDate(0, 0, -int(crossProviderAdoptionMaxDays))
	to := maxDate.AddDate(0, 0, int(crossProviderAdoptionMaxDays))
	return loadPostedPoolForAccounts(ctx, tx, workspaceID, accountIDs, from, to)
}

// adoptCrossProviderPostedTx adopts an existing posted row into the incoming provider in
// place: only the external ID (and the Plaid category, when present) is rewritten. The row
// keeps its id, categories, splits, receipt links, transfer links, notes, and budget month,
// so user work and closed-month accounting are untouched.
func adoptCrossProviderPostedTx(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	existingID uuid.UUID,
	newExtID string,
	pfcPtr *string,
) error {
	_, err := tx.Exec(ctx, `
		UPDATE transactions
		SET external_transaction_id = $2,
		    plaid_personal_finance_category = COALESCE($3::text, plaid_personal_finance_category)
		WHERE id = $1 AND workspace_id = $4
	`, existingID, newExtID, pfcPtr, workspaceID)
	return err
}

func postedRecordsForPool(items []incomingSyncItem) []TxRecord {
	out := make([]TxRecord, 0, len(items))
	for _, it := range items {
		out = append(out, it.incoming)
	}
	return out
}

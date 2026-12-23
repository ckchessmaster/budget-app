package categorization

import (
	"context"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// TestSuggestForMonthBulkFilter pins the bulk (no transaction_id) target filter: only
// transactions that still need suggestions are returned — uncategorized leaves, split
// parents with uncategorized children, and needs_review rows. Already-categorized
// transactions are excluded from the bulk set and returned only when explicitly requested
// by transaction_id (the UI lazy-fetch path).
func TestSuggestForMonthBulkFilter(t *testing.T) {
	_, appPool, wsID, userID := openCategorizationTestDB(t)
	ctx := context.Background()

	now := time.Now().UTC()
	curYM := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	txDate := curYM.AddDate(0, 0, 3)

	var acctID, catID uuid.UUID
	var uncatID, reviewID, doneID, splitParentID, splitChildID uuid.UUID

	err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		acctID, catID = uuid.New(), uuid.New()
		uncatID, reviewID, doneID, splitParentID, splitChildID = uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()

		if _, err := tx.Exec(ctx, `
			INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, $2, 'Checking', 'checking', 1000.00, TRUE)
		`, acctID, wsID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO categories (id, workspace_id, name, group_name, monthly_budget)
			VALUES ($1, $2, 'Coffee Shops', 'Dining', 50.00)
		`, catID, wsID); err != nil {
			return err
		}

		insertTx := func(id uuid.UUID, parent *uuid.UUID, categoryID *uuid.UUID, needsReview bool) error {
			_, err := tx.Exec(ctx, `
				INSERT INTO transactions (
					id, workspace_id, account_id, origin, status, amount,
					merchant_raw, transaction_date, category_id, needs_review, parent_transaction_id, is_cleared
				)
				VALUES ($1, $2, $3, 'BANK_FEED', 'POSTED', -5.50, 'STARBUCKS', $4::date, $5, $6, $7, TRUE)
			`, id, wsID, acctID, txDate.Format("2006-01-02"), categoryID, needsReview, parent)
			return err
		}

		// History anchor: a categorized transaction giving every "STARBUCKS" target a
		// "Used before" match so each included target produces at least one suggestion.
		if err := insertTx(uuid.New(), nil, &catID, false); err != nil {
			return err
		}
		// Bulk-set members.
		if err := insertTx(uncatID, nil, nil, false); err != nil {
			return err
		}
		if err := insertTx(reviewID, nil, &catID, true); err != nil {
			return err
		}
		// Excluded from the bulk set.
		if err := insertTx(doneID, nil, &catID, false); err != nil {
			return err
		}
		if err := insertTx(splitParentID, nil, nil, false); err != nil {
			return err
		}
		if err := insertTx(splitChildID, &splitParentID, nil, false); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed fixtures: %v", err)
	}

	// Bulk call: uncategorized leaf, needs_review row, and split parent with an
	// uncategorized child are present; the categorized transaction and the split child
	// are not.
	err = db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		got, err := SuggestForMonth(ctx, tx, curYM, nil)
		if err != nil {
			return err
		}
		for _, id := range []uuid.UUID{uncatID, reviewID, splitParentID} {
			if _, ok := got[id]; !ok {
				t.Errorf("bulk suggestions missing transaction %s", id)
			}
		}
		for _, id := range []uuid.UUID{doneID, splitChildID} {
			if _, ok := got[id]; ok {
				t.Errorf("bulk suggestions should not include transaction %s", id)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("bulk SuggestForMonth failed: %v", err)
	}

	// Explicit call for the already-categorized transaction returns its suggestions.
	err = db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		got, err := SuggestForMonth(ctx, tx, curYM, &doneID)
		if err != nil {
			return err
		}
		if _, ok := got[doneID]; !ok {
			t.Errorf("explicit suggestions missing categorized transaction %s", doneID)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("explicit SuggestForMonth failed: %v", err)
	}
}

package activities

import (
	"context"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/simplefin"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func seedTestAccountAndCategory(t *testing.T, adminPool *pgxpool.Pool, wsID uuid.UUID, extAcctID string) (uuid.UUID, uuid.UUID) {
	t.Helper()
	ctx := context.Background()

	acctID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO accounts (id, workspace_id, external_account_id, name, type, current_balance, is_on_budget)
		VALUES ($1, $2, $3, 'Regions Checking', 'checking', 1000.00, TRUE)
	`, acctID, wsID, extAcctID); err != nil {
		t.Fatalf("seed account: %v", err)
	}

	catID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO categories (id, workspace_id, name, group_name, monthly_budget)
		VALUES ($1, $2, 'Dev/Hosting', 'Business', 100.00)
	`, catID, wsID); err != nil {
		t.Fatalf("seed category: %v", err)
	}

	return acctID, catID
}

func TestPersistTransactionsActivity_PendingLifecycle(t *testing.T) {
	adminPool, appPool := openScopeTestDB(t)
	ctx := context.Background()

	t.Run("same external_transaction_id updates pending to posted and refreshes unedited merchant", func(t *testing.T) {
		userID, wsID := provisionWorkspace(t, adminPool, appPool)
		acctID, catID := seedTestAccountAndCategory(t, adminPool, wsID, "ext-acct-same-id")

		txID := uuid.New()
		pendDate := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (
				id, workspace_id, account_id, external_transaction_id, origin, status,
				amount, merchant_raw, merchant_clean, category_id, transaction_date, is_cleared,
				pending_missing_since, pending_missing_syncs, pending_dropped
			) VALUES (
				$1, $2, $3, 'sf-same-1', 'BANK_FEED', 'PENDING',
				-40.00, 'BURGER BAR #1204', 'Burger Bar', $4, $5, FALSE,
				NOW() - INTERVAL '2 days', 1, TRUE
			)
		`, txID, wsID, acctID, catID, pendDate); err != nil {
			t.Fatalf("seed pending tx: %v", err)
		}

		postedAt := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
		acts := &BankActivities{Pool: appPool}
		res, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
			SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
			Data: &simplefin.DataResponse{
				Accounts: []simplefin.AccountDTO{{ID: "ext-acct-same-id", Balance: "952.00"}},
				Transactions: []simplefin.TransactionDTO{
					{
						ID:          "sf-same-1",
						AccountID:   "ext-acct-same-id",
						Posted:      postedAt.Unix(),
						Amount:      "-48.00",
						Description: "BURGER BAR DOWNTOWN",
						Pending:     false,
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("PersistTransactionsActivity error: %v", err)
		}
		if res.SettledCount != 1 || res.InsertedCount != 0 {
			t.Fatalf("unexpected counts: %+v", res)
		}

		var status, raw, clean string
		var amt decimal.Decimal
		var settledDelta *decimal.Decimal
		var txDate time.Time
		var missingSyncs int
		var dropped, cleared bool
		var gotCat *uuid.UUID
		if err := adminPool.QueryRow(ctx, `
			SELECT status, amount, merchant_raw, merchant_clean, settled_delta, transaction_date,
			       pending_missing_syncs, pending_dropped, is_cleared, category_id
			FROM transactions WHERE id = $1
		`, txID).Scan(&status, &amt, &raw, &clean, &settledDelta, &txDate, &missingSyncs, &dropped, &cleared, &gotCat); err != nil {
			t.Fatalf("query settled tx: %v", err)
		}
		if status != "POSTED" || !cleared {
			t.Fatalf("expected POSTED/cleared, got %s/%v", status, cleared)
		}
		if !amt.Equal(decimal.NewFromFloat(-48.00)) {
			t.Fatalf("amount = %s, want -48.00", amt)
		}
		if settledDelta == nil || settledDelta.StringFixed(2) != "8.00" {
			t.Fatalf("settled_delta = %v, want 8.00", settledDelta)
		}
		if raw != "BURGER BAR DOWNTOWN" || clean != "Burger Bar Downtown" {
			t.Fatalf("merchant = (%q, %q), want refreshed clean", raw, clean)
		}
		if txDate.Format("2006-01-02") != "2026-11-27" {
			t.Fatalf("transaction_date = %s, want 2026-11-27", txDate.Format("2006-01-02"))
		}
		if missingSyncs != 0 || dropped {
			t.Fatalf("expected missing fields reset, got (%d, %v)", missingSyncs, dropped)
		}
		if gotCat == nil || *gotCat != catID {
			t.Fatalf("category not preserved: %v", gotCat)
		}
	})

	t.Run("preserves manually edited merchant_clean and pins closed month on date shift", func(t *testing.T) {
		userID, wsID := provisionWorkspace(t, adminPool, appPool)
		acctID, catID := seedTestAccountAndCategory(t, adminPool, wsID, "ext-acct-closed-pin")

		if _, err := adminPool.Exec(ctx, `
			INSERT INTO month_end_rollover_runs (workspace_id, source_month, target_month)
			VALUES ($1, '2026-10-01', '2026-11-01')
		`, wsID); err != nil {
			t.Fatalf("seed rollover run: %v", err)
		}

		txID := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (
				id, workspace_id, account_id, external_transaction_id, origin, status,
				amount, merchant_raw, merchant_clean, category_id, transaction_date, is_cleared
			) VALUES (
				$1, $2, $3, 'sf-oct-pend', 'BANK_FEED', 'PENDING',
				-15.00, 'PWP*PRIVACY 202 11242229 8261', 'Custom Privacy Name', $4, '2026-10-31', FALSE
			)
		`, txID, wsID, acctID, catID); err != nil {
			t.Fatalf("seed pending tx: %v", err)
		}

		postedAt := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
		acts := &BankActivities{Pool: appPool}
		res, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
			SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
			Data: &simplefin.DataResponse{
				Accounts: []simplefin.AccountDTO{{ID: "ext-acct-closed-pin", Balance: "985.00"}},
				Transactions: []simplefin.TransactionDTO{
					{
						ID:          "sf-nov-post",
						AccountID:   "ext-acct-closed-pin",
						Posted:      postedAt.Unix(),
						Amount:      "-15.00",
						Description: "PWP PRIVACY",
						Pending:     false,
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("PersistTransactionsActivity error: %v", err)
		}
		if res.SettledCount != 1 {
			t.Fatalf("SettledCount = %d, want 1", res.SettledCount)
		}

		var clean string
		var txDate time.Time
		var budgetMonth *time.Time
		if err := adminPool.QueryRow(ctx, `
			SELECT merchant_clean, transaction_date, budget_month FROM transactions WHERE id = $1
		`, txID).Scan(&clean, &txDate, &budgetMonth); err != nil {
			t.Fatalf("query settled tx: %v", err)
		}
		if clean != "Custom Privacy Name" {
			t.Fatalf("expected manual merchant_clean preserved, got %q", clean)
		}
		if txDate.Format("2006-01-02") != "2026-11-02" {
			t.Fatalf("transaction_date = %s, want 2026-11-02", txDate.Format("2006-01-02"))
		}
		if budgetMonth == nil || budgetMonth.Format("2006-01-02") != "2026-10-01" {
			t.Fatalf("expected budget_month pinned to 2026-10-01, got %v", budgetMonth)
		}
	})

	t.Run("retroactively merges pre-existing duplicate pending and posted Privacy pair including splits and notes", func(t *testing.T) {
		userID, wsID := provisionWorkspace(t, adminPool, appPool)
		acctID, catID := seedTestAccountAndCategory(t, adminPool, wsID, "ext-acct-retro")

		cat2 := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO categories (id, workspace_id, name, group_name, monthly_budget)
			VALUES ($1, $2, 'Software', 'Business', 50.00)
		`, cat2, wsID); err != nil {
			t.Fatalf("seed second category: %v", err)
		}

		pendingID := uuid.New()
		postedID := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (
				id, workspace_id, account_id, external_transaction_id, origin, status,
				amount, merchant_raw, merchant_clean, category_id, transaction_date, user_notes, is_cleared
			) VALUES (
				$1, $2, $3, 'sf-pend-privacy', 'BANK_FEED', 'PENDING',
				-15.00, 'PWP*PRIVACY 202 11242229 8261', 'Pwp*privacy 202', NULL, '2026-11-25', 'VPS renewal', FALSE
			)
		`, pendingID, wsID, acctID); err != nil {
			t.Fatalf("seed pending parent: %v", err)
		}
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (
				workspace_id, account_id, parent_transaction_id, origin, status,
				amount, merchant_raw, merchant_clean, category_id, transaction_date, is_cleared
			) VALUES
			($1, $2, $3, 'BANK_FEED', 'PENDING', -10.00, 'PWP*PRIVACY 202 11242229 8261', 'Pwp*privacy 202', $4, '2026-11-25', FALSE),
			($1, $2, $3, 'BANK_FEED', 'PENDING', -5.00,  'PWP*PRIVACY 202 11242229 8261', 'Pwp*privacy 202', $5, '2026-11-25', FALSE)
		`, wsID, acctID, pendingID, catID, cat2); err != nil {
			t.Fatalf("seed pending splits: %v", err)
		}

		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (
				id, workspace_id, account_id, external_transaction_id, origin, status,
				amount, merchant_raw, merchant_clean, category_id, transaction_date, is_cleared
			) VALUES (
				$1, $2, $3, 'sf-post-privacy', 'BANK_FEED', 'POSTED',
				-15.00, 'PWP PRIVACY', 'Pwp Privacy', NULL, '2026-11-27', TRUE
			)
		`, postedID, wsID, acctID); err != nil {
			t.Fatalf("seed already-stored posted tx: %v", err)
		}

		acts := &BankActivities{Pool: appPool}
		res, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
			SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
			Data: &simplefin.DataResponse{
				Accounts: []simplefin.AccountDTO{{ID: "ext-acct-retro", Balance: "985.00"}},
				Transactions: []simplefin.TransactionDTO{
					{
						ID:          "sf-post-privacy",
						AccountID:   "ext-acct-retro",
						Posted:      time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC).Unix(),
						Amount:      "-15.00",
						Description: "PWP PRIVACY",
						Pending:     false,
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("PersistTransactionsActivity error: %v", err)
		}
		if res.RetroactiveMergedCount != 1 {
			t.Fatalf("RetroactiveMergedCount = %d, want 1", res.RetroactiveMergedCount)
		}

		var pendExists bool
		if err := adminPool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM transactions WHERE id = $1)`, pendingID).Scan(&pendExists); err != nil {
			t.Fatalf("check pending exists: %v", err)
		}
		if pendExists {
			t.Fatal("expected redundant pending row to be deleted after retroactive merge")
		}

		var notes string
		var splitCount int
		if err := adminPool.QueryRow(ctx, `
			SELECT COALESCE(user_notes, ''), (SELECT COUNT(*) FROM transactions c WHERE c.parent_transaction_id = t.id)
			FROM transactions t WHERE t.id = $1
		`, postedID).Scan(&notes, &splitCount); err != nil {
			t.Fatalf("query merged posted tx: %v", err)
		}
		if notes != "VPS renewal" || splitCount != 2 {
			t.Fatalf("merged posted tx = (notes=%q, splits=%d), want ('VPS renewal', 2)", notes, splitCount)
		}
	})

	t.Run("immediate cleanup prunes untouched/rule rows, flags manually edited and closed-month rows on first clean sync, skips on errors, and resets on reappear", func(t *testing.T) {
		userID, wsID := provisionWorkspace(t, adminPool, appPool)
		acctID, catID := seedTestAccountAndCategory(t, adminPool, wsID, "ext-acct-grace")

		if _, err := adminPool.Exec(ctx, `
			INSERT INTO month_end_rollover_runs (workspace_id, source_month, target_month)
			VALUES ($1, '2026-10-01', '2026-11-01')
		`, wsID); err != nil {
			t.Fatalf("seed rollover run: %v", err)
		}

		untouchedID := uuid.New()
		manualEditedID := uuid.New()
		closedMonthID := uuid.New()

		for _, tc := range []struct {
			id      uuid.UUID
			extID   string
			catID   *uuid.UUID
			catBy   string
			dateStr string
		}{
			{untouchedID, "sf-untouched", &catID, "RULE", "2026-11-20"},
			{manualEditedID, "sf-manual", &catID, "MANUAL", "2026-11-20"},
			{closedMonthID, "sf-closed", nil, "MANUAL", "2026-10-25"},
		} {
			if _, err := adminPool.Exec(ctx, `
				INSERT INTO transactions (
					id, workspace_id, account_id, external_transaction_id, origin, status,
					amount, merchant_raw, merchant_clean, category_id, categorized_by, transaction_date, is_cleared
				) VALUES ($1, $2, $3, $4, 'BANK_FEED', 'PENDING', -22.00, 'SOME AUTH', 'Some Auth', $5, $6, $7, FALSE)
			`, tc.id, wsID, acctID, tc.extID, tc.catID, tc.catBy, tc.dateStr); err != nil {
				t.Fatalf("seed tx %s: %v", tc.extID, err)
			}
		}

		t0 := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
		acts := &BankActivities{
			Pool: appPool,
			Now:  func() time.Time { return t0 },
		}

		// Sync 0 with SimpleFIN Errors -> must skip missing cleanup altogether.
		resErr, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
			SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
			Data: &simplefin.DataResponse{
				Errors:   []string{"connection warning"},
				Accounts: []simplefin.AccountDTO{{ID: "ext-acct-grace", Balance: "1000.00"}},
			},
		})
		if err != nil {
			t.Fatalf("error sync: %v", err)
		}
		if resErr.PrunedPendingCount != 0 {
			t.Fatalf("expected 0 pruned when Errors non-empty, got %d", resErr.PrunedPendingCount)
		}
		var syncCountAfterErr int
		if err := adminPool.QueryRow(ctx, `SELECT pending_missing_syncs FROM transactions WHERE id = $1`, untouchedID).Scan(&syncCountAfterErr); err != nil {
			t.Fatalf("query sync count: %v", err)
		}
		if syncCountAfterErr != 0 {
			t.Fatalf("expected pending_missing_syncs=0 when Errors non-empty, got %d", syncCountAfterErr)
		}

		// Clean Sync 1:
		// - untouchedID (rule-only) -> immediately pruned!
		// - manualEditedID -> kept and immediately flagged pending_dropped=TRUE!
		// - closedMonthID -> kept and immediately flagged pending_dropped=TRUE!
		res1, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
			SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
			Data: &simplefin.DataResponse{
				Accounts: []simplefin.AccountDTO{{ID: "ext-acct-grace", Balance: "1000.00"}},
			},
		})
		if err != nil {
			t.Fatalf("clean sync 1: %v", err)
		}
		if res1.PrunedPendingCount != 1 {
			t.Fatalf("expected PrunedPendingCount=1 on first clean sync, got %d", res1.PrunedPendingCount)
		}

		var untouchedExists bool
		if err := adminPool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM transactions WHERE id = $1)`, untouchedID).Scan(&untouchedExists); err != nil {
			t.Fatalf("query untouched exists: %v", err)
		}
		if untouchedExists {
			t.Fatal("expected untouched/rule-only pending row to be auto-pruned immediately on first clean sync")
		}

		for _, id := range []uuid.UUID{manualEditedID, closedMonthID} {
			var dropped bool
			if err := adminPool.QueryRow(ctx, `SELECT pending_dropped FROM transactions WHERE id = $1`, id).Scan(&dropped); err != nil {
				t.Fatalf("query dropped %s: %v", id, err)
			}
			if !dropped {
				t.Fatalf("expected %s to remain and be flagged pending_dropped=TRUE immediately", id)
			}
		}

		// Clean Sync 2: manualEditedID reappears as PENDING -> missing state & dropped flag reset.
		_, err = acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
			SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
			Data: &simplefin.DataResponse{
				Accounts: []simplefin.AccountDTO{{ID: "ext-acct-grace", Balance: "1000.00"}},
				Transactions: []simplefin.TransactionDTO{
					{
						ID:          "sf-manual",
						AccountID:   "ext-acct-grace",
						Amount:      "-22.00",
						Description: "SOME AUTH",
						Pending:     true,
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("clean sync 2: %v", err)
		}
		var reappearSyncs int
		var reappearSince *time.Time
		var reappearDropped bool
		if err := adminPool.QueryRow(ctx, `
			SELECT pending_missing_syncs, pending_missing_since, pending_dropped
			FROM transactions WHERE id = $1
		`, manualEditedID).Scan(&reappearSyncs, &reappearSince, &reappearDropped); err != nil {
			t.Fatalf("query reappear: %v", err)
		}
		if reappearSyncs != 0 || reappearSince != nil || reappearDropped {
			t.Fatalf("expected reappear missing state cleared, got (syncs=%d, since=%v, dropped=%v)", reappearSyncs, reappearSince, reappearDropped)
		}
	})

	t.Run("DetectAndLinkTransfersActivity ignores PENDING rows and links POSTED rows", func(t *testing.T) {
		userID, wsID := provisionWorkspace(t, adminPool, appPool)
		acctA := uuid.New()
		acctB := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, $3, 'Checking', 'checking', 1000, TRUE),
			       ($2, $3, 'Savings', 'savings', 500, TRUE)
		`, acctA, acctB, wsID); err != nil {
			t.Fatalf("seed accounts: %v", err)
		}

		pendOutID := uuid.New()
		postInID := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (id, workspace_id, account_id, origin, status, amount, merchant_raw, transaction_date, is_cleared)
			VALUES ($1, $3, $4, 'BANK_FEED', 'PENDING', -200.00, 'Transfer Out', CURRENT_DATE, FALSE),
			       ($2, $3, $5, 'BANK_FEED', 'POSTED',  200.00,  'Transfer In',  CURRENT_DATE, TRUE)
		`, pendOutID, postInID, wsID, acctA, acctB); err != nil {
			t.Fatalf("seed transfer pair: %v", err)
		}

		acts := &BankActivities{Pool: appPool}
		linked, err := acts.DetectAndLinkTransfersActivity(ctx, temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID})
		if err != nil {
			t.Fatalf("DetectAndLinkTransfersActivity: %v", err)
		}
		if linked != 0 {
			t.Fatalf("expected 0 transfers linked while one leg is PENDING, got %d", linked)
		}

		if _, err := adminPool.Exec(ctx, `UPDATE transactions SET status = 'POSTED', is_cleared = TRUE WHERE id = $1`, pendOutID); err != nil {
			t.Fatalf("mark posted: %v", err)
		}
		linked, err = acts.DetectAndLinkTransfersActivity(ctx, temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID})
		if err != nil {
			t.Fatalf("DetectAndLinkTransfersActivity after posted: %v", err)
		}
		if linked != 1 {
			t.Fatalf("expected 1 transfer linked once both POSTED, got %d", linked)
		}
	})

	t.Run("Walmart split-order keeps active holds untouched, prevents false -$1.28/-$1.05 delta match, and normalizes to Walmart.com", func(t *testing.T) {
		userID, wsID := provisionWorkspace(t, adminPool, appPool)
		acctID, _ := seedTestAccountAndCategory(t, adminPool, wsID, "ext-acct-walmart")

		acts := &BankActivities{Pool: appPool}
		tPend := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC).Unix()
		tPost := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC).Unix()

		// Sync 1: 3 active pending holds + 7 posted charges totaling $110.55.
		res, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
			SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
			Data: &simplefin.DataResponse{
				Accounts: []simplefin.AccountDTO{{ID: "ext-acct-walmart", Balance: "889.45"}},
				Transactions: []simplefin.TransactionDTO{
					{ID: "wm-pend-105", AccountID: "ext-acct-walmart", TransactedAt: tPend, Amount: "-1.05", Description: "Walmart200015568412816 BENTONVILLE USA", Pending: true},
					{ID: "wm-pend-277a", AccountID: "ext-acct-walmart", TransactedAt: tPend, Amount: "-2.77", Description: "Walmart200015568412816 BENTONVILLE USA", Pending: true},
					{ID: "wm-pend-277b", AccountID: "ext-acct-walmart", TransactedAt: tPend, Amount: "-2.77", Description: "Walmart200015568412816 BENTONVILLE USA", Pending: true},
					{ID: "wm-post-7252", AccountID: "ext-acct-walmart", Posted: tPost, Amount: "-72.52", Description: "WalmartXXXXXXXXXXXXXXX XXXXXX6546 AR", Pending: false},
					{ID: "wm-post-1109", AccountID: "ext-acct-walmart", Posted: tPost, Amount: "-11.09", Description: "WalmartXXXXXXXXXXXXXXX XXXXXX6546 AR", Pending: false},
					{ID: "wm-post-623", AccountID: "ext-acct-walmart", Posted: tPost, Amount: "-6.23", Description: "WalmartXXXXXXXXXXXXXXX XXXXXX6546 AR", Pending: false},
					{ID: "wm-post-520", AccountID: "ext-acct-walmart", Posted: tPost, Amount: "-5.20", Description: "WalmartXXXXXXXXXXXXXXX XXXXXX6546 AR", Pending: false},
					{ID: "wm-post-1022", AccountID: "ext-acct-walmart", Posted: tPost, Amount: "-10.22", Description: "WALMARTXXXXXXXXXXX2816 BENTONVILLE AR", Pending: false},
					{ID: "wm-post-401", AccountID: "ext-acct-walmart", Posted: tPost, Amount: "-4.01", Description: "WALMARTXXXXXXXXXXX2816 BENTONVILLE AR", Pending: false},
					{ID: "wm-post-128", AccountID: "ext-acct-walmart", Posted: tPost, Amount: "-1.28", Description: "Walmart200015568412816 BENTONVILLE USA", Pending: false},
				},
			},
		})
		if err != nil {
			t.Fatalf("PersistTransactionsActivity: %v", err)
		}
		if res.InsertedCount != 10 || res.SettledCount != 0 {
			t.Fatalf("expected 10 inserted and 0 false settlements, got %+v", res)
		}

		var delta *decimal.Decimal
		var clean string
		if err := adminPool.QueryRow(ctx, `
			SELECT settled_delta, merchant_clean FROM transactions WHERE external_transaction_id = 'wm-post-128'
		`).Scan(&delta, &clean); err != nil {
			t.Fatalf("query -1.28: %v", err)
		}
		if delta != nil {
			t.Fatalf("expected nil settled_delta on -$1.28, got %s", delta)
		}
		if clean != "Walmart.com" {
			t.Fatalf("expected Walmart.com clean name, got %q", clean)
		}
		_ = acctID
	})

	t.Run("settled pending tombstone prevents resurrection when bank keeps reporting old pending ID", func(t *testing.T) {
		userID, wsID := provisionWorkspace(t, adminPool, appPool)
		acctID, _ := seedTestAccountAndCategory(t, adminPool, wsID, "ext-acct-tomb")

		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (
				workspace_id, account_id, external_transaction_id, origin, status,
				amount, merchant_raw, merchant_clean, transaction_date, is_cleared
			) VALUES (
				$1, $2, 'sf-pend-old', 'BANK_FEED', 'PENDING',
				-15.00, 'COFFEE SHOP #12', 'Coffee Shop', '2026-11-24', FALSE
			)
		`, wsID, acctID); err != nil {
			t.Fatalf("seed pending: %v", err)
		}

		acts := &BankActivities{Pool: appPool}
		postedAt := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC).Unix()
		res1, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
			SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
			Data: &simplefin.DataResponse{
				Accounts: []simplefin.AccountDTO{{ID: "ext-acct-tomb", Balance: "985.00"}},
				Transactions: []simplefin.TransactionDTO{
					{ID: "sf-post-new", AccountID: "ext-acct-tomb", Posted: postedAt, Amount: "-15.00", Description: "COFFEE SHOP #12", Pending: false},
				},
			},
		})
		if err != nil {
			t.Fatalf("sync 1: %v", err)
		}
		if res1.SettledCount != 1 {
			t.Fatalf("expected SettledCount=1, got %+v", res1)
		}

		// Sync 2: bank temporarily reports sf-pend-old as PENDING again -> must be skipped by tombstone.
		res2, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
			SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
			Data: &simplefin.DataResponse{
				Accounts: []simplefin.AccountDTO{{ID: "ext-acct-tomb", Balance: "985.00"}},
				Transactions: []simplefin.TransactionDTO{
					{ID: "sf-pend-old", AccountID: "ext-acct-tomb", Amount: "-15.00", Description: "COFFEE SHOP #12", Pending: true},
					{ID: "sf-post-new", AccountID: "ext-acct-tomb", Posted: postedAt, Amount: "-15.00", Description: "COFFEE SHOP #12", Pending: false},
				},
			},
		})
		if err != nil {
			t.Fatalf("sync 2: %v", err)
		}
		if res2.InsertedCount != 0 {
			t.Fatalf("expected 0 inserted (tombstoned pending skipped), got %+v", res2)
		}
	})

	t.Run("single disappeared tip hold retroactively merges with delta and tombstones; multi-charge merchant prunes without false merge", func(t *testing.T) {
		userID, wsID := provisionWorkspace(t, adminPool, appPool)
		acctID, _ := seedTestAccountAndCategory(t, adminPool, wsID, "ext-acct-retro-tip")

		// Case A: Single Burger Bar $40 pending in DB that disappears when $48.50 posts.
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (
				workspace_id, account_id, external_transaction_id, origin, status,
				amount, merchant_raw, merchant_clean, transaction_date, is_cleared
			) VALUES (
				$1, $2, 'bb-pend-40', 'BANK_FEED', 'PENDING',
				-40.00, 'BURGER BAR', 'Burger Bar', '2026-11-24', FALSE
			)
		`, wsID, acctID); err != nil {
			t.Fatalf("seed burger bar pending: %v", err)
		}

		// Case B: Walmart has 2 posted charges (-$6.23, -$11.09) + 1 disappeared pending (-$5.15).
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (
				workspace_id, account_id, external_transaction_id, origin, status,
				amount, merchant_raw, merchant_clean, transaction_date, is_cleared
			) VALUES
			($1, $2, 'wm-pend-515', 'BANK_FEED', 'PENDING', -5.15, 'Walmart200015568412816 BENTONVILLE USA', 'Walmart.com', '2026-11-24', FALSE),
			($1, $2, 'wm-post-623', 'BANK_FEED', 'POSTED',  -6.23, 'WalmartXXXXXXXXXXXXXXX XXXXXX6546 AR', 'Walmart.com', '2026-11-25', TRUE)
		`, wsID, acctID); err != nil {
			t.Fatalf("seed walmart rows: %v", err)
		}

		acts := &BankActivities{Pool: appPool}
		postedAt := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC).Unix()
		res, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
			SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
			Data: &simplefin.DataResponse{
				Accounts: []simplefin.AccountDTO{{ID: "ext-acct-retro-tip", Balance: "900.00"}},
				Transactions: []simplefin.TransactionDTO{
					{ID: "bb-post-4850", AccountID: "ext-acct-retro-tip", Posted: postedAt, Amount: "-48.50", Description: "BURGER BAR DOWNTOWN", Pending: false},
					{ID: "wm-post-623", AccountID: "ext-acct-retro-tip", Posted: postedAt, Amount: "-6.23", Description: "WalmartXXXXXXXXXXXXXXX XXXXXX6546 AR", Pending: false},
					{ID: "wm-post-1109", AccountID: "ext-acct-retro-tip", Posted: postedAt, Amount: "-11.09", Description: "WalmartXXXXXXXXXXXXXXX XXXXXX6546 AR", Pending: false},
				},
			},
		})
		if err != nil {
			t.Fatalf("PersistTransactionsActivity: %v", err)
		}
		if res.RetroactiveMergedCount != 1 || res.PrunedPendingCount != 1 {
			t.Fatalf("expected 1 retroactive merge (Burger Bar) and 1 prune (Walmart -$5.15), got %+v", res)
		}

		var bbDelta *decimal.Decimal
		if err := adminPool.QueryRow(ctx, `
			SELECT settled_delta FROM transactions WHERE external_transaction_id = 'bb-post-4850'
		`).Scan(&bbDelta); err != nil {
			t.Fatalf("query bb delta: %v", err)
		}
		if bbDelta == nil || bbDelta.StringFixed(2) != "8.50" {
			t.Fatalf("expected settled_delta 8.50, got %v", bbDelta)
		}

		var tombReason string
		if err := adminPool.QueryRow(ctx, `
			SELECT reason FROM pending_external_tombstones
			WHERE workspace_id = $1 AND external_transaction_id = 'bb-pend-40'
		`, wsID).Scan(&tombReason); err != nil {
			t.Fatalf("query bb tombstone: %v", err)
		}
		if tombReason != "MERGED" {
			t.Fatalf("expected MERGED tombstone, got %q", tombReason)
		}
	})

	t.Run("settling an ignored uncategorized pending row resets review_ignored to false", func(t *testing.T) {
		userID, wsID := provisionWorkspace(t, adminPool, appPool)
		acctID, _ := seedTestAccountAndCategory(t, adminPool, wsID, "ext-acct-ignored-settle")

		txID := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (
				id, workspace_id, account_id, external_transaction_id, origin, status,
				amount, merchant_raw, merchant_clean, transaction_date, is_cleared, review_ignored
			) VALUES (
				$1, $2, $3, 'sf-ign-pend', 'BANK_FEED', 'PENDING',
				-19.99, 'TARGET.COM BROOKLYN PARK USA', 'Target.com', '2026-11-24', FALSE, TRUE
			)
		`, txID, wsID, acctID); err != nil {
			t.Fatalf("seed ignored pending: %v", err)
		}

		acts := &BankActivities{Pool: appPool}
		postedAt := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC).Unix()
		_, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
			SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
			Data: &simplefin.DataResponse{
				Accounts: []simplefin.AccountDTO{{ID: "ext-acct-ignored-settle", Balance: "980.01"}},
				Transactions: []simplefin.TransactionDTO{
					{ID: "sf-ign-pend", AccountID: "ext-acct-ignored-settle", Posted: postedAt, Amount: "-19.99", Description: "TARGET.COM BROOKLYN PARK USA", Pending: false},
				},
			},
		})
		if err != nil {
			t.Fatalf("PersistTransactionsActivity: %v", err)
		}

		var reviewIgnored bool
		if err := adminPool.QueryRow(ctx, `SELECT review_ignored FROM transactions WHERE id = $1`, txID).Scan(&reviewIgnored); err != nil {
			t.Fatalf("query review_ignored: %v", err)
		}
		if reviewIgnored {
			t.Fatal("expected review_ignored to reset to FALSE when uncategorized pending settles to POSTED")
		}
	})
}

// countPendingAlerts counts pending_unmerged_alerts rows of a given kind for a workspace.
func countPendingAlerts(t *testing.T, adminPool *pgxpool.Pool, wsID uuid.UUID, kind string) int {
	t.Helper()
	var n int
	if err := adminPool.QueryRow(context.Background(), `
		SELECT COUNT(*) FROM pending_unmerged_alerts WHERE workspace_id = $1 AND kind = $2
	`, wsID, kind).Scan(&n); err != nil {
		t.Fatalf("count pending alerts: %v", err)
	}
	return n
}

// TestPersistTransactionsActivity_ReissuedPendingAdoptsExistingRow covers the Carters case: the
// bank drops a pending authorization and re-emits it days later under a new external id. The
// re-issue must adopt the existing dropped row in place rather than insert a duplicate, and the
// open DROPPED alert must be dismissed.
func TestPersistTransactionsActivity_ReissuedPendingAdoptsExistingRow(t *testing.T) {
	adminPool, appPool := openScopeTestDB(t)
	ctx := context.Background()

	userID, wsID := provisionWorkspace(t, adminPool, appPool)
	acctID, _ := seedTestAccountAndCategory(t, adminPool, wsID, "ext-acct-reissue")

	txID := uuid.New()
	pendDate := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO transactions (
			id, workspace_id, account_id, external_transaction_id, origin, status,
			amount, merchant_raw, merchant_clean, transaction_date, is_cleared,
			pending_missing_since, pending_missing_syncs, pending_dropped
		) VALUES (
			$1, $2, $3, 'sf-dec5', 'BANK_FEED', 'PENDING',
			-19.98, 'Carters, Inc.', 'Carters', $4, FALSE,
			NOW() - INTERVAL '2 days', 1, TRUE
		)
	`, txID, wsID, acctID, pendDate); err != nil {
		t.Fatalf("seed pending: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO pending_unmerged_alerts (
			workspace_id, account_id, transaction_id, provider, kind, merchant_name, amount, transaction_date
		) VALUES ($1, $2, $3, 'SIMPLEFIN', 'DROPPED', 'Carters', -19.98, $4)
	`, wsID, acctID, txID, pendDate); err != nil {
		t.Fatalf("seed alert: %v", err)
	}

	reissueDate := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	acts := &BankActivities{Pool: appPool}
	res, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
		SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
		Data: &simplefin.DataResponse{
			Accounts: []simplefin.AccountDTO{{ID: "ext-acct-reissue", Balance: "950.00"}},
			Transactions: []simplefin.TransactionDTO{
				{ID: "sf-dec7", AccountID: "ext-acct-reissue", TransactedAt: reissueDate.Unix(), Amount: "-19.98", Description: "Carters, Inc.", Pending: true},
			},
		},
	})
	if err != nil {
		t.Fatalf("PersistTransactionsActivity: %v", err)
	}
	if res.ReissuedMergedCount != 1 {
		t.Fatalf("ReissuedMergedCount = %d, want 1 (%+v)", res.ReissuedMergedCount, res)
	}
	if res.InsertedCount != 0 {
		t.Fatalf("InsertedCount = %d, want 0 (re-issue must not insert a duplicate)", res.InsertedCount)
	}

	var pendingCount int
	if err := adminPool.QueryRow(ctx, `
		SELECT COUNT(*) FROM transactions WHERE workspace_id = $1 AND status = 'PENDING'
	`, wsID).Scan(&pendingCount); err != nil {
		t.Fatalf("count pending: %v", err)
	}
	if pendingCount != 1 {
		t.Fatalf("expected exactly 1 pending row after re-issue adoption, got %d", pendingCount)
	}

	var extID string
	var dropped bool
	var missingSyncs int
	var rowDate time.Time
	if err := adminPool.QueryRow(ctx, `
		SELECT external_transaction_id, pending_dropped, pending_missing_syncs, transaction_date
		FROM transactions WHERE id = $1
	`, txID).Scan(&extID, &dropped, &missingSyncs, &rowDate); err != nil {
		t.Fatalf("query adopted row: %v", err)
	}
	if extID != "sf-dec7" {
		t.Fatalf("external_transaction_id = %q, want sf-dec7", extID)
	}
	if dropped || missingSyncs != 0 {
		t.Fatalf("expected dropped/missing tracking cleared, got dropped=%v syncs=%d", dropped, missingSyncs)
	}
	if rowDate.Format("2006-01-02") != "2026-12-07" {
		t.Fatalf("transaction_date = %s, want 2026-12-07", rowDate.Format("2006-01-02"))
	}

	var tombstoned bool
	if err := adminPool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM pending_external_tombstones WHERE workspace_id = $1 AND external_transaction_id = 'sf-dec5')
	`, wsID).Scan(&tombstoned); err != nil {
		t.Fatalf("query tombstone: %v", err)
	}
	if !tombstoned {
		t.Fatal("expected sf-dec5 to be tombstoned as MERGED")
	}

	var dismissed bool
	if err := adminPool.QueryRow(ctx, `
		SELECT dismissed_at IS NOT NULL FROM pending_unmerged_alerts WHERE transaction_id = $1
	`, txID).Scan(&dismissed); err != nil {
		t.Fatalf("query alert: %v", err)
	}
	if !dismissed {
		t.Fatal("expected open DROPPED alert to be dismissed on re-issue adoption")
	}
}

// TestPersistTransactionsActivity_RetroactiveMergeRunsDespiteFeedErrors verifies that an
// unrelated SimpleFIN warning no longer blocks the retroactive pending->posted merge (Step 3a),
// while the destructive prune step (3b) stays gated on a clean feed.
func TestPersistTransactionsActivity_RetroactiveMergeRunsDespiteFeedErrors(t *testing.T) {
	adminPool, appPool := openScopeTestDB(t)
	ctx := context.Background()

	userID, wsID := provisionWorkspace(t, adminPool, appPool)
	acctID, _ := seedTestAccountAndCategory(t, adminPool, wsID, "ext-acct-retro")

	postedID := uuid.New()
	pendingID := uuid.New()
	postedDate := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	pendDate := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO transactions (
			id, workspace_id, account_id, external_transaction_id, origin, status,
			amount, merchant_raw, merchant_clean, transaction_date, is_cleared
		) VALUES ($1, $2, $3, 'sf-posted', 'BANK_FEED', 'POSTED', -40.00, 'Burger Bar', 'Burger Bar', $4, TRUE)
	`, postedID, wsID, acctID, postedDate); err != nil {
		t.Fatalf("seed posted: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO transactions (
			id, workspace_id, account_id, external_transaction_id, origin, status,
			amount, merchant_raw, merchant_clean, transaction_date, is_cleared
		) VALUES ($1, $2, $3, 'sf-miss', 'BANK_FEED', 'PENDING', -40.00, 'Burger Bar', 'Burger Bar', $4, FALSE)
	`, pendingID, wsID, acctID, pendDate); err != nil {
		t.Fatalf("seed pending: %v", err)
	}

	acts := &BankActivities{Pool: appPool}
	res, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
		SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
		Data: &simplefin.DataResponse{
			Accounts:     []simplefin.AccountDTO{{ID: "ext-acct-retro", Balance: "900.00"}},
			Transactions: []simplefin.TransactionDTO{},
			Errors:       []string{"SimpleFIN is temporarily rate-limited"},
		},
	})
	if err != nil {
		t.Fatalf("PersistTransactionsActivity: %v", err)
	}
	if res.RetroactiveMergedCount != 1 {
		t.Fatalf("RetroactiveMergedCount = %d, want 1 (merge must run despite feed errors)", res.RetroactiveMergedCount)
	}

	var pendingGone bool
	if err := adminPool.QueryRow(ctx, `
		SELECT NOT EXISTS(SELECT 1 FROM transactions WHERE id = $1)
	`, pendingID).Scan(&pendingGone); err != nil {
		t.Fatalf("query pending: %v", err)
	}
	if !pendingGone {
		t.Fatal("expected missing pending row to be merged into the posted row")
	}

	// Step 3b stays gated: a feed error must not trigger destructive pruning.
	if n := countPendingAlerts(t, adminPool, wsID, "PRUNED"); n != 0 {
		t.Fatalf("expected no PRUNED alerts when the feed has errors, got %d", n)
	}
}

// TestPersistTransactionsActivity_PrunesUneditedPendingWithAlert verifies that an unedited
// missing pending row in an open month is deleted on a clean sync and a PRUNED alert records it.
func TestPersistTransactionsActivity_PrunesUneditedPendingWithAlert(t *testing.T) {
	adminPool, appPool := openScopeTestDB(t)
	ctx := context.Background()

	userID, wsID := provisionWorkspace(t, adminPool, appPool)
	acctID, _ := seedTestAccountAndCategory(t, adminPool, wsID, "ext-acct-prune")

	pendingID := uuid.New()
	pendDate := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	// Unedited: NULL merchant_clean (no manual rename), no notes/category/budget month/splits.
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO transactions (
			id, workspace_id, account_id, external_transaction_id, origin, status,
			amount, merchant_raw, merchant_clean, transaction_date, is_cleared
		) VALUES ($1, $2, $3, 'sf-prune', 'BANK_FEED', 'PENDING', -12.50, 'Corner Cafe', NULL, $4, FALSE)
	`, pendingID, wsID, acctID, pendDate); err != nil {
		t.Fatalf("seed pending: %v", err)
	}

	acts := &BankActivities{Pool: appPool}
	res, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
		SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
		Data: &simplefin.DataResponse{
			Accounts:     []simplefin.AccountDTO{{ID: "ext-acct-prune", Balance: "987.50"}},
			Transactions: []simplefin.TransactionDTO{},
		},
	})
	if err != nil {
		t.Fatalf("PersistTransactionsActivity: %v", err)
	}
	if res.PrunedPendingCount != 1 {
		t.Fatalf("PrunedPendingCount = %d, want 1", res.PrunedPendingCount)
	}

	var gone bool
	if err := adminPool.QueryRow(ctx, `
		SELECT NOT EXISTS(SELECT 1 FROM transactions WHERE id = $1)
	`, pendingID).Scan(&gone); err != nil {
		t.Fatalf("query: %v", err)
	}
	if !gone {
		t.Fatal("expected unedited pending row to be pruned")
	}

	var merchant string
	var amount decimal.Decimal
	var hasTxID bool
	if err := adminPool.QueryRow(ctx, `
		SELECT merchant_name, amount, transaction_id IS NOT NULL
		FROM pending_unmerged_alerts
		WHERE workspace_id = $1 AND kind = 'PRUNED'
	`, wsID).Scan(&merchant, &amount, &hasTxID); err != nil {
		t.Fatalf("query pruned alert: %v", err)
	}
	if merchant != "Corner Cafe" {
		t.Fatalf("pruned alert merchant = %q, want Corner Cafe", merchant)
	}
	if !amount.Equal(decimal.NewFromFloat(-12.50)) {
		t.Fatalf("pruned alert amount = %s, want -12.50", amount)
	}
	if hasTxID {
		t.Fatal("expected PRUNED alert to carry no transaction_id (the row is deleted)")
	}
}

// TestPersistTransactionsActivity_FlagsEditedPendingDroppedWithAlert verifies that a missing
// pending row carrying manual edits is kept, flagged pending_dropped, and surfaced via a DROPPED
// alert that references the retained row.
func TestPersistTransactionsActivity_FlagsEditedPendingDroppedWithAlert(t *testing.T) {
	adminPool, appPool := openScopeTestDB(t)
	ctx := context.Background()

	userID, wsID := provisionWorkspace(t, adminPool, appPool)
	acctID, catID := seedTestAccountAndCategory(t, adminPool, wsID, "ext-acct-drop")

	pendingID := uuid.New()
	pendDate := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO transactions (
			id, workspace_id, account_id, external_transaction_id, origin, status,
			amount, merchant_raw, merchant_clean, category_id, categorized_by, transaction_date, is_cleared
		) VALUES ($1, $2, $3, 'sf-drop', 'BANK_FEED', 'PENDING', -30.00, 'Office Supply', 'Office Supply', $4, 'MANUAL', $5, FALSE)
	`, pendingID, wsID, acctID, catID, pendDate); err != nil {
		t.Fatalf("seed pending: %v", err)
	}

	acts := &BankActivities{Pool: appPool}
	if _, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
		SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
		Data: &simplefin.DataResponse{
			Accounts:     []simplefin.AccountDTO{{ID: "ext-acct-drop", Balance: "970.00"}},
			Transactions: []simplefin.TransactionDTO{},
		},
	}); err != nil {
		t.Fatalf("PersistTransactionsActivity: %v", err)
	}

	var dropped bool
	var syncs int
	if err := adminPool.QueryRow(ctx, `
		SELECT pending_dropped, pending_missing_syncs FROM transactions WHERE id = $1
	`, pendingID).Scan(&dropped, &syncs); err != nil {
		t.Fatalf("query: %v", err)
	}
	if !dropped {
		t.Fatal("expected edited pending row to be flagged pending_dropped, not deleted")
	}
	if syncs != 1 {
		t.Fatalf("pending_missing_syncs = %d, want 1", syncs)
	}

	var alertTxID *uuid.UUID
	if err := adminPool.QueryRow(ctx, `
		SELECT transaction_id FROM pending_unmerged_alerts WHERE workspace_id = $1 AND kind = 'DROPPED'
	`, wsID).Scan(&alertTxID); err != nil {
		t.Fatalf("query dropped alert: %v", err)
	}
	if alertTxID == nil || *alertTxID != pendingID {
		t.Fatalf("DROPPED alert transaction_id = %v, want %v", alertTxID, pendingID)
	}
}

// TestPersistTransactionsActivity_SettleDismissesDroppedAlert verifies that settling a flagged
// pending row in place dismisses its open DROPPED alert.
func TestPersistTransactionsActivity_SettleDismissesDroppedAlert(t *testing.T) {
	adminPool, appPool := openScopeTestDB(t)
	ctx := context.Background()

	userID, wsID := provisionWorkspace(t, adminPool, appPool)
	acctID, _ := seedTestAccountAndCategory(t, adminPool, wsID, "ext-acct-settle-dismiss")

	pendingID := uuid.New()
	pendDate := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO transactions (
			id, workspace_id, account_id, external_transaction_id, origin, status,
			amount, merchant_raw, merchant_clean, transaction_date, is_cleared, pending_dropped
		) VALUES ($1, $2, $3, 'sf-settle', 'BANK_FEED', 'PENDING', -20.00, 'Gas Station', 'Gas Station', $4, FALSE, TRUE)
	`, pendingID, wsID, acctID, pendDate); err != nil {
		t.Fatalf("seed pending: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO pending_unmerged_alerts (
			workspace_id, account_id, transaction_id, provider, kind, merchant_name, amount, transaction_date
		) VALUES ($1, $2, $3, 'SIMPLEFIN', 'DROPPED', 'Gas Station', -20.00, $4)
	`, wsID, acctID, pendingID, pendDate); err != nil {
		t.Fatalf("seed alert: %v", err)
	}

	postedAt := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	acts := &BankActivities{Pool: appPool}
	if _, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
		SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
		Data: &simplefin.DataResponse{
			Accounts: []simplefin.AccountDTO{{ID: "ext-acct-settle-dismiss", Balance: "980.00"}},
			Transactions: []simplefin.TransactionDTO{
				{ID: "sf-settle", AccountID: "ext-acct-settle-dismiss", Posted: postedAt.Unix(), Amount: "-20.00", Description: "Gas Station", Pending: false},
			},
		},
	}); err != nil {
		t.Fatalf("PersistTransactionsActivity: %v", err)
	}

	var status string
	if err := adminPool.QueryRow(ctx, `SELECT status FROM transactions WHERE id = $1`, pendingID).Scan(&status); err != nil {
		t.Fatalf("query: %v", err)
	}
	if status != "POSTED" {
		t.Fatalf("status = %q, want POSTED", status)
	}

	var dismissed bool
	if err := adminPool.QueryRow(ctx, `
		SELECT dismissed_at IS NOT NULL FROM pending_unmerged_alerts WHERE transaction_id = $1
	`, pendingID).Scan(&dismissed); err != nil {
		t.Fatalf("query alert: %v", err)
	}
	if !dismissed {
		t.Fatal("expected DROPPED alert to be dismissed when the pending settles")
	}
}

// TestPersistTransactionsActivity_DroppedRowNotReAlertedAfterDismiss verifies that a row already
// flagged dropped whose alert the user dismissed is not re-alerted on later syncs, so "Dismiss
// all" stays dismissed while the row remains unresolved. The missing-counter still advances.
func TestPersistTransactionsActivity_DroppedRowNotReAlertedAfterDismiss(t *testing.T) {
	adminPool, appPool := openScopeTestDB(t)
	ctx := context.Background()

	userID, wsID := provisionWorkspace(t, adminPool, appPool)
	acctID, catID := seedTestAccountAndCategory(t, adminPool, wsID, "ext-acct-realert")

	txID := uuid.New()
	pendDate := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO transactions (
			id, workspace_id, account_id, external_transaction_id, origin, status,
			amount, merchant_raw, merchant_clean, category_id, categorized_by, transaction_date, is_cleared
		) VALUES ($1, $2, $3, 'sf-realert', 'BANK_FEED', 'PENDING', -30.00, 'Office Supply', 'Office Supply', $4, 'MANUAL', $5, FALSE)
	`, txID, wsID, acctID, catID, pendDate); err != nil {
		t.Fatalf("seed pending: %v", err)
	}

	acts := &BankActivities{Pool: appPool}
	missingFeed := func() *simplefin.DataResponse {
		return &simplefin.DataResponse{
			Accounts:     []simplefin.AccountDTO{{ID: "ext-acct-realert", Balance: "970.00"}},
			Transactions: []simplefin.TransactionDTO{},
		}
	}

	// Sync 1: flag dropped and record the alert.
	if _, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
		SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
		Data:      missingFeed(),
	}); err != nil {
		t.Fatalf("sync 1: %v", err)
	}
	var alertCount int
	if err := adminPool.QueryRow(ctx, `
		SELECT COUNT(*) FROM pending_unmerged_alerts WHERE workspace_id = $1 AND kind = 'DROPPED'
	`, wsID).Scan(&alertCount); err != nil {
		t.Fatalf("count alerts: %v", err)
	}
	if alertCount != 1 {
		t.Fatalf("sync 1: expected 1 DROPPED alert, got %d", alertCount)
	}

	// The user dismisses the alert.
	if _, err := adminPool.Exec(ctx, `
		UPDATE pending_unmerged_alerts SET dismissed_at = NOW() WHERE workspace_id = $1
	`, wsID); err != nil {
		t.Fatalf("dismiss alert: %v", err)
	}

	// Sync 2: the row is still missing. Re-flag it but do not resurrect the dismissed alert.
	if _, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
		SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
		Data:      missingFeed(),
	}); err != nil {
		t.Fatalf("sync 2: %v", err)
	}

	var openCount, syncs int
	if err := adminPool.QueryRow(ctx, `
		SELECT COUNT(*) FROM pending_unmerged_alerts
		WHERE workspace_id = $1 AND kind = 'DROPPED' AND dismissed_at IS NULL
	`, wsID).Scan(&openCount); err != nil {
		t.Fatalf("count open alerts: %v", err)
	}
	if openCount != 0 {
		t.Fatalf("sync 2: dismissed alert must not be recreated, got %d open", openCount)
	}
	if err := adminPool.QueryRow(ctx, `
		SELECT pending_missing_syncs FROM transactions WHERE id = $1
	`, txID).Scan(&syncs); err != nil {
		t.Fatalf("query syncs: %v", err)
	}
	if syncs != 2 {
		t.Fatalf("expected pending_missing_syncs to advance to 2, got %d", syncs)
	}
}

func TestPersistTransactionsActivity_MultiWalletRollupAutoEnrollAndBalanceOnly(t *testing.T) {
	adminPool, appPool := openScopeTestDB(t)
	ctx := context.Background()

	userID, wsID := provisionWorkspace(t, adminPool, appPool)
	rollupID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget, simplefin_org_key, simplefin_balance_only)
		VALUES ($1, $2, 'Coinbase', 'crypto', 0.00, FALSE, 'coinbase.com', TRUE)
	`, rollupID, wsID); err != nil {
		t.Fatalf("seed rollup account: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO simplefin_account_links (workspace_id, budget_account_id, external_account_id, external_name, org_domain, org_name, last_balance)
		VALUES ($1, $2, 'cb-btc', 'BTC Wallet', 'coinbase.com', 'Coinbase', 1000.00)
	`, wsID, rollupID); err != nil {
		t.Fatalf("seed initial link: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO simplefin_ignored_accounts (workspace_id, external_account_id, org_key)
		VALUES ($1, 'cb-ignored', 'coinbase.com')
	`, wsID); err != nil {
		t.Fatalf("seed ignored wallet: %v", err)
	}

	acts := &BankActivities{Pool: appPool}
	res, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
		SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
		Data: &simplefin.DataResponse{
			Accounts: []simplefin.AccountDTO{
				{ID: "cb-btc", Name: "BTC Wallet", Balance: "1200.50", Org: &simplefin.AccountOrgDTO{Domain: "coinbase.com", Name: "Coinbase"}},
				{ID: "cb-eth", Name: "ETH Wallet", Balance: "300.25", Org: &simplefin.AccountOrgDTO{Domain: "coinbase.com", Name: "Coinbase"}},
				{ID: "cb-ignored", Name: "Ignored Wallet", Balance: "99.00", Org: &simplefin.AccountOrgDTO{Domain: "coinbase.com", Name: "Coinbase"}},
			},
			Transactions: []simplefin.TransactionDTO{
				{ID: "tx-cb-1", AccountID: "cb-btc", Posted: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC).Unix(), Amount: "-100.00", Description: "Buy BTC", Pending: false},
			},
		},
	})
	if err != nil {
		t.Fatalf("PersistTransactionsActivity error: %v", err)
	}
	if res.SkippedBalanceOnlyCount != 1 || res.InsertedCount != 0 {
		t.Fatalf("expected SkippedBalanceOnlyCount=1 and InsertedCount=0, got %+v", res)
	}

	var summedBal decimal.Decimal
	if err := adminPool.QueryRow(ctx, `SELECT current_balance FROM accounts WHERE id = $1`, rollupID).Scan(&summedBal); err != nil {
		t.Fatalf("query rollup balance: %v", err)
	}
	if !summedBal.Equal(decimal.NewFromFloat(1500.75)) {
		t.Fatalf("summed current_balance = %s, want 1500.75", summedBal)
	}

	var linkedCount int
	if err := adminPool.QueryRow(ctx, `SELECT COUNT(*) FROM simplefin_account_links WHERE workspace_id = $1 AND budget_account_id = $2`, wsID, rollupID).Scan(&linkedCount); err != nil {
		t.Fatalf("count linked wallets: %v", err)
	}
	if linkedCount != 2 {
		t.Fatalf("linkedCount = %d, want 2 (cb-btc + auto-enrolled cb-eth, excluding cb-ignored)", linkedCount)
	}
}

// TestPersistTransactionsActivity_NewDropAfterReseenAlertsAgain verifies the inverse: a row the
// bank re-reports (clearing the dropped flag) and then drops afresh is a genuinely new event and
// gets a new open alert, so suppression never swallows a fresh drop.
func TestPersistTransactionsActivity_NewDropAfterReseenAlertsAgain(t *testing.T) {
	adminPool, appPool := openScopeTestDB(t)
	ctx := context.Background()

	userID, wsID := provisionWorkspace(t, adminPool, appPool)
	acctID, catID := seedTestAccountAndCategory(t, adminPool, wsID, "ext-acct-redrop")

	txID := uuid.New()
	pendDate := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO transactions (
			id, workspace_id, account_id, external_transaction_id, origin, status,
			amount, merchant_raw, merchant_clean, category_id, categorized_by, transaction_date, is_cleared, pending_dropped
		) VALUES ($1, $2, $3, 'sf-redrop', 'BANK_FEED', 'PENDING', -30.00, 'Office Supply', 'Office Supply', $4, 'MANUAL', $5, FALSE, TRUE)
	`, txID, wsID, acctID, catID, pendDate); err != nil {
		t.Fatalf("seed pending: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO pending_unmerged_alerts (
			workspace_id, account_id, transaction_id, provider, kind, merchant_name, amount, transaction_date, dismissed_at
		) VALUES ($1, $2, $3, 'SIMPLEFIN', 'DROPPED', 'Office Supply', -30.00, $4, NOW() - INTERVAL '1 day')
	`, wsID, acctID, txID, pendDate); err != nil {
		t.Fatalf("seed dismissed alert: %v", err)
	}

	acts := &BankActivities{Pool: appPool}

	// Sync 1: the bank re-reports the pending; Pass 1 clears the dropped flag.
	reenableDate := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	if _, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
		SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
		Data: &simplefin.DataResponse{
			Accounts: []simplefin.AccountDTO{{ID: "ext-acct-redrop", Balance: "970.00"}},
			Transactions: []simplefin.TransactionDTO{
				{ID: "sf-redrop", AccountID: "ext-acct-redrop", TransactedAt: reenableDate.Unix(), Amount: "-30.00", Description: "Office Supply", Pending: true},
			},
		},
	}); err != nil {
		t.Fatalf("sync 1: %v", err)
	}
	var dropped bool
	if err := adminPool.QueryRow(ctx, `SELECT pending_dropped FROM transactions WHERE id = $1`, txID).Scan(&dropped); err != nil {
		t.Fatalf("query dropped: %v", err)
	}
	if dropped {
		t.Fatal("expected pending_dropped to be cleared when the bank re-reports the row")
	}

	// Sync 2: the bank drops it again. A fresh open alert must be recorded.
	if _, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
		SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
		Data: &simplefin.DataResponse{
			Accounts:     []simplefin.AccountDTO{{ID: "ext-acct-redrop", Balance: "970.00"}},
			Transactions: []simplefin.TransactionDTO{},
		},
	}); err != nil {
		t.Fatalf("sync 2: %v", err)
	}
	var openCount int
	if err := adminPool.QueryRow(ctx, `
		SELECT COUNT(*) FROM pending_unmerged_alerts
		WHERE workspace_id = $1 AND kind = 'DROPPED' AND dismissed_at IS NULL
	`, wsID).Scan(&openCount); err != nil {
		t.Fatalf("count open alerts: %v", err)
	}
	if openCount != 1 {
		t.Fatalf("expected a new open DROPPED alert for the fresh drop, got %d", openCount)
	}
}

// TestPersistTransactionsActivity_CrossProviderCutoverAndAdoption verifies that after
// migrating a Plaid account to SimpleFIN with feed_cutover_date set:
//  1. Incoming POSTED SimpleFIN rows strictly before feed_cutover_date are skipped.
//  2. Overlapping POSTED rows adopt existing Plaid POSTED rows in place (preserving ID,
//     categories, splits, and notes, rewriting only the external transaction ID).
//  3. Existing Plaid PENDING rows are settled in place when SimpleFIN reports them POSTED.
func TestPersistTransactionsActivity_CrossProviderCutoverAndAdoption(t *testing.T) {
	adminPool, appPool := openScopeTestDB(t)
	ctx := context.Background()
	userID, wsID := provisionWorkspace(t, adminPool, appPool)
	acctID, catID := seedTestAccountAndCategory(t, adminPool, wsID, "ext-acct-migrate-sf")

	cutover := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	if _, err := adminPool.Exec(ctx, `
		UPDATE accounts SET feed_cutover_date = $2 WHERE id = $1
	`, acctID, cutover); err != nil {
		t.Fatalf("set feed_cutover_date: %v", err)
	}

	existingPostedID := uuid.New()
	existingPendingID := uuid.New()
	postedDate := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	pendingDate := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)

	if _, err := adminPool.Exec(ctx, `
		INSERT INTO transactions (
			id, workspace_id, account_id, external_transaction_id, origin, status,
			amount, merchant_raw, merchant_clean, category_id, categorized_by, user_notes, transaction_date, is_cleared
		) VALUES
			($1, $2, $3, 'plaid:old-posted-1', 'BANK_FEED', 'POSTED', -34.50, 'TRADER JOES #123', 'My Custom Trader Joes', $4, 'MANUAL', 'Weekly groceries', $5, TRUE),
			($6, $2, $3, 'plaid:old-pending-1', 'BANK_FEED', 'PENDING', -14.00, 'Chipotle', 'Chipotle', $4, 'MANUAL', 'Lunch', $7, FALSE)
	`, existingPostedID, wsID, acctID, catID, postedDate, existingPendingID, pendingDate); err != nil {
		t.Fatalf("seed plaid rows: %v", err)
	}

	acts := &BankActivities{Pool: appPool}
	res, err := acts.PersistTransactionsActivity(ctx, PersistTransactionsInput{
		SyncScope: temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID},
		Data: &simplefin.DataResponse{
			Accounts: []simplefin.AccountDTO{{ID: "ext-acct-migrate-sf", Balance: "900.00"}},
			Transactions: []simplefin.TransactionDTO{
				// Strictly before cutover -> skipped
				{ID: "sf-old-hist", AccountID: "ext-acct-migrate-sf", Posted: time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC).Unix(), Amount: "-99.00", Description: "Old Utility", Pending: false},
				// Inside overlap window -> adopts plaid:old-posted-1
				{ID: "sf-overlap-1", AccountID: "ext-acct-migrate-sf", Posted: time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC).Unix(), Amount: "-34.50", Description: "TRADER JOE S #123", Pending: false},
				// Settles plaid:old-pending-1
				{ID: "sf-settle-1", AccountID: "ext-acct-migrate-sf", Posted: time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC).Unix(), Amount: "-14.00", Description: "CHIPOTLE ONLINE", Pending: false},
				// Net-new transaction
				{ID: "sf-new-1", AccountID: "ext-acct-migrate-sf", Posted: time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC).Unix(), Amount: "-8.25", Description: "Blue Bottle Coffee", Pending: false},
			},
		},
	})
	if err != nil {
		t.Fatalf("PersistTransactionsActivity failed: %v", err)
	}
	if res.SkippedCutoverCount != 1 {
		t.Fatalf("SkippedCutoverCount = %d, want 1", res.SkippedCutoverCount)
	}
	if res.AdoptedCount != 1 {
		t.Fatalf("AdoptedCount = %d, want 1", res.AdoptedCount)
	}
	if res.SettledCount != 1 {
		t.Fatalf("SettledCount = %d, want 1", res.SettledCount)
	}
	if res.InsertedCount != 1 {
		t.Fatalf("InsertedCount = %d, want 1", res.InsertedCount)
	}

	var extID, clean, notes string
	var gotCatID uuid.UUID
	if err := adminPool.QueryRow(ctx, `
		SELECT external_transaction_id, merchant_clean, user_notes, category_id
		FROM transactions WHERE id = $1
	`, existingPostedID).Scan(&extID, &clean, &notes, &gotCatID); err != nil {
		t.Fatalf("query adopted row: %v", err)
	}
	if extID != "sf-overlap-1" || clean != "My Custom Trader Joes" || notes != "Weekly groceries" || gotCatID != catID {
		t.Fatalf("adopted row lost user work or external id: ext=%q clean=%q notes=%q cat=%s", extID, clean, notes, gotCatID)
	}
}

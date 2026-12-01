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

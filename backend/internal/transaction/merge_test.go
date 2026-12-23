package transaction

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func TestDeleteAndMergePendingIntegration(t *testing.T) {
	adminPool, appPool, wsID, userID := openTestDB(t)
	ctx := db.WithWorkspaceID(context.Background(), wsID)

	acctRepo := account.NewRepo()
	svc := NewService(NewRepo(), acctRepo)

	t.Run("DeleteTransaction does not adjust account balance for BANK_FEED rows", func(t *testing.T) {
		var acctID, txID uuid.UUID
		err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
			acct := &account.Account{
				WorkspaceID:    wsID,
				Name:           "Checking",
				Type:           account.Checking,
				CurrentBalance: decimal.NewFromFloat(500.00),
				IsOnBudget:     true,
			}
			if err := acctRepo.Create(ctx, tx, acct); err != nil {
				return err
			}
			acctID = acct.ID

			created, err := svc.CreateTransaction(ctx, tx, CreateSplitTransactionRequest{
				AccountID:       acctID,
				TotalAmount:     decimal.NewFromFloat(-25.00),
				MerchantRaw:     "PWP*PRIVACY 202",
				Origin:          OriginBankFeed,
				Status:          StatusPending,
				TransactionDate: time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC),
			})
			if err != nil {
				return err
			}
			txID = created.ID
			return nil
		})
		if err != nil {
			t.Fatalf("setup failed: %v", err)
		}

		// Reset balance to authoritative SimpleFIN value (500.00) and delete BANK_FEED row.
		if _, err := adminPool.Exec(ctx, `UPDATE accounts SET current_balance = 500.00 WHERE id = $1`, acctID); err != nil {
			t.Fatalf("reset balance: %v", err)
		}
		err = db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
			return svc.DeleteTransaction(ctx, tx, txID)
		})
		if err != nil {
			t.Fatalf("DeleteTransaction failed: %v", err)
		}

		var bal decimal.Decimal
		if err := adminPool.QueryRow(ctx, `SELECT current_balance FROM accounts WHERE id = $1`, acctID).Scan(&bal); err != nil {
			t.Fatalf("query balance: %v", err)
		}
		if !bal.Equal(decimal.NewFromFloat(500.00)) {
			t.Fatalf("expected BANK_FEED delete not to alter balance, got %s", bal)
		}
	})

	t.Run("DeleteTransaction blocks normal closed-month deletes but allows pending_dropped in closed month", func(t *testing.T) {
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO month_end_rollover_runs (workspace_id, source_month, target_month)
			VALUES ($1, '2026-09-01', '2026-10-01')
			ON CONFLICT DO NOTHING
		`, wsID); err != nil {
			t.Fatalf("seed closed month: %v", err)
		}

		acctID := uuid.New()
		normalClosedID := uuid.New()
		droppedClosedID := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, $2, 'Closed Test Checking', 'checking', 300.00, TRUE)
		`, acctID, wsID); err != nil {
			t.Fatalf("seed acct: %v", err)
		}
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (id, workspace_id, account_id, origin, status, amount, merchant_raw, transaction_date, is_cleared, pending_dropped)
			VALUES
			($1, $3, $4, 'BANK_FEED', 'PENDING', -10.00, 'Normal Closed Pending', '2026-09-20', FALSE, FALSE),
			($2, $3, $4, 'BANK_FEED', 'PENDING', -10.00, 'Dropped Closed Pending', '2026-09-21', FALSE, TRUE)
		`, normalClosedID, droppedClosedID, wsID, acctID); err != nil {
			t.Fatalf("seed closed pending rows: %v", err)
		}

		err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
			return svc.DeleteTransaction(ctx, tx, normalClosedID)
		})
		if !errors.Is(err, ErrMonthClosed) {
			t.Fatalf("expected ErrMonthClosed for non-dropped closed pending, got %v", err)
		}

		err = db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
			return svc.DeleteTransaction(ctx, tx, droppedClosedID)
		})
		if err != nil {
			t.Fatalf("expected dropped closed pending delete to succeed, got %v", err)
		}
	})

	t.Run("ListMergeCandidates and MergePendingTransaction transfer splits, notes, and work in closed months for dropped rows", func(t *testing.T) {
		acctID := uuid.New()
		catA := uuid.New()
		catB := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, $2, 'Merge Checking', 'checking', 800.00, TRUE)
		`, acctID, wsID); err != nil {
			t.Fatalf("seed acct: %v", err)
		}
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO categories (id, workspace_id, name, group_name, monthly_budget)
			VALUES ($1, $3, 'Hosting', 'Business', 100.00),
			       ($2, $3, 'Tools',   'Business', 100.00)
		`, catA, catB, wsID); err != nil {
			t.Fatalf("seed categories: %v", err)
		}

		pendID := uuid.New()
		postID := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (
				id, workspace_id, account_id, origin, status, amount, merchant_raw, merchant_clean,
				transaction_date, user_notes, is_cleared, pending_dropped
			) VALUES
			($1, $3, $4, 'BANK_FEED', 'PENDING', -40.00, 'AUTH 99', 'Auth', '2026-09-15', 'Team lunch', FALSE, TRUE),
			($2, $3, $4, 'BANK_FEED', 'POSTED',  -48.00, 'CAFE SETTLED', 'Cafe Settled', '2026-09-17', NULL, TRUE, FALSE)
		`, pendID, postID, wsID, acctID); err != nil {
			t.Fatalf("seed pending/posted: %v", err)
		}
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (
				workspace_id, account_id, parent_transaction_id, origin, status,
				amount, merchant_raw, category_id, transaction_date, is_cleared
			) VALUES
			($1, $2, $3, 'BANK_FEED', 'PENDING', -25.00, 'AUTH 99', $4, '2026-09-15', FALSE),
			($1, $2, $3, 'BANK_FEED', 'PENDING', -15.00, 'AUTH 99', $5, '2026-09-15', FALSE)
		`, wsID, acctID, pendID, catA, catB); err != nil {
			t.Fatalf("seed pending splits: %v", err)
		}

		var candidates []Transaction
		err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
			var txErr error
			candidates, txErr = svc.ListMergeCandidates(ctx, tx, pendID)
			return txErr
		})
		if err != nil {
			t.Fatalf("ListMergeCandidates failed: %v", err)
		}
		if len(candidates) != 1 || candidates[0].ID != postID {
			t.Fatalf("expected 1 candidate %s, got %+v", postID, candidates)
		}

		var merged *Transaction
		err = db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
			var txErr error
			merged, txErr = svc.MergePendingTransaction(ctx, tx, pendID, postID)
			return txErr
		})
		if err != nil {
			t.Fatalf("MergePendingTransaction failed: %v", err)
		}
		if merged.ID != postID {
			t.Fatalf("merged ID = %s, want %s", merged.ID, postID)
		}
		if merged.UserNotes == nil || *merged.UserNotes != "Team lunch" {
			t.Fatalf("expected user_notes 'Team lunch', got %v", merged.UserNotes)
		}
		if merged.SettledDelta == nil || merged.SettledDelta.StringFixed(2) != "8.00" {
			t.Fatalf("expected settled_delta 8.00, got %v", merged.SettledDelta)
		}
		if len(merged.Splits) != 3 {
			t.Fatalf("expected 3 splits (2 reparented + 1 -8.00 adjustment), got %d", len(merged.Splits))
		}
	})

	t.Run("migrates receipt links from pending source to posted target", func(t *testing.T) {
		var acctID, pendID, postID, receiptID uuid.UUID
		err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
			acct := &account.Account{
				WorkspaceID:    wsID,
				Name:           "Visa Receipt Merge",
				Type:           account.CreditCard,
				CurrentBalance: decimal.NewFromFloat(-100.00),
				IsOnBudget:     true,
			}
			if err := acctRepo.Create(ctx, tx, acct); err != nil {
				return err
			}
			acctID = acct.ID

			p, err := svc.CreateTransaction(ctx, tx, CreateSplitTransactionRequest{
				AccountID:       acctID,
				TotalAmount:     decimal.RequireFromString("-54.20"),
				MerchantRaw:     "AMZN Mktp",
				Origin:          OriginBankFeed,
				Status:          StatusPending,
				TransactionDate: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC),
			})
			if err != nil {
				return err
			}
			pendID = p.ID

			q, err := svc.CreateTransaction(ctx, tx, CreateSplitTransactionRequest{
				AccountID:       acctID,
				TotalAmount:     decimal.RequireFromString("-54.20"),
				MerchantRaw:     "AMAZON.COM",
				Origin:          OriginBankFeed,
				Status:          StatusPosted,
				TransactionDate: time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC),
			})
			if err != nil {
				return err
			}
			postID = q.ID

			if err := tx.QueryRow(ctx, `
				INSERT INTO receipts (workspace_id, sender_email, merchant_name, total_amount, receipt_date, status)
				VALUES ($1, 'auto-confirm@amazon.com', 'Amazon', 54.20, '2026-11-20', 'MATCHED_SINGLE')
				RETURNING id
			`, wsID).Scan(&receiptID); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `
				INSERT INTO transaction_receipt_links (transaction_id, receipt_id, workspace_id)
				VALUES ($1, $2, $3)
			`, pendID, receiptID, wsID)
			return err
		})
		if err != nil {
			t.Fatalf("setup failed: %v", err)
		}

		var merged *Transaction
		err = db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
			var txErr error
			merged, txErr = svc.MergePendingTransaction(ctx, tx, pendID, postID)
			return txErr
		})
		if err != nil {
			t.Fatalf("MergePendingTransaction failed: %v", err)
		}
		if len(merged.LinkedReceiptIDs) != 1 || merged.LinkedReceiptIDs[0] != receiptID {
			t.Fatalf("expected migrated linked_receipt_ids=[%s], got %v", receiptID, merged.LinkedReceiptIDs)
		}
	})
}

// seedPendingAlert inserts an open DROPPED alert referencing txID and returns its id.
func seedPendingAlert(t *testing.T, adminPool *pgxpool.Pool, wsID, acctID, txID uuid.UUID) uuid.UUID {
	t.Helper()
	var alertID uuid.UUID
	if err := adminPool.QueryRow(context.Background(), `
		INSERT INTO pending_unmerged_alerts (workspace_id, account_id, transaction_id, provider, kind, merchant_name, amount, transaction_date)
		VALUES ($1, $2, $3, 'SIMPLEFIN', 'DROPPED', 'Carters', -19.98, '2026-12-05')
		RETURNING id
	`, wsID, acctID, txID).Scan(&alertID); err != nil {
		t.Fatalf("seed pending alert: %v", err)
	}
	return alertID
}

func pendingAlertDismissed(t *testing.T, adminPool *pgxpool.Pool, alertID uuid.UUID) bool {
	t.Helper()
	var dismissed bool
	if err := adminPool.QueryRow(context.Background(), `
		SELECT dismissed_at IS NOT NULL FROM pending_unmerged_alerts WHERE id = $1
	`, alertID).Scan(&dismissed); err != nil {
		t.Fatalf("query pending alert: %v", err)
	}
	return dismissed
}

// TestPendingAlertAutoDismissOnResolve verifies that manually merging or deleting the pending
// transaction an alert references closes the alert, so the Budget banner stops showing it.
func TestPendingAlertAutoDismissOnResolve(t *testing.T) {
	adminPool, appPool, wsID, userID := openTestDB(t)
	ctx := db.WithWorkspaceID(context.Background(), wsID)
	svc := NewService(NewRepo(), account.NewRepo())

	seedAccount := func(t *testing.T) uuid.UUID {
		t.Helper()
		acctID := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, $2, 'Checking', 'checking', 500.00, TRUE)
		`, acctID, wsID); err != nil {
			t.Fatalf("seed account: %v", err)
		}
		return acctID
	}

	seedPending := func(t *testing.T, acctID uuid.UUID, extID string) uuid.UUID {
		t.Helper()
		txID := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (
				id, workspace_id, account_id, external_transaction_id, origin, status,
				amount, merchant_raw, merchant_clean, transaction_date, is_cleared, pending_dropped
			) VALUES ($1, $2, $3, $4, 'BANK_FEED', 'PENDING', -19.98, 'Carters, Inc.', 'Carters', '2026-12-05', FALSE, TRUE)
		`, txID, wsID, acctID, extID); err != nil {
			t.Fatalf("seed pending: %v", err)
		}
		return txID
	}

	seedPosted := func(t *testing.T, acctID uuid.UUID, extID string) uuid.UUID {
		t.Helper()
		txID := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (
				id, workspace_id, account_id, external_transaction_id, origin, status,
				amount, merchant_raw, merchant_clean, transaction_date, is_cleared
			) VALUES ($1, $2, $3, $4, 'BANK_FEED', 'POSTED', -19.98, 'Carters, Inc.', 'Carters', '2026-12-07', TRUE)
		`, txID, wsID, acctID, extID); err != nil {
			t.Fatalf("seed posted: %v", err)
		}
		return txID
	}

	t.Run("DeleteTransaction dismisses the open dropped alert", func(t *testing.T) {
		acctID := seedAccount(t)
		txID := seedPending(t, acctID, "sf-del")
		alertID := seedPendingAlert(t, adminPool, wsID, acctID, txID)

		err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
			return svc.DeleteTransaction(ctx, tx, txID)
		})
		if err != nil {
			t.Fatalf("DeleteTransaction: %v", err)
		}
		if !pendingAlertDismissed(t, adminPool, alertID) {
			t.Fatal("expected DROPPED alert to be dismissed when the pending row is deleted")
		}
	})

	t.Run("MergePendingTransaction dismisses the open dropped alert", func(t *testing.T) {
		acctID := seedAccount(t)
		pendingID := seedPending(t, acctID, "sf-merge-pend")
		postedID := seedPosted(t, acctID, "sf-merge-posted")
		alertID := seedPendingAlert(t, adminPool, wsID, acctID, pendingID)

		err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
			_, err := svc.MergePendingTransaction(ctx, tx, pendingID, postedID)
			return err
		})
		if err != nil {
			t.Fatalf("MergePendingTransaction: %v", err)
		}
		if !pendingAlertDismissed(t, adminPool, alertID) {
			t.Fatal("expected DROPPED alert to be dismissed when the pending row is merged")
		}
	})
}

// TestPendingAlertsListAndDismiss verifies the pending-alerts read and dismissal endpoints at the
// service layer, including the dismiss-all path.
func TestPendingAlertsListAndDismiss(t *testing.T) {
	adminPool, appPool, wsID, userID := openTestDB(t)
	ctx := db.WithWorkspaceID(context.Background(), wsID)
	svc := NewService(NewRepo(), account.NewRepo())

	acctID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
		VALUES ($1, $2, 'Checking', 'checking', 500.00, TRUE)
	`, acctID, wsID); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	seedAlert := func(kind, merchant string) uuid.UUID {
		var alertID uuid.UUID
		if err := adminPool.QueryRow(ctx, `
			INSERT INTO pending_unmerged_alerts (workspace_id, account_id, provider, kind, merchant_name, amount, transaction_date)
			VALUES ($1, $2, 'SIMPLEFIN', $3, $4, -10.00, '2026-12-05')
			RETURNING id
		`, wsID, acctID, kind, merchant).Scan(&alertID); err != nil {
			t.Fatalf("seed alert: %v", err)
		}
		return alertID
	}
	seedAlert("DROPPED", "Carters")
	seedAlert("PRUNED", "Corner Cafe")

	var listed []PendingAlert
	if err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		var err error
		listed, err = svc.ListPendingAlerts(ctx, tx)
		return err
	}); err != nil {
		t.Fatalf("ListPendingAlerts: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("ListPendingAlerts returned %d alerts, want 2", len(listed))
	}
	for _, a := range listed {
		if a.AccountName == nil || *a.AccountName != "Checking" {
			t.Fatalf("expected alert joined with account name, got %v", a.AccountName)
		}
	}

	// Dismiss a single alert by id.
	var targetID uuid.UUID
	for _, a := range listed {
		if a.Kind == "PRUNED" {
			targetID = a.ID
		}
	}
	var dismissed int64
	if err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		var err error
		dismissed, err = svc.DismissPendingAlerts(ctx, tx, DismissPendingAlertsRequest{ID: targetID})
		return err
	}); err != nil {
		t.Fatalf("DismissPendingAlerts(single): %v", err)
	}
	if dismissed != 1 {
		t.Fatalf("DismissPendingAlerts(single) dismissed %d, want 1", dismissed)
	}

	var remaining []PendingAlert
	if err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		var err error
		remaining, err = svc.ListPendingAlerts(ctx, tx)
		return err
	}); err != nil {
		t.Fatalf("ListPendingAlerts after single dismiss: %v", err)
	}
	if len(remaining) != 1 || remaining[0].Kind != "DROPPED" {
		t.Fatalf("expected only the DROPPED alert to remain, got %+v", remaining)
	}

	// Dismiss all clears everything active.
	var allCount int64
	if err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		var err error
		allCount, err = svc.DismissPendingAlerts(ctx, tx, DismissPendingAlertsRequest{DismissAll: true})
		return err
	}); err != nil {
		t.Fatalf("DismissPendingAlerts(all): %v", err)
	}
	if allCount != 1 {
		t.Fatalf("DismissPendingAlerts(all) dismissed %d, want 1", allCount)
	}

	var afterAll []PendingAlert
	if err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		var err error
		afterAll, err = svc.ListPendingAlerts(ctx, tx)
		return err
	}); err != nil {
		t.Fatalf("ListPendingAlerts after dismiss all: %v", err)
	}
	if len(afterAll) != 0 {
		t.Fatalf("expected no active alerts after dismiss all, got %d", len(afterAll))
	}
}

func TestMigrateReceiptLinks_UnmigratedReceiptStatusRecalculated(t *testing.T) {
	adminPool, appPool, wsID, userID := openTestDB(t)
	ctx := db.WithWorkspaceID(context.Background(), wsID)
	repo := NewRepo()

	acctID := uuid.New()
	srcTxID := uuid.New()
	dstTxID := uuid.New()
	receiptAID := uuid.New()
	receiptBID := uuid.New()

	if _, err := adminPool.Exec(ctx, `
		INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
		VALUES ($1, $2, 'Merge Link Checking', 'checking', 500.00, TRUE)
	`, acctID, wsID); err != nil {
		t.Fatalf("seed acct: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO transactions (id, workspace_id, account_id, origin, status, amount, merchant_raw, transaction_date)
		VALUES
		($1, $3, $4, 'BANK_FEED', 'PENDING', -20.00, 'STORE A', '2026-11-20'),
		($2, $3, $4, 'BANK_FEED', 'POSTED', -20.00, 'STORE A', '2026-11-21')
	`, srcTxID, dstTxID, wsID, acctID); err != nil {
		t.Fatalf("seed txs: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO receipts (id, workspace_id, merchant_name, total_amount, receipt_date, status, splits_applied, source, sender_email)
		VALUES
		($1, $3, 'Store A', 20.00, '2026-11-20', 'MATCHED_SINGLE', TRUE, 'EMAIL', 'a@example.com'),
		($2, $3, 'Store A', 20.00, '2026-11-21', 'MATCHED_SINGLE', FALSE, 'EMAIL', 'b@example.com')
	`, receiptAID, receiptBID, wsID); err != nil {
		t.Fatalf("seed receipts: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO transaction_receipt_links (transaction_id, receipt_id, workspace_id)
		VALUES ($1, $3, $5), ($2, $4, $5)
	`, srcTxID, dstTxID, receiptAID, receiptBID, wsID); err != nil {
		t.Fatalf("seed links: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO receipt_line_items (receipt_id, workspace_id, description, amount, quantity, sort_order, matched_transaction_id)
		VALUES ($1, $2, 'Item A', 20.00, 1, 0, $3)
	`, receiptAID, wsID, srcTxID); err != nil {
		t.Fatalf("seed line item: %v", err)
	}

	if err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		return repo.MigrateReceiptLinks(ctx, tx, srcTxID, dstTxID)
	}); err != nil {
		t.Fatalf("MigrateReceiptLinks failed: %v", err)
	}

	var statusA string
	var splitsA bool
	if err := adminPool.QueryRow(ctx, `SELECT status::text, splits_applied FROM receipts WHERE id = $1`, receiptAID).Scan(&statusA, &splitsA); err != nil {
		t.Fatalf("query receipt A: %v", err)
	}
	if statusA != "UNMATCHED" || splitsA {
		t.Fatalf("expected displaced receipt A to be UNMATCHED/splits_applied=false, got status=%s splits=%v", statusA, splitsA)
	}

	var matchedTx *uuid.UUID
	if err := adminPool.QueryRow(ctx, `SELECT matched_transaction_id FROM receipt_line_items WHERE receipt_id = $1`, receiptAID).Scan(&matchedTx); err != nil {
		t.Fatalf("query line item A: %v", err)
	}
	if matchedTx == nil || *matchedTx != srcTxID {
		t.Fatalf("expected unmigrated receipt A line item not to be repointed to dstTxID, got %v", matchedTx)
	}
}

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

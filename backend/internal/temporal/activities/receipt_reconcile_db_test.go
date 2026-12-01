package activities

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/notifications"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/workspace"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

type stubReceiptOrphanNotifier struct {
	calls int
	last  uuid.UUID
}

func (s *stubReceiptOrphanNotifier) EvaluateWorkspace(context.Context, uuid.UUID, uuid.UUID) (notifications.EvaluationResult, error) {
	return notifications.EvaluationResult{}, nil
}

func (s *stubReceiptOrphanNotifier) NotifyReceiptOrphaned(_ context.Context, _, _, receiptID uuid.UUID, _ string, _ *decimal.Decimal) (bool, error) {
	s.calls++
	s.last = receiptID
	return true, nil
}

func openReceiptActivityTestPools(t *testing.T) (*pgxpool.Pool, *pgxpool.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminURL := os.Getenv("DATABASE_URL")
	if adminURL == "" {
		adminURL = "postgres://postgres:postgres@localhost:5432/budgetdb?sslmode=disable"
	}
	appURL := os.Getenv("TEST_DATABASE_URL")
	if appURL == "" {
		appURL = adminURL
	}
	adminPool, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		t.Skipf("skipping db test: %v", err)
	}
	if err := adminPool.Ping(ctx); err != nil {
		adminPool.Close()
		t.Skipf("skipping db test: %v", err)
	}
	appPool, err := pgxpool.New(ctx, appURL)
	if err != nil {
		adminPool.Close()
		t.Skipf("skipping db test: %v", err)
	}
	t.Cleanup(func() {
		adminPool.Close()
		appPool.Close()
	})
	return adminPool, appPool
}

func TestReceiptActivities_MultiPackageMatch_And_OrphanPush(t *testing.T) {
	adminPool, appPool := openReceiptActivityTestPools(t)
	ctx := context.Background()

	userID := uuid.New()
	_, err := adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'Rcpt Act User', TRUE)
	`, userID, "rcpt-act-"+userID.String()[:8]+"@example.com")
	if err != nil {
		t.Fatal(err)
	}

	prov := workspace.NewProvisioner()
	wsRes, err := prov.EnsureWorkspaceProvisioned(ctx, appPool, userID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = adminPool.Exec(bg, "DELETE FROM workspaces WHERE id = $1", wsRes.WorkspaceID)
		_, _ = adminPool.Exec(bg, "DELETE FROM platform_users WHERE user_id = $1", userID)
	})

	var acctID, rcptMatchedID, rcptOrphanID, tx1ID, tx2ID uuid.UUID
	scopedCtx := db.WithWorkspaceID(ctx, wsRes.WorkspaceID)
	err = db.WithWorkspaceTx(scopedCtx, appPool, userID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO accounts (workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, 'Visa Card', 'credit_card', -100.00, TRUE)
			RETURNING id
		`, wsRes.WorkspaceID).Scan(&acctID); err != nil {
			return err
		}

		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO transactions (workspace_id, account_id, origin, status, amount, merchant_raw, merchant_clean, transaction_date)
			VALUES ($1, $2, 'BANK_FEED', 'POSTED', -30.00, 'AMZN Mktp US*1', 'Amazon', '2026-11-28')
			RETURNING id
		`, wsRes.WorkspaceID, acctID).Scan(&tx1ID); err != nil {
			return err
		}
		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO transactions (workspace_id, account_id, origin, status, amount, merchant_raw, merchant_clean, transaction_date)
			VALUES ($1, $2, 'BANK_FEED', 'POSTED', -70.00, 'AMZN Mktp US*2', 'Amazon', '2026-11-29')
			RETURNING id
		`, wsRes.WorkspaceID, acctID).Scan(&tx2ID); err != nil {
			return err
		}

		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO receipts (workspace_id, sender_email, merchant_name, total_amount, receipt_date, status, source)
			VALUES ($1, 'auto-confirm@amazon.com', 'Amazon', 100.00, '2026-11-28', 'UNMATCHED', 'EMAIL')
			RETURNING id
		`, wsRes.WorkspaceID).Scan(&rcptMatchedID); err != nil {
			return err
		}

		return tx.QueryRow(scopedCtx, `
			INSERT INTO receipts (workspace_id, sender_email, merchant_name, total_amount, receipt_date, status, source)
			VALUES ($1, 'orders@costco.com', 'Costco', 250.00, '2026-11-20', 'UNMATCHED', 'EMAIL')
			RETURNING id
		`, wsRes.WorkspaceID).Scan(&rcptOrphanID)
	})
	if err != nil {
		t.Fatalf("seed failed: %v", err)
	}

	notifier := &stubReceiptOrphanNotifier{}
	acts := &ReceiptActivities{
		Pool:                  appPool,
		NotificationEvaluator: notifier,
	}
	scope := temporalinternal.SyncScope{WorkspaceID: wsRes.WorkspaceID, UserID: userID}

	res, err := acts.TryMatchReceiptActivity(ctx, ReceiptActivityInput{SyncScope: scope, ReceiptID: rcptMatchedID})
	if err != nil {
		t.Fatalf("TryMatchReceiptActivity failed: %v", err)
	}
	if !res.Matched || res.Status != "MATCHED_MULTI" || len(res.MatchedTransactions) != 2 {
		t.Fatalf("expected MATCHED_MULTI with 2 txns, got %+v", res)
	}

	// Second receipt has no match -> MarkReceiptOrphanedActivity marks ORPHANED and triggers push.
	if err := acts.MarkReceiptOrphanedActivity(ctx, ReceiptActivityInput{SyncScope: scope, ReceiptID: rcptOrphanID}); err != nil {
		t.Fatalf("MarkReceiptOrphanedActivity failed: %v", err)
	}
	if notifier.calls != 1 || notifier.last != rcptOrphanID {
		t.Fatalf("expected 1 orphan push for %s, got calls=%d last=%s", rcptOrphanID, notifier.calls, notifier.last)
	}
}

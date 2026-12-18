package activities

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/notifications"
	"github.com/ckchessmaster/budget-app/backend/internal/receipts/parser"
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

type stubReceiptExtractor struct {
	text   string
	method string
	err    error
	calls  int
}

func (s *stubReceiptExtractor) ExtractText(_ context.Context, _ string, _ []byte) (string, string, error) {
	s.calls++
	if s.err != nil {
		return "", "", s.err
	}
	return s.text, s.method, nil
}

func TestParseReceiptActivity_PreservesOverrides_CategoryRules_And_ForceReparse(t *testing.T) {
	adminPool, appPool := openReceiptActivityTestPools(t)
	ctx := context.Background()

	userID := uuid.New()
	_, err := adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'Rcpt Parse User', TRUE)
	`, userID, "rcpt-parse-"+userID.String()[:8]+"@example.com")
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

	var rcptID, rcptErrID, catID uuid.UUID
	scopedCtx := db.WithWorkspaceID(ctx, wsRes.WorkspaceID)
	err = db.WithWorkspaceTx(scopedCtx, appPool, userID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(scopedCtx, `
			SELECT id FROM categories WHERE workspace_id = $1 ORDER BY sort_order ASC LIMIT 1
		`, wsRes.WorkspaceID).Scan(&catID); err != nil {
			return err
		}
		if _, err := tx.Exec(scopedCtx, `
			INSERT INTO categorization_rules (workspace_id, merchant_pattern, match_type, category_id, priority, is_active)
			VALUES ($1, 'Coffee', 'CONTAINS', $2, 10, TRUE)
		`, wsRes.WorkspaceID, catID); err != nil {
			return err
		}
		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO receipts (workspace_id, merchant_name, total_amount, receipt_date, status, source, sender_email)
			VALUES ($1, 'User Override Cafe', 12.34, '2026-12-01', 'UNMATCHED', 'UPLOAD', 'upload@local')
			RETURNING id
		`, wsRes.WorkspaceID).Scan(&rcptID); err != nil {
			return err
		}
		if _, err := tx.Exec(scopedCtx, `
			INSERT INTO receipt_attachments (workspace_id, receipt_id, filename, content_type, data, size_bytes)
			VALUES ($1, $2, 'receipt.jpg', 'image/jpeg', $3, 3)
		`, wsRes.WorkspaceID, rcptID, []byte("jpg")); err != nil {
			return err
		}

		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO receipts (workspace_id, merchant_name, status, source, sender_email)
			VALUES ($1, '', 'UNMATCHED', 'UPLOAD', 'upload@local')
			RETURNING id
		`, wsRes.WorkspaceID).Scan(&rcptErrID); err != nil {
			return err
		}
		_, err := tx.Exec(scopedCtx, `
			INSERT INTO receipt_attachments (workspace_id, receipt_id, filename, content_type, data, size_bytes)
			VALUES ($1, $2, 'bad.jpg', 'image/jpeg', $3, 3)
		`, wsRes.WorkspaceID, rcptErrID, []byte("jpg"))
		return err
	})
	if err != nil {
		t.Fatalf("seed failed: %v", err)
	}

	scope := temporalinternal.SyncScope{WorkspaceID: wsRes.WorkspaceID, UserID: userID}

	// 1. Initial parse preserves user overrides and applies category rules to line items.
	ext1 := &stubReceiptExtractor{
		text:   "Corner Bakery\n2026-11-15\nCoffee Beans $8.50\nTotal $9.99",
		method: "ocr_image",
	}
	acts := &ReceiptActivities{Pool: appPool, Extractor: ext1}
	if err := acts.ParseReceiptActivity(ctx, ReceiptActivityInput{SyncScope: scope, ReceiptID: rcptID}); err != nil {
		t.Fatalf("ParseReceiptActivity initial failed: %v", err)
	}
	if ext1.calls != 1 {
		t.Fatalf("expected 1 OCR call, got %d", ext1.calls)
	}

	var merchant, parseMethod string
	var total decimal.Decimal
	var rcptDate time.Time
	var suggestedCatID *uuid.UUID
	err = db.WithWorkspaceTx(scopedCtx, appPool, userID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(scopedCtx, `
			SELECT merchant_name, total_amount, receipt_date, parse_method
			FROM receipts WHERE id = $1
		`, rcptID).Scan(&merchant, &total, &rcptDate, &parseMethod); err != nil {
			return err
		}
		return tx.QueryRow(scopedCtx, `
			SELECT suggested_category_id FROM receipt_line_items WHERE receipt_id = $1 LIMIT 1
		`, rcptID).Scan(&suggestedCatID)
	})
	if err != nil {
		t.Fatalf("query after initial parse: %v", err)
	}
	if merchant != "User Override Cafe" || !total.Equal(decimal.NewFromFloat(12.34)) || rcptDate.Format("2006-01-02") != "2026-12-01" {
		t.Fatalf("user overrides were not preserved: merchant=%q total=%s date=%s", merchant, total, rcptDate.Format("2006-01-02"))
	}
	if parseMethod != "ocr_image" {
		t.Fatalf("parse_method = %q, want ocr_image", parseMethod)
	}
	if suggestedCatID == nil || *suggestedCatID != catID {
		t.Fatalf("expected suggested_category_id=%s, got %v", catID, suggestedCatID)
	}

	// 2. ErrOCRUnavailable persists parse_error = 'ocr_unavailable' and returns nil.
	actsErr := &ReceiptActivities{
		Pool:      appPool,
		Extractor: &stubReceiptExtractor{err: parser.ErrOCRUnavailable},
	}
	if err := actsErr.ParseReceiptActivity(ctx, ReceiptActivityInput{SyncScope: scope, ReceiptID: rcptErrID}); err != nil {
		t.Fatalf("expected nil on ErrOCRUnavailable, got %v", err)
	}
	var parseErrCol *string
	err = db.WithWorkspaceTx(scopedCtx, appPool, userID, func(tx pgx.Tx) error {
		return tx.QueryRow(scopedCtx, `SELECT parse_error FROM receipts WHERE id = $1`, rcptErrID).Scan(&parseErrCol)
	})
	if err != nil {
		t.Fatalf("query parse_error: %v", err)
	}
	if parseErrCol == nil || *parseErrCol != "ocr_unavailable" {
		t.Fatalf("parse_error = %v, want ocr_unavailable", parseErrCol)
	}

	// 3. ForceReparse: true overwrites parsed fields and refreshes raw_text.
	ext2 := &stubReceiptExtractor{
		text:   "Target\n2026-12-05\nSoap $5.00\nTotal $25.50",
		method: "ocr_image",
	}
	actsForce := &ReceiptActivities{Pool: appPool, Extractor: ext2}
	if err := actsForce.ParseReceiptActivity(ctx, ReceiptActivityInput{SyncScope: scope, ReceiptID: rcptID, ForceReparse: true}); err != nil {
		t.Fatalf("ParseReceiptActivity force reparse failed: %v", err)
	}
	var rawText string
	err = db.WithWorkspaceTx(scopedCtx, appPool, userID, func(tx pgx.Tx) error {
		return tx.QueryRow(scopedCtx, `
			SELECT merchant_name, total_amount, raw_text FROM receipts WHERE id = $1
		`, rcptID).Scan(&merchant, &total, &rawText)
	})
	if err != nil {
		t.Fatalf("query after force reparse: %v", err)
	}
	if merchant != "Target" || !total.Equal(decimal.NewFromFloat(25.50)) {
		t.Fatalf("ForceReparse did not overwrite fields: merchant=%q total=%s", merchant, total)
	}
	if rawText != ext2.text {
		t.Fatalf("raw_text = %q, want %q", rawText, ext2.text)
	}
}

package receipts

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/transaction"
	"github.com/ckchessmaster/budget-app/backend/internal/workspace"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type recordingReconcileWF struct {
	started  []uuid.UUID
	reparse  []uuid.UUID
	resolved []uuid.UUID
}

func (r *recordingReconcileWF) StartReconcile(_ context.Context, scope temporalinternal.SyncScope, receiptID uuid.UUID) (string, error) {
	r.started = append(r.started, receiptID)
	return temporalinternal.ReceiptReconcileWorkflowID(scope.WorkspaceID, receiptID), nil
}

func (r *recordingReconcileWF) StartReparse(_ context.Context, scope temporalinternal.SyncScope, receiptID uuid.UUID) (string, error) {
	r.reparse = append(r.reparse, receiptID)
	return temporalinternal.ReceiptReparseWorkflowID(scope.WorkspaceID, receiptID, 1), nil
}

func (r *recordingReconcileWF) SignalResolved(_ context.Context, _ temporalinternal.SyncScope, receiptID uuid.UUID) error {
	r.resolved = append(r.resolved, receiptID)
	return nil
}

func TestReceiptActions_Link_ApplySplits_Convert_Dismiss_And_RBAC(t *testing.T) {
	adminPool, appPool := openReceiptsTestPools(t)
	ctx := context.Background()

	u1, u2, uReadOnly := uuid.New(), uuid.New(), uuid.New()
	_, err := adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'Owner 1', TRUE),
		       ($3, $4, 'Owner 2', TRUE),
		       ($5, $6, 'Viewer', TRUE)
	`, u1, "act-u1-"+u1.String()[:8]+"@example.com",
		u2, "act-u2-"+u2.String()[:8]+"@example.com",
		uReadOnly, "act-ro-"+uReadOnly.String()[:8]+"@example.com")
	if err != nil {
		t.Fatal(err)
	}

	prov := workspace.NewProvisioner()
	ws1Res, err := prov.EnsureWorkspaceProvisioned(ctx, appPool, u1)
	if err != nil {
		t.Fatal(err)
	}
	ws2Res, err := prov.EnsureWorkspaceProvisioned(ctx, appPool, u2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO workspace_members (workspace_id, user_id, role)
		VALUES ($1, $2, 'read_only')
	`, ws1Res.WorkspaceID, uReadOnly); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		bg := context.Background()
		_, _ = adminPool.Exec(bg, "DELETE FROM workspaces WHERE id IN ($1, $2)", ws1Res.WorkspaceID, ws2Res.WorkspaceID)
		_, _ = adminPool.Exec(bg, "DELETE FROM platform_users WHERE user_id IN ($1, $2, $3)", u1, u2, uReadOnly)
	})

	var acctID, cat1ID, cat2ID, openTxID, closedTxID uuid.UUID
	scopedCtx := db.WithWorkspaceID(ctx, ws1Res.WorkspaceID)
	err = db.WithWorkspaceTx(scopedCtx, appPool, u1, func(tx pgx.Tx) error {
		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO accounts (workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, 'Checking', 'checking', 1000.00, TRUE)
			RETURNING id
		`, ws1Res.WorkspaceID).Scan(&acctID); err != nil {
			return err
		}
		rows, err := tx.Query(scopedCtx, `SELECT id FROM categories WHERE workspace_id = $1 ORDER BY sort_order ASC LIMIT 2`, ws1Res.WorkspaceID)
		if err != nil {
			return err
		}
		var cats []uuid.UUID
		for rows.Next() {
			var id uuid.UUID
			if sErr := rows.Scan(&id); sErr != nil {
				rows.Close()
				return sErr
			}
			cats = append(cats, id)
		}
		rows.Close()
		cat1ID, cat2ID = cats[0], cats[1]

		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO transactions (workspace_id, account_id, origin, status, amount, merchant_raw, merchant_clean, transaction_date)
			VALUES ($1, $2, 'BANK_FEED', 'POSTED', -50.00, 'AMAZON MKTPL', 'Amazon', '2026-11-20')
			RETURNING id
		`, ws1Res.WorkspaceID, acctID).Scan(&openTxID); err != nil {
			return err
		}

		// Seed a closed month and transaction in 2026-09-01 to verify 409 ErrMonthClosed on apply-splits.
		if _, err := tx.Exec(scopedCtx, `
			INSERT INTO month_end_rollover_runs (workspace_id, source_month, target_month)
			VALUES ($1, '2026-09-01', '2026-10-01')
		`, ws1Res.WorkspaceID); err != nil {
			return err
		}
		return tx.QueryRow(scopedCtx, `
			INSERT INTO transactions (workspace_id, account_id, origin, status, amount, merchant_raw, merchant_clean, transaction_date)
			VALUES ($1, $2, 'BANK_FEED', 'POSTED', -25.00, 'TARGET', 'Target', '2026-09-15')
			RETURNING id
		`, ws1Res.WorkspaceID, acctID).Scan(&closedTxID)
	})
	if err != nil {
		t.Fatalf("seed failed: %v", err)
	}

	wfRec := &recordingReconcileWF{}
	txSvc := transaction.NewService(transaction.NewRepo(), account.NewRepo())
	h := NewHandler(appPool, Config{Enabled: true, WebhookSecret: "s", Domain: "d"}).
		WithTransactionService(txSvc).
		WithReconcileWorkflow(wfRec)

	r := chi.NewRouter()
	r.Group(func(ws chi.Router) {
		ws.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				uid, _ := uuid.Parse(r.Header.Get("X-Test-User"))
				next.ServeHTTP(w, r.WithContext(withUserCtx(r.Context(), uid)))
			})
		})
		ws.Use(middleware.RequireWorkspace(appPool, prov))
		RegisterWorkspaceRoutes(ws, h)
	})

	doReq := func(user uuid.UUID, wsID uuid.UUID, method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-User", user.String())
		req.Header.Set("X-Workspace-ID", wsID.String())
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// 1. Create receipt -> triggers StartReconcile, then POST /match matches openTxID.
	createRec := doReq(u1, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts", CreateReceiptRequest{
		MerchantName: "Amazon",
		ReceiptDate:  "2026-11-20",
		TotalAmount:  ptrDec(decimal.RequireFromString("50.00")),
		LineItems: []LineItemInput{
			{Description: "Item A", Amount: decimal.RequireFromString("30.00")},
			{Description: "Item B", Amount: decimal.RequireFromString("20.00")},
		},
	})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create failed: %d %s", createRec.Code, createRec.Body.String())
	}
	var rcpt ReceiptDetailDTO
	_ = json.Unmarshal(createRec.Body.Bytes(), &rcpt)
	if len(wfRec.started) != 1 || wfRec.started[0] != rcpt.ID {
		t.Fatalf("expected StartReconcile called for %s, got %v", rcpt.ID, wfRec.started)
	}

	matchRec := doReq(u1, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts/"+rcpt.ID.String()+"/match", nil)
	if matchRec.Code != http.StatusOK {
		t.Fatalf("match failed: %d %s", matchRec.Code, matchRec.Body.String())
	}
	_ = json.Unmarshal(matchRec.Body.Bytes(), &rcpt)
	if rcpt.Status != "MATCHED_SINGLE" || len(rcpt.LinkedTransactionIDs) != 1 || rcpt.LinkedTransactionIDs[0] != openTxID {
		t.Fatalf("expected MATCHED_SINGLE linked to %s, got status=%s links=%v", openTxID, rcpt.Status, rcpt.LinkedTransactionIDs)
	}

	// 2. Apply splits with sum mismatch -> 400; valid splits -> 200 and marks splits_applied.
	badSplitRec := doReq(u1, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts/"+rcpt.ID.String()+"/apply-splits", ApplyReceiptSplitsRequest{
		Assignments: []TransactionSplitAssignment{{
			TransactionID: openTxID,
			Splits: []SplitAssignmentItem{
				{Amount: decimal.RequireFromString("-25.00"), CategoryID: &cat1ID},
				{Amount: decimal.RequireFromString("-20.00"), CategoryID: &cat2ID},
			},
		}},
	})
	if badSplitRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on split sum mismatch, got %d: %s", badSplitRec.Code, badSplitRec.Body.String())
	}

	goodSplitRec := doReq(u1, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts/"+rcpt.ID.String()+"/apply-splits", ApplyReceiptSplitsRequest{
		Assignments: []TransactionSplitAssignment{{
			TransactionID: openTxID,
			Splits: []SplitAssignmentItem{
				{Amount: decimal.RequireFromString("-30.00"), CategoryID: &cat1ID, UserNotes: "Item A"},
				{Amount: decimal.RequireFromString("-20.00"), CategoryID: &cat2ID, UserNotes: "Item B"},
			},
		}},
	})
	if goodSplitRec.Code != http.StatusOK {
		t.Fatalf("apply-splits expected 200, got %d: %s", goodSplitRec.Code, goodSplitRec.Body.String())
	}
	_ = json.Unmarshal(goodSplitRec.Body.Bytes(), &rcpt)
	if !rcpt.SplitsApplied {
		t.Fatal("expected splits_applied = true")
	}

	// 3. Link & apply-splits on closed month transaction returns 409 Conflict.
	closedRcptRec := doReq(u1, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts", CreateReceiptRequest{
		MerchantName: "Target",
		ReceiptDate:  "2026-09-15",
		TotalAmount:  ptrDec(decimal.RequireFromString("25.00")),
	})
	var closedRcpt ReceiptDetailDTO
	_ = json.Unmarshal(closedRcptRec.Body.Bytes(), &closedRcpt)

	linkRec := doReq(u1, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts/"+closedRcpt.ID.String()+"/link", LinkReceiptRequest{
		TransactionIDs: []uuid.UUID{closedTxID},
	})
	if linkRec.Code != http.StatusOK {
		t.Fatalf("link expected 200, got %d: %s", linkRec.Code, linkRec.Body.String())
	}
	closedApplyRec := doReq(u1, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts/"+closedRcpt.ID.String()+"/apply-splits", ApplyReceiptSplitsRequest{
		Assignments: []TransactionSplitAssignment{{
			TransactionID: closedTxID,
			CategoryID:    &cat1ID,
		}},
	})
	if closedApplyRec.Code != http.StatusConflict {
		t.Fatalf("closed month apply-splits expected 409, got %d: %s", closedApplyRec.Code, closedApplyRec.Body.String())
	}

	// 4. Convert to manual transaction creates MANUAL_OFFLINE transaction and marks receipt MANUAL.
	manualRcptRec := doReq(u1, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts", CreateReceiptRequest{
		MerchantName: "Local Bakery",
		ReceiptDate:  time.Now().UTC().Format("2006-01-02"),
		TotalAmount:  ptrDec(decimal.RequireFromString("18.50")),
	})
	var manualRcpt ReceiptDetailDTO
	_ = json.Unmarshal(manualRcptRec.Body.Bytes(), &manualRcpt)

	convRec := doReq(u1, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts/"+manualRcpt.ID.String()+"/convert", ConvertReceiptRequest{
		AccountID:  acctID,
		CategoryID: &cat1ID,
	})
	if convRec.Code != http.StatusCreated {
		t.Fatalf("convert expected 201, got %d: %s", convRec.Code, convRec.Body.String())
	}
	var convResp struct {
		Receipt     ReceiptDetailDTO        `json:"receipt"`
		Transaction transaction.Transaction `json:"transaction"`
	}
	_ = json.Unmarshal(convRec.Body.Bytes(), &convResp)
	if convResp.Receipt.Status != "MANUAL" || len(convResp.Receipt.LinkedTransactionIDs) != 1 || convResp.Transaction.Amount.StringFixed(2) != "-18.50" {
		t.Fatalf("unexpected convert response: %+v", convResp)
	}

	// 5. read_only member gets 403 on dismiss; ws2 gets 404; owner gets 200 DISMISSED.
	roDismiss := doReq(uReadOnly, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts/"+manualRcpt.ID.String()+"/dismiss", nil)
	if roDismiss.Code != http.StatusForbidden {
		t.Fatalf("read_only dismiss expected 403, got %d", roDismiss.Code)
	}
	xTenantDismiss := doReq(u2, ws2Res.WorkspaceID, http.MethodPost, "/api/v1/receipts/"+manualRcpt.ID.String()+"/dismiss", nil)
	if xTenantDismiss.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant dismiss expected 404, got %d", xTenantDismiss.Code)
	}
	ownerDismiss := doReq(u1, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts/"+closedRcpt.ID.String()+"/dismiss", nil)
	if ownerDismiss.Code != http.StatusOK {
		t.Fatalf("owner dismiss expected 200, got %d: %s", ownerDismiss.Code, ownerDismiss.Body.String())
	}

	// 6. KeepExistingCategories: 400 on unmatched, 403 for read_only, 404 cross-tenant, 200 on matched without modifying transaction.
	unmatchedKeep := doReq(u1, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts/"+manualRcpt.ID.String()+"/keep-existing", nil)
	if unmatchedKeep.Code != http.StatusBadRequest {
		t.Fatalf("keep-existing on unmatched receipt expected 400, got %d: %s", unmatchedKeep.Code, unmatchedKeep.Body.String())
	}

	var keepTxID uuid.UUID
	err = db.WithWorkspaceTx(scopedCtx, appPool, u1, func(tx pgx.Tx) error {
		return tx.QueryRow(scopedCtx, `
			INSERT INTO transactions (workspace_id, account_id, origin, status, amount, merchant_raw, merchant_clean, category_id, needs_review, transaction_date)
			VALUES ($1, $2, 'BANK_FEED', 'POSTED', -35.00, 'KEEP STORE', 'Keep Store', $3, FALSE, '2026-11-21')
			RETURNING id
		`, ws1Res.WorkspaceID, acctID, cat1ID).Scan(&keepTxID)
	})
	if err != nil {
		t.Fatalf("seed categorized transaction for keep-existing failed: %v", err)
	}

	keepCreateRec := doReq(u1, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts", CreateReceiptRequest{
		MerchantName: "Keep Store",
		ReceiptDate:  "2026-11-21",
		TotalAmount:  ptrDec(decimal.RequireFromString("35.00")),
	})
	if keepCreateRec.Code != http.StatusCreated {
		t.Fatalf("create keep-existing receipt failed: %d %s", keepCreateRec.Code, keepCreateRec.Body.String())
	}
	var matchedRcpt ReceiptDetailDTO
	_ = json.Unmarshal(keepCreateRec.Body.Bytes(), &matchedRcpt)

	keepLinkRec := doReq(u1, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts/"+matchedRcpt.ID.String()+"/link", LinkReceiptRequest{
		TransactionIDs: []uuid.UUID{keepTxID},
	})
	if keepLinkRec.Code != http.StatusOK {
		t.Fatalf("link keep-existing receipt failed: %d %s", keepLinkRec.Code, keepLinkRec.Body.String())
	}

	roKeep := doReq(uReadOnly, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts/"+matchedRcpt.ID.String()+"/keep-existing", nil)
	if roKeep.Code != http.StatusForbidden {
		t.Fatalf("read_only keep-existing expected 403, got %d", roKeep.Code)
	}
	xTenantKeep := doReq(u2, ws2Res.WorkspaceID, http.MethodPost, "/api/v1/receipts/"+matchedRcpt.ID.String()+"/keep-existing", nil)
	if xTenantKeep.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant keep-existing expected 404, got %d", xTenantKeep.Code)
	}
	ownerKeep := doReq(u1, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts/"+matchedRcpt.ID.String()+"/keep-existing", nil)
	if ownerKeep.Code != http.StatusOK {
		t.Fatalf("owner keep-existing expected 200, got %d: %s", ownerKeep.Code, ownerKeep.Body.String())
	}
	var keptResp ReceiptDetailDTO
	_ = json.Unmarshal(ownerKeep.Body.Bytes(), &keptResp)
	if !keptResp.SplitsApplied || keptResp.Status != "MATCHED_SINGLE" {
		t.Fatalf("unexpected keep-existing response: %+v", keptResp)
	}
	var txCatAfter uuid.UUID
	err = db.WithWorkspaceTx(scopedCtx, appPool, u1, func(tx pgx.Tx) error {
		return tx.QueryRow(scopedCtx, `SELECT category_id FROM transactions WHERE id = $1`, keepTxID).Scan(&txCatAfter)
	})
	if err != nil || txCatAfter != cat1ID {
		t.Fatalf("expected transaction category to remain %s, got %s (err=%v)", cat1ID, txCatAfter, err)
	}
}

func ptrDec(d decimal.Decimal) *decimal.Decimal {
	return &d
}

func TestTryMatchReceiptTx_AutoCategorizesUnambiguousSuggestionOnly(t *testing.T) {
	adminPool, appPool := openReceiptsTestPools(t)
	ctx := context.Background()

	u := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'Matcher Tester', TRUE)
	`, u, "match-autocat-"+u.String()[:8]+"@example.com"); err != nil {
		t.Fatal(err)
	}

	prov := workspace.NewProvisioner()
	wsRes, err := prov.EnsureWorkspaceProvisioned(ctx, appPool, u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = adminPool.Exec(bg, "DELETE FROM workspaces WHERE id = $1", wsRes.WorkspaceID)
		_, _ = adminPool.Exec(bg, "DELETE FROM platform_users WHERE user_id = $1", u)
	})

	scopedCtx := db.WithWorkspaceID(ctx, wsRes.WorkspaceID)
	var acctID, cat1ID, cat2ID uuid.UUID
	var txUnambig, txNoSug, txMultiSug, txPreCat uuid.UUID

	err = db.WithWorkspaceTx(scopedCtx, appPool, u, func(tx pgx.Tx) error {
		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO accounts (workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, 'Checking', 'checking', 1000.00, TRUE)
			RETURNING id
		`, wsRes.WorkspaceID).Scan(&acctID); err != nil {
			return err
		}
		rows, err := tx.Query(scopedCtx, `SELECT id FROM categories WHERE workspace_id = $1 ORDER BY sort_order ASC LIMIT 2`, wsRes.WorkspaceID)
		if err != nil {
			return err
		}
		var cats []uuid.UUID
		for rows.Next() {
			var id uuid.UUID
			if sErr := rows.Scan(&id); sErr != nil {
				rows.Close()
				return sErr
			}
			cats = append(cats, id)
		}
		rows.Close()
		cat1ID, cat2ID = cats[0], cats[1]

		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO transactions (workspace_id, account_id, origin, status, amount, merchant_raw, merchant_clean, transaction_date)
			VALUES ($1, $2, 'BANK_FEED', 'POSTED', -25.00, 'AMAZON MKTPL', 'Amazon', '2026-11-10')
			RETURNING id
		`, wsRes.WorkspaceID, acctID).Scan(&txUnambig); err != nil {
			return err
		}
		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO transactions (workspace_id, account_id, origin, status, amount, merchant_raw, merchant_clean, transaction_date)
			VALUES ($1, $2, 'BANK_FEED', 'POSTED', -35.00, 'AMAZON MKTPL', 'Amazon', '2026-11-11')
			RETURNING id
		`, wsRes.WorkspaceID, acctID).Scan(&txNoSug); err != nil {
			return err
		}
		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO transactions (workspace_id, account_id, origin, status, amount, merchant_raw, merchant_clean, transaction_date)
			VALUES ($1, $2, 'BANK_FEED', 'POSTED', -45.00, 'AMAZON MKTPL', 'Amazon', '2026-11-12')
			RETURNING id
		`, wsRes.WorkspaceID, acctID).Scan(&txMultiSug); err != nil {
			return err
		}
		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO transactions (workspace_id, account_id, origin, status, amount, merchant_raw, merchant_clean, transaction_date, category_id, categorized_by)
			VALUES ($1, $2, 'BANK_FEED', 'POSTED', -55.00, 'AMAZON MKTPL', 'Amazon', '2026-11-13', $3, 'MANUAL')
			RETURNING id
		`, wsRes.WorkspaceID, acctID, cat2ID).Scan(&txPreCat); err != nil {
			return err
		}

		// Case 1: Single unambiguous suggested_category_id -> auto-categorize with needs_review = TRUE
		var r1 uuid.UUID
		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO receipts (workspace_id, merchant_name, total_amount, receipt_date, status, source, sender_email)
			VALUES ($1, 'Amazon', 25.00, '2026-11-10', 'UNMATCHED', 'EMAIL', 'auto@amazon.com')
			RETURNING id
		`, wsRes.WorkspaceID).Scan(&r1); err != nil {
			return err
		}
		if _, err := tx.Exec(scopedCtx, `
			INSERT INTO receipt_line_items (receipt_id, workspace_id, description, amount, quantity, sort_order, suggested_category_id)
			VALUES ($1, $2, 'Paper Towels', 25.00, 1, 0, $3)
		`, r1, wsRes.WorkspaceID, cat1ID); err != nil {
			return err
		}
		if _, _, err := TryMatchReceiptTx(scopedCtx, tx, wsRes.WorkspaceID, r1); err != nil {
			return err
		}

		// Case 2: No suggested category -> stays uncategorized, needs_review = FALSE
		var r2 uuid.UUID
		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO receipts (workspace_id, merchant_name, total_amount, receipt_date, status, source, sender_email)
			VALUES ($1, 'Amazon', 35.00, '2026-11-11', 'UNMATCHED', 'EMAIL', 'auto@amazon.com')
			RETURNING id
		`, wsRes.WorkspaceID).Scan(&r2); err != nil {
			return err
		}
		if _, err := tx.Exec(scopedCtx, `
			INSERT INTO receipt_line_items (receipt_id, workspace_id, description, amount, quantity, sort_order)
			VALUES ($1, $2, 'Mystery Box', 35.00, 1, 0)
		`, r2, wsRes.WorkspaceID); err != nil {
			return err
		}
		if _, _, err := TryMatchReceiptTx(scopedCtx, tx, wsRes.WorkspaceID, r2); err != nil {
			return err
		}

		// Case 3: Multiple distinct suggested categories -> stays uncategorized, needs_review = FALSE
		var r3 uuid.UUID
		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO receipts (workspace_id, merchant_name, total_amount, receipt_date, status, source, sender_email)
			VALUES ($1, 'Amazon', 45.00, '2026-11-12', 'UNMATCHED', 'EMAIL', 'auto@amazon.com')
			RETURNING id
		`, wsRes.WorkspaceID).Scan(&r3); err != nil {
			return err
		}
		if _, err := tx.Exec(scopedCtx, `
			INSERT INTO receipt_line_items (receipt_id, workspace_id, description, amount, quantity, sort_order, suggested_category_id)
			VALUES ($1, $2, 'Item A', 20.00, 1, 0, $3),
			       ($1, $2, 'Item B', 25.00, 1, 1, $4)
		`, r3, wsRes.WorkspaceID, cat1ID, cat2ID); err != nil {
			return err
		}
		if _, _, err := TryMatchReceiptTx(scopedCtx, tx, wsRes.WorkspaceID, r3); err != nil {
			return err
		}

		// Case 4: Pre-categorized transaction + unambiguous suggestion -> preserves existing category & needs_review = FALSE
		var r4 uuid.UUID
		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO receipts (workspace_id, merchant_name, total_amount, receipt_date, status, source, sender_email)
			VALUES ($1, 'Amazon', 55.00, '2026-11-13', 'UNMATCHED', 'EMAIL', 'auto@amazon.com')
			RETURNING id
		`, wsRes.WorkspaceID).Scan(&r4); err != nil {
			return err
		}
		if _, err := tx.Exec(scopedCtx, `
			INSERT INTO receipt_line_items (receipt_id, workspace_id, description, amount, quantity, sort_order, suggested_category_id)
			VALUES ($1, $2, 'Widget', 55.00, 1, 0, $3)
		`, r4, wsRes.WorkspaceID, cat1ID); err != nil {
			return err
		}
		_, _, err = TryMatchReceiptTx(scopedCtx, tx, wsRes.WorkspaceID, r4)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	checkTx := func(id uuid.UUID, wantCat *uuid.UUID, wantBy *string, wantReview bool, label string) {
		t.Helper()
		var gotCat *uuid.UUID
		var gotBy *string
		var gotReview bool
		if err := adminPool.QueryRow(ctx, `SELECT category_id, categorized_by::text, needs_review FROM transactions WHERE id = $1`, id).Scan(&gotCat, &gotBy, &gotReview); err != nil {
			t.Fatalf("%s: query tx: %v", label, err)
		}
		if (wantCat == nil) != (gotCat == nil) || (wantCat != nil && *wantCat != *gotCat) {
			t.Fatalf("%s: category_id = %v, want %v", label, gotCat, wantCat)
		}
		if (wantBy == nil) != (gotBy == nil) || (wantBy != nil && *wantBy != *gotBy) {
			t.Fatalf("%s: categorized_by = %v, want %v", label, gotBy, wantBy)
		}
		if gotReview != wantReview {
			t.Fatalf("%s: needs_review = %v, want %v", label, gotReview, wantReview)
		}
	}

	ruleStr := "RULE"
	manualStr := "MANUAL"
	checkTx(txUnambig, &cat1ID, &ruleStr, true, "unambiguous")
	checkTx(txNoSug, nil, &manualStr, false, "no-suggestion")
	checkTx(txMultiSug, nil, &manualStr, false, "multi-suggestion")
	checkTx(txPreCat, &cat2ID, &manualStr, false, "pre-categorized")
}

func TestReceiptUnlinkAndRejectedMatches(t *testing.T) {
	adminPool, appPool := openReceiptsTestPools(t)
	ctx := context.Background()

	u1 := uuid.New()
	_, err := adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'Owner 1', TRUE)
	`, u1, "unlink-u1-"+u1.String()[:8]+"@example.com")
	if err != nil {
		t.Fatal(err)
	}

	prov := workspace.NewProvisioner()
	wsRes, err := prov.EnsureWorkspaceProvisioned(ctx, appPool, u1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = adminPool.Exec(bg, "DELETE FROM workspaces WHERE id = $1", wsRes.WorkspaceID)
		_, _ = adminPool.Exec(bg, "DELETE FROM platform_users WHERE user_id = $1", u1)
	})

	var acctID, tx1ID, tx2ID, receipt1ID, receipt2ID uuid.UUID
	scopedCtx := db.WithWorkspaceID(ctx, wsRes.WorkspaceID)
	err = db.WithWorkspaceTx(scopedCtx, appPool, u1, func(tx pgx.Tx) error {
		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO accounts (workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, 'Checking', 'checking', 1000.00, TRUE)
			RETURNING id
		`, wsRes.WorkspaceID).Scan(&acctID); err != nil {
			return err
		}
		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO transactions (workspace_id, account_id, origin, status, amount, merchant_raw, merchant_clean, transaction_date)
			VALUES ($1, $2, 'BANK_FEED', 'POSTED', -42.00, 'TARGET 0123', 'Target', '2026-11-20')
			RETURNING id
		`, wsRes.WorkspaceID, acctID).Scan(&tx1ID); err != nil {
			return err
		}
		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO transactions (workspace_id, account_id, origin, status, amount, merchant_raw, merchant_clean, transaction_date)
			VALUES ($1, $2, 'BANK_FEED', 'POSTED', -42.00, 'TARGET 0456', 'Target', '2026-11-21')
			RETURNING id
		`, wsRes.WorkspaceID, acctID).Scan(&tx2ID); err != nil {
			return err
		}
		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO receipts (workspace_id, merchant_name, total_amount, receipt_date, status, source, sender_email)
			VALUES ($1, 'Target', 42.00, '2026-11-20', 'MATCHED_SINGLE', 'EMAIL', 'orders@target.com')
			RETURNING id
		`, wsRes.WorkspaceID).Scan(&receipt1ID); err != nil {
			return err
		}
		if err := tx.QueryRow(scopedCtx, `
			INSERT INTO receipts (workspace_id, merchant_name, total_amount, receipt_date, status, source, sender_email)
			VALUES ($1, 'Target', 42.00, '2026-11-21', 'UNMATCHED', 'EMAIL', 'orders@target.com')
			RETURNING id
		`, wsRes.WorkspaceID).Scan(&receipt2ID); err != nil {
			return err
		}
		if _, err := tx.Exec(scopedCtx, `
			INSERT INTO transaction_receipt_links (transaction_id, receipt_id, workspace_id)
			VALUES ($1, $2, $3)
		`, tx1ID, receipt1ID, wsRes.WorkspaceID); err != nil {
			return err
		}
		_, err := tx.Exec(scopedCtx, `
			INSERT INTO receipt_line_items (receipt_id, workspace_id, description, amount, quantity, sort_order, matched_transaction_id)
			VALUES ($1, $2, 'Item', 42.00, 1, 0, $3)
		`, receipt1ID, wsRes.WorkspaceID, tx1ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	h := NewHandler(appPool, Config{})
	r := chi.NewRouter()
	r.Post("/api/v1/receipts/{id}/link", h.LinkReceipt)
	r.Post("/api/v1/receipts/{id}/unlink", h.UnlinkReceipt)

	// Linking receipt2 to tx1 already linked to receipt1 must return 409 transaction_already_linked.
	body, _ := json.Marshal(map[string]any{"transaction_ids": []string{tx1ID.String()}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/receipts/"+receipt2ID.String()+"/link", bytes.NewReader(body))
	req = req.WithContext(middleware.WithUserContext(db.WithWorkspaceID(req.Context(), wsRes.WorkspaceID), u1, "", "", nil))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when linking already-linked tx, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Unlink receipt1 -> sets UNMATCHED, clears matched_transaction_id, records rejected match.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/receipts/"+receipt1ID.String()+"/unlink", nil)
	req = req.WithContext(middleware.WithUserContext(db.WithWorkspaceID(req.Context(), wsRes.WorkspaceID), u1, "", "", nil))
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on unlink, got %d (%s)", rec.Code, rec.Body.String())
	}

	var status string
	if err := adminPool.QueryRow(ctx, `SELECT status::text FROM receipts WHERE id = $1`, receipt1ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "UNMATCHED" {
		t.Fatalf("expected receipt1 UNMATCHED after unlink, got %s", status)
	}
	var rejCount int
	if err := adminPool.QueryRow(ctx, `SELECT COUNT(*) FROM receipt_rejected_matches WHERE receipt_id = $1 AND transaction_id = $2`, receipt1ID, tx1ID).Scan(&rejCount); err != nil {
		t.Fatal(err)
	}
	if rejCount != 1 {
		t.Fatalf("expected rejected match row for (receipt1, tx1), got %d", rejCount)
	}

	// Unlinking an already UNMATCHED receipt returns 400.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/receipts/"+receipt1ID.String()+"/unlink", nil)
	req = req.WithContext(middleware.WithUserContext(db.WithWorkspaceID(req.Context(), wsRes.WorkspaceID), u1, "", "", nil))
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when unlinking unlinked receipt, got %d (%s)", rec.Code, rec.Body.String())
	}

	// TryMatchReceiptTx skips rejected tx1 and matches tx2 instead.
	var matched []uuid.UUID
	var matchedStatus string
	err = db.WithWorkspaceTx(scopedCtx, appPool, u1, func(tx pgx.Tx) error {
		var mErr error
		matched, matchedStatus, mErr = TryMatchReceiptTx(scopedCtx, tx, wsRes.WorkspaceID, receipt1ID)
		return mErr
	})
	if err != nil {
		t.Fatal(err)
	}
	if matchedStatus != "MATCHED_SINGLE" || len(matched) != 1 || matched[0] != tx2ID {
		t.Fatalf("expected TryMatchReceiptTx to skip rejected tx1 and match tx2, got status=%s matched=%v", matchedStatus, matched)
	}
}

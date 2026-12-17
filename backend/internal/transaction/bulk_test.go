package transaction

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestPendingTombstonesAndBulkActions_DB_RLS(t *testing.T) {
	adminPool, appPool, wsID, userID := openTestDB(t)
	ctx := db.WithWorkspaceID(context.Background(), wsID)

	acctID := uuid.New()
	offBudgetAcctID := uuid.New()
	catID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
		VALUES
		($1, $3, 'Mastercard', 'credit_card', -500.00, TRUE),
		($2, $3, 'Investment', 'investment', 5000.00, FALSE)
	`, acctID, offBudgetAcctID, wsID); err != nil {
		t.Fatalf("seed accounts: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO categories (id, workspace_id, name, group_name, monthly_budget)
		VALUES ($1, $2, 'Groceries', 'Everyday', 400.00)
	`, catID, wsID); err != nil {
		t.Fatalf("seed category: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO month_end_rollover_runs (workspace_id, source_month, target_month)
		VALUES ($1, '2026-09-01', '2026-10-01')
		ON CONFLICT DO NOTHING
	`, wsID); err != nil {
		t.Fatalf("seed closed month: %v", err)
	}

	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			reqCtx := context.WithValue(req.Context(), middleware.UserIDKey, userID)
			reqCtx = middleware.WithWorkspaceContext(reqCtx, middleware.WorkspaceContext{
				WorkspaceID: wsID,
				UserID:      userID,
				Role:        middleware.RoleOwner,
			})
			reqCtx = db.WithWorkspaceID(reqCtx, wsID)
			next.ServeHTTP(w, req.WithContext(reqCtx))
		})
	})
	RegisterRoutes(r, appPool, nil)

	doBulk := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/transactions/bulk", strings.NewReader(body))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	t.Run("deleting BANK_FEED PENDING row records DELETED tombstone and merging records MERGED tombstone", func(t *testing.T) {
		pendDeleteID := uuid.New()
		pendMergeID := uuid.New()
		postTargetID := uuid.New()
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (
				id, workspace_id, account_id, external_transaction_id, origin, status,
				amount, merchant_raw, merchant_clean, transaction_date, is_cleared
			) VALUES
			($1, $4, $5, 'sf-pend-del-1',   'BANK_FEED', 'PENDING', -2.77,  'Walmart200015568412816 BENTONVILLE USA', 'Walmart.com', '2026-11-24', FALSE),
			($2, $4, $5, 'sf-pend-merge-1', 'BANK_FEED', 'PENDING', -15.00, 'AUTH COFFEE', 'Auth Coffee', '2026-11-24', FALSE),
			($3, $4, $5, 'sf-post-merge-1', 'BANK_FEED', 'POSTED',  -15.00, 'COFFEE SETTLED', 'Coffee Settled', '2026-11-25', TRUE)
		`, pendDeleteID, pendMergeID, postTargetID, wsID, acctID); err != nil {
			t.Fatalf("seed rows: %v", err)
		}

		delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/transactions/"+pendDeleteID.String(), nil)
		delRec := httptest.NewRecorder()
		r.ServeHTTP(delRec, delReq)
		if delRec.Code != http.StatusNoContent {
			t.Fatalf("DELETE status = %d body=%s, want 204", delRec.Code, delRec.Body.String())
		}

		var delReason string
		if err := adminPool.QueryRow(ctx, `
			SELECT reason FROM pending_external_tombstones
			WHERE workspace_id = $1 AND external_transaction_id = 'sf-pend-del-1'
		`, wsID).Scan(&delReason); err != nil {
			t.Fatalf("query delete tombstone: %v", err)
		}
		if delReason != "DELETED" {
			t.Fatalf("delete tombstone reason = %q, want DELETED", delReason)
		}

		mergeReq := httptest.NewRequest(http.MethodPost, "/api/v1/transactions/"+pendMergeID.String()+"/merge",
			strings.NewReader(`{"target_transaction_id":"`+postTargetID.String()+`"}`))
		mergeRec := httptest.NewRecorder()
		r.ServeHTTP(mergeRec, mergeReq)
		if mergeRec.Code != http.StatusOK {
			t.Fatalf("POST merge status = %d body=%s, want 200", mergeRec.Code, mergeRec.Body.String())
		}

		var mergeReason string
		if err := adminPool.QueryRow(ctx, `
			SELECT reason FROM pending_external_tombstones
			WHERE workspace_id = $1 AND external_transaction_id = 'sf-pend-merge-1'
		`, wsID).Scan(&mergeReason); err != nil {
			t.Fatalf("query merge tombstone: %v", err)
		}
		if mergeReason != "MERGED" {
			t.Fatalf("merge tombstone reason = %q, want MERGED", mergeReason)
		}
	})

	t.Run("bulk categorize, set_note, approve_review, delete with tombstoning, and closed-month rollback", func(t *testing.T) {
		wm1 := uuid.New()
		wm2 := uuid.New()
		transferTx := uuid.New()
		transferCounter := uuid.New()
		splitParent := uuid.New()
		offBudgetTx := uuid.New()
		pendBulkDel := uuid.New()
		closedTx := uuid.New()

		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (
				id, workspace_id, account_id, external_transaction_id, origin, status,
				amount, merchant_raw, merchant_clean, transaction_date, is_cleared, needs_review
			) VALUES
			($1, $8, $9,  'wm-1',        'BANK_FEED', 'POSTED',  -72.52, 'Walmart', 'Walmart.com', '2026-11-25', TRUE, TRUE),
			($2, $8, $9,  'wm-2',        'BANK_FEED', 'POSTED',  -38.03, 'Walmart', 'Walmart.com', '2026-11-25', TRUE, FALSE),
			($3, $8, $9,  'xfer-1',      'BANK_FEED', 'POSTED', -100.00, 'Transfer', 'Transfer', '2026-11-25', TRUE, FALSE),
			($4, $8, $10, 'xfer-2',      'BANK_FEED', 'POSTED',  100.00, 'Transfer', 'Transfer', '2026-11-25', TRUE, FALSE),
			($5, $8, $9,  'split-p',     'BANK_FEED', 'POSTED',  -20.00, 'Target', 'Target.com', '2026-11-25', TRUE, FALSE),
			($6, $8, $10, 'off-b',       'BANK_FEED', 'POSTED',  -50.00, 'Vanguard', 'Vanguard', '2026-11-25', TRUE, FALSE),
			($7, $8, $9,  'sf-bulk-del', 'BANK_FEED', 'PENDING',  -1.05, 'Walmart', 'Walmart.com', '2026-11-24', FALSE, FALSE)
		`, wm1, wm2, transferTx, transferCounter, splitParent, offBudgetTx, pendBulkDel, wsID, acctID, offBudgetAcctID); err != nil {
			t.Fatalf("seed bulk rows: %v", err)
		}
		if _, err := adminPool.Exec(ctx, `
			UPDATE transactions SET transfer_linked_transaction_id = $2 WHERE id = $1
		`, transferTx, transferCounter); err != nil {
			t.Fatalf("link transfer: %v", err)
		}
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (workspace_id, account_id, parent_transaction_id, origin, status, amount, merchant_raw, category_id, transaction_date, is_cleared)
			VALUES
			($1, $2, $3, 'BANK_FEED', 'POSTED', -10.00, 'Target', $4, '2026-11-25', TRUE),
			($1, $2, $3, 'BANK_FEED', 'POSTED', -10.00, 'Target', $4, '2026-11-25', TRUE)
		`, wsID, acctID, splitParent, catID); err != nil {
			t.Fatalf("seed split children: %v", err)
		}
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO transactions (id, workspace_id, account_id, origin, status, amount, merchant_raw, transaction_date, is_cleared)
			VALUES ($1, $2, $3, 'BANK_FEED', 'POSTED', -14.00, 'Closed Merchant', '2026-09-15', TRUE)
		`, closedTx, wsID, acctID); err != nil {
			t.Fatalf("seed closed tx: %v", err)
		}

		// 1. Bulk categorize skips transfer, split parent, and off-budget tx, categorizes wm1 + wm2.
		rec1 := doBulk(`{"transaction_ids":["` + wm1.String() + `","` + wm2.String() + `","` + transferTx.String() + `","` + splitParent.String() + `","` + offBudgetTx.String() + `"],"action":"categorize","category_id":"` + catID.String() + `"}`)
		if rec1.Code != http.StatusOK {
			t.Fatalf("bulk categorize status = %d body=%s", rec1.Code, rec1.Body.String())
		}
		var res1 BulkTransactionResult
		if err := json.Unmarshal(rec1.Body.Bytes(), &res1); err != nil {
			t.Fatal(err)
		}
		if res1.Processed != 2 || res1.Skipped != 3 {
			t.Fatalf("bulk categorize = %+v, want processed=2 skipped=3", res1)
		}

		// 2. Bulk set_note sets note on wm1 + wm2.
		rec2 := doBulk(`{"transaction_ids":["` + wm1.String() + `","` + wm2.String() + `"],"action":"set_note","user_notes":"Order #200015568412816"}`)
		if rec2.Code != http.StatusOK {
			t.Fatalf("bulk set_note status = %d body=%s", rec2.Code, rec2.Body.String())
		}
		var note1, note2 string
		if err := adminPool.QueryRow(ctx, `SELECT COALESCE(user_notes,'') FROM transactions WHERE id = $1`, wm1).Scan(&note1); err != nil {
			t.Fatal(err)
		}
		if err := adminPool.QueryRow(ctx, `SELECT COALESCE(user_notes,'') FROM transactions WHERE id = $1`, wm2).Scan(&note2); err != nil {
			t.Fatal(err)
		}
		if note1 != "Order #200015568412816" || note2 != "Order #200015568412816" {
			t.Fatalf("notes = (%q, %q)", note1, note2)
		}

		// 3. Bulk approve_review on wm1 (needs_review became false on categorize, so re-flag wm1 to test approve_review).
		if _, err := adminPool.Exec(ctx, `UPDATE transactions SET needs_review = TRUE WHERE id = $1`, wm1); err != nil {
			t.Fatal(err)
		}
		rec3 := doBulk(`{"transaction_ids":["` + wm1.String() + `","` + wm2.String() + `"],"action":"approve_review"}`)
		if rec3.Code != http.StatusOK {
			t.Fatalf("bulk approve_review status = %d body=%s", rec3.Code, rec3.Body.String())
		}
		var res3 BulkTransactionResult
		_ = json.Unmarshal(rec3.Body.Bytes(), &res3)
		if res3.Processed != 1 || res3.Skipped != 1 {
			t.Fatalf("bulk approve_review = %+v, want processed=1 skipped=1", res3)
		}

		// 3b. Bulk approve_review skips uncategorized transactions even if needs_review = TRUE.
		var uncatReview uuid.UUID
		if err := adminPool.QueryRow(ctx, `
			INSERT INTO transactions (workspace_id, account_id, origin, status, amount, merchant_raw, transaction_date, needs_review)
			VALUES ($1, $2, 'BANK_FEED', 'POSTED', -19.00, 'UNCAT REVIEW', '2026-10-16', TRUE)
			RETURNING id
		`, wsID, acctID).Scan(&uncatReview); err != nil {
			t.Fatal(err)
		}
		rec3b := doBulk(`{"transaction_ids":["` + uncatReview.String() + `"],"action":"approve_review"}`)
		if rec3b.Code != http.StatusOK {
			t.Fatalf("bulk approve_review uncategorized status = %d body=%s", rec3b.Code, rec3b.Body.String())
		}
		var res3b BulkTransactionResult
		_ = json.Unmarshal(rec3b.Body.Bytes(), &res3b)
		if res3b.Processed != 0 || res3b.Skipped != 1 {
			t.Fatalf("bulk approve_review uncategorized = %+v, want processed=0 skipped=1", res3b)
		}
		var stillNeedsReview bool
		if err := adminPool.QueryRow(ctx, `SELECT needs_review FROM transactions WHERE id = $1`, uncatReview).Scan(&stillNeedsReview); err != nil {
			t.Fatal(err)
		}
		if !stillNeedsReview {
			t.Fatal("expected uncategorized transaction to remain needs_review=TRUE after skipped bulk approve")
		}

		// 4. Bulk delete on closedTx + wm1 rolls back atomically with 409!
		rec4 := doBulk(`{"transaction_ids":["` + wm1.String() + `","` + closedTx.String() + `"],"action":"delete"}`)
		if rec4.Code != http.StatusConflict {
			t.Fatalf("expected 409 on bulk delete touching closed month, got %d body=%s", rec4.Code, rec4.Body.String())
		}
		var wm1Exists bool
		if err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM transactions WHERE id = $1)`, wm1).Scan(&wm1Exists)
		}); err != nil {
			t.Fatal(err)
		}
		if !wm1Exists {
			t.Fatal("expected wm1 to remain after atomic rollback on closed-month error")
		}

		// 5. Bulk delete on pending BANK_FEED row tombstones its external ID.
		rec5 := doBulk(`{"transaction_ids":["` + pendBulkDel.String() + `"],"action":"delete"}`)
		if rec5.Code != http.StatusOK {
			t.Fatalf("bulk delete pending status = %d body=%s", rec5.Code, rec5.Body.String())
		}
		var bulkTombReason string
		if err := adminPool.QueryRow(ctx, `
			SELECT reason FROM pending_external_tombstones
			WHERE workspace_id = $1 AND external_transaction_id = 'sf-bulk-del'
		`, wsID).Scan(&bulkTombReason); err != nil {
			t.Fatalf("query bulk delete tombstone: %v", err)
		}
		if bulkTombReason != "DELETED" {
			t.Fatalf("bulk delete tombstone reason = %q, want DELETED", bulkTombReason)
		}
	})
}

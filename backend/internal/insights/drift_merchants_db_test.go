package insights_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/insights"
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

func TestDriftAndMerchants_RLS_RBAC_Sweeps_And_ReceiptSplits(t *testing.T) {
	adminPool, appPool, wsID, ownerID := openInsightsTestDB(t)
	ctx := context.Background()

	readOnlyID := uuid.New()
	otherWSID := uuid.New()
	otherUserID := uuid.New()

	if _, err := adminPool.Exec(ctx, `
		INSERT INTO workspace_members (workspace_id, user_id, role)
		VALUES ($1, $2, 'read_only')
	`, wsID, readOnlyID); err != nil {
		t.Fatalf("seed read_only member: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `INSERT INTO workspaces (id, name) VALUES ($1, 'Other Drift WS')`, otherWSID); err != nil {
		t.Fatalf("create other ws: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, otherWSID, otherUserID); err != nil {
		t.Fatalf("create other owner: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), `DELETE FROM workspaces WHERE id = $1`, otherWSID)
	})

	now := time.Now().UTC()
	curMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	prevMonth := curMonth.AddDate(0, -1, 0)
	curTxDate := curMonth.AddDate(0, 0, 4)
	prevTxDate := prevMonth.AddDate(0, 0, 4)

	var checkingID, offBudgetID uuid.UUID
	var groceriesID, diningID, householdID uuid.UUID

	err := db.WithWorkspaceTx(ctx, appPool, ownerID, func(tx pgx.Tx) error {
		checkingID = uuid.New()
		offBudgetID = uuid.New()
		groceriesID = uuid.New()
		diningID = uuid.New()
		householdID = uuid.New()

		if _, err := tx.Exec(ctx, `
			INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
			VALUES
				($1, $3, 'Checking', 'checking', 5000.00, TRUE),
				($2, $3, 'Off-Budget Brokerage', 'investment', 25000.00, FALSE)
		`, checkingID, offBudgetID, wsID); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO categories (id, workspace_id, name, group_name, monthly_budget)
			VALUES
				($1, $4, 'Groceries', 'Everyday', 500.00),
				($2, $4, 'Dining Out', 'Everyday', 300.00),
				($3, $4, 'Household', 'Home', 200.00)
		`, groceriesID, diningID, householdID, wsID); err != nil {
			return err
		}

		// 2 budgeted months for Groceries & Dining Out
		for _, ym := range []time.Time{prevMonth, curMonth} {
			if _, err := tx.Exec(ctx, `
				INSERT INTO monthly_category_budgets (workspace_id, category_id, year_month, original_planned, carryover_balance, name, group_name)
				VALUES
					($1, $2, $5, 500.00, 0.00, 'Groceries', 'Everyday'),
					($1, $3, $5, 300.00, 0.00, 'Dining Out', 'Everyday'),
					($1, $4, $5, 200.00, 0.00, 'Household', 'Home')
			`, wsID, groceriesID, diningID, householdID, ym); err != nil {
				return err
			}
		}

		// Reallocations:
		// - prevMonth: Dining Out -> Groceries ($100, CATEGORY)
		// - curMonth: LEFT_TO_BUDGET -> Groceries ($50, LEFT_TO_BUDGET)
		// - curMonth: rollover sweep Dining Out -> Household ($75, is_rollover_sweep = TRUE -> MUST BE EXCLUDED)
		if _, err := tx.Exec(ctx, `
			INSERT INTO budget_reallocations (workspace_id, year_month, source_type, from_category_id, to_category_id, amount, reason, is_rollover_sweep)
			VALUES
				($1, $5, 'CATEGORY', $3, $2, 100.00, 'Cover groceries', FALSE),
				($1, $6, 'LEFT_TO_BUDGET', NULL, $2, 50.00, 'Mid-month cover', FALSE),
				($1, $6, 'CATEGORY', $3, $4, 75.00, 'Month-end rollover sweep', TRUE)
		`, wsID, groceriesID, diningID, householdID, prevMonth, curMonth); err != nil {
			return err
		}

		// Receipt-linked split purchase at Target in curMonth: parent -120, children -80 Groceries & -40 Household
		splitParentID := uuid.New()
		receiptID := uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (id, workspace_id, account_id, amount, merchant_raw, merchant_clean, category_id, transaction_date, status)
			VALUES ($1, $2, $3, -120.00, 'TARGET 001', 'Target', NULL, $4, 'POSTED')
		`, splitParentID, wsID, checkingID, curTxDate); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (workspace_id, account_id, parent_transaction_id, amount, merchant_raw, merchant_clean, category_id, transaction_date, status)
			VALUES
				($1, $2, $3, -80.00, 'TARGET 001', 'Target', $4, $6, 'POSTED'),
				($1, $2, $3, -40.00, 'TARGET 001', 'Target', $5, $6, 'POSTED')
		`, wsID, checkingID, splitParentID, groceriesID, householdID, curTxDate); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO receipts (id, workspace_id, sender_email, merchant_name, total_amount, receipt_date, status)
			VALUES ($1, $2, 'receipts@target.com', 'Target', 120.00, $3, 'MATCHED_SINGLE')
		`, receiptID, wsID, curTxDate); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO transaction_receipt_links (transaction_id, receipt_id, workspace_id)
			VALUES ($1, $2, $3)
		`, splitParentID, receiptID, wsID); err != nil {
			return err
		}

		// Direct Groceries purchase in prevMonth ($550) at Trader Joe's + Transfer ($500) + Off-budget purchase ($999) + Uncategorized paycheck ($3000)
		xferA := uuid.New()
		xferB := uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (id, workspace_id, account_id, amount, merchant_raw, merchant_clean, category_id, transaction_date, status)
			VALUES
				($1, $3, $4, -500.00, 'Transfer Out', 'Transfer Out', NULL, $5, 'POSTED'),
				($2, $3, $4, 500.00, 'Transfer In', 'Transfer In', NULL, $5, 'POSTED')
		`, xferA, xferB, wsID, checkingID, curTxDate); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE transactions SET transfer_linked_transaction_id = $2 WHERE id = $1
		`, xferA, xferB); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE transactions SET transfer_linked_transaction_id = $2 WHERE id = $1
		`, xferB, xferA); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (workspace_id, account_id, amount, merchant_raw, merchant_clean, category_id, transaction_date, status)
			VALUES
				($1, $2, -550.00, 'TRADER JOES #12', 'Trader Joes', $4, $5, 'POSTED'),
				($1, $3, -999.00, 'Fidelity Fee', 'Fidelity', $4, $6, 'POSTED'),
				($1, $2, 3000.00, 'Employer Payroll', 'Employer Payroll', NULL, $6, 'POSTED')
		`, wsID, checkingID, offBudgetID, groceriesID, prevTxDate, curTxDate); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed primary workspace: %v", err)
	}

	// Seed foreign workspace data that MUST NEVER leak into wsID
	err = db.WithWorkspaceTx(ctx, appPool, otherUserID, func(tx pgx.Tx) error {
		otherAcct := uuid.New()
		otherCat := uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, $2, 'Foreign Checking', 'checking', 9000.00, TRUE)
		`, otherAcct, otherWSID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO categories (id, workspace_id, name, group_name, monthly_budget)
			VALUES ($1, $2, 'Foreign Yacht', 'Luxury', 1000.00)
		`, otherCat, otherWSID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO monthly_category_budgets (workspace_id, category_id, year_month, original_planned, carryover_balance, name, group_name)
			VALUES ($1, $2, $3, 1000.00, 0.00, 'Foreign Yacht', 'Luxury')
		`, otherWSID, otherCat, curMonth); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (workspace_id, account_id, amount, merchant_raw, merchant_clean, category_id, transaction_date, status)
			VALUES ($1, $2, -4500.00, 'Foreign Marina', 'Foreign Marina', $3, $4, 'POSTED')
		`, otherWSID, otherAcct, otherCat, curTxDate); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed foreign workspace: %v", err)
	}

	router := chi.NewRouter()
	insights.RegisterRoutes(router, appPool, nil)

	doReq := func(authed bool, uid uuid.UUID, role middleware.WorkspaceRole, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if authed {
			ctxWithUser := context.WithValue(req.Context(), middleware.UserIDKey, uid)
			ctxWithWS := middleware.WithWorkspaceContext(ctxWithUser, middleware.WorkspaceContext{
				WorkspaceID: wsID,
				UserID:      uid,
				Role:        role,
			})
			req = req.WithContext(db.WithWorkspaceID(ctxWithWS, wsID))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Unauthenticated -> 401
	if rec := doReq(false, uuid.Nil, "", "/api/v1/insights/drift-and-merchants?preset=3M"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}

	// Invalid preset & invalid merchant_limit -> 400
	if rec := doReq(true, ownerID, middleware.RoleOwner, "/api/v1/insights/drift-and-merchants?preset=BAD"); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad preset status = %d, want 400", rec.Code)
	}
	if rec := doReq(true, ownerID, middleware.RoleOwner, "/api/v1/insights/drift-and-merchants?preset=3M&merchant_limit=101"); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad merchant_limit status = %d, want 400", rec.Code)
	}

	// ReadOnly member succeeds (200) across custom range covering prevMonth..curMonth
	startStr := prevMonth.Format("2006-01-02")
	endStr := curTxDate.AddDate(0, 0, 1).Format("2006-01-02")
	rec := doReq(true, readOnlyID, middleware.RoleReadOnly, "/api/v1/insights/drift-and-merchants?preset=CUSTOM&start_date="+startStr+"&end_date="+endStr)
	if rec.Code != http.StatusOK {
		t.Fatalf("read_only GET = %d, body = %s", rec.Code, rec.Body.String())
	}

	var resp insights.DriftAndMerchantsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	// Verify RLS isolation
	for _, c := range resp.PlanDrift.Categories {
		if c.CategoryName == "Foreign Yacht" {
			t.Fatalf("RLS leak: saw foreign category %+v", c)
		}
	}
	for _, m := range resp.MerchantSpend.Merchants {
		if m.MerchantName == "Foreign Marina" {
			t.Fatalf("RLS leak: saw foreign merchant %+v", m)
		}
	}

	// Verify Groceries: OriginalPlanned = 1000, ReallocIn = 150, EffectiveTarget = 1150, ActualSpent = 630 (550 + 80 child)
	if len(resp.PlanDrift.Categories) != 3 {
		t.Fatalf("len(PlanDrift.Categories) = %d, want 3", len(resp.PlanDrift.Categories))
	}
	g := resp.PlanDrift.Categories[0]
	if g.CategoryName != "Groceries" {
		t.Fatalf("top drift category = %s, want Groceries", g.CategoryName)
	}
	if !g.OriginalPlanned.Equal(decimal.NewFromFloat(1000)) ||
		!g.NetDriftDelta.Equal(decimal.NewFromFloat(150)) ||
		!g.EffectiveTarget.Equal(decimal.NewFromFloat(1150)) ||
		!g.ActualSpent.Equal(decimal.NewFromFloat(630)) {
		t.Fatalf("unexpected Groceries drift row: %+v", g)
	}
	if !g.IsChronicDrift || g.ExceededMonths != 2 || g.BudgetedMonths != 2 {
		t.Fatalf("expected Groceries chronic 2/2, got %+v", g)
	}

	// Verify rollover sweep was excluded from Household (NetDriftDelta == 0) and Dining Out (NetDriftDelta == -100)
	for _, c := range resp.PlanDrift.Categories {
		if c.CategoryName == "Household" && !c.NetDriftDelta.IsZero() {
			t.Fatalf("Household should ignore rollover sweep, got NetDriftDelta = %s", c.NetDriftDelta)
		}
		if c.CategoryName == "Dining Out" && !c.NetDriftDelta.Equal(decimal.NewFromFloat(-100)) {
			t.Fatalf("Dining Out NetDriftDelta = %s, want -100", c.NetDriftDelta)
		}
	}

	// Verify Merchants: Trader Joes ($550, 1 tx), Target ($120, 1 tx, 1 split, 1 receipt split, 2 slices)
	if len(resp.MerchantSpend.Merchants) != 2 {
		t.Fatalf("len(Merchants) = %d, want 2 (Trader Joes, Target); got %+v", len(resp.MerchantSpend.Merchants), resp.MerchantSpend.Merchants)
	}
	if resp.MerchantSpend.Merchants[0].MerchantName != "Trader Joes" || !resp.MerchantSpend.Merchants[0].TotalSpend.Equal(decimal.NewFromFloat(550)) {
		t.Fatalf("merchant 0 = %+v", resp.MerchantSpend.Merchants[0])
	}
	tgt := resp.MerchantSpend.Merchants[1]
	if tgt.MerchantName != "Target" ||
		!tgt.TotalSpend.Equal(decimal.NewFromFloat(120)) ||
		tgt.TransactionCount != 1 ||
		tgt.SplitTransactionCount != 1 ||
		tgt.ReceiptSplitCount != 1 ||
		!tgt.IsExpandable ||
		len(tgt.CategoryBreakdown) != 2 {
		t.Fatalf("unexpected Target split merchant: %+v", tgt)
	}
}

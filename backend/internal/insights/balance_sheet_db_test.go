package insights_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/ckchessmaster/budget-app/backend/internal/insights"
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

func TestBalanceSheet_ManualItems_RLS_RBAC_And_Snapshots(t *testing.T) {
	adminPool, appPool, wsID, ownerID := openInsightsTestDB(t)
	ctx := context.Background()

	memberID := uuid.New()
	readOnlyID := uuid.New()
	otherWSID := uuid.New()
	otherUserID := uuid.New()

	if _, err := adminPool.Exec(ctx, `
		INSERT INTO workspace_members (workspace_id, user_id, role)
		VALUES ($1, $2, 'member'), ($1, $3, 'read_only')
	`, wsID, memberID, readOnlyID); err != nil {
		t.Fatalf("seed roles: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `INSERT INTO workspaces (id, name) VALUES ($1, 'Other BS WS')`, otherWSID); err != nil {
		t.Fatalf("create other ws: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, otherWSID, otherUserID); err != nil {
		t.Fatalf("create other owner: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), `DELETE FROM workspaces WHERE id = $1`, otherWSID)
	})

	var checkingID, investID, mortgageID, autoLoanID, otherLoanID uuid.UUID
	err := db.WithWorkspaceTx(ctx, appPool, ownerID, func(tx pgx.Tx) error {
		checkingID = uuid.New()
		investID = uuid.New()
		mortgageID = uuid.New()
		autoLoanID = uuid.New()
		_, err := tx.Exec(ctx, `
			INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
			VALUES
				($1, $5, 'Checking', 'checking', 6000.00, TRUE),
				($2, $5, '401k', 'investment', 40000.00, FALSE),
				($3, $5, 'Mortgage', 'loan', -200000.00, FALSE),
				($4, $5, 'Auto Loan', 'loan', -12000.00, FALSE)
		`, checkingID, investID, mortgageID, autoLoanID, wsID)
		return err
	})
	if err != nil {
		t.Fatalf("seed primary accounts: %v", err)
	}

	err = db.WithWorkspaceTx(ctx, appPool, otherUserID, func(tx pgx.Tx) error {
		otherLoanID = uuid.New()
		_, err := tx.Exec(ctx, `
			INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, $2, 'Foreign Loan', 'loan', -50000.00, FALSE)
		`, otherLoanID, otherWSID)
		return err
	})
	if err != nil {
		t.Fatalf("seed other account: %v", err)
	}

	router := chi.NewRouter()
	insights.RegisterRoutes(router, appPool, nil)

	doReq := func(targetWS, uid uuid.UUID, role middleware.WorkspaceRole, method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		ctxWithUser := context.WithValue(req.Context(), middleware.UserIDKey, uid)
		ctxWithWS := middleware.WithWorkspaceContext(ctxWithUser, middleware.WorkspaceContext{
			WorkspaceID: targetWS,
			UserID:      uid,
			Role:        role,
		})
		req = req.WithContext(db.WithWorkspaceID(ctxWithWS, targetWS))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. ReadOnly cannot create manual items (403)
	recRO := doReq(wsID, readOnlyID, middleware.RoleReadOnly, http.MethodPost, "/api/v1/insights/manual-items", map[string]any{
		"name":          "Blocked",
		"category":      "OTHER_ASSET",
		"current_value": "100.00",
	})
	if recRO.Code != http.StatusForbidden {
		t.Fatalf("ReadOnly POST = %d, want 403", recRO.Code)
	}

	// 2. Member can create manual asset linked to Mortgage (201)
	recHome := doReq(wsID, memberID, middleware.RoleMember, http.MethodPost, "/api/v1/insights/manual-items", map[string]any{
		"name":                   "Primary Home",
		"category":               "REAL_ESTATE",
		"current_value":          "350000.00",
		"linked_loan_account_id": mortgageID,
	})
	if recHome.Code != http.StatusCreated {
		t.Fatalf("Member POST Primary Home = %d, body = %s", recHome.Code, recHome.Body.String())
	}
	var homeItem insights.ManualBalanceItem
	if err := json.Unmarshal(recHome.Body.Bytes(), &homeItem); err != nil {
		t.Fatalf("decode home item: %v", err)
	}

	// 3. Linking same loan twice fails with 409 Conflict
	recDupLoan := doReq(wsID, ownerID, middleware.RoleOwner, http.MethodPost, "/api/v1/insights/manual-items", map[string]any{
		"name":                   "Second Home",
		"category":               "REAL_ESTATE",
		"current_value":          "100000.00",
		"linked_loan_account_id": mortgageID,
	})
	if recDupLoan.Code != http.StatusConflict {
		t.Fatalf("duplicate linked loan = %d, want 409; body = %s", recDupLoan.Code, recDupLoan.Body.String())
	}

	// 4. Linking non-loan account, foreign workspace loan, or linking from OTHER_LIABILITY returns 400
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{
			name: "non-loan checking account",
			body: map[string]any{"name": "Bad", "category": "VEHICLE", "current_value": "5000", "linked_loan_account_id": checkingID},
		},
		{
			name: "cross-workspace loan",
			body: map[string]any{"name": "Foreign", "category": "VEHICLE", "current_value": "5000", "linked_loan_account_id": otherLoanID},
		},
		{
			name: "liability linking loan",
			body: map[string]any{"name": "Debt", "category": "OTHER_LIABILITY", "current_value": "5000", "linked_loan_account_id": autoLoanID},
		},
		{
			name: "negative value",
			body: map[string]any{"name": "Neg", "category": "OTHER_ASSET", "current_value": "-10"},
		},
	} {
		rec := doReq(wsID, ownerID, middleware.RoleOwner, http.MethodPost, "/api/v1/insights/manual-items", tc.body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400; body = %s", tc.name, rec.Code, rec.Body.String())
		}
	}

	// 5. Backdate Primary Home last_valued_at to 120 days ago, verify Balance Sheet flags stale, then confirm_valuation clears it
	if _, err := adminPool.Exec(ctx, `
		UPDATE manual_balance_items SET last_valued_at = NOW() - INTERVAL '120 days' WHERE id = $1
	`, homeItem.ID); err != nil {
		t.Fatalf("backdate last_valued_at: %v", err)
	}

	recBS := doReq(wsID, readOnlyID, middleware.RoleReadOnly, http.MethodGet, "/api/v1/insights/balance-sheet?preset=3M", nil)
	if recBS.Code != http.StatusOK {
		t.Fatalf("GET balance-sheet = %d, body = %s", recBS.Code, recBS.Body.String())
	}
	var bs insights.BalanceSheetResponse
	if err := json.Unmarshal(recBS.Body.Bytes(), &bs); err != nil {
		t.Fatalf("decode balance sheet: %v", err)
	}
	if len(bs.ManualAssets) != 1 || !bs.ManualAssets[0].IsStale || bs.ManualAssets[0].DaysSinceValued < 119 {
		t.Fatalf("expected stale Primary Home, got %+v", bs.ManualAssets)
	}
	if !bs.ManualAssets[0].NetEquity.Equal(decimal.NewFromFloat(150000.00)) {
		t.Fatalf("Primary Home NetEquity = %s, want 150000.00", bs.ManualAssets[0].NetEquity)
	}
	// TotalAssets = 6000 + 40000 + 350000 = 396000; TotalDebt = 200000 + 12000 = 212000; NetWorth = 184000
	if !bs.Summary.TotalNetWorth.Equal(decimal.NewFromFloat(184000.00)) {
		t.Fatalf("Summary.TotalNetWorth = %s, want 184000.00", bs.Summary.TotalNetWorth)
	}

	// Inline refresh clears staleness
	recPatch := doReq(wsID, memberID, middleware.RoleMember, http.MethodPatch, "/api/v1/insights/manual-items/"+homeItem.ID.String(), map[string]any{
		"current_value":     "360000.00",
		"confirm_valuation": true,
	})
	if recPatch.Code != http.StatusOK {
		t.Fatalf("PATCH manual item = %d, body = %s", recPatch.Code, recPatch.Body.String())
	}

	// 6. CaptureNetWorthSnapshot for prevMonth is idempotent and ComputePulse prefers it for MoM
	now := time.Now().UTC()
	prevMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	err = db.WithWorkspaceTx(ctx, appPool, ownerID, func(tx pgx.Tx) error {
		snap1, err := insights.CaptureNetWorthSnapshot(ctx, tx, prevMonth, now)
		if err != nil {
			return err
		}
		snap2, err := insights.CaptureNetWorthSnapshot(ctx, tx, prevMonth, now.Add(time.Minute))
		if err != nil {
			return err
		}
		if !snap1.NetWorth.Equal(snap2.NetWorth) || !snap1.NetWorth.Equal(decimal.NewFromFloat(194000.00)) {
			t.Fatalf("unexpected snapshot net worth: %s / %s", snap1.NetWorth, snap2.NetWorth)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("CaptureNetWorthSnapshot: %v", err)
	}

	// Update Primary Home to 365k and verify Pulse MoM uses net_worth_snapshots (diff = +5000)
	recPatch2 := doReq(wsID, memberID, middleware.RoleMember, http.MethodPatch, "/api/v1/insights/manual-items/"+homeItem.ID.String(), map[string]any{
		"current_value": "365000.00",
	})
	if recPatch2.Code != http.StatusOK {
		t.Fatalf("PATCH 2 = %d", recPatch2.Code)
	}

	recPulse := doReq(wsID, ownerID, middleware.RoleOwner, http.MethodGet, "/api/v1/insights/pulse", nil)
	if recPulse.Code != http.StatusOK {
		t.Fatalf("GET pulse = %d", recPulse.Code)
	}
	var pulse insights.PulseResponse
	_ = json.Unmarshal(recPulse.Body.Bytes(), &pulse)
	if pulse.ManualItemCount != 1 || !pulse.NetWorth.TotalNetWorth.Equal(decimal.NewFromFloat(199000.00)) {
		t.Fatalf("unexpected pulse: count=%d nw=%+v", pulse.ManualItemCount, pulse.NetWorth)
	}
	if !pulse.NetWorth.MoMAvailable || pulse.NetWorth.MoMChangeAmount == nil || !pulse.NetWorth.MoMChangeAmount.Equal(decimal.NewFromFloat(5000.00)) {
		t.Fatalf("expected MoMChangeAmount=5000.00 from net_worth_snapshots, got %+v", pulse.NetWorth)
	}

	// 7. Changing account type away from loan automatically unlinks manual_balance_items
	err = db.WithWorkspaceTx(ctx, appPool, ownerID, func(tx pgx.Tx) error {
		repo := account.NewRepo()
		mort, err := repo.GetByID(ctx, tx, mortgageID)
		if err != nil {
			return err
		}
		mort.Type = account.Checking
		mort.IsOnBudget = true
		return repo.Update(ctx, tx, mort)
	})
	if err != nil {
		t.Fatalf("update mortgage type: %v", err)
	}
	var linkedAfter *uuid.UUID
	_ = db.WithWorkspaceTx(ctx, appPool, ownerID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT linked_loan_account_id FROM manual_balance_items WHERE id = $1`, homeItem.ID).Scan(&linkedAfter)
	})
	if linkedAfter != nil {
		t.Fatalf("expected linked_loan_account_id to be cleared when account changed away from loan, got %v", *linkedAfter)
	}

	// 8. Delete manual item (204, then 404 on repeat)
	recDel := doReq(wsID, memberID, middleware.RoleMember, http.MethodDelete, "/api/v1/insights/manual-items/"+homeItem.ID.String(), nil)
	if recDel.Code != http.StatusNoContent {
		t.Fatalf("DELETE manual item = %d, want 204", recDel.Code)
	}
	recDel2 := doReq(wsID, memberID, middleware.RoleMember, http.MethodDelete, "/api/v1/insights/manual-items/"+homeItem.ID.String(), nil)
	if recDel2.Code != http.StatusNotFound {
		t.Fatalf("second DELETE = %d, want 404", recDel2.Code)
	}

	// 9. Cross-workspace RLS check: other workspace sees 0 items from primary workspace
	recOtherBS := doReq(otherWSID, otherUserID, middleware.RoleOwner, http.MethodGet, "/api/v1/insights/balance-sheet", nil)
	if recOtherBS.Code != http.StatusOK {
		t.Fatalf("other workspace GET balance-sheet = %d", recOtherBS.Code)
	}
	var otherBS insights.BalanceSheetResponse
	_ = json.Unmarshal(recOtherBS.Body.Bytes(), &otherBS)
	if len(otherBS.Loans) != 1 || len(otherBS.ManualAssets) != 0 {
		t.Fatalf("unexpected cross-workspace leakage: %+v", otherBS)
	}
}

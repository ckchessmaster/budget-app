package insights_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/insights"
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func openInsightsTestDB(t *testing.T) (*pgxpool.Pool, *pgxpool.Pool, uuid.UUID, uuid.UUID) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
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
		t.Skipf("skipping DB integration test (admin pool error): %v", err)
	}
	if err := adminPool.Ping(ctx); err != nil {
		adminPool.Close()
		t.Skipf("skipping DB integration test (postgres unreachable): %v", err)
	}

	appPool, err := pgxpool.New(ctx, appURL)
	if err != nil {
		adminPool.Close()
		t.Skipf("skipping DB integration test (app pool error): %v", err)
	}

	wsID := uuid.New()
	userID := uuid.New()
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Insights Test WS')", wsID); err != nil {
		adminPool.Close()
		appPool.Close()
		t.Fatalf("failed to create test workspace: %v", err)
	}
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", wsID, userID); err != nil {
		adminPool.Close()
		appPool.Close()
		t.Fatalf("failed to create test member: %v", err)
	}

	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
		adminPool.Close()
		appPool.Close()
	})

	return adminPool, appPool, wsID, userID
}

func TestInsightsPulse_RLS_Snapshots_Transfers_Splits_And_Essentials(t *testing.T) {
	adminPool, appPool, wsID, userID := openInsightsTestDB(t)
	ctx := context.Background()

	// Create a second isolated workspace owned by another user to verify RLS isolation.
	otherWSID := uuid.New()
	otherUserID := uuid.New()
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Other WS')", otherWSID); err != nil {
		t.Fatalf("create other workspace: %v", err)
	}
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", otherWSID, otherUserID); err != nil {
		t.Fatalf("create other member: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", otherWSID)
	})

	// Add a read-only member in primary workspace to verify RBAC.
	readOnlyUserID := uuid.New()
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'read_only')", wsID, readOnlyUserID); err != nil {
		t.Fatalf("create read-only member: %v", err)
	}

	now := time.Now().UTC()
	curMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	prevMonth := curMonth.AddDate(0, -1, 0)
	curTxDate := curMonth
	oldTxDate := curMonth.AddDate(0, -4, 5) // 4 months ago -> included in 6M/12M, excluded in 3M

	var checkingID, savingsID, investID, ccPaydownID, loanID uuid.UUID
	var rentCatID, efCatID, debtCatID, groceriesCatID uuid.UUID

	err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		rentCatID = uuid.New()
		efCatID = uuid.New()
		debtCatID = uuid.New()
		groceriesCatID = uuid.New()

		// Categories
		if _, err := tx.Exec(ctx, `
			INSERT INTO categories (id, workspace_id, name, group_name, monthly_budget, rollover_mode, is_essential, sort_order)
			VALUES
				($1, $5, 'Rent', 'Essentials', 1500.00, 'SWEEP', TRUE, 1),
				($2, $5, 'Emergency Fund', 'Sinking Funds', 500.00, 'TARGET_CAP', FALSE, 2),
				($3, $5, 'CC Payoff', 'Debt', 300.00, 'SWEEP', FALSE, 3),
				($4, $5, 'Groceries', 'Essentials', 500.00, 'SWEEP', TRUE, 4)
		`, rentCatID, efCatID, debtCatID, groceriesCatID, wsID); err != nil {
			return err
		}

		// Month metadata and monthly_category_budgets for current month & 4 months ago
		for _, ym := range []time.Time{curMonth, time.Date(oldTxDate.Year(), oldTxDate.Month(), 1, 0, 0, 0, 0, time.UTC)} {
			if _, err := tx.Exec(ctx, `INSERT INTO monthly_budget_metadata (workspace_id, year_month) VALUES ($1, $2::date)`, wsID, ym); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO monthly_category_budgets (workspace_id, category_id, year_month, original_planned, carryover_balance, name, group_name, rollover_mode)
				VALUES
					($1, $2, $6::date, 1500.00, 0.00, 'Rent', 'Essentials', 'SWEEP'),
					($1, $3, $6::date, 500.00, 0.00, 'Emergency Fund', 'Sinking Funds', 'TARGET_CAP'),
					($1, $4, $6::date, 300.00, 0.00, 'CC Payoff', 'Debt', 'SWEEP'),
					($1, $5, $6::date, 500.00, 0.00, 'Groceries', 'Essentials', 'SWEEP')
			`, wsID, rentCatID, efCatID, debtCatID, groceriesCatID, ym); err != nil {
				return err
			}
		}

		// Accounts (trigger should automatically capture current-month snapshots)
		checkingID = uuid.New()
		savingsID = uuid.New()
		investID = uuid.New()
		ccPaydownID = uuid.New()
		loanID = uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget, card_mode, debt_payoff_category_id)
			VALUES
				($1, $6, 'Checking', 'checking', 3000.00, TRUE, 'PAY_IN_FULL', NULL),
				($2, $6, 'Savings', 'savings', 4000.00, TRUE, 'PAY_IN_FULL', NULL),
				($3, $6, 'Brokerage', 'investment', 10000.00, FALSE, 'PAY_IN_FULL', NULL),
				($4, $6, 'Visa Revolver', 'credit_card', -1000.00, TRUE, 'DEBT_PAYDOWN', $7),
				($5, $6, 'Auto Loan', 'loan', -5000.00, FALSE, 'PAY_IN_FULL', NULL)
		`, checkingID, savingsID, investID, ccPaydownID, loanID, wsID, debtCatID); err != nil {
			return err
		}

		// Prior-month snapshots (Net worth = 2000 + 3000 + 9000 - 1200 - 5200 = 7600.00)
		// Current Net worth = 3000 + 4000 + 10000 - 1000 - 5000 = 11000.00 -> MoM = +3400.00
		if _, err := tx.Exec(ctx, `
			INSERT INTO account_balance_snapshots (workspace_id, account_id, snapshot_month, account_type, balance)
			VALUES
				($1, $2, $7::date, 'checking', 2000.00),
				($1, $3, $7::date, 'savings', 3000.00),
				($1, $4, $7::date, 'investment', 9000.00),
				($1, $5, $7::date, 'credit_card', -1200.00),
				($1, $6, $7::date, 'loan', -5200.00)
		`, wsID, checkingID, savingsID, investID, ccPaydownID, loanID, prevMonth); err != nil {
			return err
		}

		// Transactions in current month:
		// 1) Paycheck income (+5000.00)
		// 2) Internal transfer Checking -> Savings (-1000 / +1000 linked via transfer_linked_transaction_id) -> must be ignored!
		// 3) Category-assigned refund (+50.00 on Groceries) -> must NOT inflate Total Net Income!
		// 4) Split transaction parent (-300) + children (-200 CC Payoff, -100 Groceries) -> leaf-only counts 200 debt principal paid, not parent!
		// 5) Off-budget investment contribution (+400.00)
		// 6) Loan principal payment (+300.00)
		tInID := uuid.New()
		tXferOutID := uuid.New()
		tXferInID := uuid.New()
		tSplitParentID := uuid.New()

		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (id, workspace_id, account_id, amount, merchant_raw, category_id, transaction_date)
			VALUES
				($1, $2, $3, 5000.00, 'Payroll', NULL, $4::date),
				(gen_random_uuid(), $2, $3, 50.00, 'Grocery Refund', $5, $4::date),
				($6, $2, $3, -300.00, 'Split Payment', NULL, $4::date)
		`, tInID, wsID, checkingID, curTxDate, groceriesCatID, tSplitParentID); err != nil {
			return err
		}

		// Split children
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (workspace_id, account_id, parent_transaction_id, amount, merchant_raw, category_id, transaction_date)
			VALUES
				($1, $2, $3, -200.00, 'Split Payment - CC', $4, $5::date),
				($1, $2, $3, -100.00, 'Split Payment - Groc', $6, $5::date)
		`, wsID, checkingID, tSplitParentID, debtCatID, curTxDate, groceriesCatID); err != nil {
			return err
		}

		// Transfer pair
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (id, workspace_id, account_id, amount, merchant_raw, transaction_date)
			VALUES
				($1, $2, $3, -1000.00, 'Transfer Out', $4::date),
				($5, $2, $6, 1000.00, 'Transfer In', $4::date)
		`, tXferOutID, wsID, checkingID, curTxDate, tXferInID, savingsID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE transactions SET transfer_linked_transaction_id = $2 WHERE id = $1`, tXferOutID, tXferInID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE transactions SET transfer_linked_transaction_id = $2 WHERE id = $1`, tXferInID, tXferOutID); err != nil {
			return err
		}

		// Off-budget investment contribution & loan inflow
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (workspace_id, account_id, amount, merchant_raw, transaction_date)
			VALUES
				($1, $2, 400.00, 'Vanguard Buy', $3::date),
				($1, $4, 300.00, 'Auto Loan Payment', $3::date)
		`, wsID, investID, curTxDate, loanID); err != nil {
			return err
		}

		// 4 months ago income (+2000.00) so 3M vs 6M timeframe returns different Savings Rate!
		if _, err := tx.Exec(ctx, `
			INSERT INTO transactions (workspace_id, account_id, amount, merchant_raw, transaction_date)
			VALUES ($1, $2, 2000.00, 'Old Payroll', $3::date)
		`, wsID, checkingID, oldTxDate); err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		t.Fatalf("seed primary workspace: %v", err)
	}

	// Seed huge account in other workspace to verify RLS does NOT leak across tenants
	err = db.WithWorkspaceTx(ctx, appPool, otherUserID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO accounts (workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, 'Billionaire Checking', 'checking', 999999.00, TRUE)
		`, otherWSID)
		return err
	})
	if err != nil {
		t.Fatalf("seed other workspace: %v", err)
	}

	// Verify trigger captured current-month snapshots under RLS
	var snapCount int
	if err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT COUNT(*)::int FROM account_balance_snapshots
			WHERE workspace_id = $1 AND snapshot_month = $2::date
		`, wsID, curMonth).Scan(&snapCount)
	}); err != nil {
		t.Fatalf("query snapshots: %v", err)
	}
	if snapCount != 5 {
		t.Fatalf("expected 5 current-month snapshots from trigger, got %d", snapCount)
	}

	router := chi.NewRouter()
	insights.RegisterRoutes(router, appPool)

	doReq := func(uid uuid.UUID, role middleware.WorkspaceRole, method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		ctxWithUser := context.WithValue(req.Context(), middleware.UserIDKey, uid)
		ctxWithWS := middleware.WithWorkspaceContext(ctxWithUser, middleware.WorkspaceContext{
			WorkspaceID: wsID,
			UserID:      uid,
			Role:        role,
		})
		req = req.WithContext(db.WithWorkspaceID(ctxWithWS, wsID))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Fetch 3M pulse
	rec3M := doReq(userID, middleware.RoleOwner, http.MethodGet, "/api/v1/insights/pulse?preset=3M", nil)
	if rec3M.Code != http.StatusOK {
		t.Fatalf("GET pulse 3M status = %d, body = %s", rec3M.Code, rec3M.Body.String())
	}
	var pulse3M insights.PulseResponse
	if err := json.Unmarshal(rec3M.Body.Bytes(), &pulse3M); err != nil {
		t.Fatalf("decode 3M pulse: %v", err)
	}

	if !pulse3M.NetWorth.TotalNetWorth.Equal(decimal.NewFromFloat(11000.00)) {
		t.Fatalf("NetWorth = %s, want 11000.00", pulse3M.NetWorth.TotalNetWorth)
	}
	if !pulse3M.NetWorth.MoMAvailable || pulse3M.NetWorth.MoMChangeAmount == nil || !pulse3M.NetWorth.MoMChangeAmount.Equal(decimal.NewFromFloat(3400.00)) {
		t.Fatalf("unexpected MoM net worth: %+v", pulse3M.NetWorth)
	}
	if !pulse3M.LiquidAssets.Total.Equal(decimal.NewFromFloat(17000.00)) {
		t.Fatalf("LiquidAssets.Total = %s, want 17000.00", pulse3M.LiquidAssets.Total)
	}
	if !pulse3M.TotalDebt.Total.Equal(decimal.NewFromFloat(6000.00)) {
		t.Fatalf("TotalDebt.Total = %s, want 6000.00", pulse3M.TotalDebt.Total)
	}

	// 3M Savings Rate:
	// TotalNetIncome = 5000.00 (excludes 1000 transfer and 50 category refund)
	// NetSinkingFundAdditions = 500.00 (EF planned in curMonth)
	// InvestmentContributions = 400.00
	// DebtPrincipalPaid = 200.00 (split CC Payoff) + 300.00 (loan inflow) = 500.00
	// TotalSaved = 1400.00 -> 1400 / 5000 = 28.0%
	if !pulse3M.SavingsRate.Available || !pulse3M.SavingsRate.TotalNetIncome.Equal(decimal.NewFromFloat(5000.00)) {
		t.Fatalf("unexpected 3M savings income: %+v", pulse3M.SavingsRate)
	}
	if !pulse3M.SavingsRate.TotalSaved.Equal(decimal.NewFromFloat(1400.00)) || pulse3M.SavingsRate.RatePct == nil || !pulse3M.SavingsRate.RatePct.Equal(decimal.NewFromFloat(28.0)) {
		t.Fatalf("unexpected 3M savings rate: %+v", pulse3M.SavingsRate)
	}

	// Emergency Runway:
	// Liquid cash = 3000 + 4000 = 7000.00, EF balance = 500.00, UnreservedCash = 7000 - 500 = 6500.00
	// TotalRunwayCash = 500 + 6500 = 7000.00
	// Essentials = Rent (1500) + Groceries (500) = 2000.00
	// Runway = 7000 / 2000 = 3.5 Months
	if pulse3M.EmergencyRunway.Status != insights.RunwayStatusReady || pulse3M.EmergencyRunway.RunwayMonths == nil || !pulse3M.EmergencyRunway.RunwayMonths.Equal(decimal.NewFromFloat(3.5)) {
		t.Fatalf("unexpected EmergencyRunway: %+v", pulse3M.EmergencyRunway)
	}

	// 2. Fetch 6M pulse -> SavingsRate updates (income 5000+2000 = 7000, sinking 500+500 = 1000, total saved 1900), point-in-time unchanged
	rec6M := doReq(userID, middleware.RoleOwner, http.MethodGet, "/api/v1/insights/pulse?preset=6M", nil)
	if rec6M.Code != http.StatusOK {
		t.Fatalf("GET pulse 6M status = %d", rec6M.Code)
	}
	var pulse6M insights.PulseResponse
	_ = json.Unmarshal(rec6M.Body.Bytes(), &pulse6M)
	if !pulse6M.SavingsRate.TotalNetIncome.Equal(decimal.NewFromFloat(7000.00)) {
		t.Fatalf("6M TotalNetIncome = %s, want 7000.00", pulse6M.SavingsRate.TotalNetIncome)
	}
	if !pulse6M.NetWorth.TotalNetWorth.Equal(pulse3M.NetWorth.TotalNetWorth) {
		t.Fatalf("point-in-time NetWorth changed across timeframes")
	}

	// 3. Read-only member can GET pulse, cannot PUT essentials
	recROGet := doReq(readOnlyUserID, middleware.RoleReadOnly, http.MethodGet, "/api/v1/insights/pulse", nil)
	if recROGet.Code != http.StatusOK {
		t.Fatalf("read-only GET pulse = %d, want 200", recROGet.Code)
	}
	recROPut := doReq(readOnlyUserID, middleware.RoleReadOnly, http.MethodPut, "/api/v1/insights/essentials", map[string]any{
		"essential_category_ids": []uuid.UUID{rentCatID},
	})
	if recROPut.Code != http.StatusForbidden {
		t.Fatalf("read-only PUT essentials = %d, want 403", recROPut.Code)
	}

	// 4. Owner updates essentials to empty -> Runway becomes NEEDS_ESSENTIALS
	recEmpty := doReq(userID, middleware.RoleOwner, http.MethodPut, "/api/v1/insights/essentials", map[string]any{
		"essential_category_ids": []uuid.UUID{},
	})
	if recEmpty.Code != http.StatusOK {
		t.Fatalf("PUT empty essentials = %d, body = %s", recEmpty.Code, recEmpty.Body.String())
	}
	recAfterEmpty := doReq(userID, middleware.RoleOwner, http.MethodGet, "/api/v1/insights/pulse", nil)
	var pulseEmpty insights.PulseResponse
	_ = json.Unmarshal(recAfterEmpty.Body.Bytes(), &pulseEmpty)
	if pulseEmpty.EmergencyRunway.Status != insights.RunwayStatusNeedsEssentials {
		t.Fatalf("expected NEEDS_ESSENTIALS, got %+v", pulseEmpty.EmergencyRunway)
	}

	// 5. Other workspace has no prior snapshots -> MoMAvailable must be false
	reqOther := httptest.NewRequest(http.MethodGet, "/api/v1/insights/pulse", nil)
	ctxOther := context.WithValue(reqOther.Context(), middleware.UserIDKey, otherUserID)
	ctxOther = middleware.WithWorkspaceContext(ctxOther, middleware.WorkspaceContext{
		WorkspaceID: otherWSID,
		UserID:      otherUserID,
		Role:        middleware.RoleOwner,
	})
	reqOther = reqOther.WithContext(db.WithWorkspaceID(ctxOther, otherWSID))
	recOther := httptest.NewRecorder()
	router.ServeHTTP(recOther, reqOther)
	var pulseOther insights.PulseResponse
	_ = json.Unmarshal(recOther.Body.Bytes(), &pulseOther)
	if pulseOther.NetWorth.MoMAvailable {
		t.Fatalf("expected MoMAvailable=false for workspace without prior snapshots")
	}
}

// TestInsightsRunway_CombinedSavingsFundsAndExclusions verifies the emergency runway
// combines every non-SWEEP savings category regardless of name, that categories can be
// excluded via excluded_runway_category_ids, that omitting the field preserves existing
// exclusions, and that cross-workspace IDs are rejected.
func TestInsightsRunway_CombinedSavingsFundsAndExclusions(t *testing.T) {
	adminPool, appPool, wsID, userID := openInsightsTestDB(t)
	ctx := context.Background()

	otherWSID := uuid.New()
	otherUserID := uuid.New()
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Other Runway WS')", otherWSID); err != nil {
		t.Fatalf("create other workspace: %v", err)
	}
	if _, err := adminPool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", otherWSID, otherUserID); err != nil {
		t.Fatalf("create other member: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", otherWSID)
	})

	var foreignCatID uuid.UUID
	err := db.WithWorkspaceTx(ctx, appPool, otherUserID, func(tx pgx.Tx) error {
		foreignCatID = uuid.New()
		_, err := tx.Exec(ctx, `
			INSERT INTO categories (id, workspace_id, name, group_name, monthly_budget, rollover_mode)
			VALUES ($1, $2, 'Foreign Fund', 'Sinking Funds', 100.00, 'TARGET_CAP')
		`, foreignCatID, otherWSID)
		return err
	})
	if err != nil {
		t.Fatalf("seed other workspace: %v", err)
	}

	rentCatID := uuid.New()
	vacationCatID := uuid.New()
	carFundCatID := uuid.New()

	// No monthly_budget_metadata: exercises the categories-only fallback path.
	// Note "New Car Fund" deliberately matches nothing name-wise (no '%emergency%').
	err = db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO categories (id, workspace_id, name, group_name, monthly_budget, rollover_mode, is_essential, sort_order)
			VALUES
				($1, $3, 'Rent', 'Essentials', 1500.00, 'SWEEP', TRUE, 1),
				($2, $3, 'Vacation Fund', 'Sinking Funds', 1000.00, 'TARGET_CAP', FALSE, 2),
				($4, $3, 'New Car Fund', 'Sinking Funds', 500.00, 'TARGET_CAP', FALSE, 3)
		`, rentCatID, vacationCatID, wsID, carFundCatID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO accounts (workspace_id, name, type, current_balance, is_on_budget)
			VALUES ($1, 'Runway Checking', 'checking', 5000.00, TRUE)
		`, wsID)
		return err
	})
	if err != nil {
		t.Fatalf("seed runway workspace: %v", err)
	}

	router := chi.NewRouter()
	insights.RegisterRoutes(router, appPool)

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		ctxWithUser := context.WithValue(req.Context(), middleware.UserIDKey, userID)
		ctxWithWS := middleware.WithWorkspaceContext(ctxWithUser, middleware.WorkspaceContext{
			WorkspaceID: wsID,
			UserID:      userID,
			Role:        middleware.RoleOwner,
		})
		req = req.WithContext(db.WithWorkspaceID(ctxWithWS, wsID))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	getRunway := func(t *testing.T) insights.EmergencyRunwayMetric {
		t.Helper()
		rec := doReq(http.MethodGet, "/api/v1/insights/pulse", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET pulse = %d, body = %s", rec.Code, rec.Body.String())
		}
		var pulse insights.PulseResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &pulse); err != nil {
			t.Fatalf("decode pulse: %v", err)
		}
		return pulse.EmergencyRunway
	}

	// 1. All non-SWEEP funds combine regardless of name:
	// buffer 5000, reserved 1000 + 500 = 1500, unallocated 3500, total runway = 5000.
	rw := getRunway(t)
	if !rw.EmergencyFundBalance.Equal(decimal.NewFromFloat(1500.00)) {
		t.Fatalf("EmergencyFundBalance = %s, want 1500.00", rw.EmergencyFundBalance)
	}
	if !rw.UnallocatedLiquidCash.Equal(decimal.NewFromFloat(3500.00)) {
		t.Fatalf("UnallocatedLiquidCash = %s, want 3500.00", rw.UnallocatedLiquidCash)
	}
	if !rw.TotalRunwayCash.Equal(decimal.NewFromFloat(5000.00)) {
		t.Fatalf("TotalRunwayCash = %s, want 5000.00 (capped at solvency buffer)", rw.TotalRunwayCash)
	}
	if rw.Status != insights.RunwayStatusReady || rw.RunwayMonths == nil || !rw.RunwayMonths.Equal(decimal.NewFromFloat(3.3)) {
		t.Fatalf("unexpected runway: %+v", rw)
	}

	// 2. Exclude the Vacation Fund -> runway drops by 1000.
	recExcl := doReq(http.MethodPut, "/api/v1/insights/essentials", map[string]any{
		"essential_category_ids":       []uuid.UUID{rentCatID},
		"excluded_runway_category_ids": []uuid.UUID{vacationCatID},
	})
	if recExcl.Code != http.StatusOK {
		t.Fatalf("PUT excluded runway = %d, body = %s", recExcl.Code, recExcl.Body.String())
	}
	rw = getRunway(t)
	if !rw.EmergencyFundBalance.Equal(decimal.NewFromFloat(500.00)) {
		t.Fatalf("EmergencyFundBalance after exclusion = %s, want 500.00", rw.EmergencyFundBalance)
	}
	if !rw.TotalRunwayCash.Equal(decimal.NewFromFloat(4000.00)) {
		t.Fatalf("TotalRunwayCash after exclusion = %s, want 4000.00", rw.TotalRunwayCash)
	}

	// 3. Omitting excluded_runway_category_ids preserves the existing exclusion.
	recPreserve := doReq(http.MethodPut, "/api/v1/insights/essentials", map[string]any{
		"essential_category_ids": []uuid.UUID{rentCatID},
	})
	if recPreserve.Code != http.StatusOK {
		t.Fatalf("PUT preserving exclusions = %d, body = %s", recPreserve.Code, recPreserve.Body.String())
	}
	rw = getRunway(t)
	if !rw.EmergencyFundBalance.Equal(decimal.NewFromFloat(500.00)) {
		t.Fatalf("EmergencyFundBalance after omitted field = %s, want 500.00 (preserved)", rw.EmergencyFundBalance)
	}

	// 4. Cross-workspace exclusion IDs are rejected with 400.
	recForeign := doReq(http.MethodPut, "/api/v1/insights/essentials", map[string]any{
		"essential_category_ids":       []uuid.UUID{rentCatID},
		"excluded_runway_category_ids": []uuid.UUID{foreignCatID},
	})
	if recForeign.Code != http.StatusBadRequest {
		t.Fatalf("PUT foreign exclusion = %d, want 400, body = %s", recForeign.Code, recForeign.Body.String())
	}

	// 5. Explicit empty array clears all exclusions.
	recClear := doReq(http.MethodPut, "/api/v1/insights/essentials", map[string]any{
		"essential_category_ids":       []uuid.UUID{rentCatID},
		"excluded_runway_category_ids": []uuid.UUID{},
	})
	if recClear.Code != http.StatusOK {
		t.Fatalf("PUT clearing exclusions = %d, body = %s", recClear.Code, recClear.Body.String())
	}
	rw = getRunway(t)
	if !rw.EmergencyFundBalance.Equal(decimal.NewFromFloat(1500.00)) {
		t.Fatalf("EmergencyFundBalance after clear = %s, want 1500.00", rw.EmergencyFundBalance)
	}
}

package insights_test

import (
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
)

func TestDebtPaydown_Endpoint_BalanceSheet_And_SavingsRate(t *testing.T) {
	adminPool, appPool, wsID, ownerID := openInsightsTestDB(t)
	ctx := context.Background()

	var loanCatID uuid.UUID
	if err := adminPool.QueryRow(ctx, `
		INSERT INTO categories (workspace_id, group_name, name, sort_order)
		VALUES ($1, 'Debt', 'Student Loans', 1)
		RETURNING id
	`, wsID).Scan(&loanCatID); err != nil {
		t.Fatalf("seed category: %v", err)
	}

	checkingID := uuid.New()
	loan1ID := uuid.New()
	loan2ID := uuid.New()
	unlinkedLoanID := uuid.New()
	now := time.Now().UTC()
	curMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	prevMonth := curMonth.AddDate(0, -1, 0)

	if _, err := adminPool.Exec(ctx, `
		INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget, card_mode, initial_debt_baseline, apr_percentage, debt_payoff_category_id)
		VALUES
			($1, $2, 'Checking', 'checking', 5000.00, TRUE, 'PAY_IN_FULL', 0, 0, NULL),
			($3, $2, 'Nelnet Loan A', 'loan', -8500.00, FALSE, 'PAY_IN_FULL', 10000.00, 4.5, $6),
			($4, $2, 'Nelnet Loan B', 'loan', -4000.00, FALSE, 'PAY_IN_FULL', 5000.00, 5.0, $6),
			($5, $2, 'Unlinked Loan', 'loan', -2000.00, FALSE, 'PAY_IN_FULL', 0, 0, NULL)
	`, checkingID, wsID, loan1ID, loan2ID, unlinkedLoanID, loanCatID); err != nil {
		t.Fatalf("seed accounts: %v", err)
	}

	if _, err := adminPool.Exec(ctx, `
		INSERT INTO account_balance_snapshots (workspace_id, account_id, snapshot_month, account_type, balance)
		VALUES ($1, $2, $3, 'loan', -9000.00)
		ON CONFLICT (workspace_id, account_id, snapshot_month) DO UPDATE SET balance = EXCLUDED.balance
	`, wsID, loan1ID, prevMonth); err != nil {
		t.Fatalf("seed snapshot: %v", err)
	}

	if _, err := adminPool.Exec(ctx, `
		INSERT INTO monthly_category_budgets (workspace_id, category_id, year_month, original_planned, carryover_balance, name, group_name)
		VALUES ($1, $2, $3, 500.00, 0, 'Student Loans', 'Debt')
	`, wsID, loanCatID, curMonth); err != nil {
		t.Fatalf("seed monthly_category_budgets: %v", err)
	}

	// One $500 payment from checking in the shared Student Loans category, plus a $100 income transaction,
	// plus an internal $200 inflow in unlinkedLoanID (counted) and $300 inflow in loan1ID (ignored because loan1 is linked).
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO transactions (workspace_id, account_id, origin, status, amount, merchant_raw, merchant_clean, category_id, transaction_date, is_cleared)
		VALUES
			($1, $2, 'MANUAL_OFFLINE', 'POSTED', 2000.00, 'Employer', 'Employer', NULL, $5, TRUE),
			($1, $2, 'MANUAL_OFFLINE', 'POSTED', -500.00, 'Nelnet', 'Nelnet', $3, $5, TRUE),
			($1, $4, 'MANUAL_OFFLINE', 'POSTED', 200.00, 'Loan Payment', 'Loan Payment', NULL, $5, TRUE),
			($1, $6, 'MANUAL_OFFLINE', 'POSTED', 300.00, 'Loan Payment', 'Loan Payment', NULL, $5, TRUE)
	`, wsID, checkingID, loanCatID, unlinkedLoanID, curMonth, loan1ID); err != nil {
		t.Fatalf("seed transactions: %v", err)
	}

	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctxWithUser := middleware.WithUserContext(req.Context(), ownerID, "owner@test.local", "Owner", nil)
			ctxWithWS := middleware.WithWorkspaceContext(ctxWithUser, middleware.WorkspaceContext{
				WorkspaceID: wsID,
				UserID:      ownerID,
				Role:        middleware.RoleOwner,
			})
			next.ServeHTTP(w, req.WithContext(db.WithWorkspaceID(ctxWithWS, wsID)))
		})
	})
	insights.RegisterRoutes(r, appPool)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/insights/debt-paydown?preset=3M", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/insights/debt-paydown status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var dp insights.DebtPaydownResponse
	if err := json.NewDecoder(rec.Body).Decode(&dp); err != nil {
		t.Fatalf("decode debt paydown: %v", err)
	}
	if len(dp.Items) != 2 {
		t.Fatalf("expected 2 linked debt items, got %d", len(dp.Items))
	}
	if dp.TotalCurrentDebt.StringFixed(2) != "12500.00" {
		t.Fatalf("TotalCurrentDebt = %s, want 12500.00", dp.TotalCurrentDebt.StringFixed(2))
	}
	// Both loans share the Student Loans category: its $500 planned/paid must
	// count once in the response totals, not once per account.
	if dp.TotalPeriodPaid.StringFixed(2) != "500.00" {
		t.Fatalf("TotalPeriodPaid = %s, want 500.00 (shared category must count once)", dp.TotalPeriodPaid.StringFixed(2))
	}
	if dp.TotalPeriodPlanned.StringFixed(2) != "500.00" {
		t.Fatalf("TotalPeriodPlanned = %s, want 500.00 (shared category must count once)", dp.TotalPeriodPlanned.StringFixed(2))
	}

	// Verify Balance Sheet enrichment & Savings Rate deduplication inside WithWorkspaceTx
	err := db.WithWorkspaceTx(ctx, appPool, ownerID, func(tx pgx.Tx) error {
		window, err := insights.ResolveTimeframe(now, "3M", "", "")
		if err != nil {
			return err
		}
		bs, err := insights.ComputeBalanceSheet(ctx, tx, now, window)
		if err != nil {
			return err
		}
		foundLinked := false
		for _, row := range bs.Loans {
			if row.ID == loan1ID {
				foundLinked = true
				if row.DebtPayoffCategoryID == nil || *row.DebtPayoffCategoryID != loanCatID || row.DebtPayoffCategoryName != "Student Loans" {
					t.Fatalf("expected linked category metadata on Balance Sheet loan row, got %+v", row)
				}
			}
		}
		if !foundLinked {
			t.Fatalf("expected loan1ID in Balance Sheet loans")
		}

		pulse, err := insights.ComputePulse(ctx, tx, now, window)
		if err != nil {
			return err
		}
		// $500 from shared linked category (counted once, not twice!) + $200 from unlinked loan = $700
		if pulse.SavingsRate.DebtPrincipalPaid.StringFixed(2) != "700.00" {
			t.Fatalf("DebtPrincipalPaid = %s, want 700.00 (no double-count)", pulse.SavingsRate.DebtPrincipalPaid.StringFixed(2))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WithWorkspaceTx failed: %v", err)
	}
	_ = account.Loan
}

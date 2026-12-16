package insights

import (
	"context"
	"fmt"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// NormalizeSnapshotMonth normalizes any timestamp to the first day of its UTC month at 00:00:00Z.
func NormalizeSnapshotMonth(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func computeSnapshotComponents(accounts []account.Account, items []ManualBalanceItem) BalanceSheetSummary {
	cashTotal := decimal.Zero
	investmentTotal := decimal.Zero
	manualAssetsTotal := decimal.Zero
	illiquidAssetsTotal := decimal.Zero
	ccDebtTotal := decimal.Zero
	loanDebtTotal := decimal.Zero
	linkedLoanDebtTotal := decimal.Zero
	manualLiabilitiesTotal := decimal.Zero
	totalAssets := decimal.Zero
	totalDebt := decimal.Zero

	loanDebtByID := make(map[uuid.UUID]decimal.Decimal)
	for _, a := range accounts {
		bal := a.CurrentBalance.Round(2)
		switch a.Type {
		case account.Checking, account.Savings, account.Cash:
			cashTotal = cashTotal.Add(bal)
			totalAssets = totalAssets.Add(bal)
		case account.Investment, account.Crypto:
			investmentTotal = investmentTotal.Add(bal)
			totalAssets = totalAssets.Add(bal)
		case account.CreditCard:
			if bal.IsNegative() {
				abs := bal.Abs()
				ccDebtTotal = ccDebtTotal.Add(abs)
				totalDebt = totalDebt.Add(abs)
			} else if bal.GreaterThan(decimal.Zero) {
				totalAssets = totalAssets.Add(bal)
			}
		case account.Loan:
			if bal.IsNegative() {
				abs := bal.Abs()
				loanDebtTotal = loanDebtTotal.Add(abs)
				totalDebt = totalDebt.Add(abs)
				loanDebtByID[a.ID] = abs
			} else if bal.GreaterThan(decimal.Zero) {
				totalAssets = totalAssets.Add(bal)
				loanDebtByID[a.ID] = decimal.Zero
			} else {
				loanDebtByID[a.ID] = decimal.Zero
			}
		}
	}

	for _, item := range items {
		val := item.CurrentValue.Round(2)
		if item.Category.IsAsset() {
			manualAssetsTotal = manualAssetsTotal.Add(val)
			totalAssets = totalAssets.Add(val)
			if item.Category.IsIlliquid() {
				illiquidAssetsTotal = illiquidAssetsTotal.Add(val)
			}
			if item.LinkedLoanAccountID != nil {
				if loanDebt, ok := loanDebtByID[*item.LinkedLoanAccountID]; ok {
					linkedLoanDebtTotal = linkedLoanDebtTotal.Add(loanDebt)
				}
			}
		} else {
			manualLiabilitiesTotal = manualLiabilitiesTotal.Add(val)
			totalDebt = totalDebt.Add(val)
		}
	}

	totalAssets = totalAssets.Round(2)
	totalDebt = totalDebt.Round(2)
	return BalanceSheetSummary{
		CashTotal:              cashTotal.Round(2),
		InvestmentTotal:        investmentTotal.Round(2),
		ManualAssetsTotal:      manualAssetsTotal.Round(2),
		IlliquidAssetsTotal:    illiquidAssetsTotal.Round(2),
		CreditCardDebtTotal:    ccDebtTotal.Round(2),
		LoanDebtTotal:          loanDebtTotal.Round(2),
		LinkedLoanDebtTotal:    linkedLoanDebtTotal.Round(2),
		ManualLiabilitiesTotal: manualLiabilitiesTotal.Round(2),
		TotalAssets:            totalAssets,
		TotalDebt:              totalDebt,
		TotalNetWorth:          totalAssets.Sub(totalDebt).Round(2),
	}
}

// CaptureNetWorthSnapshot computes point-in-time balance sheet totals for the active workspace
// inside tx and idempotently upserts the monthly row in net_worth_snapshots.
func CaptureNetWorthSnapshot(ctx context.Context, tx pgx.Tx, snapshotMonth time.Time, now time.Time) (*NetWorthSnapshot, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}

	month := NormalizeSnapshotMonth(snapshotMonth)
	accounts, err := account.NewRepo().ListByWorkspace(ctx, tx)
	if err != nil {
		return nil, fmt.Errorf("failed to load accounts for net worth snapshot: %w", err)
	}
	items, err := ListManualItems(ctx, tx)
	if err != nil {
		return nil, fmt.Errorf("failed to load manual items for net worth snapshot: %w", err)
	}

	summary := computeSnapshotComponents(accounts, items)
	capturedAt := now.UTC()

	snap := &NetWorthSnapshot{
		WorkspaceID:            wsID,
		SnapshotMonth:          month,
		CashTotal:              summary.CashTotal,
		InvestmentTotal:        summary.InvestmentTotal,
		ManualAssetsTotal:      summary.ManualAssetsTotal,
		IlliquidAssetsTotal:    summary.IlliquidAssetsTotal,
		CreditCardDebtTotal:    summary.CreditCardDebtTotal,
		LoanDebtTotal:          summary.LoanDebtTotal,
		LinkedLoanDebtTotal:    summary.LinkedLoanDebtTotal,
		ManualLiabilitiesTotal: summary.ManualLiabilitiesTotal,
		TotalAssets:            summary.TotalAssets,
		TotalDebt:              summary.TotalDebt,
		NetWorth:               summary.TotalNetWorth,
		CapturedAt:             capturedAt,
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO net_worth_snapshots (
			workspace_id, snapshot_month,
			cash_total, investment_total, manual_assets_total, illiquid_assets_total,
			credit_card_debt_total, loan_debt_total, linked_loan_debt_total, manual_liabilities_total,
			total_assets, total_debt, net_worth, captured_at
		) VALUES ($1, $2::date, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		ON CONFLICT (workspace_id, snapshot_month)
		DO UPDATE SET
			cash_total = EXCLUDED.cash_total,
			investment_total = EXCLUDED.investment_total,
			manual_assets_total = EXCLUDED.manual_assets_total,
			illiquid_assets_total = EXCLUDED.illiquid_assets_total,
			credit_card_debt_total = EXCLUDED.credit_card_debt_total,
			loan_debt_total = EXCLUDED.loan_debt_total,
			linked_loan_debt_total = EXCLUDED.linked_loan_debt_total,
			manual_liabilities_total = EXCLUDED.manual_liabilities_total,
			total_assets = EXCLUDED.total_assets,
			total_debt = EXCLUDED.total_debt,
			net_worth = EXCLUDED.net_worth,
			captured_at = EXCLUDED.captured_at
		RETURNING captured_at
	`,
		snap.WorkspaceID, snap.SnapshotMonth,
		snap.CashTotal, snap.InvestmentTotal, snap.ManualAssetsTotal, snap.IlliquidAssetsTotal,
		snap.CreditCardDebtTotal, snap.LoanDebtTotal, snap.LinkedLoanDebtTotal, snap.ManualLiabilitiesTotal,
		snap.TotalAssets, snap.TotalDebt, snap.NetWorth, snap.CapturedAt,
	).Scan(&snap.CapturedAt)
	if err != nil {
		return nil, fmt.Errorf("failed to upsert net worth snapshot: %w", err)
	}

	return snap, nil
}

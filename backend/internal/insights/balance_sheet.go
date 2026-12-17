package insights

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

func resolveAccountInstitution(a account.Account) string {
	if a.PlaidInstitutionName != nil && *a.PlaidInstitutionName != "" {
		return *a.PlaidInstitutionName
	}
	if a.StripeInstitutionName != nil && *a.StripeInstitutionName != "" {
		return *a.StripeInstitutionName
	}
	return ""
}

type accountMonthBalance struct {
	Month   time.Time
	Type    account.AccountType
	Balance decimal.Decimal
}

// BuildBalanceSheet constructs the full Balance Sheet view and historical + live trajectory
// deterministically from accounts, manual items, and historical snapshots.
func BuildBalanceSheet(
	now time.Time,
	window TimeframeWindow,
	accounts []account.Account,
	items []ManualBalanceItem,
	nwSnapshots []NetWorthSnapshot,
	acctSnapshots []accountMonthBalance,
) *BalanceSheetResponse {
	u := now.UTC()
	currentMonth := NormalizeSnapshotMonth(u)
	startMonth := NormalizeSnapshotMonth(window.Start)

	cashAccounts := make([]AssetAccountRow, 0)
	investmentAccounts := make([]AssetAccountRow, 0)
	creditCards := make([]DebtAccountRow, 0)
	loans := make([]DebtAccountRow, 0)
	availableLoans := make([]AvailableLoanOption, 0)

	loanByID := make(map[uuid.UUID]account.Account)
	loanDebtByID := make(map[uuid.UUID]decimal.Decimal)

	for _, a := range accounts {
		bal := a.CurrentBalance.Round(2)
		inst := resolveAccountInstitution(a)
		provider := a.SyncProvider
		if provider == "" {
			provider = "manual"
		}

		switch a.Type {
		case account.Checking, account.Savings, account.Cash:
			cashAccounts = append(cashAccounts, AssetAccountRow{
				ID:              a.ID,
				Name:            a.Name,
				Type:            string(a.Type),
				CurrentBalance:  bal,
				SyncProvider:    provider,
				InstitutionName: inst,
				IsOnBudget:      a.IsOnBudget,
			})
		case account.Investment, account.Crypto:
			investmentAccounts = append(investmentAccounts, AssetAccountRow{
				ID:              a.ID,
				Name:            a.Name,
				Type:            string(a.Type),
				CurrentBalance:  bal,
				SyncProvider:    provider,
				InstitutionName: inst,
				IsOnBudget:      a.IsOnBudget,
			})
		case account.CreditCard:
			debtAmt := decimal.Zero
			if bal.IsNegative() {
				debtAmt = bal.Abs()
			}
			var catID *uuid.UUID
			if a.CardMode == account.DebtPaydown {
				catID = a.DebtPayoffCategoryID
			}
			creditCards = append(creditCards, DebtAccountRow{
				ID:                   a.ID,
				Name:                 a.Name,
				Type:                 string(a.Type),
				Balance:              bal,
				DebtAmount:           debtAmt,
				SyncProvider:         provider,
				InstitutionName:      inst,
				IsOnBudget:           a.IsOnBudget,
				APRPercentage:        a.APRPercentage.Round(2),
				DebtPayoffCategoryID: catID,
			})
		case account.Loan:
			debtAmt := decimal.Zero
			if bal.IsNegative() {
				debtAmt = bal.Abs()
			}
			loanByID[a.ID] = a
			loanDebtByID[a.ID] = debtAmt
			loans = append(loans, DebtAccountRow{
				ID:                   a.ID,
				Name:                 a.Name,
				Type:                 string(a.Type),
				Balance:              bal,
				DebtAmount:           debtAmt,
				SyncProvider:         provider,
				InstitutionName:      inst,
				IsOnBudget:           a.IsOnBudget,
				APRPercentage:        a.APRPercentage.Round(2),
				DebtPayoffCategoryID: a.DebtPayoffCategoryID,
			})
			availableLoans = append(availableLoans, AvailableLoanOption{
				AccountID:       a.ID,
				Name:            a.Name,
				DebtAmount:      debtAmt,
				SyncProvider:    provider,
				InstitutionName: inst,
			})
		}
	}

	linkedAssetByLoanID := make(map[uuid.UUID]ManualBalanceItem)
	manualAssets := make([]ManualAssetRow, 0)
	manualLiabilities := make([]ManualLiabilityRow, 0)

	for _, item := range items {
		val := item.CurrentValue.Round(2)
		days, isStale := computeDaysSinceValued(item.LastValuedAt, u)

		if item.Category.IsAsset() {
			netEquity := val
			var linkedView *LinkedLoanView
			if item.LinkedLoanAccountID != nil {
				if loanAcct, ok := loanByID[*item.LinkedLoanAccountID]; ok {
					loanDebt := loanDebtByID[loanAcct.ID]
					netEquity = val.Sub(loanDebt).Round(2)
					provider := loanAcct.SyncProvider
					if provider == "" {
						provider = "manual"
					}
					linkedView = &LinkedLoanView{
						AccountID:       loanAcct.ID,
						AccountName:     loanAcct.Name,
						SyncProvider:    provider,
						InstitutionName: resolveAccountInstitution(loanAcct),
						LoanBalance:     loanDebt,
					}
					linkedAssetByLoanID[loanAcct.ID] = item
				}
			}

			manualAssets = append(manualAssets, ManualAssetRow{
				ID:              item.ID,
				Name:            item.Name,
				Category:        item.Category,
				CurrentValue:    val,
				LinkedLoan:      linkedView,
				NetEquity:       netEquity,
				LastValuedAt:    item.LastValuedAt.UTC(),
				DaysSinceValued: days,
				IsStale:         isStale,
				UpdatedAt:       item.UpdatedAt.UTC(),
			})
		} else {
			manualLiabilities = append(manualLiabilities, ManualLiabilityRow{
				ID:              item.ID,
				Name:            item.Name,
				Category:        item.Category,
				CurrentValue:    val,
				LastValuedAt:    item.LastValuedAt.UTC(),
				DaysSinceValued: days,
				IsStale:         isStale,
				UpdatedAt:       item.UpdatedAt.UTC(),
			})
		}
	}

	for i := range loans {
		if asset, ok := linkedAssetByLoanID[loans[i].ID]; ok {
			aid := asset.ID
			loans[i].LinkedAssetID = &aid
			loans[i].LinkedAssetName = asset.Name
		}
	}
	for i := range availableLoans {
		if asset, ok := linkedAssetByLoanID[availableLoans[i].AccountID]; ok {
			aid := asset.ID
			availableLoans[i].LinkedItemID = &aid
			availableLoans[i].LinkedItemName = asset.Name
		}
	}

	summary := computeSnapshotComponents(accounts, items)
	trajectory := buildTrajectory(startMonth, currentMonth, summary, nwSnapshots, acctSnapshots)

	return &BalanceSheetResponse{
		AsOfDate:           u.Format("2006-01-02"),
		Timeframe:          window,
		Summary:            summary,
		CashAccounts:       cashAccounts,
		InvestmentAccounts: investmentAccounts,
		ManualAssets:       manualAssets,
		CreditCards:        creditCards,
		Loans:              loans,
		ManualLiabilities:  manualLiabilities,
		AvailableLoans:     availableLoans,
		Trajectory:         trajectory,
	}
}

func buildTrajectory(
	startMonth time.Time,
	currentMonth time.Time,
	liveSummary BalanceSheetSummary,
	nwSnapshots []NetWorthSnapshot,
	acctSnapshots []accountMonthBalance,
) []NetWorthTrajectoryPoint {
	pointsByMonth := make(map[string]NetWorthTrajectoryPoint)

	for _, snap := range nwSnapshots {
		m := NormalizeSnapshotMonth(snap.SnapshotMonth)
		if m.Before(startMonth) || !m.Before(currentMonth) {
			continue
		}
		key := m.Format("2006-01-02")
		pointsByMonth[key] = NetWorthTrajectoryPoint{
			Month:             key,
			Label:             m.Format("Jan '06"),
			CashTotal:         snap.CashTotal.Round(2),
			InvestmentTotal:   snap.InvestmentTotal.Round(2),
			ManualAssetsTotal: snap.ManualAssetsTotal.Round(2),
			TotalAssets:       snap.TotalAssets.Round(2),
			TotalDebt:         snap.TotalDebt.Round(2),
			NetWorth:          snap.NetWorth.Round(2),
			IsLive:            false,
		}
	}

	// Fallback to aggregated account_balance_snapshots for months without a net_worth_snapshots row.
	acctByMonth := make(map[string][]accountMonthBalance)
	for _, s := range acctSnapshots {
		m := NormalizeSnapshotMonth(s.Month)
		if m.Before(startMonth) || !m.Before(currentMonth) {
			continue
		}
		key := m.Format("2006-01-02")
		if _, exists := pointsByMonth[key]; exists {
			continue
		}
		acctByMonth[key] = append(acctByMonth[key], s)
	}

	for key, entries := range acctByMonth {
		m, _ := time.Parse("2006-01-02", key)
		cash := decimal.Zero
		invest := decimal.Zero
		assets := decimal.Zero
		debt := decimal.Zero
		for _, e := range entries {
			bal := e.Balance.Round(2)
			switch e.Type {
			case account.Checking, account.Savings, account.Cash:
				cash = cash.Add(bal)
				assets = assets.Add(bal)
			case account.Investment, account.Crypto:
				invest = invest.Add(bal)
				assets = assets.Add(bal)
			case account.CreditCard, account.Loan:
				if bal.IsNegative() {
					debt = debt.Add(bal.Abs())
				} else if bal.GreaterThan(decimal.Zero) {
					assets = assets.Add(bal)
				}
			}
		}
		assets = assets.Round(2)
		debt = debt.Round(2)
		pointsByMonth[key] = NetWorthTrajectoryPoint{
			Month:             key,
			Label:             m.Format("Jan '06"),
			CashTotal:         cash.Round(2),
			InvestmentTotal:   invest.Round(2),
			ManualAssetsTotal: decimal.Zero.Round(2),
			TotalAssets:       assets,
			TotalDebt:         debt,
			NetWorth:          assets.Sub(debt).Round(2),
			IsLive:            false,
		}
	}

	keys := make([]string, 0, len(pointsByMonth))
	for k := range pointsByMonth {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	trajectory := make([]NetWorthTrajectoryPoint, 0, len(keys)+1)
	for _, k := range keys {
		trajectory = append(trajectory, pointsByMonth[k])
	}

	// Always append the live "Current" point at the right edge so edits reflect immediately.
	trajectory = append(trajectory, NetWorthTrajectoryPoint{
		Month:             currentMonth.Format("2006-01-02"),
		Label:             "Current",
		CashTotal:         liveSummary.CashTotal,
		InvestmentTotal:   liveSummary.InvestmentTotal,
		ManualAssetsTotal: liveSummary.ManualAssetsTotal,
		TotalAssets:       liveSummary.TotalAssets,
		TotalDebt:         liveSummary.TotalDebt,
		NetWorth:          liveSummary.TotalNetWorth,
		IsLive:            true,
	})

	return trajectory
}

// ComputeBalanceSheet queries accounts, manual items, and historical snapshots under RLS
// and returns the unified Balance Sheet and Net Worth Trajectory.
func ComputeBalanceSheet(ctx context.Context, tx pgx.Tx, now time.Time, window TimeframeWindow) (*BalanceSheetResponse, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}

	accounts, err := account.NewRepo().ListByWorkspace(ctx, tx)
	if err != nil {
		return nil, fmt.Errorf("failed to load accounts for balance sheet: %w", err)
	}

	items, err := ListManualItems(ctx, tx)
	if err != nil {
		return nil, err
	}

	startMonth := NormalizeSnapshotMonth(window.Start)
	currentMonth := NormalizeSnapshotMonth(now)

	nwSnapshots, err := loadNetWorthSnapshotsInRange(ctx, tx, wsID, startMonth, currentMonth)
	if err != nil {
		return nil, err
	}

	acctSnapshots, err := loadAccountSnapshotsInRange(ctx, tx, wsID, startMonth, currentMonth)
	if err != nil {
		return nil, err
	}

	resp := BuildBalanceSheet(now, window, accounts, items, nwSnapshots, acctSnapshots)
	if err := enrichDebtCategoryNames(ctx, tx, wsID, resp); err != nil {
		return nil, err
	}
	return resp, nil
}

func enrichDebtCategoryNames(ctx context.Context, tx pgx.Tx, wsID uuid.UUID, resp *BalanceSheetResponse) error {
	if resp == nil {
		return nil
	}
	catIDs := make([]uuid.UUID, 0)
	seen := make(map[uuid.UUID]struct{})
	for _, row := range resp.CreditCards {
		if row.DebtPayoffCategoryID != nil {
			if _, ok := seen[*row.DebtPayoffCategoryID]; !ok {
				seen[*row.DebtPayoffCategoryID] = struct{}{}
				catIDs = append(catIDs, *row.DebtPayoffCategoryID)
			}
		}
	}
	for _, row := range resp.Loans {
		if row.DebtPayoffCategoryID != nil {
			if _, ok := seen[*row.DebtPayoffCategoryID]; !ok {
				seen[*row.DebtPayoffCategoryID] = struct{}{}
				catIDs = append(catIDs, *row.DebtPayoffCategoryID)
			}
		}
	}
	if len(catIDs) == 0 {
		return nil
	}

	rows, err := tx.Query(ctx, `
		SELECT id, name
		FROM categories
		WHERE workspace_id = $1 AND id = ANY($2)
	`, wsID, catIDs)
	if err != nil {
		return fmt.Errorf("failed to load linked debt category names: %w", err)
	}
	defer rows.Close()

	names := make(map[uuid.UUID]string, len(catIDs))
	for rows.Next() {
		var id uuid.UUID
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return fmt.Errorf("failed to scan linked debt category name: %w", err)
		}
		names[id] = name
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("error iterating linked debt category names: %w", err)
	}

	for i := range resp.CreditCards {
		if resp.CreditCards[i].DebtPayoffCategoryID != nil {
			resp.CreditCards[i].DebtPayoffCategoryName = names[*resp.CreditCards[i].DebtPayoffCategoryID]
		}
	}
	for i := range resp.Loans {
		if resp.Loans[i].DebtPayoffCategoryID != nil {
			resp.Loans[i].DebtPayoffCategoryName = names[*resp.Loans[i].DebtPayoffCategoryID]
		}
	}
	return nil
}

func loadNetWorthSnapshotsInRange(
	ctx context.Context,
	tx pgx.Tx,
	wsID uuid.UUID,
	startMonth time.Time,
	currentMonth time.Time,
) ([]NetWorthSnapshot, error) {
	rows, err := tx.Query(ctx, `
		SELECT workspace_id, snapshot_month,
		       cash_total, investment_total, manual_assets_total, illiquid_assets_total,
		       credit_card_debt_total, loan_debt_total, linked_loan_debt_total, manual_liabilities_total,
		       total_assets, total_debt, net_worth, captured_at
		FROM net_worth_snapshots
		WHERE workspace_id = $1
		  AND snapshot_month >= $2::date
		  AND snapshot_month < $3::date
		ORDER BY snapshot_month ASC
	`, wsID, startMonth, currentMonth)
	if err != nil {
		return nil, fmt.Errorf("failed to load net worth snapshots: %w", err)
	}
	defer rows.Close()

	snaps := make([]NetWorthSnapshot, 0)
	for rows.Next() {
		var s NetWorthSnapshot
		if err := rows.Scan(
			&s.WorkspaceID, &s.SnapshotMonth,
			&s.CashTotal, &s.InvestmentTotal, &s.ManualAssetsTotal, &s.IlliquidAssetsTotal,
			&s.CreditCardDebtTotal, &s.LoanDebtTotal, &s.LinkedLoanDebtTotal, &s.ManualLiabilitiesTotal,
			&s.TotalAssets, &s.TotalDebt, &s.NetWorth, &s.CapturedAt,
		); err != nil {
			return nil, fmt.Errorf("failed to scan net worth snapshot: %w", err)
		}
		snaps = append(snaps, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating net worth snapshots: %w", err)
	}
	return snaps, nil
}

func loadAccountSnapshotsInRange(
	ctx context.Context,
	tx pgx.Tx,
	wsID uuid.UUID,
	startMonth time.Time,
	currentMonth time.Time,
) ([]accountMonthBalance, error) {
	rows, err := tx.Query(ctx, `
		SELECT snapshot_month, account_type::text, balance
		FROM account_balance_snapshots
		WHERE workspace_id = $1
		  AND snapshot_month >= $2::date
		  AND snapshot_month < $3::date
		ORDER BY snapshot_month ASC
	`, wsID, startMonth, currentMonth)
	if err != nil {
		return nil, fmt.Errorf("failed to load historical account snapshots: %w", err)
	}
	defer rows.Close()

	snaps := make([]accountMonthBalance, 0)
	for rows.Next() {
		var rawType string
		var s accountMonthBalance
		if err := rows.Scan(&s.Month, &rawType, &s.Balance); err != nil {
			return nil, fmt.Errorf("failed to scan account month snapshot: %w", err)
		}
		s.Type = account.AccountType(rawType)
		snaps = append(snaps, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating account month snapshots: %w", err)
	}
	return snaps, nil
}

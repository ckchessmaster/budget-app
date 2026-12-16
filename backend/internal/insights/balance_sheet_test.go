package insights

import (
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestBuildBalanceSheet_PairedEquityAndUnifiedDebt(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	window, err := ResolveTimeframe(now, "3M", "", "")
	if err != nil {
		t.Fatalf("ResolveTimeframe: %v", err)
	}

	checkingID := uuid.New()
	investID := uuid.New()
	ccID := uuid.New()
	mortgageID := uuid.New()
	autoLoanID := uuid.New()
	unlinkedLoanID := uuid.New()

	homeID := uuid.New()
	carID := uuid.New()
	familyDebtID := uuid.New()

	plaidInst := "Fidelity"
	accounts := []account.Account{
		{ID: checkingID, Name: "Checking", Type: account.Checking, CurrentBalance: decimal.NewFromFloat(5000.00), IsOnBudget: true, SyncProvider: "manual"},
		{ID: investID, Name: "401(k)", Type: account.Investment, CurrentBalance: decimal.NewFromFloat(50000.00), IsOnBudget: false, SyncProvider: "plaid", PlaidInstitutionName: &plaidInst},
		{ID: ccID, Name: "Sapphire", Type: account.CreditCard, CurrentBalance: decimal.NewFromFloat(-1200.00), IsOnBudget: true, SyncProvider: "simplefin"},
		{ID: mortgageID, Name: "Mortgage", Type: account.Loan, CurrentBalance: decimal.NewFromFloat(-250000.00), IsOnBudget: false, SyncProvider: "simplefin"},
		{ID: autoLoanID, Name: "Auto Loan", Type: account.Loan, CurrentBalance: decimal.NewFromFloat(-22000.00), IsOnBudget: false, SyncProvider: "manual"},
		{ID: unlinkedLoanID, Name: "Student Loan", Type: account.Loan, CurrentBalance: decimal.NewFromFloat(-8000.00), IsOnBudget: false, SyncProvider: "manual"},
	}

	items := []ManualBalanceItem{
		{
			ID:                  homeID,
			Name:                "Primary Home",
			Category:            ManualCategoryRealEstate,
			CurrentValue:        decimal.NewFromFloat(400000.00),
			LinkedLoanAccountID: &mortgageID,
			LastValuedAt:        now.AddDate(0, 0, -90), // exactly 90 days -> NOT stale (>90 is stale)
		},
		{
			ID:                  carID,
			Name:                "Family Car",
			Category:            ManualCategoryVehicle,
			CurrentValue:        decimal.NewFromFloat(18000.00), // underwater vs 22k auto loan
			LinkedLoanAccountID: &autoLoanID,
			LastValuedAt:        now.AddDate(0, 0, -91), // 91 days -> stale
		},
		{
			ID:           familyDebtID,
			Name:         "Family Loan",
			Category:     ManualCategoryOtherLiability,
			CurrentValue: decimal.NewFromFloat(3500.00),
			LastValuedAt: now.AddDate(0, 0, -89), // 89 days -> NOT stale
		},
	}

	oct := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	nov := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	nwSnapshots := []NetWorthSnapshot{
		{
			SnapshotMonth:     nov,
			CashTotal:         decimal.NewFromFloat(4500.00),
			InvestmentTotal:   decimal.NewFromFloat(49000.00),
			ManualAssetsTotal: decimal.NewFromFloat(418000.00),
			TotalAssets:       decimal.NewFromFloat(471500.00),
			TotalDebt:         decimal.NewFromFloat(285000.00),
			NetWorth:          decimal.NewFromFloat(186500.00),
		},
	}
	// October has only account_balance_snapshots (fallback path)
	acctSnapshots := []accountMonthBalance{
		{Month: oct, Type: account.Checking, Balance: decimal.NewFromFloat(4000.00)},
		{Month: oct, Type: account.Investment, Balance: decimal.NewFromFloat(48000.00)},
		{Month: oct, Type: account.Loan, Balance: decimal.NewFromFloat(-282000.00)},
		// Nov in account_balance_snapshots should be ignored because net_worth_snapshots has Nov
		{Month: nov, Type: account.Checking, Balance: decimal.NewFromFloat(1.00)},
	}

	resp := BuildBalanceSheet(now, window, accounts, items, nwSnapshots, acctSnapshots)

	// TotalAssets = 5000 + 50000 + 400000 + 18000 = 473000.00
	// TotalDebt = 1200 + 250000 + 22000 + 8000 + 3500 = 284700.00
	// NetWorth = 188300.00 (no double-counting of linked loans!)
	if !resp.Summary.TotalAssets.Equal(decimal.NewFromFloat(473000.00)) {
		t.Fatalf("TotalAssets = %s, want 473000.00", resp.Summary.TotalAssets)
	}
	if !resp.Summary.TotalDebt.Equal(decimal.NewFromFloat(284700.00)) {
		t.Fatalf("TotalDebt = %s, want 284700.00", resp.Summary.TotalDebt)
	}
	if !resp.Summary.TotalNetWorth.Equal(decimal.NewFromFloat(188300.00)) {
		t.Fatalf("TotalNetWorth = %s, want 188300.00", resp.Summary.TotalNetWorth)
	}
	if !resp.Summary.LinkedLoanDebtTotal.Equal(decimal.NewFromFloat(272000.00)) {
		t.Fatalf("LinkedLoanDebtTotal = %s, want 272000.00", resp.Summary.LinkedLoanDebtTotal)
	}

	if len(resp.ManualAssets) != 2 {
		t.Fatalf("ManualAssets len = %d, want 2", len(resp.ManualAssets))
	}
	home := resp.ManualAssets[0]
	if !home.NetEquity.Equal(decimal.NewFromFloat(150000.00)) {
		t.Fatalf("Primary Home NetEquity = %s, want 150000.00", home.NetEquity)
	}
	if home.IsStale || home.DaysSinceValued != 90 {
		t.Fatalf("Primary Home staleness = (%v, %d), want (false, 90)", home.IsStale, home.DaysSinceValued)
	}

	car := resp.ManualAssets[1]
	if !car.NetEquity.Equal(decimal.NewFromFloat(-4000.00)) {
		t.Fatalf("Family Car NetEquity = %s, want -4000.00", car.NetEquity)
	}
	if !car.IsStale || car.DaysSinceValued != 91 {
		t.Fatalf("Family Car staleness = (%v, %d), want (true, 91)", car.IsStale, car.DaysSinceValued)
	}

	if len(resp.ManualLiabilities) != 1 || resp.ManualLiabilities[0].IsStale || resp.ManualLiabilities[0].DaysSinceValued != 89 {
		t.Fatalf("unexpected ManualLiabilities: %+v", resp.ManualLiabilities)
	}

	// Verify linked loan annotations in unified Debt Loans list
	linkedCount := 0
	for _, l := range resp.Loans {
		if l.ID == mortgageID {
			if l.LinkedAssetID == nil || *l.LinkedAssetID != homeID || l.LinkedAssetName != "Primary Home" {
				t.Fatalf("Mortgage missing linked asset annotation: %+v", l)
			}
			linkedCount++
		}
		if l.ID == unlinkedLoanID && l.LinkedAssetID != nil {
			t.Fatalf("Student Loan should not be linked: %+v", l)
		}
	}
	if linkedCount != 1 {
		t.Fatalf("expected Mortgage annotation in Loans")
	}

	// Trajectory should have Oct (fallback), Nov (net_worth_snapshots), and Current (live)
	if len(resp.Trajectory) != 3 {
		t.Fatalf("Trajectory len = %d, want 3", len(resp.Trajectory))
	}
	if resp.Trajectory[0].Month != "2026-10-01" || !resp.Trajectory[0].NetWorth.Equal(decimal.NewFromFloat(-230000.00)) || resp.Trajectory[0].IsLive {
		t.Fatalf("unexpected Oct point: %+v", resp.Trajectory[0])
	}
	if resp.Trajectory[1].Month != "2026-11-01" || !resp.Trajectory[1].NetWorth.Equal(decimal.NewFromFloat(186500.00)) || resp.Trajectory[1].IsLive {
		t.Fatalf("unexpected Nov point: %+v", resp.Trajectory[1])
	}
	if resp.Trajectory[2].Label != "Current" || !resp.Trajectory[2].IsLive || !resp.Trajectory[2].NetWorth.Equal(decimal.NewFromFloat(188300.00)) {
		t.Fatalf("unexpected live point: %+v", resp.Trajectory[2])
	}

	// Pulse helper with manual items matches Balance Sheet totals
	nwMetric, _, debtMetric := computeBalanceSheetMetricsWithManual(accounts, items)
	if !nwMetric.TotalNetWorth.Equal(resp.Summary.TotalNetWorth) || !debtMetric.ManualLiabilitiesDebt.Equal(decimal.NewFromFloat(3500.00)) {
		t.Fatalf("Pulse metrics mismatch: nw=%+v debt=%+v", nwMetric, debtMetric)
	}
	if debtMetric.DebtAccountCount != 5 {
		t.Fatalf("DebtAccountCount = %d, want 5 (1 cc + 3 loans + 1 manual liability)", debtMetric.DebtAccountCount)
	}
}

func TestBuildBalanceSheet_IncludesCryptoInInvestmentsAndNetWorth(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	window, err := ResolveTimeframe(now, "3M", "", "")
	if err != nil {
		t.Fatalf("ResolveTimeframe: %v", err)
	}

	accounts := []account.Account{
		{ID: uuid.New(), Name: "Checking", Type: account.Checking, CurrentBalance: decimal.NewFromFloat(1000.00), IsOnBudget: true, SyncProvider: "manual"},
		{ID: uuid.New(), Name: "401k", Type: account.Investment, CurrentBalance: decimal.NewFromFloat(10000.00), IsOnBudget: false, SyncProvider: "manual"},
		{ID: uuid.New(), Name: "Coinbase", Type: account.Crypto, CurrentBalance: decimal.NewFromFloat(2500.50), IsOnBudget: false, SyncProvider: "simplefin"},
	}

	resp := BuildBalanceSheet(now, window, accounts, nil, nil, nil)
	if !resp.Summary.InvestmentTotal.Equal(decimal.NewFromFloat(12500.50)) {
		t.Fatalf("InvestmentTotal = %s, want 12500.50", resp.Summary.InvestmentTotal)
	}
	if !resp.Summary.TotalAssets.Equal(decimal.NewFromFloat(13500.50)) {
		t.Fatalf("TotalAssets = %s, want 13500.50", resp.Summary.TotalAssets)
	}
	if len(resp.InvestmentAccounts) != 2 {
		t.Fatalf("InvestmentAccounts len = %d, want 2", len(resp.InvestmentAccounts))
	}
	var foundCrypto bool
	for _, row := range resp.InvestmentAccounts {
		if row.Type == string(account.Crypto) && row.Name == "Coinbase" {
			foundCrypto = true
		}
	}
	if !foundCrypto {
		t.Fatalf("expected crypto account row in InvestmentAccounts: %+v", resp.InvestmentAccounts)
	}
}

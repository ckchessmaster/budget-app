package insights

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestBuildDebtPaydown_SeriesAndAmortization(t *testing.T) {
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	window, err := ResolveTimeframe(now, "3M", "", "")
	if err != nil {
		t.Fatalf("ResolveTimeframe: %v", err)
	}

	loanID := uuid.New()
	catID := uuid.New()

	accounts := []linkedDebtAccount{
		{
			ID:              loanID,
			Name:            "Subaru Loan",
			Type:            "loan",
			CardMode:        "PAY_IN_FULL",
			SyncProvider:    "manual",
			CurrentBalance:  decimal.NewFromFloat(-7276.00),
			InitialBaseline: decimal.NewFromFloat(10000.00),
			APRPercentage:   decimal.NewFromFloat(4.9),
			CategoryID:      catID,
			CategoryName:    "Auto Loan",
			GroupName:       "Debt",
		},
	}

	// Feb has a snapshot; Mar is missing (should forward-fill from Feb); Apr is live.
	snapshots := []debtAccountSnapshotRow{
		{
			AccountID: loanID,
			Month:     time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
			Balance:   decimal.NewFromFloat(-8000.00),
		},
	}
	budgets := []debtCategoryMonthBudget{
		{CategoryID: catID, Month: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), Planned: decimal.NewFromFloat(400.00)},
		{CategoryID: catID, Month: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), Planned: decimal.NewFromFloat(400.00)},
		{CategoryID: catID, Month: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC), Planned: decimal.NewFromFloat(400.00)},
	}
	actuals := []debtCategoryMonthActual{
		{CategoryID: catID, Month: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), Actual: decimal.NewFromFloat(400.00)},
		{CategoryID: catID, Month: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), Actual: decimal.NewFromFloat(450.00)},
	}

	resp := BuildDebtPaydown(now, window, accounts, snapshots, budgets, actuals)
	if len(resp.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(resp.Items))
	}
	item := resp.Items[0]

	if item.CurrentDebt.StringFixed(2) != "7276.00" {
		t.Fatalf("CurrentDebt = %s, want 7276.00", item.CurrentDebt.StringFixed(2))
	}
	if item.PaidOffAmount.StringFixed(2) != "2724.00" {
		t.Fatalf("PaidOffAmount = %s, want 2724.00", item.PaidOffAmount.StringFixed(2))
	}
	if item.PaidOffPct == nil || *item.PaidOffPct != 27.2 {
		t.Fatalf("PaidOffPct = %v, want 27.2", item.PaidOffPct)
	}
	if item.PeriodBalanceChange.StringFixed(2) != "-724.00" {
		t.Fatalf("PeriodBalanceChange = %s, want -724.00", item.PeriodBalanceChange.StringFixed(2))
	}
	if item.AverageMonthlyPayment.StringFixed(2) != "425.00" {
		t.Fatalf("AverageMonthlyPayment = %s, want 425.00", item.AverageMonthlyPayment.StringFixed(2))
	}
	if item.PayoffStatus != PayoffStatusOnTrack || item.EstimatedPayoffMonths == nil || *item.EstimatedPayoffMonths <= 0 {
		t.Fatalf("unexpected payoff estimate: status=%s months=%v", item.PayoffStatus, item.EstimatedPayoffMonths)
	}
	if len(item.Series) != 3 {
		t.Fatalf("expected 3 months in series, got %d", len(item.Series))
	}
	// Mar forward-filled from Feb
	if item.Series[1].BalanceOwed.StringFixed(2) != "8000.00" || item.Series[1].HasSnapshot {
		t.Fatalf("expected Mar forward-filled 8000.00 with HasSnapshot=false, got %+v", item.Series[1])
	}
	// Apr is live
	if !item.Series[2].IsLive || item.Series[2].BalanceOwed.StringFixed(2) != "7276.00" {
		t.Fatalf("expected Apr live 7276.00, got %+v", item.Series[2])
	}
}

func TestBuildDebtPaydown_SharedCategoryTotalsNotDoubleCounted(t *testing.T) {
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	window, err := ResolveTimeframe(now, "3M", "", "")
	if err != nil {
		t.Fatalf("ResolveTimeframe: %v", err)
	}

	sharedCatID := uuid.New()
	otherCatID := uuid.New()
	loanAID := uuid.New()
	loanBID := uuid.New()
	cardID := uuid.New()

	// Two loans share one budget category; a credit card uses a second one.
	accounts := []linkedDebtAccount{
		{
			ID: loanAID, Name: "Nelnet A", Type: "loan", CardMode: "PAY_IN_FULL",
			CurrentBalance: decimal.NewFromFloat(-8500.00), InitialBaseline: decimal.NewFromFloat(10000.00),
			CategoryID: sharedCatID, CategoryName: "Student Loans", GroupName: "Debt",
		},
		{
			ID: loanBID, Name: "Nelnet B", Type: "loan", CardMode: "PAY_IN_FULL",
			CurrentBalance: decimal.NewFromFloat(-4000.00), InitialBaseline: decimal.NewFromFloat(5000.00),
			CategoryID: sharedCatID, CategoryName: "Student Loans", GroupName: "Debt",
		},
		{
			ID: cardID, Name: "Visa", Type: "credit_card", CardMode: "DEBT_PAYDOWN",
			CurrentBalance: decimal.NewFromFloat(-1200.00), InitialBaseline: decimal.NewFromFloat(2000.00),
			CategoryID: otherCatID, CategoryName: "Card Paydown", GroupName: "Debt",
		},
	}

	budgets := []debtCategoryMonthBudget{
		{CategoryID: sharedCatID, Month: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC), Planned: decimal.NewFromFloat(500.00)},
		{CategoryID: otherCatID, Month: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC), Planned: decimal.NewFromFloat(300.00)},
	}
	actuals := []debtCategoryMonthActual{
		{CategoryID: sharedCatID, Month: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC), Actual: decimal.NewFromFloat(500.00)},
		{CategoryID: otherCatID, Month: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC), Actual: decimal.NewFromFloat(300.00)},
	}

	resp := BuildDebtPaydown(now, window, accounts, nil, budgets, actuals)
	if len(resp.Items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(resp.Items))
	}
	if resp.TotalCurrentDebt.StringFixed(2) != "13700.00" {
		t.Fatalf("TotalCurrentDebt = %s, want 13700.00", resp.TotalCurrentDebt.StringFixed(2))
	}
	// Shared category counted once: 500 + 300, not 500 + 500 + 300.
	if resp.TotalPeriodPaid.StringFixed(2) != "800.00" {
		t.Fatalf("TotalPeriodPaid = %s, want 800.00 (shared category must count once)", resp.TotalPeriodPaid.StringFixed(2))
	}
	if resp.TotalPeriodPlanned.StringFixed(2) != "800.00" {
		t.Fatalf("TotalPeriodPlanned = %s, want 800.00 (shared category must count once)", resp.TotalPeriodPlanned.StringFixed(2))
	}
	// Per-account items still carry the shared category totals for their own view.
	for _, item := range resp.Items {
		if item.CategoryID == sharedCatID && item.PeriodTotalPaid.StringFixed(2) != "500.00" {
			t.Fatalf("item %s PeriodTotalPaid = %s, want 500.00", item.AccountName, item.PeriodTotalPaid.StringFixed(2))
		}
	}
}

func TestEstimatePayoffTimeline_EdgeCases(t *testing.T) {
	now := time.Date(2026, 4, 15, 0, 0, 0, 0, time.UTC)

	// Paid off
	m, dt, status := estimatePayoffTimeline(now, decimal.Zero, decimal.NewFromFloat(5.0), decimal.NewFromFloat(200))
	if status != PayoffStatusPaidOff || m == nil || *m != 0 || dt == nil || *dt != "2026-04" {
		t.Fatalf("paid off mismatch: status=%s m=%v dt=%v", status, m, dt)
	}

	// Needs payment data
	m, dt, status = estimatePayoffTimeline(now, decimal.NewFromFloat(1000), decimal.NewFromFloat(5.0), decimal.Zero)
	if status != PayoffStatusNeedsPaymentData || m != nil || dt != nil {
		t.Fatalf("needs payment mismatch: status=%s m=%v dt=%v", status, m, dt)
	}

	// Payment below interest (24% APR on $10,000 = $200/mo interest; $150/mo payment)
	m, dt, status = estimatePayoffTimeline(now, decimal.NewFromFloat(10000), decimal.NewFromFloat(24.0), decimal.NewFromFloat(150))
	if status != PayoffStatusBelowInterest || m != nil || dt != nil {
		t.Fatalf("below interest mismatch: status=%s m=%v dt=%v", status, m, dt)
	}

	// 0% APR
	m, dt, status = estimatePayoffTimeline(now, decimal.NewFromFloat(1000), decimal.Zero, decimal.NewFromFloat(250))
	if status != PayoffStatusOnTrack || m == nil || *m != 4 || dt == nil || *dt != "2026-08" {
		t.Fatalf("zero APR mismatch: status=%s m=%v dt=%v", status, m, dt)
	}
}

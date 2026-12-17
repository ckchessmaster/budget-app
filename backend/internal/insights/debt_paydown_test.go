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

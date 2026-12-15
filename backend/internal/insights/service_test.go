package insights

import (
	"errors"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestResolveTimeframe(t *testing.T) {
	now := time.Date(2026, 12, 15, 18, 30, 0, 0, time.UTC)

	tests := []struct {
		name      string
		preset    string
		start     string
		end       string
		wantStart string
		wantEnd   string
		wantPre   TimeframePreset
		wantErr   bool
	}{
		{
			name:      "default empty resolves to YTD",
			preset:    "",
			wantStart: "2026-01-01",
			wantEnd:   "2026-12-15",
			wantPre:   PresetYTD,
		},
		{
			name:      "YTD explicit",
			preset:    "ytd",
			wantStart: "2026-01-01",
			wantEnd:   "2026-12-15",
			wantPre:   PresetYTD,
		},
		{
			name:      "3M starts 1st of currentMonth - 2",
			preset:    "3M",
			wantStart: "2026-10-01",
			wantEnd:   "2026-12-15",
			wantPre:   Preset3M,
		},
		{
			name:      "6M starts 1st of currentMonth - 5",
			preset:    "6M",
			wantStart: "2026-07-01",
			wantEnd:   "2026-12-15",
			wantPre:   Preset6M,
		},
		{
			name:      "12M starts 1st of currentMonth - 11",
			preset:    "12M",
			wantStart: "2026-01-01",
			wantEnd:   "2026-12-15",
			wantPre:   Preset12M,
		},
		{
			name:      "CUSTOM valid range",
			preset:    "CUSTOM",
			start:     "2026-03-01",
			end:       "2026-05-31",
			wantStart: "2026-03-01",
			wantEnd:   "2026-05-31",
			wantPre:   PresetCustom,
		},
		{
			name:    "CUSTOM rejects inverted dates",
			preset:  "CUSTOM",
			start:   "2026-06-01",
			end:     "2026-05-31",
			wantErr: true,
		},
		{
			name:    "CUSTOM rejects missing start",
			preset:  "CUSTOM",
			start:   "",
			end:     "2026-05-31",
			wantErr: true,
		},
		{
			name:    "rejects unknown preset",
			preset:  "5Y",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w, err := ResolveTimeframe(now, tc.preset, tc.start, tc.end)
			if tc.wantErr {
				if !errors.Is(err, ErrInvalidTimeframe) {
					t.Fatalf("expected ErrInvalidTimeframe, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if w.Preset != tc.wantPre {
				t.Errorf("preset = %q, want %q", w.Preset, tc.wantPre)
			}
			if w.StartDate != tc.wantStart {
				t.Errorf("start_date = %q, want %q", w.StartDate, tc.wantStart)
			}
			if w.EndDate != tc.wantEnd {
				t.Errorf("end_date = %q, want %q", w.EndDate, tc.wantEnd)
			}
		})
	}
}

func TestComputeBalanceSheetAndMoM(t *testing.T) {
	accts := []account.Account{
		{Type: account.Checking, CurrentBalance: decimal.NewFromFloat(5000.00)},
		{Type: account.Savings, CurrentBalance: decimal.NewFromFloat(12000.00)},
		{Type: account.Cash, CurrentBalance: decimal.NewFromFloat(300.00)},
		{Type: account.Investment, CurrentBalance: decimal.NewFromFloat(45000.00)},
		{Type: account.CreditCard, CurrentBalance: decimal.NewFromFloat(-1500.00)},
		{Type: account.CreditCard, CurrentBalance: decimal.NewFromFloat(50.00)}, // positive credit refund
		{Type: account.Loan, CurrentBalance: decimal.NewFromFloat(-10000.00)},
	}

	nw, liquid, debt := computeBalanceSheetMetrics(accts)
	if !nw.TotalAssets.Equal(decimal.NewFromFloat(62350.00)) {
		t.Fatalf("TotalAssets = %s, want 62350.00", nw.TotalAssets)
	}
	if !nw.TotalDebt.Equal(decimal.NewFromFloat(11500.00)) {
		t.Fatalf("TotalDebt = %s, want 11500.00", nw.TotalDebt)
	}
	if !nw.TotalNetWorth.Equal(decimal.NewFromFloat(50850.00)) {
		t.Fatalf("TotalNetWorth = %s, want 50850.00", nw.TotalNetWorth)
	}
	if !liquid.LiquidCash.Equal(decimal.NewFromFloat(17300.00)) || !liquid.Investments.Equal(decimal.NewFromFloat(45000.00)) || !liquid.Total.Equal(decimal.NewFromFloat(62300.00)) {
		t.Fatalf("unexpected liquid metrics: %+v", liquid)
	}
	if liquid.AccountCount != 4 {
		t.Fatalf("liquid AccountCount = %d, want 4", liquid.AccountCount)
	}
	if !debt.CreditCardDebt.Equal(decimal.NewFromFloat(1500.00)) || !debt.LoanDebt.Equal(decimal.NewFromFloat(10000.00)) || debt.DebtAccountCount != 2 {
		t.Fatalf("unexpected debt metrics: %+v", debt)
	}

	t.Run("no prior snapshot marks MoM unavailable", func(t *testing.T) {
		res := applyMoMComparison(nw, nil, nil)
		if res.MoMAvailable {
			t.Fatalf("expected MoMAvailable=false")
		}
	})

	t.Run("zero prior net worth omits MoMChangePct", func(t *testing.T) {
		m := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
		res := applyMoMComparison(nw, []accountSnapshot{
			{Type: account.Checking, Balance: decimal.NewFromFloat(1000.00)},
			{Type: account.Loan, Balance: decimal.NewFromFloat(-1000.00)},
		}, &m)
		if !res.MoMAvailable {
			t.Fatalf("expected MoMAvailable=true")
		}
		if res.MoMChangePct != nil {
			t.Fatalf("expected MoMChangePct=nil for zero prior net worth, got %s", res.MoMChangePct)
		}
		if !res.MoMChangeAmount.Equal(decimal.NewFromFloat(50850.00)) {
			t.Fatalf("MoMChangeAmount = %s, want 50850.00", res.MoMChangeAmount)
		}
	})

	t.Run("negative prior net worth divides by abs(priorNW)", func(t *testing.T) {
		m := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
		negNW := NetWorthMetric{TotalNetWorth: decimal.NewFromFloat(-5000.00)}
		res := applyMoMComparison(negNW, []accountSnapshot{
			{Type: account.Loan, Balance: decimal.NewFromFloat(-10000.00)},
		}, &m)
		if res.MoMChangeAmount == nil || !res.MoMChangeAmount.Equal(decimal.NewFromFloat(5000.00)) {
			t.Fatalf("MoMChangeAmount = %v, want 5000.00", res.MoMChangeAmount)
		}
		if res.MoMChangePct == nil || !res.MoMChangePct.Equal(decimal.NewFromFloat(50.0)) {
			t.Fatalf("MoMChangePct = %v, want 50.0", res.MoMChangePct)
		}
	})
}

func TestBuildSavingsRateMetric(t *testing.T) {
	t.Run("zero income returns unavailable", func(t *testing.T) {
		m := buildSavingsRateMetric(decimal.NewFromInt(200), decimal.NewFromInt(100), decimal.Zero, decimal.Zero)
		if m.Available || m.EmptyReason != "no_income" || m.RatePct != nil {
			t.Fatalf("unexpected metric: %+v", m)
		}
	})

	t.Run("negative sinking fund drawdown reduces savings rate cleanly", func(t *testing.T) {
		m := buildSavingsRateMetric(
			decimal.NewFromFloat(-500.00),
			decimal.NewFromFloat(1000.00),
			decimal.NewFromFloat(500.00),
			decimal.NewFromFloat(5000.00),
		)
		if !m.Available {
			t.Fatalf("expected Available=true")
		}
		if !m.TotalSaved.Equal(decimal.NewFromFloat(1000.00)) {
			t.Fatalf("TotalSaved = %s, want 1000.00", m.TotalSaved)
		}
		if m.RatePct == nil || !m.RatePct.Equal(decimal.NewFromFloat(20.0)) {
			t.Fatalf("RatePct = %v, want 20.0", m.RatePct)
		}
	})
}

func TestBuildEmergencyRunwayMetric(t *testing.T) {
	t.Run("no essential categories returns NEEDS_ESSENTIALS", func(t *testing.T) {
		m := buildEmergencyRunwayMetric(decimal.NewFromInt(3000), decimal.NewFromInt(1000), []EssentialCategoryOption{
			{ID: uuid.New(), Name: "Dining", MonthlyBudget: decimal.NewFromInt(300), IsEssential: false},
		})
		if m.Status != RunwayStatusNeedsEssentials || m.RunwayMonths != nil {
			t.Fatalf("unexpected status: %+v", m)
		}
	})

	t.Run("zero burn returns ZERO_BURN", func(t *testing.T) {
		m := buildEmergencyRunwayMetric(decimal.NewFromInt(3000), decimal.NewFromInt(-200), []EssentialCategoryOption{
			{ID: uuid.New(), Name: "Rent", MonthlyBudget: decimal.Zero, IsEssential: true},
		})
		if m.Status != RunwayStatusZeroBurn || m.RunwayMonths != nil {
			t.Fatalf("unexpected status: %+v", m)
		}
		if !m.UnallocatedLiquidCash.Equal(decimal.Zero) {
			t.Fatalf("negative unreserved cash should clamp to 0, got %s", m.UnallocatedLiquidCash)
		}
	})

	t.Run("computes 1 decimal runway months", func(t *testing.T) {
		m := buildEmergencyRunwayMetric(decimal.NewFromInt(5000), decimal.NewFromInt(1800), []EssentialCategoryOption{
			{ID: uuid.New(), Name: "Rent", MonthlyBudget: decimal.NewFromInt(1500), IsEssential: true},
			{ID: uuid.New(), Name: "Groceries", MonthlyBudget: decimal.NewFromInt(500), IsEssential: true},
			{ID: uuid.New(), Name: "Dining", MonthlyBudget: decimal.NewFromInt(300), IsEssential: false},
		})
		if m.Status != RunwayStatusReady || m.RunwayMonths == nil || !m.RunwayMonths.Equal(decimal.NewFromFloat(3.4)) {
			t.Fatalf("unexpected runway: %+v", m)
		}
		if !m.BareBonesMonthlyBurn.Equal(decimal.NewFromInt(2000)) {
			t.Fatalf("BareBonesMonthlyBurn = %s, want 2000", m.BareBonesMonthlyBurn)
		}
	})
}

package insights

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func d(v float64) decimal.Decimal {
	return decimal.NewFromFloat(v)
}

func TestBuildPlanDrift_PreservesOriginalPlannedAndDetectsChronicDrift(t *testing.T) {
	startMonth := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	endMonth := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	groceriesID := uuid.New()
	diningID := uuid.New()
	utilitiesID := uuid.New()
	entID := uuid.New()
	unbudgetedID := uuid.New()

	var baselines []driftMonthBaseline
	var reallocs []driftMonthRealloc
	var spends []driftMonthSpend

	// Groceries: 6 months budgeted at $600/mo ($3600 total), covered +$240 in 5 of 6 months (+$1200 net drift)
	for i := 0; i < 6; i++ {
		ym := startMonth.AddDate(0, i, 0)
		baselines = append(baselines, driftMonthBaseline{
			CategoryID:      groceriesID,
			CategoryName:    "Groceries",
			GroupName:       "Everyday",
			YearMonth:       ym,
			OriginalPlanned: d(600),
		})
		if i < 5 {
			reallocs = append(reallocs, driftMonthRealloc{
				CategoryID:   groceriesID,
				CategoryName: "Groceries",
				GroupName:    "Everyday",
				YearMonth:    ym,
				ReallocIn:    d(240),
			})
			spends = append(spends, driftMonthSpend{
				CategoryID:   groceriesID,
				CategoryName: "Groceries",
				GroupName:    "Everyday",
				YearMonth:    ym,
				NetSpent:     d(840),
			})
		} else {
			spends = append(spends, driftMonthSpend{
				CategoryID:   groceriesID,
				CategoryName: "Groceries",
				GroupName:    "Everyday",
				YearMonth:    ym,
				NetSpent:     d(550),
			})
		}
	}

	// Dining Out: 6 months budgeted at $400/mo ($2400 total), donated $240/mo in 5 months (-$1200 net drift)
	for i := 0; i < 6; i++ {
		ym := startMonth.AddDate(0, i, 0)
		baselines = append(baselines, driftMonthBaseline{
			CategoryID:      diningID,
			CategoryName:    "Dining Out",
			GroupName:       "Everyday",
			YearMonth:       ym,
			OriginalPlanned: d(400),
		})
		if i < 5 {
			reallocs = append(reallocs, driftMonthRealloc{
				CategoryID:   diningID,
				CategoryName: "Dining Out",
				GroupName:    "Everyday",
				YearMonth:    ym,
				ReallocOut:   d(240),
			})
			spends = append(spends, driftMonthSpend{
				CategoryID:   diningID,
				CategoryName: "Dining Out",
				GroupName:    "Everyday",
				YearMonth:    ym,
				NetSpent:     d(150),
			})
		}
	}

	// Utilities: 2 months budgeted at $200/mo, no reallocations, exceeded by ActualSpent ($250) in 1 of 2 months (50% boundary!)
	for i := 0; i < 2; i++ {
		ym := startMonth.AddDate(0, i, 0)
		baselines = append(baselines, driftMonthBaseline{
			CategoryID:      utilitiesID,
			CategoryName:    "Utilities",
			GroupName:       "Bills",
			YearMonth:       ym,
			OriginalPlanned: d(200),
		})
	}
	spends = append(spends,
		driftMonthSpend{CategoryID: utilitiesID, CategoryName: "Utilities", GroupName: "Bills", YearMonth: startMonth, NetSpent: d(250)},
		driftMonthSpend{CategoryID: utilitiesID, CategoryName: "Utilities", GroupName: "Bills", YearMonth: startMonth.AddDate(0, 1, 0), NetSpent: d(180)},
	)

	// Entertainment: 5 months budgeted at $100/mo, exceeded in 2 of 5 months (40% -> NOT chronic)
	for i := 0; i < 5; i++ {
		ym := startMonth.AddDate(0, i, 0)
		baselines = append(baselines, driftMonthBaseline{
			CategoryID:      entID,
			CategoryName:    "Entertainment",
			GroupName:       "Fun",
			YearMonth:       ym,
			OriginalPlanned: d(100),
		})
		if i < 2 {
			spends = append(spends, driftMonthSpend{
				CategoryID:   entID,
				CategoryName: "Entertainment",
				GroupName:    "Fun",
				YearMonth:    ym,
				NetSpent:     d(130),
			})
		}
	}

	// Unbudgeted category with spend only: 0 budgeted months -> NOT chronic, no divide-by-zero
	spends = append(spends, driftMonthSpend{
		CategoryID:   unbudgetedID,
		CategoryName: "Misc",
		GroupName:    "Other",
		YearMonth:    endMonth,
		NetSpent:     d(75),
	})

	summary := BuildPlanDrift(startMonth, endMonth, baselines, reallocs, spends)

	if summary.MonthCount != 6 {
		t.Fatalf("MonthCount = %d, want 6", summary.MonthCount)
	}
	if summary.ChronicCount != 2 {
		t.Fatalf("ChronicCount = %d, want 2 (Groceries & Utilities)", summary.ChronicCount)
	}
	if summary.DonorCount != 1 {
		t.Fatalf("DonorCount = %d, want 1 (Dining Out)", summary.DonorCount)
	}
	if !summary.TotalReallocated.Equal(d(1200)) {
		t.Fatalf("TotalReallocated = %s, want 1200.00", summary.TotalReallocated)
	}

	if len(summary.Categories) != 5 {
		t.Fatalf("len(Categories) = %d, want 5", len(summary.Categories))
	}

	// Ranked by NetDriftDelta DESC -> Groceries (+1200) first, Dining Out (-1200) last
	g := summary.Categories[0]
	if g.CategoryID != groceriesID {
		t.Fatalf("first category = %s, want Groceries", g.CategoryName)
	}
	if !g.OriginalPlanned.Equal(d(3600)) {
		t.Fatalf("Groceries OriginalPlanned = %s, want 3600.00", g.OriginalPlanned)
	}
	if !g.EffectiveTarget.Equal(d(4800)) {
		t.Fatalf("Groceries EffectiveTarget = %s, want 4800.00", g.EffectiveTarget)
	}
	if !g.NetDriftDelta.Equal(d(1200)) {
		t.Fatalf("Groceries NetDriftDelta = %s, want 1200.00", g.NetDriftDelta)
	}
	if !g.ActualSpent.Equal(d(4750)) {
		t.Fatalf("Groceries ActualSpent = %s, want 4750.00", g.ActualSpent)
	}
	if g.ExceededMonths != 5 || g.BudgetedMonths != 6 || !g.IsChronicDrift {
		t.Fatalf("Groceries chronic state = %+v", g)
	}
	if !g.AvgMonthlyOverage.Equal(d(240)) {
		t.Fatalf("Groceries AvgMonthlyOverage = %s, want 240.00", g.AvgMonthlyOverage)
	}

	// Tie-break when NetDriftDelta == 0: Misc (+75 over 0) > Utilities (+30 over 400) > Entertainment (-240 over 500)
	if summary.Categories[1].CategoryID != unbudgetedID {
		t.Fatalf("second category = %s, want Misc", summary.Categories[1].CategoryName)
	}
	if summary.Categories[2].CategoryID != utilitiesID {
		t.Fatalf("third category = %s, want Utilities", summary.Categories[2].CategoryName)
	}
	if summary.Categories[3].CategoryID != entID || summary.Categories[3].IsChronicDrift {
		t.Fatalf("fourth category = %+v, want non-chronic Entertainment", summary.Categories[3])
	}
	if summary.Categories[4].CategoryID != diningID || !summary.Categories[4].IsDonor {
		t.Fatalf("fifth category = %+v, want donor Dining Out", summary.Categories[4])
	}

	// Callouts sorted by AvgMonthlyOverage DESC: Groceries ($240) then Utilities ($50)
	if len(summary.Callouts) != 2 {
		t.Fatalf("len(Callouts) = %d, want 2", len(summary.Callouts))
	}
	if summary.Callouts[0].CategoryID != groceriesID || !summary.Callouts[0].AvgMonthlyOverage.Equal(d(240)) {
		t.Fatalf("first callout = %+v", summary.Callouts[0])
	}
	if summary.Callouts[1].CategoryID != utilitiesID || !summary.Callouts[1].AvgMonthlyOverage.Equal(d(50)) {
		t.Fatalf("second callout = %+v", summary.Callouts[1])
	}
}

func TestBuildMerchantSpend_AggregatesNormalizedNamesRefundsAndSplits(t *testing.T) {
	catGroc := uuid.New()
	catHouse := uuid.New()
	catElec := uuid.New()

	targetSplitID := uuid.New()
	amazonSplitID := uuid.New()
	refundOnlySplitID := uuid.New()

	d1 := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	d2 := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	d3 := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)

	parents := []merchantParentTx{
		// Target split purchase ($120) linked to receipt -> counts as 1 transaction, 1 receipt split
		{
			ID:              targetSplitID,
			MerchantDisplay: "  Target  ",
			Amount:          d(-120),
			TransactionDate: d1,
			HasSplits:       true,
			HasReceiptLink:  true,
		},
		// Second Target purchase (single category, casing variant)
		{
			ID:              uuid.New(),
			MerchantDisplay: "Target",
			Amount:          d(-30),
			TransactionDate: d2,
			CategoryID:      &catGroc,
			CategoryName:    "Groceries",
			GroupName:       "Everyday",
		},
		// Third Target purchase (casing variant)
		{
			ID:              uuid.New(),
			MerchantDisplay: "TARGET",
			Amount:          d(-50),
			TransactionDate: d3,
			CategoryID:      &catHouse,
			CategoryName:    "Household",
			GroupName:       "Home",
		},
		// Amazon manual split ($100) + $50 purchase - $30 categorized refund = $120 net across 2 outflow purchases
		{
			ID:              amazonSplitID,
			MerchantDisplay: "Amazon",
			Amount:          d(-100),
			TransactionDate: d1,
			HasSplits:       true,
			HasReceiptLink:  false,
		},
		{
			ID:              uuid.New(),
			MerchantDisplay: "amazon",
			Amount:          d(-50),
			TransactionDate: d2,
			CategoryID:      &catElec,
			CategoryName:    "Electronics",
			GroupName:       "Shopping",
		},
		{
			ID:              uuid.New(),
			MerchantDisplay: "Amazon",
			Amount:          d(30), // categorized refund
			TransactionDate: d3,
			CategoryID:      &catElec,
			CategoryName:    "Electronics",
			GroupName:       "Shopping",
		},
		// Refunded merchant with net 0 -> must be hidden
		{
			ID:              uuid.New(),
			MerchantDisplay: "Best Buy",
			Amount:          d(-80),
			TransactionDate: d1,
			CategoryID:      &catElec,
			CategoryName:    "Electronics",
		},
		{
			ID:              uuid.New(),
			MerchantDisplay: "Best Buy",
			Amount:          d(80),
			TransactionDate: d2,
			CategoryID:      &catElec,
			CategoryName:    "Electronics",
		},
		// Uncategorized inflow -> must be ignored
		{
			ID:              uuid.New(),
			MerchantDisplay: "Acme Payroll",
			Amount:          d(2500),
			TransactionDate: d1,
			CategoryID:      nil,
		},
		// Uncategorized outflow -> included as Uncategorized
		{
			ID:              uuid.New(),
			MerchantDisplay: "Corner Cafe",
			Amount:          d(-18),
			TransactionDate: d2,
			CategoryID:      nil,
		},
		// Split parent with 0 eligible children (e.g. pure planned-income split) -> ignored
		{
			ID:              refundOnlySplitID,
			MerchantDisplay: "Ignored Split",
			Amount:          d(-40),
			TransactionDate: d1,
			HasSplits:       true,
		},
	}

	childrenByParent := map[uuid.UUID][]merchantChildSplit{
		targetSplitID: {
			{ParentTransactionID: targetSplitID, Amount: d(-75), CategoryID: &catGroc, CategoryName: "Groceries", GroupName: "Everyday"},
			{ParentTransactionID: targetSplitID, Amount: d(-45), CategoryID: &catHouse, CategoryName: "Household", GroupName: "Home"},
		},
		amazonSplitID: {
			{ParentTransactionID: amazonSplitID, Amount: d(-60), CategoryID: &catHouse, CategoryName: "Household", GroupName: "Home"},
			{ParentTransactionID: amazonSplitID, Amount: d(-40), CategoryID: &catElec, CategoryName: "Electronics", GroupName: "Shopping"},
		},
	}

	// Test limit=2 while 3 merchants qualify (Target $200, Amazon $120, Corner Cafe $18)
	summary := BuildMerchantSpend(parents, childrenByParent, 2)

	if summary.TotalMerchantCount != 3 {
		t.Fatalf("TotalMerchantCount = %d, want 3", summary.TotalMerchantCount)
	}
	if !summary.TotalSpend.Equal(d(338)) {
		t.Fatalf("TotalSpend = %s, want 338.00", summary.TotalSpend)
	}
	if summary.SplitPurchaseCount != 2 {
		t.Fatalf("SplitPurchaseCount = %d, want 2", summary.SplitPurchaseCount)
	}
	if len(summary.Merchants) != 2 {
		t.Fatalf("len(Merchants) = %d, want 2 (limited)", len(summary.Merchants))
	}

	target := summary.Merchants[0]
	if target.MerchantKey != "target" || target.MerchantName != "Target" {
		t.Fatalf("Target identity = %+v", target)
	}
	if !target.TotalSpend.Equal(d(200)) || target.TransactionCount != 3 {
		t.Fatalf("Target spend/count = %s / %d, want 200.00 / 3", target.TotalSpend, target.TransactionCount)
	}
	if !target.AvgTransactionAmount.Equal(d(66.67)) {
		t.Fatalf("Target avg = %s, want 66.67", target.AvgTransactionAmount)
	}
	if target.SplitTransactionCount != 1 || target.ReceiptSplitCount != 1 || !target.IsExpandable {
		t.Fatalf("Target split metadata = %+v", target)
	}
	if len(target.CategoryBreakdown) != 2 {
		t.Fatalf("Target breakdown len = %d, want 2", len(target.CategoryBreakdown))
	}
	// Groceries: 75 + 30 = 105 (52.5%), Household: 45 + 50 = 95 (47.5%)
	if target.CategoryBreakdown[0].CategoryName != "Groceries" || !target.CategoryBreakdown[0].Amount.Equal(d(105)) || !target.CategoryBreakdown[0].SharePct.Equal(d(52.5)) {
		t.Fatalf("Target slice 0 = %+v", target.CategoryBreakdown[0])
	}
	if target.CategoryBreakdown[1].CategoryName != "Household" || !target.CategoryBreakdown[1].Amount.Equal(d(95)) || !target.CategoryBreakdown[1].SharePct.Equal(d(47.5)) {
		t.Fatalf("Target slice 1 = %+v", target.CategoryBreakdown[1])
	}

	amazon := summary.Merchants[1]
	if amazon.MerchantName != "Amazon" || !amazon.TotalSpend.Equal(d(120)) || amazon.TransactionCount != 2 || !amazon.AvgTransactionAmount.Equal(d(60)) {
		t.Fatalf("Amazon row = %+v", amazon)
	}
	if amazon.SplitTransactionCount != 1 || amazon.ReceiptSplitCount != 0 || !amazon.IsExpandable {
		t.Fatalf("Amazon split metadata = %+v", amazon)
	}
	// Electronics: 40 + 50 - 30 = 60 (50.0%), Household: 60 (50.0%) -> alphabetical tiebreak Electronics < Household
	if len(amazon.CategoryBreakdown) != 2 || amazon.CategoryBreakdown[0].CategoryName != "Electronics" || !amazon.CategoryBreakdown[0].Amount.Equal(d(60)) {
		t.Fatalf("Amazon breakdown = %+v", amazon.CategoryBreakdown)
	}

	// Verify single-category merchant without splits is NOT expandable
	fullSummary := BuildMerchantSpend(parents, childrenByParent, 50)
	cafe := fullSummary.Merchants[2]
	if cafe.MerchantName != "Corner Cafe" || cafe.IsExpandable || len(cafe.CategoryBreakdown) != 1 || cafe.CategoryBreakdown[0].CategoryName != "Uncategorized" {
		t.Fatalf("Corner Cafe row = %+v", cafe)
	}
}

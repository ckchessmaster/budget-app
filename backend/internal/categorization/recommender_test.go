package categorization

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/pkg/fuzzy"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestComputeSuggestions(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	checkingID := uuid.New()
	petCardID := uuid.New()

	catGroceries := uuid.New()
	catHousehold := uuid.New()
	catCoffee := uuid.New()
	catPets := uuid.New()
	catTravel := uuid.New()
	incPaycheck := uuid.New()

	categories := []RecommendCategory{
		{ID: catGroceries, Name: "Groceries", GroupName: "Essentials"},
		{ID: catHousehold, Name: "Household Supplies", GroupName: "Home"},
		{ID: catCoffee, Name: "Coffee Shops", GroupName: "Dining"},
		{ID: catPets, Name: "Pets", GroupName: "Living"},
		{ID: catTravel, Name: "Travel", GroupName: "Discretionary"},
	}
	incomes := []RecommendPlannedIncome{
		{ID: incPaycheck, Name: "Primary Paycheck"},
	}

	paycheckName := "Primary Paycheck"

	t.Run("no fallback padding on completely unknown merchant", func(t *testing.T) {
		txID := uuid.New()
		res := ComputeSuggestions(RecommendInput{
			Now:            now,
			Categories:     categories,
			PlannedIncomes: incomes,
			Targets: []RecommendTargetTx{
				{ID: txID, AccountID: checkingID, Amount: decimal.NewFromFloat(-42.00), MerchantRaw: "ZXQWQ9981 VENDOR", Date: now},
			},
		})
		if got := res[txID]; len(got) != 0 {
			t.Fatalf("expected 0 suggestions for unknown merchant without padding, got %+v", got)
		}
	})

	t.Run("sign filtering keeps expenses away from planned incomes and surfaces refund matches on inflows", func(t *testing.T) {
		txExpID := uuid.New()
		txRefundID := uuid.New()
		txPayID := uuid.New()

		res := ComputeSuggestions(RecommendInput{
			Now:            now,
			Categories:     categories,
			PlannedIncomes: incomes,
			History: []RecommendHistoricalTx{
				{
					AccountID:   checkingID,
					Amount:      decimal.NewFromFloat(-85.00),
					MerchantRaw: "TRADER JOE'S #12",
					CategoryID:  &catGroceries,
					Date:        now.AddDate(0, 0, -10),
				},
				{
					AccountID:         checkingID,
					Amount:            decimal.NewFromFloat(2500.00),
					MerchantRaw:       "ACME PAYROLL DIRECT DEP",
					PlannedIncomeName: &paycheckName,
					Date:              now.AddDate(0, 0, -14),
				},
			},
			Targets: []RecommendTargetTx{
				{ID: txExpID, AccountID: checkingID, Amount: decimal.NewFromFloat(-50.00), MerchantRaw: "ACME PAYROLL FEE", Date: now},
				{ID: txRefundID, AccountID: checkingID, Amount: decimal.NewFromFloat(85.00), MerchantRaw: "TRADER JOE'S #12", Date: now},
				{ID: txPayID, AccountID: checkingID, Amount: decimal.NewFromFloat(2500.00), MerchantRaw: "ACME PAYROLL DIRECT DEP", Date: now},
			},
		})

		for _, s := range res[txExpID] {
			if s.TargetType == TargetTypePlannedIncome {
				t.Fatalf("expected no PLANNED_INCOME suggestion for expense tx, got %+v", s)
			}
		}

		refundSuggestions := res[txRefundID]
		if len(refundSuggestions) == 0 || refundSuggestions[0].CategoryID == nil || *refundSuggestions[0].CategoryID != catGroceries {
			t.Fatalf("expected Groceries refund match top suggestion, got %+v", refundSuggestions)
		}

		paySuggestions := res[txPayID]
		if len(paySuggestions) == 0 || paySuggestions[0].PlannedIncomeID == nil || *paySuggestions[0].PlannedIncomeID != incPaycheck {
			t.Fatalf("expected Primary Paycheck suggestion for payroll inflow, got %+v", paySuggestions)
		}
	})

	t.Run("amount proximity disambiguates multi-category merchant like Target", func(t *testing.T) {
		txSmall := uuid.New()
		txLarge := uuid.New()
		res := ComputeSuggestions(RecommendInput{
			Now:        now,
			Categories: categories,
			History: []RecommendHistoricalTx{
				// Two older $18 Target coffee runs
				{AccountID: checkingID, Amount: decimal.NewFromFloat(-18.00), MerchantRaw: "TARGET", CategoryID: &catCoffee, Date: now.AddDate(0, 0, -20)},
				{AccountID: checkingID, Amount: decimal.NewFromFloat(-17.50), MerchantRaw: "TARGET", CategoryID: &catCoffee, Date: now.AddDate(0, 0, -12)},
				// Two recent $140 Target household runs
				{AccountID: checkingID, Amount: decimal.NewFromFloat(-142.00), MerchantRaw: "TARGET", CategoryID: &catHousehold, Date: now.AddDate(0, 0, -8)},
				{AccountID: checkingID, Amount: decimal.NewFromFloat(-138.00), MerchantRaw: "TARGET", CategoryID: &catHousehold, Date: now.AddDate(0, 0, -5)},
			},
			Targets: []RecommendTargetTx{
				{ID: txSmall, AccountID: checkingID, Amount: decimal.NewFromFloat(-18.25), MerchantRaw: "TARGET", Date: now},
				{ID: txLarge, AccountID: checkingID, Amount: decimal.NewFromFloat(-140.00), MerchantRaw: "TARGET", Date: now},
			},
		})

		if len(res[txSmall]) == 0 || *res[txSmall][0].CategoryID != catCoffee {
			t.Fatalf("expected $18 Target tx to favor Coffee Shops via amount proximity, got %+v", res[txSmall])
		}
		if len(res[txLarge]) == 0 || *res[txLarge][0].CategoryID != catHousehold {
			t.Fatalf("expected $140 Target tx to favor Household Supplies via amount proximity, got %+v", res[txLarge])
		}
	})

	t.Run("fuzzy merchant match, account affinity, and keyword hints", func(t *testing.T) {
		txFuzzy := uuid.New()
		txAcct := uuid.New()
		txKW := uuid.New()

		var history []RecommendHistoricalTx
		history = append(history, RecommendHistoricalTx{
			AccountID:   checkingID,
			Amount:      decimal.NewFromFloat(-6.50),
			MerchantRaw: "STARBUCKS #412",
			CategoryID:  &catCoffee,
			Date:        now.AddDate(0, 0, -3),
		})
		for i := 0; i < 6; i++ {
			history = append(history, RecommendHistoricalTx{
				AccountID:   petCardID,
				Amount:      decimal.NewFromFloat(-35.00),
				MerchantRaw: "VET CLINIC",
				CategoryID:  &catPets,
				Date:        now.AddDate(0, 0, -(i + 2)),
			})
		}

		res := ComputeSuggestions(RecommendInput{
			Now:        now,
			Categories: categories,
			History:    history,
			Targets: []RecommendTargetTx{
				{ID: txFuzzy, AccountID: checkingID, Amount: decimal.NewFromFloat(-6.25), MerchantRaw: "STARBUCKS #419", Date: now},
				{ID: txAcct, AccountID: petCardID, Amount: decimal.NewFromFloat(-22.00), MerchantRaw: "UNKNOWN BARK BOX", Date: now},
				{ID: txKW, AccountID: checkingID, Amount: decimal.NewFromFloat(-280.00), MerchantRaw: "DELTA AIRLINES", Date: now},
			},
		})

		if len(res[txFuzzy]) == 0 || *res[txFuzzy][0].CategoryID != catCoffee {
			t.Fatalf("expected fuzzy match to suggest Coffee Shops, got %+v", res[txFuzzy])
		}
		if len(res[txAcct]) == 0 || *res[txAcct][0].CategoryID != catPets {
			t.Fatalf("expected account affinity on petCardID to suggest Pets, got %+v", res[txAcct])
		}
		if len(res[txKW]) == 0 || *res[txKW][0].CategoryID != catTravel {
			t.Fatalf("expected keyword match for DELTA AIRLINES to suggest Travel, got %+v", res[txKW])
		}
	})
}

// TestMerchantSimilarityScoreLengthBoundary covers the float64 rounding case the
// pre-fix ratio bound got wrong: for maxLen=50, absDiff=11 the old form compared
// 11/50 = 0.22 > 1.0-0.78 = 0.21999999999999997 and rejected the pair before the DP,
// even though Similarity scores it exactly at minFuzzySimilarity. The score must agree
// with fuzzy.SimilarityAtLeast, not the rearranged bound.
func TestMerchantSimilarityScoreLengthBoundary(t *testing.T) {
	// 50-rune periodic target; the candidate deletes 11 scattered runes so the edit
	// distance is exactly 11 (the length difference) and Similarity lands exactly on
	// the 0.78 threshold. The scattered deletions keep the pair out of the
	// substring-containment branch above the pre-filter.
	target := strings.Repeat("abcde", 10)
	remove := map[int]bool{2: true, 4: true, 9: true, 14: true, 19: true, 24: true, 29: true, 34: true, 39: true, 44: true, 49: true}
	var sb strings.Builder
	for i, r := range target {
		if !remove[i] {
			sb.WriteRune(r)
		}
	}
	candidate := sb.String()

	if d := fuzzy.LevenshteinDistance(target, candidate); d != 11 {
		t.Fatalf("fixture broken: distance = %d, want 11", d)
	}
	if strings.Contains(target, candidate) || strings.Contains(candidate, target) {
		t.Fatal("fixture broken: pair hits the containment branch")
	}

	sim := fuzzy.Similarity(target, candidate)
	if sim < minFuzzySimilarity {
		t.Fatalf("fixture broken: Similarity = %f, want >= %f", sim, minFuzzySimilarity)
	}
	score := merchantSimilarityScore(target, candidate)
	if math.Abs(score-0.65*sim) > 1e-12 {
		t.Fatalf("merchantSimilarityScore = %f, want 0.65*Similarity = %f (boundary pair falsely rejected)", score, 0.65*sim)
	}

	// A pair whose best case still cannot reach the threshold scores 0, and a pair
	// that is dissimilar in content is rejected by the exact DP after passing the
	// length bound.
	if s := merchantSimilarityScore(target, strings.Repeat("z", 39)); s != 0 {
		t.Fatalf("merchantSimilarityScore(dissimilar) = %f, want 0", s)
	}
}

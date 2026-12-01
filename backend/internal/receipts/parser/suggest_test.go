package parser

import (
	"testing"

	"github.com/ckchessmaster/budget-app/backend/internal/categorization"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestSuggestLineItemCategories(t *testing.T) {
	catGroceries := uuid.New()
	catElectronics := uuid.New()
	catIncome := uuid.New()

	rules := []categorization.Rule{
		{
			IsActive:        true,
			MatchType:       categorization.MatchTypeContains,
			MerchantPattern: "Paper Towels",
			Direction:       categorization.DirectionExpense,
			CategoryID:      &catGroceries,
		},
		{
			IsActive:        true,
			MatchType:       categorization.MatchTypeContains,
			MerchantPattern: "USB-C",
			Direction:       categorization.DirectionExpense,
			CategoryID:      &catElectronics,
		},
		{
			IsActive:        true,
			MatchType:       categorization.MatchTypeContains,
			MerchantPattern: "Employer",
			Direction:       categorization.DirectionInflow,
			CategoryID:      &catIncome,
		},
	}

	items := []LineItem{
		{Description: "Anker USB-C Charger", Amount: decimal.RequireFromString("29.99"), Quantity: 1},
		{Description: "Bounty Paper Towels", Amount: decimal.RequireFromString("20.00"), Quantity: 1},
		{Description: "Mystery Item", Amount: decimal.RequireFromString("5.00"), Quantity: 1},
	}

	suggested := SuggestLineItemCategories(rules, "Amazon", items)
	if suggested[0].SuggestedCategoryID == nil || *suggested[0].SuggestedCategoryID != catElectronics {
		t.Fatalf("item 0 category = %v, want %s", suggested[0].SuggestedCategoryID, catElectronics)
	}
	if suggested[1].SuggestedCategoryID == nil || *suggested[1].SuggestedCategoryID != catGroceries {
		t.Fatalf("item 1 category = %v, want %s", suggested[1].SuggestedCategoryID, catGroceries)
	}
	if suggested[2].SuggestedCategoryID != nil {
		t.Fatalf("expected item 2 nil category, got %v", suggested[2].SuggestedCategoryID)
	}
}

func TestAllocateAdjustments_ExactSum(t *testing.T) {
	items := []LineItem{
		{Description: "A", Amount: decimal.RequireFromString("10.00")},
		{Description: "B", Amount: decimal.RequireFromString("10.00")},
		{Description: "C", Amount: decimal.RequireFromString("10.00")},
	}
	target := decimal.RequireFromString("32.50")
	alloc := AllocateAdjustments(items, target)
	if len(alloc) != 3 {
		t.Fatalf("len = %d, want 3", len(alloc))
	}
	sum := decimal.Zero
	for _, a := range alloc {
		sum = sum.Add(a)
	}
	if !sum.Equal(target) {
		t.Fatalf("sum = %s, want %s (alloc=%v)", sum, target, alloc)
	}
}

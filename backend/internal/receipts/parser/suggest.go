package parser

import (
	"strings"

	"github.com/ckchessmaster/budget-app/backend/internal/categorization"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// SuggestLineItemCategories applies active workspace categorization rules to parsed
// receipt line items, matching item descriptions first and falling back to merchantName
// for single-item receipts.
func SuggestLineItemCategories(rules []categorization.Rule, merchantName string, items []LineItem) []LineItem {
	if len(items) == 0 || len(rules) == 0 {
		return items
	}
	out := make([]LineItem, len(items))
	copy(out, items)

	for i := range out {
		for _, rule := range rules {
			if !rule.IsActive || rule.CategoryID == nil || *rule.CategoryID == uuid.Nil {
				continue
			}
			dir := strings.ToUpper(strings.TrimSpace(rule.Direction))
			if dir != "" && dir != categorization.DirectionAny && dir != categorization.DirectionExpense {
				continue
			}
			if categorization.PatternMatches(rule.MatchType, rule.MerchantPattern, out[i].Description, nil) {
				catID := *rule.CategoryID
				out[i].SuggestedCategoryID = &catID
				break
			}
		}
		if out[i].SuggestedCategoryID == nil && len(out) == 1 && strings.TrimSpace(merchantName) != "" {
			for _, rule := range rules {
				if !rule.IsActive || rule.CategoryID == nil || *rule.CategoryID == uuid.Nil {
					continue
				}
				dir := strings.ToUpper(strings.TrimSpace(rule.Direction))
				if dir != "" && dir != categorization.DirectionAny && dir != categorization.DirectionExpense {
					continue
				}
				if categorization.PatternMatches(rule.MatchType, rule.MerchantPattern, merchantName, nil) {
					catID := *rule.CategoryID
					out[i].SuggestedCategoryID = &catID
					break
				}
			}
		}
	}
	return out
}

// AllocateAdjustments proportionally scales line-item amounts (including tax, shipping,
// and discounts) so the returned amounts sum exactly to targetTotal (rounded to 2 decimals).
func AllocateAdjustments(items []LineItem, targetTotal decimal.Decimal) []decimal.Decimal {
	n := len(items)
	if n == 0 {
		return nil
	}
	target := targetTotal.Round(2)
	out := make([]decimal.Decimal, n)

	itemSum := decimal.Zero
	for _, it := range items {
		itemSum = itemSum.Add(it.Amount)
	}

	if itemSum.IsZero() {
		even := target.Div(decimal.NewFromInt(int64(n))).Round(2)
		running := decimal.Zero
		for i := range out {
			out[i] = even
			running = running.Add(even)
		}
		diff := target.Sub(running)
		out[0] = out[0].Add(diff)
		return out
	}

	running := decimal.Zero
	largestIdx := 0
	for i, it := range items {
		share := it.Amount.Mul(target).Div(itemSum).Round(2)
		out[i] = share
		running = running.Add(share)
		if it.Amount.Abs().GreaterThan(items[largestIdx].Amount.Abs()) {
			largestIdx = i
		}
	}

	diff := target.Sub(running)
	if !diff.IsZero() {
		out[largestIdx] = out[largestIdx].Add(diff)
	}
	return out
}

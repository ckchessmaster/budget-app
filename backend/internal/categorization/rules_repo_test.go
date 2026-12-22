package categorization

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestNormalizeRuleFieldsValidation(t *testing.T) {
	catID := uuid.New()
	incName := "Primary Paycheck"
	minAmt := decimal.NewFromFloat(50)
	maxAmt := decimal.NewFromFloat(10)

	t.Run("requires merchant pattern or mcc_codes", func(t *testing.T) {
		_, err := normalizeRuleFields(MatchTypeContains, "   ", nil, DirectionAny, nil, nil, &catID, nil, false, nil)
		if !errors.Is(err, ErrInvalidRule) {
			t.Fatalf("expected ErrInvalidRule, got %v", err)
		}
		mcc := "5812, 5814"
		r, err := normalizeRuleFields(MatchTypeContains, "   ", &mcc, DirectionExpense, nil, nil, &catID, nil, false, nil)
		if err != nil {
			t.Fatalf("expected MCC-only rule to be valid, got %v", err)
		}
		if r.MerchantPattern != "" || r.MCCCodes == nil || *r.MCCCodes != "5812,5814" {
			t.Fatalf("unexpected normalized MCC-only rule: %+v", r)
		}
	})

	t.Run("requires exactly one of category_id, planned_income_name, or mark_as_transfer", func(t *testing.T) {
		_, err := normalizeRuleFields(MatchTypeContains, "Coffee", nil, DirectionExpense, nil, nil, &catID, &incName, false, nil)
		if !errors.Is(err, ErrInvalidRule) {
			t.Fatalf("expected ErrInvalidRule when both cat and income set, got %v", err)
		}
		_, err = normalizeRuleFields(MatchTypeContains, "Coffee", nil, DirectionExpense, nil, nil, &catID, nil, true, nil)
		if !errors.Is(err, ErrInvalidRule) {
			t.Fatalf("expected ErrInvalidRule when both cat and mark_as_transfer set, got %v", err)
		}
		_, err = normalizeRuleFields(MatchTypeContains, "Coffee", nil, DirectionExpense, nil, nil, nil, &incName, true, nil)
		if !errors.Is(err, ErrInvalidRule) {
			t.Fatalf("expected ErrInvalidRule when both income and mark_as_transfer set, got %v", err)
		}
		_, err = normalizeRuleFields(MatchTypeContains, "Coffee", nil, DirectionExpense, nil, nil, nil, nil, false, nil)
		if !errors.Is(err, ErrInvalidRule) {
			t.Fatalf("expected ErrInvalidRule when none set, got %v", err)
		}
		r, err := normalizeRuleFields(MatchTypeContains, "Offer 04", nil, DirectionAny, nil, nil, nil, nil, true, nil)
		if err != nil {
			t.Fatalf("expected mark_as_transfer rule to be valid, got %v", err)
		}
		if !r.MarkAsTransfer || r.CategoryID != nil || r.PlannedIncomeName != nil {
			t.Fatalf("unexpected mark_as_transfer rule: %+v", r)
		}
	})

	t.Run("rejects min_amount > max_amount", func(t *testing.T) {
		_, err := normalizeRuleFields(MatchTypeContains, "Coffee", nil, DirectionExpense, &minAmt, &maxAmt, &catID, nil, false, nil)
		if !errors.Is(err, ErrInvalidRule) {
			t.Fatalf("expected ErrInvalidRule when min > max, got %v", err)
		}
	})

	t.Run("normalizes valid rule with planned income name", func(t *testing.T) {
		r, err := normalizeRuleFields("", "  gusto ", nil, "inflow", nil, nil, nil, &incName, false, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if r.MatchType != MatchTypeContains || r.Direction != DirectionInflow || r.MerchantPattern != "gusto" {
			t.Fatalf("unexpected normalized rule: %+v", r)
		}
	})

	t.Run("accepts starts_with, ends_with, and valid regex, rejects invalid regex", func(t *testing.T) {
		for _, mt := range []string{MatchTypeStartsWith, MatchTypeEndsWith, MatchTypeRegex} {
			r, err := normalizeRuleFields(mt, "coffee", nil, DirectionAny, nil, nil, &catID, nil, false, nil)
			if err != nil {
				t.Fatalf("expected %s to be valid, got %v", mt, err)
			}
			if r.MatchType != mt {
				t.Fatalf("expected match type %s, got %s", mt, r.MatchType)
			}
		}

		_, err := normalizeRuleFields(MatchTypeRegex, "[unclosed", nil, DirectionAny, nil, nil, &catID, nil, false, nil)
		if !errors.Is(err, ErrInvalidRule) {
			t.Fatalf("expected ErrInvalidRule for invalid regex, got %v", err)
		}
	})
}

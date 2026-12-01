package matcher

import (
	"math"
	"sort"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/pkg/merchant"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

const MaxMatchWindowDays = 5.0

type TxCandidate struct {
	ID              uuid.UUID
	Amount          decimal.Decimal
	MerchantRaw     string
	MerchantClean   string
	TransactionDate time.Time
	Status          string // "POSTED" or "PENDING"
}

type MatchResult struct {
	MatchedTransactions []uuid.UUID
	IsSplitMatch        bool
}

var stdNormalizer = merchant.NewStandardNormalizer()

// CanonicalMerchantFamily reduces retailer variants (e.g. "Walmart.com", "WM Supercenter",
// "Amazon Marketplace") into a comparable canonical lowercase merchant family string.
func CanonicalMerchantFamily(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	cleaned := stdNormalizer.Clean(trimmed)
	if cleaned == "" {
		cleaned = trimmed
	}
	lower := strings.ToLower(strings.TrimSpace(cleaned))
	switch {
	case strings.HasPrefix(lower, "amazon") || strings.HasPrefix(lower, "amzn"):
		return "amazon"
	case strings.HasPrefix(lower, "walmart") || strings.HasPrefix(lower, "wal-mart") || strings.HasPrefix(lower, "wm supercenter"):
		return "walmart"
	case strings.HasPrefix(lower, "target"):
		return "target"
	case strings.HasPrefix(lower, "costco"):
		return "costco"
	case strings.HasPrefix(lower, "publix"):
		return "publix"
	case strings.Contains(lower, "privacy") || strings.HasPrefix(lower, "lithic"):
		return "privacy"
	default:
		return lower
	}
}

// MerchantsMatch checks whether a receipt merchant matches a transaction's clean or raw merchant.
func MerchantsMatch(receiptMerchant, txRaw, txClean string) bool {
	recFam := CanonicalMerchantFamily(receiptMerchant)
	if recFam == "" {
		return false
	}

	for _, cand := range []string{txClean, txRaw} {
		txFam := CanonicalMerchantFamily(cand)
		if txFam == "" {
			continue
		}
		if txFam == recFam {
			return true
		}
		if len(recFam) >= 4 && len(txFam) >= 4 {
			if strings.Contains(txFam, recFam) || strings.Contains(recFam, txFam) {
				return true
			}
		}
	}
	return false
}

// FilterCandidates restricts candidates to expense charges matching the receipt merchant
// within +/- 5 days of receiptDate, deduplicates PENDING/POSTED pairs of the same amount
// within 3 days (keeping POSTED), and sorts POSTED before PENDING, then closest date.
func FilterCandidates(receiptMerchant string, receiptDate time.Time, candidates []TxCandidate) []TxCandidate {
	var matched []TxCandidate
	for _, c := range candidates {
		if !c.Amount.IsNegative() {
			continue
		}
		if !receiptDate.IsZero() && !c.TransactionDate.IsZero() {
			days := math.Abs(c.TransactionDate.Sub(receiptDate).Hours()) / 24.0
			if days > MaxMatchWindowDays {
				continue
			}
		}
		if !MerchantsMatch(receiptMerchant, c.MerchantRaw, c.MerchantClean) {
			continue
		}
		matched = append(matched, c)
	}

	// Deduplicate PENDING authorizations that already have a matching POSTED charge of the
	// same amount within 3 days so they cannot combine into a false 2-charge subset match.
	var posted []TxCandidate
	for _, c := range matched {
		if strings.EqualFold(c.Status, "POSTED") {
			posted = append(posted, c)
		}
	}

	deduped := make([]TxCandidate, 0, len(matched))
	for _, c := range matched {
		if strings.EqualFold(c.Status, "PENDING") {
			cAmt := c.Amount.Abs().Round(2)
			shadowed := false
			for _, p := range posted {
				if p.Amount.Abs().Round(2).Equal(cAmt) {
					days := math.Abs(p.TransactionDate.Sub(c.TransactionDate).Hours()) / 24.0
					if days <= 3.0 {
						shadowed = true
						break
					}
				}
			}
			if shadowed {
				continue
			}
		}
		deduped = append(deduped, c)
	}

	sort.SliceStable(deduped, func(i, j int) bool {
		pi := strings.EqualFold(deduped[i].Status, "POSTED")
		pj := strings.EqualFold(deduped[j].Status, "POSTED")
		if pi != pj {
			return pi
		}
		if !receiptDate.IsZero() {
			di := math.Abs(deduped[i].TransactionDate.Sub(receiptDate).Hours())
			dj := math.Abs(deduped[j].TransactionDate.Sub(receiptDate).Hours())
			if di != dj {
				return di < dj
			}
		}
		return deduped[i].ID.String() < deduped[j].ID.String()
	})

	return deduped
}

// FindSubsetMatch finds an exact subset of 1, 2, or 3 expense candidates whose absolute
// amounts sum to targetTotal (rounded to 2 decimal places), preferring POSTED charges
// and smaller combinations first.
func FindSubsetMatch(targetTotal decimal.Decimal, candidates []TxCandidate) *MatchResult {
	target := targetTotal.Abs().Round(2)
	if !target.IsPositive() || len(candidates) == 0 {
		return nil
	}

	pool := candidates
	if len(pool) > 60 {
		pool = pool[:60]
	}

	amts := make([]decimal.Decimal, len(pool))
	isPosted := make([]bool, len(pool))
	for i, c := range pool {
		amts[i] = c.Amount.Abs().Round(2)
		isPosted[i] = strings.EqualFold(c.Status, "POSTED")
	}

	// 1. Single-charge exact match (pool is sorted POSTED first)
	for i := range pool {
		if amts[i].Equal(target) {
			return &MatchResult{
				MatchedTransactions: []uuid.UUID{pool[i].ID},
				IsSplitMatch:        false,
			}
		}
	}

	// 2. Two-charge combinations (all-POSTED pass first, then mixed/PENDING)
	for _, postedOnly := range []bool{true, false} {
		for i := 0; i < len(pool); i++ {
			if postedOnly && !isPosted[i] {
				continue
			}
			for j := i + 1; j < len(pool); j++ {
				if postedOnly && !isPosted[j] {
					continue
				}
				if amts[i].Add(amts[j]).Equal(target) {
					return &MatchResult{
						MatchedTransactions: []uuid.UUID{pool[i].ID, pool[j].ID},
						IsSplitMatch:        true,
					}
				}
			}
		}
	}

	// 3. Three-charge combinations (all-POSTED pass first, then mixed/PENDING)
	for _, postedOnly := range []bool{true, false} {
		for i := 0; i < len(pool); i++ {
			if postedOnly && !isPosted[i] {
				continue
			}
			for j := i + 1; j < len(pool); j++ {
				if postedOnly && !isPosted[j] {
					continue
				}
				two := amts[i].Add(amts[j])
				if two.GreaterThanOrEqual(target) {
					continue
				}
				for k := j + 1; k < len(pool); k++ {
					if postedOnly && !isPosted[k] {
						continue
					}
					if two.Add(amts[k]).Equal(target) {
						return &MatchResult{
							MatchedTransactions: []uuid.UUID{pool[i].ID, pool[j].ID, pool[k].ID},
							IsSplitMatch:        true,
						}
					}
				}
			}
		}
	}

	return nil
}

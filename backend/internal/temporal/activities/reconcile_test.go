package activities

import (
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/simplefin"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestMatchPostedToPending(t *testing.T) {
	acctID := uuid.New()
	pendingID := uuid.New()
	baseDate := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)

	t.Run("matches pending $40 Burger Bar to posted $48.50 BURGER BAR DOWNTOWN", func(t *testing.T) {
		pool := []TxRecord{
			{
				ID:              pendingID,
				AccountID:       acctID,
				Amount:          decimal.NewFromFloat(-40.00),
				MerchantRaw:     "Burger Bar",
				TransactionDate: baseDate,
				Status:          "PENDING",
			},
		}
		posted := TxRecord{
			AccountID:       acctID,
			ExternalID:      "ext-1",
			Amount:          decimal.NewFromFloat(-48.50),
			MerchantRaw:     "BURGER BAR DOWNTOWN",
			TransactionDate: baseDate.AddDate(0, 0, 2),
			Status:          "POSTED",
		}

		cand := MatchPostedToPending(posted, pool)
		if !cand.IsMatched {
			t.Fatalf("expected match, got IsMatched=false")
		}
		if cand.ExistingID != pendingID {
			t.Fatalf("ExistingID = %s, want %s", cand.ExistingID, pendingID)
		}
		if cand.TipDelta.StringFixed(2) != "8.50" {
			t.Fatalf("TipDelta = %s, want 8.50", cand.TipDelta.StringFixed(2))
		}
	})

	t.Run("does not match pending $40 Target to posted $65 Target (>30% tip margin)", func(t *testing.T) {
		pool := []TxRecord{
			{
				ID:              pendingID,
				AccountID:       acctID,
				Amount:          decimal.NewFromFloat(-40.00),
				MerchantRaw:     "Target",
				TransactionDate: baseDate,
				Status:          "PENDING",
			},
		}
		posted := TxRecord{
			AccountID:       acctID,
			ExternalID:      "ext-2",
			Amount:          decimal.NewFromFloat(-65.00),
			MerchantRaw:     "Target",
			TransactionDate: baseDate.AddDate(0, 0, 1),
			Status:          "POSTED",
		}

		cand := MatchPostedToPending(posted, pool)
		if cand.IsMatched {
			t.Fatalf("expected no match when posted exceeds 30%% margin, got %+v", cand)
		}
	})

	t.Run("matches Privacy.com pending PWP*PRIVACY 202 11242229 8261 to posted Pwp Privacy", func(t *testing.T) {
		pool := []TxRecord{
			{
				ID:              pendingID,
				AccountID:       acctID,
				Amount:          decimal.NewFromFloat(-15.00),
				MerchantRaw:     "PWP*PRIVACY 202 11242229 8261",
				MerchantClean:   "Pwp*privacy 202",
				TransactionDate: time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC),
				Status:          "PENDING",
			},
		}
		posted := TxRecord{
			AccountID:       acctID,
			ExternalID:      "ext-privacy",
			Amount:          decimal.NewFromFloat(-15.00),
			MerchantRaw:     "PWP PRIVACY",
			MerchantClean:   "Pwp Privacy",
			TransactionDate: time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC),
			Status:          "POSTED",
		}

		cand := MatchPostedToPending(posted, pool)
		if !cand.IsMatched || cand.ExistingID != pendingID {
			t.Fatalf("expected Privacy.com match, got %+v", cand)
		}
		if !cand.TipDelta.IsZero() {
			t.Fatalf("expected zero delta, got %s", cand.TipDelta.StringFixed(2))
		}
	})

	t.Run("matches renamed pending row via merchant_raw", func(t *testing.T) {
		pool := []TxRecord{
			{
				ID:              pendingID,
				AccountID:       acctID,
				Amount:          decimal.NewFromFloat(-15.00),
				MerchantRaw:     "PWP*PRIVACY 202 11242229 8261",
				MerchantClean:   "My Virtual Card Rename",
				TransactionDate: baseDate,
				Status:          "PENDING",
			},
		}
		posted := TxRecord{
			AccountID:       acctID,
			ExternalID:      "ext-renamed",
			Amount:          decimal.NewFromFloat(-15.00),
			MerchantRaw:     "Pwp Privacy",
			MerchantClean:   "Pwp Privacy",
			TransactionDate: baseDate.AddDate(0, 0, 2),
			Status:          "POSTED",
		}

		cand := MatchPostedToPending(posted, pool)
		if !cand.IsMatched || cand.ExistingID != pendingID {
			t.Fatalf("expected match via merchant_raw despite manual rename, got %+v", cand)
		}
	})

	t.Run("matches downward holds such as gas pre-auth $100 -> $42 and grocery $85 -> $78", func(t *testing.T) {
		gasPendingID := uuid.New()
		grocPendingID := uuid.New()
		pool := []TxRecord{
			{
				ID:              gasPendingID,
				AccountID:       acctID,
				Amount:          decimal.NewFromFloat(-100.00),
				MerchantRaw:     "SHELL OIL 57442",
				MerchantClean:   "Shell Oil",
				TransactionDate: baseDate,
				Status:          "PENDING",
			},
			{
				ID:              grocPendingID,
				AccountID:       acctID,
				Amount:          decimal.NewFromFloat(-85.00),
				MerchantRaw:     "INSTACART*PUBLIX",
				MerchantClean:   "Instacart*publix",
				TransactionDate: baseDate,
				Status:          "PENDING",
			},
		}

		gasPosted := TxRecord{
			AccountID:       acctID,
			ExternalID:      "ext-gas",
			Amount:          decimal.NewFromFloat(-42.00),
			MerchantRaw:     "SHELL SERVICE STATION",
			MerchantClean:   "Shell Service Station",
			TransactionDate: baseDate.AddDate(0, 0, 2),
			Status:          "POSTED",
		}
		// Ensure "Shell" matches "Shell Oil" -> Wait: "Shell Oil" vs "Shell Service Station" share "shell" token!
		// Let's also check direct Shell Oil -> Shell Oil Atlanta GA
		gasPostedSame := TxRecord{
			AccountID:       acctID,
			ExternalID:      "ext-gas-2",
			Amount:          decimal.NewFromFloat(-42.00),
			MerchantRaw:     "SHELL OIL ATLANTA GA",
			MerchantClean:   "Shell Oil",
			TransactionDate: baseDate.AddDate(0, 0, 2),
			Status:          "POSTED",
		}
		if got := MatchPostedToPending(gasPostedSame, pool); !got.IsMatched || got.ExistingID != gasPendingID || got.TipDelta.StringFixed(2) != "-58.00" {
			t.Fatalf("expected gas downward match with -58.00 delta, got %+v", got)
		}
		_ = gasPosted

		grocPosted := TxRecord{
			AccountID:       acctID,
			ExternalID:      "ext-groc",
			Amount:          decimal.NewFromFloat(-78.00),
			MerchantRaw:     "INSTACART PUBLIX",
			MerchantClean:   "Instacart Publix",
			TransactionDate: baseDate.AddDate(0, 0, 1),
			Status:          "POSTED",
		}
		if got := MatchPostedToPending(grocPosted, pool); !got.IsMatched || got.ExistingID != grocPendingID || got.TipDelta.StringFixed(2) != "-7.00" {
			t.Fatalf("expected grocery downward match with -7.00 delta, got %+v", got)
		}
	})

	t.Run("handles 7-10 day holiday settlement window", func(t *testing.T) {
		pool := []TxRecord{
			{
				ID:              pendingID,
				AccountID:       acctID,
				Amount:          decimal.NewFromFloat(-25.00),
				MerchantRaw:     "TRADER JOE'S #104",
				MerchantClean:   "Trader Joe's",
				TransactionDate: baseDate,
				Status:          "PENDING",
			},
		}
		within10 := TxRecord{
			AccountID:       acctID,
			ExternalID:      "ext-9d",
			Amount:          decimal.NewFromFloat(-25.00),
			MerchantRaw:     "TRADER JOES",
			MerchantClean:   "Trader Joes",
			TransactionDate: baseDate.AddDate(0, 0, 9),
			Status:          "POSTED",
		}
		if got := MatchPostedToPending(within10, pool); !got.IsMatched {
			t.Fatalf("expected 9-day settlement match to succeed")
		}

		beyond10 := within10
		beyond10.TransactionDate = baseDate.AddDate(0, 0, 11)
		if got := MatchPostedToPending(beyond10, pool); got.IsMatched {
			t.Fatalf("expected >10-day settlement not to match, got %+v", got)
		}
	})

	t.Run("picks best-scoring candidate instead of greedy first match", func(t *testing.T) {
		olderID := uuid.New()
		closerID := uuid.New()
		pool := []TxRecord{
			{
				ID:              olderID,
				AccountID:       acctID,
				Amount:          decimal.NewFromFloat(-15.00),
				MerchantRaw:     "PWP PRIVACY",
				MerchantClean:   "Pwp Privacy",
				TransactionDate: baseDate.AddDate(0, 0, -6),
				Status:          "PENDING",
			},
			{
				ID:              closerID,
				AccountID:       acctID,
				Amount:          decimal.NewFromFloat(-15.00),
				MerchantRaw:     "PWP*PRIVACY 202",
				MerchantClean:   "Pwp*privacy 202",
				TransactionDate: baseDate.AddDate(0, 0, -1),
				Status:          "PENDING",
			},
		}
		posted := TxRecord{
			AccountID:       acctID,
			ExternalID:      "ext-best",
			Amount:          decimal.NewFromFloat(-15.00),
			MerchantRaw:     "Pwp Privacy",
			MerchantClean:   "Pwp Privacy",
			TransactionDate: baseDate,
			Status:          "POSTED",
		}

		cand := MatchPostedToPending(posted, pool)
		if !cand.IsMatched || cand.ExistingID != closerID {
			t.Fatalf("expected closer candidate %s, got %+v", closerID, cand)
		}
	})

	t.Run("Tier 4 unambiguous exact-amount fallback matches 1-to-1 and rejects ambiguous pairs", func(t *testing.T) {
		p1 := uuid.New()
		pool := []TxRecord{
			{
				ID:              p1,
				AccountID:       acctID,
				Amount:          decimal.NewFromFloat(-19.99),
				MerchantRaw:     "AUTH HOLD 99120",
				MerchantClean:   "Auth Hold",
				TransactionDate: baseDate,
				Status:          "PENDING",
			},
		}
		posted1 := TxRecord{
			AccountID:       acctID,
			ExternalID:      "ext-t4-1",
			Amount:          decimal.NewFromFloat(-19.99),
			MerchantRaw:     "ACME CLOUD BILLING",
			MerchantClean:   "Acme Cloud Billing",
			TransactionDate: baseDate.AddDate(0, 0, 2),
			Status:          "POSTED",
		}

		cand := MatchPostedToPendingWithBatch(posted1, pool, []TxRecord{posted1})
		if !cand.IsMatched || cand.ExistingID != p1 {
			t.Fatalf("expected unambiguous Tier 4 match, got %+v", cand)
		}

		// Two posted transactions with same amount on same account -> ambiguous, must reject.
		posted2 := posted1
		posted2.ExternalID = "ext-t4-2"
		candAmbiguousPosted := MatchPostedToPendingWithBatch(posted1, pool, []TxRecord{posted1, posted2})
		if candAmbiguousPosted.IsMatched {
			t.Fatalf("expected Tier 4 to reject when 2 posted share exact amount, got %+v", candAmbiguousPosted)
		}

		// Two pending transactions with same amount on same account -> ambiguous, must reject.
		p2 := uuid.New()
		pool2 := append(pool, TxRecord{
			ID:              p2,
			AccountID:       acctID,
			Amount:          decimal.NewFromFloat(-19.99),
			MerchantRaw:     "OTHER AUTH 551",
			MerchantClean:   "Other Auth",
			TransactionDate: baseDate.AddDate(0, 0, 1),
			Status:          "PENDING",
		})
		candAmbiguousPending := MatchPostedToPendingWithBatch(posted1, pool2, []TxRecord{posted1})
		if candAmbiguousPending.IsMatched {
			t.Fatalf("expected Tier 4 to reject when 2 pending share exact amount, got %+v", candAmbiguousPending)
		}
	})

	t.Run("MatchPostedToPendingExact rejects non-exact active pending match like Walmart -$1.05 vs -$1.28", func(t *testing.T) {
		pID := uuid.New()
		pool := []TxRecord{
			{
				ID:              pID,
				AccountID:       acctID,
				Amount:          decimal.NewFromFloat(-1.05),
				MerchantRaw:     "Walmart200015568412816 BENTONVILLE USA",
				MerchantClean:   "Walmart.com",
				TransactionDate: baseDate,
				Status:          "PENDING",
			},
		}
		posted := TxRecord{
			AccountID:       acctID,
			ExternalID:      "ext-walmart-128",
			Amount:          decimal.NewFromFloat(-1.28),
			MerchantRaw:     "Walmart200015568412816 BENTONVILLE USA",
			MerchantClean:   "Walmart.com",
			TransactionDate: baseDate,
			Status:          "POSTED",
		}
		if got := MatchPostedToPendingExact(posted, pool, []TxRecord{posted}); got.IsMatched {
			t.Fatalf("expected MatchPostedToPendingExact to reject non-exact active pending hold, got %+v", got)
		}

		// Exact match still succeeds.
		postedExact := posted
		postedExact.Amount = decimal.NewFromFloat(-1.05)
		if got := MatchPostedToPendingExact(postedExact, pool, []TxRecord{postedExact}); !got.IsMatched || got.ExistingID != pID {
			t.Fatalf("expected MatchPostedToPendingExact to match exact amount, got %+v", got)
		}
	})

	t.Run("MatchPendingToPosted allows 1-to-1 tip/downward match and rejects multi-charge merchant", func(t *testing.T) {
		pID := uuid.New()
		p := TxRecord{
			ID:              pID,
			AccountID:       acctID,
			Amount:          decimal.NewFromFloat(-40.00),
			MerchantRaw:     "BURGER BAR",
			MerchantClean:   "Burger Bar",
			TransactionDate: baseDate,
			Status:          "PENDING",
		}
		posted1 := TxRecord{
			ID:              uuid.New(),
			AccountID:       acctID,
			Amount:          decimal.NewFromFloat(-48.50),
			MerchantRaw:     "BURGER BAR DOWNTOWN",
			MerchantClean:   "Burger Bar Downtown",
			TransactionDate: baseDate.AddDate(0, 0, 1),
			Status:          "POSTED",
		}
		got := MatchPendingToPosted(p, []TxRecord{posted1}, []TxRecord{p}, nil)
		if !got.IsMatched || got.ExistingID != posted1.ID || got.TipDelta.StringFixed(2) != "8.50" {
			t.Fatalf("expected 1-to-1 retroactive tip match, got %+v", got)
		}

		// When a second posted charge for the same merchant exists in the 7-day window, reject non-exact match.
		posted2 := TxRecord{
			ID:              uuid.New(),
			AccountID:       acctID,
			Amount:          decimal.NewFromFloat(-12.00),
			MerchantRaw:     "BURGER BAR",
			MerchantClean:   "Burger Bar",
			TransactionDate: baseDate.AddDate(0, 0, 2),
			Status:          "POSTED",
		}
		gotMulti := MatchPendingToPosted(p, []TxRecord{posted1, posted2}, []TxRecord{p}, nil)
		if gotMulti.IsMatched {
			t.Fatalf("expected multi-charge merchant to reject non-exact retroactive match, got %+v", gotMulti)
		}
	})
}

func TestMatchPendingToPending(t *testing.T) {
	acctID := uuid.New()
	otherAcctID := uuid.New()
	baseDate := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)

	t.Run("adopts a re-issued pending with same account, exact amount, and matching merchant", func(t *testing.T) {
		existingID := uuid.New()
		pool := []TxRecord{
			{
				ID:              existingID,
				AccountID:       acctID,
				ExternalID:      "sf-dec5",
				Amount:          decimal.NewFromFloat(-19.98),
				MerchantRaw:     "Carters, Inc.",
				MerchantClean:   "Carters",
				TransactionDate: baseDate,
				Status:          "PENDING",
				PendingDropped:  true,
			},
		}
		incoming := TxRecord{
			AccountID:       acctID,
			ExternalID:      "sf-dec7",
			Amount:          decimal.NewFromFloat(-19.98),
			MerchantRaw:     "CARTERS INC",
			MerchantClean:   "Carters",
			TransactionDate: baseDate.AddDate(0, 0, 2),
			Status:          "PENDING",
		}

		cand := MatchPendingToPending(incoming, pool, []TxRecord{incoming})
		if !cand.IsMatched || cand.ExistingID != existingID {
			t.Fatalf("expected re-issue to adopt the dropped row, got %+v", cand)
		}
		if !cand.TipDelta.IsZero() {
			t.Fatalf("expected zero tip delta for pending->pending, got %s", cand.TipDelta)
		}
	})

	t.Run("rejects a re-issue on a different account", func(t *testing.T) {
		pool := []TxRecord{
			{
				ID:              uuid.New(),
				AccountID:       otherAcctID,
				Amount:          decimal.NewFromFloat(-19.98),
				MerchantRaw:     "Carters, Inc.",
				TransactionDate: baseDate,
				Status:          "PENDING",
			},
		}
		incoming := TxRecord{
			AccountID:       acctID,
			Amount:          decimal.NewFromFloat(-19.98),
			MerchantRaw:     "Carters, Inc.",
			TransactionDate: baseDate.AddDate(0, 0, 2),
			Status:          "PENDING",
		}
		if cand := MatchPendingToPending(incoming, pool, nil); cand.IsMatched {
			t.Fatalf("expected no cross-account match, got %+v", cand)
		}
	})

	t.Run("rejects a re-issue with a different amount", func(t *testing.T) {
		pool := []TxRecord{
			{
				ID:              uuid.New(),
				AccountID:       acctID,
				Amount:          decimal.NewFromFloat(-25.00),
				MerchantRaw:     "Carters, Inc.",
				TransactionDate: baseDate,
				Status:          "PENDING",
			},
		}
		incoming := TxRecord{
			AccountID:       acctID,
			Amount:          decimal.NewFromFloat(-19.98),
			MerchantRaw:     "Carters, Inc.",
			TransactionDate: baseDate.AddDate(0, 0, 2),
			Status:          "PENDING",
		}
		if cand := MatchPendingToPending(incoming, pool, nil); cand.IsMatched {
			t.Fatalf("expected no match on amount mismatch, got %+v", cand)
		}
	})

	t.Run("rejects a re-issue beyond the 5-day window", func(t *testing.T) {
		pool := []TxRecord{
			{
				ID:              uuid.New(),
				AccountID:       acctID,
				Amount:          decimal.NewFromFloat(-19.98),
				MerchantRaw:     "Carters, Inc.",
				TransactionDate: baseDate,
				Status:          "PENDING",
			},
		}
		incoming := TxRecord{
			AccountID:       acctID,
			Amount:          decimal.NewFromFloat(-19.98),
			MerchantRaw:     "Carters, Inc.",
			TransactionDate: baseDate.AddDate(0, 0, 6),
			Status:          "PENDING",
		}
		if cand := MatchPendingToPending(incoming, pool, nil); cand.IsMatched {
			t.Fatalf("expected no match beyond 5 days, got %+v", cand)
		}
	})

	t.Run("rejects an ambiguous Tier 4 fallback when several same-amount rows compete", func(t *testing.T) {
		// Distinct merchants below the Tier 1 threshold, same account + exact amount: the
		// fallback must not guess which one the re-issue belongs to.
		pool := []TxRecord{
			{
				ID:              uuid.New(),
				AccountID:       acctID,
				Amount:          decimal.NewFromFloat(-19.98),
				MerchantRaw:     "Zebra Consulting",
				TransactionDate: baseDate,
				Status:          "PENDING",
			},
			{
				ID:              uuid.New(),
				AccountID:       acctID,
				Amount:          decimal.NewFromFloat(-19.98),
				MerchantRaw:     "Yak Deliveries",
				TransactionDate: baseDate.AddDate(0, 0, 1),
				Status:          "PENDING",
			},
		}
		incoming := TxRecord{
			AccountID:       acctID,
			Amount:          decimal.NewFromFloat(-19.98),
			MerchantRaw:     "Wolf Bakery",
			TransactionDate: baseDate.AddDate(0, 0, 1),
			Status:          "PENDING",
		}
		if cand := MatchPendingToPending(incoming, pool, nil); cand.IsMatched {
			t.Fatalf("expected ambiguous exact-amount fallback to be rejected, got %+v", cand)
		}
	})

	t.Run("accepts an unambiguous Tier 4 fallback on exact amount alone", func(t *testing.T) {
		existingID := uuid.New()
		pool := []TxRecord{
			{
				ID:              existingID,
				AccountID:       acctID,
				Amount:          decimal.NewFromFloat(-19.98),
				MerchantRaw:     "Zebra Consulting",
				TransactionDate: baseDate,
				Status:          "PENDING",
			},
		}
		incoming := TxRecord{
			AccountID:       acctID,
			Amount:          decimal.NewFromFloat(-19.98),
			MerchantRaw:     "Wolf Bakery",
			TransactionDate: baseDate.AddDate(0, 0, 1),
			Status:          "PENDING",
		}
		cand := MatchPendingToPending(incoming, pool, []TxRecord{incoming})
		if !cand.IsMatched || cand.ExistingID != existingID {
			t.Fatalf("expected unambiguous exact-amount fallback to match, got %+v", cand)
		}
	})

	t.Run("rejects the Tier 4 fallback when two identical re-issues arrive in one batch", func(t *testing.T) {
		existingID := uuid.New()
		pool := []TxRecord{
			{
				ID:              existingID,
				AccountID:       acctID,
				Amount:          decimal.NewFromFloat(-19.98),
				MerchantRaw:     "Zebra Consulting",
				TransactionDate: baseDate,
				Status:          "PENDING",
			},
		}
		incomingA := TxRecord{
			ID:              uuid.New(),
			AccountID:       acctID,
			Amount:          decimal.NewFromFloat(-19.98),
			MerchantRaw:     "Wolf Bakery",
			TransactionDate: baseDate.AddDate(0, 0, 1),
			Status:          "PENDING",
		}
		incomingB := TxRecord{
			ID:              uuid.New(),
			AccountID:       acctID,
			Amount:          decimal.NewFromFloat(-19.98),
			MerchantRaw:     "Wolf Bakery",
			TransactionDate: baseDate.AddDate(0, 0, 1),
			Status:          "PENDING",
		}
		// Each re-issue sees the other in the batch, so neither is unambiguous.
		if cand := MatchPendingToPending(incomingA, pool, []TxRecord{incomingA, incomingB}); cand.IsMatched {
			t.Fatalf("expected batch ambiguity to reject the fallback, got %+v", cand)
		}
	})
}

func TestTransactionDate(t *testing.T) {
	posted := int64(1700000000)
	transacted := int64(1699900000)

	if got := transactionDate(simplefin.TransactionDTO{Posted: posted, TransactedAt: transacted}); got.Unix() != posted {
		t.Fatalf("expected posted timestamp %d, got %d", posted, got.Unix())
	}
	if got := transactionDate(simplefin.TransactionDTO{Posted: 0, TransactedAt: transacted}); got.Unix() != transacted {
		t.Fatalf("expected transacted_at timestamp %d when posted=0, got %d", transacted, got.Unix())
	}
	before := time.Now().UTC().Add(-time.Second)
	got := transactionDate(simplefin.TransactionDTO{})
	if got.Before(before) {
		t.Fatalf("expected current UTC time fallback when both timestamps are 0, got %v", got)
	}
}

func TestShouldSkipBeforeCutover(t *testing.T) {
	cutover := time.Date(2026, 11, 10, 15, 30, 0, 0, time.UTC)

	if ShouldSkipBeforeCutover(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), nil) {
		t.Fatalf("nil cutover must never skip")
	}
	if !ShouldSkipBeforeCutover(time.Date(2026, 11, 9, 23, 59, 0, 0, time.UTC), &cutover) {
		t.Fatalf("expected day strictly before cutover to be skipped")
	}
	if ShouldSkipBeforeCutover(time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC), &cutover) {
		t.Fatalf("expected tx on cutover calendar day to be kept")
	}
	if ShouldSkipBeforeCutover(time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC), &cutover) {
		t.Fatalf("expected tx after cutover to be kept")
	}
}

func TestComputeFeedCutoverDate(t *testing.T) {
	latest := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	override := time.Date(2026, 10, 1, 18, 0, 0, 0, time.UTC)

	if got := ComputeFeedCutoverDate(nil, nil); got != nil {
		t.Fatalf("expected nil when both latest and override are nil, got %v", got)
	}
	gotDefault := ComputeFeedCutoverDate(&latest, nil)
	wantDefault := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	if gotDefault == nil || !gotDefault.Equal(wantDefault) {
		t.Fatalf("expected default cutover %v, got %v", wantDefault, gotDefault)
	}
	gotOverride := ComputeFeedCutoverDate(&latest, &override)
	wantOverride := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	if gotOverride == nil || !gotOverride.Equal(wantOverride) {
		t.Fatalf("expected override cutover %v, got %v", wantOverride, gotOverride)
	}
}

func TestMatchIncomingPostedCrossProvider(t *testing.T) {
	acctA := uuid.New()
	acctB := uuid.New()
	baseDate := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)

	t.Run("adopts SimpleFIN posted row from incoming Plaid within +/-3 days", func(t *testing.T) {
		existingID := uuid.New()
		pool := []TxRecord{{
			ID:              existingID,
			AccountID:       acctA,
			ExternalID:      "sf-tx-100",
			Amount:          decimal.NewFromFloat(-42.19),
			MerchantRaw:     "TRADER JOE S #123",
			MerchantClean:   "Trader Joe's",
			TransactionDate: baseDate,
			Status:          "POSTED",
		}}
		incoming := TxRecord{
			AccountID:       acctA,
			ExternalID:      "plaid:tx-abc",
			Amount:          decimal.NewFromFloat(-42.19),
			MerchantRaw:     "TRADER JOES #123",
			MerchantClean:   "Trader Joes",
			TransactionDate: baseDate.AddDate(0, 0, 2),
			Status:          "POSTED",
		}
		cand := MatchIncomingPostedCrossProvider(incoming, pool, []TxRecord{incoming}, nil)
		if !cand.IsMatched || cand.ExistingID != existingID {
			t.Fatalf("expected cross-provider match, got %+v", cand)
		}
	})

	t.Run("adopts Plaid posted row from incoming SimpleFIN", func(t *testing.T) {
		existingID := uuid.New()
		pool := []TxRecord{{
			ID:              existingID,
			AccountID:       acctA,
			ExternalID:      "plaid:tx-old",
			Amount:          decimal.NewFromFloat(-18.50),
			MerchantRaw:     "Chipotle",
			MerchantClean:   "Chipotle",
			TransactionDate: baseDate,
			Status:          "POSTED",
		}}
		incoming := TxRecord{
			AccountID:       acctA,
			ExternalID:      "sf-tx-new",
			Amount:          decimal.NewFromFloat(-18.50),
			MerchantRaw:     "CHIPOTLE ONLINE",
			MerchantClean:   "Chipotle",
			TransactionDate: baseDate.AddDate(0, 0, -1),
			Status:          "POSTED",
		}
		cand := MatchIncomingPostedCrossProvider(incoming, pool, []TxRecord{incoming}, nil)
		if !cand.IsMatched || cand.ExistingID != existingID {
			t.Fatalf("expected reverse cross-provider match, got %+v", cand)
		}
	})

	t.Run("never collapses two identical charges from the same provider", func(t *testing.T) {
		pool := []TxRecord{{
			ID:              uuid.New(),
			AccountID:       acctA,
			ExternalID:      "plaid:coffee-1",
			Amount:          decimal.NewFromFloat(-5.75),
			MerchantRaw:     "Starbucks",
			MerchantClean:   "Starbucks",
			TransactionDate: baseDate,
			Status:          "POSTED",
		}}
		incoming := TxRecord{
			AccountID:       acctA,
			ExternalID:      "plaid:coffee-2",
			Amount:          decimal.NewFromFloat(-5.75),
			MerchantRaw:     "Starbucks",
			MerchantClean:   "Starbucks",
			TransactionDate: baseDate,
			Status:          "POSTED",
		}
		if cand := MatchIncomingPostedCrossProvider(incoming, pool, []TxRecord{incoming}, nil); cand.IsMatched {
			t.Fatalf("same-provider rows must never collapse, got %+v", cand)
		}
	})

	t.Run("rejects different account, amount, >3 days, or ambiguous batch", func(t *testing.T) {
		existingID := uuid.New()
		pool := []TxRecord{{
			ID:              existingID,
			AccountID:       acctA,
			ExternalID:      "sf-1",
			Amount:          decimal.NewFromFloat(-25.00),
			MerchantRaw:     "Target",
			MerchantClean:   "Target",
			TransactionDate: baseDate,
			Status:          "POSTED",
		}}

		// Different account
		if cand := MatchIncomingPostedCrossProvider(TxRecord{
			AccountID: acctB, ExternalID: "plaid:1", Amount: decimal.NewFromFloat(-25.00),
			MerchantRaw: "Target", MerchantClean: "Target", TransactionDate: baseDate, Status: "POSTED",
		}, pool, nil, nil); cand.IsMatched {
			t.Fatalf("expected no match for different account")
		}
		// Different amount
		if cand := MatchIncomingPostedCrossProvider(TxRecord{
			AccountID: acctA, ExternalID: "plaid:2", Amount: decimal.NewFromFloat(-25.01),
			MerchantRaw: "Target", MerchantClean: "Target", TransactionDate: baseDate, Status: "POSTED",
		}, pool, nil, nil); cand.IsMatched {
			t.Fatalf("expected no match for different amount")
		}
		// 4 days apart
		if cand := MatchIncomingPostedCrossProvider(TxRecord{
			AccountID: acctA, ExternalID: "plaid:3", Amount: decimal.NewFromFloat(-25.00),
			MerchantRaw: "Target", MerchantClean: "Target", TransactionDate: baseDate.AddDate(0, 0, 4), Status: "POSTED",
		}, pool, nil, nil); cand.IsMatched {
			t.Fatalf("expected no match beyond 3 days")
		}
		// Already used ID
		if cand := MatchIncomingPostedCrossProvider(TxRecord{
			AccountID: acctA, ExternalID: "plaid:4", Amount: decimal.NewFromFloat(-25.00),
			MerchantRaw: "Target", MerchantClean: "Target", TransactionDate: baseDate, Status: "POSTED",
		}, pool, nil, map[uuid.UUID]bool{existingID: true}); cand.IsMatched {
			t.Fatalf("expected no match when existing row already adopted")
		}
		// Two competing incoming rows in the same batch
		incA := TxRecord{
			AccountID: acctA, ExternalID: "plaid:5a", Amount: decimal.NewFromFloat(-25.00),
			MerchantRaw: "Target", MerchantClean: "Target", TransactionDate: baseDate, Status: "POSTED",
		}
		incB := TxRecord{
			AccountID: acctA, ExternalID: "plaid:5b", Amount: decimal.NewFromFloat(-25.00),
			MerchantRaw: "Target", MerchantClean: "Target", TransactionDate: baseDate, Status: "POSTED",
		}
		if cand := MatchIncomingPostedCrossProvider(incA, pool, []TxRecord{incA, incB}, nil); cand.IsMatched {
			t.Fatalf("expected batch ambiguity to suppress adoption")
		}
	})
}

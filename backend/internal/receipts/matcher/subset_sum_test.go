package matcher

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestFindSubsetMatch_MultiPackagePair(t *testing.T) {
	id1 := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	id2 := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	id3 := uuid.MustParse("00000000-0000-0000-0000-000000000003")

	res := FindSubsetMatch(decimal.RequireFromString("100.00"), []TxCandidate{
		{ID: id1, Amount: decimal.RequireFromString("-30.00"), Status: "POSTED"},
		{ID: id2, Amount: decimal.RequireFromString("-15.00"), Status: "POSTED"},
		{ID: id3, Amount: decimal.RequireFromString("-70.00"), Status: "POSTED"},
	})
	if res == nil {
		t.Fatal("expected match for $100.00 = $30 + $70")
	}
	if !res.IsSplitMatch {
		t.Fatal("expected IsSplitMatch == true")
	}
	if len(res.MatchedTransactions) != 2 || res.MatchedTransactions[0] != id1 || res.MatchedTransactions[1] != id3 {
		t.Fatalf("unexpected matched IDs: %v", res.MatchedTransactions)
	}
}

func TestFindSubsetMatch_ThreeCharges(t *testing.T) {
	id1 := uuid.New()
	id2 := uuid.New()
	id3 := uuid.New()

	res := FindSubsetMatch(decimal.RequireFromString("60.00"), []TxCandidate{
		{ID: id1, Amount: decimal.RequireFromString("-10.00"), Status: "POSTED"},
		{ID: id2, Amount: decimal.RequireFromString("-20.00"), Status: "POSTED"},
		{ID: id3, Amount: decimal.RequireFromString("-30.00"), Status: "POSTED"},
	})
	if res == nil || !res.IsSplitMatch || len(res.MatchedTransactions) != 3 {
		t.Fatalf("expected 3-charge match, got %+v", res)
	}
}

func TestFilterCandidates_PrefersPosted_DedupsPending_EnforcesWindow(t *testing.T) {
	recDate := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	pendingShadow := uuid.New()
	postedMatch := uuid.New()
	outOfWindow := uuid.New()
	wrongMerchant := uuid.New()

	filtered := FilterCandidates("Walmart.com", recDate, []TxCandidate{
		{
			ID:              pendingShadow,
			Amount:          decimal.RequireFromString("-50.00"),
			MerchantRaw:     "WALMART.COM 8009666546",
			TransactionDate: recDate,
			Status:          "PENDING",
		},
		{
			ID:              postedMatch,
			Amount:          decimal.RequireFromString("-50.00"),
			MerchantRaw:     "WAL-MART #1234",
			MerchantClean:   "Walmart",
			TransactionDate: recDate.Add(24 * time.Hour),
			Status:          "POSTED",
		},
		{
			ID:              outOfWindow,
			Amount:          decimal.RequireFromString("-50.00"),
			MerchantClean:   "Walmart",
			TransactionDate: recDate.Add(7 * 24 * time.Hour),
			Status:          "POSTED",
		},
		{
			ID:              wrongMerchant,
			Amount:          decimal.RequireFromString("-50.00"),
			MerchantClean:   "Target",
			TransactionDate: recDate,
			Status:          "POSTED",
		},
	})

	if len(filtered) != 1 || filtered[0].ID != postedMatch {
		t.Fatalf("expected only postedMatch (%s), got %+v", postedMatch, filtered)
	}

	// Ensure a $100 receipt does NOT match $50 pending + $50 posted duplicate.
	if res := FindSubsetMatch(decimal.RequireFromString("100.00"), filtered); res != nil {
		t.Fatalf("expected nil when duplicate pending was pruned, got %+v", res)
	}
}

func TestMerchantsMatch_PrivacyAndPublix(t *testing.T) {
	cases := []struct {
		receiptMerchant string
		txRaw           string
		txClean         string
		want            bool
	}{
		{"Privacy.com", "PWP*PRIVACY 202 11242229 8261", "Pwp*privacy 202", true},
		{"Privacy.com", "PWP PRIVACY", "Pwp Privacy", true},
		{"Publix", "PUBLIX #1210 FLEMING ISLA FL", "Publix", true},
		{"Publix", "PUBLIX SUPER MAR #1210", "Publix Super Mar", true},
		{"Publix", "TARGET #1234", "Target", false},
	}

	for _, tc := range cases {
		if got := MerchantsMatch(tc.receiptMerchant, tc.txRaw, tc.txClean); got != tc.want {
			t.Fatalf("MerchantsMatch(%q, %q, %q) = %v, want %v", tc.receiptMerchant, tc.txRaw, tc.txClean, got, tc.want)
		}
	}
}

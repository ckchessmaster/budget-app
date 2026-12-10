package activities

import (
	"math"
	"strings"
	"time"
	"unicode"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/ckchessmaster/budget-app/backend/pkg/fuzzy"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type TxRecord struct {
	ID                  uuid.UUID
	AccountID           uuid.UUID
	ExternalID          string
	Amount              decimal.Decimal
	MerchantRaw         string
	MerchantClean       string
	TransactionDate     time.Time
	Status              string
	Origin              string
	BudgetMonth         *time.Time
	CategoryID          *uuid.UUID
	PlannedIncomeID     *uuid.UUID
	CategorizedBy       string
	AppliedRuleID       *uuid.UUID
	UserNotes           *string
	NeedsReview         bool
	ReviewIgnored       bool
	HasSplits           bool
	PendingMissingSince *time.Time
	PendingMissingSyncs int
	PendingDropped      bool
	TransferLinkedID    *uuid.UUID
}

type MatchCandidate struct {
	ExistingID uuid.UUID
	IsMatched  bool
	TipDelta   decimal.Decimal
}

type amountMatchKind int

const (
	amountMatchNone amountMatchKind = iota
	amountMatchExact
	amountMatchTip
	amountMatchDownward
)

var leadingNoiseTokens = map[string]struct{}{
	"pos":       {},
	"debit":     {},
	"credit":    {},
	"purchase":  {},
	"checkcard": {},
	"chk":       {},
	"ach":       {},
	"pending":   {},
	"auth":      {},
	"card":      {},
	"sq":        {},
	"tst":       {},
	"paypal":    {},
	"pp":        {},
	"sp":        {},
	"stripe":    {},
	"py":        {},
	"pwp":       {},
	"dd":        {},
	"uep":       {},
	"apl":       {},
	"in":        {},
	"cko":       {},
	"dbt":       {},
	"crd":       {},
	"visa":      {},
	"mc":        {},
	"web":       {},
	"recurring": {},
	"autopay":   {},
	"payment":   {},
	"pmt":       {},
}

var trailingRegionCodes = map[string]struct{}{
	"us": {}, "usa": {}, "uk": {}, "ca": {}, "mx": {},
	"al": {}, "ak": {}, "az": {}, "ar": {}, "co": {}, "ct": {}, "de": {}, "fl": {},
	"ga": {}, "hi": {}, "id": {}, "il": {}, "in": {}, "ia": {}, "ks": {}, "ky": {},
	"la": {}, "me": {}, "md": {}, "ma": {}, "mi": {}, "mn": {}, "ms": {}, "mo": {},
	"mt": {}, "ne": {}, "nv": {}, "nh": {}, "nj": {}, "nm": {}, "ny": {}, "nc": {},
	"nd": {}, "oh": {}, "ok": {}, "or": {}, "pa": {}, "ri": {}, "sc": {}, "sd": {},
	"tn": {}, "tx": {}, "ut": {}, "vt": {}, "va": {}, "wa": {}, "wv": {}, "wi": {},
	"wy": {}, "dc": {}, "pr": {},
}

func isWithinTipMargin(pendingAmt, postedAmt decimal.Decimal) (bool, decimal.Decimal) {
	// Must have the same sign (both outflows or both inflows) and non-zero pending.
	if pendingAmt.IsZero() || pendingAmt.Sign() != postedAmt.Sign() {
		return false, decimal.Zero
	}
	absPending := pendingAmt.Abs()
	absPosted := postedAmt.Abs()

	if absPosted.Equal(absPending) {
		return true, decimal.Zero
	}
	if absPosted.LessThan(absPending) {
		return false, decimal.Zero
	}

	// Posted amount may be 0% to 30% higher than pending authorization.
	maxAllowed := absPending.Mul(decimal.NewFromFloat(1.30))
	if absPosted.LessThanOrEqual(maxAllowed) {
		return true, absPosted.Sub(absPending).Round(2)
	}
	return false, decimal.Zero
}

func evaluatePendingAmountMatch(pendingAmt, postedAmt decimal.Decimal) (amountMatchKind, decimal.Decimal, bool) {
	if pendingAmt.IsZero() || pendingAmt.Sign() != postedAmt.Sign() {
		return amountMatchNone, decimal.Zero, false
	}
	absPending := pendingAmt.Abs()
	absPosted := postedAmt.Abs()

	if absPosted.Equal(absPending) {
		return amountMatchExact, decimal.Zero, true
	}

	delta := absPosted.Sub(absPending).Round(2)
	if absPosted.GreaterThan(absPending) {
		maxAllowed := absPending.Mul(decimal.NewFromFloat(1.30))
		if absPosted.LessThanOrEqual(maxAllowed) {
			return amountMatchTip, delta, true
		}
		return amountMatchNone, decimal.Zero, false
	}

	// Downward adjustment (e.g. gas pre-auth, grocery/hotel hold, partial capture, FX drop).
	minAllowed := absPending.Mul(decimal.NewFromFloat(0.10))
	if absPosted.GreaterThanOrEqual(minAllowed) {
		return amountMatchDownward, delta, true
	}
	return amountMatchNone, decimal.Zero, false
}

func isDigitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func canonicalMerchantTokens(raw string) []string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	tokens := strings.Fields(b.String())
	if len(tokens) == 0 {
		return nil
	}

	// Strip leading processor/bank noise tokens when substantive tokens remain.
	for len(tokens) > 1 {
		if _, ok := leadingNoiseTokens[tokens[0]]; ok {
			tokens = tokens[1:]
			continue
		}
		break
	}

	// Drop pure numeric tokens (store/terminal/reference IDs) when other tokens remain.
	nonNumeric := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if !isDigitsOnly(tok) {
			nonNumeric = append(nonNumeric, tok)
		}
	}
	if len(nonNumeric) > 0 {
		tokens = nonNumeric
	}

	// Strip up to 2 trailing region/state codes (e.g. "GA US") when other tokens remain.
	for i := 0; i < 2 && len(tokens) > 1; i++ {
		last := tokens[len(tokens)-1]
		if _, ok := trailingRegionCodes[last]; ok {
			tokens = tokens[:len(tokens)-1]
			continue
		}
		break
	}

	return tokens
}

func merchantSimilarity(a, b string) float64 {
	na := strings.ToLower(strings.TrimSpace(a))
	nb := strings.ToLower(strings.TrimSpace(b))
	if na == "" || nb == "" {
		return 0
	}
	sim := fuzzy.Similarity(na, nb)
	if sim >= 0.80 {
		return sim
	}
	// Handle location/branch suffixes appended on settlement (e.g. "Burger Bar" -> "BURGER BAR DOWNTOWN").
	if strings.HasPrefix(nb, na+" ") || strings.HasPrefix(na, nb+" ") {
		return 0.85
	}
	return sim
}

func canonicalStringPairScore(a, b string) float64 {
	tokensA := canonicalMerchantTokens(a)
	tokensB := canonicalMerchantTokens(b)
	if len(tokensA) == 0 || len(tokensB) == 0 {
		return merchantSimilarity(a, b)
	}

	joinedA := strings.Join(tokensA, " ")
	joinedB := strings.Join(tokensB, " ")
	if joinedA == joinedB {
		return 1.0
	}

	best := merchantSimilarity(a, b)
	if strings.HasPrefix(joinedB, joinedA+" ") || strings.HasPrefix(joinedA, joinedB+" ") {
		if 0.90 > best {
			best = 0.90
		}
	}

	shorter, longer := tokensA, tokensB
	if len(tokensB) < len(tokensA) {
		shorter, longer = tokensB, tokensA
	}

	matchedShorter := 0
	matchedChars := 0
	usedLonger := make([]bool, len(longer))
	for _, ts := range shorter {
		for idx, tl := range longer {
			if usedLonger[idx] {
				continue
			}
			if ts == tl || fuzzy.Similarity(ts, tl) >= 0.85 {
				usedLonger[idx] = true
				matchedShorter++
				matchedChars += len(ts)
				break
			}
		}
	}

	if matchedShorter == len(shorter) && matchedChars >= 4 {
		containment := 0.85 + 0.15*(float64(len(shorter))/float64(len(longer)))
		if containment > best {
			best = containment
		}
	}

	dice := (2.0 * float64(matchedShorter)) / float64(len(tokensA)+len(tokensB))
	if dice > best {
		best = dice
	}
	canonSim := fuzzy.Similarity(joinedA, joinedB)
	if canonSim > best {
		best = canonSim
	}

	return best
}

func merchantMatchScore(aRaw, aClean, bRaw, bClean string) float64 {
	candidatesA := make([]string, 0, 2)
	if s := strings.TrimSpace(aRaw); s != "" {
		candidatesA = append(candidatesA, s)
	}
	if s := strings.TrimSpace(aClean); s != "" && !strings.EqualFold(s, strings.TrimSpace(aRaw)) {
		candidatesA = append(candidatesA, s)
	}
	candidatesB := make([]string, 0, 2)
	if s := strings.TrimSpace(bRaw); s != "" {
		candidatesB = append(candidatesB, s)
	}
	if s := strings.TrimSpace(bClean); s != "" && !strings.EqualFold(s, strings.TrimSpace(bRaw)) {
		candidatesB = append(candidatesB, s)
	}

	best := 0.0
	for _, sa := range candidatesA {
		for _, sb := range candidatesB {
			if score := canonicalStringPairScore(sa, sb); score > best {
				best = score
			}
		}
	}
	return best
}

type scoredPair struct {
	score           float64
	tier            int
	daysDiff        float64
	transactionDate time.Time
	candidateID     uuid.UUID
	tipDelta        decimal.Decimal
}

func absDaysBetween(a, b time.Time) float64 {
	return math.Abs(a.Sub(b).Hours() / 24.0)
}

func scorePendingPostedPair(pending, posted TxRecord) (scoredPair, bool) {
	if pending.AccountID != posted.AccountID {
		return scoredPair{}, false
	}

	daysDiff := absDaysBetween(posted.TransactionDate, pending.TransactionDate)
	if daysDiff > 10.0 {
		return scoredPair{}, false
	}

	amtKind, delta, amtOK := evaluatePendingAmountMatch(pending.Amount, posted.Amount)
	if !amtOK {
		return scoredPair{}, false
	}

	mScore := merchantMatchScore(pending.MerchantRaw, pending.MerchantClean, posted.MerchantRaw, posted.MerchantClean)
	absPending := pending.Amount.Abs()
	pctDiff := delta.Abs().Div(absPending).InexactFloat64()

	switch {
	case amtKind == amountMatchExact && mScore >= 0.70:
		score := 100.0 + mScore*20.0 - daysDiff*1.5
		if posted.TransactionDate.Before(pending.TransactionDate.Add(-24 * time.Hour)) {
			score -= 2.0
		}
		return scoredPair{
			score:    score,
			tier:     1,
			daysDiff: daysDiff,
			tipDelta: decimal.Zero,
		}, true

	case amtKind == amountMatchTip && mScore >= 0.75 && daysDiff <= 7.0:
		score := 75.0 + mScore*20.0 - daysDiff*2.0 - pctDiff*10.0
		return scoredPair{
			score:    score,
			tier:     2,
			daysDiff: daysDiff,
			tipDelta: delta,
		}, true

	case amtKind == amountMatchDownward && mScore >= 0.75 && daysDiff <= 7.0:
		score := 70.0 + mScore*20.0 - daysDiff*2.0 - pctDiff*10.0
		return scoredPair{
			score:    score,
			tier:     3,
			daysDiff: daysDiff,
			tipDelta: delta,
		}, true

	case amtKind == amountMatchExact && daysDiff <= 5.0:
		score := 50.0 - daysDiff*2.0
		return scoredPair{
			score:    score,
			tier:     4,
			daysDiff: daysDiff,
			tipDelta: decimal.Zero,
		}, true
	}

	return scoredPair{}, false
}

func betterScoredPair(a, b scoredPair) bool {
	if math.Abs(a.score-b.score) > 1e-9 {
		return a.score > b.score
	}
	if math.Abs(a.daysDiff-b.daysDiff) > 1e-9 {
		return a.daysDiff < b.daysDiff
	}
	if !a.transactionDate.Equal(b.transactionDate) {
		return a.transactionDate.Before(b.transactionDate)
	}
	return a.candidateID.String() < b.candidateID.String()
}

func countPendingExactWindow(pool []TxRecord, ref TxRecord, maxDays float64) int {
	count := 0
	for _, item := range pool {
		if item.AccountID != ref.AccountID || !item.Amount.Equal(ref.Amount) {
			continue
		}
		if absDaysBetween(ref.TransactionDate, item.TransactionDate) <= maxDays {
			count++
		}
	}
	return count
}

func countPostedExactWindow(pool []TxRecord, ref TxRecord, maxDays float64, usedIDs map[uuid.UUID]bool) int {
	count := 0
	for _, item := range pool {
		if usedIDs != nil && usedIDs[item.ID] {
			continue
		}
		if item.AccountID != ref.AccountID || !item.Amount.Equal(ref.Amount) {
			continue
		}
		if absDaysBetween(item.TransactionDate, ref.TransactionDate) <= maxDays {
			count++
		}
	}
	return count
}

func countMerchantPendingWindow(pool []TxRecord, ref TxRecord, maxDays float64) int {
	count := 0
	for _, item := range pool {
		if item.AccountID != ref.AccountID {
			continue
		}
		if absDaysBetween(ref.TransactionDate, item.TransactionDate) > maxDays {
			continue
		}
		if merchantMatchScore(item.MerchantRaw, item.MerchantClean, ref.MerchantRaw, ref.MerchantClean) >= 0.75 {
			count++
		}
	}
	return count
}

func countMerchantPostedWindow(pool []TxRecord, ref TxRecord, maxDays float64, usedIDs map[uuid.UUID]bool) int {
	count := 0
	for _, item := range pool {
		if usedIDs != nil && usedIDs[item.ID] {
			continue
		}
		if item.AccountID != ref.AccountID {
			continue
		}
		if absDaysBetween(item.TransactionDate, ref.TransactionDate) > maxDays {
			continue
		}
		if merchantMatchScore(ref.MerchantRaw, ref.MerchantClean, item.MerchantRaw, item.MerchantClean) >= 0.75 {
			count++
		}
	}
	return count
}

// MatchPostedToPending matches an incoming posted transaction against a pool of pending authorizations.
func MatchPostedToPending(posted TxRecord, pendingPool []TxRecord) MatchCandidate {
	return MatchPostedToPendingWithBatch(posted, pendingPool, nil)
}

// MatchPostedToPendingExact matches an incoming posted transaction against active pending authorizations
// using exact amounts only (Tier 1 exact+merchant, or Tier 4 1-to-1 unambiguous exact amount).
// Non-exact tip/hold adjustments are deferred until a pending authorization actually disappears from the feed.
func MatchPostedToPendingExact(posted TxRecord, pendingPool []TxRecord, unmatchedPostedBatch []TxRecord) MatchCandidate {
	var bestTier1 *scoredPair
	var bestTier4 *scoredPair

	for _, pending := range pendingPool {
		sp, ok := scorePendingPostedPair(pending, posted)
		if !ok {
			continue
		}
		sp.transactionDate = pending.TransactionDate
		sp.candidateID = pending.ID

		if sp.tier == 1 {
			if bestTier1 == nil || betterScoredPair(sp, *bestTier1) {
				cp := sp
				bestTier1 = &cp
			}
			continue
		}

		if sp.tier == 4 {
			pendingCount := countPendingExactWindow(pendingPool, posted, 5.0)
			postedCount := 1
			if len(unmatchedPostedBatch) > 0 {
				postedCount = countPostedExactWindow(unmatchedPostedBatch, pending, 5.0, nil)
			}
			if pendingCount == 1 && postedCount == 1 {
				if bestTier4 == nil || betterScoredPair(sp, *bestTier4) {
					cp := sp
					bestTier4 = &cp
				}
			}
		}
	}

	chosen := bestTier1
	if chosen == nil {
		chosen = bestTier4
	}
	if chosen == nil {
		return MatchCandidate{IsMatched: false}
	}
	return MatchCandidate{
		ExistingID: chosen.candidateID,
		IsMatched:  true,
		TipDelta:   chosen.tipDelta,
	}
}

// MatchPostedToPendingWithBatch selects the highest-scoring pending candidate for an incoming
// posted transaction, using unmatchedPostedBatch to reject ambiguous fallback matches.
func MatchPostedToPendingWithBatch(posted TxRecord, pendingPool []TxRecord, unmatchedPostedBatch []TxRecord) MatchCandidate {
	var bestTier1to3 *scoredPair
	var bestTier4 *scoredPair

	for _, pending := range pendingPool {
		sp, ok := scorePendingPostedPair(pending, posted)
		if !ok {
			continue
		}
		sp.transactionDate = pending.TransactionDate
		sp.candidateID = pending.ID

		if sp.tier == 1 {
			if bestTier1to3 == nil || betterScoredPair(sp, *bestTier1to3) {
				cp := sp
				bestTier1to3 = &cp
			}
			continue
		}

		if sp.tier == 2 || sp.tier == 3 {
			pendingCount := countMerchantPendingWindow(pendingPool, posted, 7.0)
			postedCount := 1
			if len(unmatchedPostedBatch) > 0 {
				postedCount = countMerchantPostedWindow(unmatchedPostedBatch, pending, 7.0, nil)
			}
			if pendingCount == 1 && postedCount == 1 {
				if bestTier1to3 == nil || betterScoredPair(sp, *bestTier1to3) {
					cp := sp
					bestTier1to3 = &cp
				}
			}
			continue
		}

		// Tier 4 fallback: only valid when 1-to-1 unambiguous on account + exact amount within 5 days.
		pendingCount := countPendingExactWindow(pendingPool, posted, 5.0)
		postedCount := 1
		if len(unmatchedPostedBatch) > 0 {
			postedCount = countPostedExactWindow(unmatchedPostedBatch, pending, 5.0, nil)
		}
		if pendingCount == 1 && postedCount == 1 {
			if bestTier4 == nil || betterScoredPair(sp, *bestTier4) {
				cp := sp
				bestTier4 = &cp
			}
		}
	}

	chosen := bestTier1to3
	if chosen == nil {
		chosen = bestTier4
	}
	if chosen == nil {
		return MatchCandidate{IsMatched: false}
	}
	return MatchCandidate{
		ExistingID: chosen.candidateID,
		IsMatched:  true,
		TipDelta:   chosen.tipDelta,
	}
}

// MatchPendingToPending matches a re-issued pending authorization against an existing pending
// row that has gone missing from the feed or been flagged dropped.
//
// Banks sometimes drop a pending authorization and re-emit the same purchase under a new
// external_transaction_id a couple of days later. Without this match the re-issue would insert
// a second PENDING row, and when it settled in place the original would linger as a "Pending
// Dropped" duplicate. A re-issue is only adopted when it is unambiguous:
//
//   - Tier 1: same account, exact amount, strong merchant match (>= 0.70) within 5 days.
//   - Tier 4 fallback: same account, exact amount, and a 1-to-1 match against both the existing
//     pool and the incoming pending batch within 5 days (no merchant requirement, but never
//     when several rows compete).
func MatchPendingToPending(incoming TxRecord, missingPendingPool []TxRecord, incomingPendingBatch []TxRecord) MatchCandidate {
	var best *scoredPair

	for _, existing := range missingPendingPool {
		if existing.ID == incoming.ID {
			continue
		}
		if existing.AccountID != incoming.AccountID || !existing.Amount.Equal(incoming.Amount) {
			continue
		}
		daysDiff := absDaysBetween(incoming.TransactionDate, existing.TransactionDate)
		if daysDiff > 5.0 {
			continue
		}

		mScore := merchantMatchScore(existing.MerchantRaw, existing.MerchantClean, incoming.MerchantRaw, incoming.MerchantClean)
		if mScore >= 0.70 {
			sp := scoredPair{
				score:           100.0 + mScore*20.0 - daysDiff*1.5,
				tier:            1,
				daysDiff:        daysDiff,
				transactionDate: existing.TransactionDate,
				candidateID:     existing.ID,
			}
			if best == nil || betterScoredPair(sp, *best) {
				cp := sp
				best = &cp
			}
			continue
		}

		// Tier 4 fallback: exact amount only, accepted when unambiguous on both sides. The
		// incoming batch is expected to include `incoming` itself, so batchCount == 1 means no
		// other re-issue in this sync competes for the same row.
		poolCount := countPendingExactWindow(missingPendingPool, incoming, 5.0)
		batchCount := 1
		if len(incomingPendingBatch) > 0 {
			batchCount = countPostedExactWindow(incomingPendingBatch, existing, 5.0, nil)
		}
		if poolCount == 1 && batchCount == 1 {
			sp := scoredPair{
				score:           50.0 - daysDiff*2.0,
				tier:            4,
				daysDiff:        daysDiff,
				transactionDate: existing.TransactionDate,
				candidateID:     existing.ID,
			}
			if best == nil || betterScoredPair(sp, *best) {
				cp := sp
				best = &cp
			}
		}
	}

	if best == nil {
		return MatchCandidate{IsMatched: false}
	}
	return MatchCandidate{
		ExistingID: best.candidateID,
		IsMatched:  true,
		TipDelta:   decimal.Zero,
	}
}

// MatchPendingToPosted retroactively matches a missing DB pending transaction against existing DB posted rows.
func MatchPendingToPosted(
	pending TxRecord,
	postedPool []TxRecord,
	missingPendingPool []TxRecord,
	usedPostedIDs map[uuid.UUID]bool,
) MatchCandidate {
	var bestTier1to3 *scoredPair
	var bestTier4 *scoredPair

	for _, posted := range postedPool {
		if usedPostedIDs != nil && usedPostedIDs[posted.ID] {
			continue
		}
		sp, ok := scorePendingPostedPair(pending, posted)
		if !ok {
			continue
		}
		sp.transactionDate = posted.TransactionDate
		sp.candidateID = posted.ID

		if sp.tier == 1 {
			if bestTier1to3 == nil || betterScoredPair(sp, *bestTier1to3) {
				cp := sp
				bestTier1to3 = &cp
			}
			continue
		}

		if sp.tier == 2 || sp.tier == 3 {
			postedCount := countMerchantPostedWindow(postedPool, pending, 7.0, usedPostedIDs)
			pendingCount := 1
			if len(missingPendingPool) > 0 {
				pendingCount = countMerchantPendingWindow(missingPendingPool, pending, 7.0)
			}
			if postedCount == 1 && pendingCount == 1 {
				if bestTier1to3 == nil || betterScoredPair(sp, *bestTier1to3) {
					cp := sp
					bestTier1to3 = &cp
				}
			}
			continue
		}

		postedCount := countPostedExactWindow(postedPool, pending, 5.0, usedPostedIDs)
		pendingCount := 1
		if len(missingPendingPool) > 0 {
			pendingCount = countPendingExactWindow(missingPendingPool, posted, 5.0)
		}
		if postedCount == 1 && pendingCount == 1 {
			if bestTier4 == nil || betterScoredPair(sp, *bestTier4) {
				cp := sp
				bestTier4 = &cp
			}
		}
	}

	chosen := bestTier1to3
	if chosen == nil {
		chosen = bestTier4
	}
	if chosen == nil {
		return MatchCandidate{IsMatched: false}
	}
	return MatchCandidate{
		ExistingID: chosen.candidateID,
		IsMatched:  true,
		TipDelta:   chosen.tipDelta,
	}
}

// Feed migration: cutover-date filtering and cross-provider posted adoption.
//
// When a budget account is relinked from one bank feed provider to another (SimpleFIN <->
// Plaid), the two feeds report overlapping history with different external IDs: SimpleFIN
// stores raw IDs while Plaid prefixes them with "plaid:". These helpers let both sync
// activities skip history before an account's feed cutover date and adopt overlapping
// POSTED rows in place instead of inserting duplicates.

const plaidExternalIDPrefix = "plaid:"

// txProviderOfExternalID classifies an external transaction ID by its provider.
// Plaid IDs carry the "plaid:" prefix; any other non-empty ID is a SimpleFIN raw ID.
func txProviderOfExternalID(extID string) string {
	switch {
	case strings.HasPrefix(strings.TrimSpace(extID), plaidExternalIDPrefix):
		return "plaid"
	case strings.TrimSpace(extID) != "":
		return "simplefin"
	default:
		return ""
	}
}

// ShouldSkipBeforeCutover reports whether an incoming POSTED transaction falls strictly
// before the account's feed cutover date. A nil cutover date never skips. Dates compare
// on calendar day (UTC), so a transaction posted on the cutover date itself is kept.
func ShouldSkipBeforeCutover(txDate time.Time, cutover *time.Time) bool {
	if cutover == nil {
		return false
	}
	day := time.Date(txDate.UTC().Year(), txDate.UTC().Month(), txDate.UTC().Day(), 0, 0, 0, 0, time.UTC)
	cut := time.Date(cutover.UTC().Year(), cutover.UTC().Month(), cutover.UTC().Day(), 0, 0, 0, 0, time.UTC)
	return day.Before(cut)
}

// ComputeFeedCutoverDate resolves the effective feed cutover date for an account being
// (re)linked to a feed. An explicit override wins; otherwise the cutover is seven days
// before the latest persisted POSTED bank-feed date, which leaves a one-week overlap
// window for in-place adoption. A nil latestPosted (no history yet) yields nil.
func ComputeFeedCutoverDate(latestPosted *time.Time, override *time.Time) *time.Time {
	return account.ComputeFeedCutoverDate(latestPosted, override)
}

const (
	crossProviderAdoptionMaxDays  = 3.0
	crossProviderMerchantMinScore = 0.70
)

// MatchIncomingPostedCrossProvider matches an incoming POSTED transaction against existing
// POSTED rows persisted from a *different* provider, so a SimpleFIN/Plaid migration adopts
// the same real-world charge in place instead of inserting a duplicate.
//
// A candidate must be on the same account, carry the exact same amount, fall within +/-3
// days, match the merchant at >= 0.70 similarity, and belong to a provider different from
// the incoming row — two identical charges reported by the *same* provider are never
// collapsed here (same-provider duplicates are external-ID's job). The match is accepted
// only when unambiguous: exactly one candidate for this incoming row, and exactly one
// incoming row in the batch competing for that candidate. usedIDs guards against two
// incoming rows adopting the same existing row within one sync.
func MatchIncomingPostedCrossProvider(
	incoming TxRecord,
	existingPool []TxRecord,
	incomingBatch []TxRecord,
	usedIDs map[uuid.UUID]bool,
) MatchCandidate {
	incomingProvider := txProviderOfExternalID(incoming.ExternalID)
	if incomingProvider == "" {
		return MatchCandidate{IsMatched: false}
	}

	var matchID *uuid.UUID
	candidateCount := 0
	for _, existing := range existingPool {
		if usedIDs != nil && usedIDs[existing.ID] {
			continue
		}
		if existing.AccountID != incoming.AccountID {
			continue
		}
		if !existing.Amount.Equal(incoming.Amount) {
			continue
		}
		existingProvider := txProviderOfExternalID(existing.ExternalID)
		if existingProvider == "" || existingProvider == incomingProvider {
			continue
		}
		if absDaysBetween(incoming.TransactionDate, existing.TransactionDate) > crossProviderAdoptionMaxDays {
			continue
		}
		if merchantMatchScore(existing.MerchantRaw, existing.MerchantClean,
			incoming.MerchantRaw, incoming.MerchantClean) < crossProviderMerchantMinScore {
			continue
		}
		candidateCount++
		if matchID == nil {
			id := existing.ID
			matchID = &id
		}
	}
	if candidateCount != 1 || matchID == nil {
		return MatchCandidate{IsMatched: false}
	}

	// The candidate must also be uncontested by the rest of the incoming batch: if two
	// incoming rows would both adopt the same existing row, neither is safe to adopt.
	competing := 0
	for _, other := range incomingBatch {
		if other.ExternalID == incoming.ExternalID {
			continue
		}
		if other.AccountID != incoming.AccountID || !other.Amount.Equal(incoming.Amount) {
			continue
		}
		if absDaysBetween(other.TransactionDate, incoming.TransactionDate) > crossProviderAdoptionMaxDays {
			continue
		}
		if merchantMatchScore(incoming.MerchantRaw, incoming.MerchantClean,
			other.MerchantRaw, other.MerchantClean) < crossProviderMerchantMinScore {
			continue
		}
		competing++
		if competing > 1 {
			break
		}
	}
	if competing > 0 {
		return MatchCandidate{IsMatched: false}
	}

	return MatchCandidate{ExistingID: *matchID, IsMatched: true, TipDelta: decimal.Zero}
}

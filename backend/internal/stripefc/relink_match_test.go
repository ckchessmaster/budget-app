package stripefc

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func strPtr(s string) *string { return &s }

func candidate(fcaID, institution, displayName string, last4 *string, category, subcategory, status string, createdAt time.Time) relinkCandidate {
	return relinkCandidate{
		RowID:           uuid.New(),
		StripeAccountID: fcaID,
		InstitutionName: institution,
		DisplayName:     displayName,
		Last4:           last4,
		Category:        category,
		Subcategory:     subcategory,
		Status:          status,
		CreatedAt:       createdAt,
	}
}

func incoming(fcaID, institution, displayName string, last4 *string, category, subcategory string) AccountSnapshot {
	return AccountSnapshot{
		ID:              fcaID,
		InstitutionName: institution,
		DisplayName:     displayName,
		Last4:           last4,
		Category:        category,
		Subcategory:     subcategory,
	}
}

func TestMatchExistingStripeAccount_ExactIDIsNotTheMatchersJob(t *testing.T) {
	t.Parallel()
	// The matcher is only consulted for ids that are not already persisted; it
	// should still return the row when its fca id differs from the stored one.
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := candidate("fca_old", "Chase", "Chase Total Checking", strPtr("1111"), "cash", "checking", "disconnected", base)
	got := matchExistingStripeAccount(incoming("fca_new", "Chase", "Chase Total Checking", strPtr("1111"), "cash", "checking"), []relinkCandidate{c})
	if got != 0 {
		t.Fatalf("expected match on last4+category/subcategory, got index %d", got)
	}
}

func TestMatchExistingStripeAccount_DifferentLast4NeverCollides(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := candidate("fca_old", "Chase", "Chase Total Checking", strPtr("1111"), "cash", "checking", "disconnected", base)
	if got := matchExistingStripeAccount(incoming("fca_new", "Chase", "Chase Total Checking", strPtr("2222"), "cash", "checking"), []relinkCandidate{c}); got != -1 {
		t.Fatalf("distinct last4 must not match, got index %d", got)
	}
}

func TestMatchExistingStripeAccount_DisplayNameFallback(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// Same last4 and display name, but subcategory drifted (checking -> savings).
	c := candidate("fca_old", "Chase", "Chase Total Checking", strPtr("1111"), "cash", "savings", "disconnected", base)
	got := matchExistingStripeAccount(incoming("fca_new", "Chase", "Chase Total Checking", strPtr("1111"), "cash", "checking"), []relinkCandidate{c})
	if got != 0 {
		t.Fatalf("expected last4+display_name fallback match, got index %d", got)
	}
}

func TestMatchExistingStripeAccount_MissingLast4RequiresNameAndCategory(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := candidate("fca_old", "Chase", "Chase Total Checking", nil, "cash", "checking", "disconnected", base)

	if got := matchExistingStripeAccount(incoming("fca_new", "Chase", "Chase Total Checking", nil, "cash", "checking"), []relinkCandidate{c}); got != 0 {
		t.Fatalf("expected display_name+category match when last4 absent, got index %d", got)
	}
	if got := matchExistingStripeAccount(incoming("fca_new", "Chase", "Some Other Name", nil, "cash", "checking"), []relinkCandidate{c}); got != -1 {
		t.Fatalf("display_name mismatch must not match, got index %d", got)
	}
	if got := matchExistingStripeAccount(incoming("fca_new", "Chase", "Chase Total Checking", nil, "cash", "savings"), []relinkCandidate{c}); got != -1 {
		t.Fatalf("category mismatch without last4 must not match, got index %d", got)
	}
}

func TestMatchExistingStripeAccount_InstitutionMustMatch(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := candidate("fca_old", "Chase", "Chase Total Checking", strPtr("1111"), "cash", "checking", "disconnected", base)
	if got := matchExistingStripeAccount(incoming("fca_new", "Bank of America", "Chase Total Checking", strPtr("1111"), "cash", "checking"), []relinkCandidate{c}); got != -1 {
		t.Fatalf("different institution must not match, got index %d", got)
	}
}

func TestMatchExistingStripeAccount_PrefersDegradedStatus(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// Two identical candidates: an active one created first, a disconnected one later.
	active := candidate("fca_active", "Chase", "Chase Total Checking", strPtr("1111"), "cash", "checking", "active", base)
	// Note: the degraded row scores +10 inside the same tier, so it must win even
	// though the active row was created earlier.
	degraded := candidate("fca_disc", "Chase", "Chase Total Checking", strPtr("1111"), "cash", "checking", "disconnected", base.Add(time.Hour))
	got := matchExistingStripeAccount(incoming("fca_new", "Chase", "Chase Total Checking", strPtr("1111"), "cash", "checking"), []relinkCandidate{active, degraded})
	if got != 1 {
		t.Fatalf("expected degraded row to be preferred, got index %d", got)
	}
}

func TestMatchExistingStripeAccount_TieBreaksOnEarliestCreated(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	older := candidate("fca_older", "Chase", "Chase Total Checking", strPtr("1111"), "cash", "checking", "active", base)
	newer := candidate("fca_newer", "Chase", "Chase Total Checking", strPtr("1111"), "cash", "checking", "active", base.Add(time.Hour))
	got := matchExistingStripeAccount(incoming("fca_new", "Chase", "Chase Total Checking", strPtr("1111"), "cash", "checking"), []relinkCandidate{newer, older})
	if got != 1 {
		t.Fatalf("expected earliest-created row on tie, got index %d", got)
	}
}

func TestMatchExistingStripeAccount_MultiAccountBatch(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	checking := candidate("fca_chk", "Chase", "Chase Total Checking", strPtr("1111"), "cash", "checking", "disconnected", base)
	savings := candidate("fca_sav", "Chase", "Chase Premier Savings", strPtr("2222"), "cash", "savings", "disconnected", base.Add(time.Minute))
	cands := []relinkCandidate{checking, savings}

	if got := matchExistingStripeAccount(incoming("fca_new_chk", "Chase", "Chase Total Checking", strPtr("1111"), "cash", "checking"), cands); got != 0 {
		t.Fatalf("checking relink matched index %d, want 0", got)
	}
	if got := matchExistingStripeAccount(incoming("fca_new_sav", "Chase", "Chase Premier Savings", strPtr("2222"), "cash", "savings"), cands); got != 1 {
		t.Fatalf("savings relink matched index %d, want 1", got)
	}
	// A genuinely new account (unknown last4) must not steal either row.
	if got := matchExistingStripeAccount(incoming("fca_new_3rd", "Chase", "Chase Freedom Credit Card", strPtr("3333"), "credit", "credit_card"), cands); got != -1 {
		t.Fatalf("unrelated account matched index %d, want -1", got)
	}
}

package privacy

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestIsPrivacyBankDebit(t *testing.T) {
	positives := []string{
		"PRIVACY.COM*NETFLIX",
		"privacy.com* 12345",
		"PWP*GROCERY",
		"pwp*Amazon",
	}
	for _, s := range positives {
		if !IsPrivacyBankDebit(s) {
			t.Errorf("expected %q to match Privacy bank debit pattern", s)
		}
	}
	negatives := []string{
		"AMAZON.COM",
		"NETFLIX.COM",
		"CHECK #101",
		"VENMO PAYMENT",
	}
	for _, s := range negatives {
		if IsPrivacyBankDebit(s) {
			t.Errorf("expected %q NOT to match Privacy bank debit pattern", s)
		}
	}
}

func TestSelectUniquePrivacyMatches(t *testing.T) {
	base := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	bank1 := bankDebitCandidate{
		ID:              uuid.New(),
		AccountName:     "Checking",
		Amount:          decimal.NewFromFloat(-47.85),
		TransactionDate: base,
	}
	priv1 := privacyTxCandidate{
		ID:            uuid.New(),
		Amount:        decimal.NewFromFloat(47.85),
		EffectiveDate: base.AddDate(0, 0, -2),
		MerchantDesc:  "Trader Joes",
	}
	privTooOld := privacyTxCandidate{
		ID:            uuid.New(),
		Amount:        decimal.NewFromFloat(47.85),
		EffectiveDate: base.AddDate(0, 0, -5),
		MerchantDesc:  "Old",
	}

	pairs := selectUniquePrivacyMatches([]bankDebitCandidate{bank1}, []privacyTxCandidate{priv1, privTooOld})
	if len(pairs) != 1 || pairs[0].PrivacyTxID != priv1.ID {
		t.Fatalf("expected unique match to priv1, got %+v", pairs)
	}

	// Ambiguous duplicate same-amount candidates within window must NOT auto-link.
	privDup := privacyTxCandidate{
		ID:            uuid.New(),
		Amount:        decimal.NewFromFloat(47.85),
		EffectiveDate: base.AddDate(0, 0, -1),
		MerchantDesc:  "Other",
	}
	pairs = selectUniquePrivacyMatches([]bankDebitCandidate{bank1}, []privacyTxCandidate{priv1, privDup})
	if len(pairs) != 0 {
		t.Fatalf("expected ambiguous match to be skipped, got %+v", pairs)
	}
}

func TestComputeGuardrailAction(t *testing.T) {
	// Rounds $47.85 up to 4800 cents.
	patch, pausedByApp, changed := ComputeGuardrailAction(
		CardTypeMerchantLocked, CardStateOpen, 5000, false, true, true, 4785,
	)
	if !changed || patch.SpendLimit == nil || *patch.SpendLimit != 4800 || patch.State != nil || pausedByApp {
		t.Fatalf("unexpected round-up action: patch=%+v pausedByApp=%v changed=%v", patch, pausedByApp, changed)
	}

	// $0.01 rounds up to 100 cents rather than collapsing to 0.
	patch, _, changed = ComputeGuardrailAction(
		CardTypeMerchantLocked, CardStateOpen, 0, false, true, true, 1,
	)
	if !changed || patch.SpendLimit == nil || *patch.SpendLimit != 100 {
		t.Fatalf("unexpected sub-dollar round-up: patch=%+v changed=%v", patch, changed)
	}

	// Auto-pauses at <= 0 and sets paused_by_app = true, without touching spend_limit.
	patch, pausedByApp, changed = ComputeGuardrailAction(
		CardTypeMerchantLocked, CardStateOpen, 5000, false, true, true, 0,
	)
	if !changed || patch.SpendLimit != nil || patch.State == nil || *patch.State != CardStatePaused || !pausedByApp {
		t.Fatalf("unexpected pause action: patch=%+v pausedByApp=%v changed=%v", patch, pausedByApp, changed)
	}

	// Negative Remaining also skips spend_limit and pauses.
	patch, pausedByApp, changed = ComputeGuardrailAction(
		CardTypeMerchantLocked, CardStateOpen, 5000, false, true, true, -500,
	)
	if !changed || patch.SpendLimit != nil || patch.State == nil || *patch.State != CardStatePaused || !pausedByApp {
		t.Fatalf("unexpected negative-remaining pause: patch=%+v pausedByApp=%v changed=%v", patch, pausedByApp, changed)
	}

	// Depleted with auto-pause disabled: never sends 0, leaves the card untouched.
	if _, _, changed := ComputeGuardrailAction(
		CardTypeMerchantLocked, CardStateOpen, 5000, false, true, false, 0,
	); changed {
		t.Fatal("depleted card with auto-pause disabled must not be patched")
	}

	// Auto-resumes when paused_by_app = true and funded > 0.
	patch, pausedByApp, changed = ComputeGuardrailAction(
		CardTypeMerchantLocked, CardStatePaused, 2500, true, true, true, 2500,
	)
	if !changed || patch.State == nil || *patch.State != CardStateOpen || pausedByApp {
		t.Fatalf("unexpected resume action: patch=%+v pausedByApp=%v changed=%v", patch, pausedByApp, changed)
	}

	// Never overrides manual pause (paused_by_app = false).
	patch, pausedByApp, changed = ComputeGuardrailAction(
		CardTypeMerchantLocked, CardStatePaused, 2500, false, true, true, 2500,
	)
	if changed || patch.State != nil || pausedByApp {
		t.Fatalf("manual pause must never auto-resume: patch=%+v pausedByApp=%v changed=%v", patch, pausedByApp, changed)
	}

	// Skips CLOSED and SINGLE_USE cards.
	if _, _, ch := ComputeGuardrailAction(CardTypeMerchantLocked, CardStateClosed, 5000, false, true, true, 0); ch {
		t.Fatal("CLOSED card must be skipped")
	}
	if _, _, ch := ComputeGuardrailAction(CardTypeSingleUse, CardStateOpen, 5000, false, true, true, 0); ch {
		t.Fatal("SINGLE_USE card must be skipped")
	}
}

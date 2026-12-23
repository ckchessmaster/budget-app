package activities

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ckchessmaster/budget-app/backend/internal/privacy"
	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
)

func TestIsNonRetryablePrivacyErr(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"400 bad request", &privacy.APIError{StatusCode: 400, Message: "Spend limit must be an integer"}, true},
		{"404 not found", &privacy.APIError{StatusCode: 404, Message: "card not found"}, true},
		{"422 unprocessable", &privacy.APIError{StatusCode: 422, Message: "invalid"}, true},
		{"429 rate limited is retryable", &privacy.APIError{StatusCode: 429, Message: "slow down"}, false},
		{"500 server error is retryable", &privacy.APIError{StatusCode: 500, Message: "boom"}, false},
		{"503 unavailable is retryable", &privacy.APIError{StatusCode: 503, Message: "down"}, false},
		{"network error is retryable", errors.New("dial tcp: connection refused"), false},
		{"nil is retryable", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isNonRetryablePrivacyErr(tc.err); got != tc.want {
				t.Fatalf("isNonRetryablePrivacyErr(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// newGuardrailTestServer routes PATCH /v1/cards/{token} by token suffix:
// "400" -> HTTP 400, "500" -> HTTP 500, anything else -> success.
func newGuardrailTestServer(t *testing.T, attempted *[]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			http.NotFound(w, r)
			return
		}
		token := r.URL.Path[len("/v1/cards/"):]
		*attempted = append(*attempted, token)
		switch {
		case len(token) >= 3 && token[len(token)-3:] == "400":
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "Spend limit must be an integer"})
		case len(token) >= 3 && token[len(token)-3:] == "500":
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "upstream boom"})
		default:
			_ = json.NewEncoder(w).Encode(privacy.RemoteCard{
				Token:      token,
				State:      privacy.CardStateOpen,
				SpendLimit: 4800,
			})
		}
	}))
}

func guardrailTarget(token string, availableCents int64) cardTarget {
	return cardTarget{
		cardToken:          token,
		cardType:           privacy.CardTypeMerchantLocked,
		state:              privacy.CardStateOpen,
		limitCents:         0,
		spendLimitDuration: privacy.DurationMonthly,
		syncLimit:          true,
		autoPause:          true,
		availableCnt:       availableCents,
		categoryID:         uuid.New(),
	}
}

func TestApplyGuardrailTargetsIsolatesCardErrors(t *testing.T) {
	var attempted []string
	srv := newGuardrailTestServer(t, &attempted)
	defer srv.Close()

	a := &PrivacyActivities{Client: privacy.NewClient(srv.URL+"/v1", srv.Client())}
	targets := []cardTarget{
		guardrailTarget("card-400", 4785),
		guardrailTarget("card-ok", 4800),
	}

	persisted := map[string]bool{}
	persist := func(_ context.Context, tgt cardTarget, _ *privacy.RemoteCard, _ bool) error {
		persisted[tgt.cardToken] = true
		return nil
	}

	out, err := a.applyGuardrailTargets(context.Background(), uuid.New(), "key", targets, persist)
	if err == nil {
		t.Fatal("expected an error when a card update fails")
	}
	// The 400 on the first card must not stop the second card from syncing.
	if out.CardsUpdated != 1 {
		t.Fatalf("expected 1 card updated, got %d", out.CardsUpdated)
	}
	if !persisted["card-ok"] {
		t.Fatal("expected card-ok to be persisted after a successful update")
	}
	if persisted["card-400"] {
		t.Fatal("card-400 must not be persisted after a failed update")
	}
	if len(attempted) != 2 || attempted[0] != "card-400" || attempted[1] != "card-ok" {
		t.Fatalf("expected both cards attempted in order, got %v", attempted)
	}
	// All recorded errors are non-retryable (single 400): the aggregate must be a
	// non-retryable ApplicationError so Temporal does not retry it.
	appErr, ok := err.(*temporal.ApplicationError)
	if !ok {
		t.Fatalf("expected *temporal.ApplicationError, got %T: %v", err, err)
	}
	if !appErr.NonRetryable() {
		t.Fatal("expected non-retryable application error for 4xx-only failures")
	}
}

func TestApplyGuardrailTargetsMixedErrorsStayRetryable(t *testing.T) {
	var attempted []string
	srv := newGuardrailTestServer(t, &attempted)
	defer srv.Close()

	a := &PrivacyActivities{Client: privacy.NewClient(srv.URL+"/v1", srv.Client())}
	targets := []cardTarget{
		guardrailTarget("card-400", 4785),
		guardrailTarget("card-500", 4800),
	}

	out, err := a.applyGuardrailTargets(context.Background(), uuid.New(), "key", targets, nil)
	if err == nil {
		t.Fatal("expected an error when card updates fail")
	}
	if out.CardsUpdated != 0 {
		t.Fatalf("expected 0 cards updated, got %d", out.CardsUpdated)
	}
	if len(attempted) != 2 {
		t.Fatalf("expected both cards attempted, got %v", attempted)
	}
	// At least one retryable error (500): the top-level error must stay retryable,
	// mirroring the SDK's direct type-switch classification of activity failures.
	if _, ok := err.(*temporal.ApplicationError); ok {
		t.Fatalf("mixed 4xx/5xx failures must return a retryable joined error, got %T: %v", err, err)
	}
}

func TestApplyGuardrailTargetsNoChangesNoCalls(t *testing.T) {
	var attempted []string
	srv := newGuardrailTestServer(t, &attempted)
	defer srv.Close()

	a := &PrivacyActivities{Client: privacy.NewClient(srv.URL+"/v1", srv.Client())}
	// Limit already matches the rounded-up Remaining amount: nothing to patch.
	tgt := guardrailTarget("card-ok", 4800)
	tgt.limitCents = 4800
	targets := []cardTarget{tgt}

	out, err := a.applyGuardrailTargets(context.Background(), uuid.New(), "key", targets, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.CardsUpdated != 0 || len(attempted) != 0 {
		t.Fatalf("expected no updates and no API calls, got updated=%d attempted=%v", out.CardsUpdated, attempted)
	}
}

package stripefc

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stripe/stripe-go/v82"
)

func TestRefreshBalanceSendsSingularBalanceFeature(t *testing.T) {
	t.Parallel()

	const accountID = "fca_test_123"
	var gotMethod, gotPath string
	var gotForm url.Values

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path

		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read request body: %v", err)
		}
		gotForm, err = url.ParseQuery(string(body))
		if err != nil {
			t.Fatalf("parse form body: %v", err)
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":       accountID,
			"object":   "financial_connections.account",
			"category": "cash",
			"balance_refresh": map[string]any{
				"status": "succeeded",
			},
			"balance": map[string]any{
				"as_of":   1700000000,
				"type":    "cash",
				"current": map[string]int64{"usd": 12345},
			},
		})
	}))
	defer srv.Close()

	backend := stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{
		URL:        stripe.String(srv.URL),
		HTTPClient: srv.Client(),
	})
	client := &stripeClient{
		sdk: stripe.NewClient("sk_test_123", stripe.WithBackends(&stripe.Backends{
			API: backend,
		})),
	}

	res, err := client.RefreshBalance(context.Background(), accountID)
	if err != nil {
		t.Fatalf("RefreshBalance returned error: %v", err)
	}

	if gotMethod != http.MethodPost {
		t.Fatalf("method = %q, want %q", gotMethod, http.MethodPost)
	}
	wantPath := "/v1/financial_connections/accounts/" + accountID + "/refresh"
	if gotPath != wantPath {
		t.Fatalf("path = %q, want %q", gotPath, wantPath)
	}
	if gotFeature := gotForm.Get("features[0]"); gotFeature != "balance" {
		t.Fatalf("features[0] = %q, want %q (form=%v)", gotFeature, "balance", gotForm)
	}

	if res.Status != "succeeded" {
		t.Fatalf("Status = %q, want %q", res.Status, "succeeded")
	}
	if res.Snapshot == nil {
		t.Fatal("Snapshot = nil, want non-nil")
	}
	if !res.Snapshot.LedgerBalance.Equal(decimal.NewFromFloat(123.45)) {
		t.Fatalf("LedgerBalance = %s, want 123.45", res.Snapshot.LedgerBalance)
	}
	if res.Snapshot.Currency != "usd" {
		t.Fatalf("Currency = %q, want %q", res.Snapshot.Currency, "usd")
	}
	if !res.Snapshot.AsOf.Equal(time.Unix(1700000000, 0).UTC()) {
		t.Fatalf("AsOf = %v, want %v", res.Snapshot.AsOf, time.Unix(1700000000, 0).UTC())
	}
}

func TestRefreshBalancePendingStatusSkipsSnapshot(t *testing.T) {
	t.Parallel()

	const accountID = "fca_test_pending"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":       accountID,
			"object":   "financial_connections.account",
			"category": "cash",
			"balance_refresh": map[string]any{
				"status": "pending",
			},
			"balance": map[string]any{
				"as_of":   1700000000,
				"type":    "cash",
				"current": map[string]int64{"usd": 5000},
			},
		})
	}))
	defer srv.Close()

	backend := stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{
		URL:        stripe.String(srv.URL),
		HTTPClient: srv.Client(),
	})
	client := &stripeClient{
		sdk: stripe.NewClient("sk_test_123", stripe.WithBackends(&stripe.Backends{
			API: backend,
		})),
	}

	res, err := client.RefreshBalance(context.Background(), accountID)
	if err != nil {
		t.Fatalf("RefreshBalance returned error: %v", err)
	}
	if res.Status != "pending" {
		t.Fatalf("Status = %q, want %q", res.Status, "pending")
	}
	if res.Snapshot != nil {
		t.Fatalf("Snapshot = %+v, want nil when status is pending", res.Snapshot)
	}
}

package simplefin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSimpleFINClient(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/claim/abc":
			accessURL := "http://user123:secret456@" + server.Listener.Addr().String() + "/simplefin"
			_, _ = w.Write([]byte(accessURL))
		case r.Method == http.MethodGet && r.URL.Path == "/simplefin/accounts":
			user, pass, ok := r.BasicAuth()
			if !ok || user != "user123" || pass != "secret456" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if got := r.URL.Query().Get("pending"); got != "1" {
				http.Error(w, "missing pending=1 query parameter", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(DataResponse{
				Accounts: []AccountDTO{
					{
						ID:       "ext-acct-1",
						Name:     "Main Checking",
						Currency: "USD",
						Balance:  "1250.00",
						Transactions: []TransactionDTO{
							{
								ID:          "ext-tx-1",
								Posted:      1700000000,
								Amount:      "-42.50",
								Description: "Coffee Shop",
								Pending:     false,
							},
						},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/ratelimited/accounts":
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
		case r.Method == http.MethodGet && r.URL.Path == "/forbidden/accounts":
			http.Error(w, "token revoked", http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := NewClient(server.Client())
	ctx := context.Background()

	t.Run("claims setup token and fetches accounts and transactions", func(t *testing.T) {
		token := base64.StdEncoding.EncodeToString([]byte(server.URL + "/claim/abc"))
		accessURL, err := client.ClaimSetupToken(ctx, token)
		if err != nil {
			t.Fatalf("ClaimSetupToken failed: %v", err)
		}

		data, err := client.FetchData(ctx, accessURL, time.Now().AddDate(0, 0, -30))
		if err != nil {
			t.Fatalf("FetchData failed: %v", err)
		}
		if len(data.Accounts) != 1 || data.Accounts[0].Name != "Main Checking" {
			t.Fatalf("unexpected accounts: %+v", data.Accounts)
		}
		if len(data.Transactions) != 1 || data.Transactions[0].AccountID != "ext-acct-1" {
			t.Fatalf("unexpected transactions: %+v", data.Transactions)
		}
	})

	t.Run("returns RateLimitError on HTTP 429", func(t *testing.T) {
		accessURL := "http://u:p@" + server.Listener.Addr().String() + "/ratelimited"
		_, err := client.FetchData(ctx, accessURL, time.Time{})
		var rlErr *RateLimitError
		if !errors.As(err, &rlErr) {
			t.Fatalf("expected *RateLimitError, got %v", err)
		}
		if rlErr.RetryAfter != 120*time.Second {
			t.Fatalf("RetryAfter = %s, want 120s", rlErr.RetryAfter)
		}
	})

	t.Run("returns AuthError on HTTP 403", func(t *testing.T) {
		accessURL := "http://u:p@" + server.Listener.Addr().String() + "/forbidden"
		_, err := client.FetchData(ctx, accessURL, time.Time{})
		var authErr *AuthError
		if !errors.As(err, &authErr) {
			t.Fatalf("expected *AuthError, got %v", err)
		}
		if authErr.StatusCode != http.StatusForbidden {
			t.Fatalf("StatusCode = %d, want 403", authErr.StatusCode)
		}
	})

	t.Run("uses 90s default timeout when nil http.Client is provided", func(t *testing.T) {
		defaultClient := NewClient(nil).(*httpClient)
		if defaultClient.http == nil {
			t.Fatal("expected non-nil default http.Client")
		}
		if defaultClient.http.Timeout != 90*time.Second {
			t.Fatalf("Timeout = %s, want 90s", defaultClient.http.Timeout)
		}
	})
}

func TestSimpleFINClientProbe(t *testing.T) {
	largeDesc := strings.Repeat("A", maxProbeRawBodyBytes+1024)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "bridgeuser" || pass != "supersecretpass" {
			http.Error(w, "bad creds bridgeuser supersecretpass", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/ok/accounts":
			if r.URL.Query().Get("balances-only") == "1" {
				if r.URL.Query().Get("pending") != "" {
					http.Error(w, "unexpected pending param", http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"errors":["Connection to Regions needs attention"],"accounts":[{"id":"a1","name":"Regions Checking","currency":"USD","balance":"500.25","available-balance":"480.00","balance-date":1730000000,"org":{"name":"Regions Bank","domain":"regions.com"}}]}`))
				return
			}
			if r.URL.Query().Get("pending") != "1" || r.URL.Query().Get("start-date") == "" {
				http.Error(w, "missing full fetch params", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"errors":[],"accounts":[{"id":"a1","name":"Regions Checking","currency":"USD","balance":"500.25","balance-date":1730000000,"transactions":[{"id":"t1","posted":1729900000,"amount":"-12.34","description":"Lunch","pending":false},{"id":"t2","posted":0,"transacted_at":1730000100,"amount":"-5.00","description":"Pending Coffee","pending":true}]}]}`))
		case "/ratelimit/accounts":
			w.Header().Set("Retry-After", "90")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte("slow down"))
		case "/large/accounts":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(DataResponse{
				Accounts: []AccountDTO{
					{
						ID:       "a-large",
						Name:     "Big Feed",
						Currency: "USD",
						Balance:  "10.00",
						Transactions: []TransactionDTO{
							{ID: "tx-big", Posted: 1730000000, Amount: "-1.00", Description: largeDesc},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := NewClient(server.Client())
	ctx := context.Background()
	host := server.Listener.Addr().String()

	t.Run("balances-only probe strips credentials and decodes balance-date and errors", func(t *testing.T) {
		accessURL := "http://bridgeuser:supersecretpass@" + host + "/ok"
		res, err := client.Probe(ctx, accessURL, ProbeOptions{Mode: ProbeModeBalancesOnly})
		if err != nil {
			t.Fatalf("Probe failed: %v", err)
		}
		if res.HTTPStatus != http.StatusOK {
			t.Fatalf("HTTPStatus = %d, want 200", res.HTTPStatus)
		}
		if strings.Contains(res.RequestURL, "bridgeuser") || strings.Contains(res.RequestURL, "supersecretpass") {
			t.Fatalf("RequestURL leaked credentials: %s", res.RequestURL)
		}
		if !strings.Contains(res.RequestURL, "balances-only=1") {
			t.Fatalf("RequestURL = %s, want balances-only=1", res.RequestURL)
		}
		if res.Data == nil || len(res.Data.Accounts) != 1 {
			t.Fatalf("unexpected decoded data: %+v", res.Data)
		}
		acct := res.Data.Accounts[0]
		if acct.BalanceDate != 1730000000 || acct.AvailableBalance != "480.00" || acct.Org == nil || acct.Org.Name != "Regions Bank" {
			t.Fatalf("unexpected account fields: %+v", acct)
		}
		if len(res.Data.Errors) != 1 || res.Data.Errors[0] != "Connection to Regions needs attention" {
			t.Fatalf("unexpected errors: %+v", res.Data.Errors)
		}
	})

	t.Run("full probe sends start-date and pending=1", func(t *testing.T) {
		accessURL := "http://bridgeuser:supersecretpass@" + host + "/ok"
		since := time.Unix(1727000000, 0).UTC()
		res, err := client.Probe(ctx, accessURL, ProbeOptions{Mode: ProbeModeFull, StartDate: since})
		if err != nil {
			t.Fatalf("Probe failed: %v", err)
		}
		if res.HTTPStatus != http.StatusOK || res.Data == nil || len(res.Data.Transactions) != 2 {
			t.Fatalf("unexpected full probe result: status=%d data=%+v", res.HTTPStatus, res.Data)
		}
		if !strings.Contains(res.RequestURL, "pending=1") || !strings.Contains(res.RequestURL, "start-date=1727000000") {
			t.Fatalf("RequestURL = %s, want pending=1 and start-date", res.RequestURL)
		}
	})

	t.Run("non-2xx returns ProbeResponse with status, Retry-After, and redacted body", func(t *testing.T) {
		rlURL := "http://bridgeuser:supersecretpass@" + host + "/ratelimit"
		res, err := client.Probe(ctx, rlURL, ProbeOptions{Mode: ProbeModeBalancesOnly})
		if err != nil {
			t.Fatalf("Probe failed on 429: %v", err)
		}
		if res.HTTPStatus != http.StatusTooManyRequests || res.RetryAfterSecs != 90 {
			t.Fatalf("status=%d retryAfter=%d, want 429/90", res.HTTPStatus, res.RetryAfterSecs)
		}

		badURL := "http://wronguser:supersecretpass@" + host + "/ok"
		res, err = client.Probe(ctx, badURL, ProbeOptions{Mode: ProbeModeBalancesOnly})
		if err != nil {
			t.Fatalf("Probe failed on 403: %v", err)
		}
		if res.HTTPStatus != http.StatusForbidden {
			t.Fatalf("status=%d, want 403", res.HTTPStatus)
		}
		if strings.Contains(res.RawBody, "supersecretpass") {
			t.Fatalf("RawBody leaked password: %s", res.RawBody)
		}
	})

	t.Run("large response truncates RawBody while still decoding Data", func(t *testing.T) {
		largeURL := "http://bridgeuser:supersecretpass@" + host + "/large"
		res, err := client.Probe(ctx, largeURL, ProbeOptions{Mode: ProbeModeBalancesOnly})
		if err != nil {
			t.Fatalf("Probe failed: %v", err)
		}
		if !res.RawBodyTruncated || len(res.RawBody) != maxProbeRawBodyBytes {
			t.Fatalf("truncated=%v len=%d, want true/%d", res.RawBodyTruncated, len(res.RawBody), maxProbeRawBodyBytes)
		}
		if res.Data == nil || len(res.Data.Accounts) != 1 || len(res.Data.Transactions) != 1 {
			t.Fatalf("expected full Data decode despite raw truncation, got %+v", res.Data)
		}
	})
}


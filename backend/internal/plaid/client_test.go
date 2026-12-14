package plaid

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/shopspring/decimal"
)

func TestLoadConfigFromEnv(t *testing.T) {
	t.Run("disabled cleanly when unset", func(t *testing.T) {
		t.Setenv("PLAID_CLIENT_ID", "")
		t.Setenv("PLAID_SECRET", "")
		t.Setenv("PLAID_ENV", "")
		t.Setenv("PLAID_WEBHOOK_URL", "")
		cfg, err := LoadConfigFromEnv("http://localhost:5173")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.Enabled {
			t.Fatal("expected Enabled=false")
		}
	})

	t.Run("partial config returns error", func(t *testing.T) {
		t.Setenv("PLAID_CLIENT_ID", "cid")
		t.Setenv("PLAID_SECRET", "")
		_, err := LoadConfigFromEnv("http://localhost:5173")
		if !errors.Is(err, ErrPartialConfig) {
			t.Fatalf("expected ErrPartialConfig, got %v", err)
		}
	})

	t.Run("omits webhook on http localhost and derives https webhook", func(t *testing.T) {
		t.Setenv("PLAID_CLIENT_ID", "cid")
		t.Setenv("PLAID_SECRET", "sec")
		t.Setenv("PLAID_ENV", "sandbox")
		t.Setenv("PLAID_WEBHOOK_URL", "")

		localCfg, err := LoadConfigFromEnv("http://localhost:5173")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !localCfg.Enabled || localCfg.WebhookURL != "" || localCfg.BaseURL != "https://sandbox.plaid.com" {
			t.Fatalf("unexpected localCfg: %+v", localCfg)
		}

		prodCfg, err := LoadConfigFromEnv("https://budget.example.com/")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if prodCfg.WebhookURL != "https://budget.example.com/api/v1/plaid/webhook" {
			t.Fatalf("unexpected prodCfg.WebhookURL = %q", prodCfg.WebhookURL)
		}
	})
}

func TestPlaidSignAndTypeMapping(t *testing.T) {
	if got := LedgerAmountFromPlaid(25.50); !got.Equal(decimal.RequireFromString("-25.50")) {
		t.Fatalf("expected -25.50 for Plaid outflow, got %s", got)
	}
	if got := LedgerAmountFromPlaid(-100.00); !got.Equal(decimal.RequireFromString("100.00")) {
		t.Fatalf("expected +100.00 for Plaid inflow, got %s", got)
	}
	if got := LedgerBalanceFromPlaid(account.CreditCard, 645.20); !got.Equal(decimal.RequireFromString("-645.20")) {
		t.Fatalf("expected -645.20 for credit card debt, got %s", got)
	}
	if got := LedgerBalanceFromPlaid(account.Checking, 1200.00); !got.Equal(decimal.RequireFromString("1200.00")) {
		t.Fatalf("expected 1200.00 for checking, got %s", got)
	}
	if got := MapPlaidAccountType("depository", "checking"); got != account.Checking {
		t.Fatalf("got %s, want checking", got)
	}
	if got := MapPlaidAccountType("depository", "savings"); got != account.Savings {
		t.Fatalf("got %s, want savings", got)
	}
	if got := MapPlaidAccountType("credit", "credit card"); got != account.CreditCard {
		t.Fatalf("got %s, want credit_card", got)
	}
}

func TestHTTPClient_CreateLinkTokenAndErrorParsing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Plaid-Version") != PlaidAPIVersion {
			t.Fatalf("missing Plaid-Version header: %q", r.Header.Get("Plaid-Version"))
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		switch r.URL.Path {
		case "/link/token/create":
			if body["enable_multi_item_link"] != false {
				t.Fatalf("expected enable_multi_item_link=false, got %v", body["enable_multi_item_link"])
			}
			_ = json.NewEncoder(w).Encode(CreateLinkTokenResponse{
				LinkToken:  "link-sandbox-123",
				Expiration: "2026-12-01T00:00:00Z",
			})
		case "/transactions/sync":
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(APIError{
				ErrorType:    "ITEM_ERROR",
				ErrorCode:    "ITEM_LOGIN_REQUIRED",
				ErrorMessage: "the login details of this item have changed",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewClient(Config{
		ClientID: "cid",
		Secret:   "sec",
		Env:      "sandbox",
		BaseURL:  srv.URL,
		Enabled:  true,
	}, srv.Client())

	res, err := client.CreateLinkToken(context.Background(), CreateLinkTokenRequest{
		ClientName:   "Kingdon Finance",
		Language:     "en",
		CountryCodes: []string{"US"},
		User:         LinkTokenUser{ClientUserID: "ws-1"},
		Products:     []string{"transactions"},
	})
	if err != nil {
		t.Fatalf("CreateLinkToken failed: %v", err)
	}
	if res.LinkToken != "link-sandbox-123" {
		t.Fatalf("unexpected link token: %s", res.LinkToken)
	}

	_, err = client.TransactionsSync(context.Background(), "access-sandbox-1", "")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || !apiErr.IsItemLoginRequired() {
		t.Fatalf("expected ITEM_LOGIN_REQUIRED APIError, got %v", err)
	}
}

type fakeKeyClient struct {
	Client
	jwk   WebhookJWK
	calls int
}

func (f *fakeKeyClient) GetWebhookVerificationKey(_ context.Context, _ string) (*WebhookVerificationKeyResponse, error) {
	f.calls++
	return &WebhookVerificationKeyResponse{Key: f.jwk}, nil
}

func signPlaidWebhookJWT(t *testing.T, priv *ecdsa.PrivateKey, kid string, iat int64, body []byte) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": kid, "typ": "JWT"})
	sum := sha256.Sum256(body)
	claimsJSON, _ := json.Marshal(map[string]any{
		"iat":                 iat,
		"request_body_sha256": hex.EncodeToString(sum[:]),
	})
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, priv, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	sig := make([]byte, 64)
	rBytes := r.Bytes()
	sBytes := s.Bytes()
	copy(sig[32-len(rBytes):32], rBytes)
	copy(sig[64-len(sBytes):64], sBytes)
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestWebhookVerifier(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	xBytes := make([]byte, 32)
	yBytes := make([]byte, 32)
	priv.X.FillBytes(xBytes)
	priv.Y.FillBytes(yBytes)

	kc := &fakeKeyClient{
		jwk: WebhookJWK{
			Alg: "ES256",
			Crv: "P-256",
			Kid: "kid-1",
			Kty: "EC",
			Use: "sig",
			X:   base64.RawURLEncoding.EncodeToString(xBytes),
			Y:   base64.RawURLEncoding.EncodeToString(yBytes),
		},
	}

	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	verifier := NewWebhookVerifier(kc)
	verifier.now = func() time.Time { return now }

	body := []byte(`{"webhook_type":"TRANSACTIONS","webhook_code":"SYNC_UPDATES_AVAILABLE","item_id":"item-1"}`)
	validJWT := signPlaidWebhookJWT(t, priv, "kid-1", now.Add(-1*time.Minute).Unix(), body)

	if err := verifier.Verify(context.Background(), validJWT, body); err != nil {
		t.Fatalf("expected valid webhook verification, got %v", err)
	}
	// Second verify uses cached key.
	if err := verifier.Verify(context.Background(), validJWT, body); err != nil {
		t.Fatalf("expected cached verification to succeed, got %v", err)
	}
	if kc.calls != 1 {
		t.Fatalf("expected 1 key fetch due to cache, got %d", kc.calls)
	}

	// Tampered body fails.
	if err := verifier.Verify(context.Background(), validJWT, []byte(`{"item_id":"evil"}`)); !errors.Is(err, ErrBodyHashMismatch) {
		t.Fatalf("expected ErrBodyHashMismatch, got %v", err)
	}

	// Expired iat fails.
	oldJWT := signPlaidWebhookJWT(t, priv, "kid-1", now.Add(-10*time.Minute).Unix(), body)
	if err := verifier.Verify(context.Background(), oldJWT, body); !errors.Is(err, ErrExpiredWebhookToken) {
		t.Fatalf("expected ErrExpiredWebhookToken, got %v", err)
	}
}

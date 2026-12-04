package simplefin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ckchessmaster/budget-app/backend/pkg/crypto"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func seedConnection(t *testing.T, pool *pgxpool.Pool, wsID uuid.UUID) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO simplefin_connections (workspace_id, encrypted_claim_token, encrypted_access_url,
		                                   last_synced_at, last_sync_status)
		VALUES ($1, 'sealed-placeholder', 'sealed-placeholder', NOW() - interval '2 hours', 'OK')
	`, wsID); err != nil {
		t.Fatalf("failed to seed connection: %v", err)
	}
}

func seedAccountWithTransactions(t *testing.T, pool *pgxpool.Pool, wsID uuid.UUID, name, externalID string, txs ...string) uuid.UUID {
	t.Helper()
	acctID := uuid.New()
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO accounts (id, workspace_id, external_account_id, name, type, current_balance)
		VALUES ($1, $2, $3, $4, 'checking', 0)
	`, acctID, wsID, externalID, name); err != nil {
		t.Fatalf("failed to seed account %q: %v", name, err)
	}
	for _, tx := range txs {
		if _, err := pool.Exec(context.Background(), `
			INSERT INTO transactions (workspace_id, account_id, amount, merchant_raw, transaction_date, status)
			VALUES ($1, $2, -1.00, $3, `+tx+`, 'POSTED')
		`, wsID, acctID, "seed "+name); err != nil {
			t.Fatalf("failed to seed transaction for %q: %v", name, err)
		}
	}
	return acctID
}

func TestDiagnosticsReportsFeedFreshness(t *testing.T) {
	pool := openHandlerTestDB(t)
	vault, err := crypto.NewAESGCMVault(make([]byte, crypto.AES256KeySize))
	if err != nil {
		t.Fatalf("failed to build vault: %v", err)
	}
	h := NewHandler(pool, vault, nil)

	reqCtx, wsID, _ := newClaimRequestContext(t, pool)
	seedConnection(t, pool, wsID)

	// The classic frozen-feed shape: sync reports OK, but the newest persisted
	// transaction is 45 days old.
	seedAccountWithTransactions(t, pool, wsID, "Stale Checking", "ext-stale",
		"CURRENT_DATE - 45", "CURRENT_DATE - 60")
	// A fresh account contributes recent activity, including a pending row.
	freshID := seedAccountWithTransactions(t, pool, wsID, "Fresh Savings", "ext-fresh",
		"CURRENT_DATE - 1")
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO transactions (workspace_id, account_id, amount, merchant_raw, transaction_date, status)
		VALUES ($1, $2, -3.50, 'NEW HOLD', CURRENT_DATE, 'PENDING')
	`, wsID, freshID); err != nil {
		t.Fatalf("failed to seed pending transaction: %v", err)
	}
	// An unlinked account must not appear anywhere in the diagnostics.
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO accounts (id, workspace_id, name, type)
		VALUES ($1, $2, 'Manual Cash', 'cash')
	`, uuid.New(), wsID); err != nil {
		t.Fatalf("failed to seed unlinked account: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bank/simplefin/diagnostics", nil)
	h.Diagnostics(rec, req.WithContext(reqCtx))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	var resp SimpleFINDiagnosticsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode body: %v", err)
	}
	if !resp.Connected {
		t.Fatalf("connected = false, want true")
	}
	if resp.PendingClaim {
		t.Fatalf("pending_claim = true, want false")
	}
	if resp.LastSyncedAt == nil || resp.LastSyncStatus != "OK" {
		t.Fatalf("sync status = %v / %v, want a timestamp and OK", resp.LastSyncedAt, resp.LastSyncStatus)
	}
	if resp.Feed.LinkedAccounts != 2 {
		t.Fatalf("linked_accounts = %d, want 2 (unlinked accounts excluded)", resp.Feed.LinkedAccounts)
	}
	if resp.Feed.NewestTransactionDate == nil {
		t.Fatalf("newest_transaction_date = nil, want today")
	}
	if resp.Feed.TransactionsLast7Days != 2 {
		t.Fatalf("transactions_last_7_days = %d, want 2", resp.Feed.TransactionsLast7Days)
	}
	if resp.Feed.PendingTransactions != 1 {
		t.Fatalf("pending_transactions = %d, want 1", resp.Feed.PendingTransactions)
	}
	if resp.Feed.NoNewTransactions30Days {
		t.Fatalf("no_new_transactions_in_30_days = true, want false (one account is active)")
	}
	if len(resp.Accounts) != 2 {
		t.Fatalf("accounts = %d, want 2", len(resp.Accounts))
	}
	for _, acct := range resp.Accounts {
		switch acct.Name {
		case "Stale Checking":
			if acct.LatestTransactionDate == nil {
				t.Fatalf("stale account has no latest_transaction_date")
			}
			if acct.TransactionsLast30Days != 0 {
				t.Fatalf("stale account last-30d count = %d, want 0", acct.TransactionsLast30Days)
			}
		case "Fresh Savings":
			if acct.LatestTransactionDate == nil {
				t.Fatalf("fresh account has no latest_transaction_date")
			}
			if acct.TransactionsLast30Days != 2 {
				t.Fatalf("fresh account last-30d count = %d, want 2", acct.TransactionsLast30Days)
			}
		default:
			t.Fatalf("unexpected account %q in diagnostics", acct.Name)
		}
	}
}

func TestDiagnosticsWithoutConnectionReportsDisconnected(t *testing.T) {
	pool := openHandlerTestDB(t)
	vault, err := crypto.NewAESGCMVault(make([]byte, crypto.AES256KeySize))
	if err != nil {
		t.Fatalf("failed to build vault: %v", err)
	}
	h := NewHandler(pool, vault, nil)

	reqCtx, _, _ := newClaimRequestContext(t, pool)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bank/simplefin/diagnostics", nil)
	h.Diagnostics(rec, req.WithContext(reqCtx))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	var resp SimpleFINDiagnosticsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode body: %v", err)
	}
	if resp.Connected {
		t.Fatalf("connected = true for a workspace with no connection row")
	}
	if resp.LastSyncStatus != "NOT_CONFIGURED" {
		t.Fatalf("last_sync_status = %q, want NOT_CONFIGURED", resp.LastSyncStatus)
	}
	if resp.Feed.LinkedAccounts != 0 || resp.Feed.NoNewTransactions30Days {
		t.Fatalf("feed = %+v, want zeroed defaults", resp.Feed)
	}
}

func TestDiagnosticsFlagsWhollyFrozenFeed(t *testing.T) {
	pool := openHandlerTestDB(t)
	vault, err := crypto.NewAESGCMVault(make([]byte, crypto.AES256KeySize))
	if err != nil {
		t.Fatalf("failed to build vault: %v", err)
	}
	h := NewHandler(pool, vault, nil)

	reqCtx, wsID, _ := newClaimRequestContext(t, pool)
	seedConnection(t, pool, wsID)
	seedAccountWithTransactions(t, pool, wsID, "Frozen Checking", "ext-frozen", "CURRENT_DATE - 45")

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bank/simplefin/diagnostics", nil)
	h.Diagnostics(rec, req.WithContext(reqCtx))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	var resp SimpleFINDiagnosticsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode body: %v", err)
	}
	if !resp.Feed.NoNewTransactions30Days {
		t.Fatalf("no_new_transactions_in_30_days = false, want true (every account is quiet)")
	}
	if resp.Feed.LinkedAccounts != 1 {
		t.Fatalf("linked_accounts = %d, want 1", resp.Feed.LinkedAccounts)
	}
}

func TestProbeDiagnosticsValidationAndWorkflowStart(t *testing.T) {
	pool := openHandlerTestDB(t)
	vault, err := crypto.NewAESGCMVault(make([]byte, crypto.AES256KeySize))
	if err != nil {
		t.Fatalf("failed to build vault: %v", err)
	}

	t.Run("returns 404 when SimpleFIN is not connected", func(t *testing.T) {
		starter := &recordingClaim{runID: "simplefin-probe-1"}
		h := NewHandler(pool, vault, starter)
		reqCtx, _, _ := newClaimRequestContext(t, pool)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bank/simplefin/diagnostics/probe", strings.NewReader(`{"mode":"balances_only"}`))
		h.ProbeDiagnostics(rec, req.WithContext(reqCtx))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body = %s", rec.Code, rec.Body.String())
		}
		if starter.called {
			t.Fatalf("probe workflow should not start without a stored connection")
		}
	})

	t.Run("rejects invalid mode and lookback_days", func(t *testing.T) {
		starter := &recordingClaim{runID: "simplefin-probe-2"}
		h := NewHandler(pool, vault, starter)
		reqCtx, wsID, _ := newClaimRequestContext(t, pool)
		seedConnection(t, pool, wsID)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bank/simplefin/diagnostics/probe", strings.NewReader(`{"mode":"bogus"}`))
		h.ProbeDiagnostics(rec, req.WithContext(reqCtx))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid mode status = %d, want 400", rec.Code)
		}

		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/api/v1/bank/simplefin/diagnostics/probe", strings.NewReader(`{"mode":"full","lookback_days":120}`))
		h.ProbeDiagnostics(rec, req.WithContext(reqCtx))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid lookback status = %d, want 400", rec.Code)
		}
	})

	t.Run("starts probe workflow with 202 Accepted", func(t *testing.T) {
		starter := &recordingClaim{runID: "simplefin-probe-run-3"}
		h := NewHandler(pool, vault, starter)
		reqCtx, wsID, userID := newClaimRequestContext(t, pool)
		seedConnection(t, pool, wsID)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bank/simplefin/diagnostics/probe", strings.NewReader(`{"mode":"full","lookback_days":60}`))
		h.ProbeDiagnostics(rec, req.WithContext(reqCtx))
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d, want 202; body = %s", rec.Code, rec.Body.String())
		}
		if !starter.called || starter.scope.WorkspaceID != wsID || starter.scope.UserID != userID {
			t.Fatalf("unexpected starter scope: called=%v scope=%+v", starter.called, starter.scope)
		}
		if starter.probeOpts.Mode != ProbeModeFull || starter.probeOpts.LookbackDays != 60 {
			t.Fatalf("unexpected probe opts: %+v", starter.probeOpts)
		}
	})
}


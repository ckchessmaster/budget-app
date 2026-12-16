package simplefin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/crypto"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

type recordingClaim struct {
	calls     int
	scope     temporalinternal.SyncScope
	probeOpts ProbeOptions
	runID     string
	err       error
	called    bool
}

func (r *recordingClaim) Start(_ context.Context, scope temporalinternal.SyncScope) (string, error) {
	r.calls++
	r.scope = scope
	r.called = true
	if r.err != nil {
		return "", r.err
	}
	return r.runID, nil
}

func (r *recordingClaim) Discover(_ context.Context, scope temporalinternal.SyncScope) (string, error) {
	return r.Start(context.Background(), scope)
}

func (r *recordingClaim) Probe(_ context.Context, scope temporalinternal.SyncScope, opts ProbeOptions) (string, error) {
	r.probeOpts = opts
	return r.Start(context.Background(), scope)
}

func openHandlerTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminURL := os.Getenv("DATABASE_URL")
	if adminURL == "" {
		adminURL = "postgres://postgres:postgres@localhost:5432/budgetdb?sslmode=disable"
	}
	pool, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		t.Skipf("skipping handler test (pool error): %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Skipf("skipping handler test (postgres unreachable): %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func newClaimRequestContext(t *testing.T, pool *pgxpool.Pool) (context.Context, uuid.UUID, uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	wsID, userID := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, "INSERT INTO workspaces (id, name) VALUES ($1, 'Claim Handler WS')", wsID); err != nil {
		t.Fatalf("failed to create workspace: %v", err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')", wsID, userID); err != nil {
		t.Fatalf("failed to create member: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM simplefin_connections WHERE workspace_id = $1", wsID)
		// Deleting the workspace only nulls plaid_items.workspace_id; drop the row so the
		// globally unique plaid_item_id does not collide on the next run.
		_, _ = pool.Exec(context.Background(), "DELETE FROM plaid_items WHERE plaid_item_id = 'plaid-item-switch'")
		_, _ = pool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
	})
	return context.WithValue(ctx, middleware.UserIDKey, userID), wsID, userID
}

func claimRequest(ctx context.Context, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bank/simplefin/claim", strings.NewReader(body))
	return req.WithContext(ctx)
}

// TestHandlerHoldsNoBankClient pins the structural half of the ticket: the claim request
// path must not dial a bank at all. A field check catches a reintroduced client even in
// code paths a request test would never reach.
func TestHandlerHoldsNoBankClient(t *testing.T) {
	typ := reflect.TypeOf(Handler{})
	clientType := reflect.TypeOf((*Client)(nil)).Elem()
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if field.Type.AssignableTo(clientType) || field.Type == clientType {
			t.Fatalf("Handler field %s is a simplefin.Client; the request path must not make outbound calls", field.Name)
		}
	}
}

func TestClaimTokenStagesTheTokenAndStartsAWorkflow(t *testing.T) {
	pool := openHandlerTestDB(t)
	vault, err := crypto.NewAESGCMVault(make([]byte, crypto.AES256KeySize))
	if err != nil {
		t.Fatalf("failed to build vault: %v", err)
	}

	claim := &recordingClaim{runID: "simplefin-claim-run-1"}
	h := NewHandler(pool, vault, claim)

	reqCtx, wsID, userID := newClaimRequestContext(t, pool)
	const setupToken = "a-real-looking-base64-setup-token"

	rec := httptest.NewRecorder()
	h.ClaimToken(rec, claimRequest(reqCtx, `{"setup_token":"`+setupToken+`"}`))

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body = %s", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode body: %v", err)
	}
	if body["workflow_id"] != "simplefin-claim-run-1" || body["status"] != "accepted" {
		t.Fatalf("body = %v, want the workflow id and accepted", body)
	}
	if !claim.called || claim.scope.WorkspaceID != wsID || claim.scope.UserID != userID {
		t.Fatalf("workflow starter got %v", claim.scope)
	}

	var pending, access string
	if err := pool.QueryRow(context.Background(), `
		SELECT COALESCE(pending_claim_token, ''), COALESCE(encrypted_access_url, '')
		FROM simplefin_connections WHERE workspace_id = $1
	`, wsID).Scan(&pending, &access); err != nil {
		t.Fatalf("failed to read staged connection: %v", err)
	}
	if pending == "" {
		t.Fatalf("the setup token was never staged")
	}
	if pending == setupToken {
		t.Fatalf("the setup token was stored in plaintext")
	}
	opened, err := vault.Decrypt(pending)
	if err != nil || opened != setupToken {
		t.Fatalf("staged token did not round-trip through the vault: %v", err)
	}
	// Staging must not disturb an existing connection: a failed claim should cost the
	// user nothing.
	if access != "" {
		t.Fatalf("staging wrote an access URL; that is the worker's job")
	}
}

func TestClaimTokenRejectsMissingTokenBeforeTouchingAnything(t *testing.T) {
	pool := openHandlerTestDB(t)
	vault, err := crypto.NewAESGCMVault(make([]byte, crypto.AES256KeySize))
	if err != nil {
		t.Fatalf("failed to build vault: %v", err)
	}
	claim := &recordingClaim{}
	h := NewHandler(pool, vault, claim)

	reqCtx, _, _ := newClaimRequestContext(t, pool)
	rec := httptest.NewRecorder()
	h.ClaimToken(rec, claimRequest(reqCtx, `{}`))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if claim.called {
		t.Fatalf("an empty request must not start a workflow")
	}
}

func TestClaimTokenReportsUnavailableTemporal(t *testing.T) {
	pool := openHandlerTestDB(t)
	vault, err := crypto.NewAESGCMVault(make([]byte, crypto.AES256KeySize))
	if err != nil {
		t.Fatalf("failed to build vault: %v", err)
	}
	h := NewHandler(pool, vault, nil)

	reqCtx, _, _ := newClaimRequestContext(t, pool)
	rec := httptest.NewRecorder()
	h.ClaimToken(rec, claimRequest(reqCtx, `{"setup_token":"abc"}`))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestLinkAccountsBidirectionalSwitchAndCutover(t *testing.T) {
	pool := openHandlerTestDB(t)
	vault, err := crypto.NewAESGCMVault(make([]byte, crypto.AES256KeySize))
	if err != nil {
		t.Fatalf("failed to build vault: %v", err)
	}
	h := NewHandler(pool, vault, nil)
	reqCtx, wsID, userID := newClaimRequestContext(t, pool)
	ctx := context.Background()

	// Seed an account currently linked to Plaid with posted BANK_FEED history up to 2026-11-20.
	acctID := uuid.New()
	itemID := uuid.New()
	if _, err := pool.Exec(ctx, `
		INSERT INTO accounts (id, workspace_id, name, type, current_balance, is_on_budget)
		VALUES ($1, $2, 'Regions Checking', 'checking', 500.00, TRUE)
	`, acctID, wsID); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO plaid_items (id, workspace_id, connected_by_user_id, plaid_item_id, access_token_encrypted, institution_id, institution_name, status)
		VALUES ($1, $2, $3, 'plaid-item-switch', 'enc', 'ins_1', 'Regions', 'active')
	`, itemID, wsID, userID); err != nil {
		t.Fatalf("seed plaid item: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO plaid_accounts (workspace_id, plaid_item_id, plaid_account_id, budget_account_id, name, account_type, account_subtype)
		VALUES ($1, $2, 'plaid-acct-switch', $3, 'Regions Checking', 'depository', 'checking')
	`, wsID, itemID, acctID); err != nil {
		t.Fatalf("seed plaid account: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO transactions (workspace_id, account_id, external_transaction_id, origin, status, amount, merchant_raw, transaction_date, is_cleared)
		VALUES ($1, $2, 'plaid:t1', 'BANK_FEED', 'POSTED', -20.00, 'Store', '2026-11-20', TRUE)
	`, wsID, acctID); err != nil {
		t.Fatalf("seed posted tx: %v", err)
	}

	// Without replace_existing_feed -> 409 Conflict.
	body := `{"accounts":[{"external_account_id":"sf-regions-1","budget_account_id":"` + acctID.String() + `","name":"Regions Checking","type":"checking"}]}`
	rec1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/bank/simplefin/link", strings.NewReader(body)).WithContext(reqCtx)
	h.LinkAccounts(rec1, req1)
	if rec1.Code != http.StatusConflict {
		t.Fatalf("expected 409 without replace_existing_feed, got %d: %s", rec1.Code, rec1.Body.String())
	}

	// With replace_existing_feed: true -> switches to SimpleFIN, unlinks Plaid, sets feed_cutover_date = 2026-11-13.
	bodyReplace := `{"accounts":[{"external_account_id":"sf-regions-1","budget_account_id":"` + acctID.String() + `","replace_existing_feed":true,"name":"Regions Checking","type":"checking"}]}`
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/bank/simplefin/link", strings.NewReader(bodyReplace)).WithContext(reqCtx)
	h.LinkAccounts(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 with replace_existing_feed, got %d: %s", rec2.Code, rec2.Body.String())
	}

	var gotExt *string
	var gotCutover *time.Time
	if err := pool.QueryRow(ctx, `SELECT external_account_id, feed_cutover_date FROM accounts WHERE id = $1`, acctID).Scan(&gotExt, &gotCutover); err != nil {
		t.Fatalf("query account: %v", err)
	}
	if gotExt == nil || *gotExt != "sf-regions-1" {
		t.Fatalf("external_account_id = %v, want sf-regions-1", gotExt)
	}
	if gotCutover == nil || gotCutover.UTC().Format("2006-01-02") != "2026-11-13" {
		t.Fatalf("feed_cutover_date = %v, want 2026-11-13", gotCutover)
	}

	var gotPlaidBudgetID *uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT budget_account_id FROM plaid_accounts WHERE plaid_account_id = 'plaid-acct-switch'`).Scan(&gotPlaidBudgetID); err != nil {
		t.Fatalf("query plaid_accounts: %v", err)
	}
	if gotPlaidBudgetID != nil {
		t.Fatalf("expected plaid_accounts.budget_account_id to be cleared, got %v", *gotPlaidBudgetID)
	}
}

func TestLinkAccountsRollupsAndDisconnectCleanup(t *testing.T) {
	pool := openHandlerTestDB(t)
	vault, err := crypto.NewAESGCMVault(make([]byte, crypto.AES256KeySize))
	if err != nil {
		t.Fatalf("failed to build vault: %v", err)
	}
	h := NewHandler(pool, vault, nil)
	reqCtx, wsID, _ := newClaimRequestContext(t, pool)
	ctx := context.Background()

	body := `{
		"accounts": [],
		"rollups": [{
			"name": "Coinbase",
			"type": "crypto",
			"org_name": "Coinbase",
			"org_domain": "coinbase.com",
			"auto_enroll_org_key": "coinbase.com",
			"balance_only": true,
			"wallets": [
				{"external_account_id": "cb-btc", "name": "BTC Wallet", "currency": "USD", "balance": "1250.50"},
				{"external_account_id": "cb-eth", "name": "ETH Wallet", "currency": "USD", "balance": "500.25"}
			],
			"ignored_account_ids": ["cb-dust"]
		}]
	}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bank/simplefin/link", strings.NewReader(body)).WithContext(reqCtx)
	h.LinkAccounts(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for rollup link, got %d: %s", rec.Code, rec.Body.String())
	}

	var acctID uuid.UUID
	var acctType string
	var bal decimal.Decimal
	var orgKey *string
	var balOnly bool
	if err := pool.QueryRow(ctx, `
		SELECT id, type, current_balance, simplefin_org_key, simplefin_balance_only
		FROM accounts
		WHERE workspace_id = $1 AND name = 'Coinbase'
	`, wsID).Scan(&acctID, &acctType, &bal, &orgKey, &balOnly); err != nil {
		t.Fatalf("query rollup account: %v", err)
	}
	if acctType != "crypto" || !bal.Equal(decimal.NewFromFloat(1750.75)) || orgKey == nil || *orgKey != "coinbase.com" || !balOnly {
		t.Fatalf("unexpected rollup account: type=%s bal=%s orgKey=%v balOnly=%v", acctType, bal, orgKey, balOnly)
	}

	var linkCount, ignoredCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM simplefin_account_links WHERE workspace_id = $1 AND budget_account_id = $2`, wsID, acctID).Scan(&linkCount); err != nil {
		t.Fatalf("count links: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM simplefin_ignored_accounts WHERE workspace_id = $1 AND external_account_id = 'cb-dust'`, wsID).Scan(&ignoredCount); err != nil {
		t.Fatalf("count ignored: %v", err)
	}
	if linkCount != 2 || ignoredCount != 1 {
		t.Fatalf("linkCount=%d (want 2), ignoredCount=%d (want 1)", linkCount, ignoredCount)
	}

	discRec := httptest.NewRecorder()
	discReq := httptest.NewRequest(http.MethodDelete, "/api/v1/bank/simplefin?unlink_accounts=true", nil).WithContext(reqCtx)
	h.Disconnect(discRec, discReq)
	if discRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 for disconnect, got %d", discRec.Code)
	}

	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM simplefin_account_links WHERE workspace_id = $1`, wsID).Scan(&linkCount); err != nil {
		t.Fatalf("count links after disconnect: %v", err)
	}
	if linkCount != 0 {
		t.Fatalf("expected 0 links after disconnect unlink_accounts=true, got %d", linkCount)
	}
}

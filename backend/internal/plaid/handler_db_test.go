package plaid

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/workspace"
	"github.com/ckchessmaster/budget-app/backend/pkg/crypto"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type stubPlaidClient struct {
	linkReqs      []CreateLinkTokenRequest
	exchangeResp  *ExchangePublicTokenResponse
	accountsResp  *AccountsGetResponse
	removeCalls   int
	webhookJWK    WebhookJWK
	exchangeCount int
}

func (s *stubPlaidClient) CreateLinkToken(_ context.Context, req CreateLinkTokenRequest) (*CreateLinkTokenResponse, error) {
	s.linkReqs = append(s.linkReqs, req)
	return &CreateLinkTokenResponse{LinkToken: "link-sandbox-test", Expiration: "2026-12-01T00:00:00Z"}, nil
}

func (s *stubPlaidClient) ExchangePublicToken(_ context.Context, _ string) (*ExchangePublicTokenResponse, error) {
	s.exchangeCount++
	if s.exchangeResp != nil {
		return s.exchangeResp, nil
	}
	return &ExchangePublicTokenResponse{
		AccessToken: "access-sandbox-" + uuid.NewString()[:8],
		ItemID:      "plaid-item-" + uuid.NewString()[:8],
	}, nil
}

func (s *stubPlaidClient) GetAccounts(_ context.Context, _ string) (*AccountsGetResponse, error) {
	if s.accountsResp != nil {
		return s.accountsResp, nil
	}
	bal := 125.50
	mask := "0000"
	return &AccountsGetResponse{
		Accounts: []PlaidAccountDTO{
			{
				AccountID: "plaid-acct-" + uuid.NewString()[:8],
				Name:      "Venmo Balance",
				Mask:      &mask,
				Type:      "depository",
				Subtype:   "checking",
				Balances:  PlaidBalances{Current: &bal},
			},
		},
	}, nil
}

func (s *stubPlaidClient) TransactionsSync(_ context.Context, _, _ string) (*TransactionsSyncResponse, error) {
	return &TransactionsSyncResponse{NextCursor: "c1"}, nil
}

func (s *stubPlaidClient) RemoveItem(_ context.Context, _ string) error {
	s.removeCalls++
	return nil
}

func (s *stubPlaidClient) GetWebhookVerificationKey(_ context.Context, _ string) (*WebhookVerificationKeyResponse, error) {
	return &WebhookVerificationKeyResponse{Key: s.webhookJWK}, nil
}

type recordingSyncWF struct {
	calls []uuid.UUID
}

func (r *recordingSyncWF) StartItemSync(_ context.Context, _ temporalinternal.SyncScope, plaidItemID uuid.UUID) (string, error) {
	r.calls = append(r.calls, plaidItemID)
	return "plaid-sync-wf-1", nil
}

func openPlaidTestPools(t *testing.T) (*pgxpool.Pool, *pgxpool.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminURL := os.Getenv("DATABASE_URL")
	if adminURL == "" {
		adminURL = "postgres://postgres:postgres@localhost:5432/budgetdb?sslmode=disable"
	}
	appURL := os.Getenv("TEST_DATABASE_URL")
	if appURL == "" {
		appURL = adminURL
	}

	adminPool, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		t.Skipf("skipping plaid db test: %v", err)
	}
	if err := adminPool.Ping(ctx); err != nil {
		adminPool.Close()
		t.Skipf("skipping plaid db test: %v", err)
	}
	appPool, err := pgxpool.New(ctx, appURL)
	if err != nil {
		adminPool.Close()
		t.Skipf("skipping plaid db test: %v", err)
	}
	t.Cleanup(func() {
		adminPool.Close()
		appPool.Close()
	})
	return adminPool, appPool
}

func withUserCtx(ctx context.Context, userID uuid.UUID) context.Context {
	return context.WithValue(ctx, middleware.UserIDKey, userID)
}

func withChiParam(r *http.Request, key, val string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add(key, val)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}

func TestPlaidHandlers_Quotas_TrialCap_Admin_And_Webhook_RLS(t *testing.T) {
	adminPool, appPool := openPlaidTestPools(t)
	ctx := context.Background()

	// Reset plaid_system_settings & clean up any leftover test items on finish.
	_, err := adminPool.Exec(ctx, `UPDATE plaid_system_settings SET is_trial_mode = TRUE, global_item_limit = 10 WHERE id = 1`)
	if err != nil {
		t.Fatalf("reset settings: %v", err)
	}

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 7)
	}
	vault, err := crypto.NewAESGCMVault(key)
	if err != nil {
		t.Fatal(err)
	}

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	xB, yB := make([]byte, 32), make([]byte, 32)
	priv.X.FillBytes(xB)
	priv.Y.FillBytes(yB)

	client := &stubPlaidClient{
		webhookJWK: WebhookJWK{
			Alg: "ES256", Crv: "P-256", Kid: "kid-db", Kty: "EC", Use: "sig",
			X: base64.RawURLEncoding.EncodeToString(xB),
			Y: base64.RawURLEncoding.EncodeToString(yB),
		},
	}
	syncWF := &recordingSyncWF{}
	cfg := Config{ClientID: "cid", Secret: "sec", Env: "sandbox", Enabled: true}
	h := NewHandler(appPool, vault, cfg, client, syncWF)

	// Provision two users + workspaces.
	u1, u2 := uuid.New(), uuid.New()
	_, err = adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'User 1', TRUE), ($3, $4, 'User 2', TRUE)
	`, u1, "plaid-u1-"+u1.String()[:8]+"@example.com", u2, "plaid-u2-"+u2.String()[:8]+"@example.com")
	if err != nil {
		t.Fatal(err)
	}

	prov := workspace.NewProvisioner()
	ws1Res, err := prov.EnsureWorkspaceProvisioned(ctx, appPool, u1)
	if err != nil {
		t.Fatal(err)
	}
	ws2Res, err := prov.EnsureWorkspaceProvisioned(ctx, appPool, u2)
	if err != nil {
		t.Fatal(err)
	}

	var createdItemIDs []uuid.UUID
	t.Cleanup(func() {
		bg := context.Background()
		for _, id := range createdItemIDs {
			_, _ = adminPool.Exec(bg, "DELETE FROM plaid_items WHERE id = $1", id)
		}
		_, _ = adminPool.Exec(bg, "DELETE FROM workspaces WHERE id IN ($1, $2)", ws1Res.WorkspaceID, ws2Res.WorkspaceID)
		_, _ = adminPool.Exec(bg, "DELETE FROM platform_users WHERE user_id IN ($1, $2)", u1, u2)
		_, _ = adminPool.Exec(bg, "UPDATE plaid_system_settings SET is_trial_mode = TRUE, global_item_limit = 10 WHERE id = 1")
	})

	// 1. User without quota cannot create link token.
	{
		req := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/link-token", bytes.NewReader([]byte(`{}`))).WithContext(withUserCtx(ctx, u1))
		rec := httptest.NewRecorder()
		h.CreateLinkToken(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 when plaid_enabled=false, got %d (%s)", rec.Code, rec.Body.String())
		}
	}

	// 2. Admin enables workspace 1 quota (max 1 item).
	{
		body := `{"plaid_enabled":true,"max_allowed_items":1}`
		req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/plaid/workspaces/"+ws1Res.WorkspaceID.String()+"/quota", bytes.NewBufferString(body)).
			WithContext(withUserCtx(ctx, u1))
		req = withChiParam(req, "workspaceId", ws1Res.WorkspaceID.String())
		rec := httptest.NewRecorder()
		h.UpdateWorkspaceQuota(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("UpdateWorkspaceQuota = %d: %s", rec.Code, rec.Body.String())
		}
	}

	// 3. Create link token succeeds (with enable_multi_item_link=false) & Exchange succeeds.
	var item1ID uuid.UUID
	var plaidAcct1ID string
	{
		req := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/link-token", bytes.NewReader([]byte(`{}`))).WithContext(withUserCtx(ctx, u1))
		rec := httptest.NewRecorder()
		h.CreateLinkToken(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("CreateLinkToken = %d: %s", rec.Code, rec.Body.String())
		}
		if len(client.linkReqs) == 0 || client.linkReqs[0].EnableMultiItemLink {
			t.Fatalf("expected EnableMultiItemLink=false")
		}
		if client.linkReqs[0].User.ClientUserID != u1.String() {
			t.Fatalf("expected ClientUserID=%s (per-user), got %s", u1, client.linkReqs[0].User.ClientUserID)
		}

		exBody := `{"public_token":"public-sandbox-1","institution_id":"ins_venmo","institution_name":"Venmo"}`
		exReq := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/exchange", bytes.NewBufferString(exBody)).WithContext(withUserCtx(ctx, u1))
		exRec := httptest.NewRecorder()
		h.ExchangePublicToken(exRec, exReq)
		if exRec.Code != http.StatusCreated {
			t.Fatalf("ExchangePublicToken = %d: %s", exRec.Code, exRec.Body.String())
		}
		var out struct {
			Item     PlaidItemView      `json:"item"`
			Accounts []PlaidAccountView `json:"accounts"`
		}
		if err := json.Unmarshal(exRec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		item1ID = out.Item.ID
		createdItemIDs = append(createdItemIDs, item1ID)
		plaidAcct1ID = out.Accounts[0].PlaidAccountID
	}

	// 4. Multi-item support allows a second active item for the same institution when quota permits,
	//    while enforcing max_allowed_items on a third attempt.
	{
		_, _ = adminPool.Exec(ctx, `UPDATE workspace_plaid_quotas SET max_allowed_items = 2 WHERE workspace_id = $1`, ws1Res.WorkspaceID)
		exBody := `{"public_token":"public-sandbox-2","institution_id":"ins_venmo","institution_name":"Venmo"}`
		exReq := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/exchange", bytes.NewBufferString(exBody)).WithContext(withUserCtx(ctx, u1))
		exRec := httptest.NewRecorder()
		h.ExchangePublicToken(exRec, exReq)
		if exRec.Code != http.StatusCreated {
			t.Fatalf("expected 201 for second item at same institution, got %d: %s", exRec.Code, exRec.Body.String())
		}
		var out2 struct {
			Item PlaidItemView `json:"item"`
		}
		if err := json.Unmarshal(exRec.Body.Bytes(), &out2); err != nil {
			t.Fatal(err)
		}
		createdItemIDs = append(createdItemIDs, out2.Item.ID)

		exBody3 := `{"public_token":"public-sandbox-3","institution_id":"ins_venmo","institution_name":"Venmo"}`
		exReq3 := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/exchange", bytes.NewBufferString(exBody3)).WithContext(withUserCtx(ctx, u1))
		exRec3 := httptest.NewRecorder()
		h.ExchangePublicToken(exRec3, exReq3)
		if exRec3.Code != http.StatusForbidden {
			t.Fatalf("expected 403 on workspace quota exceeded, got %d: %s", exRec3.Code, exRec3.Body.String())
		}
	}

	// 5. LinkAccounts resets any prior sync_cursor when mapping an unmapped account & starts PlaidSyncWorkflow.
	{
		if _, err := adminPool.Exec(ctx, `UPDATE plaid_items SET sync_cursor = 'stale-pre-map-cursor' WHERE id = $1`, item1ID); err != nil {
			t.Fatal(err)
		}
		linkBody := `{"accounts":[{"plaid_account_id":"` + plaidAcct1ID + `","name":"Venmo - Personal","type":"checking"}]}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/items/"+item1ID.String()+"/link-accounts", bytes.NewBufferString(linkBody)).
			WithContext(withUserCtx(ctx, u1))
		req = withChiParam(req, "itemId", item1ID.String())
		rec := httptest.NewRecorder()
		h.LinkAccounts(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("LinkAccounts = %d: %s", rec.Code, rec.Body.String())
		}
		var cursorAfterLink *string
		if err := adminPool.QueryRow(ctx, `SELECT sync_cursor FROM plaid_items WHERE id = $1`, item1ID).Scan(&cursorAfterLink); err != nil {
			t.Fatal(err)
		}
		if cursorAfterLink != nil {
			t.Fatalf("expected sync_cursor to be reset to NULL after mapping new account, got %q", *cursorAfterLink)
		}
		if len(syncWF.calls) != 1 || syncWF.calls[0] != item1ID {
			t.Fatalf("expected PlaidSyncWorkflow start for %s, got %v", item1ID, syncWF.calls)
		}
	}

	// 6. Webhook verifies JWT, updates login_required, and Update Mode bypasses quota checks.
	{
		var plaidItemStr string
		if err := adminPool.QueryRow(ctx, `SELECT plaid_item_id FROM plaid_items WHERE id = $1`, item1ID).Scan(&plaidItemStr); err != nil {
			t.Fatal(err)
		}
		whBody := []byte(`{"webhook_type":"ITEM","webhook_code":"ERROR","item_id":"` + plaidItemStr + `","error":{"error_code":"ITEM_LOGIN_REQUIRED","error_message":"2fa expired"}}`)
		jwtHdr := signPlaidWebhookJWT(t, priv, "kid-db", time.Now().UTC().Unix(), whBody)

		whReq := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/webhook", bytes.NewReader(whBody))
		whReq.Header.Set("Plaid-Verification", jwtHdr)
		whRec := httptest.NewRecorder()
		h.HandleWebhook(whRec, whReq)
		if whRec.Code != http.StatusOK {
			t.Fatalf("HandleWebhook = %d: %s", whRec.Code, whRec.Body.String())
		}

		var st string
		if err := adminPool.QueryRow(ctx, `SELECT status FROM plaid_items WHERE id = $1`, item1ID).Scan(&st); err != nil {
			t.Fatal(err)
		}
		if st != "login_required" {
			t.Fatalf("status = %q, want login_required", st)
		}

		// Set global_item_limit = 2 (already at cap) and workspace max_allowed_items = 0 -> Update Mode MUST STILL SUCCEED!
		_, _ = adminPool.Exec(ctx, `UPDATE plaid_system_settings SET global_item_limit = 2 WHERE id = 1`)
		_, _ = adminPool.Exec(ctx, `UPDATE workspace_plaid_quotas SET max_allowed_items = 0 WHERE workspace_id = $1`, ws1Res.WorkspaceID)

		// LogLinkEvent records structured client diagnostics and returns 204.
		evBody := `{"event_type":"EXIT","link_session_id":"sess-abc","status":"requires_credentials","institution_id":"ins_venmo","error_code":"INSTITUTION_NOT_RESPONDING","error_message":"timeout"}`
		evReq := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/link-events", bytes.NewBufferString(evBody)).WithContext(withUserCtx(ctx, u1))
		evRec := httptest.NewRecorder()
		h.LogLinkEvent(evRec, evReq)
		if evRec.Code != http.StatusNoContent {
			t.Fatalf("LogLinkEvent = %d: %s", evRec.Code, evRec.Body.String())
		}

		upReq := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/link-token", bytes.NewBufferString(`{"item_id":"`+item1ID.String()+`"}`)).
			WithContext(withUserCtx(ctx, u1))
		upRec := httptest.NewRecorder()
		h.CreateLinkToken(upRec, upReq)
		if upRec.Code != http.StatusOK {
			t.Fatalf("Update Mode CreateLinkToken must bypass quotas, got %d: %s", upRec.Code, upRec.Body.String())
		}

		// New link on ws2 is blocked by global Trial cap (lifetime >= 1).
		_, _ = adminPool.Exec(ctx, `INSERT INTO workspace_plaid_quotas (workspace_id, plaid_enabled, max_allowed_items) VALUES ($1, TRUE, 5)`, ws2Res.WorkspaceID)
		capReq := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/link-token", bytes.NewBufferString(`{}`)).WithContext(withUserCtx(ctx, u2))
		capRec := httptest.NewRecorder()
		h.CreateLinkToken(capRec, capReq)
		if capRec.Code != http.StatusTooManyRequests {
			t.Fatalf("expected 429 on global Trial cap, got %d: %s", capRec.Code, capRec.Body.String())
		}
	}

	// 7. Admin revokes item1 -> soft-deleted (lifetime_items_created stays intact!) & AdminOverview shows accurate counts.
	{
		revReq := httptest.NewRequest(http.MethodDelete, "/api/v1/admin/plaid/items/"+item1ID.String(), nil).WithContext(withUserCtx(ctx, u1))
		revReq = withChiParam(revReq, "itemId", item1ID.String())
		revRec := httptest.NewRecorder()
		h.AdminRevokeItem(revRec, revReq)
		if revRec.Code != http.StatusNoContent {
			t.Fatalf("AdminRevokeItem = %d: %s", revRec.Code, revRec.Body.String())
		}
		if client.removeCalls != 1 {
			t.Fatalf("expected 1 Plaid /item/remove call, got %d", client.removeCalls)
		}

		ovReq := httptest.NewRequest(http.MethodGet, "/api/v1/admin/plaid/overview", nil).WithContext(withUserCtx(ctx, u1))
		ovRec := httptest.NewRecorder()
		h.AdminOverview(ovRec, ovReq)
		if ovRec.Code != http.StatusOK {
			t.Fatalf("AdminOverview = %d: %s", ovRec.Code, ovRec.Body.String())
		}
		var ov AdminPlaidOverviewDTO
		if err := json.Unmarshal(ovRec.Body.Bytes(), &ov); err != nil {
			t.Fatal(err)
		}
		if ov.LifetimeItemsCreated < 1 {
			t.Fatalf("expected LifetimeItemsCreated >= 1 after soft-delete, got %d", ov.LifetimeItemsCreated)
		}
	}

	// 8. Deleting workspace 1 via admin_delete_workspace preserves plaid_items row (lifetime_items_created unaffected).
	{
		var beforeLifetime int
		if err := adminPool.QueryRow(ctx, `SELECT COUNT(*) FROM plaid_items`).Scan(&beforeLifetime); err != nil {
			t.Fatal(err)
		}
		var deleted bool
		if err := appPool.QueryRow(ctx, `SELECT set_config('app.platform_admin_mode', 'true', false)`).Scan(new(string)); err != nil {
			t.Fatal(err)
		}
		// Run inside a proper transaction via WithPlatformAdminTx? Even simpler: direct adminPool exec of admin_delete_workspace!
		if err := adminPool.QueryRow(ctx, `SELECT set_config('app.platform_admin_mode', 'true', false)`).Scan(new(string)); err != nil {
			t.Fatal(err)
		}
		if err := adminPool.QueryRow(ctx, `SELECT admin_delete_workspace($1)`, ws1Res.WorkspaceID).Scan(&deleted); err != nil {
			t.Fatalf("admin_delete_workspace: %v", err)
		}
		if !deleted {
			t.Fatal("expected admin_delete_workspace to return true")
		}
		var afterLifetime int
		if err := adminPool.QueryRow(ctx, `SELECT COUNT(*) FROM plaid_items`).Scan(&afterLifetime); err != nil {
			t.Fatal(err)
		}
		if afterLifetime != beforeLifetime {
			t.Fatalf("workspace deletion must preserve plaid_items lifetime count: before=%d after=%d", beforeLifetime, afterLifetime)
		}
	}
}

func TestLinkAccountsReplacesSimpleFINFeedAndSetsCutover(t *testing.T) {
	adminPool, appPool := openPlaidTestPools(t)
	ctx := context.Background()
	u := uuid.New()
	wsRes, err := workspace.NewProvisioner().EnsureWorkspaceProvisioned(ctx, adminPool, u)
	if err != nil {
		t.Fatalf("provision workspace: %v", err)
	}
	wsID := wsRes.WorkspaceID
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), `DELETE FROM workspaces WHERE id = $1`, wsID)
		// Deleting the workspace only nulls plaid_items.workspace_id; drop the row so the
		// globally unique plaid_item_id does not collide on the next run.
		_, _ = adminPool.Exec(context.Background(), `DELETE FROM plaid_items WHERE plaid_item_id = 'plaid-item-rep'`)
	})

	vault, err := crypto.NewAESGCMVault(make([]byte, crypto.AES256KeySize))
	if err != nil {
		t.Fatalf("vault: %v", err)
	}
	syncWF := &recordingSyncWF{}
	h := NewHandler(appPool, vault, Config{Enabled: true, Env: "sandbox"}, &stubPlaidClient{}, syncWF)

	acctID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO accounts (id, workspace_id, external_account_id, name, type, current_balance, is_on_budget)
		VALUES ($1, $2, 'sf-existing-1', 'Regions Checking', 'checking', 800.00, TRUE)
	`, acctID, wsID); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO transactions (workspace_id, account_id, external_transaction_id, origin, status, amount, merchant_raw, transaction_date, is_cleared)
		VALUES ($1, $2, 'sf-tx-latest', 'BANK_FEED', 'POSTED', -15.00, 'Cafe', '2026-11-24', TRUE)
	`, wsID, acctID); err != nil {
		t.Fatalf("seed tx: %v", err)
	}

	itemUUID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO plaid_items (id, workspace_id, connected_by_user_id, plaid_item_id, access_token_encrypted, institution_id, institution_name, status, sync_cursor)
		VALUES ($1, $2, $3, 'plaid-item-rep', 'enc', 'ins_regions', 'Regions', 'active', 'cursor-old')
	`, itemUUID, wsID, u); err != nil {
		t.Fatalf("seed plaid_items: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO plaid_accounts (workspace_id, plaid_item_id, plaid_account_id, name, account_type, account_subtype)
		VALUES ($1, $2, 'plaid-acct-rep', 'Regions Checking', 'depository', 'checking')
	`, wsID, itemUUID); err != nil {
		t.Fatalf("seed plaid_accounts: %v", err)
	}

	// Without replace_existing_feed -> 409 Conflict
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/items/"+itemUUID.String()+"/link-accounts",
		bytes.NewBufferString(`{"accounts":[{"plaid_account_id":"plaid-acct-rep","budget_account_id":"`+acctID.String()+`","name":"Regions Checking","type":"checking"}]}`)).
		WithContext(withUserCtx(ctx, u))
	req1 = withChiParam(req1, "itemId", itemUUID.String())
	rec1 := httptest.NewRecorder()
	h.LinkAccounts(rec1, req1)
	if rec1.Code != http.StatusConflict {
		t.Fatalf("expected 409 without replace_existing_feed, got %d: %s", rec1.Code, rec1.Body.String())
	}

	// With replace_existing_feed: true -> clears external_account_id, sets feed_cutover_date = 2026-11-17, resets sync_cursor = NULL
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/items/"+itemUUID.String()+"/link-accounts",
		bytes.NewBufferString(`{"accounts":[{"plaid_account_id":"plaid-acct-rep","budget_account_id":"`+acctID.String()+`","replace_existing_feed":true,"name":"Regions Checking","type":"checking"}]}`)).
		WithContext(withUserCtx(ctx, u))
	req2 = withChiParam(req2, "itemId", itemUUID.String())
	rec2 := httptest.NewRecorder()
	h.LinkAccounts(rec2, req2)
	if rec2.Code != http.StatusAccepted {
		t.Fatalf("expected 202 with replace_existing_feed, got %d: %s", rec2.Code, rec2.Body.String())
	}

	var gotExt *string
	var gotCutover *time.Time
	if err := adminPool.QueryRow(ctx, `SELECT external_account_id, feed_cutover_date FROM accounts WHERE id = $1`, acctID).Scan(&gotExt, &gotCutover); err != nil {
		t.Fatalf("query account: %v", err)
	}
	if gotExt != nil {
		t.Fatalf("expected external_account_id cleared, got %q", *gotExt)
	}
	if gotCutover == nil || gotCutover.UTC().Format("2006-01-02") != "2026-11-17" {
		t.Fatalf("feed_cutover_date = %v, want 2026-11-17", gotCutover)
	}
	var cursor *string
	if err := adminPool.QueryRow(ctx, `SELECT sync_cursor FROM plaid_items WHERE id = $1`, itemUUID).Scan(&cursor); err != nil {
		t.Fatalf("query sync_cursor: %v", err)
	}
	if cursor != nil {
		t.Fatalf("expected sync_cursor reset to NULL, got %q", *cursor)
	}
}

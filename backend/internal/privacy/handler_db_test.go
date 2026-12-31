package privacy

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/workspace"
	"github.com/ckchessmaster/budget-app/backend/pkg/crypto"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func openPrivacyTestPools(t *testing.T) (*pgxpool.Pool, *pgxpool.Pool) {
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
		t.Skipf("skipping privacy db test: %v", err)
	}
	if err := adminPool.Ping(ctx); err != nil {
		adminPool.Close()
		t.Skipf("skipping privacy db test: %v", err)
	}
	appPool, err := pgxpool.New(ctx, appURL)
	if err != nil {
		adminPool.Close()
		t.Skipf("skipping privacy db test: %v", err)
	}
	t.Cleanup(func() {
		adminPool.Close()
		appPool.Close()
	})
	return adminPool, appPool
}

func newTestVault(t *testing.T) crypto.Vault {
	t.Helper()
	key := bytes.Repeat([]byte{0x42}, 32)
	v, err := crypto.NewAESGCMVault(key)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func seedPrivacyTestWorkspace(t *testing.T, adminPool, appPool *pgxpool.Pool, encAPIKey []byte, encWebhookSecret []byte) (uuid.UUID, uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	userID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'Privacy Test User', TRUE)
	`, userID, "privacy-test-"+uuid.NewString()[:8]+"@example.com"); err != nil {
		t.Fatal(err)
	}
	prov := workspace.NewProvisioner()
	wsRes, err := prov.EnsureWorkspaceProvisioned(ctx, appPool, userID)
	if err != nil {
		t.Fatal(err)
	}
	wsID := wsRes.WorkspaceID
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM workspaces WHERE id = $1", wsID)
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM platform_users WHERE user_id = $1", userID)
	})

	if _, err := adminPool.Exec(ctx, `
		INSERT INTO privacy_connections (
			workspace_id, encrypted_api_key, encrypted_webhook_secret,
			connected_by_user_id, is_enabled, last_sync_status
		)
		VALUES ($1, $2, $3, $4, TRUE, 'OK')
	`, wsID, encAPIKey, encWebhookSecret, userID); err != nil {
		t.Fatal(err)
	}
	return wsID, userID
}

func withPrivacyAuth(req *http.Request, userID, wsID uuid.UUID, role middleware.WorkspaceRole) *http.Request {
	ctx := middleware.WithUserContext(req.Context(), userID, "test@example.com", "Test User", nil)
	ctx = middleware.WithWorkspaceContext(ctx, middleware.WorkspaceContext{
		WorkspaceID: wsID,
		Role:        role,
	})
	return req.WithContext(ctx)
}

func withURLParam(req *http.Request, key, val string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add(key, val)
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
}

func TestHandleWebhookFailsClosedWithoutSecret(t *testing.T) {
	adminPool, appPool := openPrivacyTestPools(t)
	v := newTestVault(t)
	encKey, err := v.Encrypt("test-api-key")
	if err != nil {
		t.Fatal(err)
	}
	wsID, _ := seedPrivacyTestWorkspace(t, adminPool, appPool, []byte(encKey), nil)

	h := NewHandler(appPool, v, NewClient("", nil), nil, "http://localhost:5173")
	body := []byte(`{"token":"tx-no-secret","amount":1200}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/privacy/webhook/"+wsID.String(), bytes.NewReader(body))
	req = withURLParam(req, "workspaceId", wsID.String())
	rec := httptest.NewRecorder()
	h.HandleWebhook(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when webhook secret is not configured, got %d (%s)", rec.Code, rec.Body.String())
	}

	var count int
	if err := adminPool.QueryRow(context.Background(), `
		SELECT COUNT(*) FROM privacy_webhook_events WHERE workspace_id = $1
	`, wsID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected 0 queued webhook events, got %d", count)
	}
}

func TestHandleWebhookVerifiesConfiguredHMAC(t *testing.T) {
	adminPool, appPool := openPrivacyTestPools(t)
	v := newTestVault(t)
	encKey, err := v.Encrypt("test-api-key")
	if err != nil {
		t.Fatal(err)
	}
	secret := "whsec_privacy_db_test"
	encSecret, err := v.Encrypt(secret)
	if err != nil {
		t.Fatal(err)
	}
	wsID, _ := seedPrivacyTestWorkspace(t, adminPool, appPool, []byte(encKey), []byte(encSecret))

	h := NewHandler(appPool, v, NewClient("", nil), nil, "http://localhost:5173")
	body := []byte(`{"token":"tx-signed","amount":2500}`)

	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/privacy/webhook/"+wsID.String(), bytes.NewReader(body))
	badReq = withURLParam(badReq, "workspaceId", wsID.String())
	badReq.Header.Set("X-Privacy-HMAC", "deadbeef")
	badRec := httptest.NewRecorder()
	h.HandleWebhook(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on invalid HMAC, got %d", badRec.Code)
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	sig := hex.EncodeToString(mac.Sum(nil))

	goodReq := httptest.NewRequest(http.MethodPost, "/api/v1/privacy/webhook/"+wsID.String(), bytes.NewReader(body))
	goodReq = withURLParam(goodReq, "workspaceId", wsID.String())
	goodReq.Header.Set("X-Privacy-HMAC", sig)
	goodRec := httptest.NewRecorder()
	h.HandleWebhook(goodRec, goodReq)
	if goodRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid HMAC, got %d (%s)", goodRec.Code, goodRec.Body.String())
	}
}

func TestCreateAndUpdateCardRejectForeignCategory(t *testing.T) {
	adminPool, appPool := openPrivacyTestPools(t)
	v := newTestVault(t)
	encKey, err := v.Encrypt("test-api-key")
	if err != nil {
		t.Fatal(err)
	}
	wsA, userA := seedPrivacyTestWorkspace(t, adminPool, appPool, []byte(encKey), nil)
	wsB, _ := seedPrivacyTestWorkspace(t, adminPool, appPool, []byte(encKey), nil)

	foreignCatID := uuid.New()
	if _, err := adminPool.Exec(context.Background(), `
		INSERT INTO categories (id, workspace_id, name, group_name)
		VALUES ($1, $2, 'Foreign Secret Category', 'Bills')
	`, foreignCatID, wsB); err != nil {
		t.Fatal(err)
	}

	cardToken := "card-" + uuid.NewString()[:8]
	if _, err := adminPool.Exec(context.Background(), `
		INSERT INTO privacy_cards (workspace_id, card_token, last_four, memo, card_type, state)
		VALUES ($1, $2, '1234', 'Existing Card', 'MERCHANT_LOCKED', 'OPEN')
	`, wsA, cardToken); err != nil {
		t.Fatal(err)
	}

	remoteCalled := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remoteCalled = true
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))
	defer srv.Close()

	h := NewHandler(appPool, v, NewClient(srv.URL+"/v1", srv.Client()), nil, "http://localhost:5173")

	createBody := fmt.Sprintf(`{"type":"MERCHANT_LOCKED","memo":"Test","spend_limit_cents":5000,"category_id":"%s"}`, foreignCatID)
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/privacy/cards", bytes.NewReader([]byte(createBody)))
	createReq = withPrivacyAuth(createReq, userA, wsA, middleware.RoleOwner)
	createRec := httptest.NewRecorder()
	h.CreateCard(createRec, createReq)
	if createRec.Code != http.StatusBadRequest {
		t.Fatalf("CreateCard expected 400 for foreign category_id, got %d (%s)", createRec.Code, createRec.Body.String())
	}
	if remoteCalled {
		t.Fatal("CreateCard must not call remote Privacy.com API when category_id fails workspace check")
	}

	updateBody := fmt.Sprintf(`{"category_id":"%s"}`, foreignCatID)
	updateReq := httptest.NewRequest(http.MethodPatch, "/api/v1/privacy/cards/"+cardToken, bytes.NewReader([]byte(updateBody)))
	updateReq = withPrivacyAuth(updateReq, userA, wsA, middleware.RoleOwner)
	updateReq = withURLParam(updateReq, "cardToken", cardToken)
	updateRec := httptest.NewRecorder()
	h.UpdateCard(updateRec, updateReq)
	if updateRec.Code != http.StatusBadRequest {
		t.Fatalf("UpdateCard expected 400 for foreign category_id, got %d (%s)", updateRec.Code, updateRec.Body.String())
	}

	var storedCatID *uuid.UUID
	if err := adminPool.QueryRow(context.Background(), `
		SELECT category_id FROM privacy_cards WHERE card_token = $1
	`, cardToken).Scan(&storedCatID); err != nil {
		t.Fatal(err)
	}
	if storedCatID != nil {
		t.Fatalf("expected card category_id to remain NULL, got %v", *storedCatID)
	}
}

func TestListGuardrailCategoryIDsRLS(t *testing.T) {
	adminPool, appPool := openPrivacyTestPools(t)
	v := newTestVault(t)
	encKey, err := v.Encrypt("test-api-key")
	if err != nil {
		t.Fatal(err)
	}
	wsA, userA := seedPrivacyTestWorkspace(t, adminPool, appPool, []byte(encKey), nil)
	wsB, _ := seedPrivacyTestWorkspace(t, adminPool, appPool, []byte(encKey), nil)

	ctx := context.Background()
	newCat := func(ws uuid.UUID, name string) uuid.UUID {
		var id uuid.UUID
		if err := adminPool.QueryRow(ctx, `
			INSERT INTO categories (workspace_id, name, group_name)
			VALUES ($1, $2, 'Fun') RETURNING id
		`, ws, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	insertCard := func(ws uuid.UUID, token string, catID *uuid.UUID, cardType, state string, syncLimit, autoPause bool) {
		if _, err := adminPool.Exec(ctx, `
			INSERT INTO privacy_cards (workspace_id, card_token, card_type, state, category_id, sync_envelope_limit, auto_pause_when_depleted)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
		`, ws, token, cardType, state, catID, syncLimit, autoPause); err != nil {
			t.Fatal(err)
		}
	}

	cat1 := newCat(wsA, "Envelope Sync")
	cat2 := newCat(wsA, "Auto Pause")
	cat3 := newCat(wsA, "Closed Card")
	cat4 := newCat(wsA, "Single Use")
	cat5 := newCat(wsA, "No Guardrail")
	catB := newCat(wsB, "Foreign")

	insertCard(wsA, "card-gr-1", &cat1, "MERCHANT_LOCKED", "OPEN", true, false)
	insertCard(wsA, "card-gr-2", &cat2, "MERCHANT_LOCKED", "PAUSED", false, true)
	insertCard(wsA, "card-gr-3", &cat3, "MERCHANT_LOCKED", "CLOSED", true, false)
	insertCard(wsA, "card-gr-4", &cat4, "SINGLE_USE", "OPEN", true, false)
	insertCard(wsA, "card-gr-5", &cat5, "MERCHANT_LOCKED", "OPEN", false, false)
	insertCard(wsA, "card-gr-6", nil, "MERCHANT_LOCKED", "OPEN", true, false)
	insertCard(wsB, "card-gr-b", &catB, "MERCHANT_LOCKED", "OPEN", true, false)

	list := func(ws, user uuid.UUID) []uuid.UUID {
		var got []uuid.UUID
		err := db.WithWorkspaceTx(db.WithWorkspaceID(ctx, ws), appPool, user, func(tx pgx.Tx) error {
			var qErr error
			got, qErr = ListGuardrailCategoryIDs(ctx, tx, ws)
			return qErr
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	got := list(wsA, userA)
	gotSet := make(map[uuid.UUID]bool, len(got))
	for _, id := range got {
		gotSet[id] = true
	}
	if !gotSet[cat1] || !gotSet[cat2] {
		t.Fatalf("expected cat1 and cat2 in result, got %v", got)
	}
	if len(got) != 2 {
		t.Fatalf("expected exactly 2 categories, got %d: %v", len(got), got)
	}
	if gotSet[cat3] || gotSet[cat4] || gotSet[cat5] || gotSet[catB] {
		t.Fatalf("excluded or cross-tenant categories leaked into result: %v", got)
	}

	// A disabled connection yields no categories at all.
	if _, err := adminPool.Exec(ctx, `
		UPDATE privacy_connections SET is_enabled = FALSE WHERE workspace_id = $1
	`, wsA); err != nil {
		t.Fatal(err)
	}
	if disabled := list(wsA, userA); len(disabled) != 0 {
		t.Fatalf("expected nil for disabled connection, got %v", disabled)
	}
}

// recordingWorkflowStarter captures guardrail sync triggers so middleware tests can
// assert which paths enqueue a sync without a live Temporal client.
type recordingWorkflowStarter struct {
	mu              sync.Mutex
	guardrailScopes []temporalinternal.SyncScope
	guardrailCats   [][]uuid.UUID
}

func (r *recordingWorkflowStarter) StartSync(_ context.Context, _ temporalinternal.SyncScope) (string, error) {
	return "wf-sync", nil
}

func (r *recordingWorkflowStarter) StartWebhook(_ context.Context, _ temporalinternal.SyncScope, _ uuid.UUID) (string, error) {
	return "wf-webhook", nil
}

func (r *recordingWorkflowStarter) StartGuardrailSync(_ context.Context, scope temporalinternal.SyncScope, categoryIDs []uuid.UUID) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.guardrailScopes = append(r.guardrailScopes, scope)
	r.guardrailCats = append(r.guardrailCats, categoryIDs)
	return "wf-guardrail", nil
}

func (r *recordingWorkflowStarter) EnsureMonthlyGuardrailSchedule(_ context.Context, _ temporalinternal.SyncScope) error {
	return nil
}

func (r *recordingWorkflowStarter) DeleteMonthlyGuardrailSchedule(_ context.Context, _ uuid.UUID) error {
	return nil
}

func TestGuardrailSyncMiddlewareMatchesCopyMonth(t *testing.T) {
	adminPool, appPool := openPrivacyTestPools(t)
	v := newTestVault(t)
	encKey, err := v.Encrypt("test-api-key")
	if err != nil {
		t.Fatal(err)
	}
	wsID, userID := seedPrivacyTestWorkspace(t, adminPool, appPool, []byte(encKey), nil)

	var catID uuid.UUID
	if err := adminPool.QueryRow(context.Background(), `
		INSERT INTO categories (workspace_id, name, group_name)
		VALUES ($1, 'Copy Month Cat', 'Fun') RETURNING id
	`, wsID).Scan(&catID); err != nil {
		t.Fatal(err)
	}
	if _, err := adminPool.Exec(context.Background(), `
		INSERT INTO privacy_cards (workspace_id, card_token, card_type, state, category_id, sync_envelope_limit, auto_pause_when_depleted)
		VALUES ($1, 'card-copy-month', 'MERCHANT_LOCKED', 'OPEN', $2, TRUE, FALSE)
	`, wsID, catID); err != nil {
		t.Fatal(err)
	}

	starter := &recordingWorkflowStarter{}
	h := NewHandler(appPool, v, NewClient("", nil), starter, "http://localhost:5173")
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mw := h.GuardrailSyncMiddleware(next)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/budget/copy-month", nil)
	req = withPrivacyAuth(req, userID, wsID, middleware.RoleOwner)
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from downstream handler, got %d", rec.Code)
	}

	// EnqueueGuardrailsForWorkspace runs on a detached goroutine; poll for the trigger.
	deadline := time.Now().Add(5 * time.Second)
	for {
		starter.mu.Lock()
		calls := len(starter.guardrailScopes)
		starter.mu.Unlock()
		if calls > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for guardrail sync enqueue after copy-month")
		}
		time.Sleep(25 * time.Millisecond)
	}

	starter.mu.Lock()
	defer starter.mu.Unlock()
	if starter.guardrailScopes[0].WorkspaceID != wsID {
		t.Fatalf("guardrail scope workspace = %v, want %v", starter.guardrailScopes[0].WorkspaceID, wsID)
	}
	found := false
	for _, c := range starter.guardrailCats[0] {
		if c == catID {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected category %v in guardrail sync categories %v", catID, starter.guardrailCats[0])
	}
}

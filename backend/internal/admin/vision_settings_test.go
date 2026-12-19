package admin_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/admin"
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// lockReceiptVisionSettings serializes tests that mutate the singleton
// receipt_vision_settings row (id = 1) across parallel `go test` package
// processes using a session-level PostgreSQL advisory lock. Call before
// mutating the row and before registering the reset cleanup so LIFO cleanup
// restores the row while the lock is still held.
func lockReceiptVisionSettings(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire advisory lock conn: %v", err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext('receipt_vision_settings_test'))`); err != nil {
		conn.Release()
		t.Fatalf("acquire receipt_vision_settings advisory lock: %v", err)
	}
	t.Cleanup(func() {
		unlockCtx, unlockCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer unlockCancel()
		if _, err := conn.Exec(unlockCtx, `SELECT pg_advisory_unlock(hashtext('receipt_vision_settings_test'))`); err != nil {
			_ = conn.Conn().Close(unlockCtx)
		}
		conn.Release()
	})
}

// authRecordingServer records the Authorization header of every probe and
// answers with an OpenAI-compatible model listing.
type authRecordingServer struct {
	mu   sync.Mutex
	auth string
	seen bool
	srv  *httptest.Server
}

func newAuthRecordingServer(modelID string) *authRecordingServer {
	a := &authRecordingServer{}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.seen = true
		a.auth = r.Header.Get("Authorization")
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"` + modelID + `"}]}`))
	}))
	return a
}

func (a *authRecordingServer) lastAuth() (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.auth, a.seen
}

func (a *authRecordingServer) URL() string { return a.srv.URL }

func (a *authRecordingServer) Close() { a.srv.Close() }

func postReceiptVisionTest(t *testing.T, h *admin.Handler, payload any) admin.ReceiptVisionTestResult {
	t.Helper()
	var body *strings.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		body = strings.NewReader(string(raw))
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/receipt-vision/test", body)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.TestReceiptVision(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var result admin.ReceiptVisionTestResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode result: %v (%s)", err, rec.Body.String())
	}
	return result
}

// TestReceiptVisionTest_StoredKeyNeverFollowsOverriddenBaseURL is the
// regression test for the stored-key forwarding hazard: the probe must only
// attach the decrypted stored API key when it targets the base URL the key
// was saved for. A request that redirects at a different host probes it
// anonymously.
func TestReceiptVisionTest_StoredKeyNeverFollowsOverriddenBaseURL(t *testing.T) {
	adminPool, appPool := openAdminTestPools(t)
	lockReceiptVisionSettings(t, adminPool)
	ctx := context.Background()
	vault := newTestVault(t)

	serverA := newAuthRecordingServer("stored-model")
	serverB := newAuthRecordingServer("other-model")
	t.Cleanup(serverA.Close)
	t.Cleanup(serverB.Close)

	sealed, err := vault.Encrypt("stored-secret")
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	err = db.WithPlatformAdminTx(ctx, appPool, func(tx pgx.Tx) error {
		_, uErr := tx.Exec(ctx, `
			UPDATE receipt_vision_settings
			SET enabled = TRUE, base_url = $1, model = 'stored-model', encrypted_api_key = $2, timeout_seconds = 30
			WHERE id = 1
		`, serverA.URL(), sealed)
		return uErr
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	t.Cleanup(func() {
		_ = db.WithPlatformAdminTx(context.Background(), appPool, func(tx pgx.Tx) error {
			_, uErr := tx.Exec(context.Background(), `
				UPDATE receipt_vision_settings
				SET enabled = FALSE, base_url = '', model = '', encrypted_api_key = NULL, timeout_seconds = 60
				WHERE id = 1
			`)
			return uErr
		})
	})

	h := admin.NewHandler(appPool, vault, nil, nil, nil, nil, "https://budget.example.com")

	// 1. Probe redirected at a different host with no explicit key: serverB
	//    must not receive the stored credential.
	result := postReceiptVisionTest(t, h, map[string]any{
		"base_url": serverB.URL(),
		"model":    "other-model",
	})
	if !result.OK {
		t.Fatalf("expected ok probe against serverB, got %+v", result)
	}
	if _, seenB := serverB.lastAuth(); !seenB {
		t.Fatal("serverB was never probed")
	}
	if got, _ := serverB.lastAuth(); got != "" {
		t.Fatalf("stored API key leaked to a different host: Authorization = %q", got)
	}

	// 2. Empty body: the stored base URL and stored key are used together.
	result = postReceiptVisionTest(t, h, nil)
	if !result.OK || !result.ModelFound {
		t.Fatalf("expected ok + model_found for stored config, got %+v", result)
	}
	if got, seen := serverA.lastAuth(); !seen || got != "Bearer stored-secret" {
		t.Fatalf("stored key not sent to its own host: seen=%v auth=%q", seen, got)
	}

	// 3. An explicitly supplied key is used against the overridden host.
	result = postReceiptVisionTest(t, h, map[string]any{
		"base_url": serverB.URL(),
		"model":    "other-model",
		"api_key":  "given-key",
	})
	if !result.OK {
		t.Fatalf("expected ok probe with explicit key, got %+v", result)
	}
	if got, _ := serverB.lastAuth(); got != "Bearer given-key" {
		t.Fatalf("explicit key not used: Authorization = %q", got)
	}

	// The response never carries the key material itself.
	if strings.Contains(fmtResult(result), "stored-secret") || strings.Contains(fmtResult(result), "given-key") {
		t.Fatal("test result leaked key material")
	}
}

func fmtResult(r admin.ReceiptVisionTestResult) string {
	raw, _ := json.Marshal(r)
	return string(raw)
}

func TestReceiptVisionSettings_AdvisoryLockBlocksConcurrentHolder(t *testing.T) {
	adminPool, _ := openAdminTestPools(t)
	lockReceiptVisionSettings(t, adminPool)

	var acquired bool
	if err := adminPool.QueryRow(context.Background(), `SELECT pg_try_advisory_lock(hashtext('receipt_vision_settings_test'))`).Scan(&acquired); err != nil {
		t.Fatalf("pg_try_advisory_lock: %v", err)
	}
	if acquired {
		_, _ = adminPool.Exec(context.Background(), `SELECT pg_advisory_unlock(hashtext('receipt_vision_settings_test'))`)
		t.Fatal("expected advisory lock to already be held by lockReceiptVisionSettings")
	}
}

// TestUpdateReceiptVisionSettings_TimeoutCeiling pins the 5–300s ceiling:
// 300 is accepted (and must survive the DB CHECK constraint from migration
// 000046), 301 is rejected with the machine-readable error code the UI shows.
func TestUpdateReceiptVisionSettings_TimeoutCeiling(t *testing.T) {
	adminPool, appPool := openAdminTestPools(t)
	lockReceiptVisionSettings(t, adminPool)
	ctx := context.Background()

	adminID := uuid.New()
	adminEmail := "admin-" + adminID.String()[:8] + "@example.com"
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'Platform Admin', TRUE)
	`, adminID, adminEmail); err != nil {
		t.Fatalf("seed admin user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM platform_users WHERE user_id = $1", adminID)
	})

	h := admin.NewHandler(appPool, newTestVault(t), nil, nil, nil, nil, "https://budget.example.com")

	postUpdate := func(payload map[string]any) (int, string) {
		t.Helper()
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/receipt-vision", strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(middleware.WithUserContext(req.Context(), adminID, adminEmail, "Platform Admin", []string{"budget-admins"}))
		rec := httptest.NewRecorder()
		h.UpdateReceiptVisionSettings(rec, req)
		return rec.Code, rec.Body.String()
	}

	t.Cleanup(func() {
		_ = db.WithPlatformAdminTx(context.Background(), appPool, func(tx pgx.Tx) error {
			_, uErr := tx.Exec(context.Background(), `
				UPDATE receipt_vision_settings
				SET enabled = FALSE, base_url = '', model = '', encrypted_api_key = NULL, timeout_seconds = 60
				WHERE id = 1
			`)
			return uErr
		})
	})

	code, body := postUpdate(map[string]any{"timeout_seconds": 300})
	if code != http.StatusOK {
		t.Fatalf("timeout_seconds=300: status = %d, body = %s", code, body)
	}
	var updated admin.ReceiptVisionSettingsDTO
	if err := json.Unmarshal([]byte(body), &updated); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if updated.TimeoutSeconds != 300 {
		t.Fatalf("stored timeout_seconds = %d, want 300", updated.TimeoutSeconds)
	}

	code, body = postUpdate(map[string]any{"timeout_seconds": 301})
	if code != http.StatusBadRequest {
		t.Fatalf("timeout_seconds=301: status = %d, body = %s", code, body)
	}
	if !strings.Contains(body, "timeout_seconds_must_be_between_5_and_300") {
		t.Fatalf("timeout_seconds=301: body = %s", body)
	}

	code, body = postUpdate(map[string]any{"timeout_seconds": 4})
	if code != http.StatusBadRequest || !strings.Contains(body, "timeout_seconds_must_be_between_5_and_300") {
		t.Fatalf("timeout_seconds=4: status = %d, body = %s", code, body)
	}
}

func TestReceiptVisionTest_RejectsNonJSONAndReturnsSortedModels(t *testing.T) {
	htmlServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!doctype html><html><body>nginx SPA</body></html>"))
	}))
	t.Cleanup(htmlServer.Close)

	nonListingServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	t.Cleanup(nonListingServer.Close)

	modelsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"qwen2.5-vl"},{"id":"gpt-4o-mini"},{"id":"qwen2.5-vl"},{"id":""}]}`))
	}))
	t.Cleanup(modelsServer.Close)

	h := admin.NewHandler(nil, nil, nil, nil, nil, nil, "https://budget.example.com")

	htmlRes := postReceiptVisionTest(t, h, map[string]any{
		"base_url": htmlServer.URL,
		"model":    "gpt-4o-mini",
		"api_key":  "",
	})
	if htmlRes.OK {
		t.Fatalf("expected HTML 200 response to fail probe, got %+v", htmlRes)
	}
	if !strings.Contains(htmlRes.Error, "OpenAI-compatible JSON model list") {
		t.Fatalf("unexpected error for HTML response: %q", htmlRes.Error)
	}

	nonListingRes := postReceiptVisionTest(t, h, map[string]any{
		"base_url": nonListingServer.URL,
		"model":    "gpt-4o-mini",
		"api_key":  "",
	})
	if nonListingRes.OK {
		t.Fatalf("expected non-listing JSON response to fail probe, got %+v", nonListingRes)
	}

	okRes := postReceiptVisionTest(t, h, map[string]any{
		"base_url": modelsServer.URL,
		"model":    "GPT-4O-MINI",
		"api_key":  "",
	})
	if !okRes.OK || !okRes.ModelFound {
		t.Fatalf("expected ok + model_found, got %+v", okRes)
	}
	if len(okRes.Models) != 2 || okRes.Models[0] != "gpt-4o-mini" || okRes.Models[1] != "qwen2.5-vl" {
		t.Fatalf("unexpected sorted deduplicated models: %v", okRes.Models)
	}
}

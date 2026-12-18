package admin_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ckchessmaster/budget-app/backend/internal/admin"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/jackc/pgx/v5"
)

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
	_, appPool := openAdminTestPools(t)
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

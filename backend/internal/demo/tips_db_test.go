package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/google/uuid"
)

func doGetTips(t *testing.T, h *Handler, userID uuid.UUID) (int, TipsPreferencesResponse) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/preferences/tips", nil)
	if userID != uuid.Nil {
		req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))
	}
	rec := httptest.NewRecorder()
	h.GetTipsPreferences(rec, req)

	var resp TipsPreferencesResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("GET /api/v1/preferences/tips unmarshal failed: %v (%s)", err, rec.Body.String())
		}
	}
	return rec.Code, resp
}

func doPatchTips(t *testing.T, h *Handler, userID uuid.UUID, rawBody string) (int, TipsPreferencesResponse) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/preferences/tips", bytes.NewBufferString(rawBody))
	req.Header.Set("Content-Type", "application/json")
	if userID != uuid.Nil {
		req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))
	}
	rec := httptest.NewRecorder()
	h.UpdateTipsPreferences(rec, req)

	var resp TipsPreferencesResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("PATCH /api/v1/preferences/tips unmarshal failed: %v (%s)", err, rec.Body.String())
		}
	}
	return rec.Code, resp
}

func TestTipsPreferencesLifecycleAndRLSIsolation(t *testing.T) {
	adminPool, appPool, userA := openDemoTestDB(t)
	userB := uuid.New()
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DELETE FROM user_preferences WHERE user_id = $1", userB)
	})

	h := NewHandler(appPool, nil, "", nil, nil, nil)

	// 1. Default state for userA before any row exists
	code, resp := doGetTips(t, h, userA)
	if code != http.StatusOK {
		t.Fatalf("expected 200 for default GET, got %d", code)
	}
	if resp.Disabled {
		t.Fatalf("expected disabled=false by default, got true")
	}
	if len(resp.Dismissed) != 0 {
		t.Fatalf("expected dismissed=[] by default, got %v", resp.Dismissed)
	}

	// 2. Dismiss a tip and verify idempotent deduplication
	code, resp = doPatchTips(t, h, userA, `{"dismiss_id":"budget.summary"}`)
	if code != http.StatusOK {
		t.Fatalf("expected 200 on first dismiss, got %d", code)
	}
	if len(resp.Dismissed) != 1 || resp.Dismissed[0] != "budget.summary" {
		t.Fatalf("expected [budget.summary], got %v", resp.Dismissed)
	}

	code, resp = doPatchTips(t, h, userA, `{"dismiss_id":"budget.summary"}`)
	if code != http.StatusOK {
		t.Fatalf("expected 200 on duplicate dismiss, got %d", code)
	}
	if len(resp.Dismissed) != 1 || resp.Dismissed[0] != "budget.summary" {
		t.Fatalf("expected deduplicated [budget.summary], got %v", resp.Dismissed)
	}

	code, resp = doPatchTips(t, h, userA, `{"dismiss_id":"budget.income"}`)
	if code != http.StatusOK {
		t.Fatalf("expected 200 on second tip dismiss, got %d", code)
	}
	if len(resp.Dismissed) != 2 {
		t.Fatalf("expected 2 dismissed tips, got %v", resp.Dismissed)
	}

	// 3. RLS isolation: userB must still see default empty state
	code, respB := doGetTips(t, h, userB)
	if code != http.StatusOK {
		t.Fatalf("expected 200 for userB GET, got %d", code)
	}
	if respB.Disabled || len(respB.Dismissed) != 0 {
		t.Fatalf("expected isolated default state for userB, got %+v", respB)
	}

	// 4. Disable tips for userA; verify userB unaffected
	code, resp = doPatchTips(t, h, userA, `{"disabled":true}`)
	if code != http.StatusOK || !resp.Disabled || len(resp.Dismissed) != 2 {
		t.Fatalf("expected disabled=true with 2 dismissed tips, got code=%d resp=%+v", code, resp)
	}
	_, respB = doGetTips(t, h, userB)
	if respB.Disabled {
		t.Fatalf("userA disabling tips leaked to userB")
	}

	// 5. Reset userA tips
	code, resp = doPatchTips(t, h, userA, `{"reset":true}`)
	if code != http.StatusOK || resp.Disabled || len(resp.Dismissed) != 0 {
		t.Fatalf("expected reset to clear disabled and dismissed, got code=%d resp=%+v", code, resp)
	}
}

func TestTipsPreferencesValidation(t *testing.T) {
	h := NewHandler(nil, nil, "", nil, nil, nil)
	userID := uuid.New()

	if code, _ := doGetTips(t, h, uuid.Nil); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated GET, got %d", code)
	}
	if code, _ := doPatchTips(t, h, uuid.Nil, `{"reset":true}`); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated PATCH, got %d", code)
	}
	if code, _ := doPatchTips(t, h, userID, `{invalid`); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid JSON, got %d", code)
	}
	if code, _ := doPatchTips(t, h, userID, `{}`); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty update, got %d", code)
	}
	tooLong := `{"dismiss_id":"` + strings.Repeat("a", maxTipIDLength+1) + `"}`
	if code, _ := doPatchTips(t, h, userID, tooLong); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for oversized dismiss_id, got %d", code)
	}
}

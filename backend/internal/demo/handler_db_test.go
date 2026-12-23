package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/internal/workspace"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// openDemoTestDB connects with the production role split: DATABASE_URL is a superuser used
// for fixture setup and teardown, TEST_DATABASE_URL is the unprivileged application role
// that every handler runs as, so FORCE ROW LEVEL SECURITY really applies.
func openDemoTestDB(t *testing.T) (adminPool *pgxpool.Pool, appPool *pgxpool.Pool, userID uuid.UUID) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// DATABASE_URL is the privileged role, TEST_DATABASE_URL the application role.
	adminURL := os.Getenv("DATABASE_URL")
	if adminURL == "" {
		adminURL = os.Getenv("TEST_DATABASE_URL")
	}
	if adminURL == "" {
		adminURL = "postgres://postgres:postgres@localhost:5432/budgetdb?sslmode=disable"
	}
	appURL := os.Getenv("TEST_DATABASE_URL")
	if appURL == "" {
		appURL = adminURL
	}

	adminPool, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		t.Skipf("skipping DB integration test (admin pool error): %v", err)
	}
	if err := adminPool.Ping(ctx); err != nil {
		adminPool.Close()
		t.Skipf("skipping DB integration test (postgres unreachable): %v", err)
	}

	appPool, err = pgxpool.New(ctx, appURL)
	if err != nil {
		adminPool.Close()
		t.Skipf("skipping DB integration test (app pool error): %v", err)
	}

	userID = uuid.New()
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = adminPool.Exec(bg, "DELETE FROM user_preferences WHERE user_id = $1", userID)
		_, _ = adminPool.Exec(bg, `
			DELETE FROM workspaces WHERE id IN (
				SELECT workspace_id FROM workspace_members WHERE user_id = $1
			)
		`, userID)
		_, _ = adminPool.Exec(bg, "DELETE FROM workspace_members WHERE user_id = $1", userID)
		adminPool.Close()
		appPool.Close()
	})

	return adminPool, appPool, userID
}

type toggleSettings struct {
	WorkspaceID     uuid.UUID `json:"workspace_id"`
	WorkspaceName   string    `json:"workspace_name"`
	IsDemo          bool      `json:"is_demo"`
	DemoModeEnabled bool      `json:"demo_mode_enabled"`
}

func postToggle(t *testing.T, h *Handler, userID uuid.UUID, enabled bool) (int, toggleSettings) {
	t.Helper()

	body := []byte(`{"enabled":true}`)
	if !enabled {
		body = []byte(`{"enabled":false}`)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/demo/toggle", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	ctx := context.WithValue(req.Context(), middleware.UserIDKey, userID)
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	h.ToggleDemo(rec, req)

	var settings toggleSettings
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &settings); err != nil {
			t.Fatalf("toggle returned 200 but body was not settings JSON: %v (%s)", err, rec.Body.String())
		}
	}
	return rec.Code, settings
}

// TestToggleDemoSeedsSandboxUnderRLS covers enabling demo mode end to end through the
// handler. Toggling drives several statements in one hand-managed transaction, which the
// RLS context must wrap: an unscoped transaction sees no tenant rows and its inserts are
// rejected with "new row violates row-level security policy". The preference also has to be
// written before seeding, because the workspace policies hide a demo workspace until
// demo_mode_enabled is true, and the seed writes are only visible against a workspace the
// caller can already see.
func TestToggleDemoSeedsSandboxUnderRLS(t *testing.T) {
	adminPool, appPool, userID := openDemoTestDB(t)
	ctx := context.Background()

	provisioner := workspace.NewProvisioner()
	h := NewHandler(appPool, testVault(t), "http://127.0.0.1:8080", provisioner, nil, nil)

	if _, err := provisioner.EnsureWorkspaceProvisioned(ctx, appPool, userID); err != nil {
		t.Fatalf("failed to provision real workspace: %v", err)
	}

	status, settings := postToggle(t, h, userID, true)
	if status != http.StatusOK {
		t.Fatalf("toggle on status = %d, want 200", status)
	}
	if !settings.DemoModeEnabled || !settings.IsDemo {
		t.Fatalf("toggle on settings = %+v, want demo mode enabled and an active demo workspace", settings)
	}

	demoID := settings.WorkspaceID

	var demoCount int
	if err := adminPool.QueryRow(ctx, `
		SELECT COUNT(*) FROM workspaces w
		JOIN workspace_members wm ON wm.workspace_id = w.id
		WHERE wm.user_id = $1 AND w.is_demo = TRUE
	`, userID).Scan(&demoCount); err != nil {
		t.Fatalf("failed to count demo workspaces: %v", err)
	}
	if demoCount != 1 {
		t.Fatalf("demo workspaces = %d, want exactly 1", demoCount)
	}

	// The sandbox must actually be seeded, and reachable through the same RLS-scoped
	// resolution every read endpoint uses.
	var categories, accounts int
	err := db.WithWorkspaceTx(ctx, appPool, userID, func(tx pgx.Tx) error {
		activeID, err := db.ActiveWorkspaceID(ctx, tx)
		if err != nil {
			return err
		}
		if activeID != settings.WorkspaceID {
			t.Errorf("active workspace = %s, want the demo workspace %s", activeID, settings.WorkspaceID)
		}
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM categories WHERE workspace_id = $1`, activeID).Scan(&categories); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM accounts WHERE workspace_id = $1`, activeID).Scan(&accounts); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seeded sandbox was not readable through the workspace transaction: %v", err)
	}
	if categories == 0 || accounts == 0 {
		t.Fatalf("seeded sandbox incomplete: categories = %d, accounts = %d, want both non-zero", categories, accounts)
	}

	// Turning demo off returns the user to their real workspace.
	status, settings = postToggle(t, h, userID, false)
	if status != http.StatusOK {
		t.Fatalf("toggle off status = %d, want 200", status)
	}
	if settings.DemoModeEnabled {
		t.Fatalf("toggle off settings = %+v, want demo mode disabled", settings)
	}

	// Turning it back on must reuse the existing sandbox rather than seeding a second one,
	// which only works if the seed path can see a sandbox the preference already exposes.
	status, second := postToggle(t, h, userID, true)
	if status != http.StatusOK {
		t.Fatalf("second toggle on status = %d, want 200", status)
	}
	if !second.IsDemo || !second.DemoModeEnabled {
		t.Fatalf("second toggle settings = %+v, want demo mode enabled on a demo workspace", second)
	}
	if second.WorkspaceID != demoID {
		t.Fatalf("second toggle resolved workspace %s, want the existing sandbox %s", second.WorkspaceID, demoID)
	}
	if err := adminPool.QueryRow(ctx, `
		SELECT COUNT(*) FROM workspaces w
		JOIN workspace_members wm ON wm.workspace_id = w.id
		WHERE wm.user_id = $1 AND w.is_demo = TRUE
	`, userID).Scan(&demoCount); err != nil {
		t.Fatalf("failed to recount demo workspaces: %v", err)
	}
	if demoCount != 1 {
		t.Fatalf("demo workspaces after re-toggle = %d, want still exactly 1", demoCount)
	}
}

// TestResetDemoRebuildsSandboxUnderRLS covers the reset path, which deletes the existing
// sandbox and seeds a replacement in one hand-managed transaction.
func TestResetDemoRebuildsSandboxUnderRLS(t *testing.T) {
	adminPool, appPool, userID := openDemoTestDB(t)
	ctx := context.Background()

	provisioner := workspace.NewProvisioner()
	h := NewHandler(appPool, testVault(t), "http://127.0.0.1:8080", provisioner, nil, nil)
	h.reset = inlineResetStarter{h: h}

	if _, err := provisioner.EnsureWorkspaceProvisioned(ctx, appPool, userID); err != nil {
		t.Fatalf("failed to provision real workspace: %v", err)
	}

	status, first := postToggle(t, h, userID, true)
	if status != http.StatusOK {
		t.Fatalf("toggle on status = %d, want 200", status)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/demo/reset", nil)
	ctx2 := context.WithValue(req.Context(), middleware.UserIDKey, userID)
	rec := httptest.NewRecorder()
	h.ResetDemo(rec, req.WithContext(ctx2))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("reset status = %d, want 202 (body: %s)", rec.Code, rec.Body.String())
	}

	resetSettings := settingsAfterReset(t, h, userID)
	if resetSettings.WorkspaceID == first.WorkspaceID {
		t.Fatalf("reset kept workspace %s, want a freshly seeded sandbox", resetSettings.WorkspaceID)
	}

	var demoCount int
	if err := adminPool.QueryRow(ctx, `
		SELECT COUNT(*) FROM workspaces w
		JOIN workspace_members wm ON wm.workspace_id = w.id
		WHERE wm.user_id = $1 AND w.is_demo = TRUE
	`, userID).Scan(&demoCount); err != nil {
		t.Fatalf("failed to count demo workspaces after reset: %v", err)
	}
	if demoCount != 1 {
		t.Fatalf("demo workspaces after reset = %d, want exactly 1 (the old sandbox should be gone)", demoCount)
	}

	var categories int
	if err := adminPool.QueryRow(ctx, `
		SELECT COUNT(*) FROM categories WHERE workspace_id = $1
	`, resetSettings.WorkspaceID).Scan(&categories); err != nil {
		t.Fatalf("failed to count categories in the reset sandbox: %v", err)
	}
	if categories == 0 {
		t.Fatal("reset sandbox has no seeded categories")
	}
}

func TestGetSettingsExposesSimpleFINSyncStatusAndError(t *testing.T) {
	adminPool, appPool, userID := openDemoTestDB(t)
	ctx := context.Background()

	provisioner := workspace.NewProvisioner()
	h := NewHandler(appPool, testVault(t), "http://127.0.0.1:8080", provisioner, nil, nil)

	prov, err := provisioner.EnsureWorkspaceProvisioned(ctx, appPool, userID)
	if err != nil {
		t.Fatalf("failed to provision workspace: %v", err)
	}

	// Seed a SimpleFIN connection in ERROR state.
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO simplefin_connections (
			workspace_id, encrypted_claim_token, encrypted_access_url,
			last_sync_status, last_sync_error, last_sync_warnings
		)
		VALUES ($1, 'enc-claim', 'enc-access', 'ERROR', 'simplefin auth error (403)', '["Citi needs re-auth"]'::jsonb)
	`, prov.WorkspaceID); err != nil {
		t.Fatalf("failed to seed simplefin_connections: %v", err)
	}

	callSettings := func() SettingsResponse {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
		req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, userID))
		rec := httptest.NewRecorder()
		h.GetSettings(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/settings status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var resp SettingsResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to decode settings response: %v", err)
		}
		return resp
	}

	resp := callSettings()
	if !resp.SimpleFIN.Connected {
		t.Fatal("expected SimpleFIN.Connected = true")
	}
	if resp.SimpleFIN.LastSyncStatus != "ERROR" {
		t.Fatalf("LastSyncStatus = %q, want ERROR", resp.SimpleFIN.LastSyncStatus)
	}
	if resp.SimpleFIN.LastSyncError == nil || *resp.SimpleFIN.LastSyncError != "simplefin auth error (403)" {
		t.Fatalf("LastSyncError = %v, want 'simplefin auth error (403)'", resp.SimpleFIN.LastSyncError)
	}
	if len(resp.SimpleFIN.LastSyncWarnings) != 1 {
		t.Fatalf("LastSyncWarnings = %v, want 1 item", resp.SimpleFIN.LastSyncWarnings)
	}

	// Transition back to OK with cleared error.
	if _, err := adminPool.Exec(ctx, `
		UPDATE simplefin_connections
		SET last_sync_status = 'OK', last_sync_error = NULL, last_sync_warnings = '[]'::jsonb
		WHERE workspace_id = $1
	`, prov.WorkspaceID); err != nil {
		t.Fatalf("failed to update simplefin_connections: %v", err)
	}

	resp2 := callSettings()
	if resp2.SimpleFIN.LastSyncStatus != "OK" {
		t.Fatalf("LastSyncStatus = %q, want OK", resp2.SimpleFIN.LastSyncStatus)
	}
	if resp2.SimpleFIN.LastSyncError != nil {
		t.Fatalf("LastSyncError = %q, want nil", *resp2.SimpleFIN.LastSyncError)
	}
}

// TestGetSettingsFastPathMatchesProvisionedPayload verifies that the middleware fast path
// (WorkspaceContext already resolved by RequireWorkspace, so EnsureWorkspaceProvisioned is
// skipped) returns exactly the payload the provisioned slow path returns.
func TestGetSettingsFastPathMatchesProvisionedPayload(t *testing.T) {
	adminPool, appPool, userID := openDemoTestDB(t)
	ctx := context.Background()

	provisioner := workspace.NewProvisioner()
	h := NewHandler(appPool, testVault(t), "http://127.0.0.1:8080", provisioner, nil, nil)

	prov, err := provisioner.EnsureWorkspaceProvisioned(ctx, appPool, userID)
	if err != nil {
		t.Fatalf("failed to provision workspace: %v", err)
	}

	// Seed a SimpleFIN connection in ERROR state so the status fields carry real values.
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO simplefin_connections (
			workspace_id, encrypted_claim_token, encrypted_access_url,
			last_sync_status, last_sync_error, last_sync_warnings
		)
		VALUES ($1, 'enc-claim', 'enc-access', 'ERROR', 'simplefin auth error (403)', '["Citi needs re-auth"]'::jsonb)
	`, prov.WorkspaceID); err != nil {
		t.Fatalf("failed to seed simplefin_connections: %v", err)
	}

	callSettings := func(withMiddleware bool) SettingsResponse {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
		reqCtx := context.WithValue(req.Context(), middleware.UserIDKey, userID)
		if withMiddleware {
			// Mirror what RequireWorkspace leaves on the request context.
			reqCtx = middleware.WithWorkspaceContext(reqCtx, middleware.WorkspaceContext{
				WorkspaceID: prov.WorkspaceID,
				UserID:      userID,
				Role:        middleware.WorkspaceRole(prov.Role),
				IsDemo:      prov.IsDemo,
			})
			reqCtx = db.WithWorkspaceID(reqCtx, prov.WorkspaceID)
			reqCtx = db.WithVerifiedWorkspaceID(reqCtx, prov.WorkspaceID)
		}
		rec := httptest.NewRecorder()
		h.GetSettings(rec, req.WithContext(reqCtx))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/settings (middleware=%v) status = %d, body = %s", withMiddleware, rec.Code, rec.Body.String())
		}
		var resp SettingsResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to decode settings response: %v", err)
		}
		return resp
	}

	slow := callSettings(false)
	fast := callSettings(true)

	if fast.WorkspaceID != slow.WorkspaceID {
		t.Fatalf("WorkspaceID: fast %s, slow %s", fast.WorkspaceID, slow.WorkspaceID)
	}
	if fast.WorkspaceName != slow.WorkspaceName {
		t.Fatalf("WorkspaceName: fast %q, slow %q", fast.WorkspaceName, slow.WorkspaceName)
	}
	if fast.Role != slow.Role {
		t.Fatalf("Role: fast %q, slow %q", fast.Role, slow.Role)
	}
	if fast.IsDemo != slow.IsDemo {
		t.Fatalf("IsDemo: fast %v, slow %v", fast.IsDemo, slow.IsDemo)
	}
	if fast.DemoModeEnabled != slow.DemoModeEnabled {
		t.Fatalf("DemoModeEnabled: fast %v, slow %v", fast.DemoModeEnabled, slow.DemoModeEnabled)
	}
	if fast.InboundReceiptAlias != slow.InboundReceiptAlias {
		t.Fatalf("InboundReceiptAlias: fast %q, slow %q", fast.InboundReceiptAlias, slow.InboundReceiptAlias)
	}
	if fast.SimpleFIN.Connected != slow.SimpleFIN.Connected {
		t.Fatalf("SimpleFIN.Connected: fast %v, slow %v", fast.SimpleFIN.Connected, slow.SimpleFIN.Connected)
	}
	if fast.SimpleFIN.LastSyncStatus != slow.SimpleFIN.LastSyncStatus {
		t.Fatalf("SimpleFIN.LastSyncStatus: fast %q, slow %q", fast.SimpleFIN.LastSyncStatus, slow.SimpleFIN.LastSyncStatus)
	}
	if fast.SimpleFIN.IsDemoBridge != slow.SimpleFIN.IsDemoBridge {
		t.Fatalf("SimpleFIN.IsDemoBridge: fast %v, slow %v", fast.SimpleFIN.IsDemoBridge, slow.SimpleFIN.IsDemoBridge)
	}
	if (fast.SimpleFIN.LastSyncError == nil) != (slow.SimpleFIN.LastSyncError == nil) ||
		(fast.SimpleFIN.LastSyncError != nil && *fast.SimpleFIN.LastSyncError != *slow.SimpleFIN.LastSyncError) {
		t.Fatalf("SimpleFIN.LastSyncError: fast %v, slow %v", fast.SimpleFIN.LastSyncError, slow.SimpleFIN.LastSyncError)
	}
	if len(fast.SimpleFIN.LastSyncWarnings) != len(slow.SimpleFIN.LastSyncWarnings) {
		t.Fatalf("SimpleFIN.LastSyncWarnings: fast %v, slow %v", fast.SimpleFIN.LastSyncWarnings, slow.SimpleFIN.LastSyncWarnings)
	}
	for i := range slow.SimpleFIN.LastSyncWarnings {
		if fast.SimpleFIN.LastSyncWarnings[i] != slow.SimpleFIN.LastSyncWarnings[i] {
			t.Fatalf("SimpleFIN.LastSyncWarnings[%d]: fast %q, slow %q", i, fast.SimpleFIN.LastSyncWarnings[i], slow.SimpleFIN.LastSyncWarnings[i])
		}
	}
}

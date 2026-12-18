package activities

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/receipts"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/workspace"
	"github.com/ckchessmaster/budget-app/backend/pkg/crypto"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// visionTestVault is a fixed 32-byte key for tests only.
func visionTestVault(t *testing.T) crypto.Vault {
	t.Helper()
	v, err := crypto.NewAESGCMVault(bytes.Repeat([]byte("v"), crypto.AES256KeySize))
	if err != nil {
		t.Fatalf("vault: %v", err)
	}
	return v
}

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

// setReceiptVisionSettings seeds the singleton config row through the
// platform-admin path (the only writer the RLS policies allow) and registers
// a cleanup that restores the disabled default so parallel package runs never
// observe a stale enabled config.
func setReceiptVisionSettings(t *testing.T, adminPool, appPool *pgxpool.Pool, baseURL, model, plainKey string, enabled bool) {
	t.Helper()
	lockReceiptVisionSettings(t, adminPool)
	ctx := context.Background()
	vault := visionTestVault(t)
	var encrypted *string
	if plainKey != "" {
		sealed, err := vault.Encrypt(plainKey)
		if err != nil {
			t.Fatalf("seal key: %v", err)
		}
		encrypted = &sealed
	}
	err := db.WithPlatformAdminTx(ctx, appPool, func(tx pgx.Tx) error {
		_, uErr := tx.Exec(ctx, `
			UPDATE receipt_vision_settings
			SET enabled = $1, base_url = $2, model = $3, encrypted_api_key = $4, timeout_seconds = 30
			WHERE id = 1
		`, enabled, baseURL, model, encrypted)
		return uErr
	})
	if err != nil {
		t.Fatalf("seed vision settings: %v", err)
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
}

// seedVisionReceiptWorkspace creates a user, workspace, and an UPLOAD receipt
// with one image attachment, mirroring the upload flow the worker parses.
// platform_users is written through the superuser pool, matching the existing
// receipt activity tests.
func seedVisionReceiptWorkspace(t *testing.T, adminPool, appPool *pgxpool.Pool) (userID, wsID, receiptID uuid.UUID) {
	t.Helper()
	ctx := context.Background()

	userID = uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'Vision Rcpt User', TRUE)
	`, userID, "rcpt-vision-"+userID.String()[:8]+"@example.com"); err != nil {
		t.Fatal(err)
	}
	prov := workspace.NewProvisioner()
	wsRes, err := prov.EnsureWorkspaceProvisioned(ctx, appPool, userID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = adminPool.Exec(bg, "DELETE FROM workspaces WHERE id = $1", wsRes.WorkspaceID)
		_, _ = adminPool.Exec(bg, "DELETE FROM platform_users WHERE user_id = $1", userID)
	})

	scopedCtx := db.WithWorkspaceID(ctx, wsRes.WorkspaceID)
	err = db.WithWorkspaceTx(scopedCtx, appPool, userID, func(tx pgx.Tx) error {
		if qErr := tx.QueryRow(scopedCtx, `
			INSERT INTO receipts (workspace_id, merchant_name, status, source, sender_email)
			VALUES ($1, '', 'UNMATCHED', 'UPLOAD', 'upload@local')
			RETURNING id
		`, wsRes.WorkspaceID).Scan(&receiptID); qErr != nil {
			return qErr
		}
		_, aErr := tx.Exec(scopedCtx, `
			INSERT INTO receipt_attachments (workspace_id, receipt_id, filename, content_type, data, size_bytes)
			VALUES ($1, $2, 'slip.jpg', 'image/jpeg', $3, 3)
		`, wsRes.WorkspaceID, receiptID, []byte("jpg"))
		return aErr
	})
	if err != nil {
		t.Fatalf("seed receipt: %v", err)
	}
	return userID, wsRes.WorkspaceID, receiptID
}

func queryReceiptParseState(t *testing.T, appPool *pgxpool.Pool, userID, wsID, receiptID uuid.UUID) (parseMethod string, parseWarnings []string, total string) {
	t.Helper()
	scopedCtx := db.WithWorkspaceID(context.Background(), wsID)
	err := db.WithWorkspaceTx(scopedCtx, appPool, userID, func(tx pgx.Tx) error {
		return tx.QueryRow(scopedCtx, `
			SELECT COALESCE(parse_method, ''), parse_warnings, COALESCE(total_amount::text, '')
			FROM receipts WHERE id = $1
		`, receiptID).Scan(&parseMethod, &parseWarnings, &total)
	})
	if err != nil {
		t.Fatalf("query parse state: %v", err)
	}
	return parseMethod, parseWarnings, total
}

// TestParseReceiptActivity_VisionSuccess_Path verifies the full worker path:
// enabled config is loaded and decrypted, the OpenAI-compatible endpoint is
// tried first, and its structured result is persisted with parse_method
// "vision_llm" and an empty warnings array.
func TestParseReceiptActivity_VisionSuccessPath(t *testing.T) {
	adminPool, appPool := openReceiptActivityTestPools(t)
	ctx := context.Background()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer vision-test-key" {
			t.Errorf("Authorization = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"merchant\":\"Vision Mart\",\"order_date\":\"2026-12-17\",\"subtotal\":9.99,\"tax_amount\":0,\"total_amount\":9.99,\"line_items\":[{\"description\":\"TEST ITEM\",\"amount\":9.99,\"quantity\":1}],\"tenders\":[{\"type\":\"card\",\"amount\":9.99}]}"}}]}`)
	}))
	defer server.Close()

	setReceiptVisionSettings(t, adminPool, appPool, server.URL, "qwen-vl-test", "vision-test-key", true)
	userID, wsID, receiptID := seedVisionReceiptWorkspace(t, adminPool, appPool)

	vault := visionTestVault(t)
	acts := &ReceiptActivities{
		Pool:      appPool,
		Vault:     vault,
		Extractor: &stubReceiptExtractor{text: "garbage ocr", method: "ocr_image"},
	}
	if err := acts.ParseReceiptActivity(ctx, ReceiptActivityInput{
		SyncScope: syncScopeFor(userID, wsID),
		ReceiptID: receiptID,
	}); err != nil {
		t.Fatalf("ParseReceiptActivity failed: %v", err)
	}

	parseMethod, warnings, total := queryReceiptParseState(t, appPool, userID, wsID, receiptID)
	if parseMethod != "vision_llm" {
		t.Fatalf("parse_method = %q, want vision_llm", parseMethod)
	}
	if !strings.HasPrefix(total, "9.99") {
		t.Fatalf("total_amount = %q, want 9.99", total)
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", warnings)
	}
}

// TestParseReceiptActivity_VisionFailureFallsBackToLocalOCR verifies that a
// failing vision endpoint degrades to the local extractor and records a
// fallback warning on the receipt instead of losing the parse.
func TestParseReceiptActivity_VisionFailureFallsBackToLocalOCR(t *testing.T) {
	adminPool, appPool := openReceiptActivityTestPools(t)
	ctx := context.Background()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"error":{"message":"model overloaded"}}`)
	}))
	defer server.Close()

	setReceiptVisionSettings(t, adminPool, appPool, server.URL, "qwen-vl-test", "", true)
	userID, wsID, receiptID := seedVisionReceiptWorkspace(t, adminPool, appPool)

	ext := &stubReceiptExtractor{
		text:   "Corner Bakery\n2026-12-15\nCoffee $4.50\nTotal $4.50",
		method: "ocr_image",
	}
	acts := &ReceiptActivities{
		Pool:      appPool,
		Vault:     visionTestVault(t),
		Extractor: ext,
	}
	if err := acts.ParseReceiptActivity(ctx, ReceiptActivityInput{
		SyncScope: syncScopeFor(userID, wsID),
		ReceiptID: receiptID,
	}); err != nil {
		t.Fatalf("ParseReceiptActivity failed: %v", err)
	}
	if ext.calls != 1 {
		t.Fatalf("expected 1 local OCR call after vision failure, got %d", ext.calls)
	}

	parseMethod, warnings, _ := queryReceiptParseState(t, appPool, userID, wsID, receiptID)
	if parseMethod != "ocr_image" {
		t.Fatalf("parse_method = %q, want ocr_image (local fallback)", parseMethod)
	}
	foundFallback := false
	for _, wmsg := range warnings {
		if strings.Contains(wmsg, "vision extraction unavailable") {
			foundFallback = true
		}
		// The persisted warning must carry only the fixed classifier token —
		// never the upstream error body or transport details, which can contain
		// endpoint URLs and provider text visible to workspace users.
		if strings.Contains(wmsg, "model overloaded") || strings.Contains(wmsg, server.URL) {
			t.Fatalf("unredacted upstream error persisted to parse_warnings: %q", wmsg)
		}
	}
	if !foundFallback {
		t.Fatalf("expected a vision-fallback warning, got %v", warnings)
	}
	var sawToken bool
	for _, wmsg := range warnings {
		if strings.Contains(wmsg, "extraction_failed") {
			sawToken = true
		}
	}
	if !sawToken {
		t.Fatalf("expected the fallback warning to carry the extraction_failed token, got %v", warnings)
	}
}

// TestLoadVisionConfigTx_DecryptsKey checks the loader end to end: the sealed
// key comes back in memory, an undecryptable key degrades to keyless rather
// than failing the receipt, and Configured() reflects enablement.
func TestLoadVisionConfigTx_DecryptsKey(t *testing.T) {
	adminPool, appPool := openReceiptActivityTestPools(t)
	lockReceiptVisionSettings(t, adminPool)
	ctx := context.Background()
	vault := visionTestVault(t)

	sealed, err := vault.Encrypt("stored-secret")
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	err = db.WithPlatformAdminTx(ctx, appPool, func(tx pgx.Tx) error {
		_, uErr := tx.Exec(ctx, `
			UPDATE receipt_vision_settings
			SET enabled = TRUE, base_url = 'https://vision.example.test/v1', model = 'm', encrypted_api_key = $1
			WHERE id = 1
		`, sealed)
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

	var cfg *receipts.VisionConfig
	err = db.WithPlatformAdminTx(ctx, appPool, func(tx pgx.Tx) error {
		c, lErr := receipts.LoadVisionConfigTx(ctx, tx, vault)
		cfg = c
		return lErr
	})
	if err != nil {
		t.Fatalf("LoadVisionConfigTx: %v", err)
	}
	if !cfg.Configured() {
		t.Fatalf("expected configured vision, got %+v", cfg)
	}
	if cfg.APIKey != "stored-secret" {
		t.Fatalf("APIKey not decrypted correctly")
	}
	if !cfg.HasAPIKey {
		t.Fatal("HasAPIKey = false")
	}

	// A corrupt ciphertext must degrade to keyless, not fail.
	err = db.WithPlatformAdminTx(ctx, appPool, func(tx pgx.Tx) error {
		_, uErr := tx.Exec(ctx, `
			UPDATE receipt_vision_settings SET encrypted_api_key = 'not-valid-cipher' WHERE id = 1
		`)
		return uErr
	})
	if err != nil {
		t.Fatalf("corrupt seed: %v", err)
	}
	err = db.WithPlatformAdminTx(ctx, appPool, func(tx pgx.Tx) error {
		c, lErr := receipts.LoadVisionConfigTx(ctx, tx, vault)
		if lErr != nil {
			return lErr
		}
		if c.APIKey != "" || !c.Configured() {
			t.Fatalf("corrupt key should degrade to keyless-but-configured: %+v", c)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("corrupt-key load: %v", err)
	}
}

func syncScopeFor(userID, wsID uuid.UUID) temporalinternal.SyncScope {
	return temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID}
}

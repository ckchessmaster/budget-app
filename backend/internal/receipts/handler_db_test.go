package receipts

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/internal/workspace"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func openReceiptsTestPools(t *testing.T) (*pgxpool.Pool, *pgxpool.Pool) {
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
		t.Skipf("skipping receipts db test: %v", err)
	}
	if err := adminPool.Ping(ctx); err != nil {
		adminPool.Close()
		t.Skipf("skipping receipts db test: %v", err)
	}
	appPool, err := pgxpool.New(ctx, appURL)
	if err != nil {
		adminPool.Close()
		t.Skipf("skipping receipts db test: %v", err)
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

func TestReceiptWebhook_Verification_And_Settings_RLS(t *testing.T) {
	adminPool, appPool := openReceiptsTestPools(t)
	ctx := context.Background()

	u1, u2, uReadOnly := uuid.New(), uuid.New(), uuid.New()
	_, err := adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'Owner 1', TRUE),
		       ($3, $4, 'Owner 2', TRUE),
		       ($5, $6, 'Viewer', TRUE)
	`, u1, "rcpt-u1-"+u1.String()[:8]+"@example.com",
		u2, "rcpt-u2-"+u2.String()[:8]+"@example.com",
		uReadOnly, "rcpt-ro-"+uReadOnly.String()[:8]+"@example.com")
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

	if _, err := adminPool.Exec(ctx, `
		INSERT INTO workspace_members (workspace_id, user_id, role)
		VALUES ($1, $2, 'read_only')
	`, ws1Res.WorkspaceID, uReadOnly); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		bg := context.Background()
		_, _ = adminPool.Exec(bg, "DELETE FROM workspaces WHERE id IN ($1, $2)", ws1Res.WorkspaceID, ws2Res.WorkspaceID)
		_, _ = adminPool.Exec(bg, "DELETE FROM platform_users WHERE user_id IN ($1, $2, $3)", u1, u2, uReadOnly)
	})

	disabledHandler := NewHandler(appPool, Config{Enabled: false, Domain: "receipts.live.test"})
	h := NewHandler(appPool, Config{
		Enabled:       true,
		WebhookSecret: "testsecret123",
		Domain:        "receipts.live.test",
	})

	// 1. Disabled handler returns 503 for webhook.
	{
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/receipts", bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		disabledHandler.HandleInboundWebhook(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 when disabled, got %d: %s", rec.Code, rec.Body.String())
		}
	}

	// 2. Invalid secret returns 401.
	{
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/receipts", bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Webhook-Secret", "badsecret")
		rec := httptest.NewRecorder()
		h.HandleInboundWebhook(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 on invalid secret, got %d: %s", rec.Code, rec.Body.String())
		}
	}

	// 3. Unknown alias returns 202 ignored without creating rows.
	{
		body, _ := json.Marshal(InboundEmailWebhookPayload{
			From:      "auto-confirm@amazon.com",
			To:        "w_00000000@receipts.live.test",
			Subject:   "Order",
			MessageID: "<unknown-1>",
			RawText:   "Order",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/receipts", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Webhook-Secret", "testsecret123")
		rec := httptest.NewRecorder()
		h.HandleInboundWebhook(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("expected 202 for unknown alias, got %d: %s", rec.Code, rec.Body.String())
		}
	}

	// 4. JSON inbound receipt email creates UNMATCHED row and deduplicates repeat Message-ID.
	ws1Local := ExtractAliasLocalPart(ws1Res.InboundReceiptMail)
	if ws1Local == "" {
		t.Fatalf("expected valid local part from %q", ws1Res.InboundReceiptMail)
	}
	targetAddr := ws1Local + "@receipts.live.test"
	{
		body, _ := json.Marshal(InboundEmailWebhookPayload{
			From:      "auto-confirm@amazon.com",
			To:        targetAddr,
			Subject:   "Your Amazon.com order #112-4019283-1928301",
			MessageID: "<amz-112-4019283@amazon.com>",
			RawHTML:   "<p>Total: $54.20</p>",
			RawText:   "Total: $54.20",
		})
		for attempt := 0; attempt < 2; attempt++ {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/receipts", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Webhook-Secret", "testsecret123")
			rec := httptest.NewRecorder()
			h.HandleInboundWebhook(rec, req)
			if rec.Code != http.StatusAccepted {
				t.Fatalf("attempt %d: expected 202, got %d: %s", attempt, rec.Code, rec.Body.String())
			}
			var resp map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			wantDup := attempt == 1
			if resp["duplicate"] != wantDup {
				t.Fatalf("attempt %d: duplicate=%v, want %v", attempt, resp["duplicate"], wantDup)
			}
		}

		var count int
		if err := adminPool.QueryRow(ctx, `
			SELECT COUNT(*) FROM receipts WHERE workspace_id = $1 AND status = 'UNMATCHED'
		`, ws1Res.WorkspaceID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("expected exactly 1 UNMATCHED receipt after idempotent retry, got %d", count)
		}
	}

	// 5. Raw RFC 822 MIME email with PDF attachment stores receipt + receipt_attachments under FORCE RLS.
	{
		pdfB64 := base64.StdEncoding.EncodeToString([]byte("%PDF-1.4\nReceipt Total $19.99"))
		rawMIME := strings.Join([]string{
			"From: orders@target.com",
			"To: " + targetAddr,
			"Subject: Target Order",
			"Message-ID: <target-mime-1@target.com>",
			"MIME-Version: 1.0",
			"Content-Type: multipart/mixed; boundary=\"B\"",
			"",
			"--B",
			"Content-Type: text/plain",
			"",
			"Total $19.99",
			"--B",
			"Content-Type: application/pdf",
			"Content-Disposition: attachment; filename=\"target.pdf\"",
			"Content-Transfer-Encoding: base64",
			"",
			pdfB64,
			"--B--",
		}, "\r\n")

		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/receipts", strings.NewReader(rawMIME))
		req.Header.Set("Content-Type", "message/rfc822")
		req.Header.Set("X-Webhook-Secret", "testsecret123")
		req.Header.Set("X-Envelope-From", "orders@target.com")
		req.Header.Set("X-Envelope-To", targetAddr)
		rec := httptest.NewRecorder()
		h.HandleInboundWebhook(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("expected 202 for raw MIME webhook, got %d: %s", rec.Code, rec.Body.String())
		}

		var attCount int
		if err := adminPool.QueryRow(ctx, `
			SELECT COUNT(*) FROM receipt_attachments WHERE workspace_id = $1 AND filename = 'target.pdf'
		`, ws1Res.WorkspaceID).Scan(&attCount); err != nil {
			t.Fatal(err)
		}
		if attCount != 1 {
			t.Fatalf("expected 1 receipt_attachment row, got %d", attCount)
		}
	}

	const wantVerifyLink = "https://mail-settings.google.com/mail/vf-48291038"
	// 6. Gmail auto-forward verification interceptor updates workspace_settings & marks HANDLED_SYSTEM.
	{
		body, _ := json.Marshal(InboundEmailWebhookPayload{
			From:      "Gmail Team <forwarding-noreply@google.com>",
			To:        targetAddr,
			Subject:   "Gmail Forwarding Confirmation - Receive Mail from test@gmail.com",
			MessageID: "<gmail-verify-1@google.com>",
			RawText:   "Confirmation code: 48291038\nPlease confirm forwarding: " + wantVerifyLink,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/receipts", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Webhook-Secret", "testsecret123")
		rec := httptest.NewRecorder()
		h.HandleInboundWebhook(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("expected 202 for Gmail verification email, got %d: %s", rec.Code, rec.Body.String())
		}

		var handledCount int
		if err := adminPool.QueryRow(ctx, `
			SELECT COUNT(*) FROM receipts WHERE workspace_id = $1 AND status = 'HANDLED_SYSTEM'
		`, ws1Res.WorkspaceID).Scan(&handledCount); err != nil {
			t.Fatal(err)
		}
		if handledCount != 1 {
			t.Fatalf("expected 1 HANDLED_SYSTEM receipt, got %d", handledCount)
		}
	}

	// 7. Workspace routes: dynamic domain formatting, verification code visibility, cross-tenant isolation, and read_only RBAC.
	r := chi.NewRouter()
	r.Group(func(ws chi.Router) {
		ws.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				uidStr := r.Header.Get("X-Test-User")
				uid, parseErr := uuid.Parse(uidStr)
				if parseErr != nil {
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				next.ServeHTTP(w, r.WithContext(withUserCtx(r.Context(), uid)))
			})
		})
		ws.Use(middleware.RequireWorkspace(appPool, prov))
		RegisterWorkspaceRoutes(ws, h)
	})

	// Owner 1 sees formatted alias with live domain and verification code "48291038".
	{
		req := httptest.NewRequest(http.MethodGet, "/api/v1/workspace/receipt-settings", nil)
		req.Header.Set("X-Test-User", u1.String())
		req.Header.Set("X-Workspace-ID", ws1Res.WorkspaceID.String())
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET receipt-settings failed: %d %s", rec.Code, rec.Body.String())
		}
		var dto ReceiptSettingsDTO
		if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
			t.Fatal(err)
		}
		if !dto.Enabled || dto.InboundEmailAlias != targetAddr {
			t.Fatalf("unexpected settings DTO: %+v (want alias %q)", dto, targetAddr)
		}
		if dto.LatestVerificationCode == nil || *dto.LatestVerificationCode != "48291038" {
			t.Fatalf("expected verification code 48291038, got %+v", dto.LatestVerificationCode)
		}
		if dto.LatestVerificationLink == nil || *dto.LatestVerificationLink != wantVerifyLink {
			t.Fatalf("expected verification link %q, got %+v", wantVerifyLink, dto.LatestVerificationLink)
		}
	}

	// Owner 2 in ws2 sees nil verification code and link (cross-tenant RLS isolation).
	{
		req := httptest.NewRequest(http.MethodGet, "/api/v1/workspace/receipt-settings", nil)
		req.Header.Set("X-Test-User", u2.String())
		req.Header.Set("X-Workspace-ID", ws2Res.WorkspaceID.String())
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("ws2 GET receipt-settings failed: %d %s", rec.Code, rec.Body.String())
		}
		var dto ReceiptSettingsDTO
		if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
			t.Fatal(err)
		}
		if dto.LatestVerificationCode != nil || dto.LatestVerificationLink != nil {
			t.Fatalf("cross-tenant leak: ws2 saw code=%v link=%v", dto.LatestVerificationCode, dto.LatestVerificationLink)
		}
	}

	// read_only member can GET settings, but POST dismiss-verification returns 403.
	{
		getReq := httptest.NewRequest(http.MethodGet, "/api/v1/workspace/receipt-settings", nil)
		getReq.Header.Set("X-Test-User", uReadOnly.String())
		getReq.Header.Set("X-Workspace-ID", ws1Res.WorkspaceID.String())
		getRec := httptest.NewRecorder()
		r.ServeHTTP(getRec, getReq)
		if getRec.Code != http.StatusOK {
			t.Fatalf("read_only GET receipt-settings expected 200, got %d", getRec.Code)
		}

		postReq := httptest.NewRequest(http.MethodPost, "/api/v1/workspace/receipt-settings/dismiss-verification", nil)
		postReq.Header.Set("X-Test-User", uReadOnly.String())
		postReq.Header.Set("X-Workspace-ID", ws1Res.WorkspaceID.String())
		postRec := httptest.NewRecorder()
		r.ServeHTTP(postRec, postReq)
		if postRec.Code != http.StatusForbidden {
			t.Fatalf("read_only POST dismiss-verification expected 403, got %d", postRec.Code)
		}
	}

	// Owner 1 dismisses verification info, and subsequent GET hides both code and link.
	{
		postReq := httptest.NewRequest(http.MethodPost, "/api/v1/workspace/receipt-settings/dismiss-verification", nil)
		postReq.Header.Set("X-Test-User", u1.String())
		postReq.Header.Set("X-Workspace-ID", ws1Res.WorkspaceID.String())
		postRec := httptest.NewRecorder()
		r.ServeHTTP(postRec, postReq)
		if postRec.Code != http.StatusNoContent {
			t.Fatalf("owner POST dismiss-verification expected 204, got %d: %s", postRec.Code, postRec.Body.String())
		}

		getReq := httptest.NewRequest(http.MethodGet, "/api/v1/workspace/receipt-settings", nil)
		getReq.Header.Set("X-Test-User", u1.String())
		getReq.Header.Set("X-Workspace-ID", ws1Res.WorkspaceID.String())
		getRec := httptest.NewRecorder()
		r.ServeHTTP(getRec, getReq)
		var dto ReceiptSettingsDTO
		if err := json.Unmarshal(getRec.Body.Bytes(), &dto); err != nil {
			t.Fatal(err)
		}
		if dto.LatestVerificationCode != nil || dto.LatestVerificationLink != nil {
			t.Fatalf("expected nil verification code/link after dismiss, got code=%v link=%v", dto.LatestVerificationCode, dto.LatestVerificationLink)
		}
	}

	// Link-only verification email (no numeric code) resurfaces the clickable link cleanly.
	{
		const linkOnly = "https://mail-settings.google.com/mail/vf-link-only-xyz"
		body, _ := json.Marshal(InboundEmailWebhookPayload{
			From:      "forwarding-noreply@google.com",
			To:        targetAddr,
			Subject:   "Gmail Forwarding Confirmation",
			MessageID: "<gmail-verify-link-only@google.com>",
			RawHTML:   `<p>Click <a href="` + linkOnly + `">here</a> to confirm forwarding.</p>`,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/receipts", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Webhook-Secret", "testsecret123")
		rec := httptest.NewRecorder()
		h.HandleInboundWebhook(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("expected 202 for link-only email, got %d: %s", rec.Code, rec.Body.String())
		}

		getReq := httptest.NewRequest(http.MethodGet, "/api/v1/workspace/receipt-settings", nil)
		getReq.Header.Set("X-Test-User", u1.String())
		getReq.Header.Set("X-Workspace-ID", ws1Res.WorkspaceID.String())
		getRec := httptest.NewRecorder()
		r.ServeHTTP(getRec, getReq)
		var dto ReceiptSettingsDTO
		if err := json.Unmarshal(getRec.Body.Bytes(), &dto); err != nil {
			t.Fatal(err)
		}
		if dto.LatestVerificationCode != nil {
			t.Fatalf("expected nil code when link-only email replaces old code, got %q", *dto.LatestVerificationCode)
		}
		if dto.LatestVerificationLink == nil || *dto.LatestVerificationLink != linkOnly {
			t.Fatalf("expected verification link %q, got %v", linkOnly, dto.LatestVerificationLink)
		}
	}
}

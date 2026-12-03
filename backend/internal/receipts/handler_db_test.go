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

func TestReceiptRawContent_Flags_RBAC_And_RLS(t *testing.T) {
	adminPool, appPool := openReceiptsTestPools(t)
	ctx := context.Background()

	u1, u2, uReadOnly := uuid.New(), uuid.New(), uuid.New()
	_, err := adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'Owner 1', TRUE),
		       ($3, $4, 'Owner 2', TRUE),
		       ($5, $6, 'Viewer', TRUE)
	`, u1, "raw-u1-"+u1.String()[:8]+"@example.com",
		u2, "raw-u2-"+u2.String()[:8]+"@example.com",
		uReadOnly, "raw-ro-"+uReadOnly.String()[:8]+"@example.com")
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

	h := NewHandler(appPool, Config{
		Enabled:       true,
		WebhookSecret: "testsecret123",
		Domain:        "receipts.live.test",
	})

	r := chi.NewRouter()
	r.Group(func(ws chi.Router) {
		ws.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				uid, parseErr := uuid.Parse(r.Header.Get("X-Test-User"))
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

	doReq := func(user uuid.UUID, wsID uuid.UUID, method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-User", user.String())
		req.Header.Set("X-Workspace-ID", wsID.String())
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// Receipt with both raw_html and raw_text
	recBoth := doReq(u1, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts", map[string]any{
		"sender_email": "orders@store.example",
		"subject":      "Order #42",
		"raw_html":     "<html><body><p>Store Total: $42.50</p></body></html>",
		"raw_text":     "Store Total: $42.50",
	})
	if recBoth.Code != http.StatusCreated {
		t.Fatalf("create both expected 201, got %d: %s", recBoth.Code, recBoth.Body.String())
	}
	var dtoBoth ReceiptDetailDTO
	if err := json.Unmarshal(recBoth.Body.Bytes(), &dtoBoth); err != nil {
		t.Fatal(err)
	}

	// Receipt with only raw_text
	recTextOnly := doReq(u1, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts", map[string]any{
		"sender_email": "receipts@coffee.example",
		"subject":      "Coffee Receipt",
		"raw_text":     "Coffee Total: $6.75",
	})
	if recTextOnly.Code != http.StatusCreated {
		t.Fatalf("create text-only expected 201, got %d: %s", recTextOnly.Code, recTextOnly.Body.String())
	}
	var dtoTextOnly ReceiptDetailDTO
	if err := json.Unmarshal(recTextOnly.Body.Bytes(), &dtoTextOnly); err != nil {
		t.Fatal(err)
	}

	// Manual receipt with neither raw_html nor raw_text
	recManual := doReq(u1, ws1Res.WorkspaceID, http.MethodPost, "/api/v1/receipts", map[string]any{
		"merchant_name": "Local Bakery",
		"total_amount":  "12.00",
	})
	if recManual.Code != http.StatusCreated {
		t.Fatalf("create manual expected 201, got %d: %s", recManual.Code, recManual.Body.String())
	}
	var dtoManual ReceiptDetailDTO
	if err := json.Unmarshal(recManual.Body.Bytes(), &dtoManual); err != nil {
		t.Fatal(err)
	}

	// 1. Verify has_raw_html / has_raw_text on GET /api/v1/receipts/{id}
	if !dtoBoth.HasRawHTML || !dtoBoth.HasRawText {
		t.Fatalf("expected dtoBoth has_raw_html=true, has_raw_text=true; got %v, %v", dtoBoth.HasRawHTML, dtoBoth.HasRawText)
	}
	if dtoTextOnly.HasRawHTML || !dtoTextOnly.HasRawText {
		t.Fatalf("expected dtoTextOnly has_raw_html=false, has_raw_text=true; got %v, %v", dtoTextOnly.HasRawHTML, dtoTextOnly.HasRawText)
	}
	if dtoManual.HasRawHTML || dtoManual.HasRawText {
		t.Fatalf("expected dtoManual has_raw_html=false, has_raw_text=false; got %v, %v", dtoManual.HasRawHTML, dtoManual.HasRawText)
	}

	getRec := doReq(u1, ws1Res.WorkspaceID, http.MethodGet, "/api/v1/receipts/"+dtoBoth.ID.String(), nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET receipt expected 200, got %d: %s", getRec.Code, getRec.Body.String())
	}
	var fetchedDetail ReceiptDetailDTO
	if err := json.Unmarshal(getRec.Body.Bytes(), &fetchedDetail); err != nil {
		t.Fatal(err)
	}
	if !fetchedDetail.HasRawHTML || !fetchedDetail.HasRawText {
		t.Fatalf("GET detail expected has_raw_html=true, has_raw_text=true; got %v, %v", fetchedDetail.HasRawHTML, fetchedDetail.HasRawText)
	}

	// 2. Verify has_raw_html / has_raw_text on GET /api/v1/receipts list (and raw fields omitted)
	listRec := doReq(u1, ws1Res.WorkspaceID, http.MethodGet, "/api/v1/receipts", nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET list expected 200, got %d: %s", listRec.Code, listRec.Body.String())
	}
	if strings.Contains(listRec.Body.String(), `"raw_html"`) || strings.Contains(listRec.Body.String(), `"raw_text"`) {
		t.Fatalf("list response must not include full raw_html/raw_text fields: %s", listRec.Body.String())
	}
	var listResp ReceiptListResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	byID := make(map[uuid.UUID]ReceiptDetailDTO, len(listResp.Items))
	for _, it := range listResp.Items {
		byID[it.ID] = it
	}
	if got, ok := byID[dtoBoth.ID]; !ok || !got.HasRawHTML || !got.HasRawText {
		t.Fatalf("list item both unexpected: ok=%v item=%+v", ok, got)
	}
	if got, ok := byID[dtoTextOnly.ID]; !ok || got.HasRawHTML || !got.HasRawText {
		t.Fatalf("list item text-only unexpected: ok=%v item=%+v", ok, got)
	}
	if got, ok := byID[dtoManual.ID]; !ok || got.HasRawHTML || got.HasRawText {
		t.Fatalf("list item manual unexpected: ok=%v item=%+v", ok, got)
	}

	// 3. GET /api/v1/receipts/{id}/raw returns raw_html, raw_text, subject, sender_email, created_at for owner and read_only member
	for _, tc := range []struct {
		name string
		user uuid.UUID
	}{
		{name: "owner", user: u1},
		{name: "read_only", user: uReadOnly},
	} {
		rawRec := doReq(tc.user, ws1Res.WorkspaceID, http.MethodGet, "/api/v1/receipts/"+dtoBoth.ID.String()+"/raw", nil)
		if rawRec.Code != http.StatusOK {
			t.Fatalf("%s GET /raw expected 200, got %d: %s", tc.name, rawRec.Code, rawRec.Body.String())
		}
		var rawDTO ReceiptRawContentDTO
		if err := json.Unmarshal(rawRec.Body.Bytes(), &rawDTO); err != nil {
			t.Fatal(err)
		}
		if rawDTO.ID != dtoBoth.ID {
			t.Fatalf("%s id=%s, want %s", tc.name, rawDTO.ID, dtoBoth.ID)
		}
		if rawDTO.Subject == nil || *rawDTO.Subject != "Order #42" {
			t.Fatalf("%s subject=%v, want Order #42", tc.name, rawDTO.Subject)
		}
		if rawDTO.SenderEmail != "orders@store.example" {
			t.Fatalf("%s sender_email=%q, want orders@store.example", tc.name, rawDTO.SenderEmail)
		}
		if rawDTO.RawHTML == nil || *rawDTO.RawHTML != "<html><body><p>Store Total: $42.50</p></body></html>" {
			t.Fatalf("%s raw_html=%v", tc.name, rawDTO.RawHTML)
		}
		if rawDTO.RawText == nil || *rawDTO.RawText != "Store Total: $42.50" {
			t.Fatalf("%s raw_text=%v", tc.name, rawDTO.RawText)
		}
		if rawDTO.CreatedAt.IsZero() {
			t.Fatalf("%s expected non-zero created_at", tc.name)
		}
	}

	// Manual receipt /raw returns nil raw_html and raw_text
	manualRawRec := doReq(u1, ws1Res.WorkspaceID, http.MethodGet, "/api/v1/receipts/"+dtoManual.ID.String()+"/raw", nil)
	if manualRawRec.Code != http.StatusOK {
		t.Fatalf("manual GET /raw expected 200, got %d: %s", manualRawRec.Code, manualRawRec.Body.String())
	}
	var manualRawDTO ReceiptRawContentDTO
	if err := json.Unmarshal(manualRawRec.Body.Bytes(), &manualRawDTO); err != nil {
		t.Fatal(err)
	}
	if manualRawDTO.RawHTML != nil || manualRawDTO.RawText != nil {
		t.Fatalf("expected nil raw_html/raw_text for manual receipt, got html=%v text=%v", manualRawDTO.RawHTML, manualRawDTO.RawText)
	}

	// 4. Cross-workspace isolation returns 404, non-existent UUID returns 404, invalid UUID returns 400
	xTenantRec := doReq(u2, ws2Res.WorkspaceID, http.MethodGet, "/api/v1/receipts/"+dtoBoth.ID.String()+"/raw", nil)
	if xTenantRec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant GET /raw expected 404, got %d: %s", xTenantRec.Code, xTenantRec.Body.String())
	}

	missingRec := doReq(u1, ws1Res.WorkspaceID, http.MethodGet, "/api/v1/receipts/"+uuid.New().String()+"/raw", nil)
	if missingRec.Code != http.StatusNotFound {
		t.Fatalf("missing receipt GET /raw expected 404, got %d: %s", missingRec.Code, missingRec.Body.String())
	}

	invalidRec := doReq(u1, ws1Res.WorkspaceID, http.MethodGet, "/api/v1/receipts/not-a-uuid/raw", nil)
	if invalidRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid UUID GET /raw expected 400, got %d: %s", invalidRec.Code, invalidRec.Body.String())
	}
}

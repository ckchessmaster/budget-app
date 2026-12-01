package receipts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"github.com/ckchessmaster/budget-app/backend/internal/categorization"
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/internal/receipts/parser"
	"github.com/ckchessmaster/budget-app/backend/internal/workspace"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type stubDocExtractor struct {
	text   string
	method string
	err    error
}

func (s *stubDocExtractor) ExtractText(_ context.Context, _ string, _ []byte) (string, string, error) {
	if s.err != nil {
		return "", "", s.err
	}
	return s.text, s.method, nil
}

func buildMultipartUpload(t *testing.T, fieldName, filename, contentType string, data []byte, fields map[string]string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, fieldName, filename))
	h.Set("Content-Type", contentType)
	part, err := mw.CreatePart(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, mw.FormDataContentType()
}

func TestReceiptUpload_CRUD_Attachments_And_RLS(t *testing.T) {
	adminPool, appPool := openReceiptsTestPools(t)
	ctx := context.Background()

	u1, u2, uReadOnly := uuid.New(), uuid.New(), uuid.New()
	_, err := adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'Owner 1', TRUE),
		       ($3, $4, 'Owner 2', TRUE),
		       ($5, $6, 'Viewer', TRUE)
	`, u1, "crud-u1-"+u1.String()[:8]+"@example.com",
		u2, "crud-u2-"+u2.String()[:8]+"@example.com",
		uReadOnly, "crud-ro-"+uReadOnly.String()[:8]+"@example.com")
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

	// Seed a category and categorization rule in ws1 so UploadReceipt suggests it.
	var groceriesCatID uuid.UUID
	err = db.WithWorkspaceTx(db.WithWorkspaceID(ctx, ws1Res.WorkspaceID), appPool, u1, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			SELECT id FROM categories WHERE workspace_id = $1 LIMIT 1
		`, ws1Res.WorkspaceID).Scan(&groceriesCatID); err != nil {
			return err
		}
		_, err := categorization.CreateRule(ctx, tx, categorization.CreateRuleRequest{
			MatchType:       categorization.MatchTypeContains,
			MerchantPattern: "Avocados",
			Direction:       categorization.DirectionExpense,
			CategoryID:      &groceriesCatID,
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed rule: %v", err)
	}

	ext := &stubDocExtractor{
		text:   "TRADER JOE'S\nDate: 2026-11-30\nOrganic Avocados $5.98\nMandarin Chicken $4.99\nTax $0.55\nTotal $11.52",
		method: "pdf_text",
	}
	h := NewHandler(appPool, Config{
		Enabled:       true,
		WebhookSecret: "testsecret123",
		Domain:        "receipts.live.test",
	}).WithExtractor(ext)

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

	// 1. Upload PDF receipt -> 201, stores attachment, extracts & suggests category.
	var uploaded ReceiptDetailDTO
	{
		body, ct := buildMultipartUpload(t, "file", "tj.pdf", "application/pdf", []byte("%PDF-1.4 sample"), nil)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/receipts/upload", body)
		req.Header.Set("Content-Type", ct)
		req.Header.Set("X-Test-User", u1.String())
		req.Header.Set("X-Workspace-ID", ws1Res.WorkspaceID.String())
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("upload expected 201, got %d: %s", rec.Code, rec.Body.String())
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &uploaded); err != nil {
			t.Fatal(err)
		}
		if uploaded.TotalAmount == nil || *uploaded.TotalAmount != "11.52" {
			t.Fatalf("TotalAmount = %v, want 11.52", uploaded.TotalAmount)
		}
		if len(uploaded.Attachments) != 1 || uploaded.Attachments[0].Filename != "tj.pdf" {
			t.Fatalf("unexpected attachments: %+v", uploaded.Attachments)
		}
		if len(uploaded.LineItems) != 2 {
			t.Fatalf("expected 2 line items, got %d", len(uploaded.LineItems))
		}
		if uploaded.LineItems[0].SuggestedCategoryID == nil || *uploaded.LineItems[0].SuggestedCategoryID != groceriesCatID {
			t.Fatalf("expected item 0 suggested category %s, got %v", groceriesCatID, uploaded.LineItems[0].SuggestedCategoryID)
		}
	}

	// 2. Upload when OCR binaries are unavailable still succeeds with parse_error = ocr_unavailable.
	{
		unavailH := NewHandler(appPool, Config{Enabled: true, WebhookSecret: "s", Domain: "d"}).
			WithExtractor(&stubDocExtractor{err: parser.ErrOCRUnavailable})
		rUnavail := chi.NewRouter()
		rUnavail.Group(func(ws chi.Router) {
			ws.Use(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					uid, _ := uuid.Parse(r.Header.Get("X-Test-User"))
					next.ServeHTTP(w, r.WithContext(withUserCtx(r.Context(), uid)))
				})
			})
			ws.Use(middleware.RequireWorkspace(appPool, prov))
			RegisterWorkspaceRoutes(ws, unavailH)
		})
		body, ct := buildMultipartUpload(t, "file", "scan.png", "image/png", []byte("\x89PNG\r\n\x1a\nPNGDATA"), nil)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/receipts/upload", body)
		req.Header.Set("Content-Type", ct)
		req.Header.Set("X-Test-User", u1.String())
		req.Header.Set("X-Workspace-ID", ws1Res.WorkspaceID.String())
		rec := httptest.NewRecorder()
		rUnavail.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("upload with OCR unavailable expected 201, got %d: %s", rec.Code, rec.Body.String())
		}
		var dto ReceiptDetailDTO
		_ = json.Unmarshal(rec.Body.Bytes(), &dto)
		if dto.ParseError == nil || *dto.ParseError != "ocr_unavailable" {
			t.Fatalf("expected parse_error ocr_unavailable, got %v", dto.ParseError)
		}
	}

	// 3. Upload rejects disallowed file type (.exe / octet-stream).
	{
		body, ct := buildMultipartUpload(t, "file", "bad.exe", "application/octet-stream", []byte("MZ\x90\x00"), nil)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/receipts/upload", body)
		req.Header.Set("Content-Type", ct)
		req.Header.Set("X-Test-User", u1.String())
		req.Header.Set("X-Workspace-ID", ws1Res.WorkspaceID.String())
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for disallowed file type, got %d", rec.Code)
		}
	}

	// 4. CreateReceipt from pasted Amazon HTML parses order ID, total, and line items.
	var pasted ReceiptDetailDTO
	{
		payload, _ := json.Marshal(CreateReceiptRequest{
			Subject:     "Amazon.com order",
			SenderEmail: "auto-confirm@amazon.com",
			RawHTML: `<html><body>
				<p>Order #112-4019283-1928301</p>
				<p>November 28, 2026</p>
				<table>
					<tr data-item="1"><td class="item-title">Anker USB-C Charger</td><td class="item-price">$29.99</td></tr>
					<tr data-item="2"><td class="item-title">Paper Towels</td><td class="item-price">$20.00</td></tr>
					<tr><td>Estimated tax:</td><td>$4.21</td></tr>
					<tr><td>Order Total:</td><td>$54.20</td></tr>
				</table>
			</body></html>`,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/receipts", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-User", u1.String())
		req.Header.Set("X-Workspace-ID", ws1Res.WorkspaceID.String())
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("CreateReceipt expected 201, got %d: %s", rec.Code, rec.Body.String())
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &pasted)
		if pasted.OrderID == nil || *pasted.OrderID != "112-4019283-1928301" {
			t.Fatalf("expected order ID 112-4019283-1928301, got %v", pasted.OrderID)
		}
		if pasted.TotalAmount == nil || *pasted.TotalAmount != "54.20" {
			t.Fatalf("expected total 54.20, got %v", pasted.TotalAmount)
		}
		if len(pasted.LineItems) != 2 {
			t.Fatalf("expected 2 items, got %d", len(pasted.LineItems))
		}
	}

	// 5. UpdateReceipt updates merchant_name and ListReceipts returns counts.
	{
		newMerchant := "Trader Joe's"
		patchBody, _ := json.Marshal(UpdateReceiptRequest{MerchantName: &newMerchant})
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/receipts/"+uploaded.ID.String(), bytes.NewReader(patchBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-User", u1.String())
		req.Header.Set("X-Workspace-ID", ws1Res.WorkspaceID.String())
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("PATCH expected 200, got %d: %s", rec.Code, rec.Body.String())
		}

		listReq := httptest.NewRequest(http.MethodGet, "/api/v1/receipts?status=UNMATCHED", nil)
		listReq.Header.Set("X-Test-User", u1.String())
		listReq.Header.Set("X-Workspace-ID", ws1Res.WorkspaceID.String())
		listRec := httptest.NewRecorder()
		r.ServeHTTP(listRec, listReq)
		if listRec.Code != http.StatusOK {
			t.Fatalf("GET list expected 200, got %d", listRec.Code)
		}
		var listResp ReceiptListResponse
		_ = json.Unmarshal(listRec.Body.Bytes(), &listResp)
		if listResp.Total < 2 || listResp.Counts["UNMATCHED"] < 2 {
			t.Fatalf("unexpected list response: total=%d counts=%v", listResp.Total, listResp.Counts)
		}
	}

	// 6. Webhook auto-parses Amazon HTML inline.
	{
		ws1Local := ExtractAliasLocalPart(ws1Res.InboundReceiptMail)
		whBody, _ := json.Marshal(InboundEmailWebhookPayload{
			From:      "auto-confirm@amazon.com",
			To:        ws1Local + "@receipts.live.test",
			Subject:   "Your Amazon.com order #113-1111111-2222222",
			MessageID: "<amz-inline-parse@amazon.com>",
			RawHTML:   "<p>Order #113-1111111-2222222</p><p>Dec 1, 2026</p><table><tr><td>Coffee Beans</td><td>$15.00</td></tr><tr><td>Order Total</td><td>$15.00</td></tr></table>",
		})
		whReq := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/receipts", bytes.NewReader(whBody))
		whReq.Header.Set("Content-Type", "application/json")
		whReq.Header.Set("X-Webhook-Secret", "testsecret123")
		whRec := httptest.NewRecorder()
		h.HandleInboundWebhook(whRec, whReq)
		if whRec.Code != http.StatusAccepted {
			t.Fatalf("webhook expected 202, got %d: %s", whRec.Code, whRec.Body.String())
		}
		var whResp map[string]any
		_ = json.Unmarshal(whRec.Body.Bytes(), &whResp)
		idStr, _ := whResp["receipt_id"].(string)
		getReq := httptest.NewRequest(http.MethodGet, "/api/v1/receipts/"+idStr, nil)
		getReq.Header.Set("X-Test-User", u1.String())
		getReq.Header.Set("X-Workspace-ID", ws1Res.WorkspaceID.String())
		getRec := httptest.NewRecorder()
		r.ServeHTTP(getRec, getReq)
		var detail ReceiptDetailDTO
		_ = json.Unmarshal(getRec.Body.Bytes(), &detail)
		if detail.MerchantName != "Amazon" || detail.TotalAmount == nil || *detail.TotalAmount != "15.00" {
			t.Fatalf("expected inline-parsed Amazon $15.00, got %+v", detail)
		}
	}

	// 7. Cross-tenant RLS isolation and read_only RBAC, plus attachment download & delete.
	attURL := fmt.Sprintf("/api/v1/receipts/%s/attachments/%s", uploaded.ID, uploaded.Attachments[0].ID)
	{
		// ws2 cannot read ws1 receipt or attachment
		req := httptest.NewRequest(http.MethodGet, attURL, nil)
		req.Header.Set("X-Test-User", u2.String())
		req.Header.Set("X-Workspace-ID", ws2Res.WorkspaceID.String())
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("cross-tenant attachment GET expected 404, got %d", rec.Code)
		}

		// read_only can GET attachment (200) but cannot DELETE (403)
		roGet := httptest.NewRequest(http.MethodGet, attURL, nil)
		roGet.Header.Set("X-Test-User", uReadOnly.String())
		roGet.Header.Set("X-Workspace-ID", ws1Res.WorkspaceID.String())
		roGetRec := httptest.NewRecorder()
		r.ServeHTTP(roGetRec, roGet)
		if roGetRec.Code != http.StatusOK || !strings.HasPrefix(roGetRec.Body.String(), "%PDF-1.4") {
			t.Fatalf("read_only GET attachment failed: %d", roGetRec.Code)
		}
		if roGetRec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("expected nosniff header")
		}

		roDel := httptest.NewRequest(http.MethodDelete, attURL, nil)
		roDel.Header.Set("X-Test-User", uReadOnly.String())
		roDel.Header.Set("X-Workspace-ID", ws1Res.WorkspaceID.String())
		roDelRec := httptest.NewRecorder()
		r.ServeHTTP(roDelRec, roDel)
		if roDelRec.Code != http.StatusForbidden {
			t.Fatalf("read_only DELETE attachment expected 403, got %d", roDelRec.Code)
		}

		// Owner deletes attachment -> 204
		ownerDel := httptest.NewRequest(http.MethodDelete, attURL, nil)
		ownerDel.Header.Set("X-Test-User", u1.String())
		ownerDel.Header.Set("X-Workspace-ID", ws1Res.WorkspaceID.String())
		ownerDelRec := httptest.NewRecorder()
		r.ServeHTTP(ownerDelRec, ownerDel)
		if ownerDelRec.Code != http.StatusNoContent {
			t.Fatalf("owner DELETE attachment expected 204, got %d", ownerDelRec.Code)
		}
	}
}

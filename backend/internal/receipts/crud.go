package receipts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/categorization"
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/internal/receipts/parser"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/ckchessmaster/budget-app/backend/pkg/merchant"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

type LineItemInput struct {
	Description         string          `json:"description"`
	Amount              decimal.Decimal `json:"amount"`
	Quantity            int             `json:"quantity"`
	SuggestedCategoryID *uuid.UUID      `json:"suggested_category_id,omitempty"`
}

type CreateReceiptRequest struct {
	MerchantName   string           `json:"merchant_name"`
	OrderID        string           `json:"order_id"`
	ReceiptDate    string           `json:"receipt_date"`
	TotalAmount    *decimal.Decimal `json:"total_amount"`
	TaxAmount      *decimal.Decimal `json:"tax_amount"`
	ShippingAmount *decimal.Decimal `json:"shipping_amount"`
	DiscountAmount *decimal.Decimal `json:"discount_amount"`
	Subject        string           `json:"subject"`
	SenderEmail    string           `json:"sender_email"`
	RawHTML        string           `json:"raw_html"`
	RawText        string           `json:"raw_text"`
	LineItems      []LineItemInput  `json:"line_items"`
}

type UpdateReceiptRequest struct {
	MerchantName   *string          `json:"merchant_name"`
	OrderID        *string          `json:"order_id"`
	ReceiptDate    *string          `json:"receipt_date"`
	TotalAmount    *decimal.Decimal `json:"total_amount"`
	TaxAmount      *decimal.Decimal `json:"tax_amount"`
	ShippingAmount *decimal.Decimal `json:"shipping_amount"`
	DiscountAmount *decimal.Decimal `json:"discount_amount"`
	LineItems      *[]LineItemInput `json:"line_items"`
}

var receiptMerchantNormalizer = merchant.NewStandardNormalizer()

func (h *Handler) ListReceipts(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var statuses []string
	if raw := strings.TrimSpace(r.URL.Query().Get("status")); raw != "" {
		for _, s := range strings.Split(raw, ",") {
			st := strings.ToUpper(strings.TrimSpace(s))
			if st != "" {
				statuses = append(statuses, st)
			}
		}
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))

	var resp *ReceiptListResponse
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var lErr error
		resp, lErr = ListReceiptsTx(r.Context(), tx, statuses, limit, offset)
		return lErr
	})
	if err != nil {
		slog.Error("failed to list receipts", "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_list_receipts")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) GetReceipt(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	receiptID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_receipt_id")
		return
	}

	var dto *ReceiptDetailDTO
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var gErr error
		dto, gErr = GetReceiptDetailTx(r.Context(), tx, receiptID)
		return gErr
	})
	if errors.Is(err, ErrReceiptNotFound) {
		writeErr(w, http.StatusNotFound, "receipt_not_found")
		return
	}
	if err != nil {
		slog.Error("failed to fetch receipt", "receipt_id", receiptID, "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_fetch_receipt")
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

func (h *Handler) GetReceiptRawContent(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	receiptID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_receipt_id")
		return
	}

	var dto *ReceiptRawContentDTO
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var gErr error
		dto, gErr = GetReceiptRawContentTx(r.Context(), tx, receiptID)
		return gErr
	})
	if errors.Is(err, ErrReceiptNotFound) {
		writeErr(w, http.StatusNotFound, "receipt_not_found")
		return
	}
	if err != nil {
		slog.Error("failed to fetch receipt raw content", "receipt_id", receiptID, "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_fetch_receipt_raw_content")
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

func (h *Handler) UploadReceipt(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, MaxAttachmentBytes+(1<<20))
	if err := r.ParseMultipartForm(MaxAttachmentBytes + (1 << 20)); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, "file_too_large")
			return
		}
		writeErr(w, http.StatusBadRequest, "invalid_multipart_form")
		return
	}

	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "file_required")
		return
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, MaxAttachmentBytes+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "failed_to_read_file")
		return
	}
	if len(data) == 0 {
		writeErr(w, http.StatusBadRequest, "empty_file")
		return
	}
	if len(data) > MaxAttachmentBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, "file_too_large")
		return
	}

	ct := detectAllowedAttachmentMIME(hdr.Header.Get("Content-Type"), hdr.Filename, data)
	if ct == "" {
		writeErr(w, http.StatusBadRequest, "unsupported_file_type")
		return
	}

	filename := truncateString(filepath.Base(strings.TrimSpace(hdr.Filename)), 255)
	if filename == "" || filename == "." {
		filename = "receipt"
	}

	overrideMerchant := strings.TrimSpace(r.FormValue("merchant_name"))
	overrideDateStr := strings.TrimSpace(r.FormValue("receipt_date"))
	overrideTotalStr := strings.TrimSpace(r.FormValue("total_amount"))

	var overrideDate *time.Time
	if overrideDateStr != "" {
		parsedDate, dErr := time.Parse("2006-01-02", overrideDateStr)
		if dErr != nil {
			writeErr(w, http.StatusBadRequest, "invalid_receipt_date")
			return
		}
		overrideDate = &parsedDate
	}
	var overrideTotal *decimal.Decimal
	if overrideTotalStr != "" {
		parsedTotal, tErr := decimal.NewFromString(overrideTotalStr)
		if tErr != nil || parsedTotal.IsNegative() {
			writeErr(w, http.StatusBadRequest, "invalid_total_amount")
			return
		}
		v := parsedTotal.Round(2)
		overrideTotal = &v
	}

	// The upload commits with parse_method NULL; OCR runs asynchronously on the
	// sync worker via ReceiptReconcileWorkflow. Parsing inside this transaction
	// is what made phone-photo uploads hit the proxy's 30s budget, get their
	// connection canceled, and roll back the whole upload with a 500.
	var detail *ReceiptDetailDTO
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, wsErr := db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}

		var receiptID uuid.UUID
		if insErr := tx.QueryRow(r.Context(), `
			INSERT INTO receipts (
				workspace_id, sender_email, subject, merchant_name,
				total_amount, receipt_date, status, source
			)
			VALUES ($1, 'upload@local', $2, $3, $4, $5, 'UNMATCHED', 'UPLOAD')
			RETURNING id
		`, wsID, filename, truncateString(overrideMerchant, 150), overrideTotal, overrideDate).Scan(&receiptID); insErr != nil {
			return insErr
		}

		if _, attErr := tx.Exec(r.Context(), `
			INSERT INTO receipt_attachments (
				workspace_id, receipt_id, filename, content_type, size_bytes, data
			)
			VALUES ($1, $2, $3, $4, $5, $6)
		`, wsID, receiptID, filename, ct, len(data), data); attErr != nil {
			return attErr
		}

		var dErr error
		detail, dErr = GetReceiptDetailTx(r.Context(), tx, receiptID)
		return dErr
	})
	if err != nil {
		slog.Error("failed to upload receipt", "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_upload_receipt")
		return
	}

	var queueErr error
	if h.reconcileWF == nil {
		queueErr = errors.New("reconcile workflow starter not configured")
	} else {
		_, queueErr = h.reconcileWF.StartReconcile(r.Context(), temporalinternal.SyncScope{
			WorkspaceID: detail.WorkspaceID,
			UserID:      userID,
		}, detail.ID)
	}
	if queueErr != nil {
		slog.Warn("failed to start ReceiptReconcileWorkflow on upload", "receipt_id", detail.ID, "error", queueErr)
		// The upload is committed; record why no parse is coming so the UI
		// stops polling for a parse_method that will never arrive.
		if markErr := markReceiptParseQueueFailed(r.Context(), h.pool, userID, detail); markErr != nil {
			slog.Error("failed to mark receipt parse queue failure", "receipt_id", detail.ID, "error", markErr)
		}
	}

	writeJSON(w, http.StatusCreated, detail)
}

// markReceiptParseQueueFailed records parse_error on an already-committed
// receipt whose parse workflow could not be queued, and refreshes detail.
func markReceiptParseQueueFailed(ctx context.Context, pool *pgxpool.Pool, userID uuid.UUID, detail *ReceiptDetailDTO) error {
	return db.WithWorkspaceTx(db.WithWorkspaceID(ctx, detail.WorkspaceID), pool, userID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			UPDATE receipts
			SET parse_error = 'parse_queue_failed',
			    updated_at = NOW()
			WHERE id = $1
		`, detail.ID); err != nil {
			return err
		}
		fresh, err := GetReceiptDetailTx(ctx, tx, detail.ID)
		if err != nil {
			return err
		}
		*detail = *fresh
		return nil
	})
}

func (h *Handler) CreateReceipt(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req CreateReceiptRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}

	hasRawContent := strings.TrimSpace(req.RawHTML) != "" || strings.TrimSpace(req.RawText) != ""
	hasManualPayload := strings.TrimSpace(req.MerchantName) != "" || req.TotalAmount != nil || len(req.LineItems) > 0
	if !hasRawContent && !hasManualPayload {
		writeErr(w, http.StatusBadRequest, "receipt_content_or_fields_required")
		return
	}

	var receiptDate *time.Time
	if strings.TrimSpace(req.ReceiptDate) != "" {
		d, dErr := time.Parse("2006-01-02", strings.TrimSpace(req.ReceiptDate))
		if dErr != nil {
			writeErr(w, http.StatusBadRequest, "invalid_receipt_date")
			return
		}
		receiptDate = &d
	}

	if req.TotalAmount != nil && req.TotalAmount.IsNegative() {
		writeErr(w, http.StatusBadRequest, "invalid_total_amount")
		return
	}

	var detail *ReceiptDetailDTO
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, wsErr := db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}

		sender := truncateString(strings.TrimSpace(req.SenderEmail), 255)
		if sender == "" {
			sender = "manual@local"
		}
		merchantName := strings.TrimSpace(req.MerchantName)
		if merchantName != "" {
			if cleaned := receiptMerchantNormalizer.Clean(merchantName); cleaned != "" {
				merchantName = cleaned
			}
		}

		var orderID *string
		if oid := strings.TrimSpace(req.OrderID); oid != "" {
			v := truncateString(oid, 100)
			orderID = &v
		}

		var totalPtr, taxPtr, shipPtr, discPtr *decimal.Decimal
		if req.TotalAmount != nil {
			v := req.TotalAmount.Round(2)
			totalPtr = &v
		}
		if req.TaxAmount != nil && req.TaxAmount.IsPositive() {
			v := req.TaxAmount.Round(2)
			taxPtr = &v
		}
		if req.ShippingAmount != nil && req.ShippingAmount.IsPositive() {
			v := req.ShippingAmount.Round(2)
			shipPtr = &v
		}
		if req.DiscountAmount != nil && req.DiscountAmount.IsPositive() {
			v := req.DiscountAmount.Round(2)
			discPtr = &v
		}

		var receiptID uuid.UUID
		if insErr := tx.QueryRow(r.Context(), `
			INSERT INTO receipts (
				workspace_id, sender_email, subject, order_id, merchant_name,
				total_amount, tax_amount, shipping_amount, discount_amount,
				receipt_date, raw_html, raw_text, status, source, parse_method
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, 'UNMATCHED', 'MANUAL', $13)
			RETURNING id
		`, wsID, sender, nullableText(req.Subject), orderID, truncateString(merchantName, 150),
			totalPtr, taxPtr, shipPtr, discPtr,
			receiptDate, nullableText(req.RawHTML), nullableText(req.RawText),
			nullableText(func() string {
				if hasManualPayload && !hasRawContent {
					return "manual"
				}
				return ""
			}()),
		).Scan(&receiptID); insErr != nil {
			return insErr
		}

		if len(req.LineItems) > 0 {
			if vErr := validateReceiptCategoriesTx(r.Context(), tx, req.LineItems); vErr != nil {
				return vErr
			}
			items := toParserLineItems(req.LineItems)
			rules, _ := categorization.ListRules(r.Context(), tx)
			suggested := parser.SuggestLineItemCategories(rules, merchantName, items)
			for i := range items {
				if items[i].SuggestedCategoryID == nil {
					items[i].SuggestedCategoryID = suggested[i].SuggestedCategoryID
				}
			}
			if err := replaceLineItemsTx(r.Context(), tx, wsID, receiptID, items); err != nil {
				return err
			}
			detail, err = GetReceiptDetailTx(r.Context(), tx, receiptID)
			return err
		}

		if hasRawContent {
			parsedDetail, parseErr := ParseAndPersistReceipt(r.Context(), tx, wsID, receiptID, nil)
			if parseErr != nil && parsedDetail == nil {
				return parseErr
			}
			detail = parsedDetail
			return nil
		}

		detail, err = GetReceiptDetailTx(r.Context(), tx, receiptID)
		return err
	})
	if errors.Is(err, ErrInvalidCategory) {
		writeErr(w, http.StatusBadRequest, "invalid_category_id")
		return
	}
	if err != nil {
		slog.Error("failed to create receipt", "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_create_receipt")
		return
	}

	if detail != nil && h.reconcileWF != nil {
		if _, wfErr := h.reconcileWF.StartReconcile(r.Context(), temporalinternal.SyncScope{
			WorkspaceID: detail.WorkspaceID,
			UserID:      userID,
		}, detail.ID); wfErr != nil {
			slog.Warn("failed to start ReceiptReconcileWorkflow on manual create", "receipt_id", detail.ID, "error", wfErr)
		}
	}

	writeJSON(w, http.StatusCreated, detail)
}

func (h *Handler) UpdateReceipt(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	receiptID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_receipt_id")
		return
	}

	var req UpdateReceiptRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}

	var parsedDate *time.Time
	hasDate := false
	if req.ReceiptDate != nil {
		hasDate = true
		trimmed := strings.TrimSpace(*req.ReceiptDate)
		if trimmed != "" {
			d, dErr := time.Parse("2006-01-02", trimmed)
			if dErr != nil {
				writeErr(w, http.StatusBadRequest, "invalid_receipt_date")
				return
			}
			parsedDate = &d
		}
	}

	var detail *ReceiptDetailDTO
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, wsErr := db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}

		existing, gErr := GetReceiptDetailTx(r.Context(), tx, receiptID)
		if gErr != nil {
			return gErr
		}

		merchantName := existing.MerchantName
		if req.MerchantName != nil {
			merchantName = truncateString(strings.TrimSpace(*req.MerchantName), 150)
		}
		orderID := existing.OrderID
		if req.OrderID != nil {
			trimmed := truncateString(strings.TrimSpace(*req.OrderID), 100)
			if trimmed == "" {
				orderID = nil
			} else {
				orderID = &trimmed
			}
		}

		totalAmt := parseOptionalStringDec(existing.TotalAmount)
		if req.TotalAmount != nil {
			if req.TotalAmount.IsNegative() {
				return fmt.Errorf("%w: total_amount", ErrInvalidCategory)
			}
			v := req.TotalAmount.Round(2)
			totalAmt = &v
		}
		taxAmt := parseOptionalStringDec(existing.TaxAmount)
		if req.TaxAmount != nil {
			v := req.TaxAmount.Round(2)
			taxAmt = &v
		}
		shipAmt := parseOptionalStringDec(existing.ShippingAmount)
		if req.ShippingAmount != nil {
			v := req.ShippingAmount.Round(2)
			shipAmt = &v
		}
		discAmt := parseOptionalStringDec(existing.DiscountAmount)
		if req.DiscountAmount != nil {
			v := req.DiscountAmount.Round(2)
			discAmt = &v
		}

		dateVal := parseOptionalStringDate(existing.ReceiptDate)
		if hasDate {
			dateVal = parsedDate
		}

		if _, upErr := tx.Exec(r.Context(), `
			UPDATE receipts
			SET merchant_name = $1,
			    order_id = $2,
			    total_amount = $3,
			    tax_amount = $4,
			    shipping_amount = $5,
			    discount_amount = $6,
			    receipt_date = $7,
			    parse_error = NULL,
			    updated_at = NOW()
			WHERE id = $8
		`, merchantName, orderID, totalAmt, taxAmt, shipAmt, discAmt, dateVal, receiptID); upErr != nil {
			return upErr
		}

		if req.LineItems != nil {
			if vErr := validateReceiptCategoriesTx(r.Context(), tx, *req.LineItems); vErr != nil {
				return vErr
			}
			if err := replaceLineItemsTx(r.Context(), tx, wsID, receiptID, toParserLineItems(*req.LineItems)); err != nil {
				return err
			}
		}

		var refErr error
		detail, refErr = GetReceiptDetailTx(r.Context(), tx, receiptID)
		return refErr
	})
	if errors.Is(err, ErrReceiptNotFound) {
		writeErr(w, http.StatusNotFound, "receipt_not_found")
		return
	}
	if errors.Is(err, ErrInvalidCategory) {
		writeErr(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if err != nil {
		slog.Error("failed to update receipt", "receipt_id", receiptID, "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_update_receipt")
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (h *Handler) ReparseReceipt(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	receiptID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_receipt_id")
		return
	}

	if h.reconcileWF == nil {
		writeErr(w, http.StatusServiceUnavailable, "temporal_unavailable")
		return
	}

	// Clear parse state in a short transaction, then queue the forced reparse on
	// the sync worker. Synchronous OCR here was the same 30s-timeout trap as
	// upload: a slow client disconnect canceled the request mid-tesseract and
	// rolled the whole reparse back.
	var detail *ReceiptDetailDTO
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		tag, uErr := tx.Exec(r.Context(), `
			UPDATE receipts
			SET parse_method = NULL,
			    parse_error = NULL,
			    parse_warnings = '{}',
			    updated_at = NOW()
			WHERE id = $1
		`, receiptID)
		if uErr != nil {
			return uErr
		}
		if tag.RowsAffected() == 0 {
			return ErrReceiptNotFound
		}
		d, gErr := GetReceiptDetailTx(r.Context(), tx, receiptID)
		if gErr != nil {
			return gErr
		}
		detail = d
		return nil
	})
	if errors.Is(err, ErrReceiptNotFound) {
		writeErr(w, http.StatusNotFound, "receipt_not_found")
		return
	}
	if err != nil {
		slog.Error("failed to reparse receipt", "receipt_id", receiptID, "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_reparse_receipt")
		return
	}

	if _, wfErr := h.reconcileWF.StartReparse(r.Context(), temporalinternal.SyncScope{
		WorkspaceID: detail.WorkspaceID,
		UserID:      userID,
	}, detail.ID); wfErr != nil {
		slog.Warn("failed to start ReceiptReparseWorkflow", "receipt_id", detail.ID, "error", wfErr)
		if markErr := markReceiptParseQueueFailed(r.Context(), h.pool, userID, detail); markErr != nil {
			slog.Error("failed to mark receipt parse queue failure", "receipt_id", detail.ID, "error", markErr)
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_reparse_receipt")
		return
	}

	writeJSON(w, http.StatusAccepted, detail)
}

func (h *Handler) GetAttachment(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	receiptID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_receipt_id")
		return
	}
	attID, err := uuid.Parse(chi.URLParam(r, "attachmentId"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_attachment_id")
		return
	}

	var filename, contentType string
	var data []byte
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), `
			SELECT filename, content_type, data
			FROM receipt_attachments
			WHERE id = $1 AND receipt_id = $2
		`, attID, receiptID).Scan(&filename, &contentType, &data)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "attachment_not_found")
		return
	}
	if err != nil {
		slog.Error("failed to load receipt attachment", "attachment_id", attID, "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_load_attachment")
		return
	}

	safeName := sanitizeDispositionFilename(filename)
	dispType := "inline"
	if r.URL.Query().Get("download") == "1" {
		dispType = "attachment"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`%s; filename="%s"`, dispType, safeName))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (h *Handler) DeleteAttachment(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	receiptID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_receipt_id")
		return
	}
	attID, err := uuid.Parse(chi.URLParam(r, "attachmentId"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_attachment_id")
		return
	}

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		tag, execErr := tx.Exec(r.Context(), `
			DELETE FROM receipt_attachments
			WHERE id = $1 AND receipt_id = $2
		`, attID, receiptID)
		if execErr != nil {
			return execErr
		}
		if tag.RowsAffected() == 0 {
			return ErrAttachmentNotFound
		}
		return nil
	})
	if errors.Is(err, ErrAttachmentNotFound) {
		writeErr(w, http.StatusNotFound, "attachment_not_found")
		return
	}
	if err != nil {
		slog.Error("failed to delete receipt attachment", "attachment_id", attID, "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_delete_attachment")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func detectAllowedAttachmentMIME(headerCT, filename string, data []byte) string {
	sniffed := strings.ToLower(strings.TrimSpace(http.DetectContentType(data)))
	if idx := strings.IndexByte(sniffed, ';'); idx >= 0 {
		sniffed = strings.TrimSpace(sniffed[:idx])
	}
	if allowedAttachmentTypes[sniffed] {
		return sniffed
	}
	if parsed, _, err := mime.ParseMediaType(headerCT); err == nil {
		parsed = strings.ToLower(strings.TrimSpace(parsed))
		if allowedAttachmentTypes[parsed] && (parsed != "application/pdf" || strings.HasPrefix(string(data), "%PDF")) {
			return parsed
		}
	}
	ext := strings.ToLower(filepath.Ext(filename))
	switch ext {
	case ".pdf":
		if strings.HasPrefix(string(data), "%PDF") {
			return "application/pdf"
		}
	}
	return ""
}

func sanitizeDispositionFilename(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	replacer := strings.NewReplacer(`"`, "", "\r", "", "\n", "", `\`, "_", "/", "_")
	cleaned := strings.TrimSpace(replacer.Replace(base))
	if cleaned == "" || cleaned == "." {
		return "receipt"
	}
	return cleaned
}

func validateReceiptCategoriesTx(ctx context.Context, tx pgx.Tx, items []LineItemInput) error {
	for _, it := range items {
		if it.SuggestedCategoryID == nil || *it.SuggestedCategoryID == uuid.Nil {
			continue
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM categories WHERE id = $1)`, *it.SuggestedCategoryID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrInvalidCategory
		}
	}
	return nil
}

func toParserLineItems(inputs []LineItemInput) []parser.LineItem {
	out := make([]parser.LineItem, 0, len(inputs))
	for _, in := range inputs {
		qty := in.Quantity
		if qty <= 0 {
			qty = 1
		}
		out = append(out, parser.LineItem{
			Description:         in.Description,
			Amount:              in.Amount.Round(2),
			Quantity:            qty,
			SuggestedCategoryID: in.SuggestedCategoryID,
		})
	}
	return out
}

func parseOptionalStringDec(s *string) *decimal.Decimal {
	if s == nil {
		return nil
	}
	d, err := decimal.NewFromString(*s)
	if err != nil {
		return nil
	}
	return &d
}

func parseOptionalStringDate(s *string) *time.Time {
	if s == nil {
		return nil
	}
	t, err := time.Parse("2006-01-02", *s)
	if err != nil {
		return nil
	}
	return &t
}

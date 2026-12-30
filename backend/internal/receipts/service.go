package receipts

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/categorization"
	"github.com/ckchessmaster/budget-app/backend/internal/receipts/matcher"
	"github.com/ckchessmaster/budget-app/backend/internal/receipts/parser"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

const visionFallbackWarningPrefix = "vision extraction unavailable"

// visionPhaseBudget bounds the whole vision attempt across every attachment so
// several slow endpoints cannot burn ParseReceiptActivity's 7-minute
// StartToCloseTimeout before the local OCR fallback ever runs. It is 5s over
// maxVisionTimeout (300s) so a configured 5-minute timeout is not silently
// truncated by the phase budget.
const visionPhaseBudget = 305 * time.Second

var (
	ErrReceiptNotFound    = errors.New("receipt not found")
	ErrAttachmentNotFound = errors.New("receipt attachment not found")
	ErrInvalidCategory    = errors.New("invalid category_id for workspace")
)

type ReceiptLineItemDTO struct {
	ID                   uuid.UUID  `json:"id"`
	Description          string     `json:"description"`
	Amount               string     `json:"amount"`
	Quantity             int        `json:"quantity"`
	SortOrder            int        `json:"sort_order"`
	SuggestedCategoryID  *uuid.UUID `json:"suggested_category_id,omitempty"`
	MatchedTransactionID *uuid.UUID `json:"matched_transaction_id,omitempty"`
}

type ReceiptAttachmentMetaDTO struct {
	ID          uuid.UUID `json:"id"`
	Filename    string    `json:"filename"`
	ContentType string    `json:"content_type"`
	SizeBytes   int       `json:"size_bytes"`
	CreatedAt   time.Time `json:"created_at"`
}

// ReceiptCompanionEmailDTO is a surplus email for the same order (an Amazon
// shipping notice parked as HANDLED_SYSTEM) that is reachable from the canonical
// receipt's Original Email modal. It carries only metadata: the body is fetched
// separately through GetReceiptRawContentTx so list reads never detoast a blob.
type ReceiptCompanionEmailDTO struct {
	ID          uuid.UUID `json:"id"`
	Subject     *string   `json:"subject,omitempty"`
	SenderEmail string    `json:"sender_email"`
	ParseMethod *string   `json:"parse_method,omitempty"`
	HasRawHTML  bool      `json:"has_raw_html"`
	HasRawText  bool      `json:"has_raw_text"`
	CreatedAt   time.Time `json:"created_at"`
}

type ReceiptDetailDTO struct {
	ID                   uuid.UUID                  `json:"id"`
	WorkspaceID          uuid.UUID                  `json:"workspace_id"`
	SenderEmail          string                     `json:"sender_email"`
	Subject              *string                    `json:"subject,omitempty"`
	OrderID              *string                    `json:"order_id,omitempty"`
	MerchantName         string                     `json:"merchant_name"`
	TotalAmount          *string                    `json:"total_amount"`
	TaxAmount            *string                    `json:"tax_amount,omitempty"`
	ShippingAmount       *string                    `json:"shipping_amount,omitempty"`
	DiscountAmount       *string                    `json:"discount_amount,omitempty"`
	ReceiptDate          *string                    `json:"receipt_date"`
	Status               string                     `json:"status"`
	Source               string                     `json:"source"`
	ParseMethod          *string                    `json:"parse_method,omitempty"`
	ParseError           *string                    `json:"parse_error,omitempty"`
	ParseWarnings        []string                   `json:"parse_warnings"`
	SplitsApplied        bool                       `json:"splits_applied"`
	HasRawHTML           bool                       `json:"has_raw_html"`
	HasRawText           bool                       `json:"has_raw_text"`
	LineItems            []ReceiptLineItemDTO       `json:"line_items"`
	Attachments          []ReceiptAttachmentMetaDTO `json:"attachments"`
	LinkedTransactionIDs []uuid.UUID                `json:"linked_transaction_ids"`
	CompanionEmails      []ReceiptCompanionEmailDTO `json:"companion_emails"`
	CreatedAt            time.Time                  `json:"created_at"`
	UpdatedAt            time.Time                  `json:"updated_at"`
}

type ReceiptRawContentDTO struct {
	ID          uuid.UUID `json:"id"`
	Subject     *string   `json:"subject"`
	SenderEmail string    `json:"sender_email"`
	RawHTML     *string   `json:"raw_html"`
	RawText     *string   `json:"raw_text"`
	CreatedAt   time.Time `json:"created_at"`
}

type ReceiptListResponse struct {
	Items  []ReceiptDetailDTO `json:"items"`
	Total  int                `json:"total"`
	Counts map[string]int     `json:"counts"`
}

// ParseAndPersistReceipt runs Tier 1 HTML/text parsing and (if needed) PDF/image
// extraction via ext, suggests line-item categories from workspace rules, and updates
// the receipt and its line items inside tx.
func ParseAndPersistReceipt(
	ctx context.Context,
	tx pgx.Tx,
	wsID, receiptID uuid.UUID,
	ext parser.DocumentExtractor,
) (*ReceiptDetailDTO, error) {
	var sender string
	var subject, rawHTML, rawText *string
	err := tx.QueryRow(ctx, `
		SELECT sender_email, subject, raw_html, raw_text
		FROM receipts
		WHERE id = $1
	`, receiptID).Scan(&sender, &subject, &rawHTML, &rawText)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrReceiptNotFound
	}
	if err != nil {
		return nil, err
	}

	subjStr := derefStr(subject)
	htmlStr := derefStr(rawHTML)
	textStr := derefStr(rawText)

	if strings.TrimSpace(htmlStr) != "" || strings.TrimSpace(textStr) != "" {
		parsed, parseErr := parser.ParseReceiptContent(subjStr, sender, htmlStr, textStr)
		if parseErr == nil && (parsed.TotalAmount.IsPositive() || len(parsed.LineItems) > 0) {
			if err := applyParsedReceiptTx(ctx, tx, wsID, receiptID, parsed, "", "", false, false); err != nil {
				return nil, err
			}
			return GetReceiptDetailTx(ctx, tx, receiptID)
		}
	}

	if ext != nil {
		rows, qErr := tx.Query(ctx, `
			SELECT content_type, data
			FROM receipt_attachments
			WHERE receipt_id = $1
			ORDER BY created_at ASC
		`, receiptID)
		if qErr != nil {
			return nil, qErr
		}
		type attBlob struct {
			ct   string
			data []byte
		}
		var blobs []attBlob
		for rows.Next() {
			var b attBlob
			if sErr := rows.Scan(&b.ct, &b.data); sErr != nil {
				rows.Close()
				return nil, sErr
			}
			blobs = append(blobs, b)
		}
		rows.Close()

		var lastErr error
		var lastMethod, lastExtracted string
		for _, b := range blobs {
			extracted, method, extErr := ext.ExtractText(ctx, b.ct, b.data)
			if extErr != nil {
				lastErr = extErr
				continue
			}

			parsed, parseErr := parser.ParseReceiptContent(subjStr, sender, "", extracted)
			if parseErr != nil {
				lastErr = parseErr
				lastMethod = method
				if lastExtracted == "" {
					lastExtracted = extracted
				}
				continue
			}

			if err := applyParsedReceiptTx(ctx, tx, wsID, receiptID, parsed, extracted, method, false, false); err != nil {
				return nil, err
			}
			return GetReceiptDetailTx(ctx, tx, receiptID)
		}
		if lastErr != nil {
			if _, upErr := tx.Exec(ctx, `
				UPDATE receipts
				SET raw_text = COALESCE(NULLIF(raw_text, ''), NULLIF($1, '')),
				    parse_method = COALESCE(NULLIF($2, ''), parse_method),
				    parse_error = $3,
				    parse_warnings = '{}',
				    updated_at = NOW()
				WHERE id = $4
			`, lastExtracted, lastMethod, classifyParseErr(lastErr), receiptID); upErr != nil {
				return nil, upErr
			}
			detail, getErr := GetReceiptDetailTx(ctx, tx, receiptID)
			if getErr != nil {
				return nil, getErr
			}
			return detail, lastErr
		}
	}

	if _, upErr := tx.Exec(ctx, `
		UPDATE receipts
		SET parse_error = $1,
		    updated_at = NOW()
		WHERE id = $2
	`, "no_receipt_data", receiptID); upErr != nil {
		return nil, upErr
	}
	detail, getErr := GetReceiptDetailTx(ctx, tx, receiptID)
	if getErr != nil {
		return nil, getErr
	}
	return detail, parser.ErrNoReceiptData
}

// ParseOptions controls how ParseAndPersistReceiptPool parses and persists.
type ParseOptions struct {
	// ForceReparse re-parses even when parse_method is already set, refreshing
	// parsed fields and raw_text (the "Re-run Parser" action).
	ForceReparse bool
	// PreserveExistingFields keeps non-empty merchant_name, order_id,
	// total_amount, and receipt_date already on the row (user-entered upload
	// overrides) and only fills blank fields from the parse result.
	PreserveExistingFields bool
	// Vision is the optional Tier 2 OpenAI-compatible vision extractor tried
	// before local OCR on image attachments and scanned PDFs. Nil (or any
	// vision failure) falls back to the local DocumentExtractor pipeline.
	Vision parser.VisionExtractor
}

type receiptAttachmentBlob struct {
	contentType string
	data        []byte
}

// ParseAndPersistReceiptPool is the transaction-safe entry point used by
// ParseReceiptActivity on the sync worker. It splits the work into short read
// and write transactions with the OCR step in between, outside any open
// database transaction: holding a pooled connection (and its row locks) for
// the seconds tesseract needs is what made uploads time out behind the API
// pod's 30s proxy budget.
func ParseAndPersistReceiptPool(
	ctx context.Context,
	pool *pgxpool.Pool,
	userID, wsID, receiptID uuid.UUID,
	ext parser.DocumentExtractor,
	opts ParseOptions,
) (*ReceiptDetailDTO, error) {
	scopedCtx := db.WithWorkspaceID(ctx, wsID)

	// Phase 1: short read transaction — load receipt state and attachments.
	type loadedReceipt struct {
		status       string
		parseMethod  string
		sender       string
		subject      string
		html         string
		text         string
		merchantHint string
		blobs        []receiptAttachmentBlob
		skip         bool
		detail       *ReceiptDetailDTO
	}
	var loaded loadedReceipt
	err := db.WithWorkspaceTx(scopedCtx, pool, userID, func(tx pgx.Tx) error {
		sErr := tx.QueryRow(scopedCtx, `
			SELECT status::text, COALESCE(parse_method, ''), sender_email,
			       COALESCE(subject, ''), COALESCE(raw_html, ''), COALESCE(raw_text, ''),
			       COALESCE(merchant_name, '')
			FROM receipts
			WHERE id = $1
		`, receiptID).Scan(&loaded.status, &loaded.parseMethod, &loaded.sender, &loaded.subject, &loaded.html, &loaded.text, &loaded.merchantHint)
		if errors.Is(sErr, pgx.ErrNoRows) {
			return ErrReceiptNotFound
		}
		if sErr != nil {
			return sErr
		}
		if !opts.ForceReparse && (loaded.status != "UNMATCHED" || loaded.parseMethod != "") {
			detail, dErr := GetReceiptDetailTx(scopedCtx, tx, receiptID)
			if dErr != nil {
				return dErr
			}
			loaded.skip = true
			loaded.detail = detail
			return nil
		}
		rows, qErr := tx.Query(scopedCtx, `
			SELECT content_type, data
			FROM receipt_attachments
			WHERE receipt_id = $1
			ORDER BY created_at ASC
		`, receiptID)
		if qErr != nil {
			return qErr
		}
		for rows.Next() {
			var b receiptAttachmentBlob
			if scanErr := rows.Scan(&b.contentType, &b.data); scanErr != nil {
				rows.Close()
				return scanErr
			}
			loaded.blobs = append(loaded.blobs, b)
		}
		rows.Close()
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	if loaded.skip {
		return loaded.detail, nil
	}

	// Phase 3 helpers close over the loaded state; defined here so Phase 2 can
	// call them the moment a parse succeeds or fails.
	writeParsed := func(parsed *parser.ParsedReceipt, extracted, method string) (*ReceiptDetailDTO, error) {
		var detail *ReceiptDetailDTO
		wErr := db.WithWorkspaceTx(scopedCtx, pool, userID, func(tx pgx.Tx) error {
			aErr := applyParsedReceiptTx(scopedCtx, tx, wsID, receiptID, parsed, extracted, method,
				opts.PreserveExistingFields, opts.ForceReparse)
			if aErr != nil {
				return aErr
			}
			d, gErr := GetReceiptDetailTx(scopedCtx, tx, receiptID)
			if gErr != nil {
				return gErr
			}
			detail = d
			return nil
		})
		if wErr != nil {
			return nil, wErr
		}
		return detail, nil
	}

	persistParseError := func(parseErr error, extracted, method string) (*ReceiptDetailDTO, error) {
		var detail *ReceiptDetailDTO
		wErr := db.WithWorkspaceTx(scopedCtx, pool, userID, func(tx pgx.Tx) error {
			_, uErr := tx.Exec(scopedCtx, `
				UPDATE receipts
				SET raw_text = COALESCE(NULLIF(raw_text, ''), NULLIF($1, '')),
				    parse_method = COALESCE(NULLIF($2, ''), parse_method),
				    parse_error = $3,
				    parse_warnings = '{}',
				    updated_at = NOW()
				WHERE id = $4
			`, extracted, method, classifyParseErr(parseErr), receiptID)
			if uErr != nil {
				return uErr
			}
			d, gErr := GetReceiptDetailTx(scopedCtx, tx, receiptID)
			if gErr != nil {
				return gErr
			}
			detail = d
			return nil
		})
		if wErr != nil {
			return nil, wErr
		}
		return detail, parseErr
	}

	// Phase 2: parse OUTSIDE any database transaction. Tier 1 in-memory
	// HTML/text parsing first; then, when a vision extractor is configured, the
	// OpenAI-compatible endpoint for image attachments and scanned PDFs; then
	// local OCR as the fallback. ForceReparse ignores stale raw_text so
	// "Re-run Parser" re-runs the whole pipeline with fresh preprocessing.
	hasHTML := strings.TrimSpace(loaded.html) != ""
	hasText := strings.TrimSpace(loaded.text) != ""
	hasBlobs := len(loaded.blobs) > 0

	if hasHTML || (hasText && (!opts.ForceReparse || !hasBlobs)) {
		parsed, parseErr := parser.ParseReceiptContent(loaded.subject, loaded.sender, loaded.html, loaded.text, loaded.merchantHint)
		if parseErr == nil && (parsed.TotalAmount.IsPositive() || len(parsed.LineItems) > 0) {
			return writeParsed(parsed, "", "")
		}
	}

	// Tier 2: vision LLM extraction. Any outage, timeout, invalid payload, or
	// "not applicable" answer (text-layer PDF) falls through to the local
	// pipeline; a vision failure that forced the fallback is recorded as a
	// warning on whatever the local pipeline manages to parse. The persisted
	// warning carries only a fixed classifier token — raw error strings can
	// contain endpoint URLs and upstream response bodies, and parse_warnings
	// are visible to workspace users (full detail stays in server logs).
	var visionFailed bool
	var visionReason string
	markVisionFallback := func(parsed *parser.ParsedReceipt) {
		if visionFailed && parsed != nil {
			parsed.Warnings = append(parsed.Warnings, fmt.Sprintf(
				"%s (%s); parsed with local OCR instead", visionFallbackWarningPrefix, visionReason,
			))
		}
	}
	if opts.Vision != nil && hasBlobs {
		visionCtx, cancelVision := context.WithTimeout(ctx, visionPhaseBudget)
		defer cancelVision()
		for _, b := range loaded.blobs {
			vParsed, vRaw, vErr := opts.Vision.ExtractReceipt(visionCtx, b.contentType, b.data, loaded.merchantHint)
			if vErr != nil {
				if !errors.Is(vErr, parser.ErrVisionNotApplicable) {
					visionFailed = true
					visionReason = parser.VisionFailureReason(vErr)
					slog.Warn("vision receipt extraction failed; falling back to local OCR",
						"receipt_id", receiptID, "workspace_id", wsID, "error", vErr)
				}
				continue
			}
			if vParsed == nil || (!vParsed.TotalAmount.IsPositive() && len(vParsed.LineItems) == 0) {
				visionFailed = true
				visionReason = "empty_extraction"
				continue
			}
			markVisionFallback(vParsed)
			return writeParsed(vParsed, vRaw, "")
		}
	}

	var lastErr error
	var lastMethod, lastExtracted string
	if ext != nil {
		for _, b := range loaded.blobs {
			extracted, method, extErr := ext.ExtractText(ctx, b.contentType, b.data)
			if extErr != nil {
				lastErr = extErr
				continue
			}

			parsed, parseErr := parser.ParseReceiptContent(loaded.subject, loaded.sender, "", extracted, loaded.merchantHint)
			if parseErr != nil {
				lastErr = parseErr
				lastMethod = method
				if lastExtracted == "" {
					lastExtracted = extracted
				}
				continue
			}

			markVisionFallback(parsed)
			return writeParsed(parsed, extracted, method)
		}
	}

	if lastErr != nil {
		return persistParseError(lastErr, lastExtracted, lastMethod)
	}
	return persistParseError(parser.ErrNoReceiptData, "", "")
}

func tryInlineParseEmailTx(
	ctx context.Context,
	tx pgx.Tx,
	wsID, receiptID uuid.UUID,
	email *InboundEmail,
) error {
	if email == nil || (strings.TrimSpace(email.RawHTML) == "" && strings.TrimSpace(email.RawText) == "") {
		return nil
	}
	parsed, err := parser.ParseReceiptContent(email.Subject, email.From, email.RawHTML, email.RawText)
	if err != nil {
		return nil
	}
	return applyParsedReceiptTx(ctx, tx, wsID, receiptID, parsed, "", "", false, false)
}

// applyParsedReceiptTx persists a parse result. preserveExisting keeps
// non-blank merchant_name, order_id, total_amount, and receipt_date already on
// the row (upload overrides) instead of overwriting them; replaceRawText
// overwrites raw_text with the freshly extracted text (forced reparse) rather
// than keeping the first non-empty value.
func applyParsedReceiptTx(
	ctx context.Context,
	tx pgx.Tx,
	wsID, receiptID uuid.UUID,
	parsed *parser.ParsedReceipt,
	extractedText string,
	parseMethodOverride string,
	preserveExisting bool,
	replaceRawText bool,
) error {
	if parsed == nil {
		return nil
	}
	rules, rulesErr := categorization.ListRules(ctx, tx)
	if rulesErr != nil {
		slog.Warn("failed to load categorization rules for receipt suggestions", "receipt_id", receiptID, "error", rulesErr)
		rules = nil
	}

	items := parser.SuggestLineItemCategories(rules, parsed.Merchant, parsed.LineItems)

	method := parsed.ParseMethod
	if strings.TrimSpace(parseMethodOverride) != "" {
		method = strings.TrimSpace(parseMethodOverride)
	}
	var orderIDPtr *string
	if oid := strings.TrimSpace(parsed.OrderID); oid != "" {
		oid = truncateString(oid, 100)
		orderIDPtr = &oid
	}
	merchantName := truncateString(strings.TrimSpace(parsed.Merchant), 150)

	var totalPtr, taxPtr, shipPtr, discPtr *decimal.Decimal
	if parsed.TotalAmount.IsPositive() {
		v := parsed.TotalAmount.Round(2)
		totalPtr = &v
	}
	if parsed.TaxAmount.IsPositive() {
		v := parsed.TaxAmount.Round(2)
		taxPtr = &v
	}
	if parsed.ShippingAmount.IsPositive() {
		v := parsed.ShippingAmount.Round(2)
		shipPtr = &v
	}
	if parsed.DiscountAmount.IsPositive() {
		v := parsed.DiscountAmount.Round(2)
		discPtr = &v
	}
	var datePtr *time.Time
	if !parsed.OrderDate.IsZero() {
		d := parsed.OrderDate
		datePtr = &d
	}
	// Warnings are replaced (not appended) on every successful parse so a
	// re-run never accumulates stale notices from an earlier attempt.
	warnings := parsed.Warnings
	if warnings == nil {
		warnings = []string{}
	}

	if _, err := tx.Exec(ctx, `
		UPDATE receipts
		SET merchant_name = CASE WHEN $11 THEN
		        COALESCE(NULLIF(BTRIM(merchant_name), ''), NULLIF($1, ''), merchant_name)
		    ELSE
		        COALESCE(NULLIF($1, ''), merchant_name)
		    END,
		    order_id = CASE WHEN $11 THEN COALESCE(order_id, $2) ELSE COALESCE($2, order_id) END,
		    total_amount = CASE WHEN $11 THEN COALESCE(total_amount, $3) ELSE COALESCE($3, total_amount) END,
		    tax_amount = COALESCE($4, tax_amount),
		    shipping_amount = COALESCE($5, shipping_amount),
		    discount_amount = COALESCE($6, discount_amount),
		    receipt_date = CASE WHEN $11 THEN COALESCE(receipt_date, $7) ELSE COALESCE($7, receipt_date) END,
		    raw_text = CASE WHEN $12 AND NULLIF($8, '') IS NOT NULL THEN
		        NULLIF($8, '')
		    ELSE
		        COALESCE(NULLIF(raw_text, ''), NULLIF($8, ''))
		    END,
		    parse_method = NULLIF($9, ''),
		    parse_error = NULL,
		    parse_warnings = $13,
		    updated_at = NOW()
		WHERE id = $10
	`, merchantName, orderIDPtr, totalPtr, taxPtr, shipPtr, discPtr, datePtr, extractedText, method,
		receiptID, preserveExisting, replaceRawText, warnings); err != nil {
		return err
	}

	return replaceLineItemsTx(ctx, tx, wsID, receiptID, items)
}

func replaceLineItemsTx(ctx context.Context, tx pgx.Tx, wsID, receiptID uuid.UUID, items []parser.LineItem) error {
	if _, err := tx.Exec(ctx, `DELETE FROM receipt_line_items WHERE receipt_id = $1`, receiptID); err != nil {
		return err
	}
	for idx, it := range items {
		qty := it.Quantity
		if qty <= 0 {
			qty = 1
		}
		desc := truncateString(strings.TrimSpace(it.Description), 255)
		if desc == "" {
			desc = fmt.Sprintf("Item %d", idx+1)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO receipt_line_items (
				workspace_id, receipt_id, description, amount, quantity, sort_order, suggested_category_id
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
		`, wsID, receiptID, desc, it.Amount.Round(2), qty, idx, it.SuggestedCategoryID); err != nil {
			return err
		}
	}
	return nil
}

func GetReceiptDetailTx(ctx context.Context, tx pgx.Tx, receiptID uuid.UUID) (*ReceiptDetailDTO, error) {
	var dto ReceiptDetailDTO
	var totalAmt, taxAmt, shipAmt, discAmt *decimal.Decimal
	var receiptDate *time.Time
	err := tx.QueryRow(ctx, `
		SELECT id, workspace_id, sender_email, subject, order_id, merchant_name,
		       total_amount, tax_amount, shipping_amount, discount_amount,
		       receipt_date, status::text, source, parse_method, parse_error, parse_warnings,
		       splits_applied,
		       has_raw_html,
		       has_raw_text,
		       created_at, updated_at
		FROM receipts
		WHERE id = $1
	`, receiptID).Scan(
		&dto.ID, &dto.WorkspaceID, &dto.SenderEmail, &dto.Subject, &dto.OrderID, &dto.MerchantName,
		&totalAmt, &taxAmt, &shipAmt, &discAmt,
		&receiptDate, &dto.Status, &dto.Source, &dto.ParseMethod, &dto.ParseError, &dto.ParseWarnings,
		&dto.SplitsApplied, &dto.HasRawHTML, &dto.HasRawText, &dto.CreatedAt, &dto.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrReceiptNotFound
	}
	if err != nil {
		return nil, err
	}

	dto.TotalAmount = formatDecPtr(totalAmt)
	dto.TaxAmount = formatDecPtr(taxAmt)
	dto.ShippingAmount = formatDecPtr(shipAmt)
	dto.DiscountAmount = formatDecPtr(discAmt)
	if receiptDate != nil {
		s := receiptDate.Format("2006-01-02")
		dto.ReceiptDate = &s
	}

	dto.LineItems = []ReceiptLineItemDTO{}
	dto.Attachments = []ReceiptAttachmentMetaDTO{}
	dto.LinkedTransactionIDs = []uuid.UUID{}
	dto.CompanionEmails = []ReceiptCompanionEmailDTO{}

	if err := loadReceiptChildrenTx(ctx, tx, []*ReceiptDetailDTO{&dto}); err != nil {
		return nil, err
	}
	return &dto, nil
}

func GetReceiptRawContentTx(ctx context.Context, tx pgx.Tx, receiptID uuid.UUID) (*ReceiptRawContentDTO, error) {
	var dto ReceiptRawContentDTO
	err := tx.QueryRow(ctx, `
		SELECT id, subject, sender_email, raw_html, raw_text, created_at
		FROM receipts
		WHERE id = $1
	`, receiptID).Scan(
		&dto.ID, &dto.Subject, &dto.SenderEmail, &dto.RawHTML, &dto.RawText, &dto.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrReceiptNotFound
	}
	if err != nil {
		return nil, err
	}
	return &dto, nil
}

func ListReceiptsTx(ctx context.Context, tx pgx.Tx, statuses []string, limit, offset int) (*ReceiptListResponse, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}

	counts := map[string]int{}
	countRows, err := tx.Query(ctx, `SELECT status::text, COUNT(*)::int FROM receipts GROUP BY status`)
	if err != nil {
		return nil, err
	}
	for countRows.Next() {
		var st string
		var cnt int
		if sErr := countRows.Scan(&st, &cnt); sErr != nil {
			countRows.Close()
			return nil, sErr
		}
		counts[st] = cnt
	}
	countRows.Close()

	var total int
	var rows pgx.Rows
	if len(statuses) > 0 {
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*)::int FROM receipts WHERE status::text = ANY($1)
		`, statuses).Scan(&total); err != nil {
			return nil, err
		}
		rows, err = tx.Query(ctx, `
			SELECT id, workspace_id, sender_email, subject, order_id, merchant_name,
			       total_amount, tax_amount, shipping_amount, discount_amount,
			       receipt_date, status::text, source, parse_method, parse_error, parse_warnings,
			       splits_applied,
			       has_raw_html,
			       has_raw_text,
			       created_at, updated_at
			FROM receipts
			WHERE status::text = ANY($1)
			ORDER BY created_at DESC
			LIMIT $2 OFFSET $3
		`, statuses, limit, offset)
	} else {
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*)::int FROM receipts WHERE status <> 'HANDLED_SYSTEM'
		`).Scan(&total); err != nil {
			return nil, err
		}
		rows, err = tx.Query(ctx, `
			SELECT id, workspace_id, sender_email, subject, order_id, merchant_name,
			       total_amount, tax_amount, shipping_amount, discount_amount,
			       receipt_date, status::text, source, parse_method, parse_error, parse_warnings,
			       splits_applied,
			       has_raw_html,
			       has_raw_text,
			       created_at, updated_at
			FROM receipts
			WHERE status <> 'HANDLED_SYSTEM'
			ORDER BY created_at DESC
			LIMIT $1 OFFSET $2
		`, limit, offset)
	}
	if err != nil {
		return nil, err
	}

	var items []ReceiptDetailDTO
	var ptrs []*ReceiptDetailDTO
	for rows.Next() {
		var dto ReceiptDetailDTO
		var totalAmt, taxAmt, shipAmt, discAmt *decimal.Decimal
		var receiptDate *time.Time
		if sErr := rows.Scan(
			&dto.ID, &dto.WorkspaceID, &dto.SenderEmail, &dto.Subject, &dto.OrderID, &dto.MerchantName,
			&totalAmt, &taxAmt, &shipAmt, &discAmt,
			&receiptDate, &dto.Status, &dto.Source, &dto.ParseMethod, &dto.ParseError, &dto.ParseWarnings,
			&dto.SplitsApplied, &dto.HasRawHTML, &dto.HasRawText, &dto.CreatedAt, &dto.UpdatedAt,
		); sErr != nil {
			rows.Close()
			return nil, sErr
		}
		dto.TotalAmount = formatDecPtr(totalAmt)
		dto.TaxAmount = formatDecPtr(taxAmt)
		dto.ShippingAmount = formatDecPtr(shipAmt)
		dto.DiscountAmount = formatDecPtr(discAmt)
		if receiptDate != nil {
			s := receiptDate.Format("2006-01-02")
			dto.ReceiptDate = &s
		}
		dto.LineItems = []ReceiptLineItemDTO{}
		dto.Attachments = []ReceiptAttachmentMetaDTO{}
		dto.LinkedTransactionIDs = []uuid.UUID{}
		dto.CompanionEmails = []ReceiptCompanionEmailDTO{}
		items = append(items, dto)
	}
	rows.Close()

	for i := range items {
		ptrs = append(ptrs, &items[i])
	}
	if len(ptrs) > 0 {
		if err := loadReceiptChildrenTx(ctx, tx, ptrs); err != nil {
			return nil, err
		}
	}
	if items == nil {
		items = []ReceiptDetailDTO{}
	}

	return &ReceiptListResponse{
		Items:  items,
		Total:  total,
		Counts: counts,
	}, nil
}

func loadReceiptChildrenTx(ctx context.Context, tx pgx.Tx, items []*ReceiptDetailDTO) error {
	byID := make(map[uuid.UUID]*ReceiptDetailDTO, len(items))
	ids := make([]uuid.UUID, 0, len(items))
	for _, it := range items {
		byID[it.ID] = it
		ids = append(ids, it.ID)
	}

	liRows, err := tx.Query(ctx, `
		SELECT id, receipt_id, description, amount, quantity, sort_order, suggested_category_id, matched_transaction_id
		FROM receipt_line_items
		WHERE receipt_id = ANY($1)
		ORDER BY sort_order ASC, created_at ASC
	`, ids)
	if err != nil {
		return err
	}
	for liRows.Next() {
		var rID uuid.UUID
		var li ReceiptLineItemDTO
		var amt decimal.Decimal
		if sErr := liRows.Scan(
			&li.ID, &rID, &li.Description, &amt, &li.Quantity, &li.SortOrder, &li.SuggestedCategoryID, &li.MatchedTransactionID,
		); sErr != nil {
			liRows.Close()
			return sErr
		}
		li.Amount = amt.StringFixed(2)
		if parent, ok := byID[rID]; ok {
			parent.LineItems = append(parent.LineItems, li)
		}
	}
	liRows.Close()

	attRows, err := tx.Query(ctx, `
		SELECT id, receipt_id, filename, content_type, size_bytes, created_at
		FROM receipt_attachments
		WHERE receipt_id = ANY($1)
		ORDER BY created_at ASC
	`, ids)
	if err != nil {
		return err
	}
	for attRows.Next() {
		var rID uuid.UUID
		var att ReceiptAttachmentMetaDTO
		if sErr := attRows.Scan(&att.ID, &rID, &att.Filename, &att.ContentType, &att.SizeBytes, &att.CreatedAt); sErr != nil {
			attRows.Close()
			return sErr
		}
		if parent, ok := byID[rID]; ok {
			parent.Attachments = append(parent.Attachments, att)
		}
	}
	attRows.Close()

	linkRows, err := tx.Query(ctx, `
		SELECT receipt_id, transaction_id
		FROM transaction_receipt_links
		WHERE receipt_id = ANY($1)
	`, ids)
	if err != nil {
		return err
	}
	for linkRows.Next() {
		var rID, txID uuid.UUID
		if sErr := linkRows.Scan(&rID, &txID); sErr != nil {
			linkRows.Close()
			return sErr
		}
		if parent, ok := byID[rID]; ok {
			parent.LinkedTransactionIDs = append(parent.LinkedTransactionIDs, txID)
		}
	}
	linkRows.Close()

	// Surplus emails parked against these receipts (duplicate_of_receipt_id). Only
	// rows that actually carry a body are listed, and the stored has_raw_html /
	// has_raw_text flags stand in for the blobs so this stays cheap on a list read.
	compRows, err := tx.Query(ctx, `
		SELECT id, duplicate_of_receipt_id, subject, sender_email, parse_method,
		       has_raw_html, has_raw_text, created_at
		FROM receipts
		WHERE duplicate_of_receipt_id = ANY($1)
		  AND (has_raw_html OR has_raw_text)
		ORDER BY created_at ASC
	`, ids)
	if err != nil {
		return err
	}
	for compRows.Next() {
		var parentID uuid.UUID
		var comp ReceiptCompanionEmailDTO
		if sErr := compRows.Scan(
			&comp.ID, &parentID, &comp.Subject, &comp.SenderEmail, &comp.ParseMethod,
			&comp.HasRawHTML, &comp.HasRawText, &comp.CreatedAt,
		); sErr != nil {
			compRows.Close()
			return sErr
		}
		if parent, ok := byID[parentID]; ok {
			parent.CompanionEmails = append(parent.CompanionEmails, comp)
		}
	}
	compRows.Close()

	return nil
}

func formatDecPtr(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.StringFixed(2)
	return &s
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func classifyParseErr(err error) string {
	switch {
	case errors.Is(err, parser.ErrOCRUnavailable):
		return "ocr_unavailable"
	case errors.Is(err, parser.ErrEmptyExtraction):
		return "empty_extraction"
	case errors.Is(err, parser.ErrUnsupportedContentType):
		return "unsupported_content_type"
	case errors.Is(err, parser.ErrNoReceiptData):
		return "no_receipt_data"
	default:
		return truncateString(err.Error(), 240)
	}
}

// acquireReceiptMatchLockTx serializes receipt matching and link mutations per workspace.
func acquireReceiptMatchLockTx(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('receipt_match:' || $1::text, 0))`, workspaceID)
	return err
}

// TryMatchReceiptTx runs single or multi-package subset-sum matching of an UNMATCHED
// receipt against unlinked on-budget expense transactions within +/- 5 days.
func TryMatchReceiptTx(ctx context.Context, tx pgx.Tx, workspaceID, receiptID uuid.UUID) ([]uuid.UUID, string, error) {
	if err := acquireReceiptMatchLockTx(ctx, tx, workspaceID); err != nil {
		return nil, "", err
	}

	var status, merchantName string
	var totalAmt *decimal.Decimal
	var receiptDate *time.Time
	var createdAt time.Time
	err := tx.QueryRow(ctx, `
		SELECT status::text, merchant_name, total_amount, receipt_date, created_at
		FROM receipts
		WHERE id = $1
		FOR UPDATE
	`, receiptID).Scan(&status, &merchantName, &totalAmt, &receiptDate, &createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "MISSING", nil
	}
	if err != nil {
		return nil, "", err
	}
	if status != "UNMATCHED" && status != "ORPHANED" {
		return nil, status, nil
	}
	if totalAmt == nil || !totalAmt.IsPositive() || merchantName == "" {
		return nil, "UNMATCHED", nil
	}

	var refDate time.Time
	if receiptDate != nil && !receiptDate.IsZero() {
		refDate = receiptDate.UTC()
	} else {
		refDate = createdAt.UTC()
	}
	minDate := refDate.AddDate(0, 0, -5)
	maxDate := refDate.AddDate(0, 0, 5)

	rows, err := tx.Query(ctx, `
		SELECT t.id, t.amount, t.merchant_raw, COALESCE(t.merchant_clean, ''), t.transaction_date, t.status::text
		FROM transactions t
		JOIN accounts a ON a.id = t.account_id
		WHERE t.workspace_id = $1
		  AND t.parent_transaction_id IS NULL
		  AND t.is_transfer = FALSE
		  AND t.amount < 0
		  AND a.is_on_budget = TRUE
		  AND t.transaction_date >= $2::date
		  AND t.transaction_date <= $3::date
		  AND NOT EXISTS (
			SELECT 1 FROM transaction_receipt_links trl
			WHERE trl.workspace_id = $1
			  AND trl.transaction_id = t.id
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM receipt_rejected_matches rrm
			WHERE rrm.workspace_id = $1
			  AND rrm.receipt_id = $4
			  AND rrm.transaction_id = t.id
		  )
		ORDER BY t.transaction_date DESC, t.created_at DESC
	`, workspaceID, minDate.Format("2006-01-02"), maxDate.Format("2006-01-02"), receiptID)
	if err != nil {
		return nil, "", err
	}
	var candidates []matcher.TxCandidate
	for rows.Next() {
		var c matcher.TxCandidate
		if sErr := rows.Scan(&c.ID, &c.Amount, &c.MerchantRaw, &c.MerchantClean, &c.TransactionDate, &c.Status); sErr != nil {
			rows.Close()
			return nil, "", sErr
		}
		candidates = append(candidates, c)
	}
	rows.Close()

	filtered := matcher.FilterCandidates(merchantName, refDate, candidates)
	res := matcher.FindSubsetMatch(*totalAmt, filtered)
	if res == nil || len(res.MatchedTransactions) == 0 {
		return nil, "UNMATCHED", nil
	}

	suggestedCatID, err := unambiguousSuggestedCategoryTx(ctx, tx, workspaceID, receiptID)
	if err != nil {
		return nil, "", err
	}

	insertedIDs := make([]uuid.UUID, 0, len(res.MatchedTransactions))
	for _, txID := range res.MatchedTransactions {
		tag, err := tx.Exec(ctx, `
			INSERT INTO transaction_receipt_links (transaction_id, receipt_id, workspace_id)
			VALUES ($1, $2, $3)
			ON CONFLICT (transaction_id) DO NOTHING
		`, txID, receiptID, workspaceID)
		if err != nil {
			return nil, "", err
		}
		if tag.RowsAffected() == 0 {
			// Roll back any legs inserted for this subset match so we never persist
			// a partial multi-charge match that does not sum to total_amount.
			if len(insertedIDs) > 0 {
				if _, delErr := tx.Exec(ctx, `
					DELETE FROM transaction_receipt_links
					WHERE receipt_id = $1
					  AND workspace_id = $2
					  AND transaction_id = ANY($3)
				`, receiptID, workspaceID, insertedIDs); delErr != nil {
					return nil, "", delErr
				}
			}
			return nil, "UNMATCHED", nil
		}
		insertedIDs = append(insertedIDs, txID)
	}

	if len(insertedIDs) == 0 {
		return nil, "UNMATCHED", nil
	}

	if suggestedCatID != nil {
		for _, txID := range insertedIDs {
			if _, err := tx.Exec(ctx, `
				UPDATE transactions
				SET category_id = $3,
				    categorized_by = 'RULE',
				    needs_review = TRUE
				WHERE id = $1
				  AND workspace_id = $2
				  AND category_id IS NULL
				  AND planned_income_id IS NULL
				  AND NOT EXISTS (SELECT 1 FROM transactions c WHERE c.parent_transaction_id = transactions.id AND c.workspace_id = $2)
				  AND NOT EXISTS (
				      SELECT 1 FROM month_end_rollover_runs r
				      WHERE r.workspace_id = $2
				        AND r.source_month = COALESCE(transactions.budget_month, date_trunc('month', transactions.transaction_date)::date)
				  )
			`, txID, workspaceID, *suggestedCatID); err != nil {
				return nil, "", err
			}
		}
	}

	newStatus := "MATCHED_SINGLE"
	if len(insertedIDs) > 1 {
		newStatus = "MATCHED_MULTI"
	}

	if _, err := tx.Exec(ctx, `
		UPDATE receipts
		SET status = $1::receipt_status,
		    updated_at = NOW()
		WHERE id = $2
	`, newStatus, receiptID); err != nil {
		return nil, "", err
	}

	return insertedIDs, newStatus, nil
}

// unambiguousSuggestedCategoryTx returns a suggested category ID only when the receipt
// has at least one line item, every line item has a non-null suggested_category_id, all
// line items share that exact category ID, and the category exists in workspaceID.
func unambiguousSuggestedCategoryTx(ctx context.Context, tx pgx.Tx, workspaceID, receiptID uuid.UUID) (*uuid.UUID, error) {
	rows, err := tx.Query(ctx, `
		SELECT rli.suggested_category_id, c.id
		FROM receipt_line_items rli
		LEFT JOIN categories c ON c.id = rli.suggested_category_id AND c.workspace_id = $2
		WHERE rli.receipt_id = $1
	`, receiptID, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var count int
	var shared *uuid.UUID
	for rows.Next() {
		var suggestedID, existingCatID *uuid.UUID
		if err := rows.Scan(&suggestedID, &existingCatID); err != nil {
			return nil, err
		}
		count++
		if suggestedID == nil || existingCatID == nil {
			return nil, nil
		}
		if shared == nil {
			id := *suggestedID
			shared = &id
		} else if *shared != *suggestedID {
			return nil, nil
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if count == 0 {
		return nil, nil
	}
	return shared, nil
}

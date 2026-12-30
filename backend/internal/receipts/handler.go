package receipts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/transaction"
	"github.com/ckchessmaster/budget-app/backend/internal/workspace"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type ReconcileWorkflow interface {
	StartReconcile(ctx context.Context, scope temporalinternal.SyncScope, receiptID uuid.UUID) (string, error)
	StartReparse(ctx context.Context, scope temporalinternal.SyncScope, receiptID uuid.UUID) (string, error)
	SignalResolved(ctx context.Context, scope temporalinternal.SyncScope, receiptID uuid.UUID) error
}

type Handler struct {
	pool        *pgxpool.Pool
	cfg         Config
	txService   transaction.Service
	reconcileWF ReconcileWorkflow
}

func NewHandler(pool *pgxpool.Pool, cfg Config) *Handler {
	return &Handler{
		pool: pool,
		cfg:  cfg,
	}
}

func (h *Handler) WithTransactionService(svc transaction.Service) *Handler {
	h.txService = svc
	return h
}

func (h *Handler) WithReconcileWorkflow(wf ReconcileWorkflow) *Handler {
	h.reconcileWF = wf
	return h
}

type InboundEmailWebhookPayload struct {
	WorkspaceID string `json:"workspace_id"`
	From        string `json:"from"`
	To          string `json:"to"`
	Subject     string `json:"subject"`
	MessageID   string `json:"message_id"`
	RawHTML     string `json:"raw_html"`
	RawText     string `json:"raw_text"`
}

type ReceiptSettingsDTO struct {
	Enabled                bool       `json:"enabled"`
	InboundEmailAlias      string     `json:"inbound_email_alias"`
	LatestVerificationCode *string    `json:"latest_verification_code"`
	LatestVerificationLink *string    `json:"latest_verification_link"`
	VerificationReceivedAt *time.Time `json:"verification_received_at,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// HandleInboundWebhook accepts inbound receipt emails (either raw RFC 822 MIME from the
// Cloudflare Email Worker or JSON payloads), verifies X-Webhook-Secret, resolves the target
// workspace via the non-superuser RLS-safe alias lookup, intercepts Gmail verification codes,
// and stores unmatched receipts + attachments idempotently.
func (h *Handler) HandleInboundWebhook(w http.ResponseWriter, r *http.Request) {
	if !h.cfg.Enabled {
		writeErr(w, http.StatusServiceUnavailable, "receipts_not_configured")
		return
	}

	if !VerifyWebhookSecret(h.cfg.WebhookSecret, r.Header.Get("X-Webhook-Secret")) {
		slog.Warn("rejected inbound receipt webhook with invalid secret")
		writeErr(w, http.StatusUnauthorized, "invalid_webhook_signature")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, MaxWebhookBodyBytes)
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, "payload_too_large")
			return
		}
		writeErr(w, http.StatusBadRequest, "failed_to_read_body")
		return
	}

	email, err := decodeInboundWebhook(r, rawBody)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_email_payload")
		return
	}

	if strings.TrimSpace(email.To) == "" {
		writeErr(w, http.StatusBadRequest, "recipient_required")
		return
	}

	localPart := ExtractAliasLocalPart(email.To)
	if localPart == "" {
		slog.Warn("ignoring inbound receipt with unparseable recipient", "to", email.To)
		writeJSON(w, http.StatusAccepted, map[string]string{
			"status": "ignored",
			"reason": "unknown_alias",
		})
		return
	}

	var wsID, userID uuid.UUID
	var isDemo bool
	err = h.pool.QueryRow(r.Context(), `
		SELECT workspace_id, user_id, is_demo
		FROM receipt_lookup_workspace_by_alias($1)
	`, localPart).Scan(&wsID, &userID, &isDemo)
	if err != nil || wsID == uuid.Nil || userID == uuid.Nil {
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			slog.Error("failed to lookup workspace by receipt alias", "local_part", localPart, "error", err)
			writeErr(w, http.StatusInternalServerError, "alias_lookup_failed")
			return
		}
		slog.Warn("ignoring inbound receipt for unknown workspace alias", "local_part", localPart)
		writeJSON(w, http.StatusAccepted, map[string]string{
			"status": "ignored",
			"reason": "unknown_alias",
		})
		return
	}

	msgID := canonicalMessageID(email)
	sender := truncateString(extractSenderEmail(email.From), 255)
	if sender == "" {
		sender = "unknown@unknown.local"
	}

	scopedCtx := db.WithWorkspaceID(r.Context(), wsID)

	if IsGmailForwardingVerification(email.From) {
		code, detected := ExtractGmailConfirmationCode(email.Subject, email.RawText, email.RawHTML)
		link, linkDetected := ExtractGmailConfirmationLink(email.RawText, email.RawHTML)
		var insertedID uuid.UUID
		var duplicate bool

		txErr := db.WithWorkspaceTx(scopedCtx, h.pool, userID, func(tx pgx.Tx) error {
			scanErr := tx.QueryRow(scopedCtx, `
				INSERT INTO receipts (
					workspace_id, sender_email, subject, merchant_name,
					total_amount, receipt_date, raw_html, raw_text,
					status, source, message_id
				)
				VALUES ($1, $2, $3, 'Google Gmail', NULL, NULL, $4, $5, 'HANDLED_SYSTEM', 'EMAIL', $6)
				ON CONFLICT (workspace_id, message_id) WHERE message_id IS NOT NULL DO NOTHING
				RETURNING id
			`, wsID, sender, nullableText(email.Subject), nullableText(email.RawHTML), nullableText(email.RawText), msgID).Scan(&insertedID)
			if errors.Is(scanErr, pgx.ErrNoRows) {
				duplicate = true
				return nil
			}
			if scanErr != nil {
				return scanErr
			}

			if detected || linkDetected {
				if _, upErr := tx.Exec(scopedCtx, `
					UPDATE workspace_settings
					SET gmail_verification_code = NULLIF($1, ''),
					    gmail_verification_link = NULLIF($2, ''),
					    gmail_verification_received_at = NOW(),
					    gmail_verification_dismissed_at = NULL,
					    updated_at = NOW()
					WHERE workspace_id = $3
				`, code, link, wsID); upErr != nil {
					return upErr
				}
			}
			return nil
		})
		if txErr != nil {
			slog.Error("failed to persist Gmail forwarding verification email", "workspace_id", wsID, "is_demo", isDemo, "error", txErr)
			writeErr(w, http.StatusInternalServerError, "failed_to_store_receipt")
			return
		}

		writeJSON(w, http.StatusAccepted, map[string]any{
			"status":                     "handled_system",
			"verification_code_detected": detected,
			"verification_link_detected": linkDetected,
			"duplicate":                  duplicate,
		})
		return
	}

	var receiptID uuid.UUID
	var duplicate bool
	var dedup amazonDedupOutcome
	txErr := db.WithWorkspaceTx(scopedCtx, h.pool, userID, func(tx pgx.Tx) error {
		scanErr := tx.QueryRow(scopedCtx, `
			INSERT INTO receipts (
				workspace_id, sender_email, subject, merchant_name,
				total_amount, receipt_date, raw_html, raw_text,
				status, source, message_id
			)
			VALUES ($1, $2, $3, '', NULL, NULL, $4, $5, 'UNMATCHED', 'EMAIL', $6)
			ON CONFLICT (workspace_id, message_id) WHERE message_id IS NOT NULL DO NOTHING
			RETURNING id
		`, wsID, sender, nullableText(email.Subject), nullableText(email.RawHTML), nullableText(email.RawText), msgID).Scan(&receiptID)
		if errors.Is(scanErr, pgx.ErrNoRows) {
			duplicate = true
			return nil
		}
		if scanErr != nil {
			return scanErr
		}

		for _, att := range email.Attachments {
			if _, attErr := tx.Exec(scopedCtx, `
				INSERT INTO receipt_attachments (
					workspace_id, receipt_id, filename, content_type, size_bytes, data
				)
				VALUES ($1, $2, $3, $4, $5, $6)
			`, wsID, receiptID, att.Filename, att.ContentType, len(att.Data), att.Data); attErr != nil {
				return attErr
			}
		}

		// Run fast in-memory HTML/text Tier 1 parsing inline without blocking on CLI OCR.
		if parseErr := tryInlineParseEmailTx(scopedCtx, tx, wsID, receiptID, email); parseErr != nil {
			return parseErr
		}

		// Amazon sends one email per order lifecycle stage. Decide here, while the
		// fresh parse is still in this transaction, whether this message is a surplus
		// copy of an order that already has a receipt.
		outcome, dedupErr := reconcileInboundAmazonOrderTx(scopedCtx, tx, wsID, receiptID)
		if dedupErr != nil {
			return dedupErr
		}
		dedup = outcome
		return nil
	})
	if txErr != nil {
		slog.Error("failed to persist inbound receipt", "workspace_id", wsID, "error", txErr)
		writeErr(w, http.StatusInternalServerError, "failed_to_store_receipt")
		return
	}

	// A surplus Amazon email is parked, not queued: starting ReceiptReconcileWorkflow
	// for it would only guarantee a false ORPHANED seven days from now.
	if !duplicate && dedup.HandledSystem {
		resp := map[string]any{
			"status":    "handled_system",
			"reason":    dedup.Reason,
			"duplicate": false,
			"enriched":  dedup.Enriched,
		}
		if receiptID != uuid.Nil {
			resp["receipt_id"] = receiptID
		}
		if dedup.CanonicalID != nil {
			resp["canonical_receipt_id"] = *dedup.CanonicalID
		}
		// Log the canonical id by value: a nil *uuid.UUID would reach fmt as a nil
		// pointer receiver and print a panic string instead of an id.
		var canonicalLog any
		if dedup.CanonicalID != nil {
			canonicalLog = *dedup.CanonicalID
		}
		slog.Info("parked duplicate Amazon order email",
			"workspace_id", wsID, "receipt_id", receiptID,
			"reason", dedup.Reason, "canonical_receipt_id", canonicalLog,
			"enriched", dedup.Enriched)
		writeJSON(w, http.StatusAccepted, resp)
		return
	}

	resp := map[string]any{
		"status":    "accepted",
		"duplicate": duplicate,
	}
	if receiptID != uuid.Nil {
		resp["receipt_id"] = receiptID
		if !duplicate && h.reconcileWF != nil {
			if _, wfErr := h.reconcileWF.StartReconcile(r.Context(), temporalinternal.SyncScope{
				WorkspaceID: wsID,
				UserID:      userID,
			}, receiptID); wfErr != nil {
				slog.Warn("failed to start ReceiptReconcileWorkflow on webhook", "receipt_id", receiptID, "error", wfErr)
			}
		}
	}
	writeJSON(w, http.StatusAccepted, resp)
}

// GetReceiptSettings returns the active workspace's formatted inbound receipt email alias
// and the latest intercepted Gmail forwarding verification code (if not dismissed).
func (h *Handler) GetReceiptSettings(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var dto ReceiptSettingsDTO
	dto.Enabled = h.cfg.Enabled

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, wsErr := db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}

		var storedAlias string
		var code, link *string
		var receivedAt, dismissedAt *time.Time
		scanErr := tx.QueryRow(r.Context(), `
			SELECT inbound_receipt_alias, gmail_verification_code, gmail_verification_link,
			       gmail_verification_received_at, gmail_verification_dismissed_at
			FROM workspace_settings
			WHERE workspace_id = $1
		`, wsID).Scan(&storedAlias, &code, &link, &receivedAt, &dismissedAt)
		if errors.Is(scanErr, pgx.ErrNoRows) {
			return nil
		}
		if scanErr != nil {
			return scanErr
		}

		dto.InboundEmailAlias = workspace.FormatReceiptAlias(storedAlias, h.cfg.Domain)
		hasCode := code != nil && strings.TrimSpace(*code) != ""
		hasLink := link != nil && strings.TrimSpace(*link) != ""
		if hasCode || hasLink {
			dismissed := dismissedAt != nil && (receivedAt == nil || !dismissedAt.Before(*receivedAt))
			if !dismissed {
				if hasCode {
					trimmedCode := strings.TrimSpace(*code)
					dto.LatestVerificationCode = &trimmedCode
				}
				if hasLink {
					trimmedLink := strings.TrimSpace(*link)
					dto.LatestVerificationLink = &trimmedLink
				}
				dto.VerificationReceivedAt = receivedAt
			}
		}
		return nil
	})
	if err != nil {
		slog.Error("failed to load receipt settings", "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_load_receipt_settings")
		return
	}

	writeJSON(w, http.StatusOK, dto)
}

// DismissVerificationCode hides the currently intercepted Gmail forwarding verification
// code banner for the active workspace until a newer verification email arrives.
func (h *Handler) DismissVerificationCode(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, wsErr := db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		_, execErr := tx.Exec(r.Context(), `
			UPDATE workspace_settings
			SET gmail_verification_dismissed_at = NOW(),
			    updated_at = NOW()
			WHERE workspace_id = $1
		`, wsID)
		return execErr
	})
	if err != nil {
		slog.Error("failed to dismiss receipt verification code", "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_dismiss_verification")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func decodeInboundWebhook(r *http.Request, rawBody []byte) (*InboundEmail, error) {
	mediaType := ""
	if ct := r.Header.Get("Content-Type"); ct != "" {
		if parsed, _, err := mime.ParseMediaType(ct); err == nil {
			mediaType = strings.ToLower(strings.TrimSpace(parsed))
		}
	}

	if mediaType == "application/json" {
		var payload InboundEmailWebhookPayload
		if err := json.Unmarshal(rawBody, &payload); err != nil {
			return nil, err
		}
		return &InboundEmail{
			From:      strings.TrimSpace(payload.From),
			To:        strings.TrimSpace(payload.To),
			Subject:   strings.TrimSpace(payload.Subject),
			MessageID: strings.TrimSpace(payload.MessageID),
			RawHTML:   payload.RawHTML,
			RawText:   payload.RawText,
		}, nil
	}

	return ParseRawMIMEEmail(rawBody, r.Header.Get("X-Envelope-From"), r.Header.Get("X-Envelope-To"))
}

func canonicalMessageID(email *InboundEmail) string {
	id := strings.TrimSpace(email.MessageID)
	if id != "" {
		return truncateString(id, 255)
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s|%s|%s|%d|%d|",
		strings.ToLower(strings.TrimSpace(email.From)),
		strings.ToLower(strings.TrimSpace(email.To)),
		strings.TrimSpace(email.Subject),
		len(email.RawHTML),
		len(email.RawText),
	)
	_, _ = h.Write([]byte(truncateString(email.RawHTML, 256)))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(truncateString(email.RawText, 256)))
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func extractSenderEmail(from string) string {
	trimmed := strings.TrimSpace(from)
	if trimmed == "" {
		return ""
	}
	if addr, err := mail.ParseAddress(trimmed); err == nil && addr != nil {
		return strings.TrimSpace(addr.Address)
	}
	return trimmed
}

func nullableText(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

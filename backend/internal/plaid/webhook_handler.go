package plaid

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/google/uuid"
)

type webhookPayload struct {
	WebhookType string `json:"webhook_type"`
	WebhookCode string `json:"webhook_code"`
	ItemID      string `json:"item_id"`
	Error       *struct {
		ErrorType    string `json:"error_type"`
		ErrorCode    string `json:"error_code"`
		ErrorMessage string `json:"error_message"`
	} `json:"error"`
}

// HandleWebhook verifies Plaid's ES256 Plaid-Verification JWT and handles
// SYNC_UPDATES_AVAILABLE, ITEM_LOGIN_REQUIRED, and USER_PERMISSION_REVOKED events.
func (h *Handler) HandleWebhook(w http.ResponseWriter, r *http.Request) {
	if !h.cfg.Enabled || h.verifier == nil {
		writeErr(w, http.StatusServiceUnavailable, "plaid_not_configured")
		return
	}

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "failed_to_read_body")
		return
	}

	if err := h.verifier.Verify(r.Context(), r.Header.Get("Plaid-Verification"), rawBody); err != nil {
		slog.Warn("rejected Plaid webhook with invalid signature", "error", err)
		writeErr(w, http.StatusUnauthorized, "invalid_webhook_signature")
		return
	}

	var payload webhookPayload
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}

	itemID := strings.TrimSpace(payload.ItemID)
	if itemID == "" {
		writeJSON(w, http.StatusOK, map[string]bool{"received": true})
		return
	}

	var itemUUID, wsID, userID uuid.UUID
	var itemStatus string
	var plaidEnabled bool
	err = h.pool.QueryRow(r.Context(), `
		SELECT id, workspace_id, user_id, status, plaid_enabled
		FROM plaid_lookup_item_for_webhook($1)
	`, itemID).Scan(&itemUUID, &wsID, &userID, &itemStatus, &plaidEnabled)
	if err != nil {
		// Unknown or already-deleted workspace item: acknowledge idempotently.
		writeJSON(w, http.StatusOK, map[string]bool{"received": true})
		return
	}

	wType := strings.ToUpper(strings.TrimSpace(payload.WebhookType))
	wCode := strings.ToUpper(strings.TrimSpace(payload.WebhookCode))

	switch wType {
	case "TRANSACTIONS":
		switch wCode {
		case "SYNC_UPDATES_AVAILABLE", "INITIAL_UPDATE", "HISTORICAL_UPDATE", "DEFAULT_UPDATE":
			if itemStatus == "active" && plaidEnabled && h.syncWF != nil {
				if _, wfErr := h.syncWF.StartItemSync(r.Context(), temporalinternal.SyncScope{
					WorkspaceID: wsID,
					UserID:      userID,
				}, itemUUID); wfErr != nil {
					slog.Warn("failed to start PlaidSyncWorkflow from webhook", "plaid_item_id", itemID, "error", wfErr)
				}
			}
		}
	case "ITEM":
		switch wCode {
		case "ERROR":
			if payload.Error != nil && strings.EqualFold(payload.Error.ErrorCode, "ITEM_LOGIN_REQUIRED") {
				errMsg := payload.Error.ErrorCode
				if payload.Error.ErrorMessage != "" {
					errMsg = payload.Error.ErrorMessage
				}
				if _, dbErr := h.pool.Exec(r.Context(), `
					SELECT plaid_set_item_status_from_webhook($1, 'login_required', $2)
				`, itemID, errMsg); dbErr != nil {
					slog.Error("failed to mark plaid item login_required from webhook", "plaid_item_id", itemID, "error", dbErr)
				}
			}
		case "USER_PERMISSION_REVOKED":
			if _, dbErr := h.pool.Exec(r.Context(), `
				SELECT plaid_set_item_status_from_webhook($1, 'revoked', 'USER_PERMISSION_REVOKED')
			`, itemID); dbErr != nil {
				slog.Error("failed to mark plaid item revoked from webhook", "plaid_item_id", itemID, "error", dbErr)
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]bool{"received": true})
}

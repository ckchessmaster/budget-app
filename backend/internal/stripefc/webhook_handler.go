package stripefc

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type webhookFCBalanceData struct {
	AsOf    int64            `json:"as_of"`
	Type    string           `json:"type"`
	Current map[string]int64 `json:"current"`
	Cash    *struct {
		Available map[string]int64 `json:"available"`
	} `json:"cash"`
	Credit *struct {
		Used map[string]int64 `json:"used"`
	} `json:"credit"`
}

type webhookFCAccountData struct {
	ID                 string                `json:"id"`
	Status             string                `json:"status"`
	Category           string                `json:"category"`
	Balance            *webhookFCBalanceData `json:"balance"`
	TransactionRefresh *struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	} `json:"transaction_refresh"`
	BalanceRefresh *struct {
		Status string `json:"status"`
	} `json:"balance_refresh"`
}

func snapshotFromWebhookBalance(category string, bal *webhookFCBalanceData) *BalanceSnapshot {
	if bal == nil {
		return nil
	}
	asOf := time.Now().UTC()
	if bal.AsOf > 0 {
		asOf = time.Unix(bal.AsOf, 0).UTC()
	}

	if (strings.EqualFold(bal.Type, "credit") || strings.EqualFold(category, "credit")) && bal.Credit != nil {
		if cur, usedCents, ok := pickCurrencyCents(bal.Credit.Used); ok {
			return &BalanceSnapshot{
				LedgerBalance: LedgerBalanceFromStripe("credit", category, usedCents),
				AsOf:          asOf,
				Currency:      cur,
			}
		}
	}
	if cur, curCents, ok := pickCurrencyCents(bal.Current); ok {
		return &BalanceSnapshot{
			LedgerBalance: decimal.New(curCents, -2).Round(2),
			AsOf:          asOf,
			Currency:      cur,
		}
	}
	if bal.Cash != nil {
		if cur, availCents, ok := pickCurrencyCents(bal.Cash.Available); ok {
			return &BalanceSnapshot{
				LedgerBalance: LedgerBalanceFromStripe("cash", category, availCents),
				AsOf:          asOf,
				Currency:      cur,
			}
		}
	}
	return nil
}

// HandleWebhook verifies Stripe-Signature and handles Financial Connections lifecycle events:
// - financial_connections.account.refreshed_transactions
// - financial_connections.account.upcoming_deactivation
// - financial_connections.account.deactivated
// - financial_connections.account.disconnected
func (h *Handler) HandleWebhook(w http.ResponseWriter, r *http.Request) {
	if !h.cfg.Enabled || h.client == nil {
		writeErr(w, http.StatusServiceUnavailable, "stripe_not_configured")
		return
	}

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "failed_to_read_body")
		return
	}

	sigHeader := r.Header.Get("Stripe-Signature")
	event, err := h.client.ConstructWebhookEvent(rawBody, sigHeader)
	if err != nil {
		slog.Warn("rejected Stripe webhook with invalid signature", "error", err)
		writeErr(w, http.StatusUnauthorized, "invalid_webhook_signature")
		return
	}

	if !strings.HasPrefix(string(event.Type), "financial_connections.account.") {
		writeJSON(w, http.StatusOK, map[string]bool{"received": true})
		return
	}

	var acct webhookFCAccountData
	if event.Data != nil && len(event.Data.Raw) > 0 {
		if err := json.Unmarshal(event.Data.Raw, &acct); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid_event_data")
			return
		}
	}

	fcaID := strings.TrimSpace(acct.ID)
	if fcaID == "" {
		writeJSON(w, http.StatusOK, map[string]bool{"received": true})
		return
	}

	var acctUUID, wsID, userID uuid.UUID
	var acctStatus string
	var stripeEnabled bool
	err = h.pool.QueryRow(r.Context(), `
		SELECT id, workspace_id, user_id, status, stripe_enabled
		FROM stripe_lookup_account_for_webhook($1)
	`, fcaID).Scan(&acctUUID, &wsID, &userID, &acctStatus, &stripeEnabled)
	if err != nil {
		// Unknown or already-removed account: acknowledge idempotently.
		writeJSON(w, http.StatusOK, map[string]bool{"received": true})
		return
	}

	switch string(event.Type) {
	case "financial_connections.account.refreshed_transactions":
		if acct.TransactionRefresh != nil && strings.EqualFold(acct.TransactionRefresh.Status, "succeeded") {
			if (acctStatus == "active" || acctStatus == "upcoming_deactivation") && stripeEnabled && h.syncWF != nil {
				if _, wfErr := h.syncWF.StartAccountSync(r.Context(), temporalinternal.SyncScope{
					WorkspaceID: wsID,
					UserID:      userID,
				}, acctUUID); wfErr != nil {
					slog.Warn("failed to start StripeSyncWorkflow from webhook", "stripe_account_id", fcaID, "error", wfErr)
				}
			}
		}
	case "financial_connections.account.refreshed_balance":
		if acct.BalanceRefresh != nil && strings.EqualFold(acct.BalanceRefresh.Status, "failed") {
			slog.Warn("Stripe balance refresh failed via webhook", "stripe_account_id", fcaID)
			break
		}
		if acct.BalanceRefresh == nil || strings.EqualFold(acct.BalanceRefresh.Status, "succeeded") {
			snap := snapshotFromWebhookBalance(acct.Category, acct.Balance)
			if snap == nil {
				var getErr error
				snap, getErr = h.client.GetAccountBalance(r.Context(), fcaID)
				if getErr != nil {
					slog.Warn("Stripe GetAccountBalance fallback failed in webhook", "stripe_account_id", fcaID, "error", getErr)
				}
			}
			if snap != nil {
				if _, dbErr := h.pool.Exec(r.Context(), `
					SELECT stripe_apply_balance_from_webhook($1, $2, $3)
				`, fcaID, snap.LedgerBalance, snap.AsOf); dbErr != nil {
					slog.Error("failed to apply stripe balance from webhook", "stripe_account_id", fcaID, "error", dbErr)
				}
			}
		}
	case "financial_connections.account.upcoming_deactivation":
		if _, dbErr := h.pool.Exec(r.Context(), `
			SELECT stripe_set_account_status_from_webhook($1, 'upcoming_deactivation', '')
		`, fcaID); dbErr != nil {
			slog.Error("failed to mark stripe account upcoming_deactivation", "stripe_account_id", fcaID, "error", dbErr)
		}
	case "financial_connections.account.deactivated":
		if _, dbErr := h.pool.Exec(r.Context(), `
			SELECT stripe_set_account_status_from_webhook($1, 'deactivated', 'Account deactivated; re-authentication required')
		`, fcaID); dbErr != nil {
			slog.Error("failed to mark stripe account deactivated", "stripe_account_id", fcaID, "error", dbErr)
		}
	case "financial_connections.account.disconnected":
		if _, dbErr := h.pool.Exec(r.Context(), `
			SELECT stripe_set_account_status_from_webhook($1, 'disconnected', 'Account disconnected by user or institution')
		`, fcaID); dbErr != nil {
			slog.Error("failed to mark stripe account disconnected", "stripe_account_id", fcaID, "error", dbErr)
		}
	}

	writeJSON(w, http.StatusOK, map[string]bool{"received": true})
}

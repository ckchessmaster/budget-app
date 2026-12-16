package stripefc

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

const monthlyCostPerInstitution = 0.30

type AdminStripeAccountDTO struct {
	ID                     uuid.UUID        `json:"id"`
	WorkspaceID            uuid.UUID        `json:"workspace_id"`
	StripeAccountID        string           `json:"stripe_account_id"`
	InstitutionName        string           `json:"institution_name"`
	DisplayName            string           `json:"display_name"`
	Last4                  *string          `json:"last4,omitempty"`
	Category               string           `json:"category"`
	Subcategory            string           `json:"subcategory"`
	Status                 string           `json:"status"`
	SubscribedTransactions bool             `json:"subscribed_transactions"`
	LastSyncedAt           *time.Time       `json:"last_synced_at,omitempty"`
	LastSyncStatus         string           `json:"last_sync_status"`
	LastSyncError          *string          `json:"last_sync_error,omitempty"`
	LastKnownBalance       *decimal.Decimal `json:"last_known_balance,omitempty"`
	LastBalanceAsOf        *time.Time       `json:"last_balance_as_of,omitempty"`
	LastBalanceRefreshedAt *time.Time       `json:"last_balance_refreshed_at,omitempty"`
	CreatedAt              time.Time        `json:"created_at"`
	RemovedAt              *time.Time       `json:"removed_at,omitempty"`
}

type AdminStripeWorkspaceDTO struct {
	WorkspaceID             uuid.UUID               `json:"workspace_id"`
	WorkspaceName           string                  `json:"workspace_name"`
	OwnerEmail              string                  `json:"owner_email"`
	StripeEnabled           bool                    `json:"stripe_enabled"`
	StripeMaxConnections    int                     `json:"stripe_max_connections"`
	ActiveInstitutionsCount int                     `json:"active_institutions_count"`
	Accounts                []AdminStripeAccountDTO `json:"accounts"`
}

type AdminStripeOverviewDTO struct {
	Configured              bool                      `json:"configured"`
	ActiveInstitutionsCount int                       `json:"active_institutions_count"`
	EstimatedMonthlyCostUSD float64                   `json:"estimated_monthly_cost_usd"`
	Workspaces              []AdminStripeWorkspaceDTO `json:"workspaces"`
}

func (h *Handler) AdminOverview(w http.ResponseWriter, r *http.Request) {
	out := AdminStripeOverviewDTO{
		Configured: h.cfg.Enabled && h.client != nil,
		Workspaces: []AdminStripeWorkspaceDTO{},
	}

	err := db.WithPlatformAdminTx(r.Context(), h.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `
			SELECT active_institutions_count FROM stripe_global_institution_counts()
		`).Scan(&out.ActiveInstitutionsCount); err != nil {
			return err
		}
		out.EstimatedMonthlyCostUSD = float64(out.ActiveInstitutionsCount) * monthlyCostPerInstitution

		wsRows, err := tx.Query(r.Context(), `
			SELECT awo.workspace_id, awo.workspace_name, COALESCE(awo.owner_email, ''),
			       COALESCE(q.stripe_enabled, FALSE), COALESCE(q.stripe_max_connections, 1)
			FROM admin_workspace_overview awo
			LEFT JOIN workspace_stripe_quotas q ON q.workspace_id = awo.workspace_id
			ORDER BY awo.created_at DESC
		`)
		if err != nil {
			return err
		}

		var order []uuid.UUID
		byWS := make(map[uuid.UUID]*AdminStripeWorkspaceDTO)
		activeInstsByWS := make(map[uuid.UUID]map[string]struct{})
		for wsRows.Next() {
			var row AdminStripeWorkspaceDTO
			if err := wsRows.Scan(
				&row.WorkspaceID, &row.WorkspaceName, &row.OwnerEmail,
				&row.StripeEnabled, &row.StripeMaxConnections,
			); err != nil {
				wsRows.Close()
				return err
			}
			row.Accounts = []AdminStripeAccountDTO{}
			order = append(order, row.WorkspaceID)
			byWS[row.WorkspaceID] = &row
			activeInstsByWS[row.WorkspaceID] = make(map[string]struct{})
		}
		wsRows.Close()
		if err := wsRows.Err(); err != nil {
			return err
		}

		acctRows, err := tx.Query(r.Context(), `
			SELECT id, workspace_id, stripe_account_id, institution_name, display_name,
			       last4, category, subcategory, status, subscribed_transactions,
			       last_synced_at, last_sync_status, last_sync_error,
			       last_known_balance, last_balance_as_of, last_balance_refreshed_at,
			       created_at, removed_at
			FROM admin_stripe_list_accounts()
		`)
		if err != nil {
			return err
		}
		defer acctRows.Close()

		for acctRows.Next() {
			var it AdminStripeAccountDTO
			if err := acctRows.Scan(
				&it.ID, &it.WorkspaceID, &it.StripeAccountID, &it.InstitutionName, &it.DisplayName,
				&it.Last4, &it.Category, &it.Subcategory, &it.Status, &it.SubscribedTransactions,
				&it.LastSyncedAt, &it.LastSyncStatus, &it.LastSyncError,
				&it.LastKnownBalance, &it.LastBalanceAsOf, &it.LastBalanceRefreshedAt,
				&it.CreatedAt, &it.RemovedAt,
			); err != nil {
				return err
			}
			if ws, ok := byWS[it.WorkspaceID]; ok {
				ws.Accounts = append(ws.Accounts, it)
				if statusCountsAgainstCap(it.Status) {
					activeInstsByWS[it.WorkspaceID][NormalizeInstitutionName(it.InstitutionName)] = struct{}{}
				}
			}
		}
		if err := acctRows.Err(); err != nil {
			return err
		}

		for _, wsID := range order {
			ws := byWS[wsID]
			ws.ActiveInstitutionsCount = len(activeInstsByWS[wsID])
			out.Workspaces = append(out.Workspaces, *ws)
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_load_stripe_overview")
		return
	}

	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) UpdateWorkspaceQuota(w http.ResponseWriter, r *http.Request) {
	callerID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	wsID, err := uuid.Parse(chi.URLParam(r, "workspaceId"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_workspace_id")
		return
	}

	var req struct {
		StripeEnabled        *bool `json:"stripe_enabled"`
		StripeMaxConnections *int  `json:"stripe_max_connections"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}
	if req.StripeEnabled == nil || req.StripeMaxConnections == nil || *req.StripeMaxConnections < 0 {
		writeErr(w, http.StatusBadRequest, "invalid_quota_payload")
		return
	}

	var notFound bool
	err = db.WithPlatformAdminTx(r.Context(), h.pool, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(r.Context(), `
			SELECT EXISTS(SELECT 1 FROM admin_workspace_overview WHERE workspace_id = $1)
		`, wsID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			notFound = true
			return nil
		}

		_, err := tx.Exec(r.Context(), `
			INSERT INTO workspace_stripe_quotas (
				workspace_id, stripe_enabled, stripe_max_connections, updated_by_admin_id, updated_at
			)
			VALUES ($1, $2, $3, $4, NOW())
			ON CONFLICT (workspace_id) DO UPDATE
			SET stripe_enabled = EXCLUDED.stripe_enabled,
			    stripe_max_connections = EXCLUDED.stripe_max_connections,
			    updated_by_admin_id = EXCLUDED.updated_by_admin_id,
			    updated_at = NOW()
		`, wsID, *req.StripeEnabled, *req.StripeMaxConnections, callerID)
		return err
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_update_workspace_quota")
		return
	}
	if notFound {
		writeErr(w, http.StatusNotFound, "workspace_not_found")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"workspace_id":           wsID,
		"stripe_enabled":         *req.StripeEnabled,
		"stripe_max_connections": *req.StripeMaxConnections,
	})
}

func (h *Handler) AdminDisconnectAccount(w http.ResponseWriter, r *http.Request) {
	acctID, err := uuid.Parse(chi.URLParam(r, "accountId"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_account_id")
		return
	}

	var fcaID, status string
	var notFound bool

	err = db.WithPlatformAdminTx(r.Context(), h.pool, func(tx pgx.Tx) error {
		var foundID, wsID uuid.UUID
		qErr := tx.QueryRow(r.Context(), `
			SELECT id, workspace_id, stripe_account_id, status
			FROM admin_stripe_get_account_for_disconnect($1)
		`, acctID).Scan(&foundID, &wsID, &fcaID, &status)
		if errors.Is(qErr, pgx.ErrNoRows) {
			notFound = true
			return nil
		}
		return qErr
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_lookup_stripe_account")
		return
	}
	if notFound {
		writeErr(w, http.StatusNotFound, "stripe_account_not_found")
		return
	}

	if status != "removed" && h.client != nil && h.cfg.Enabled {
		if unsubErr := h.client.UnsubscribeTransactions(r.Context(), fcaID); unsubErr != nil {
			slog.Warn("Admin Stripe UnsubscribeTransactions failed", "account_id", acctID, "error", unsubErr)
		}
		if discErr := h.client.DisconnectAccount(r.Context(), fcaID); discErr != nil {
			if r.URL.Query().Get("force") != "true" {
				slog.Error("Admin Stripe DisconnectAccount failed", "account_id", acctID, "error", discErr)
				writeErr(w, http.StatusBadGateway, "stripe_disconnect_failed")
				return
			}
		}
	}

	var marked bool
	err = db.WithPlatformAdminTx(r.Context(), h.pool, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), `SELECT admin_stripe_mark_account_removed($1)`, acctID).Scan(&marked)
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_disconnect_stripe_account")
		return
	}
	if !marked {
		writeErr(w, http.StatusNotFound, "stripe_account_not_found")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) AdminRefreshBalance(w http.ResponseWriter, r *http.Request) {
	if !h.cfg.Enabled || h.client == nil {
		writeErr(w, http.StatusServiceUnavailable, "stripe_not_configured")
		return
	}

	acctID, err := uuid.Parse(chi.URLParam(r, "accountId"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_account_id")
		return
	}

	var fcaID, status string
	var notFound bool
	err = db.WithPlatformAdminTx(r.Context(), h.pool, func(tx pgx.Tx) error {
		var foundID, wsID uuid.UUID
		qErr := tx.QueryRow(r.Context(), `
			SELECT id, workspace_id, stripe_account_id, status
			FROM admin_stripe_get_account_for_disconnect($1)
		`, acctID).Scan(&foundID, &wsID, &fcaID, &status)
		if errors.Is(qErr, pgx.ErrNoRows) {
			notFound = true
			return nil
		}
		return qErr
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_lookup_stripe_account")
		return
	}
	if notFound {
		writeErr(w, http.StatusNotFound, "stripe_account_not_found")
		return
	}
	if status != "active" && status != "upcoming_deactivation" {
		writeErr(w, http.StatusConflict, "stripe_account_not_active")
		return
	}

	res, err := h.client.RefreshBalance(r.Context(), fcaID)
	if err != nil {
		if IsMissingBalancesPermissionError(err) {
			writeErr(w, http.StatusConflict, "balances_permission_missing")
			return
		}
		slog.Error("Admin Stripe RefreshBalance failed", "account_id", acctID, "error", err)
		writeErr(w, http.StatusBadGateway, "stripe_balance_refresh_failed")
		return
	}

	if res != nil && strings.EqualFold(res.Status, "succeeded") {
		snap := res.Snapshot
		if snap == nil {
			snap, _ = h.client.GetAccountBalance(r.Context(), fcaID)
		}
		if snap != nil {
			var applied bool
			if dbErr := db.WithPlatformAdminTx(r.Context(), h.pool, func(tx pgx.Tx) error {
				return tx.QueryRow(r.Context(), `
					SELECT admin_stripe_apply_balance($1, $2, $3)
				`, acctID, snap.LedgerBalance, snap.AsOf).Scan(&applied)
			}); dbErr != nil {
				writeErr(w, http.StatusInternalServerError, "failed_to_persist_stripe_balance")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"status":  "refreshed",
				"balance": snap.LedgerBalance,
				"as_of":   snap.AsOf,
			})
			return
		}
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"status": "pending",
	})
}

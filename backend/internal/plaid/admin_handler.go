package plaid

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
)

type AdminPlaidItemDTO struct {
	ID              uuid.UUID  `json:"id"`
	WorkspaceID     *uuid.UUID `json:"workspace_id,omitempty"`
	PlaidItemID     string     `json:"plaid_item_id"`
	InstitutionID   string     `json:"institution_id"`
	InstitutionName string     `json:"institution_name"`
	Status          string     `json:"status"`
	LastSyncedAt    *time.Time `json:"last_synced_at,omitempty"`
	LastSyncStatus  string     `json:"last_sync_status"`
	LastSyncError   *string    `json:"last_sync_error,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	RemovedAt       *time.Time `json:"removed_at,omitempty"`
}

type AdminPlaidWorkspaceDTO struct {
	WorkspaceID      uuid.UUID           `json:"workspace_id"`
	WorkspaceName    string              `json:"workspace_name"`
	OwnerEmail       string              `json:"owner_email"`
	PlaidEnabled     bool                `json:"plaid_enabled"`
	MaxAllowedItems  int                 `json:"max_allowed_items"`
	ActiveItemsCount int                 `json:"active_items_count"`
	Items            []AdminPlaidItemDTO `json:"items"`
}

type AdminPlaidOverviewDTO struct {
	Configured           bool                     `json:"configured"`
	Env                  string                   `json:"env"`
	IsTrialMode          bool                     `json:"is_trial_mode"`
	GlobalItemLimit      int                      `json:"global_item_limit"`
	ActiveItemsCount     int                      `json:"active_items_count"`
	LifetimeItemsCreated int                      `json:"lifetime_items_created"`
	Workspaces           []AdminPlaidWorkspaceDTO `json:"workspaces"`
}

func (h *Handler) AdminOverview(w http.ResponseWriter, r *http.Request) {
	out := AdminPlaidOverviewDTO{
		Configured: h.cfg.Enabled && h.client != nil,
		Env:        h.cfg.Env,
		Workspaces: []AdminPlaidWorkspaceDTO{},
	}

	err := db.WithPlatformAdminTx(r.Context(), h.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `
			SELECT is_trial_mode, global_item_limit FROM plaid_system_settings WHERE id = 1
		`).Scan(&out.IsTrialMode, &out.GlobalItemLimit); err != nil {
			return err
		}

		if err := tx.QueryRow(r.Context(), `
			SELECT active_items_count, lifetime_items_created FROM plaid_global_item_counts()
		`).Scan(&out.ActiveItemsCount, &out.LifetimeItemsCreated); err != nil {
			return err
		}

		wsRows, err := tx.Query(r.Context(), `
			SELECT awo.workspace_id, awo.workspace_name, COALESCE(awo.owner_email, ''),
			       COALESCE(q.plaid_enabled, FALSE), COALESCE(q.max_allowed_items, 0)
			FROM admin_workspace_overview awo
			LEFT JOIN workspace_plaid_quotas q ON q.workspace_id = awo.workspace_id
			ORDER BY awo.created_at DESC
		`)
		if err != nil {
			return err
		}

		var order []uuid.UUID
		byWS := make(map[uuid.UUID]*AdminPlaidWorkspaceDTO)
		for wsRows.Next() {
			var row AdminPlaidWorkspaceDTO
			if err := wsRows.Scan(
				&row.WorkspaceID, &row.WorkspaceName, &row.OwnerEmail,
				&row.PlaidEnabled, &row.MaxAllowedItems,
			); err != nil {
				wsRows.Close()
				return err
			}
			row.Items = []AdminPlaidItemDTO{}
			order = append(order, row.WorkspaceID)
			byWS[row.WorkspaceID] = &row
		}
		wsRows.Close()
		if err := wsRows.Err(); err != nil {
			return err
		}

		itemRows, err := tx.Query(r.Context(), `
			SELECT id, workspace_id, plaid_item_id, institution_id, institution_name,
			       status, last_synced_at, last_sync_status, last_sync_error, created_at, removed_at
			FROM admin_plaid_list_items()
		`)
		if err != nil {
			return err
		}
		defer itemRows.Close()

		for itemRows.Next() {
			var it AdminPlaidItemDTO
			if err := itemRows.Scan(
				&it.ID, &it.WorkspaceID, &it.PlaidItemID, &it.InstitutionID, &it.InstitutionName,
				&it.Status, &it.LastSyncedAt, &it.LastSyncStatus, &it.LastSyncError,
				&it.CreatedAt, &it.RemovedAt,
			); err != nil {
				return err
			}
			if strings.HasPrefix(it.PlaidItemID, "pending:") {
				continue
			}
			if it.WorkspaceID != nil {
				if ws, ok := byWS[*it.WorkspaceID]; ok {
					ws.Items = append(ws.Items, it)
					if it.Status == "active" || it.Status == "login_required" {
						ws.ActiveItemsCount++
					}
				}
			}
		}
		if err := itemRows.Err(); err != nil {
			return err
		}

		for _, wsID := range order {
			out.Workspaces = append(out.Workspaces, *byWS[wsID])
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_load_plaid_overview")
		return
	}

	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) UpdateAdminSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IsTrialMode     *bool `json:"is_trial_mode"`
		GlobalItemLimit *int  `json:"global_item_limit"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}
	if req.IsTrialMode == nil || req.GlobalItemLimit == nil || *req.GlobalItemLimit < 0 {
		writeErr(w, http.StatusBadRequest, "invalid_plaid_settings")
		return
	}

	err := db.WithPlatformAdminTx(r.Context(), h.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), `
			INSERT INTO plaid_system_settings (id, is_trial_mode, global_item_limit, updated_at)
			VALUES (1, $1, $2, NOW())
			ON CONFLICT (id) DO UPDATE
			SET is_trial_mode = EXCLUDED.is_trial_mode,
			    global_item_limit = EXCLUDED.global_item_limit,
			    updated_at = NOW()
		`, *req.IsTrialMode, *req.GlobalItemLimit)
		return err
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_update_plaid_settings")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"is_trial_mode":     *req.IsTrialMode,
		"global_item_limit": *req.GlobalItemLimit,
	})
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
		PlaidEnabled    *bool `json:"plaid_enabled"`
		MaxAllowedItems *int  `json:"max_allowed_items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}
	if req.PlaidEnabled == nil || req.MaxAllowedItems == nil || *req.MaxAllowedItems < 0 {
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
			INSERT INTO workspace_plaid_quotas (
				workspace_id, plaid_enabled, max_allowed_items, updated_by_admin_id, updated_at
			)
			VALUES ($1, $2, $3, $4, NOW())
			ON CONFLICT (workspace_id) DO UPDATE
			SET plaid_enabled = EXCLUDED.plaid_enabled,
			    max_allowed_items = EXCLUDED.max_allowed_items,
			    updated_by_admin_id = EXCLUDED.updated_by_admin_id,
			    updated_at = NOW()
		`, wsID, *req.PlaidEnabled, *req.MaxAllowedItems, callerID)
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
		"workspace_id":      wsID,
		"plaid_enabled":     *req.PlaidEnabled,
		"max_allowed_items": *req.MaxAllowedItems,
	})
}

func (h *Handler) AdminRevokeItem(w http.ResponseWriter, r *http.Request) {
	itemID, err := uuid.Parse(chi.URLParam(r, "itemId"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_item_id")
		return
	}

	var encToken, status string
	var notFound bool

	err = db.WithPlatformAdminTx(r.Context(), h.pool, func(tx pgx.Tx) error {
		var foundID uuid.UUID
		var wsID *uuid.UUID
		var plaidItemID string
		qErr := tx.QueryRow(r.Context(), `
			SELECT id, workspace_id, plaid_item_id, access_token_encrypted, status
			FROM admin_plaid_get_item_for_revoke($1)
		`, itemID).Scan(&foundID, &wsID, &plaidItemID, &encToken, &status)
		if errors.Is(qErr, pgx.ErrNoRows) {
			notFound = true
			return nil
		}
		return qErr
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_lookup_plaid_item")
		return
	}
	if notFound {
		writeErr(w, http.StatusNotFound, "plaid_item_not_found")
		return
	}

	if status != "removed" && strings.TrimSpace(encToken) != "" && h.client != nil && h.cfg.Enabled && h.vault != nil {
		if accessToken, decErr := h.vault.Decrypt(encToken); decErr == nil {
			if rmErr := h.client.RemoveItem(r.Context(), accessToken); rmErr != nil {
				var apiErr *APIError
				if !errors.As(rmErr, &apiErr) || !apiErr.IsItemNotFound() {
					if r.URL.Query().Get("force") != "true" {
						slog.Error("Admin Plaid /item/remove failed", "item_id", itemID, "error", rmErr)
						writeErr(w, http.StatusBadGateway, "plaid_remove_item_failed")
						return
					}
				}
			}
		}
	}

	var marked bool
	err = db.WithPlatformAdminTx(r.Context(), h.pool, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), `SELECT admin_plaid_mark_item_removed($1)`, itemID).Scan(&marked)
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_revoke_plaid_item")
		return
	}
	if !marked {
		writeErr(w, http.StatusNotFound, "plaid_item_not_found")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

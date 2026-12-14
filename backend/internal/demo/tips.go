package demo

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/jackc/pgx/v5"
)

const maxTipIDLength = 128

type TipsPreferencesResponse struct {
	Disabled  bool     `json:"disabled"`
	Dismissed []string `json:"dismissed"`
}

type UpdateTipsPreferencesRequest struct {
	DismissID string `json:"dismiss_id,omitempty"`
	Disabled  *bool  `json:"disabled,omitempty"`
	Reset     bool   `json:"reset,omitempty"`
}

func (h *Handler) GetTipsPreferences(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	resp := TipsPreferencesResponse{
		Disabled:  false,
		Dismissed: []string{},
	}

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var dismissedRaw []byte
		qErr := tx.QueryRow(r.Context(), `
			SELECT tips_disabled, COALESCE(dismissed_tips, '[]'::jsonb)
			FROM user_preferences
			WHERE user_id = $1
		`, userID).Scan(&resp.Disabled, &dismissedRaw)
		if errors.Is(qErr, pgx.ErrNoRows) {
			return nil
		}
		if qErr != nil {
			return qErr
		}
		if len(dismissedRaw) > 0 {
			var parsed []string
			if jsonErr := json.Unmarshal(dismissedRaw, &parsed); jsonErr == nil && parsed != nil {
				resp.Dismissed = parsed
			}
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_load_tips_preferences")
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) UpdateTipsPreferences(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req UpdateTipsPreferencesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}

	req.DismissID = strings.TrimSpace(req.DismissID)
	if len(req.DismissID) > maxTipIDLength {
		writeErr(w, http.StatusBadRequest, "invalid_dismiss_id")
		return
	}
	if req.DismissID == "" && req.Disabled == nil && !req.Reset {
		writeErr(w, http.StatusBadRequest, "empty_update")
		return
	}

	resp := TipsPreferencesResponse{
		Disabled:  false,
		Dismissed: []string{},
	}

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `
			INSERT INTO user_preferences (user_id)
			VALUES ($1)
			ON CONFLICT (user_id) DO NOTHING
		`, userID); err != nil {
			return err
		}

		if req.Reset {
			if _, err := tx.Exec(r.Context(), `
				UPDATE user_preferences
				SET tips_disabled = FALSE,
				    dismissed_tips = '[]'::jsonb,
				    updated_at = NOW()
				WHERE user_id = $1
			`, userID); err != nil {
				return err
			}
		}

		if req.Disabled != nil {
			if _, err := tx.Exec(r.Context(), `
				UPDATE user_preferences
				SET tips_disabled = $2,
				    updated_at = NOW()
				WHERE user_id = $1
			`, userID, *req.Disabled); err != nil {
				return err
			}
		}

		if req.DismissID != "" {
			if _, err := tx.Exec(r.Context(), `
				UPDATE user_preferences
				SET dismissed_tips = CASE
					WHEN dismissed_tips @> jsonb_build_array($2::text) THEN dismissed_tips
					ELSE dismissed_tips || jsonb_build_array($2::text)
				END,
				updated_at = NOW()
				WHERE user_id = $1
			`, userID, req.DismissID); err != nil {
				return err
			}
		}

		var dismissedRaw []byte
		if err := tx.QueryRow(r.Context(), `
			SELECT tips_disabled, COALESCE(dismissed_tips, '[]'::jsonb)
			FROM user_preferences
			WHERE user_id = $1
		`, userID).Scan(&resp.Disabled, &dismissedRaw); err != nil {
			return err
		}
		if len(dismissedRaw) > 0 {
			var parsed []string
			if jsonErr := json.Unmarshal(dismissedRaw, &parsed); jsonErr == nil && parsed != nil {
				resp.Dismissed = parsed
			}
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_update_tips_preferences")
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

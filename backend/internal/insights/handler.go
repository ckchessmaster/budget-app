package insights

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Handler struct {
	pool *pgxpool.Pool
}

func NewHandler(pool *pgxpool.Pool) *Handler {
	return &Handler{pool: pool}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (h *Handler) GetPulse(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	now := time.Now().UTC()
	q := r.URL.Query()
	window, err := ResolveTimeframe(now, q.Get("preset"), q.Get("start_date"), q.Get("end_date"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	var resp *PulseResponse
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var txErr error
		resp, txErr = ComputePulse(r.Context(), tx, now, window)
		return txErr
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_compute_insights_pulse")
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) UpdateEssentials(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req UpdateEssentialsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}

	var updated []EssentialCategoryOption
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var txErr error
		updated, txErr = UpdateEssentialCategories(r.Context(), tx, req.EssentialCategoryIDs)
		return txErr
	})
	if err != nil {
		if errors.Is(err, ErrInvalidCategoryIDs) {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_update_essentials")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"essential_categories": updated,
	})
}

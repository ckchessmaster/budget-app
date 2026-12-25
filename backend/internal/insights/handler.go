package insights

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SnapshotScheduler ensures the monthly net worth snapshot Temporal schedule exists for a workspace.
type SnapshotScheduler interface {
	EnsureWorkspaceSnapshotSchedule(ctx context.Context, scope temporalinternal.SyncScope) error
}

type Handler struct {
	pool      *pgxpool.Pool
	scheduler SnapshotScheduler
}

func NewHandler(pool *pgxpool.Pool, scheduler SnapshotScheduler) *Handler {
	return &Handler{pool: pool, scheduler: scheduler}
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

func (h *Handler) GetDriftAndMerchants(w http.ResponseWriter, r *http.Request) {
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

	merchantLimit := 50
	if rawLimit := strings.TrimSpace(q.Get("merchant_limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed <= 0 || parsed > 100 {
			writeErr(w, http.StatusBadRequest, "invalid merchant_limit: must be between 1 and 100")
			return
		}
		merchantLimit = parsed
	}

	var resp *DriftAndMerchantsResponse
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var txErr error
		resp, txErr = ComputeDriftAndMerchants(r.Context(), tx, now, window, merchantLimit)
		return txErr
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_compute_drift_and_merchants")
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) GetDebtPaydown(w http.ResponseWriter, r *http.Request) {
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

	var accountIDFilter *uuid.UUID
	if rawAcct := strings.TrimSpace(q.Get("account_id")); rawAcct != "" {
		parsed, err := uuid.Parse(rawAcct)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "invalid account_id")
			return
		}
		accountIDFilter = &parsed
	}

	var categoryIDFilter *uuid.UUID
	if rawCat := strings.TrimSpace(q.Get("category_id")); rawCat != "" {
		parsed, err := uuid.Parse(rawCat)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "invalid category_id")
			return
		}
		categoryIDFilter = &parsed
	}

	var resp *DebtPaydownResponse
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var txErr error
		resp, txErr = ComputeDebtPaydown(r.Context(), tx, now, window, accountIDFilter, categoryIDFilter)
		return txErr
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_compute_debt_paydown")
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
		updated, txErr = UpdateEssentialCategories(r.Context(), tx, req.EssentialCategoryIDs, req.ExcludedRunwayCategoryIDs)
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

func writeManualItemErr(w http.ResponseWriter, err error, fallback string) {
	switch {
	case errors.Is(err, ErrManualItemNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrLoanAlreadyLinked):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrInvalidManualItemName),
		errors.Is(err, ErrInvalidManualCategory),
		errors.Is(err, ErrNegativeManualValue),
		errors.Is(err, ErrInvalidLinkedLoan),
		errors.Is(err, ErrLiabilityCannotLinkLoan):
		writeErr(w, http.StatusBadRequest, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, fallback)
	}
}

func (h *Handler) GetBalanceSheet(w http.ResponseWriter, r *http.Request) {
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

	var resp *BalanceSheetResponse
	var wsID uuid.UUID
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var txErr error
		wsID, txErr = db.ActiveWorkspaceID(r.Context(), tx)
		if txErr != nil {
			return txErr
		}
		resp, txErr = ComputeBalanceSheet(r.Context(), tx, now, window)
		return txErr
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_compute_balance_sheet")
		return
	}

	if h.scheduler != nil && wsID != uuid.Nil {
		if schedErr := h.scheduler.EnsureWorkspaceSnapshotSchedule(r.Context(), temporalinternal.SyncScope{
			WorkspaceID: wsID,
			UserID:      userID,
		}); schedErr != nil {
			slog.Warn("failed to ensure net worth snapshot schedule",
				"workspace_id", wsID, "error", schedErr)
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) CreateManualItem(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req CreateManualItemRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}

	now := time.Now().UTC()
	var created *ManualBalanceItem
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var txErr error
		created, txErr = CreateManualItem(r.Context(), tx, req, now)
		return txErr
	})
	if err != nil {
		writeManualItemErr(w, err, "failed_to_create_manual_item")
		return
	}

	writeJSON(w, http.StatusCreated, created)
}

func (h *Handler) UpdateManualItem(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_manual_item_id")
		return
	}

	var req UpdateManualItemRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}

	now := time.Now().UTC()
	var updated *ManualBalanceItem
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var txErr error
		updated, txErr = UpdateManualItem(r.Context(), tx, id, req, now)
		return txErr
	})
	if err != nil {
		writeManualItemErr(w, err, "failed_to_update_manual_item")
		return
	}

	writeJSON(w, http.StatusOK, updated)
}

func (h *Handler) DeleteManualItem(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_manual_item_id")
		return
	}

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		return DeleteManualItem(r.Context(), tx, id)
	})
	if err != nil {
		writeManualItemErr(w, err, "failed_to_delete_manual_item")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

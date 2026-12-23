package receipts

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/transaction"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"
)

type LinkReceiptRequest struct {
	TransactionIDs []uuid.UUID `json:"transaction_ids"`
}

type SplitAssignmentItem struct {
	Amount          decimal.Decimal `json:"amount"`
	CategoryID      *uuid.UUID      `json:"category_id,omitempty"`
	PlannedIncomeID *uuid.UUID      `json:"planned_income_id,omitempty"`
	UserNotes       string          `json:"user_notes,omitempty"`
}

type TransactionSplitAssignment struct {
	TransactionID uuid.UUID             `json:"transaction_id"`
	CategoryID    *uuid.UUID            `json:"category_id,omitempty"`
	Splits        []SplitAssignmentItem `json:"splits,omitempty"`
}

type ApplyReceiptSplitsRequest struct {
	Assignments []TransactionSplitAssignment `json:"assignments"`
}

type ConvertReceiptRequest struct {
	AccountID       uuid.UUID             `json:"account_id"`
	MerchantName    string                `json:"merchant_name,omitempty"`
	TransactionDate string                `json:"transaction_date,omitempty"`
	CategoryID      *uuid.UUID            `json:"category_id,omitempty"`
	UserNotes       string                `json:"user_notes,omitempty"`
	Splits          []SplitAssignmentItem `json:"splits,omitempty"`
}

var (
	errInvalidLinkCount         = errors.New("between 1 and 3 transaction_ids are required")
	errTransactionNotFound      = errors.New("transaction not found")
	errTransactionAlreadyLinked = errors.New("transaction is already linked to another receipt")
	errTransactionUnlinked      = errors.New("transaction is not linked to this receipt")
	errReceiptNotLinked         = errors.New("receipt is not linked to any transactions")
	errEmptyAssignments         = errors.New("at least one assignment is required")
	errMissingReceiptTotal      = errors.New("receipt total_amount must be positive to convert")
	errReceiptNotMatched        = errors.New("receipt must be matched to linked transactions")
)

func (h *Handler) TryMatchReceipt(w http.ResponseWriter, r *http.Request) {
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

	var detail *ReceiptDetailDTO
	var matched []uuid.UUID
	var wsID uuid.UUID
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var wsErr error
		wsID, wsErr = db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		var status string
		var mErr error
		matched, status, mErr = TryMatchReceiptTx(r.Context(), tx, wsID, receiptID)
		if mErr != nil {
			return mErr
		}
		if status == "MISSING" {
			return ErrReceiptNotFound
		}
		var gErr error
		detail, gErr = GetReceiptDetailTx(r.Context(), tx, receiptID)
		return gErr
	})
	if errors.Is(err, ErrReceiptNotFound) {
		writeErr(w, http.StatusNotFound, "receipt_not_found")
		return
	}
	if err != nil {
		slog.Error("failed to match receipt", "receipt_id", receiptID, "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_match_receipt")
		return
	}

	if len(matched) > 0 && h.reconcileWF != nil {
		_ = h.reconcileWF.SignalResolved(r.Context(), temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID}, receiptID)
	}
	writeJSON(w, http.StatusOK, detail)
}

func (h *Handler) LinkReceipt(w http.ResponseWriter, r *http.Request) {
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

	var req LinkReceiptRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}

	seen := make(map[uuid.UUID]bool)
	uniqueIDs := make([]uuid.UUID, 0, len(req.TransactionIDs))
	for _, id := range req.TransactionIDs {
		if id != uuid.Nil && !seen[id] {
			seen[id] = true
			uniqueIDs = append(uniqueIDs, id)
		}
	}
	if len(uniqueIDs) < 1 || len(uniqueIDs) > 3 {
		writeErr(w, http.StatusBadRequest, errInvalidLinkCount.Error())
		return
	}

	var detail *ReceiptDetailDTO
	var wsID uuid.UUID
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var wsErr error
		wsID, wsErr = db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		if lockErr := acquireReceiptMatchLockTx(r.Context(), tx, wsID); lockErr != nil {
			return lockErr
		}
		existing, gErr := GetReceiptDetailTx(r.Context(), tx, receiptID)
		if gErr != nil {
			return gErr
		}

		for _, txID := range uniqueIDs {
			var exists bool
			if qErr := tx.QueryRow(r.Context(), `
				SELECT EXISTS(
					SELECT 1 FROM transactions
					WHERE id = $1 AND workspace_id = $2 AND parent_transaction_id IS NULL
				)
			`, txID, wsID).Scan(&exists); qErr != nil {
				return qErr
			}
			if !exists {
				return errTransactionNotFound
			}
			var linkedElsewhere bool
			if qErr := tx.QueryRow(r.Context(), `
				SELECT EXISTS(
					SELECT 1 FROM transaction_receipt_links
					WHERE workspace_id = $1 AND transaction_id = $2 AND receipt_id <> $3
				)
			`, wsID, txID, receiptID).Scan(&linkedElsewhere); qErr != nil {
				return qErr
			}
			if linkedElsewhere {
				return errTransactionAlreadyLinked
			}
		}

		// Record swapped-out charges as rejected for future auto-matches and clear
		// line-item matched_transaction_id pointing at them.
		for _, oldTxID := range existing.LinkedTransactionIDs {
			if seen[oldTxID] {
				continue
			}
			if _, rejErr := tx.Exec(r.Context(), `
				INSERT INTO receipt_rejected_matches (receipt_id, transaction_id, workspace_id)
				VALUES ($1, $2, $3)
				ON CONFLICT (receipt_id, transaction_id) DO NOTHING
			`, receiptID, oldTxID, wsID); rejErr != nil {
				return rejErr
			}
			if _, clrErr := tx.Exec(r.Context(), `
				UPDATE receipt_line_items
				SET matched_transaction_id = NULL
				WHERE receipt_id = $1 AND workspace_id = $2 AND matched_transaction_id = $3
			`, receiptID, wsID, oldTxID); clrErr != nil {
				return clrErr
			}
		}

		// Re-allowing manually selected charges removes them from the rejected list.
		if _, delRejErr := tx.Exec(r.Context(), `
			DELETE FROM receipt_rejected_matches
			WHERE workspace_id = $1 AND receipt_id = $2 AND transaction_id = ANY($3)
		`, wsID, receiptID, uniqueIDs); delRejErr != nil {
			return delRejErr
		}

		if _, delErr := tx.Exec(r.Context(), `
			DELETE FROM transaction_receipt_links WHERE receipt_id = $1 AND workspace_id = $2
		`, receiptID, wsID); delErr != nil {
			return delErr
		}
		for _, txID := range uniqueIDs {
			if _, insErr := tx.Exec(r.Context(), `
				INSERT INTO transaction_receipt_links (transaction_id, receipt_id, workspace_id)
				VALUES ($1, $2, $3)
			`, txID, receiptID, wsID); insErr != nil {
				var pgErr *pgconn.PgError
				if errors.As(insErr, &pgErr) && pgErr.Code == "23505" {
					return errTransactionAlreadyLinked
				}
				return insErr
			}
		}

		newStatus := "MATCHED_SINGLE"
		if len(uniqueIDs) > 1 {
			newStatus = "MATCHED_MULTI"
		}
		if _, upErr := tx.Exec(r.Context(), `
			UPDATE receipts
			SET status = $1::receipt_status,
			    splits_applied = FALSE,
			    updated_at = NOW()
			WHERE id = $2
		`, newStatus, receiptID); upErr != nil {
			return upErr
		}

		detail, gErr = GetReceiptDetailTx(r.Context(), tx, receiptID)
		return gErr
	})
	if errors.Is(err, ErrReceiptNotFound) {
		writeErr(w, http.StatusNotFound, "receipt_not_found")
		return
	}
	if errors.Is(err, errTransactionNotFound) {
		writeErr(w, http.StatusNotFound, "transaction_not_found")
		return
	}
	if errors.Is(err, errTransactionAlreadyLinked) {
		writeErr(w, http.StatusConflict, "transaction_already_linked")
		return
	}
	if err != nil {
		slog.Error("failed to link receipt", "receipt_id", receiptID, "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_link_receipt")
		return
	}

	if h.reconcileWF != nil {
		_ = h.reconcileWF.SignalResolved(r.Context(), temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID}, receiptID)
	}
	writeJSON(w, http.StatusOK, detail)
}

func (h *Handler) UnlinkReceipt(w http.ResponseWriter, r *http.Request) {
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

	var detail *ReceiptDetailDTO
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, wsErr := db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		if lockErr := acquireReceiptMatchLockTx(r.Context(), tx, wsID); lockErr != nil {
			return lockErr
		}
		existing, gErr := GetReceiptDetailTx(r.Context(), tx, receiptID)
		if gErr != nil {
			return gErr
		}
		isLinkedStatus := existing.Status == "MATCHED_SINGLE" || existing.Status == "MATCHED_MULTI" || existing.Status == "MANUAL"
		if !isLinkedStatus && len(existing.LinkedTransactionIDs) == 0 {
			return errReceiptNotLinked
		}

		for _, oldTxID := range existing.LinkedTransactionIDs {
			if _, rejErr := tx.Exec(r.Context(), `
				INSERT INTO receipt_rejected_matches (receipt_id, transaction_id, workspace_id)
				VALUES ($1, $2, $3)
				ON CONFLICT (receipt_id, transaction_id) DO NOTHING
			`, receiptID, oldTxID, wsID); rejErr != nil {
				return rejErr
			}
		}

		if _, delErr := tx.Exec(r.Context(), `
			DELETE FROM transaction_receipt_links WHERE receipt_id = $1 AND workspace_id = $2
		`, receiptID, wsID); delErr != nil {
			return delErr
		}
		if _, clrErr := tx.Exec(r.Context(), `
			UPDATE receipt_line_items
			SET matched_transaction_id = NULL
			WHERE receipt_id = $1 AND workspace_id = $2
		`, receiptID, wsID); clrErr != nil {
			return clrErr
		}
		if _, upErr := tx.Exec(r.Context(), `
			UPDATE receipts
			SET status = 'UNMATCHED'::receipt_status,
			    splits_applied = FALSE,
			    updated_at = NOW()
			WHERE id = $1
		`, receiptID); upErr != nil {
			return upErr
		}

		detail, gErr = GetReceiptDetailTx(r.Context(), tx, receiptID)
		return gErr
	})
	if errors.Is(err, ErrReceiptNotFound) {
		writeErr(w, http.StatusNotFound, "receipt_not_found")
		return
	}
	if errors.Is(err, errReceiptNotLinked) {
		writeErr(w, http.StatusBadRequest, "receipt_not_linked")
		return
	}
	if err != nil {
		slog.Error("failed to unlink receipt", "receipt_id", receiptID, "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_unlink_receipt")
		return
	}

	writeJSON(w, http.StatusOK, detail)
}

func (h *Handler) ApplyReceiptSplits(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if h.txService == nil {
		writeErr(w, http.StatusServiceUnavailable, "transaction_service_unavailable")
		return
	}
	receiptID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_receipt_id")
		return
	}

	var req ApplyReceiptSplitsRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}
	if len(req.Assignments) == 0 {
		writeErr(w, http.StatusBadRequest, errEmptyAssignments.Error())
		return
	}

	var detail *ReceiptDetailDTO
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		existing, gErr := GetReceiptDetailTx(r.Context(), tx, receiptID)
		if gErr != nil {
			return gErr
		}
		linkedSet := make(map[uuid.UUID]bool, len(existing.LinkedTransactionIDs))
		for _, id := range existing.LinkedTransactionIDs {
			linkedSet[id] = true
		}

		for _, assign := range req.Assignments {
			if !linkedSet[assign.TransactionID] {
				return errTransactionUnlinked
			}
			if len(assign.Splits) >= 2 {
				splits := make([]transaction.SplitItem, 0, len(assign.Splits))
				for _, sp := range assign.Splits {
					splits = append(splits, transaction.SplitItem{
						Amount:          sp.Amount.Round(2),
						CategoryID:      sp.CategoryID,
						PlannedIncomeID: sp.PlannedIncomeID,
						UserNotes:       sp.UserNotes,
					})
				}
				if _, sErr := h.txService.ReplaceSplits(r.Context(), tx, assign.TransactionID, transaction.ReplaceSplitsRequest{
					Splits: splits,
				}); sErr != nil {
					return sErr
				}
			} else if len(assign.Splits) == 1 || (assign.CategoryID != nil && *assign.CategoryID != uuid.Nil) {
				catID := assign.CategoryID
				var notesPtr *string
				if len(assign.Splits) == 1 {
					if assign.Splits[0].CategoryID != nil {
						catID = assign.Splits[0].CategoryID
					}
					if n := strings.TrimSpace(assign.Splits[0].UserNotes); n != "" {
						notesPtr = &n
					}
				}
				if _, uErr := h.txService.UpdateTransaction(r.Context(), tx, assign.TransactionID, transaction.UpdateTransactionRequest{
					CategoryID:    catID,
					UserNotes:     notesPtr,
					ApproveReview: true,
				}); uErr != nil {
					return uErr
				}
			} else {
				return transaction.ErrSplitCategoryRequired
			}
		}

		if _, upErr := tx.Exec(r.Context(), `
			UPDATE receipts
			SET splits_applied = TRUE,
			    updated_at = NOW()
			WHERE id = $1
		`, receiptID); upErr != nil {
			return upErr
		}

		var refErr error
		detail, refErr = GetReceiptDetailTx(r.Context(), tx, receiptID)
		return refErr
	})
	if errors.Is(err, ErrReceiptNotFound) {
		writeErr(w, http.StatusNotFound, "receipt_not_found")
		return
	}
	if errors.Is(err, transaction.ErrMonthClosed) {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if errors.Is(err, errTransactionUnlinked) ||
		errors.Is(err, transaction.ErrSplitSumMismatch) ||
		errors.Is(err, transaction.ErrSplitTooFewItems) ||
		errors.Is(err, transaction.ErrSplitSignMismatch) ||
		errors.Is(err, transaction.ErrSplitCategoryRequired) ||
		errors.Is(err, transaction.ErrCannotSplitTransaction) ||
		errors.Is(err, transaction.ErrTransactionNotFound) {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		slog.Error("failed to apply receipt splits", "receipt_id", receiptID, "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_apply_receipt_splits")
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (h *Handler) KeepExistingCategories(w http.ResponseWriter, r *http.Request) {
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

	var detail *ReceiptDetailDTO
	var wsID uuid.UUID
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var wsErr error
		wsID, wsErr = db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		existing, gErr := GetReceiptDetailTx(r.Context(), tx, receiptID)
		if gErr != nil {
			return gErr
		}
		if (existing.Status != "MATCHED_SINGLE" && existing.Status != "MATCHED_MULTI") || len(existing.LinkedTransactionIDs) == 0 {
			return errReceiptNotMatched
		}
		if _, upErr := tx.Exec(r.Context(), `
			UPDATE receipts
			SET splits_applied = TRUE,
			    updated_at = NOW()
			WHERE id = $1
		`, receiptID); upErr != nil {
			return upErr
		}
		var refErr error
		detail, refErr = GetReceiptDetailTx(r.Context(), tx, receiptID)
		return refErr
	})
	if errors.Is(err, ErrReceiptNotFound) {
		writeErr(w, http.StatusNotFound, "receipt_not_found")
		return
	}
	if errors.Is(err, errReceiptNotMatched) {
		writeErr(w, http.StatusBadRequest, "receipt_not_matched")
		return
	}
	if err != nil {
		slog.Error("failed to keep existing categories for receipt", "receipt_id", receiptID, "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_keep_existing_categories")
		return
	}

	if h.reconcileWF != nil {
		_ = h.reconcileWF.SignalResolved(r.Context(), temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID}, receiptID)
	}
	writeJSON(w, http.StatusOK, detail)
}

func (h *Handler) ConvertReceiptToManual(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if h.txService == nil {
		writeErr(w, http.StatusServiceUnavailable, "transaction_service_unavailable")
		return
	}
	receiptID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_receipt_id")
		return
	}

	var req ConvertReceiptRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}
	if req.AccountID == uuid.Nil {
		writeErr(w, http.StatusBadRequest, "account_id_required")
		return
	}

	var txDate time.Time
	if strings.TrimSpace(req.TransactionDate) != "" {
		parsed, dErr := time.Parse("2006-01-02", strings.TrimSpace(req.TransactionDate))
		if dErr != nil {
			writeErr(w, http.StatusBadRequest, "invalid_transaction_date")
			return
		}
		txDate = parsed
	}

	var detail *ReceiptDetailDTO
	var createdTx *transaction.Transaction
	var wsID uuid.UUID

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var wsErr error
		wsID, wsErr = db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		existing, gErr := GetReceiptDetailTx(r.Context(), tx, receiptID)
		if gErr != nil {
			return gErr
		}
		totalAmt := parseOptionalStringDec(existing.TotalAmount)
		if totalAmt == nil || !totalAmt.IsPositive() {
			return errMissingReceiptTotal
		}

		merchantRaw := strings.TrimSpace(req.MerchantName)
		if merchantRaw == "" {
			merchantRaw = strings.TrimSpace(existing.MerchantName)
		}
		if merchantRaw == "" {
			merchantRaw = "Manual Receipt"
		}

		if txDate.IsZero() {
			if existing.ReceiptDate != nil {
				if parsed := parseOptionalStringDate(existing.ReceiptDate); parsed != nil {
					txDate = *parsed
				}
			}
			if txDate.IsZero() {
				txDate = time.Now().UTC()
			}
		}

		splits := make([]transaction.SplitItem, 0, len(req.Splits))
		for _, sp := range req.Splits {
			splits = append(splits, transaction.SplitItem{
				Amount:          sp.Amount.Round(2),
				CategoryID:      sp.CategoryID,
				PlannedIncomeID: sp.PlannedIncomeID,
				UserNotes:       sp.UserNotes,
			})
		}

		catID := req.CategoryID
		if len(splits) > 0 {
			catID = nil
		}

		var cErr error
		createdTx, cErr = h.txService.CreateTransaction(r.Context(), tx, transaction.CreateSplitTransactionRequest{
			AccountID:       req.AccountID,
			TotalAmount:     totalAmt.Neg().Round(2),
			MerchantRaw:     merchantRaw,
			CategoryID:      catID,
			Origin:          transaction.OriginManualOffline,
			Status:          transaction.StatusPosted,
			TransactionDate: txDate,
			UserNotes:       req.UserNotes,
			Splits:          splits,
		})
		if cErr != nil {
			return cErr
		}

		if _, linkErr := tx.Exec(r.Context(), `
			INSERT INTO transaction_receipt_links (transaction_id, receipt_id, workspace_id)
			VALUES ($1, $2, $3)
			ON CONFLICT (transaction_id, receipt_id) DO NOTHING
		`, createdTx.ID, receiptID, wsID); linkErr != nil {
			return linkErr
		}

		splitsApplied := len(splits) > 0 || catID != nil
		if _, upErr := tx.Exec(r.Context(), `
			UPDATE receipts
			SET status = 'MANUAL',
			    splits_applied = $1,
			    updated_at = NOW()
			WHERE id = $2
		`, splitsApplied, receiptID); upErr != nil {
			return upErr
		}

		var refErr error
		detail, refErr = GetReceiptDetailTx(r.Context(), tx, receiptID)
		return refErr
	})
	if errors.Is(err, ErrReceiptNotFound) {
		writeErr(w, http.StatusNotFound, "receipt_not_found")
		return
	}
	if errors.Is(err, transaction.ErrMonthClosed) {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if errors.Is(err, errMissingReceiptTotal) ||
		errors.Is(err, transaction.ErrSplitSumMismatch) ||
		errors.Is(err, transaction.ErrSplitTooFewItems) ||
		errors.Is(err, transaction.ErrSplitSignMismatch) ||
		errors.Is(err, transaction.ErrSplitCategoryRequired) ||
		errors.Is(err, transaction.ErrMissingAccountID) {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		slog.Error("failed to convert receipt to manual transaction", "receipt_id", receiptID, "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_convert_receipt")
		return
	}

	if h.reconcileWF != nil {
		_ = h.reconcileWF.SignalResolved(r.Context(), temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID}, receiptID)
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"receipt":     detail,
		"transaction": createdTx,
	})
}

func (h *Handler) DismissReceipt(w http.ResponseWriter, r *http.Request) {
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

	var detail *ReceiptDetailDTO
	var wsID uuid.UUID
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var wsErr error
		wsID, wsErr = db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		tag, execErr := tx.Exec(r.Context(), `
			UPDATE receipts
			SET status = 'DISMISSED',
			    updated_at = NOW()
			WHERE id = $1
		`, receiptID)
		if execErr != nil {
			return execErr
		}
		if tag.RowsAffected() == 0 {
			return ErrReceiptNotFound
		}
		var gErr error
		detail, gErr = GetReceiptDetailTx(r.Context(), tx, receiptID)
		return gErr
	})
	if errors.Is(err, ErrReceiptNotFound) {
		writeErr(w, http.StatusNotFound, "receipt_not_found")
		return
	}
	if err != nil {
		slog.Error("failed to dismiss receipt", "receipt_id", receiptID, "error", err)
		writeErr(w, http.StatusInternalServerError, "failed_to_dismiss_receipt")
		return
	}

	if h.reconcileWF != nil {
		_ = h.reconcileWF.SignalResolved(r.Context(), temporalinternal.SyncScope{WorkspaceID: wsID, UserID: userID}, receiptID)
	}
	writeJSON(w, http.StatusOK, detail)
}

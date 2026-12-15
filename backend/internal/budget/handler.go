package budget

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

// CloseMonthWorkflow triggers an on-demand month-end rollover workflow in Temporal.
type CloseMonthWorkflow interface {
	Start(ctx context.Context, scope temporalinternal.SyncScope, sourceMonth time.Time, skipRollover ...bool) (string, error)
}

type Handler struct {
	pool         *pgxpool.Pool
	catRepo      CategoryRepo
	baselineSvc  BaselineService
	reallocSvc   ReallocationService
	incomeRepo   PlannedIncomeRepo
	interlockSvc CCDebtInterlockService
	closeMonthWF CloseMonthWorkflow
}

func NewHandler(
	pool *pgxpool.Pool,
	catRepo CategoryRepo,
	baselineSvc BaselineService,
	reallocSvc ReallocationService,
	incomeRepo PlannedIncomeRepo,
	interlockSvc CCDebtInterlockService,
	closeMonthWF ...CloseMonthWorkflow,
) *Handler {
	if interlockSvc == nil {
		interlockSvc = NewCCDebtInterlockService()
	}
	var wf CloseMonthWorkflow
	if len(closeMonthWF) > 0 {
		wf = closeMonthWF[0]
	}
	return &Handler{
		pool:         pool,
		catRepo:      catRepo,
		baselineSvc:  baselineSvc,
		reallocSvc:   reallocSvc,
		incomeRepo:   incomeRepo,
		interlockSvc: interlockSvc,
		closeMonthWF: wf,
	}
}

func parseMonthParam(raw string) (time.Time, error) {
	if raw == "" {
		return NormalizeYearMonth(time.Now().UTC()), nil
	}
	if len(raw) == 7 {
		t, err := time.Parse("2006-01", raw)
		if err != nil {
			return time.Time{}, err
		}
		return NormalizeYearMonth(t), nil
	}
	t, err := time.Parse("2006-01-02", raw)
	if err != nil {
		t2, err2 := time.Parse(time.RFC3339, raw)
		if err2 != nil {
			return time.Time{}, err
		}
		return NormalizeYearMonth(t2), nil
	}
	return NormalizeYearMonth(t), nil
}

func parseOptionalDate(raw *string) (*time.Time, error) {
	if raw == nil || *raw == "" {
		return nil, nil
	}
	t, err := time.Parse("2006-01-02", *raw)
	if err != nil {
		return nil, err
	}
	u := t.UTC()
	return &u, nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (h *Handler) ListCategories(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	ym, err := parseMonthParam(r.URL.Query().Get("month"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid month format, expected YYYY-MM")
		return
	}
	includeLinked := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("include_linked")), "true")

	var categories []Category
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, wsErr := db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		if err := h.baselineSvc.InitializeFirstMonthIfEmpty(r.Context(), tx, ym); err != nil {
			return err
		}

		rows, qErr := tx.Query(r.Context(), `
			SELECT c.id,
			       c.workspace_id,
			       COALESCE(NULLIF(mcb.name, ''), c.name) AS name,
			       COALESCE(NULLIF(mcb.group_name, ''), c.group_name) AS group_name,
			       mcb.original_planned,
			       COALESCE(mcb.rollover_mode, c.rollover_mode) AS rollover_mode,
			       CASE WHEN mcb.name IS NOT NULL THEN mcb.sweep_target_category_id ELSE c.sweep_target_category_id END,
			       CASE WHEN mcb.name IS NOT NULL THEN mcb.held_in_account_id ELSE c.held_in_account_id END,
			       CASE WHEN mcb.name IS NOT NULL THEN mcb.target_amount ELSE c.target_amount END,
			       CASE WHEN mcb.name IS NOT NULL THEN mcb.target_date ELSE c.target_date END,
			       COALESCE(mcb.target_cadence, c.target_cadence) AS target_cadence,
			       COALESCE(mcb.sort_order, c.sort_order) AS sort_order,
			       c.is_essential,
			       COALESCE(mcb.budget_alert_enabled, c.budget_alert_enabled) AS budget_alert_enabled,
			       COALESCE(mcb.budget_alert_threshold_pct, c.budget_alert_threshold_pct) AS budget_alert_threshold_pct
			FROM monthly_category_budgets mcb
			INNER JOIN categories c ON c.id = mcb.category_id AND c.workspace_id = mcb.workspace_id
			WHERE mcb.workspace_id = $1 AND mcb.year_month = $2::date
			ORDER BY COALESCE(mcb.sort_order, c.sort_order) ASC,
			         COALESCE(NULLIF(mcb.group_name, ''), c.group_name) ASC,
			         COALESCE(NULLIF(mcb.name, ''), c.name) ASC
		`, wsID, ym)
		if qErr != nil {
			return qErr
		}
		defer rows.Close()

		seen := make(map[uuid.UUID]struct{})
		categories = make([]Category, 0)
		for rows.Next() {
			var c Category
			var rolloverMode string
			if err := rows.Scan(
				&c.ID, &c.WorkspaceID, &c.Name, &c.GroupName, &c.MonthlyBudget,
				&rolloverMode, &c.SweepTargetCategoryID, &c.HeldInAccountID, &c.TargetAmount,
				&c.TargetDate, &c.TargetCadence, &c.SortOrder, &c.IsEssential,
				&c.BudgetAlertEnabled, &c.BudgetAlertThresholdPct,
			); err != nil {
				return err
			}
			c.RolloverMode = RolloverMode(rolloverMode)
			seen[c.ID] = struct{}{}
			categories = append(categories, c)
		}
		if err := rows.Err(); err != nil {
			return err
		}

		if includeLinked {
			linkedRows, lErr := tx.Query(r.Context(), `
				SELECT c.id, c.workspace_id, c.name, c.group_name, c.monthly_budget,
				       c.rollover_mode, c.sweep_target_category_id, c.held_in_account_id, c.target_amount,
				       c.target_date, c.target_cadence, c.sort_order, c.is_essential,
				       c.budget_alert_enabled, c.budget_alert_threshold_pct
				FROM categories c
				WHERE c.workspace_id = $1
				  AND EXISTS (
					  SELECT 1 FROM accounts a
					  WHERE a.workspace_id = $1 AND a.debt_payoff_category_id = c.id
				  )
			`, wsID)
			if lErr != nil {
				return lErr
			}
			defer linkedRows.Close()
			for linkedRows.Next() {
				var c Category
				var rolloverMode string
				if err := linkedRows.Scan(
					&c.ID, &c.WorkspaceID, &c.Name, &c.GroupName, &c.MonthlyBudget,
					&rolloverMode, &c.SweepTargetCategoryID, &c.HeldInAccountID, &c.TargetAmount,
					&c.TargetDate, &c.TargetCadence, &c.SortOrder, &c.IsEssential,
					&c.BudgetAlertEnabled, &c.BudgetAlertThresholdPct,
				); err != nil {
					return err
				}
				if _, ok := seen[c.ID]; !ok {
					c.RolloverMode = RolloverMode(rolloverMode)
					categories = append(categories, c)
				}
			}
			if err := linkedRows.Err(); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_list_categories")
		return
	}

	writeJSON(w, http.StatusOK, categories)
}

func (h *Handler) CreateCategory(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req CreateCategoryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}
	if err := req.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	targetDate, err := parseOptionalDate(req.TargetDate)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid target_date format, expected YYYY-MM-DD")
		return
	}

	if req.StartingBalance != nil && req.StartingBalance.LessThan(decimal.Zero) {
		writeErr(w, http.StatusBadRequest, "starting_balance must be >= 0")
		return
	}

	rawYM := ""
	if req.YearMonth != nil && strings.TrimSpace(*req.YearMonth) != "" {
		rawYM = *req.YearMonth
	} else if qm := strings.TrimSpace(r.URL.Query().Get("month")); qm != "" {
		rawYM = qm
	}
	targetYM, err := parseMonthParam(rawYM)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid year_month format, expected YYYY-MM")
		return
	}

	alertEnabled, alertThresholdPct := resolveBudgetAlertConfig(req.BudgetAlertEnabled, req.BudgetAlertThresholdPct)
	isEssential := false
	if req.IsEssential != nil {
		isEssential = *req.IsEssential
	}
	cat := &Category{
		Name:                    strings.TrimSpace(req.Name),
		GroupName:               strings.TrimSpace(req.GroupName),
		MonthlyBudget:           req.MonthlyBudget.Round(2),
		RolloverMode:            RolloverMode(req.RolloverMode),
		SweepTargetCategoryID:   req.SweepTargetCategoryID,
		HeldInAccountID:         req.HeldInAccountID,
		TargetAmount:            req.TargetAmount,
		TargetDate:              targetDate,
		TargetCadence:           req.TargetCadence,
		SortOrder:               req.SortOrder,
		IsEssential:             isEssential,
		BudgetAlertEnabled:      alertEnabled,
		BudgetAlertThresholdPct: alertThresholdPct,
	}

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, wsErr := db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		closed, cErr := IsMonthClosedForWorkspace(r.Context(), tx, wsID, targetYM)
		if cErr != nil {
			return cErr
		}
		if closed {
			return ErrMonthClosed
		}
		if cat.RolloverMode != RolloverSweep && cat.HeldInAccountID != nil {
			if err := validateHeldInAccount(r.Context(), tx, wsID, *cat.HeldInAccountID); err != nil {
				return err
			}
		}
		if err := h.catRepo.Create(r.Context(), tx, cat); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `
			INSERT INTO monthly_budget_metadata (workspace_id, year_month)
			VALUES ($1, $2::date)
			ON CONFLICT (workspace_id, year_month) DO NOTHING
		`, wsID, targetYM); err != nil {
			return fmt.Errorf("failed to ensure month metadata: %w", err)
		}

		carryover := decimal.Zero.Round(2)
		if req.StartingBalance != nil && req.StartingBalance.GreaterThanOrEqual(decimal.Zero) && cat.RolloverMode != RolloverSweep {
			carryover = req.StartingBalance.Round(2)
		}
		if _, err := tx.Exec(r.Context(), `
			INSERT INTO monthly_category_budgets (
				workspace_id, category_id, year_month, original_planned, carryover_balance,
				name, group_name, rollover_mode, sweep_target_category_id, held_in_account_id,
				target_amount, target_date, target_cadence, sort_order,
				budget_alert_enabled, budget_alert_threshold_pct
			) VALUES (
				$1, $2, $3::date, $4, $5,
				$6, $7, $8, $9, $10,
				$11, $12, $13, $14,
				$15, $16
			)
			ON CONFLICT (workspace_id, category_id, year_month)
			DO UPDATE SET original_planned = EXCLUDED.original_planned,
			              carryover_balance = EXCLUDED.carryover_balance,
			              name = EXCLUDED.name,
			              group_name = EXCLUDED.group_name,
			              rollover_mode = EXCLUDED.rollover_mode,
			              sweep_target_category_id = EXCLUDED.sweep_target_category_id,
			              held_in_account_id = EXCLUDED.held_in_account_id,
			              target_amount = EXCLUDED.target_amount,
			              target_date = EXCLUDED.target_date,
			              target_cadence = EXCLUDED.target_cadence,
			              sort_order = EXCLUDED.sort_order,
			              budget_alert_enabled = EXCLUDED.budget_alert_enabled,
			              budget_alert_threshold_pct = EXCLUDED.budget_alert_threshold_pct
		`,
			wsID, cat.ID, targetYM, cat.MonthlyBudget, carryover,
			cat.Name, cat.GroupName, string(cat.RolloverMode), cat.SweepTargetCategoryID, cat.HeldInAccountID,
			cat.TargetAmount, cat.TargetDate, cat.TargetCadence, cat.SortOrder,
			cat.BudgetAlertEnabled, cat.BudgetAlertThresholdPct,
		); err != nil {
			return fmt.Errorf("failed to create monthly category snapshot: %w", err)
		}
		if err := removeFromEmptyGroupsIfPresent(r.Context(), tx, h.baselineSvc, wsID, targetYM, cat.GroupName); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrMonthClosed) {
			writeErr(w, http.StatusConflict, "month_is_closed")
			return
		}
		if errors.Is(err, ErrCyclicSweep) || errors.Is(err, ErrInvalidHeldAccount) {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_create_category")
		return
	}

	writeJSON(w, http.StatusCreated, cat)
}

func (h *Handler) GetCategory(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	catID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_category_id")
		return
	}

	var cat *Category
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var txErr error
		cat, txErr = h.catRepo.GetByID(r.Context(), tx, catID)
		return txErr
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusNotFound, "category_not_found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_get_category")
		return
	}

	writeJSON(w, http.StatusOK, cat)
}

func (h *Handler) UpdateCategory(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	catID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_category_id")
		return
	}

	var req UpdateCategoryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}
	if err := req.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	targetDate, err := parseOptionalDate(req.TargetDate)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid target_date format, expected YYYY-MM-DD")
		return
	}

	if req.StartingBalance != nil && req.StartingBalance.LessThan(decimal.Zero) {
		writeErr(w, http.StatusBadRequest, "starting_balance must be >= 0")
		return
	}

	rawYM := ""
	if req.YearMonth != nil && strings.TrimSpace(*req.YearMonth) != "" {
		rawYM = *req.YearMonth
	} else if qm := strings.TrimSpace(r.URL.Query().Get("month")); qm != "" {
		rawYM = qm
	}
	targetYM, err := parseMonthParam(rawYM)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid year_month format, expected YYYY-MM")
		return
	}

	alertEnabled, alertThresholdPct := resolveBudgetAlertConfig(req.BudgetAlertEnabled, req.BudgetAlertThresholdPct)
	cat := &Category{
		ID:                      catID,
		Name:                    strings.TrimSpace(req.Name),
		GroupName:               strings.TrimSpace(req.GroupName),
		MonthlyBudget:           req.MonthlyBudget.Round(2),
		RolloverMode:            RolloverMode(req.RolloverMode),
		SweepTargetCategoryID:   req.SweepTargetCategoryID,
		HeldInAccountID:         req.HeldInAccountID,
		TargetAmount:            req.TargetAmount,
		TargetDate:              targetDate,
		TargetCadence:           req.TargetCadence,
		SortOrder:               req.SortOrder,
		BudgetAlertEnabled:      alertEnabled,
		BudgetAlertThresholdPct: alertThresholdPct,
	}
	if err := sanitizeCategory(cat); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	currentYM := NormalizeYearMonth(time.Now().UTC())
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, wsErr := db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		closed, cErr := IsMonthClosedForWorkspace(r.Context(), tx, wsID, targetYM)
		if cErr != nil {
			return cErr
		}
		if closed {
			return ErrMonthClosed
		}
		if cat.RolloverMode != RolloverSweep && cat.HeldInAccountID != nil {
			if err := validateHeldInAccount(r.Context(), tx, wsID, *cat.HeldInAccountID); err != nil {
				return err
			}
		}

		var prevGroupName string
		err := tx.QueryRow(r.Context(), `
			SELECT group_name
			FROM monthly_category_budgets
			WHERE workspace_id = $1 AND category_id = $2 AND year_month = $3::date
		`, wsID, cat.ID, targetYM).Scan(&prevGroupName)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("failed to load previous category group: %w", err)
		}

		var preChangeGroupOrder []string
		if prevGroupName != cat.GroupName {
			preChangeGroupOrder, err = snapshotMonthGroupOrder(r.Context(), tx, wsID, targetYM)
			if err != nil {
				return err
			}
		}

		// Ensure the month snapshot exists before updating it.
		var tagRows int64
		if req.StartingBalance != nil && cat.RolloverMode != RolloverSweep {
			tag, execErr := tx.Exec(r.Context(), `
				UPDATE monthly_category_budgets
				SET name = $4,
				    group_name = $5,
				    original_planned = $6,
				    rollover_mode = $7,
				    sweep_target_category_id = $8,
				    held_in_account_id = $9,
				    target_amount = $10,
				    target_date = $11,
				    target_cadence = $12,
				    sort_order = $13,
				    budget_alert_enabled = $14,
				    budget_alert_threshold_pct = $15,
				    carryover_balance = $16
				WHERE workspace_id = $1 AND category_id = $2 AND year_month = $3::date
			`,
				wsID, cat.ID, targetYM,
				cat.Name, cat.GroupName, cat.MonthlyBudget, string(cat.RolloverMode),
				cat.SweepTargetCategoryID, cat.HeldInAccountID, cat.TargetAmount, cat.TargetDate,
				cat.TargetCadence, cat.SortOrder, cat.BudgetAlertEnabled, cat.BudgetAlertThresholdPct,
				req.StartingBalance.Round(2),
			)
			if execErr != nil {
				return fmt.Errorf("failed to update monthly category snapshot: %w", execErr)
			}
			tagRows = tag.RowsAffected()
		} else {
			tag, execErr := tx.Exec(r.Context(), `
				UPDATE monthly_category_budgets
				SET name = $4,
				    group_name = $5,
				    original_planned = $6,
				    rollover_mode = $7,
				    sweep_target_category_id = $8,
				    held_in_account_id = $9,
				    target_amount = $10,
				    target_date = $11,
				    target_cadence = $12,
				    sort_order = $13,
				    budget_alert_enabled = $14,
				    budget_alert_threshold_pct = $15
				WHERE workspace_id = $1 AND category_id = $2 AND year_month = $3::date
			`,
				wsID, cat.ID, targetYM,
				cat.Name, cat.GroupName, cat.MonthlyBudget, string(cat.RolloverMode),
				cat.SweepTargetCategoryID, cat.HeldInAccountID, cat.TargetAmount, cat.TargetDate,
				cat.TargetCadence, cat.SortOrder, cat.BudgetAlertEnabled, cat.BudgetAlertThresholdPct,
			)
			if execErr != nil {
				return fmt.Errorf("failed to update monthly category snapshot: %w", execErr)
			}
			tagRows = tag.RowsAffected()
		}
		if tagRows == 0 {
			return ErrNotFound
		}

		if prevGroupName != cat.GroupName {
			if err := preserveGroupIfEmpty(r.Context(), tx, h.baselineSvc, wsID, targetYM, prevGroupName, preChangeGroupOrder); err != nil {
				return err
			}
			if err := removeFromEmptyGroupsIfPresent(r.Context(), tx, h.baselineSvc, wsID, targetYM, cat.GroupName); err != nil {
				return err
			}
		}

		if req.IsEssential != nil {
			if _, err := tx.Exec(r.Context(), `
				UPDATE categories
				SET is_essential = $3
				WHERE workspace_id = $1 AND id = $2
			`, wsID, cat.ID, *req.IsEssential); err != nil {
				return fmt.Errorf("failed to update category essential flag: %w", err)
			}
			cat.IsEssential = *req.IsEssential
		} else {
			if err := tx.QueryRow(r.Context(), `
				SELECT is_essential
				FROM categories
				WHERE workspace_id = $1 AND id = $2
			`, wsID, cat.ID).Scan(&cat.IsEssential); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("failed to load category essential flag: %w", err)
			}
		}

		// When renamed in the active/current month, keep associated rules' fallback name in sync.
		if targetYM.Equal(currentYM) {
			if _, err := tx.Exec(r.Context(), `
				UPDATE categorization_rules
				SET target_category_name = $3, updated_at = NOW()
				WHERE workspace_id = $1 AND category_id = $2
			`, wsID, cat.ID, cat.Name); err != nil {
				return fmt.Errorf("failed to sync categorization rule category name: %w", err)
			}
		}
		cat.WorkspaceID = wsID
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrMonthClosed) {
			writeErr(w, http.StatusConflict, "month_is_closed")
			return
		}
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusNotFound, "category_not_found")
			return
		}
		if errors.Is(err, ErrCyclicSweep) || errors.Is(err, ErrInvalidHeldAccount) {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_update_category")
		return
	}

	writeJSON(w, http.StatusOK, cat)
}

func (h *Handler) DeleteCategory(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	catID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_category_id")
		return
	}

	targetYM, err := parseMonthParam(r.URL.Query().Get("month"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid month format, expected YYYY-MM")
		return
	}
	nextYM := targetYM.AddDate(0, 1, 0)

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, wsErr := db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		closed, cErr := IsMonthClosedForWorkspace(r.Context(), tx, wsID, targetYM)
		if cErr != nil {
			return cErr
		}
		if closed {
			return ErrMonthClosed
		}

		// Snapshot the category name and group before removing from this month so any linked rule retains its fallback label
		// and an emptied group can be preserved in monthly_budget_metadata.
		var removedName, removedGroupName string
		_ = tx.QueryRow(ctxName(r.Context()), `
			SELECT COALESCE(NULLIF(mcb.name, ''), c.name), mcb.group_name
			FROM monthly_category_budgets mcb
			INNER JOIN categories c ON c.id = mcb.category_id AND c.workspace_id = mcb.workspace_id
			WHERE mcb.workspace_id = $1 AND mcb.category_id = $2 AND mcb.year_month = $3::date
		`, wsID, catID, targetYM).Scan(&removedName, &removedGroupName)

		var preChangeGroupOrder []string
		if removedGroupName != "" {
			var orderErr error
			preChangeGroupOrder, orderErr = snapshotMonthGroupOrder(r.Context(), tx, wsID, targetYM)
			if orderErr != nil {
				return orderErr
			}
		}

		tag, err := tx.Exec(r.Context(), `
			DELETE FROM monthly_category_budgets
			WHERE workspace_id = $1 AND category_id = $2 AND year_month = $3::date
		`, wsID, catID, targetYM)
		if err != nil {
			return fmt.Errorf("failed to delete category from month: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}

		if err := preserveGroupIfEmpty(r.Context(), tx, h.baselineSvc, wsID, targetYM, removedGroupName, preChangeGroupOrder); err != nil {
			return err
		}

		// Clean up non-sweep budget reallocations in this month referencing the deleted category.
		if _, err := tx.Exec(r.Context(), `
			DELETE FROM budget_reallocations
			WHERE workspace_id = $1
			  AND year_month = $2::date
			  AND is_rollover_sweep = FALSE
			  AND (from_category_id = $3 OR to_category_id = $3)
		`, wsID, targetYM, catID); err != nil {
			return fmt.Errorf("failed to delete month reallocations for category: %w", err)
		}

		// Clear sweep targets within this month only.
		if _, err := tx.Exec(r.Context(), `
			UPDATE monthly_category_budgets
			SET sweep_target_category_id = NULL
			WHERE workspace_id = $1 AND year_month = $2::date AND sweep_target_category_id = $3
		`, wsID, targetYM, catID); err != nil {
			return fmt.Errorf("failed to clear month sweep targets: %w", err)
		}

		// Uncategorize transactions in this month only; leave all other months untouched.
		if _, err := tx.Exec(r.Context(), `
			UPDATE transactions
			SET category_id = NULL,
			    categorized_by = 'MANUAL',
			    applied_rule_id = NULL,
			    needs_review = FALSE
			WHERE workspace_id = $1
			  AND category_id = $2
			  AND COALESCE(budget_month, date_trunc('month', transaction_date)::date) >= $3::date
			  AND COALESCE(budget_month, date_trunc('month', transaction_date)::date) < $4::date
		`, wsID, catID, targetYM, nextYM); err != nil {
			return fmt.Errorf("failed to uncategorize month transactions: %w", err)
		}

		if removedName != "" {
			if _, err := tx.Exec(r.Context(), `
				UPDATE categorization_rules
				SET target_category_name = COALESCE(NULLIF(target_category_name, ''), $3)
				WHERE workspace_id = $1 AND category_id = $2
			`, wsID, catID, removedName); err != nil {
				return fmt.Errorf("failed to preserve rule category label: %w", err)
			}
		}

		// Clean up the base identity row only if nothing across any month or rule still references it.
		var stillReferenced bool
		if err := tx.QueryRow(r.Context(), `
			SELECT EXISTS(SELECT 1 FROM monthly_category_budgets WHERE workspace_id = $1 AND category_id = $2)
			    OR EXISTS(SELECT 1 FROM transactions WHERE workspace_id = $1 AND category_id = $2)
			    OR EXISTS(SELECT 1 FROM accounts WHERE workspace_id = $1 AND debt_payoff_category_id = $2)
			    OR EXISTS(SELECT 1 FROM categorization_rules WHERE workspace_id = $1 AND category_id = $2)
		`, wsID, catID).Scan(&stillReferenced); err != nil {
			return fmt.Errorf("failed to check remaining category references: %w", err)
		}
		if !stillReferenced {
			if _, err := tx.Exec(r.Context(), `DELETE FROM categories WHERE id = $1 AND workspace_id = $2`, catID, wsID); err != nil {
				return fmt.Errorf("failed to prune unreferenced category: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrMonthClosed) {
			writeErr(w, http.StatusConflict, "month_is_closed")
			return
		}
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusNotFound, "category_not_found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_delete_category")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func ctxName(ctx context.Context) context.Context {
	return ctx
}

func snapshotMonthGroupOrder(ctx context.Context, tx pgx.Tx, wsID uuid.UUID, targetYM time.Time) ([]string, error) {
	rows, err := tx.Query(ctx, `
		SELECT group_name
		FROM monthly_category_budgets
		WHERE workspace_id = $1 AND year_month = $2::date
		GROUP BY group_name
		ORDER BY MIN(sort_order) ASC, group_name ASC
	`, wsID, targetYM)
	if err != nil {
		return nil, fmt.Errorf("failed to snapshot month group order: %w", err)
	}
	defer rows.Close()

	var order []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("failed to scan group name: %w", err)
		}
		order = append(order, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate group order: %w", err)
	}
	return order, nil
}

func preserveGroupIfEmpty(
	ctx context.Context,
	tx pgx.Tx,
	baselineSvc BaselineService,
	wsID uuid.UUID,
	targetYM time.Time,
	groupName string,
	preChangeGroupOrder []string,
) error {
	groupName = strings.TrimSpace(groupName)
	if groupName == "" {
		return nil
	}

	var hasItems bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM monthly_category_budgets
			WHERE workspace_id = $1 AND year_month = $2::date AND group_name = $3
		)
	`, wsID, targetYM, groupName).Scan(&hasItems); err != nil {
		return fmt.Errorf("failed to check remaining group items: %w", err)
	}
	if hasItems {
		return nil
	}

	meta, _, err := baselineSvc.GetGroupMetadata(ctx, tx, targetYM)
	if err != nil {
		return err
	}

	alreadyEmpty := false
	for _, g := range meta.EmptyGroups {
		if g == groupName {
			alreadyEmpty = true
			break
		}
	}
	changed := false
	if !alreadyEmpty {
		meta.EmptyGroups = append(meta.EmptyGroups, groupName)
		changed = true
	}
	if len(meta.GroupOrder) == 0 && len(preChangeGroupOrder) > 0 {
		meta.GroupOrder = preChangeGroupOrder
		changed = true
	}
	if !changed {
		return nil
	}
	return baselineSvc.UpdateGroupMetadata(ctx, tx, targetYM, meta)
}

func removeFromEmptyGroupsIfPresent(
	ctx context.Context,
	tx pgx.Tx,
	baselineSvc BaselineService,
	wsID uuid.UUID,
	targetYM time.Time,
	groupName string,
) error {
	groupName = strings.TrimSpace(groupName)
	if groupName == "" {
		return nil
	}

	meta, initialized, err := baselineSvc.GetGroupMetadata(ctx, tx, targetYM)
	if err != nil {
		return err
	}
	if !initialized || len(meta.EmptyGroups) == 0 {
		return nil
	}

	filtered := make([]string, 0, len(meta.EmptyGroups))
	removed := false
	for _, g := range meta.EmptyGroups {
		if g == groupName {
			removed = true
			continue
		}
		filtered = append(filtered, g)
	}
	if !removed {
		return nil
	}
	meta.EmptyGroups = filtered
	return baselineSvc.UpdateGroupMetadata(ctx, tx, targetYM, meta)
}

func (h *Handler) GetMonthBudget(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	ym, err := parseMonthParam(r.URL.Query().Get("month"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid month format, expected YYYY-MM")
		return
	}

	var details *MonthBudgetDetails
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		if err := h.baselineSvc.InitializeFirstMonthIfEmpty(r.Context(), tx, ym); err != nil {
			return err
		}
		var txErr error
		details, txErr = ComputeMonthDetails(r.Context(), tx, ym)
		return txErr
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_load_month_budget")
		return
	}

	writeJSON(w, http.StatusOK, details)
}

func (h *Handler) ReallocateFunds(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var dto ReallocateFundsDTO
	if err := json.NewDecoder(r.Body).Decode(&dto); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}
	if err := dto.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	ym, err := parseMonthParam(dto.YearMonth)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid year_month format")
		return
	}

	req, err := dto.ToBatchRequest(ym)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	var batchID uuid.UUID
	var created []BudgetReallocationView
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var txErr error
		batchID, created, txErr = h.reallocSvc.TransferBatch(r.Context(), tx, req)
		return txErr
	})
	if err != nil {
		if errors.Is(err, ErrMonthClosed) {
			writeErr(w, http.StatusConflict, "month_is_closed")
			return
		}
		if errors.Is(err, ErrInsufficientDonorFunds) ||
			errors.Is(err, ErrInsufficientLeftToBudget) ||
			errors.Is(err, ErrInsufficientUnreservedCash) ||
			errors.Is(err, ErrInvalidAmount) ||
			errors.Is(err, ErrSameCategoryTransfer) ||
			errors.Is(err, ErrInvalidSourceType) ||
			errors.Is(err, ErrCategoryNotInMonth) ||
			errors.Is(err, ErrEmptyTransferBatch) {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusNotFound, "category_not_found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_reallocate_funds")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "reallocated",
		"batch_id":      batchID,
		"reallocations": created,
	})
}

func (h *Handler) UndoReallocation(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_reallocation_id")
		return
	}

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		return h.reallocSvc.UndoReallocation(r.Context(), tx, id)
	})
	if err != nil {
		if errors.Is(err, ErrMonthClosed) {
			writeErr(w, http.StatusConflict, "month_is_closed")
			return
		}
		if errors.Is(err, ErrRolloverSweepImmutable) {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusNotFound, "reallocation_not_found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_undo_reallocation")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "undone"})
}

func (h *Handler) UndoReallocationBatch(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	batchID, err := uuid.Parse(chi.URLParam(r, "batchId"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_batch_id")
		return
	}

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		return h.reallocSvc.UndoReallocationBatch(r.Context(), tx, batchID)
	})
	if err != nil {
		if errors.Is(err, ErrMonthClosed) {
			writeErr(w, http.StatusConflict, "month_is_closed")
			return
		}
		if errors.Is(err, ErrRolloverSweepImmutable) {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusNotFound, "reallocation_batch_not_found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_undo_reallocation_batch")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "undone"})
}

func (h *Handler) SetDeficitDeferral(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var dto DeficitDeferralDTO
	if err := json.NewDecoder(r.Body).Decode(&dto); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}
	if err := dto.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	ym, err := parseMonthParam(dto.YearMonth)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid year_month format")
		return
	}

	var deferredAt *time.Time
	var deferredAmount *decimal.Decimal
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		wsID, wsErr := db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		closed, cErr := IsMonthClosedForWorkspace(r.Context(), tx, wsID, ym)
		if cErr != nil {
			return cErr
		}
		if closed {
			return ErrMonthClosed
		}
		if err := h.baselineSvc.InitializeMonth(r.Context(), tx, ym); err != nil {
			return err
		}

		if dto.Deferred {
			details, dErr := ComputeMonthDetails(r.Context(), tx, ym)
			if dErr != nil {
				return dErr
			}
			amt := decimal.Zero.Round(2)
			if details.DeficitPreview != nil {
				amt = details.DeficitPreview.TotalDeficit.Round(2)
			}
			if err := tx.QueryRow(r.Context(), `
				UPDATE monthly_budget_metadata
				SET deficit_deferred_at = NOW(),
				    deficit_deferred_amount = $3,
				    updated_at = NOW()
				WHERE workspace_id = $1 AND year_month = $2::date
				RETURNING deficit_deferred_at, deficit_deferred_amount
			`, wsID, ym, amt).Scan(&deferredAt, &deferredAmount); err != nil {
				return fmt.Errorf("failed to set deficit deferral: %w", err)
			}
		} else {
			if _, err := tx.Exec(r.Context(), `
				UPDATE monthly_budget_metadata
				SET deficit_deferred_at = NULL,
				    deficit_deferred_amount = NULL,
				    updated_at = NOW()
				WHERE workspace_id = $1 AND year_month = $2::date
			`, wsID, ym); err != nil {
				return fmt.Errorf("failed to clear deficit deferral: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrMonthClosed) {
			writeErr(w, http.StatusConflict, "month_is_closed")
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_update_deficit_deferral")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":                  "updated",
		"deficit_deferred_at":     deferredAt,
		"deficit_deferred_amount": deferredAmount,
	})
}

func (h *Handler) UpdateMonthlyPlanned(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	catID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_category_id")
		return
	}

	var dto UpdateMonthlyPlannedDTO
	if err := json.NewDecoder(r.Body).Decode(&dto); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}
	if err := dto.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	ym, err := parseMonthParam(dto.YearMonth)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid year_month format")
		return
	}

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		return h.baselineSvc.SetMonthlyPlanned(r.Context(), tx, catID, ym, dto.OriginalPlanned)
	})
	if err != nil {
		if errors.Is(err, ErrMonthClosed) {
			writeErr(w, http.StatusConflict, "month_is_closed")
			return
		}
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusNotFound, "category_not_found")
			return
		}
		if errors.Is(err, ErrInvalidAmount) {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_update_monthly_planned")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (h *Handler) CopyMonth(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var dto CopyMonthDTO
	if err := json.NewDecoder(r.Body).Decode(&dto); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}
	if err := dto.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	srcYM, err := parseMonthParam(dto.SourceMonth)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid source_month format")
		return
	}
	tgtYM, err := parseMonthParam(dto.TargetMonth)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid target_month format")
		return
	}

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		return h.baselineSvc.CopyMonthFrom(r.Context(), tx, srcYM, tgtYM)
	})
	if err != nil {
		if errors.Is(err, ErrMonthClosed) {
			writeErr(w, http.StatusConflict, "month_is_closed")
			return
		}
		if errors.Is(err, ErrCopySourceNotFound) {
			writeErr(w, http.StatusNotFound, "source_month_not_found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_copy_month")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "copied"})
}

func (h *Handler) UpdateGroupMetadata(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var dto UpdateGroupMetadataDTO
	if err := json.NewDecoder(r.Body).Decode(&dto); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}
	if err := dto.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	ym, err := parseMonthParam(dto.YearMonth)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid year_month format")
		return
	}

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		return h.baselineSvc.UpdateGroupMetadata(r.Context(), tx, ym, MonthGroupMetadata{
			GroupOrder:  dto.GroupOrder,
			GroupColors: dto.GroupColors,
			EmptyGroups: dto.EmptyGroups,
		})
	})
	if err != nil {
		if errors.Is(err, ErrMonthClosed) {
			writeErr(w, http.StatusConflict, "month_is_closed")
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_update_group_metadata")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (h *Handler) CloseMonth(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var dto MonthActionDTO
	if err := json.NewDecoder(r.Body).Decode(&dto); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}
	if err := dto.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	ym, err := parseMonthParam(dto.YearMonth)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid year_month format")
		return
	}

	var wsID uuid.UUID
	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		var wsErr error
		wsID, wsErr = db.ActiveWorkspaceID(r.Context(), tx)
		if wsErr != nil {
			return wsErr
		}
		closed, cErr := IsMonthClosedForWorkspace(r.Context(), tx, wsID, ym)
		if cErr != nil {
			return cErr
		}
		if closed {
			return ErrMonthAlreadyClosed
		}
		return h.baselineSvc.InitializeMonth(r.Context(), tx, ym)
	})
	if err != nil {
		if errors.Is(err, ErrMonthAlreadyClosed) {
			writeErr(w, http.StatusConflict, "month_already_closed")
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_prepare_close_month")
		return
	}

	if h.closeMonthWF == nil {
		writeErr(w, http.StatusServiceUnavailable, "temporal_unavailable")
		return
	}

	workflowID, err := h.closeMonthWF.Start(r.Context(), temporalinternal.SyncScope{
		WorkspaceID: wsID,
		UserID:      userID,
	}, ym, dto.SkipRollover)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_start_month_rollover")
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]string{
		"workflow_id": workflowID,
		"status":      "accepted",
	})
}

func (h *Handler) ReopenMonth(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var dto MonthActionDTO
	if err := json.NewDecoder(r.Body).Decode(&dto); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}
	if err := dto.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	ym, err := parseMonthParam(dto.YearMonth)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid year_month format")
		return
	}

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		return h.baselineSvc.ReopenMonth(r.Context(), tx, ym)
	})
	if err != nil {
		if errors.Is(err, ErrMonthAlreadyOpen) {
			writeErr(w, http.StatusNotFound, "month_not_closed")
			return
		}
		if errors.Is(err, ErrLaterMonthClosed) {
			writeErr(w, http.StatusConflict, "later_month_is_closed")
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_reopen_month")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "reopened"})
}

func (h *Handler) DeleteFutureMonthBudgets(w http.ResponseWriter, r *http.Request) {
	userID, err := middleware.GetUserID(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	currentMonth := time.Now().UTC().Format("2006-01") + "-01"
	var totalDeleted int64
	var deletedMonths int64

	err = db.WithWorkspaceTx(r.Context(), h.pool, userID, func(tx pgx.Tx) error {
		if qErr := tx.QueryRow(r.Context(), `
			SELECT COUNT(DISTINCT year_month) FROM (
				SELECT year_month FROM monthly_category_budgets WHERE year_month > $1::date
				UNION
				SELECT year_month FROM monthly_planned_incomes WHERE year_month > $1::date
				UNION
				SELECT year_month FROM budget_reallocations WHERE year_month > $1::date
				UNION
				SELECT year_month FROM monthly_budget_metadata WHERE year_month > $1::date
			) AS future_months
		`, currentMonth).Scan(&deletedMonths); qErr != nil {
			return fmt.Errorf("failed to count future months: %w", qErr)
		}

		tables := []string{
			"monthly_category_budgets",
			"monthly_planned_incomes",
			"budget_reallocations",
			"monthly_budget_metadata",
		}
		for _, table := range tables {
			tag, execErr := tx.Exec(r.Context(), fmt.Sprintf(`DELETE FROM %s WHERE year_month > $1::date`, table), currentMonth)
			if execErr != nil {
				return fmt.Errorf("failed to delete future rows from %s: %w", table, execErr)
			}
			totalDeleted += tag.RowsAffected()
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_delete_future_budgets")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "deleted",
		"deleted_count":  totalDeleted,
		"deleted_months": deletedMonths,
	})
}

func validateHeldInAccount(ctx context.Context, tx pgx.Tx, wsID, acctID uuid.UUID) error {
	var acctType string
	err := tx.QueryRow(ctx, `
		SELECT type::text
		FROM accounts
		WHERE id = $1 AND workspace_id = $2
	`, acctID, wsID).Scan(&acctType)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidHeldAccount
		}
		return fmt.Errorf("failed to validate held account: %w", err)
	}
	switch acctType {
	case "checking", "savings", "cash":
		return nil
	default:
		return ErrInvalidHeldAccount
	}
}

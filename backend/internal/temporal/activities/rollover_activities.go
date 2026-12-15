package activities

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/budget"
	"github.com/ckchessmaster/budget-app/backend/internal/insights"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"go.temporal.io/sdk/temporal"
)

// RolloverActivities implements Temporal activities for executing month-end budget rollovers.
type RolloverActivities struct {
	Pool *pgxpool.Pool
}

// ExecuteWorkspaceRolloverInput identifies the scoped workspace, acting user, and source month (M) to roll over into M+1.
type ExecuteWorkspaceRolloverInput struct {
	temporalinternal.SyncScope
	SourceMonth  time.Time `json:"source_month"`
	SkipRollover bool      `json:"skip_rollover,omitempty"`
}

// WorkspaceRolloverResult summarizes the persisted month-end rollover outcome for a single workspace.
type WorkspaceRolloverResult struct {
	WorkspaceID            uuid.UUID       `json:"workspace_id"`
	SourceMonth            time.Time       `json:"source_month"`
	TargetMonth            time.Time       `json:"target_month"`
	RunID                  uuid.UUID       `json:"run_id,omitempty"`
	AlreadyExecuted        bool            `json:"already_executed"`
	Skipped                bool            `json:"skipped"`
	CategoriesProcessed    int             `json:"categories_processed"`
	SweepTransfersRecorded int             `json:"sweep_transfers_recorded"`
	InterlocksCreated      int             `json:"interlocks_created"`
	TotalRolledOver        decimal.Decimal `json:"total_rolled_over"`
	TotalSweptToCategories decimal.Decimal `json:"total_swept_to_categories"`
	TotalSweptToPool       decimal.Decimal `json:"total_swept_to_pool"`
	TotalCashDeficit       decimal.Decimal `json:"total_cash_deficit"`
	TotalCCDeficit         decimal.Decimal `json:"total_cc_deficit"`
	RequiresNotification   bool            `json:"requires_notification"`
}

type rolloverCategoryState struct {
	Category     budget.Category
	CategoryName string
	Remaining    decimal.Decimal
}

// ExecuteWorkspaceRolloverActivity evaluates and persists a workspace's month-end rollover from M to M+1
// inside a single idempotent, RLS-scoped PostgreSQL transaction.
func (a *RolloverActivities) ExecuteWorkspaceRolloverActivity(ctx context.Context, input ExecuteWorkspaceRolloverInput) (*WorkspaceRolloverResult, error) {
	if a.Pool == nil {
		return nil, temporal.NewNonRetryableApplicationError("database pool is not configured", "NilPoolError", nil)
	}
	if input.WorkspaceID == uuid.Nil || input.UserID == uuid.Nil {
		return nil, temporal.NewNonRetryableApplicationError("workspace_id and user_id are required", "InvalidRolloverInput", nil)
	}
	if input.SourceMonth.IsZero() {
		return nil, temporal.NewNonRetryableApplicationError("source_month is required", "InvalidRolloverInput", nil)
	}

	sourceMonth := budget.NormalizeYearMonth(input.SourceMonth)
	targetMonth := sourceMonth.AddDate(0, 1, 0)
	ctx = db.WithWorkspaceID(ctx, input.WorkspaceID)

	tx, err := db.BeginWorkspaceTx(ctx, a.Pool, input.UserID)
	if err != nil {
		return nil, fmt.Errorf("failed to begin scoped rollover transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. Lock workspace row so concurrent runs serialize and missing workspaces skip cleanly.
	var lockedWS uuid.UUID
	if err := tx.QueryRow(ctx, `
		SELECT id
		FROM workspaces
		WHERE id = $1
		FOR UPDATE
	`, input.WorkspaceID).Scan(&lockedWS); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return &WorkspaceRolloverResult{
				WorkspaceID: input.WorkspaceID,
				SourceMonth: sourceMonth,
				TargetMonth: targetMonth,
				Skipped:     true,
			}, nil
		}
		return nil, fmt.Errorf("failed to lock workspace %s: %w", input.WorkspaceID, err)
	}

	// 2. Idempotency check against month_end_rollover_runs.
	var existing WorkspaceRolloverResult
	err = tx.QueryRow(ctx, `
		SELECT id, total_rolled_over, total_swept_to_categories, total_swept_to_pool, total_cash_deficit, total_cc_deficit
		FROM month_end_rollover_runs
		WHERE workspace_id = $1 AND source_month = $2::date
	`, input.WorkspaceID, sourceMonth).Scan(
		&existing.RunID,
		&existing.TotalRolledOver,
		&existing.TotalSweptToCategories,
		&existing.TotalSweptToPool,
		&existing.TotalCashDeficit,
		&existing.TotalCCDeficit,
	)
	if err == nil {
		existing.WorkspaceID = input.WorkspaceID
		existing.SourceMonth = sourceMonth
		existing.TargetMonth = targetMonth
		existing.AlreadyExecuted = true
		existing.TotalRolledOver = existing.TotalRolledOver.Round(2)
		existing.TotalSweptToCategories = existing.TotalSweptToCategories.Round(2)
		existing.TotalSweptToPool = existing.TotalSweptToPool.Round(2)
		existing.TotalCashDeficit = existing.TotalCashDeficit.Round(2)
		existing.TotalCCDeficit = existing.TotalCCDeficit.Round(2)
		existing.RequiresNotification = existing.TotalCCDeficit.GreaterThan(decimal.Zero)
		return &existing, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("failed to check rollover run idempotency: %w", err)
	}

	// 3. Load source month (M) category baselines, reallocations, and spend.
	catStates, err := loadSourceMonthCategoryStates(ctx, tx, input.WorkspaceID, sourceMonth, targetMonth)
	if err != nil {
		return nil, err
	}

	// 4. Evaluate pure rollover and credit card interlock plans (or skip all rollover effects when SkipRollover is true).
	var rolloverPlan budget.WorkspaceRolloverPlan
	var interlockPlan budget.CCDebtInterlockPlan
	if input.SkipRollover {
		zero := decimal.Zero.Round(2)
		rolloverPlan = budget.WorkspaceRolloverPlan{
			Results:                make([]budget.RolloverExecutionResult, len(catStates)),
			SweepTransfers:         nil,
			TotalRolledOver:        zero,
			TotalSweptToCategories: zero,
			TotalSweptToPool:       zero,
			TotalDeficit:           zero,
		}
		for i, st := range catStates {
			planned := st.Category.MonthlyBudget.Round(2)
			if planned.LessThan(decimal.Zero) {
				planned = zero
			}
			rolloverPlan.Results[i] = budget.RolloverExecutionResult{
				CategoryID:         st.Category.ID,
				Mode:               st.Category.RolloverMode,
				CarryoverAmount:    zero,
				NextMonthAssigned:  planned,
				NextMonthAvailable: planned,
			}
		}
		interlockPlan = budget.CCDebtInterlockPlan{
			SourceMonth:      sourceMonth,
			TargetMonth:      targetMonth,
			TotalCCDeficit:   zero,
			TotalCashDeficit: zero,
		}
	} else {
		ccSpendByCat, err := loadWorkspaceCategoryCCSpend(ctx, tx, input.WorkspaceID, sourceMonth, targetMonth)
		if err != nil {
			return nil, err
		}

		rolloverInputs := make([]budget.CategoryRolloverInput, len(catStates))
		deficitInputs := make([]budget.CategoryDeficitInput, len(catStates))
		for i, st := range catStates {
			rolloverInputs[i] = budget.CategoryRolloverInput{
				Category:  st.Category,
				Remaining: st.Remaining,
			}
			deficitInputs[i] = budget.CategoryDeficitInput{
				CategoryID:    st.Category.ID,
				CategoryName:  st.CategoryName,
				Remaining:     st.Remaining,
				CCSpendByCard: ccSpendByCat[st.Category.ID],
			}
		}

		rolloverPlan = budget.PlanWorkspaceRollover(rolloverInputs)
		interlockPlan = budget.EvaluateCCDebtInterlock(sourceMonth, deficitInputs)
	}

	// 6. Freeze or update monthly baselines in monthly_category_budgets for targetMonth (M+1).
	// If targetMonth was already initialized/customized by the user ahead of time, preserve its
	// custom category list, group layout, and planned amounts, and apply only carryover_balance
	// (sweeping any removed source-month fund carryovers back to Ready to Assign).
	var targetInitialized bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM monthly_budget_metadata WHERE workspace_id = $1 AND year_month = $2::date)
		    OR EXISTS(SELECT 1 FROM monthly_category_budgets WHERE workspace_id = $1 AND year_month = $2::date)
	`, input.WorkspaceID, targetMonth).Scan(&targetInitialized); err != nil {
		return nil, fmt.Errorf("failed to check target month initialization: %w", err)
	}

	priorCarryovers := make(map[string]string)
	targetCatIDs := make(map[uuid.UUID]struct{})
	if targetInitialized {
		tcRows, err := tx.Query(ctx, `
			SELECT category_id, carryover_balance
			FROM monthly_category_budgets
			WHERE workspace_id = $1 AND year_month = $2::date
		`, input.WorkspaceID, targetMonth)
		if err != nil {
			return nil, fmt.Errorf("failed to snapshot target month carryovers: %w", err)
		}
		for tcRows.Next() {
			var cid uuid.UUID
			var bal decimal.Decimal
			if err := tcRows.Scan(&cid, &bal); err != nil {
				tcRows.Close()
				return nil, fmt.Errorf("failed to scan target month carryover: %w", err)
			}
			targetCatIDs[cid] = struct{}{}
			if !bal.IsZero() {
				priorCarryovers[cid.String()] = bal.Round(2).StringFixed(2)
			}
		}
		tcRows.Close()
		if err := tcRows.Err(); err != nil {
			return nil, err
		}
	} else {
		if _, err := tx.Exec(ctx, `
			INSERT INTO monthly_budget_metadata (workspace_id, year_month, group_order, group_colors, empty_groups)
			SELECT $1,
			       $3::date,
			       COALESCE(m.group_order, '[]'::jsonb),
			       COALESCE(m.group_colors, '{}'::jsonb),
			       COALESCE(m.empty_groups, '[]'::jsonb)
			FROM (SELECT 1) AS dummy
			LEFT JOIN monthly_budget_metadata m
			       ON m.workspace_id = $1 AND m.year_month = $2::date
			ON CONFLICT (workspace_id, year_month) DO NOTHING
		`, input.WorkspaceID, sourceMonth, targetMonth); err != nil {
			return nil, fmt.Errorf("failed to initialize target month metadata: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO monthly_planned_incomes (workspace_id, year_month, name, amount)
			SELECT src.workspace_id,
			       $3::date,
			       src.name,
			       src.amount
			FROM monthly_planned_incomes src
			WHERE src.workspace_id = $1
			  AND src.year_month = $2::date
			  AND NOT EXISTS (
			      SELECT 1
			      FROM monthly_planned_incomes tgt
			      WHERE tgt.workspace_id = $1
			        AND tgt.year_month = $3::date
			        AND LOWER(TRIM(tgt.name)) = LOWER(TRIM(src.name))
			  )
		`, input.WorkspaceID, sourceMonth, targetMonth); err != nil {
			return nil, fmt.Errorf("failed to copy target month planned incomes: %w", err)
		}
	}

	stateByID := make(map[uuid.UUID]budget.Category, len(catStates))
	for _, st := range catStates {
		stateByID[st.Category.ID] = st.Category
	}

	for _, res := range rolloverPlan.Results {
		if targetInitialized {
			if input.SkipRollover {
				// Lock-only close leaves an already-initialized target month completely untouched.
				continue
			}
			if _, existsInTarget := targetCatIDs[res.CategoryID]; existsInTarget {
				if _, err := tx.Exec(ctx, `
					UPDATE monthly_category_budgets
					SET carryover_balance = $4
					WHERE workspace_id = $1 AND category_id = $2 AND year_month = $3::date
				`, input.WorkspaceID, res.CategoryID, targetMonth, res.CarryoverAmount.Round(2)); err != nil {
					return nil, fmt.Errorf("failed to update target month carryover for category %s: %w", res.CategoryID, err)
				}
			} else if res.CarryoverAmount.GreaterThan(decimal.Zero) {
				// Source-month fund/carryover was removed in targetMonth; return funds to Ready to Assign.
				catID := res.CategoryID
				reason := fmt.Sprintf("Carryover from removed category in %s", sourceMonth.Format("2006-01"))
				if _, err := tx.Exec(ctx, `
					INSERT INTO monthly_rollover_adjustments
						(workspace_id, source_month, target_month, category_id, interlock_id, adjustment_type, amount, is_active, reason)
					VALUES ($1, $2::date, $3::date, $4, NULL, 'SWEEP_TO_POOL', $5, TRUE, $6)
				`, input.WorkspaceID, sourceMonth, targetMonth, catID, res.CarryoverAmount.Round(2), reason); err != nil {
					return nil, fmt.Errorf("failed to sweep removed category carryover to pool: %w", err)
				}
			}
			continue
		}

		cat := stateByID[res.CategoryID]
		if _, err := tx.Exec(ctx, `
			INSERT INTO monthly_category_budgets (
				workspace_id, category_id, year_month, original_planned, carryover_balance,
				name, group_name, rollover_mode, sweep_target_category_id, held_in_account_id,
				target_amount, target_date, target_cadence, sort_order,
				budget_alert_enabled, budget_alert_threshold_pct
			)
			VALUES ($1, $2, $3::date, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
			ON CONFLICT (workspace_id, category_id, year_month)
			DO UPDATE SET original_planned = EXCLUDED.original_planned,
			              carryover_balance = EXCLUDED.carryover_balance
		`,
			input.WorkspaceID, res.CategoryID, targetMonth, res.NextMonthAssigned.Round(2), res.CarryoverAmount.Round(2),
			cat.Name, cat.GroupName, string(cat.RolloverMode), cat.SweepTargetCategoryID, cat.HeldInAccountID,
			cat.TargetAmount, cat.TargetDate, cat.TargetCadence, cat.SortOrder,
			cat.BudgetAlertEnabled, cat.BudgetAlertThresholdPct,
		); err != nil {
			return nil, fmt.Errorf("failed to freeze target month baseline for category %s: %w", res.CategoryID, err)
		}
	}

	// 7. Audit category-to-category sweeps in budget_reallocations under sourceMonth (M)
	// so ComputeMonthDetails(M+1) does not double-count them alongside carryover_balance.
	sweepReason := fmt.Sprintf("Month-end rollover sweep (%s -> %s)", sourceMonth.Format("2006-01"), targetMonth.Format("2006-01"))
	sweepCount := 0
	for _, st := range rolloverPlan.SweepTransfers {
		amt := st.Amount.Round(2)
		if !amt.GreaterThan(decimal.Zero) {
			continue
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO budget_reallocations (workspace_id, year_month, from_category_id, to_category_id, amount, reason, is_rollover_sweep)
			VALUES ($1, $2::date, $3, $4, $5, $6, TRUE)
		`, input.WorkspaceID, sourceMonth, st.FromCategoryID, st.ToCategoryID, amt, sweepReason); err != nil {
			return nil, fmt.Errorf("failed to audit rollover sweep transfer: %w", err)
		}
		sweepCount++
	}

	// 8. Insert SWEEP_TO_POOL and CASH_DEFICIT_DEDUCTION rollover adjustments targeting M+1.
	for _, res := range rolloverPlan.Results {
		amt := res.SweptToPool.Round(2)
		if !amt.GreaterThan(decimal.Zero) {
			continue
		}
		catID := res.CategoryID
		reason := fmt.Sprintf("Month-end sweep to Ready to Assign from %s", sourceMonth.Format("2006-01"))
		if _, err := tx.Exec(ctx, `
			INSERT INTO monthly_rollover_adjustments
				(workspace_id, source_month, target_month, category_id, interlock_id, adjustment_type, amount, is_active, reason)
			VALUES ($1, $2::date, $3::date, $4, NULL, 'SWEEP_TO_POOL', $5, TRUE, $6)
		`, input.WorkspaceID, sourceMonth, targetMonth, catID, amt, reason); err != nil {
			return nil, fmt.Errorf("failed to insert SWEEP_TO_POOL adjustment: %w", err)
		}
	}

	for _, det := range interlockPlan.CategoryDetails {
		cashDeficit := det.CashDeficit.Round(2)
		if !cashDeficit.GreaterThan(decimal.Zero) {
			continue
		}
		catID := det.CategoryID
		reason := fmt.Sprintf("Cash overspend deficit from %s (%s)", sourceMonth.Format("2006-01"), det.CategoryName)
		if _, err := tx.Exec(ctx, `
			INSERT INTO monthly_rollover_adjustments
				(workspace_id, source_month, target_month, category_id, interlock_id, adjustment_type, amount, is_active, reason)
			VALUES ($1, $2::date, $3::date, $4, NULL, 'CASH_DEFICIT_DEDUCTION', $5, TRUE, $6)
		`, input.WorkspaceID, sourceMonth, targetMonth, catID, cashDeficit.Neg().Round(2), reason); err != nil {
			return nil, fmt.Errorf("failed to insert CASH_DEFICIT_DEDUCTION adjustment: %w", err)
		}
	}

	// 9. Insert PENDING credit_card_debt_interlocks and linked CC_DEFICIT_DEDUCTION rows targeting M+1.
	interlocksCreated := 0
	for _, item := range interlockPlan.AccountInterlocks {
		amt := item.DeficitAmount.Round(2)
		if !amt.GreaterThan(decimal.Zero) {
			continue
		}
		var acctID *uuid.UUID
		if item.AccountID != nil && *item.AccountID != uuid.Nil {
			cp := *item.AccountID
			acctID = &cp
		}

		var ilID uuid.UUID
		err := tx.QueryRow(ctx, `
			INSERT INTO credit_card_debt_interlocks
				(workspace_id, account_id, source_month, target_month, deficit_amount, status)
			VALUES ($1, $2, $3::date, $4::date, $5, 'PENDING')
			ON CONFLICT (workspace_id, account_id, source_month) DO NOTHING
			RETURNING id
		`, input.WorkspaceID, acctID, sourceMonth, targetMonth, amt).Scan(&ilID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("failed to insert credit card debt interlock: %w", err)
		}

		reason := fmt.Sprintf("Uncovered credit card overspend from %s", sourceMonth.Format("2006-01"))
		if _, err := tx.Exec(ctx, `
			INSERT INTO monthly_rollover_adjustments
				(workspace_id, source_month, target_month, category_id, interlock_id, adjustment_type, amount, is_active, reason)
			VALUES ($1, $2::date, $3::date, NULL, $4, 'CC_DEFICIT_DEDUCTION', $5, TRUE, $6)
		`, input.WorkspaceID, sourceMonth, targetMonth, ilID, amt.Neg().Round(2), reason); err != nil {
			return nil, fmt.Errorf("failed to insert CC_DEFICIT_DEDUCTION adjustment: %w", err)
		}
		interlocksCreated++
	}

	// 10. Record audit run in month_end_rollover_runs.
	priorCarryoversJSON, err := json.Marshal(priorCarryovers)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal prior carryovers: %w", err)
	}
	var runID uuid.UUID
	if err := tx.QueryRow(ctx, `
		INSERT INTO month_end_rollover_runs (
			workspace_id, source_month, target_month,
			total_rolled_over, total_swept_to_categories, total_swept_to_pool,
			total_cash_deficit, total_cc_deficit,
			prior_target_carryovers, created_target_month
		)
		VALUES ($1, $2::date, $3::date, $4, $5, $6, $7, $8, $9::jsonb, $10)
		RETURNING id
	`,
		input.WorkspaceID,
		sourceMonth,
		targetMonth,
		rolloverPlan.TotalRolledOver.Round(2),
		rolloverPlan.TotalSweptToCategories.Round(2),
		rolloverPlan.TotalSweptToPool.Round(2),
		interlockPlan.TotalCashDeficit.Round(2),
		interlockPlan.TotalCCDeficit.Round(2),
		priorCarryoversJSON,
		!targetInitialized,
	).Scan(&runID); err != nil {
		return nil, fmt.Errorf("failed to insert month_end_rollover_runs record: %w", err)
	}

	// 11. Idempotently capture an end-of-month net worth snapshot for sourceMonth.
	if _, err := insights.CaptureNetWorthSnapshot(ctx, tx, sourceMonth, time.Now().UTC()); err != nil {
		return nil, fmt.Errorf("failed to capture month-end net worth snapshot: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit rollover transaction: %w", err)
	}

	return &WorkspaceRolloverResult{
		WorkspaceID:            input.WorkspaceID,
		SourceMonth:            sourceMonth,
		TargetMonth:            targetMonth,
		RunID:                  runID,
		AlreadyExecuted:        false,
		Skipped:                false,
		CategoriesProcessed:    len(rolloverPlan.Results),
		SweepTransfersRecorded: sweepCount,
		InterlocksCreated:      interlocksCreated,
		TotalRolledOver:        rolloverPlan.TotalRolledOver.Round(2),
		TotalSweptToCategories: rolloverPlan.TotalSweptToCategories.Round(2),
		TotalSweptToPool:       rolloverPlan.TotalSweptToPool.Round(2),
		TotalCashDeficit:       interlockPlan.TotalCashDeficit.Round(2),
		TotalCCDeficit:         interlockPlan.TotalCCDeficit.Round(2),
		RequiresNotification:   interlockPlan.RequiresNotification,
	}, nil
}

func loadSourceMonthCategoryStates(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	sourceMonth time.Time,
	targetMonth time.Time,
) ([]rolloverCategoryState, error) {
	var useSnapshotOnly bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM monthly_budget_metadata WHERE workspace_id = $1 AND year_month = $2::date
		)
	`, workspaceID, sourceMonth).Scan(&useSnapshotOnly); err != nil {
		return nil, fmt.Errorf("failed to check source month snapshot: %w", err)
	}

	var rows pgx.Rows
	var err error
	if useSnapshotOnly {
		rows, err = tx.Query(ctx, `
			WITH cat_realloc AS (
				SELECT mcb.category_id,
				       COALESCE(SUM(CASE WHEN r.to_category_id = mcb.category_id THEN r.amount ELSE 0 END), 0) -
				       COALESCE(SUM(CASE WHEN r.from_category_id = mcb.category_id THEN r.amount ELSE 0 END), 0) AS net_transfer
				FROM monthly_category_budgets mcb
				LEFT JOIN budget_reallocations r
				       ON r.workspace_id = $3
				      AND r.year_month = $1::date
				      AND r.is_rollover_sweep = FALSE
				      AND (r.to_category_id = mcb.category_id OR r.from_category_id = mcb.category_id)
				WHERE mcb.workspace_id = $3 AND mcb.year_month = $1::date
				GROUP BY mcb.category_id
			),
			cat_spend AS (
				SELECT t.category_id,
				       COALESCE(SUM(CASE WHEN t.status = 'POSTED' THEN -t.amount ELSE 0 END), 0) AS spent_cleared,
				       COALESCE(SUM(CASE WHEN t.status = 'PENDING' THEN -t.amount ELSE 0 END), 0) AS spent_pending
				FROM transactions t
				INNER JOIN accounts a ON a.id = t.account_id
				WHERE t.workspace_id = $3
				  AND a.workspace_id = $3
				  AND t.category_id IS NOT NULL
				  AND t.is_transfer = FALSE
				  AND a.is_on_budget = TRUE
				  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) >= $1::date
				  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) < $2::date
				GROUP BY t.category_id
			)
			SELECT c.id,
			       c.workspace_id,
			       COALESCE(NULLIF(mcb.name, ''), c.name) AS name,
			       COALESCE(NULLIF(mcb.group_name, ''), c.group_name) AS group_name,
			       COALESCE(mcb.rollover_mode, c.rollover_mode) AS rollover_mode,
			       CASE WHEN mcb.name IS NOT NULL THEN mcb.sweep_target_category_id ELSE c.sweep_target_category_id END,
			       CASE WHEN mcb.name IS NOT NULL THEN mcb.held_in_account_id ELSE c.held_in_account_id END,
			       CASE WHEN mcb.name IS NOT NULL THEN mcb.target_amount ELSE c.target_amount END,
			       CASE WHEN mcb.name IS NOT NULL THEN mcb.target_date ELSE c.target_date END,
			       COALESCE(mcb.target_cadence, c.target_cadence) AS target_cadence,
			       COALESCE(mcb.sort_order, c.sort_order) AS sort_order,
			       COALESCE(mcb.budget_alert_enabled, c.budget_alert_enabled) AS budget_alert_enabled,
			       COALESCE(mcb.budget_alert_threshold_pct, c.budget_alert_threshold_pct) AS budget_alert_threshold_pct,
			       mcb.original_planned,
			       COALESCE(mcb.carryover_balance, 0) AS carryover_balance,
			       COALESCE(cr.net_transfer, 0) AS net_transfer,
			       COALESCE(cs.spent_cleared, 0) AS spent_cleared,
			       COALESCE(cs.spent_pending, 0) AS spent_pending
			FROM monthly_category_budgets mcb
			INNER JOIN categories c ON c.id = mcb.category_id AND c.workspace_id = mcb.workspace_id
			LEFT JOIN cat_realloc cr ON cr.category_id = mcb.category_id
			LEFT JOIN cat_spend cs ON cs.category_id = mcb.category_id
			WHERE mcb.workspace_id = $3 AND mcb.year_month = $1::date
			ORDER BY COALESCE(mcb.sort_order, c.sort_order) ASC,
			         COALESCE(NULLIF(mcb.group_name, ''), c.group_name) ASC,
			         COALESCE(NULLIF(mcb.name, ''), c.name) ASC,
			         c.id ASC
		`, sourceMonth, targetMonth, workspaceID)
	} else {
		rows, err = tx.Query(ctx, `
			WITH cat_realloc AS (
				SELECT c.id AS category_id,
				       COALESCE(SUM(CASE WHEN r.to_category_id = c.id THEN r.amount ELSE 0 END), 0) -
				       COALESCE(SUM(CASE WHEN r.from_category_id = c.id THEN r.amount ELSE 0 END), 0) AS net_transfer
				FROM categories c
				LEFT JOIN budget_reallocations r
				       ON r.workspace_id = $3
				      AND r.year_month = $1::date
				      AND r.is_rollover_sweep = FALSE
				      AND (r.to_category_id = c.id OR r.from_category_id = c.id)
				WHERE c.workspace_id = $3
				GROUP BY c.id
			),
			cat_spend AS (
				SELECT t.category_id,
				       COALESCE(SUM(CASE WHEN t.status = 'POSTED' THEN -t.amount ELSE 0 END), 0) AS spent_cleared,
				       COALESCE(SUM(CASE WHEN t.status = 'PENDING' THEN -t.amount ELSE 0 END), 0) AS spent_pending
				FROM transactions t
				INNER JOIN accounts a ON a.id = t.account_id
				WHERE t.workspace_id = $3
				  AND a.workspace_id = $3
				  AND t.category_id IS NOT NULL
				  AND t.is_transfer = FALSE
				  AND a.is_on_budget = TRUE
				  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) >= $1::date
				  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) < $2::date
				GROUP BY t.category_id
			)
			SELECT c.id,
			       c.workspace_id,
			       c.name,
			       c.group_name,
			       c.rollover_mode,
			       c.sweep_target_category_id,
			       c.held_in_account_id,
			       c.target_amount,
			       c.target_date,
			       c.target_cadence,
			       c.sort_order,
			       c.budget_alert_enabled,
			       c.budget_alert_threshold_pct,
			       COALESCE(mcb.original_planned, c.monthly_budget) AS original_planned,
			       COALESCE(mcb.carryover_balance, 0) AS carryover_balance,
			       COALESCE(cr.net_transfer, 0) AS net_transfer,
			       COALESCE(cs.spent_cleared, 0) AS spent_cleared,
			       COALESCE(cs.spent_pending, 0) AS spent_pending
			FROM categories c
			LEFT JOIN monthly_category_budgets mcb
			       ON mcb.workspace_id = $3
			      AND mcb.category_id = c.id
			      AND mcb.year_month = $1::date
			LEFT JOIN cat_realloc cr ON cr.category_id = c.id
			LEFT JOIN cat_spend cs ON cs.category_id = c.id
			WHERE c.workspace_id = $3
			ORDER BY c.sort_order ASC, c.group_name ASC, c.name ASC, c.id ASC
		`, sourceMonth, targetMonth, workspaceID)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load source month categories: %w", err)
	}
	defer rows.Close()

	states := make([]rolloverCategoryState, 0)
	for rows.Next() {
		var cat budget.Category
		var rolloverMode string
		var originalPlanned, carryoverBalance, netTransfer, spentCleared, spentPending decimal.Decimal
		if err := rows.Scan(
			&cat.ID,
			&cat.WorkspaceID,
			&cat.Name,
			&cat.GroupName,
			&rolloverMode,
			&cat.SweepTargetCategoryID,
			&cat.HeldInAccountID,
			&cat.TargetAmount,
			&cat.TargetDate,
			&cat.TargetCadence,
			&cat.SortOrder,
			&cat.BudgetAlertEnabled,
			&cat.BudgetAlertThresholdPct,
			&originalPlanned,
			&carryoverBalance,
			&netTransfer,
			&spentCleared,
			&spentPending,
		); err != nil {
			return nil, fmt.Errorf("failed to scan source month category state: %w", err)
		}
		cat.RolloverMode = budget.RolloverMode(rolloverMode)
		// Preserve frozen month M baseline when evaluating next month's default planned amount.
		cat.MonthlyBudget = originalPlanned.Round(2)

		effectiveTarget := originalPlanned.Add(netTransfer).Round(2)
		remaining := carryoverBalance.Add(effectiveTarget).Sub(spentCleared.Add(spentPending)).Round(2)

		states = append(states, rolloverCategoryState{
			Category:     cat,
			CategoryName: cat.Name,
			Remaining:    remaining,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating source month categories: %w", err)
	}
	return states, nil
}

func loadWorkspaceCategoryCCSpend(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	sourceMonth time.Time,
	targetMonth time.Time,
) (map[uuid.UUID][]budget.CCAccountSpend, error) {
	rows, err := tx.Query(ctx, `
		SELECT t.category_id, t.account_id, GREATEST(0, COALESCE(SUM(-t.amount), 0)) AS spent
		FROM transactions t
		INNER JOIN accounts a ON a.id = t.account_id
		WHERE t.workspace_id = $3
		  AND a.workspace_id = $3
		  AND t.category_id IS NOT NULL
		  AND t.is_transfer = FALSE
		  AND a.is_on_budget = TRUE
		  AND a.type = 'credit_card'
		  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) >= $1::date
		  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date)::date) < $2::date
		GROUP BY t.category_id, t.account_id
		ORDER BY t.category_id ASC, t.account_id ASC
	`, sourceMonth, targetMonth, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to load workspace credit card spend: %w", err)
	}
	defer rows.Close()

	byCategory := make(map[uuid.UUID][]budget.CCAccountSpend)
	for rows.Next() {
		var catID, acctID uuid.UUID
		var spent decimal.Decimal
		if err := rows.Scan(&catID, &acctID, &spent); err != nil {
			return nil, fmt.Errorf("failed to scan workspace credit card spend: %w", err)
		}
		amt := spent.Round(2)
		if !amt.GreaterThan(decimal.Zero) {
			continue
		}
		byCategory[catID] = append(byCategory[catID], budget.CCAccountSpend{
			AccountID: acctID,
			Amount:    amt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating workspace credit card spend: %w", err)
	}
	return byCategory, nil
}

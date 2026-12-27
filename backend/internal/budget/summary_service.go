package budget

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type CategoryBudgetView struct {
	ID                      uuid.UUID        `json:"id"`
	Name                    string           `json:"name"`
	GroupName               string           `json:"group_name"`
	RolloverMode            RolloverMode     `json:"rollover_mode"`
	SweepTargetCategoryID   *uuid.UUID       `json:"sweep_target_category_id"`
	HeldInAccountID         *uuid.UUID       `json:"held_in_account_id"`
	TargetAmount            *decimal.Decimal `json:"target_amount"`
	TargetDate              *time.Time       `json:"target_date"`
	TargetCadence           string           `json:"target_cadence"`
	SortOrder               int              `json:"sort_order"`
	IsEssential             bool             `json:"is_essential"`
	BudgetAlertEnabled      bool             `json:"budget_alert_enabled"`
	BudgetAlertThresholdPct int              `json:"budget_alert_threshold_pct"`
	OriginalPlanned         decimal.Decimal  `json:"original_planned"`
	CarryoverBalance        decimal.Decimal  `json:"carryover_balance"`
	NetTransfer             decimal.Decimal  `json:"net_transfer"`
	EffectiveTarget         decimal.Decimal  `json:"effective_target"`
	SpentCleared            decimal.Decimal  `json:"spent_cleared"`
	SpentPending            decimal.Decimal  `json:"spent_pending"`
	Remaining               decimal.Decimal  `json:"remaining"`
	LinkedRuleCount         int              `json:"linked_rule_count"`
	Pacing                  *PacingResult    `json:"pacing,omitempty"`
}

type MonthBudgetDetails struct {
	Summary               MonthSummary             `json:"summary"`
	Categories            []CategoryBudgetView     `json:"categories"`
	Incomes               []MonthlyPlannedIncome   `json:"incomes"`
	Reallocations         []BudgetReallocationView `json:"reallocations"`
	PendingInterlocks     []CCDebtInterlockView    `json:"pending_interlocks,omitempty"`
	IsInitialized         bool                     `json:"is_initialized"`
	IsClosed              bool                     `json:"is_closed"`
	CanReopen             bool                     `json:"can_reopen"`
	ClosedAt              *time.Time               `json:"closed_at,omitempty"`
	DeficitDeferredAt     *time.Time               `json:"deficit_deferred_at,omitempty"`
	DeficitDeferredAmount *decimal.Decimal         `json:"deficit_deferred_amount,omitempty"`
	DeficitPreview        *MonthDeficitPreview     `json:"deficit_preview,omitempty"`
	GroupMetadata         MonthGroupMetadata       `json:"group_metadata"`
	AvailableCopyMonths   []string                 `json:"available_copy_months,omitempty"`
	CloseablePriorMonth   *string                  `json:"closeable_prior_month,omitempty"`
}

type categoryMonthAmounts struct {
	CarryoverBalance decimal.Decimal
	EffectiveTarget  decimal.Decimal
	SpentCleared     decimal.Decimal
	SpentPending     decimal.Decimal
}

func aggregateMonthSummary(yearMonth time.Time, totalIncome decimal.Decimal, rolloverAdjustment decimal.Decimal, items []categoryMonthAmounts) *MonthSummary {
	return aggregateMonthSummaryWithDraws(yearMonth, totalIncome, rolloverAdjustment, decimal.Zero, items)
}

func aggregateMonthSummaryWithDraws(yearMonth time.Time, totalIncome decimal.Decimal, rolloverAdjustment decimal.Decimal, totalSavingsDraws decimal.Decimal, items []categoryMonthAmounts) *MonthSummary {
	totalAllocated := decimal.Zero
	totalCleared := decimal.Zero
	totalPending := decimal.Zero
	isUnbalanced := false

	for _, item := range items {
		totalAllocated = totalAllocated.Add(item.EffectiveTarget)
		totalCleared = totalCleared.Add(item.SpentCleared)
		totalPending = totalPending.Add(item.SpentPending)

		remaining := item.CarryoverBalance.Add(item.EffectiveTarget).Sub(item.SpentCleared.Add(item.SpentPending))
		if remaining.LessThan(decimal.Zero) {
			isUnbalanced = true
		}
	}

	readyToAssign := totalIncome.Add(rolloverAdjustment).Add(totalSavingsDraws).Sub(totalAllocated)

	return &MonthSummary{
		YearMonth:           NormalizeYearMonth(yearMonth),
		TotalIncomeExpected: totalIncome.Round(2),
		RolloverAdjustment:  rolloverAdjustment.Round(2),
		TotalSavingsDraws:   totalSavingsDraws.Round(2),
		TotalAllocated:      totalAllocated.Round(2),
		ReadyToAssign:       readyToAssign.Round(2),
		TotalSpentCleared:   totalCleared.Round(2),
		TotalSpentPending:   totalPending.Round(2),
		IsUnbalanced:        isUnbalanced,
	}
}

// ComputeMonthSummary computes the zero-based budget summary for a given month.
func ComputeMonthSummary(ctx context.Context, tx pgx.Tx, yearMonth time.Time) (*MonthSummary, error) {
	details, err := ComputeMonthDetails(ctx, tx, yearMonth)
	if err != nil {
		return nil, err
	}
	return &details.Summary, nil
}

func loadMonthCategoryViews(ctx context.Context, tx pgx.Tx, wsID uuid.UUID, ym time.Time) ([]CategoryBudgetView, error) {
	nextYM := ym.AddDate(0, 1, 0)
	rows, err := tx.Query(ctx, `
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
			  AND t.is_debt_credit_excluded = FALSE
			  AND a.is_on_budget = TRUE
			  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date::timestamp)::date) >= $1::date
			  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date::timestamp)::date) < $2::date
			GROUP BY t.category_id
		),
		cat_rules AS (
			SELECT category_id, COUNT(*)::int AS rule_count
			FROM categorization_rules
			WHERE workspace_id = $3 AND category_id IS NOT NULL
			GROUP BY category_id
		)
		SELECT c.id,
		       COALESCE(NULLIF(mcb.name, ''), c.name) AS name,
		       COALESCE(NULLIF(mcb.group_name, ''), c.group_name) AS group_name,
		       COALESCE(mcb.rollover_mode, c.rollover_mode) AS rollover_mode,
		       CASE WHEN mcb.name IS NOT NULL THEN mcb.sweep_target_category_id ELSE c.sweep_target_category_id END AS sweep_target_category_id,
		       CASE WHEN mcb.name IS NOT NULL THEN mcb.held_in_account_id ELSE c.held_in_account_id END AS held_in_account_id,
		       CASE WHEN mcb.name IS NOT NULL THEN mcb.target_amount ELSE c.target_amount END AS target_amount,
		       CASE WHEN mcb.name IS NOT NULL THEN mcb.target_date ELSE c.target_date END AS target_date,
		       COALESCE(mcb.target_cadence, c.target_cadence) AS target_cadence,
		       COALESCE(mcb.sort_order, c.sort_order) AS sort_order,
		       c.is_essential,
		       COALESCE(mcb.budget_alert_enabled, c.budget_alert_enabled) AS budget_alert_enabled,
		       COALESCE(mcb.budget_alert_threshold_pct, c.budget_alert_threshold_pct) AS budget_alert_threshold_pct,
		       mcb.original_planned,
		       COALESCE(mcb.carryover_balance, 0) AS carryover_balance,
		       COALESCE(cr.net_transfer, 0) AS net_transfer,
		       COALESCE(cs.spent_cleared, 0) AS spent_cleared,
		       COALESCE(cs.spent_pending, 0) AS spent_pending,
		       COALESCE(crl.rule_count, 0) AS linked_rule_count
		FROM monthly_category_budgets mcb
		INNER JOIN categories c
		        ON c.id = mcb.category_id
		       AND c.workspace_id = mcb.workspace_id
		LEFT JOIN cat_realloc cr ON cr.category_id = mcb.category_id
		LEFT JOIN cat_spend cs ON cs.category_id = mcb.category_id
		LEFT JOIN cat_rules crl ON crl.category_id = mcb.category_id
		WHERE mcb.workspace_id = $3
		  AND mcb.year_month = $1::date
		ORDER BY COALESCE(mcb.sort_order, c.sort_order) ASC,
		         COALESCE(NULLIF(mcb.group_name, ''), c.group_name) ASC,
		         COALESCE(NULLIF(mcb.name, ''), c.name) ASC
	`, ym, nextYM, wsID)
	if err != nil {
		return nil, fmt.Errorf("failed to compute month details: %w", err)
	}
	defer rows.Close()

	categories := make([]CategoryBudgetView, 0)
	for rows.Next() {
		var v CategoryBudgetView
		var rolloverMode string
		var netTransfer decimal.Decimal
		if err := rows.Scan(
			&v.ID, &v.Name, &v.GroupName, &rolloverMode,
			&v.SweepTargetCategoryID, &v.HeldInAccountID, &v.TargetAmount, &v.TargetDate,
			&v.TargetCadence, &v.SortOrder, &v.IsEssential,
			&v.BudgetAlertEnabled, &v.BudgetAlertThresholdPct,
			&v.OriginalPlanned, &v.CarryoverBalance, &netTransfer, &v.SpentCleared, &v.SpentPending,
			&v.LinkedRuleCount,
		); err != nil {
			return nil, fmt.Errorf("failed to scan category budget view: %w", err)
		}
		v.RolloverMode = RolloverMode(rolloverMode)
		v.CarryoverBalance = v.CarryoverBalance.Round(2)
		v.NetTransfer = netTransfer.Round(2)
		v.EffectiveTarget = v.OriginalPlanned.Add(netTransfer).Round(2)
		v.Remaining = v.CarryoverBalance.Add(v.EffectiveTarget).Sub(v.SpentCleared.Add(v.SpentPending)).Round(2)
		categories = append(categories, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating category budget views: %w", err)
	}
	return categories, nil
}

// projectFutureCarryover walks months from currentYM up to targetYM-1 and computes projected
// carryover balances for future months before the month-end rollover job has executed.
func projectFutureCarryover(ctx context.Context, tx pgx.Tx, wsID uuid.UUID, currentYM, targetYM time.Time) (map[uuid.UUID]decimal.Decimal, error) {
	projected := make(map[uuid.UUID]decimal.Decimal)
	m := currentYM
	for m.Before(targetYM) {
		nextM := m.AddDate(0, 1, 0)
		var rolloverRan bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM month_end_rollover_runs
				WHERE workspace_id = $1 AND target_month = $2::date
			)
		`, wsID, nextM).Scan(&rolloverRan); err != nil {
			return nil, fmt.Errorf("failed to check rollover run for %s: %w", nextM.Format("2006-01"), err)
		}

		views, err := loadMonthCategoryViews(ctx, tx, wsID, m)
		if err != nil {
			return nil, err
		}

		if rolloverRan {
			// Next month already has materialized carryover_balance in DB; clear carried projection.
			clearMap := make(map[uuid.UUID]decimal.Decimal)
			projected = clearMap
			m = nextM
			continue
		}

		inputs := make([]CategoryRolloverInput, len(views))
		for i, v := range views {
			carry := v.CarryoverBalance
			if carry.IsZero() {
				if p, ok := projected[v.ID]; ok {
					carry = p
				}
			}
			rem := carry.Add(v.EffectiveTarget).Sub(v.SpentCleared.Add(v.SpentPending)).Round(2)
			inputs[i] = CategoryRolloverInput{
				Category: Category{
					ID:                    v.ID,
					WorkspaceID:           wsID,
					Name:                  v.Name,
					GroupName:             v.GroupName,
					MonthlyBudget:         v.OriginalPlanned,
					RolloverMode:          v.RolloverMode,
					SweepTargetCategoryID: v.SweepTargetCategoryID,
					TargetAmount:          v.TargetAmount,
					TargetDate:            v.TargetDate,
					TargetCadence:         v.TargetCadence,
					SortOrder:             v.SortOrder,
				},
				Remaining: rem,
			}
		}

		plan := PlanWorkspaceRollover(inputs)
		nextProjected := make(map[uuid.UUID]decimal.Decimal, len(plan.Results))
		for _, res := range plan.Results {
			nextProjected[res.CategoryID] = res.CarryoverAmount
		}
		projected = nextProjected
		m = nextM
	}
	return projected, nil
}

// ComputeMonthDetails returns the full month summary, per-category breakdown, and planned incomes.
func ComputeMonthDetails(ctx context.Context, tx pgx.Tx, yearMonth time.Time) (*MonthBudgetDetails, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}
	ym := NormalizeYearMonth(yearMonth)

	// 1. Fetch planned incomes for the month
	incomeRepo := NewPlannedIncomeRepo()
	incomes, err := incomeRepo.ListByMonth(ctx, tx, ym)
	if err != nil {
		return nil, err
	}
	totalIncome := decimal.Zero
	for _, inc := range incomes {
		totalIncome = totalIncome.Add(inc.Amount)
	}

	// 1b. Fetch active rollover adjustments targeting this month
	var rolloverAdjustment decimal.Decimal
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(amount), 0)
		FROM monthly_rollover_adjustments
		WHERE workspace_id = $1
		  AND target_month = $2::date
		  AND is_active = TRUE
	`, wsID, ym).Scan(&rolloverAdjustment); err != nil {
		return nil, fmt.Errorf("failed to compute rollover adjustments: %w", err)
	}

	// 2. Fetch categories with their baseline, carryover, net reallocations, and net cleared/pending spend
	categories, err := loadMonthCategoryViews(ctx, tx, wsID, ym)
	if err != nil {
		return nil, err
	}

	currentYM := NormalizeYearMonth(time.Now().UTC())
	if ym.After(currentYM) && !ym.After(currentYM.AddDate(1, 0, 0)) {
		projected, projErr := projectFutureCarryover(ctx, tx, wsID, currentYM, ym)
		if projErr != nil {
			return nil, projErr
		}
		for i := range categories {
			if categories[i].CarryoverBalance.IsZero() {
				if p, ok := projected[categories[i].ID]; ok && !p.IsZero() {
					categories[i].CarryoverBalance = p.Round(2)
				}
			}
		}
	}

	summaryItems := make([]categoryMonthAmounts, 0, len(categories))
	for i := range categories {
		v := &categories[i]
		v.Remaining = v.CarryoverBalance.Add(v.EffectiveTarget).Sub(v.SpentCleared.Add(v.SpentPending)).Round(2)

		if v.TargetAmount != nil && v.TargetDate != nil {
			pacing := CalculateSinkingFundPace(PacingInput{
				TargetAmount:   *v.TargetAmount,
				CurrentBalance: v.Remaining,
				TargetDate:     *v.TargetDate,
				CurrentDate:    ym,
			})
			v.Pacing = &pacing
		}

		summaryItems = append(summaryItems, categoryMonthAmounts{
			CarryoverBalance: v.CarryoverBalance,
			EffectiveTarget:  v.EffectiveTarget,
			SpentCleared:     v.SpentCleared,
			SpentPending:     v.SpentPending,
		})
	}

	reallocRepo := NewReallocationRepo()
	reallocations, err := reallocRepo.ListByMonth(ctx, tx, ym)
	if err != nil {
		return nil, err
	}
	totalSavingsDraws := decimal.Zero
	for _, r := range reallocations {
		if r.SourceType == ReallocSourceSavingsDraw {
			totalSavingsDraws = totalSavingsDraws.Add(r.Amount)
		}
	}

	pendingStatus := CCInterlockPending
	pendingInterlocks, err := NewCCDebtInterlockService().ListInterlocks(ctx, tx, &ym, &pendingStatus)
	if err != nil {
		return nil, fmt.Errorf("failed to list pending credit card interlocks: %w", err)
	}

	summary := aggregateMonthSummaryWithDraws(ym, totalIncome, rolloverAdjustment, totalSavingsDraws, summaryItems)

	baseRepo := NewBaselineRepo()
	// One read replaces GetGroupMetadata plus the separate deficit-deferral probe:
	// both hit monthly_budget_metadata for the same (workspace, month) row.
	var orderRaw, colorsRaw, emptyRaw []byte
	var deficitDeferredAt *time.Time
	var deficitDeferredAmount *decimal.Decimal
	isInitialized := false
	metaErr := tx.QueryRow(ctx, `
		SELECT group_order, group_colors, empty_groups, deficit_deferred_at, deficit_deferred_amount
		FROM monthly_budget_metadata
		WHERE workspace_id = $1 AND year_month = $2::date
	`, wsID, ym).Scan(&orderRaw, &colorsRaw, &emptyRaw, &deficitDeferredAt, &deficitDeferredAmount)
	if metaErr != nil && !errors.Is(metaErr, pgx.ErrNoRows) {
		return nil, fmt.Errorf("failed to load month metadata: %w", metaErr)
	}
	groupMeta := defaultMonthGroupMetadata()
	if metaErr == nil {
		isInitialized = true
		if len(orderRaw) > 0 {
			_ = json.Unmarshal(orderRaw, &groupMeta.GroupOrder)
		}
		if len(colorsRaw) > 0 {
			_ = json.Unmarshal(colorsRaw, &groupMeta.GroupColors)
		}
		if len(emptyRaw) > 0 {
			_ = json.Unmarshal(emptyRaw, &groupMeta.EmptyGroups)
		}
		groupMeta = normalizeGroupMetadata(groupMeta)
	}
	if !isInitialized && len(categories) > 0 {
		isInitialized = true
	}
	if deficitDeferredAmount != nil {
		rounded := deficitDeferredAmount.Round(2)
		deficitDeferredAmount = &rounded
	}

	deficitPreview, err := computeMonthDeficitPreview(ctx, tx, wsID, ym, categories, summary.ReadyToAssign)
	if err != nil {
		return nil, err
	}

	isClosed, canReopen, closedAt, err := baseRepo.GetMonthCloseInfo(ctx, tx, ym)
	if err != nil {
		return nil, err
	}

	availMonths, err := baseRepo.ListInitializedMonths(ctx, tx)
	if err != nil {
		return nil, err
	}

	var closeablePrior *string
	var priorYM time.Time
	priorErr := tx.QueryRow(ctx, `
		SELECT m.year_month
		FROM monthly_budget_metadata m
		WHERE m.workspace_id = $1
		  AND m.year_month < $2::date
		  AND NOT EXISTS (
		      SELECT 1 FROM month_end_rollover_runs r
		      WHERE r.workspace_id = m.workspace_id AND r.source_month = m.year_month
		  )
		ORDER BY m.year_month DESC
		LIMIT 1
	`, wsID, ym).Scan(&priorYM)
	if priorErr == nil {
		s := priorYM.UTC().Format("2006-01")
		closeablePrior = &s
	}

	return &MonthBudgetDetails{
		Summary:               *summary,
		Categories:            categories,
		Incomes:               incomes,
		Reallocations:         reallocations,
		PendingInterlocks:     pendingInterlocks,
		IsInitialized:         isInitialized,
		IsClosed:              isClosed,
		CanReopen:             canReopen,
		ClosedAt:              closedAt,
		DeficitDeferredAt:     deficitDeferredAt,
		DeficitDeferredAmount: deficitDeferredAmount,
		DeficitPreview:        deficitPreview,
		GroupMetadata:         groupMeta,
		AvailableCopyMonths:   availMonths,
		CloseablePriorMonth:   closeablePrior,
	}, nil
}

func computeMonthDeficitPreview(
	ctx context.Context,
	tx pgx.Tx,
	wsID uuid.UUID,
	ym time.Time,
	categories []CategoryBudgetView,
	readyToAssign decimal.Decimal,
) (*MonthDeficitPreview, error) {
	totalAvailable := decimal.Zero
	if readyToAssign.GreaterThan(decimal.Zero) {
		totalAvailable = totalAvailable.Add(readyToAssign)
	}

	hasOverspent := false
	for _, c := range categories {
		if c.Remaining.GreaterThan(decimal.Zero) {
			totalAvailable = totalAvailable.Add(c.Remaining)
		} else if c.Remaining.LessThan(decimal.Zero) {
			hasOverspent = true
		}
	}
	if !hasOverspent {
		return nil, nil
	}

	nextYM := ym.AddDate(0, 1, 0)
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
		  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date::timestamp)::date) >= $1::date
		  AND COALESCE(t.budget_month, date_trunc('month', t.transaction_date::timestamp)::date) < $2::date
		GROUP BY t.category_id, t.account_id
		ORDER BY t.category_id ASC, t.account_id ASC
	`, ym, nextYM, wsID)
	if err != nil {
		return nil, fmt.Errorf("failed to load category credit card spend for preview: %w", err)
	}
	defer rows.Close()

	ccByCat := make(map[uuid.UUID][]CCAccountSpend)
	for rows.Next() {
		var catID, acctID uuid.UUID
		var spent decimal.Decimal
		if err := rows.Scan(&catID, &acctID, &spent); err != nil {
			return nil, fmt.Errorf("failed to scan category credit card spend: %w", err)
		}
		amt := spent.Round(2)
		if amt.GreaterThan(decimal.Zero) {
			ccByCat[catID] = append(ccByCat[catID], CCAccountSpend{
				AccountID: acctID,
				Amount:    amt,
			})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating category credit card spend: %w", err)
	}

	deficitInputs := make([]CategoryDeficitInput, 0)
	for _, c := range categories {
		if c.Remaining.LessThan(decimal.Zero) {
			deficitInputs = append(deficitInputs, CategoryDeficitInput{
				CategoryID:    c.ID,
				CategoryName:  c.Name,
				Remaining:     c.Remaining,
				CCSpendByCard: ccByCat[c.ID],
			})
		}
	}

	plan := EvaluateCCDebtInterlock(ym, deficitInputs)
	totalDeficit := plan.TotalCCDeficit.Add(plan.TotalCashDeficit).Round(2)
	totalAvailable = totalAvailable.Round(2)
	shortfall := totalDeficit.Sub(totalAvailable).Round(2)
	if shortfall.LessThan(decimal.Zero) {
		shortfall = decimal.Zero.Round(2)
	}

	return &MonthDeficitPreview{
		TotalDeficit:          totalDeficit,
		TotalCashDeficit:      plan.TotalCashDeficit.Round(2),
		TotalCCDeficit:        plan.TotalCCDeficit.Round(2),
		TotalAvailableToCover: totalAvailable,
		TrueShortfall:         shortfall,
		AccountInterlocks:     plan.AccountInterlocks,
		CategoryDetails:       plan.CategoryDetails,
	}, nil
}

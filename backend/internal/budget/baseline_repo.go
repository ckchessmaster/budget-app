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

type BaselineRepo interface {
	InitializeMonth(ctx context.Context, tx pgx.Tx, yearMonth time.Time) error
	InitializeFirstMonthIfEmpty(ctx context.Context, tx pgx.Tx, yearMonth time.Time) error
	EnsureMonthMetadata(ctx context.Context, tx pgx.Tx, yearMonth time.Time) error
	CopyMonthFrom(ctx context.Context, tx pgx.Tx, sourceMonth, targetMonth time.Time) error
	GetByMonth(ctx context.Context, tx pgx.Tx, yearMonth time.Time) ([]MonthlyCategoryBudget, error)
	GetByCategoryAndMonth(ctx context.Context, tx pgx.Tx, categoryID uuid.UUID, yearMonth time.Time) (*MonthlyCategoryBudget, error)
	UpsertMonthlyPlanned(ctx context.Context, tx pgx.Tx, categoryID uuid.UUID, yearMonth time.Time, originalPlanned decimal.Decimal) error
	IsMonthClosed(ctx context.Context, tx pgx.Tx, yearMonth time.Time) (bool, error)
	GetMonthCloseInfo(ctx context.Context, tx pgx.Tx, yearMonth time.Time) (isClosed bool, canReopen bool, closedAt *time.Time, err error)
	GetGroupMetadata(ctx context.Context, tx pgx.Tx, yearMonth time.Time) (MonthGroupMetadata, bool, error)
	UpdateGroupMetadata(ctx context.Context, tx pgx.Tx, yearMonth time.Time, meta MonthGroupMetadata) error
	ListInitializedMonths(ctx context.Context, tx pgx.Tx) ([]string, error)
	ReopenMonth(ctx context.Context, tx pgx.Tx, sourceMonth time.Time) error
}

type pgBaselineRepo struct{}

func NewBaselineRepo() BaselineRepo {
	return &pgBaselineRepo{}
}

func defaultMonthGroupMetadata() MonthGroupMetadata {
	return MonthGroupMetadata{
		GroupOrder:  []string{},
		GroupColors: map[string]int{},
		EmptyGroups: []string{},
	}
}

func normalizeGroupMetadata(meta MonthGroupMetadata) MonthGroupMetadata {
	if meta.GroupOrder == nil {
		meta.GroupOrder = []string{}
	}
	if meta.GroupColors == nil {
		meta.GroupColors = map[string]int{}
	}
	if meta.EmptyGroups == nil {
		meta.EmptyGroups = []string{}
	}
	return meta
}

// IsMonthClosed returns true if sourceMonth has been closed by a month-end rollover run.
func IsMonthClosedForWorkspace(ctx context.Context, tx pgx.Tx, wsID uuid.UUID, yearMonth time.Time) (bool, error) {
	ym := NormalizeYearMonth(yearMonth)
	var closed bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1
			FROM month_end_rollover_runs
			WHERE workspace_id = $1 AND source_month = $2::date
		)
	`, wsID, ym).Scan(&closed)
	if err != nil {
		return false, fmt.Errorf("failed to check month lock status: %w", err)
	}
	return closed, nil
}

func (r *pgBaselineRepo) IsMonthClosed(ctx context.Context, tx pgx.Tx, yearMonth time.Time) (bool, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return false, err
	}
	return IsMonthClosedForWorkspace(ctx, tx, wsID, yearMonth)
}

func (r *pgBaselineRepo) GetMonthCloseInfo(ctx context.Context, tx pgx.Tx, yearMonth time.Time) (bool, bool, *time.Time, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return false, false, nil, err
	}
	ym := NormalizeYearMonth(yearMonth)
	var executedAt time.Time
	var laterClosed bool
	// The later-closed probe rides along as an EXISTS subquery so close info costs
	// one round-trip instead of two.
	err = tx.QueryRow(ctx, `
		SELECT executed_at,
		       EXISTS(
			       SELECT 1
			       FROM month_end_rollover_runs
			       WHERE workspace_id = $1 AND source_month > $2::date
		       )
		FROM month_end_rollover_runs
		WHERE workspace_id = $1 AND source_month = $2::date
	`, wsID, ym).Scan(&executedAt, &laterClosed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil, nil
	}
	if err != nil {
		return false, false, nil, fmt.Errorf("failed to query month close info: %w", err)
	}
	return true, !laterClosed, &executedAt, nil
}

func (r *pgBaselineRepo) EnsureMonthMetadata(ctx context.Context, tx pgx.Tx, yearMonth time.Time) error {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	ym := NormalizeYearMonth(yearMonth)
	_, err = tx.Exec(ctx, `
		INSERT INTO monthly_budget_metadata (workspace_id, year_month)
		VALUES ($1, $2::date)
		ON CONFLICT (workspace_id, year_month) DO NOTHING
	`, wsID, ym)
	if err != nil {
		return fmt.Errorf("failed to ensure month metadata: %w", err)
	}
	return nil
}

func (r *pgBaselineRepo) InitializeMonth(ctx context.Context, tx pgx.Tx, yearMonth time.Time) error {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	ym := NormalizeYearMonth(yearMonth)

	var alreadyInitialized bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1
			FROM monthly_budget_metadata
			WHERE workspace_id = $1 AND year_month = $2::date
		)
	`, wsID, ym).Scan(&alreadyInitialized); err != nil {
		return fmt.Errorf("failed to check month metadata: %w", err)
	}
	if alreadyInitialized {
		return nil
	}

	var hasExistingMCB bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1
			FROM monthly_category_budgets
			WHERE workspace_id = $1 AND year_month = $2::date
		)
	`, wsID, ym).Scan(&hasExistingMCB); err != nil {
		return fmt.Errorf("failed to check month baselines: %w", err)
	}
	if hasExistingMCB {
		return r.EnsureMonthMetadata(ctx, tx, ym)
	}

	// Copy forward from the most recent prior initialized month.
	var prevYM time.Time
	err = tx.QueryRow(ctx, `
		SELECT year_month
		FROM monthly_budget_metadata
		WHERE workspace_id = $1 AND year_month < $2::date
		ORDER BY year_month DESC
		LIMIT 1
	`, wsID, ym).Scan(&prevYM)
	if err == nil {
		return r.copySnapshotTx(ctx, tx, wsID, prevYM, ym)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("failed to locate prior initialized month: %w", err)
	}

	// If any initialized month already exists in the workspace, ym is strictly before
	// the earliest budgeted month: leave it uninitialized/empty rather than cloning backward.
	var anyMonthInitialized bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM monthly_budget_metadata WHERE workspace_id = $1)
		    OR EXISTS(SELECT 1 FROM monthly_category_budgets WHERE workspace_id = $1)
	`, wsID).Scan(&anyMonthInitialized); err != nil {
		return fmt.Errorf("failed to check workspace initialized months: %w", err)
	}
	if anyMonthInitialized {
		return nil
	}

	// First initialized month in a workspace (or test fixture): materialize from categories.
	if err := r.EnsureMonthMetadata(ctx, tx, ym); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO monthly_category_budgets (
			workspace_id, category_id, year_month, original_planned, carryover_balance,
			name, group_name, rollover_mode, sweep_target_category_id, held_in_account_id,
			target_amount, target_date, target_cadence, sort_order,
			budget_alert_enabled, budget_alert_threshold_pct
		)
		SELECT c.workspace_id,
		       c.id,
		       $1::date,
		       c.monthly_budget,
		       0.00,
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
		       c.budget_alert_threshold_pct
		FROM categories c
		WHERE c.workspace_id = $2
		ON CONFLICT (workspace_id, category_id, year_month) DO NOTHING
	`, ym, wsID)
	if err != nil {
		return fmt.Errorf("failed to initialize first month baselines: %w", err)
	}
	return nil
}

// InitializeFirstMonthIfEmpty materializes the first month in a workspace from
// categories only when no month has been initialized yet. Subsequent months stay
// uninitialized until explicitly copied, edited, or rolled over.
func (r *pgBaselineRepo) InitializeFirstMonthIfEmpty(ctx context.Context, tx pgx.Tx, yearMonth time.Time) error {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	ym := NormalizeYearMonth(yearMonth)

	// One existence probe replaces the old check + unconditional
	// INSERT ... ON CONFLICT DO NOTHING: an initialized month with its metadata row
	// is the steady state for GET /api/v1/budget reads, and writing nothing keeps
	// read traffic off the row locks.
	var hasMCB, hasMeta bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1
			FROM monthly_category_budgets
			WHERE workspace_id = $1 AND year_month = $2::date
		),
		EXISTS(
			SELECT 1
			FROM monthly_budget_metadata
			WHERE workspace_id = $1 AND year_month = $2::date
		)
	`, wsID, ym).Scan(&hasMCB, &hasMeta); err != nil {
		return fmt.Errorf("failed to check month baselines: %w", err)
	}
	if hasMCB && hasMeta {
		return nil
	}
	if hasMCB {
		return r.EnsureMonthMetadata(ctx, tx, ym)
	}

	var anyMonthInitialized bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM monthly_budget_metadata WHERE workspace_id = $1)
		    OR EXISTS(SELECT 1 FROM monthly_category_budgets WHERE workspace_id = $1)
	`, wsID).Scan(&anyMonthInitialized); err != nil {
		return fmt.Errorf("failed to check workspace initialized months: %w", err)
	}
	if anyMonthInitialized {
		return nil
	}

	if err := r.EnsureMonthMetadata(ctx, tx, ym); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO monthly_category_budgets (
			workspace_id, category_id, year_month, original_planned, carryover_balance,
			name, group_name, rollover_mode, sweep_target_category_id, held_in_account_id,
			target_amount, target_date, target_cadence, sort_order,
			budget_alert_enabled, budget_alert_threshold_pct
		)
		SELECT c.workspace_id,
		       c.id,
		       $1::date,
		       c.monthly_budget,
		       0.00,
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
		       c.budget_alert_threshold_pct
		FROM categories c
		WHERE c.workspace_id = $2
		ON CONFLICT (workspace_id, category_id, year_month) DO NOTHING
	`, ym, wsID)
	if err != nil {
		return fmt.Errorf("failed to initialize first month baselines: %w", err)
	}
	return nil
}

func (r *pgBaselineRepo) copySnapshotTx(ctx context.Context, tx pgx.Tx, wsID uuid.UUID, sourceYM, targetYM time.Time) error {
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
		ON CONFLICT (workspace_id, year_month) DO UPDATE
		SET group_order = EXCLUDED.group_order,
		    group_colors = EXCLUDED.group_colors,
		    empty_groups = EXCLUDED.empty_groups,
		    updated_at = NOW()
	`, wsID, sourceYM, targetYM); err != nil {
		return fmt.Errorf("failed to copy month group metadata: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO monthly_category_budgets (
			workspace_id, category_id, year_month, original_planned, carryover_balance,
			name, group_name, rollover_mode, sweep_target_category_id, held_in_account_id,
			target_amount, target_date, target_cadence, sort_order,
			budget_alert_enabled, budget_alert_threshold_pct
		)
		SELECT mcb.workspace_id,
		       mcb.category_id,
		       $3::date,
		       mcb.original_planned,
		       0.00,
		       COALESCE(NULLIF(mcb.name, ''), c.name),
		       COALESCE(NULLIF(mcb.group_name, ''), c.group_name),
		       COALESCE(mcb.rollover_mode, c.rollover_mode),
		       CASE WHEN mcb.name IS NOT NULL THEN mcb.sweep_target_category_id ELSE c.sweep_target_category_id END,
		       CASE WHEN mcb.name IS NOT NULL THEN mcb.held_in_account_id ELSE c.held_in_account_id END,
		       CASE WHEN mcb.name IS NOT NULL THEN mcb.target_amount ELSE c.target_amount END,
		       CASE WHEN mcb.name IS NOT NULL THEN mcb.target_date ELSE c.target_date END,
		       COALESCE(mcb.target_cadence, c.target_cadence),
		       COALESCE(mcb.sort_order, c.sort_order),
		       COALESCE(mcb.budget_alert_enabled, c.budget_alert_enabled),
		       COALESCE(mcb.budget_alert_threshold_pct, c.budget_alert_threshold_pct)
		FROM monthly_category_budgets mcb
		INNER JOIN categories c ON c.id = mcb.category_id AND c.workspace_id = mcb.workspace_id
		WHERE mcb.workspace_id = $1 AND mcb.year_month = $2::date
		ON CONFLICT (workspace_id, category_id, year_month) DO NOTHING
	`, wsID, sourceYM, targetYM); err != nil {
		return fmt.Errorf("failed to copy month category snapshots: %w", err)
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
	`, wsID, sourceYM, targetYM); err != nil {
		return fmt.Errorf("failed to copy month planned incomes: %w", err)
	}
	return nil
}

func (r *pgBaselineRepo) CopyMonthFrom(ctx context.Context, tx pgx.Tx, sourceMonth, targetMonth time.Time) error {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	srcYM := NormalizeYearMonth(sourceMonth)
	tgtYM := NormalizeYearMonth(targetMonth)

	closed, err := IsMonthClosedForWorkspace(ctx, tx, wsID, tgtYM)
	if err != nil {
		return err
	}
	if closed {
		return ErrMonthClosed
	}

	var hasSource bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM monthly_budget_metadata WHERE workspace_id = $1 AND year_month = $2::date)
		    OR EXISTS(SELECT 1 FROM monthly_category_budgets WHERE workspace_id = $1 AND year_month = $2::date)
		    OR EXISTS(SELECT 1 FROM monthly_planned_incomes WHERE workspace_id = $1 AND year_month = $2::date)
	`, wsID, srcYM).Scan(&hasSource); err != nil {
		return fmt.Errorf("failed to check copy source month: %w", err)
	}
	if !hasSource {
		return ErrCopySourceNotFound
	}

	return r.copySnapshotTx(ctx, tx, wsID, srcYM, tgtYM)
}

func (r *pgBaselineRepo) GetByMonth(ctx context.Context, tx pgx.Tx, yearMonth time.Time) ([]MonthlyCategoryBudget, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}
	ym := NormalizeYearMonth(yearMonth)
	rows, err := tx.Query(ctx, `
		SELECT id, workspace_id, category_id, year_month, original_planned, carryover_balance
		FROM monthly_category_budgets
		WHERE workspace_id = $1 AND year_month = $2::date
		ORDER BY category_id ASC
	`, wsID, ym)
	if err != nil {
		return nil, fmt.Errorf("failed to get monthly baselines: %w", err)
	}
	defer rows.Close()

	var result []MonthlyCategoryBudget
	for rows.Next() {
		var b MonthlyCategoryBudget
		if err := rows.Scan(&b.ID, &b.WorkspaceID, &b.CategoryID, &b.YearMonth, &b.OriginalPlanned, &b.CarryoverBalance); err != nil {
			return nil, fmt.Errorf("failed to scan monthly baseline: %w", err)
		}
		result = append(result, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating monthly baselines: %w", err)
	}
	return result, nil
}

func (r *pgBaselineRepo) GetByCategoryAndMonth(ctx context.Context, tx pgx.Tx, categoryID uuid.UUID, yearMonth time.Time) (*MonthlyCategoryBudget, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}
	ym := NormalizeYearMonth(yearMonth)
	var b MonthlyCategoryBudget
	err = tx.QueryRow(ctx, `
		SELECT id, workspace_id, category_id, year_month, original_planned, carryover_balance
		FROM monthly_category_budgets
		WHERE workspace_id = $1 AND category_id = $2 AND year_month = $3::date
	`, wsID, categoryID, ym).Scan(&b.ID, &b.WorkspaceID, &b.CategoryID, &b.YearMonth, &b.OriginalPlanned, &b.CarryoverBalance)
	if err != nil {
		if err == pgx.ErrNoRows {
			var catWSID uuid.UUID
			var defBudget decimal.Decimal
			err2 := tx.QueryRow(ctx, `SELECT workspace_id, monthly_budget FROM categories WHERE id = $1 AND workspace_id = $2`, categoryID, wsID).Scan(&catWSID, &defBudget)
			if err2 != nil {
				if err2 == pgx.ErrNoRows {
					return nil, ErrNotFound
				}
				return nil, fmt.Errorf("failed to get category fallback budget: %w", err2)
			}
			return &MonthlyCategoryBudget{
				WorkspaceID:      catWSID,
				CategoryID:       categoryID,
				YearMonth:        ym,
				OriginalPlanned:  defBudget,
				CarryoverBalance: decimal.Zero,
			}, nil
		}
		return nil, fmt.Errorf("failed to get monthly baseline: %w", err)
	}
	return &b, nil
}

func (r *pgBaselineRepo) UpsertMonthlyPlanned(ctx context.Context, tx pgx.Tx, categoryID uuid.UUID, yearMonth time.Time, originalPlanned decimal.Decimal) error {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	ym := NormalizeYearMonth(yearMonth)

	closed, err := IsMonthClosedForWorkspace(ctx, tx, wsID, ym)
	if err != nil {
		return err
	}
	if closed {
		return ErrMonthClosed
	}

	tag, err := tx.Exec(ctx, `
		UPDATE monthly_category_budgets
		SET original_planned = $4
		WHERE workspace_id = $1 AND category_id = $2 AND year_month = $3::date
	`, wsID, categoryID, ym, originalPlanned.Round(2))
	if err != nil {
		return fmt.Errorf("failed to update monthly planned budget: %w", err)
	}
	if tag.RowsAffected() > 0 {
		return nil
	}

	var monthInitialized bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM monthly_budget_metadata WHERE workspace_id = $1 AND year_month = $2::date)
	`, wsID, ym).Scan(&monthInitialized); err != nil {
		return fmt.Errorf("failed to check month metadata: %w", err)
	}
	if monthInitialized {
		return ErrNotFound
	}

	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM categories WHERE id = $1 AND workspace_id = $2)`, categoryID, wsID).Scan(&exists); err != nil {
		return fmt.Errorf("failed to resolve category workspace: %w", err)
	}
	if !exists {
		return ErrNotFound
	}

	if err := r.EnsureMonthMetadata(ctx, tx, ym); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO monthly_category_budgets (
			workspace_id, category_id, year_month, original_planned, carryover_balance,
			name, group_name, rollover_mode, sweep_target_category_id, held_in_account_id,
			target_amount, target_date, target_cadence, sort_order,
			budget_alert_enabled, budget_alert_threshold_pct
		)
		SELECT c.workspace_id, c.id, $3::date, $4, 0.00,
		       c.name, c.group_name, c.rollover_mode, c.sweep_target_category_id, c.held_in_account_id,
		       c.target_amount, c.target_date, c.target_cadence, c.sort_order,
		       c.budget_alert_enabled, c.budget_alert_threshold_pct
		FROM categories c
		WHERE c.id = $2 AND c.workspace_id = $1
		ON CONFLICT (workspace_id, category_id, year_month)
		DO UPDATE SET original_planned = EXCLUDED.original_planned
	`, wsID, categoryID, ym, originalPlanned.Round(2))
	if err != nil {
		return fmt.Errorf("failed to upsert monthly planned budget: %w", err)
	}
	return nil
}

func (r *pgBaselineRepo) GetGroupMetadata(ctx context.Context, tx pgx.Tx, yearMonth time.Time) (MonthGroupMetadata, bool, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return defaultMonthGroupMetadata(), false, err
	}
	ym := NormalizeYearMonth(yearMonth)
	var orderRaw, colorsRaw, emptyRaw []byte
	err = tx.QueryRow(ctx, `
		SELECT group_order, group_colors, empty_groups
		FROM monthly_budget_metadata
		WHERE workspace_id = $1 AND year_month = $2::date
	`, wsID, ym).Scan(&orderRaw, &colorsRaw, &emptyRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return defaultMonthGroupMetadata(), false, nil
	}
	if err != nil {
		return defaultMonthGroupMetadata(), false, fmt.Errorf("failed to load month group metadata: %w", err)
	}
	meta := defaultMonthGroupMetadata()
	if len(orderRaw) > 0 {
		_ = json.Unmarshal(orderRaw, &meta.GroupOrder)
	}
	if len(colorsRaw) > 0 {
		_ = json.Unmarshal(colorsRaw, &meta.GroupColors)
	}
	if len(emptyRaw) > 0 {
		_ = json.Unmarshal(emptyRaw, &meta.EmptyGroups)
	}
	return normalizeGroupMetadata(meta), true, nil
}

func (r *pgBaselineRepo) UpdateGroupMetadata(ctx context.Context, tx pgx.Tx, yearMonth time.Time, meta MonthGroupMetadata) error {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	ym := NormalizeYearMonth(yearMonth)
	closed, err := IsMonthClosedForWorkspace(ctx, tx, wsID, ym)
	if err != nil {
		return err
	}
	if closed {
		return ErrMonthClosed
	}
	norm := normalizeGroupMetadata(meta)
	orderJSON, err := json.Marshal(norm.GroupOrder)
	if err != nil {
		return err
	}
	colorsJSON, err := json.Marshal(norm.GroupColors)
	if err != nil {
		return err
	}
	emptyJSON, err := json.Marshal(norm.EmptyGroups)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO monthly_budget_metadata (workspace_id, year_month, group_order, group_colors, empty_groups)
		VALUES ($1, $2::date, $3::jsonb, $4::jsonb, $5::jsonb)
		ON CONFLICT (workspace_id, year_month) DO UPDATE
		SET group_order = EXCLUDED.group_order,
		    group_colors = EXCLUDED.group_colors,
		    empty_groups = EXCLUDED.empty_groups,
		    updated_at = NOW()
	`, wsID, ym, orderJSON, colorsJSON, emptyJSON)
	if err != nil {
		return fmt.Errorf("failed to update month group metadata: %w", err)
	}
	return nil
}

func (r *pgBaselineRepo) ListInitializedMonths(ctx context.Context, tx pgx.Tx) ([]string, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `
		SELECT year_month
		FROM monthly_budget_metadata
		WHERE workspace_id = $1
		ORDER BY year_month DESC
	`, wsID)
	if err != nil {
		return nil, fmt.Errorf("failed to list initialized months: %w", err)
	}
	defer rows.Close()

	months := make([]string, 0)
	for rows.Next() {
		var ym time.Time
		if err := rows.Scan(&ym); err != nil {
			return nil, fmt.Errorf("failed to scan initialized month: %w", err)
		}
		months = append(months, ym.UTC().Format("2006-01"))
	}
	return months, rows.Err()
}

func (r *pgBaselineRepo) ReopenMonth(ctx context.Context, tx pgx.Tx, sourceMonth time.Time) error {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return err
	}
	srcYM := NormalizeYearMonth(sourceMonth)
	tgtYM := srcYM.AddDate(0, 1, 0)

	var priorRaw []byte
	err = tx.QueryRow(ctx, `
		SELECT prior_target_carryovers
		FROM month_end_rollover_runs
		WHERE workspace_id = $1 AND source_month = $2::date
		FOR UPDATE
	`, wsID, srcYM).Scan(&priorRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrMonthAlreadyOpen
	}
	if err != nil {
		return fmt.Errorf("failed to lock rollover run for reopen: %w", err)
	}

	var laterClosed bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1
			FROM month_end_rollover_runs
			WHERE workspace_id = $1 AND source_month > $2::date
		)
	`, wsID, srcYM).Scan(&laterClosed); err != nil {
		return fmt.Errorf("failed to check later closed months: %w", err)
	}
	if laterClosed {
		return ErrLaterMonthClosed
	}

	// Revert any CONVERT_TO_DEBT baseline additions created by this rollover run's interlocks.
	ilRows, err := tx.Query(ctx, `
		SELECT account_id, deficit_amount
		FROM credit_card_debt_interlocks
		WHERE workspace_id = $1 AND source_month = $2::date AND status = 'RESOLVED_CONVERT_TO_DEBT' AND account_id IS NOT NULL
	`, wsID, srcYM)
	if err != nil {
		return fmt.Errorf("failed to query resolved debt interlocks: %w", err)
	}
	type debtRevert struct {
		acctID uuid.UUID
		amount decimal.Decimal
	}
	var reverts []debtRevert
	for ilRows.Next() {
		var rev debtRevert
		if err := ilRows.Scan(&rev.acctID, &rev.amount); err != nil {
			ilRows.Close()
			return fmt.Errorf("failed to scan resolved debt interlock: %w", err)
		}
		reverts = append(reverts, rev)
	}
	ilRows.Close()
	if err := ilRows.Err(); err != nil {
		return err
	}
	for _, rev := range reverts {
		if _, err := tx.Exec(ctx, `
			UPDATE accounts
			SET initial_debt_baseline = GREATEST(0, COALESCE(initial_debt_baseline, 0) - $3),
			    updated_at = NOW()
			WHERE id = $1 AND workspace_id = $2
		`, rev.acctID, wsID, rev.amount); err != nil {
			return fmt.Errorf("failed to revert debt baseline for account %s: %w", rev.acctID, err)
		}
	}

	if _, err := tx.Exec(ctx, `
		DELETE FROM monthly_rollover_adjustments
		WHERE workspace_id = $1 AND source_month = $2::date
	`, wsID, srcYM); err != nil {
		return fmt.Errorf("failed to delete rollover adjustments: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		DELETE FROM credit_card_debt_interlocks
		WHERE workspace_id = $1 AND source_month = $2::date
	`, wsID, srcYM); err != nil {
		return fmt.Errorf("failed to delete rollover interlocks: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		DELETE FROM budget_reallocations
		WHERE workspace_id = $1 AND year_month = $2::date AND is_rollover_sweep = TRUE
	`, wsID, srcYM); err != nil {
		return fmt.Errorf("failed to delete rollover sweep audits: %w", err)
	}

	priorCarryovers := make(map[string]string)
	if len(priorRaw) > 0 {
		_ = json.Unmarshal(priorRaw, &priorCarryovers)
	}
	// Reset carryover balances in target month, restoring any pre-rollover manual starting balances.
	if _, err := tx.Exec(ctx, `
		UPDATE monthly_category_budgets
		SET carryover_balance = 0.00
		WHERE workspace_id = $1 AND year_month = $2::date
	`, wsID, tgtYM); err != nil {
		return fmt.Errorf("failed to reset target month carryover balances: %w", err)
	}
	for catIDStr, balStr := range priorCarryovers {
		catID, parseErr := uuid.Parse(catIDStr)
		bal, decErr := decimal.NewFromString(balStr)
		if parseErr != nil || decErr != nil {
			continue
		}
		if _, err := tx.Exec(ctx, `
			UPDATE monthly_category_budgets
			SET carryover_balance = $4
			WHERE workspace_id = $1 AND category_id = $2 AND year_month = $3::date
		`, wsID, catID, tgtYM, bal.Round(2)); err != nil {
			return fmt.Errorf("failed to restore prior carryover for %s: %w", catIDStr, err)
		}
	}

	if _, err := tx.Exec(ctx, `
		DELETE FROM month_end_rollover_runs
		WHERE workspace_id = $1 AND source_month = $2::date
	`, wsID, srcYM); err != nil {
		return fmt.Errorf("failed to delete rollover run record: %w", err)
	}
	return nil
}

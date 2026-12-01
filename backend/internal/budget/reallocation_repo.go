package budget

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type ReallocationRepo interface {
	Create(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID, req ReallocationRequest) error
	CreateLeg(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID, yearMonth time.Time, toCategoryID uuid.UUID, reason string, batchID *uuid.UUID, leg ReallocationLeg) (uuid.UUID, error)
	ListByMonth(ctx context.Context, tx pgx.Tx, yearMonth time.Time) ([]BudgetReallocationView, error)
	DeleteByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (time.Time, error)
	DeleteByBatchID(ctx context.Context, tx pgx.Tx, batchID uuid.UUID) (time.Time, int64, error)
	GetNetTransferForCategory(ctx context.Context, tx pgx.Tx, categoryID uuid.UUID, yearMonth time.Time) (decimal.Decimal, error)
}

type pgReallocationRepo struct{}

func NewReallocationRepo() ReallocationRepo {
	return &pgReallocationRepo{}
}

func (r *pgReallocationRepo) Create(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID, req ReallocationRequest) error {
	sourceType := req.SourceType
	if sourceType == "" {
		sourceType = ReallocSourceCategory
	}
	var fromPtr *uuid.UUID
	if req.FromCategoryID != uuid.Nil {
		idCopy := req.FromCategoryID
		fromPtr = &idCopy
	}
	_, err := r.CreateLeg(ctx, tx, workspaceID, req.YearMonth, req.ToCategoryID, req.Reason, req.BatchID, ReallocationLeg{
		SourceType:     sourceType,
		FromCategoryID: fromPtr,
		Amount:         req.Amount,
	})
	return err
}

func (r *pgReallocationRepo) CreateLeg(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	yearMonth time.Time,
	toCategoryID uuid.UUID,
	reason string,
	batchID *uuid.UUID,
	leg ReallocationLeg,
) (uuid.UUID, error) {
	ym := NormalizeYearMonth(yearMonth)
	if workspaceID == uuid.Nil {
		wsID, err := resolveWorkspaceID(ctx, tx)
		if err != nil {
			return uuid.Nil, err
		}
		workspaceID = wsID
	}

	sourceType := leg.SourceType
	if sourceType == "" {
		sourceType = ReallocSourceCategory
	}

	var id uuid.UUID
	err := tx.QueryRow(ctx, `
		INSERT INTO budget_reallocations (
			workspace_id, year_month, source_type, from_category_id, to_category_id, amount, reason, batch_id
		)
		VALUES ($1, $2::date, $3, $4, $5, $6, $7, $8)
		RETURNING id
	`, workspaceID, ym, string(sourceType), leg.FromCategoryID, toCategoryID, leg.Amount.Round(2), reason, batchID).Scan(&id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("failed to create budget reallocation: %w", err)
	}
	return id, nil
}

func (r *pgReallocationRepo) ListByMonth(ctx context.Context, tx pgx.Tx, yearMonth time.Time) ([]BudgetReallocationView, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return nil, err
	}
	ym := NormalizeYearMonth(yearMonth)

	rows, err := tx.Query(ctx, `
		SELECT r.id,
		       r.batch_id,
		       r.year_month,
		       r.source_type,
		       r.from_category_id,
		       COALESCE(NULLIF(fmcb.name, ''), fc.name, '') AS from_category_name,
		       r.to_category_id,
		       COALESCE(NULLIF(tmcb.name, ''), tc.name, '') AS to_category_name,
		       r.amount,
		       COALESCE(r.reason, '') AS reason,
		       r.created_at
		FROM budget_reallocations r
		LEFT JOIN categories fc
		       ON fc.id = r.from_category_id AND fc.workspace_id = r.workspace_id
		LEFT JOIN monthly_category_budgets fmcb
		       ON fmcb.category_id = r.from_category_id
		      AND fmcb.workspace_id = r.workspace_id
		      AND fmcb.year_month = r.year_month
		INNER JOIN categories tc
		        ON tc.id = r.to_category_id AND tc.workspace_id = r.workspace_id
		LEFT JOIN monthly_category_budgets tmcb
		       ON tmcb.category_id = r.to_category_id
		      AND tmcb.workspace_id = r.workspace_id
		      AND tmcb.year_month = r.year_month
		WHERE r.workspace_id = $1
		  AND r.year_month = $2::date
		  AND r.is_rollover_sweep = FALSE
		ORDER BY r.created_at DESC, r.id DESC
	`, wsID, ym)
	if err != nil {
		return nil, fmt.Errorf("failed to list budget reallocations: %w", err)
	}
	defer rows.Close()

	out := make([]BudgetReallocationView, 0)
	for rows.Next() {
		var item BudgetReallocationView
		var sourceType string
		if err := rows.Scan(
			&item.ID,
			&item.BatchID,
			&item.YearMonth,
			&sourceType,
			&item.FromCategoryID,
			&item.FromCategoryName,
			&item.ToCategoryID,
			&item.ToCategoryName,
			&item.Amount,
			&item.Reason,
			&item.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("failed to scan budget reallocation: %w", err)
		}
		item.SourceType = ReallocationSourceType(sourceType)
		item.Amount = item.Amount.Round(2)
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating budget reallocations: %w", err)
	}
	return out, nil
}

func (r *pgReallocationRepo) DeleteByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (time.Time, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return time.Time{}, err
	}

	var ym time.Time
	var isSweep bool
	err = tx.QueryRow(ctx, `
		SELECT year_month, is_rollover_sweep
		FROM budget_reallocations
		WHERE id = $1 AND workspace_id = $2
		FOR UPDATE
	`, id, wsID).Scan(&ym, &isSweep)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return time.Time{}, ErrNotFound
		}
		return time.Time{}, fmt.Errorf("failed to inspect reallocation: %w", err)
	}
	if isSweep {
		return time.Time{}, ErrRolloverSweepImmutable
	}

	closed, err := IsMonthClosedForWorkspace(ctx, tx, wsID, ym)
	if err != nil {
		return time.Time{}, err
	}
	if closed {
		return time.Time{}, ErrMonthClosed
	}

	if _, err := tx.Exec(ctx, `
		DELETE FROM budget_reallocations
		WHERE id = $1 AND workspace_id = $2
	`, id, wsID); err != nil {
		return time.Time{}, fmt.Errorf("failed to delete reallocation: %w", err)
	}
	return NormalizeYearMonth(ym), nil
}

func (r *pgReallocationRepo) DeleteByBatchID(ctx context.Context, tx pgx.Tx, batchID uuid.UUID) (time.Time, int64, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return time.Time{}, 0, err
	}

	rows, err := tx.Query(ctx, `
		SELECT year_month, is_rollover_sweep
		FROM budget_reallocations
		WHERE batch_id = $1 AND workspace_id = $2
		FOR UPDATE
	`, batchID, wsID)
	if err != nil {
		return time.Time{}, 0, fmt.Errorf("failed to inspect reallocation batch: %w", err)
	}
	defer rows.Close()

	var months []time.Time
	for rows.Next() {
		var ym time.Time
		var isSweep bool
		if err := rows.Scan(&ym, &isSweep); err != nil {
			return time.Time{}, 0, fmt.Errorf("failed to scan reallocation batch row: %w", err)
		}
		if isSweep {
			return time.Time{}, 0, ErrRolloverSweepImmutable
		}
		months = append(months, NormalizeYearMonth(ym))
	}
	if err := rows.Err(); err != nil {
		return time.Time{}, 0, fmt.Errorf("error iterating reallocation batch: %w", err)
	}
	if len(months) == 0 {
		return time.Time{}, 0, ErrNotFound
	}

	for _, ym := range months {
		closed, err := IsMonthClosedForWorkspace(ctx, tx, wsID, ym)
		if err != nil {
			return time.Time{}, 0, err
		}
		if closed {
			return time.Time{}, 0, ErrMonthClosed
		}
	}

	tag, err := tx.Exec(ctx, `
		DELETE FROM budget_reallocations
		WHERE batch_id = $1 AND workspace_id = $2
	`, batchID, wsID)
	if err != nil {
		return time.Time{}, 0, fmt.Errorf("failed to delete reallocation batch: %w", err)
	}
	return months[0], tag.RowsAffected(), nil
}

func (r *pgReallocationRepo) GetNetTransferForCategory(ctx context.Context, tx pgx.Tx, categoryID uuid.UUID, yearMonth time.Time) (decimal.Decimal, error) {
	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return decimal.Zero, err
	}
	ym := NormalizeYearMonth(yearMonth)
	var netTransfer decimal.Decimal
	err = tx.QueryRow(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN to_category_id = $2 THEN amount ELSE 0 END), 0) -
			COALESCE(SUM(CASE WHEN from_category_id = $2 THEN amount ELSE 0 END), 0)
		FROM budget_reallocations
		WHERE workspace_id = $1
		  AND year_month = $3::date
		  AND is_rollover_sweep = FALSE
		  AND (to_category_id = $2 OR from_category_id = $2)
	`, wsID, categoryID, ym).Scan(&netTransfer)
	if err != nil {
		return decimal.Zero, fmt.Errorf("failed to compute net reallocation: %w", err)
	}
	return netTransfer, nil
}

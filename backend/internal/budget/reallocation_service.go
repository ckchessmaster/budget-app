package budget

import (
	"context"
	"fmt"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type ReallocationService interface {
	TransferFunds(ctx context.Context, tx pgx.Tx, req ReallocationRequest) error
	TransferBatch(ctx context.Context, tx pgx.Tx, req ReallocationBatchRequest) (uuid.UUID, []BudgetReallocationView, error)
	UndoReallocation(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	UndoReallocationBatch(ctx context.Context, tx pgx.Tx, batchID uuid.UUID) error
	GetEffectiveTarget(ctx context.Context, tx pgx.Tx, categoryID uuid.UUID, yearMonth time.Time) (decimal.Decimal, error)
}

type reallocationService struct {
	catRepo      CategoryRepo
	baselineRepo BaselineRepo
	reallocRepo  ReallocationRepo
}

func NewReallocationService(catRepo CategoryRepo, baselineRepo BaselineRepo, reallocRepo ReallocationRepo) ReallocationService {
	return &reallocationService{
		catRepo:      catRepo,
		baselineRepo: baselineRepo,
		reallocRepo:  reallocRepo,
	}
}

func normalizeAndValidateBatch(req ReallocationBatchRequest) (ReallocationBatchRequest, error) {
	if len(req.Legs) == 0 {
		return req, ErrEmptyTransferBatch
	}
	if req.ToCategoryID == uuid.Nil {
		return req, fmt.Errorf("to_category_id is required")
	}

	out := ReallocationBatchRequest{
		YearMonth:    NormalizeYearMonth(req.YearMonth),
		ToCategoryID: req.ToCategoryID,
		Reason:       req.Reason,
		Legs:         make([]ReallocationLeg, len(req.Legs)),
	}

	for i, leg := range req.Legs {
		amt := leg.Amount.Round(2)
		if !amt.GreaterThan(decimal.Zero) {
			return req, ErrInvalidAmount
		}
		srcType := leg.SourceType
		if srcType == "" {
			if leg.FromCategoryID != nil && *leg.FromCategoryID != uuid.Nil {
				srcType = ReallocSourceCategory
			} else {
				return req, ErrInvalidSourceType
			}
		}

		switch srcType {
		case ReallocSourceCategory:
			if leg.FromCategoryID == nil || *leg.FromCategoryID == uuid.Nil {
				return req, fmt.Errorf("from_category_id is required for CATEGORY source")
			}
			if *leg.FromCategoryID == req.ToCategoryID {
				return req, ErrSameCategoryTransfer
			}
			idCopy := *leg.FromCategoryID
			out.Legs[i] = ReallocationLeg{
				SourceType:     srcType,
				FromCategoryID: &idCopy,
				Amount:         amt,
			}
		case ReallocSourceLeftToBudget, ReallocSourceSavingsDraw:
			if leg.FromCategoryID != nil && *leg.FromCategoryID != uuid.Nil {
				return req, fmt.Errorf("from_category_id must be empty for %s source", srcType)
			}
			out.Legs[i] = ReallocationLeg{
				SourceType:     srcType,
				FromCategoryID: nil,
				Amount:         amt,
			}
		default:
			return req, ErrInvalidSourceType
		}
	}

	return out, nil
}

func (s *reallocationService) TransferFunds(ctx context.Context, tx pgx.Tx, req ReallocationRequest) error {
	srcType := req.SourceType
	if srcType == "" {
		srcType = ReallocSourceCategory
	}
	var fromPtr *uuid.UUID
	if req.FromCategoryID != uuid.Nil {
		idCopy := req.FromCategoryID
		fromPtr = &idCopy
	}
	_, _, err := s.TransferBatch(ctx, tx, ReallocationBatchRequest{
		YearMonth:    req.YearMonth,
		ToCategoryID: req.ToCategoryID,
		Reason:       req.Reason,
		Legs: []ReallocationLeg{
			{
				SourceType:     srcType,
				FromCategoryID: fromPtr,
				Amount:         req.Amount,
			},
		},
	})
	return err
}

func (s *reallocationService) TransferBatch(ctx context.Context, tx pgx.Tx, req ReallocationBatchRequest) (uuid.UUID, []BudgetReallocationView, error) {
	normReq, err := normalizeAndValidateBatch(req)
	if err != nil {
		return uuid.Nil, nil, err
	}

	wsID, err := db.ActiveWorkspaceID(ctx, tx)
	if err != nil {
		return uuid.Nil, nil, err
	}

	// Serialize concurrent cover/move writes in this workspace so donor caps cannot race.
	var lockedWS uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM workspaces WHERE id = $1 FOR UPDATE`, wsID).Scan(&lockedWS); err != nil {
		return uuid.Nil, nil, fmt.Errorf("failed to lock workspace for reallocation: %w", err)
	}

	if closed, err := IsMonthClosedForWorkspace(ctx, tx, wsID, normReq.YearMonth); err != nil {
		return uuid.Nil, nil, err
	} else if closed {
		return uuid.Nil, nil, ErrMonthClosed
	}

	if err := s.baselineRepo.InitializeMonth(ctx, tx, normReq.YearMonth); err != nil {
		return uuid.Nil, nil, err
	}

	details, err := ComputeMonthDetails(ctx, tx, normReq.YearMonth)
	if err != nil {
		return uuid.Nil, nil, err
	}

	catByID := make(map[uuid.UUID]CategoryBudgetView, len(details.Categories))
	for _, c := range details.Categories {
		catByID[c.ID] = c
	}
	if _, ok := catByID[normReq.ToCategoryID]; !ok {
		return uuid.Nil, nil, ErrCategoryNotInMonth
	}

	categoryTotals := make(map[uuid.UUID]decimal.Decimal)
	ltbTotal := decimal.Zero
	savingsTotal := decimal.Zero

	for _, leg := range normReq.Legs {
		switch leg.SourceType {
		case ReallocSourceCategory:
			donorID := *leg.FromCategoryID
			categoryTotals[donorID] = categoryTotals[donorID].Add(leg.Amount).Round(2)
		case ReallocSourceLeftToBudget:
			ltbTotal = ltbTotal.Add(leg.Amount).Round(2)
		case ReallocSourceSavingsDraw:
			savingsTotal = savingsTotal.Add(leg.Amount).Round(2)
		}
	}

	for donorID, requested := range categoryTotals {
		donor, ok := catByID[donorID]
		if !ok {
			return uuid.Nil, nil, ErrCategoryNotInMonth
		}
		avail := donor.Remaining.Round(2)
		if avail.LessThan(decimal.Zero) {
			avail = decimal.Zero.Round(2)
		}
		if requested.GreaterThan(avail) {
			return uuid.Nil, nil, fmt.Errorf("%w: %s has $%s available", ErrInsufficientDonorFunds, donor.Name, avail.StringFixed(2))
		}
	}

	if ltbTotal.GreaterThan(decimal.Zero) {
		availLTB := details.Summary.ReadyToAssign.Round(2)
		if availLTB.LessThan(decimal.Zero) {
			availLTB = decimal.Zero.Round(2)
		}
		if ltbTotal.GreaterThan(availLTB) {
			return uuid.Nil, nil, fmt.Errorf("%w: $%s available", ErrInsufficientLeftToBudget, availLTB.StringFixed(2))
		}
	}

	if savingsTotal.GreaterThan(decimal.Zero) {
		solv, err := account.ComputeSolvencyReport(ctx, tx)
		if err != nil {
			return uuid.Nil, nil, fmt.Errorf("failed to compute solvency report: %w", err)
		}
		availCash := solv.UnreservedCash.Round(2)
		if availCash.LessThan(decimal.Zero) {
			availCash = decimal.Zero.Round(2)
		}
		if savingsTotal.GreaterThan(availCash) {
			return uuid.Nil, nil, fmt.Errorf("%w: $%s unreserved cash available", ErrInsufficientUnreservedCash, availCash.StringFixed(2))
		}
	}

	batchID := uuid.New()
	for _, leg := range normReq.Legs {
		if _, err := s.reallocRepo.CreateLeg(
			ctx,
			tx,
			wsID,
			normReq.YearMonth,
			normReq.ToCategoryID,
			normReq.Reason,
			&batchID,
			leg,
		); err != nil {
			return uuid.Nil, nil, err
		}
	}

	afterDetails, err := ComputeMonthDetails(ctx, tx, normReq.YearMonth)
	if err != nil {
		return uuid.Nil, nil, err
	}
	if !afterDetails.Summary.IsUnbalanced {
		if _, err := tx.Exec(ctx, `
			UPDATE monthly_budget_metadata
			SET deficit_deferred_at = NULL,
			    deficit_deferred_amount = NULL,
			    updated_at = NOW()
			WHERE workspace_id = $1 AND year_month = $2::date
		`, wsID, normReq.YearMonth); err != nil {
			return uuid.Nil, nil, fmt.Errorf("failed to clear resolved deficit deferral: %w", err)
		}
	}

	created := make([]BudgetReallocationView, 0, len(normReq.Legs))
	for _, item := range afterDetails.Reallocations {
		if item.BatchID != nil && *item.BatchID == batchID {
			created = append(created, item)
		}
	}

	return batchID, created, nil
}

func (s *reallocationService) UndoReallocation(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := s.reallocRepo.DeleteByID(ctx, tx, id)
	return err
}

func (s *reallocationService) UndoReallocationBatch(ctx context.Context, tx pgx.Tx, batchID uuid.UUID) error {
	_, _, err := s.reallocRepo.DeleteByBatchID(ctx, tx, batchID)
	return err
}

func (s *reallocationService) GetEffectiveTarget(ctx context.Context, tx pgx.Tx, categoryID uuid.UUID, yearMonth time.Time) (decimal.Decimal, error) {
	ym := NormalizeYearMonth(yearMonth)
	baseline, err := s.baselineRepo.GetByCategoryAndMonth(ctx, tx, categoryID, ym)
	if err != nil {
		return decimal.Zero, err
	}
	netTransfer, err := s.reallocRepo.GetNetTransferForCategory(ctx, tx, categoryID, ym)
	if err != nil {
		return decimal.Zero, err
	}
	return baseline.OriginalPlanned.Add(netTransfer), nil
}

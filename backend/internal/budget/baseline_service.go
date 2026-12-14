package budget

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type BaselineService interface {
	InitializeMonth(ctx context.Context, tx pgx.Tx, yearMonth time.Time) error
	InitializeFirstMonthIfEmpty(ctx context.Context, tx pgx.Tx, yearMonth time.Time) error
	EnsureMonthMetadata(ctx context.Context, tx pgx.Tx, yearMonth time.Time) error
	GetMonthlyBaselines(ctx context.Context, tx pgx.Tx, yearMonth time.Time) ([]MonthlyCategoryBudget, error)
	SetMonthlyPlanned(ctx context.Context, tx pgx.Tx, categoryID uuid.UUID, yearMonth time.Time, amount decimal.Decimal) error
	CopyMonthFrom(ctx context.Context, tx pgx.Tx, sourceMonth, targetMonth time.Time) error
	GetGroupMetadata(ctx context.Context, tx pgx.Tx, yearMonth time.Time) (MonthGroupMetadata, bool, error)
	UpdateGroupMetadata(ctx context.Context, tx pgx.Tx, yearMonth time.Time, meta MonthGroupMetadata) error
	ReopenMonth(ctx context.Context, tx pgx.Tx, sourceMonth time.Time) error
}

type baselineService struct {
	repo BaselineRepo
}

func NewBaselineService(repo BaselineRepo) BaselineService {
	return &baselineService{repo: repo}
}

func (s *baselineService) InitializeMonth(ctx context.Context, tx pgx.Tx, yearMonth time.Time) error {
	return s.repo.InitializeMonth(ctx, tx, NormalizeYearMonth(yearMonth))
}

func (s *baselineService) InitializeFirstMonthIfEmpty(ctx context.Context, tx pgx.Tx, yearMonth time.Time) error {
	return s.repo.InitializeFirstMonthIfEmpty(ctx, tx, NormalizeYearMonth(yearMonth))
}

func (s *baselineService) EnsureMonthMetadata(ctx context.Context, tx pgx.Tx, yearMonth time.Time) error {
	return s.repo.EnsureMonthMetadata(ctx, tx, NormalizeYearMonth(yearMonth))
}

func (s *baselineService) GetMonthlyBaselines(ctx context.Context, tx pgx.Tx, yearMonth time.Time) ([]MonthlyCategoryBudget, error) {
	return s.repo.GetByMonth(ctx, tx, NormalizeYearMonth(yearMonth))
}

func (s *baselineService) SetMonthlyPlanned(ctx context.Context, tx pgx.Tx, categoryID uuid.UUID, yearMonth time.Time, amount decimal.Decimal) error {
	if amount.LessThan(decimal.Zero) {
		return ErrInvalidAmount
	}
	return s.repo.UpsertMonthlyPlanned(ctx, tx, categoryID, NormalizeYearMonth(yearMonth), amount.Round(2))
}

func (s *baselineService) CopyMonthFrom(ctx context.Context, tx pgx.Tx, sourceMonth, targetMonth time.Time) error {
	return s.repo.CopyMonthFrom(ctx, tx, NormalizeYearMonth(sourceMonth), NormalizeYearMonth(targetMonth))
}

func (s *baselineService) GetGroupMetadata(ctx context.Context, tx pgx.Tx, yearMonth time.Time) (MonthGroupMetadata, bool, error) {
	return s.repo.GetGroupMetadata(ctx, tx, NormalizeYearMonth(yearMonth))
}

func (s *baselineService) UpdateGroupMetadata(ctx context.Context, tx pgx.Tx, yearMonth time.Time, meta MonthGroupMetadata) error {
	return s.repo.UpdateGroupMetadata(ctx, tx, NormalizeYearMonth(yearMonth), meta)
}

func (s *baselineService) ReopenMonth(ctx context.Context, tx pgx.Tx, sourceMonth time.Time) error {
	return s.repo.ReopenMonth(ctx, tx, NormalizeYearMonth(sourceMonth))
}

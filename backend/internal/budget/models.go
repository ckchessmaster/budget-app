package budget

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

var (
	ErrNotFound                   = errors.New("resource not found")
	ErrCyclicSweep                = errors.New("sweep_target_category_id cannot reference the category itself")
	ErrInvalidAmount              = errors.New("amount must be greater than zero")
	ErrNegativeAmount             = errors.New("amount must be zero or greater")
	ErrSameCategoryTransfer       = errors.New("from_category_id and to_category_id cannot be identical")
	ErrInterlockAlreadyResolved   = errors.New("credit card debt interlock is already resolved")
	ErrInvalidInterlockAction     = errors.New("action must be KEEP_DEDUCTION or CONVERT_TO_DEBT")
	ErrInterlockAccountMissing    = errors.New("cannot convert to debt baseline without an associated credit card account")
	ErrInterlockNotCreditCard     = errors.New("associated account is not a credit card")
	ErrInvalidInterlockStatus     = errors.New("status must be one of PENDING, RESOLVED_KEEP_DEDUCTION, RESOLVED_CONVERT_TO_DEBT")
	ErrInvalidHeldAccount         = errors.New("held_in_account_id must reference a checking, savings, or cash account in this workspace")
	ErrMonthClosed                = errors.New("month is closed and locked")
	ErrLaterMonthClosed           = errors.New("cannot reopen month while a later month is closed")
	ErrMonthAlreadyOpen           = errors.New("month is not closed")
	ErrMonthAlreadyClosed         = errors.New("month is already closed")
	ErrCopySourceNotFound         = errors.New("source month has no budget to copy")
	ErrInsufficientDonorFunds     = errors.New("amount exceeds donor category available balance")
	ErrInsufficientLeftToBudget   = errors.New("amount exceeds available left to budget")
	ErrInsufficientUnreservedCash = errors.New("amount exceeds available unreserved cash")
	ErrInvalidSourceType          = errors.New("source_type must be CATEGORY, LEFT_TO_BUDGET, or SAVINGS_DRAW")
	ErrRolloverSweepImmutable     = errors.New("month-end rollover sweeps cannot be undone directly; reopen the month instead")
	ErrCategoryNotInMonth         = errors.New("category is not present in the target month")
	ErrEmptyTransferBatch         = errors.New("at least one transfer leg is required")
)

type MonthGroupMetadata struct {
	GroupOrder  []string       `json:"group_order"`
	GroupColors map[string]int `json:"group_colors"`
	EmptyGroups []string       `json:"empty_groups"`
}

type RolloverMode string

const (
	RolloverSweep   RolloverMode = "SWEEP"
	RolloverBalance RolloverMode = "ROLLOVER_BALANCE"
	RolloverTarget  RolloverMode = "TARGET_CAP"
)

type Category struct {
	ID                      uuid.UUID        `json:"id"`
	WorkspaceID             uuid.UUID        `json:"workspace_id"`
	Name                    string           `json:"name"`
	GroupName               string           `json:"group_name"`
	MonthlyBudget           decimal.Decimal  `json:"monthly_budget"`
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
}

type MonthlyCategoryBudget struct {
	ID               uuid.UUID       `json:"id"`
	WorkspaceID      uuid.UUID       `json:"workspace_id"`
	CategoryID       uuid.UUID       `json:"category_id"`
	YearMonth        time.Time       `json:"year_month"`
	OriginalPlanned  decimal.Decimal `json:"original_planned"`
	CarryoverBalance decimal.Decimal `json:"carryover_balance"`
}

type MonthlyPlannedIncome struct {
	ID          uuid.UUID       `json:"id"`
	WorkspaceID uuid.UUID       `json:"workspace_id"`
	YearMonth   time.Time       `json:"year_month"`
	Name        string          `json:"name"`
	Amount      decimal.Decimal `json:"amount"`
	CreatedAt   time.Time       `json:"created_at"`
}

type ReallocationSourceType string

const (
	ReallocSourceCategory     ReallocationSourceType = "CATEGORY"
	ReallocSourceLeftToBudget ReallocationSourceType = "LEFT_TO_BUDGET"
	ReallocSourceSavingsDraw  ReallocationSourceType = "SAVINGS_DRAW"
)

type ReallocationRequest struct {
	YearMonth      time.Time              `json:"year_month"`
	SourceType     ReallocationSourceType `json:"source_type,omitempty"`
	FromCategoryID uuid.UUID              `json:"from_category_id"`
	ToCategoryID   uuid.UUID              `json:"to_category_id"`
	Amount         decimal.Decimal        `json:"amount"`
	Reason         string                 `json:"reason"`
	BatchID        *uuid.UUID             `json:"batch_id,omitempty"`
}

type ReallocationLeg struct {
	SourceType     ReallocationSourceType `json:"source_type"`
	FromCategoryID *uuid.UUID             `json:"from_category_id,omitempty"`
	Amount         decimal.Decimal        `json:"amount"`
}

type ReallocationBatchRequest struct {
	YearMonth    time.Time         `json:"year_month"`
	ToCategoryID uuid.UUID         `json:"to_category_id"`
	Reason       string            `json:"reason"`
	Legs         []ReallocationLeg `json:"legs"`
}

type BudgetReallocationView struct {
	ID               uuid.UUID              `json:"id"`
	BatchID          *uuid.UUID             `json:"batch_id,omitempty"`
	YearMonth        time.Time              `json:"year_month"`
	SourceType       ReallocationSourceType `json:"source_type"`
	FromCategoryID   *uuid.UUID             `json:"from_category_id,omitempty"`
	FromCategoryName string                 `json:"from_category_name,omitempty"`
	ToCategoryID     uuid.UUID              `json:"to_category_id"`
	ToCategoryName   string                 `json:"to_category_name"`
	Amount           decimal.Decimal        `json:"amount"`
	Reason           string                 `json:"reason"`
	CreatedAt        time.Time              `json:"created_at"`
}

type MonthDeficitPreview struct {
	TotalDeficit          decimal.Decimal           `json:"total_deficit"`
	TotalCashDeficit      decimal.Decimal           `json:"total_cash_deficit"`
	TotalCCDeficit        decimal.Decimal           `json:"total_cc_deficit"`
	TotalAvailableToCover decimal.Decimal           `json:"total_available_to_cover"`
	TrueShortfall         decimal.Decimal           `json:"true_shortfall"`
	AccountInterlocks     []CCAccountInterlock      `json:"account_interlocks,omitempty"`
	CategoryDetails       []CategoryCCDeficitDetail `json:"category_details,omitempty"`
}

type MonthSummary struct {
	YearMonth           time.Time       `json:"year_month"`
	TotalIncomeExpected decimal.Decimal `json:"total_income_expected"`
	RolloverAdjustment  decimal.Decimal `json:"rollover_adjustment"`
	TotalSavingsDraws   decimal.Decimal `json:"total_savings_draws"`
	TotalAllocated      decimal.Decimal `json:"total_allocated"`
	ReadyToAssign       decimal.Decimal `json:"ready_to_assign"`
	TotalSpentCleared   decimal.Decimal `json:"total_spent_cleared"`
	TotalSpentPending   decimal.Decimal `json:"total_spent_pending"`
	IsUnbalanced        bool            `json:"is_unbalanced"`
}

type RolloverAdjustmentType string

const (
	RolloverAdjSweepToPool RolloverAdjustmentType = "SWEEP_TO_POOL"
	RolloverAdjCashDeficit RolloverAdjustmentType = "CASH_DEFICIT_DEDUCTION"
	RolloverAdjCCDeficit   RolloverAdjustmentType = "CC_DEFICIT_DEDUCTION"
)

type CCInterlockStatus string

const (
	CCInterlockPending       CCInterlockStatus = "PENDING"
	CCInterlockKeepDeduction CCInterlockStatus = "RESOLVED_KEEP_DEDUCTION"
	CCInterlockConvertToDebt CCInterlockStatus = "RESOLVED_CONVERT_TO_DEBT"
)

type MonthlyRolloverAdjustment struct {
	ID             uuid.UUID              `json:"id"`
	WorkspaceID    uuid.UUID              `json:"workspace_id"`
	SourceMonth    time.Time              `json:"source_month"`
	TargetMonth    time.Time              `json:"target_month"`
	CategoryID     *uuid.UUID             `json:"category_id"`
	InterlockID    *uuid.UUID             `json:"interlock_id"`
	AdjustmentType RolloverAdjustmentType `json:"adjustment_type"`
	Amount         decimal.Decimal        `json:"amount"`
	IsActive       bool                   `json:"is_active"`
	Reason         string                 `json:"reason"`
	CreatedAt      time.Time              `json:"created_at"`
}

type CreditCardDebtInterlock struct {
	ID            uuid.UUID         `json:"id"`
	WorkspaceID   uuid.UUID         `json:"workspace_id"`
	AccountID     *uuid.UUID        `json:"account_id"`
	SourceMonth   time.Time         `json:"source_month"`
	TargetMonth   time.Time         `json:"target_month"`
	DeficitAmount decimal.Decimal   `json:"deficit_amount"`
	Status        CCInterlockStatus `json:"status"`
	ResolvedAt    *time.Time        `json:"resolved_at"`
	CreatedAt     time.Time         `json:"created_at"`
}

type MonthEndRolloverRun struct {
	ID                     uuid.UUID       `json:"id"`
	WorkspaceID            uuid.UUID       `json:"workspace_id"`
	SourceMonth            time.Time       `json:"source_month"`
	TargetMonth            time.Time       `json:"target_month"`
	TotalRolledOver        decimal.Decimal `json:"total_rolled_over"`
	TotalSweptToCategories decimal.Decimal `json:"total_swept_to_categories"`
	TotalSweptToPool       decimal.Decimal `json:"total_swept_to_pool"`
	TotalCashDeficit       decimal.Decimal `json:"total_cash_deficit"`
	TotalCCDeficit         decimal.Decimal `json:"total_cc_deficit"`
	ExecutedAt             time.Time       `json:"executed_at"`
}

// NormalizeYearMonth normalizes any timestamp to midnight UTC on the 1st of its month.
func NormalizeYearMonth(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
}

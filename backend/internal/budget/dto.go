package budget

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type CreateCategoryRequest struct {
	Name                    string           `json:"name"`
	GroupName               string           `json:"group_name"`
	MonthlyBudget           decimal.Decimal  `json:"monthly_budget"`
	RolloverMode            string           `json:"rollover_mode"`
	SweepTargetCategoryID   *uuid.UUID       `json:"sweep_target_category_id"`
	HeldInAccountID         *uuid.UUID       `json:"held_in_account_id"`
	TargetAmount            *decimal.Decimal `json:"target_amount"`
	TargetDate              *string          `json:"target_date"`
	TargetCadence           string           `json:"target_cadence"`
	SortOrder               int              `json:"sort_order"`
	IsEssential             *bool            `json:"is_essential,omitempty"`
	StartingBalance         *decimal.Decimal `json:"starting_balance,omitempty"`
	YearMonth               *string          `json:"year_month,omitempty"`
	BudgetAlertEnabled      *bool            `json:"budget_alert_enabled,omitempty"`
	BudgetAlertThresholdPct *int             `json:"budget_alert_threshold_pct,omitempty"`
}

func validateCategoryFields(name, groupName string, monthlyBudget decimal.Decimal, rolloverMode, targetCadence string, alertThresholdPct *int) error {
	name = strings.TrimSpace(name)
	if len(name) < 1 || len(name) > 100 {
		return fmt.Errorf("name must be between 1 and 100 characters")
	}
	groupName = strings.TrimSpace(groupName)
	if len(groupName) < 1 || len(groupName) > 100 {
		return fmt.Errorf("group_name must be between 1 and 100 characters")
	}
	if monthlyBudget.LessThan(decimal.Zero) {
		return fmt.Errorf("monthly_budget must be >= 0")
	}
	switch RolloverMode(rolloverMode) {
	case RolloverSweep, RolloverBalance, RolloverTarget:
	default:
		return fmt.Errorf("rollover_mode must be one of SWEEP, ROLLOVER_BALANCE, TARGET_CAP")
	}
	switch targetCadence {
	case "", "NONE", "MONTHLY", "ANNUAL", "TARGET_DATE":
	default:
		return fmt.Errorf("target_cadence must be one of NONE, MONTHLY, ANNUAL, TARGET_DATE")
	}
	if alertThresholdPct != nil && (*alertThresholdPct < 1 || *alertThresholdPct > 200) {
		return fmt.Errorf("budget_alert_threshold_pct must be between 1 and 200")
	}
	return nil
}

func (r *CreateCategoryRequest) Validate() error {
	if r.TargetCadence == "" {
		r.TargetCadence = "NONE"
	}
	return validateCategoryFields(r.Name, r.GroupName, r.MonthlyBudget, r.RolloverMode, r.TargetCadence, r.BudgetAlertThresholdPct)
}

type UpdateCategoryRequest struct {
	Name                    string           `json:"name"`
	GroupName               string           `json:"group_name"`
	MonthlyBudget           decimal.Decimal  `json:"monthly_budget"`
	RolloverMode            string           `json:"rollover_mode"`
	SweepTargetCategoryID   *uuid.UUID       `json:"sweep_target_category_id"`
	HeldInAccountID         *uuid.UUID       `json:"held_in_account_id"`
	TargetAmount            *decimal.Decimal `json:"target_amount"`
	TargetDate              *string          `json:"target_date"`
	TargetCadence           string           `json:"target_cadence"`
	SortOrder               int              `json:"sort_order"`
	IsEssential             *bool            `json:"is_essential,omitempty"`
	StartingBalance         *decimal.Decimal `json:"starting_balance,omitempty"`
	YearMonth               *string          `json:"year_month,omitempty"`
	BudgetAlertEnabled      *bool            `json:"budget_alert_enabled,omitempty"`
	BudgetAlertThresholdPct *int             `json:"budget_alert_threshold_pct,omitempty"`
}

func (r *UpdateCategoryRequest) Validate() error {
	if r.TargetCadence == "" {
		r.TargetCadence = "NONE"
	}
	return validateCategoryFields(r.Name, r.GroupName, r.MonthlyBudget, r.RolloverMode, r.TargetCadence, r.BudgetAlertThresholdPct)
}

func resolveBudgetAlertConfig(enabled *bool, thresholdPct *int) (bool, int) {
	isEnabled := true
	if enabled != nil {
		isEnabled = *enabled
	}
	threshold := 80
	if thresholdPct != nil {
		threshold = *thresholdPct
	}
	return isEnabled, threshold
}

type ReallocateLegDTO struct {
	SourceType     string          `json:"source_type,omitempty"`
	FromCategoryID *uuid.UUID      `json:"from_category_id,omitempty"`
	Amount         decimal.Decimal `json:"amount"`
}

type ReallocateFundsDTO struct {
	YearMonth      string             `json:"year_month"`
	SourceType     string             `json:"source_type,omitempty"`
	FromCategoryID *uuid.UUID         `json:"from_category_id,omitempty"`
	ToCategoryID   uuid.UUID          `json:"to_category_id"`
	Amount         decimal.Decimal    `json:"amount,omitempty"`
	Reason         string             `json:"reason"`
	Transfers      []ReallocateLegDTO `json:"transfers,omitempty"`
}

func (r *ReallocateFundsDTO) ToBatchRequest(ym time.Time) (ReallocationBatchRequest, error) {
	if r.ToCategoryID == uuid.Nil {
		return ReallocationBatchRequest{}, fmt.Errorf("to_category_id is required")
	}

	rawLegs := r.Transfers
	if len(rawLegs) == 0 {
		rawLegs = []ReallocateLegDTO{
			{
				SourceType:     r.SourceType,
				FromCategoryID: r.FromCategoryID,
				Amount:         r.Amount,
			},
		}
	}

	legs := make([]ReallocationLeg, 0, len(rawLegs))
	for _, item := range rawLegs {
		if !item.Amount.GreaterThan(decimal.Zero) {
			return ReallocationBatchRequest{}, ErrInvalidAmount
		}
		srcType := ReallocationSourceType(strings.ToUpper(strings.TrimSpace(item.SourceType)))
		if srcType == "" {
			if item.FromCategoryID != nil && *item.FromCategoryID != uuid.Nil {
				srcType = ReallocSourceCategory
			} else {
				return ReallocationBatchRequest{}, ErrInvalidSourceType
			}
		}
		switch srcType {
		case ReallocSourceCategory:
			if item.FromCategoryID == nil || *item.FromCategoryID == uuid.Nil {
				return ReallocationBatchRequest{}, fmt.Errorf("from_category_id is required")
			}
		case ReallocSourceLeftToBudget, ReallocSourceSavingsDraw:
			if item.FromCategoryID != nil && *item.FromCategoryID != uuid.Nil {
				return ReallocationBatchRequest{}, fmt.Errorf("from_category_id must be omitted for %s source", srcType)
			}
		default:
			return ReallocationBatchRequest{}, ErrInvalidSourceType
		}
		legs = append(legs, ReallocationLeg{
			SourceType:     srcType,
			FromCategoryID: item.FromCategoryID,
			Amount:         item.Amount.Round(2),
		})
	}

	return ReallocationBatchRequest{
		YearMonth:    ym,
		ToCategoryID: r.ToCategoryID,
		Reason:       strings.TrimSpace(r.Reason),
		Legs:         legs,
	}, nil
}

func (r *ReallocateFundsDTO) Validate() error {
	if strings.TrimSpace(r.YearMonth) == "" {
		return fmt.Errorf("year_month is required")
	}
	_, err := r.ToBatchRequest(time.Time{})
	return err
}

type DeficitDeferralDTO struct {
	YearMonth string `json:"year_month"`
	Deferred  bool   `json:"deferred"`
}

func (r *DeficitDeferralDTO) Validate() error {
	if strings.TrimSpace(r.YearMonth) == "" {
		return fmt.Errorf("year_month is required")
	}
	return nil
}

type UpdateMonthlyPlannedDTO struct {
	YearMonth       string          `json:"year_month"`
	OriginalPlanned decimal.Decimal `json:"original_planned"`
}

func (r *UpdateMonthlyPlannedDTO) Validate() error {
	if strings.TrimSpace(r.YearMonth) == "" {
		return fmt.Errorf("year_month is required")
	}
	if r.OriginalPlanned.LessThan(decimal.Zero) {
		return fmt.Errorf("original_planned must be >= 0")
	}
	return nil
}

type MonthActionDTO struct {
	YearMonth    string `json:"year_month"`
	SkipRollover bool   `json:"skip_rollover,omitempty"`
}

func (r *MonthActionDTO) Validate() error {
	if strings.TrimSpace(r.YearMonth) == "" {
		return fmt.Errorf("year_month is required")
	}
	return nil
}

type CopyMonthDTO struct {
	SourceMonth string `json:"source_month"`
	TargetMonth string `json:"target_month"`
}

func (r *CopyMonthDTO) Validate() error {
	if strings.TrimSpace(r.SourceMonth) == "" {
		return fmt.Errorf("source_month is required")
	}
	if strings.TrimSpace(r.TargetMonth) == "" {
		return fmt.Errorf("target_month is required")
	}
	return nil
}

type UpdateGroupMetadataDTO struct {
	YearMonth   string         `json:"year_month"`
	GroupOrder  []string       `json:"group_order"`
	GroupColors map[string]int `json:"group_colors"`
	EmptyGroups []string       `json:"empty_groups"`
}

func (r *UpdateGroupMetadataDTO) Validate() error {
	if strings.TrimSpace(r.YearMonth) == "" {
		return fmt.Errorf("year_month is required")
	}
	return nil
}

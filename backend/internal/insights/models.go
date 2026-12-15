package insights

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

var (
	ErrInvalidTimeframe   = errors.New("invalid timeframe parameters")
	ErrInvalidCategoryIDs = errors.New("one or more category IDs do not belong to this workspace")
)

type TimeframePreset string

const (
	PresetYTD    TimeframePreset = "YTD"
	Preset3M     TimeframePreset = "3M"
	Preset6M     TimeframePreset = "6M"
	Preset12M    TimeframePreset = "12M"
	PresetCustom TimeframePreset = "CUSTOM"
)

type RunwayStatus string

const (
	RunwayStatusReady           RunwayStatus = "READY"
	RunwayStatusNeedsEssentials RunwayStatus = "NEEDS_ESSENTIALS"
	RunwayStatusZeroBurn        RunwayStatus = "ZERO_BURN"
)

type TimeframeWindow struct {
	Preset    TimeframePreset `json:"preset"`
	StartDate string          `json:"start_date"`
	EndDate   string          `json:"end_date"`
	Start     time.Time       `json:"-"`
	End       time.Time       `json:"-"`
}

type NetWorthMetric struct {
	TotalNetWorth      decimal.Decimal  `json:"total_net_worth"`
	TotalAssets        decimal.Decimal  `json:"total_assets"`
	TotalDebt          decimal.Decimal  `json:"total_debt"`
	MoMAvailable       bool             `json:"mom_available"`
	MoMChangeAmount    *decimal.Decimal `json:"mom_change_amount,omitempty"`
	MoMChangePct       *decimal.Decimal `json:"mom_change_pct,omitempty"`
	PriorMonthNetWorth *decimal.Decimal `json:"prior_month_net_worth,omitempty"`
	PriorSnapshotMonth *string          `json:"prior_snapshot_month,omitempty"`
}

type LiquidAssetsMetric struct {
	Total        decimal.Decimal `json:"total"`
	LiquidCash   decimal.Decimal `json:"liquid_cash"`
	Investments  decimal.Decimal `json:"investments"`
	AccountCount int             `json:"account_count"`
}

type TotalDebtMetric struct {
	Total            decimal.Decimal `json:"total"`
	CreditCardDebt   decimal.Decimal `json:"credit_card_debt"`
	LoanDebt         decimal.Decimal `json:"loan_debt"`
	DebtAccountCount int             `json:"debt_account_count"`
}

type SavingsRateMetric struct {
	Available               bool             `json:"available"`
	RatePct                 *decimal.Decimal `json:"rate_pct,omitempty"`
	TotalSaved              decimal.Decimal  `json:"total_saved"`
	NetSinkingFundAdditions decimal.Decimal  `json:"net_sinking_fund_additions"`
	InvestmentContributions decimal.Decimal  `json:"investment_contributions"`
	DebtPrincipalPaid       decimal.Decimal  `json:"debt_principal_paid"`
	TotalNetIncome          decimal.Decimal  `json:"total_net_income"`
	EmptyReason             string           `json:"empty_reason,omitempty"`
}

type EmergencyRunwayMetric struct {
	Status                 RunwayStatus     `json:"status"`
	RunwayMonths           *decimal.Decimal `json:"runway_months,omitempty"`
	EmergencyFundBalance   decimal.Decimal  `json:"emergency_fund_balance"`
	UnallocatedLiquidCash  decimal.Decimal  `json:"unallocated_liquid_cash"`
	TotalRunwayCash        decimal.Decimal  `json:"total_runway_cash"`
	BareBonesMonthlyBurn   decimal.Decimal  `json:"bare_bones_monthly_burn"`
	EssentialCategoryCount int              `json:"essential_category_count"`
}

type EssentialCategoryOption struct {
	ID            uuid.UUID       `json:"id"`
	Name          string          `json:"name"`
	GroupName     string          `json:"group_name"`
	MonthlyBudget decimal.Decimal `json:"monthly_budget"`
	IsEssential   bool            `json:"is_essential"`
}

type PulseResponse struct {
	Timeframe           TimeframeWindow           `json:"timeframe"`
	AsOfDate            string                    `json:"as_of_date"`
	AccountCount        int                       `json:"account_count"`
	NetWorth            NetWorthMetric            `json:"net_worth"`
	LiquidAssets        LiquidAssetsMetric        `json:"liquid_assets"`
	TotalDebt           TotalDebtMetric           `json:"total_debt"`
	SavingsRate         SavingsRateMetric         `json:"savings_rate"`
	EmergencyRunway     EmergencyRunwayMetric     `json:"emergency_runway"`
	EssentialCategories []EssentialCategoryOption `json:"essential_categories"`
}

type UpdateEssentialsRequest struct {
	EssentialCategoryIDs []uuid.UUID `json:"essential_category_ids"`
}

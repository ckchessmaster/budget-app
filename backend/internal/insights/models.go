package insights

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

var (
	ErrInvalidTimeframe        = errors.New("invalid timeframe parameters")
	ErrInvalidCategoryIDs      = errors.New("one or more category IDs do not belong to this workspace")
	ErrManualItemNotFound      = errors.New("manual balance item not found")
	ErrInvalidManualItemName   = errors.New("manual balance item name is required")
	ErrInvalidManualCategory   = errors.New("invalid manual balance item category")
	ErrNegativeManualValue     = errors.New("manual balance item value must be zero or positive")
	ErrInvalidLinkedLoan       = errors.New("linked loan account must belong to this workspace and have type loan")
	ErrLiabilityCannotLinkLoan = errors.New("liabilities cannot link to a loan account")
	ErrLoanAlreadyLinked       = errors.New("loan account is already linked to another manual asset")
)

type ManualBalanceCategory string

const (
	ManualCategoryRealEstate     ManualBalanceCategory = "REAL_ESTATE"
	ManualCategoryVehicle        ManualBalanceCategory = "VEHICLE"
	ManualCategoryOtherAsset     ManualBalanceCategory = "OTHER_ASSET"
	ManualCategoryOtherLiability ManualBalanceCategory = "OTHER_LIABILITY"
)

const StaleValuationDays = 90

func (c ManualBalanceCategory) IsValid() bool {
	switch c {
	case ManualCategoryRealEstate, ManualCategoryVehicle, ManualCategoryOtherAsset, ManualCategoryOtherLiability:
		return true
	default:
		return false
	}
}

func (c ManualBalanceCategory) IsAsset() bool {
	return c == ManualCategoryRealEstate || c == ManualCategoryVehicle || c == ManualCategoryOtherAsset
}

func (c ManualBalanceCategory) IsIlliquid() bool {
	return c == ManualCategoryRealEstate || c == ManualCategoryVehicle
}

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
	Total                 decimal.Decimal `json:"total"`
	CreditCardDebt        decimal.Decimal `json:"credit_card_debt"`
	LoanDebt              decimal.Decimal `json:"loan_debt"`
	ManualLiabilitiesDebt decimal.Decimal `json:"manual_liabilities_debt"`
	DebtAccountCount      int             `json:"debt_account_count"`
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
	Status       RunwayStatus     `json:"status"`
	RunwayMonths *decimal.Decimal `json:"runway_months,omitempty"`
	// EmergencyFundBalance is the combined balance of all non-SWEEP savings categories
	// not excluded via categories.exclude_from_runway. The JSON name is kept for
	// client compatibility even though the UI label is now "Savings Funds".
	EmergencyFundBalance   decimal.Decimal `json:"emergency_fund_balance"`
	UnallocatedLiquidCash  decimal.Decimal `json:"unallocated_liquid_cash"`
	TotalRunwayCash        decimal.Decimal `json:"total_runway_cash"`
	BareBonesMonthlyBurn   decimal.Decimal `json:"bare_bones_monthly_burn"`
	EssentialCategoryCount int             `json:"essential_category_count"`
}

type EssentialCategoryOption struct {
	ID                uuid.UUID       `json:"id"`
	Name              string          `json:"name"`
	GroupName         string          `json:"group_name"`
	MonthlyBudget     decimal.Decimal `json:"monthly_budget"`
	IsEssential       bool            `json:"is_essential"`
	RolloverMode      string          `json:"rollover_mode"`
	ExcludeFromRunway bool            `json:"exclude_from_runway"`
}

type PulseResponse struct {
	Timeframe           TimeframeWindow           `json:"timeframe"`
	AsOfDate            string                    `json:"as_of_date"`
	AccountCount        int                       `json:"account_count"`
	ManualItemCount     int                       `json:"manual_item_count"`
	NetWorth            NetWorthMetric            `json:"net_worth"`
	LiquidAssets        LiquidAssetsMetric        `json:"liquid_assets"`
	TotalDebt           TotalDebtMetric           `json:"total_debt"`
	SavingsRate         SavingsRateMetric         `json:"savings_rate"`
	EmergencyRunway     EmergencyRunwayMetric     `json:"emergency_runway"`
	EssentialCategories []EssentialCategoryOption `json:"essential_categories"`
}

type UpdateEssentialsRequest struct {
	EssentialCategoryIDs []uuid.UUID `json:"essential_category_ids"`
	// ExcludedRunwayCategoryIDs is a pointer so that omitting the field preserves the
	// existing exclude_from_runway flags; an explicit empty array clears them all.
	ExcludedRunwayCategoryIDs *[]uuid.UUID `json:"excluded_runway_category_ids,omitempty"`
}

type ManualBalanceItem struct {
	ID                  uuid.UUID             `json:"id"`
	WorkspaceID         uuid.UUID             `json:"workspace_id"`
	Name                string                `json:"name"`
	Category            ManualBalanceCategory `json:"category"`
	CurrentValue        decimal.Decimal       `json:"current_value"`
	LinkedLoanAccountID *uuid.UUID            `json:"linked_loan_account_id,omitempty"`
	LastValuedAt        time.Time             `json:"last_valued_at"`
	CreatedAt           time.Time             `json:"created_at"`
	UpdatedAt           time.Time             `json:"updated_at"`
}

type LinkedLoanView struct {
	AccountID       uuid.UUID       `json:"account_id"`
	AccountName     string          `json:"account_name"`
	SyncProvider    string          `json:"sync_provider"`
	InstitutionName string          `json:"institution_name,omitempty"`
	LoanBalance     decimal.Decimal `json:"loan_balance"`
}

type ManualAssetRow struct {
	ID              uuid.UUID             `json:"id"`
	Name            string                `json:"name"`
	Category        ManualBalanceCategory `json:"category"`
	CurrentValue    decimal.Decimal       `json:"current_value"`
	LinkedLoan      *LinkedLoanView       `json:"linked_loan,omitempty"`
	NetEquity       decimal.Decimal       `json:"net_equity"`
	LastValuedAt    time.Time             `json:"last_valued_at"`
	DaysSinceValued int                   `json:"days_since_valued"`
	IsStale         bool                  `json:"is_stale"`
	UpdatedAt       time.Time             `json:"updated_at"`
}

type ManualLiabilityRow struct {
	ID              uuid.UUID             `json:"id"`
	Name            string                `json:"name"`
	Category        ManualBalanceCategory `json:"category"`
	CurrentValue    decimal.Decimal       `json:"current_value"`
	LastValuedAt    time.Time             `json:"last_valued_at"`
	DaysSinceValued int                   `json:"days_since_valued"`
	IsStale         bool                  `json:"is_stale"`
	UpdatedAt       time.Time             `json:"updated_at"`
}

type AssetAccountRow struct {
	ID              uuid.UUID       `json:"id"`
	Name            string          `json:"name"`
	Type            string          `json:"type"`
	CurrentBalance  decimal.Decimal `json:"current_balance"`
	SyncProvider    string          `json:"sync_provider"`
	InstitutionName string          `json:"institution_name,omitempty"`
	IsOnBudget      bool            `json:"is_on_budget"`
}

type DebtAccountRow struct {
	ID                     uuid.UUID       `json:"id"`
	Name                   string          `json:"name"`
	Type                   string          `json:"type"`
	Balance                decimal.Decimal `json:"balance"`
	DebtAmount             decimal.Decimal `json:"debt_amount"`
	SyncProvider           string          `json:"sync_provider"`
	InstitutionName        string          `json:"institution_name,omitempty"`
	IsOnBudget             bool            `json:"is_on_budget"`
	APRPercentage          decimal.Decimal `json:"apr_percentage"`
	LinkedAssetID          *uuid.UUID      `json:"linked_asset_id,omitempty"`
	LinkedAssetName        string          `json:"linked_asset_name,omitempty"`
	DebtPayoffCategoryID   *uuid.UUID      `json:"debt_payoff_category_id,omitempty"`
	DebtPayoffCategoryName string          `json:"debt_payoff_category_name,omitempty"`
}

type AvailableLoanOption struct {
	AccountID       uuid.UUID       `json:"account_id"`
	Name            string          `json:"name"`
	DebtAmount      decimal.Decimal `json:"debt_amount"`
	SyncProvider    string          `json:"sync_provider"`
	InstitutionName string          `json:"institution_name,omitempty"`
	LinkedItemID    *uuid.UUID      `json:"linked_item_id,omitempty"`
	LinkedItemName  string          `json:"linked_item_name,omitempty"`
}

type NetWorthSnapshot struct {
	WorkspaceID            uuid.UUID       `json:"workspace_id"`
	SnapshotMonth          time.Time       `json:"snapshot_month"`
	CashTotal              decimal.Decimal `json:"cash_total"`
	InvestmentTotal        decimal.Decimal `json:"investment_total"`
	ManualAssetsTotal      decimal.Decimal `json:"manual_assets_total"`
	IlliquidAssetsTotal    decimal.Decimal `json:"illiquid_assets_total"`
	CreditCardDebtTotal    decimal.Decimal `json:"credit_card_debt_total"`
	LoanDebtTotal          decimal.Decimal `json:"loan_debt_total"`
	LinkedLoanDebtTotal    decimal.Decimal `json:"linked_loan_debt_total"`
	ManualLiabilitiesTotal decimal.Decimal `json:"manual_liabilities_total"`
	TotalAssets            decimal.Decimal `json:"total_assets"`
	TotalDebt              decimal.Decimal `json:"total_debt"`
	NetWorth               decimal.Decimal `json:"net_worth"`
	CapturedAt             time.Time       `json:"captured_at"`
}

type NetWorthTrajectoryPoint struct {
	Month             string          `json:"month"`
	Label             string          `json:"label"`
	CashTotal         decimal.Decimal `json:"cash_total"`
	InvestmentTotal   decimal.Decimal `json:"investment_total"`
	ManualAssetsTotal decimal.Decimal `json:"manual_assets_total"`
	TotalAssets       decimal.Decimal `json:"total_assets"`
	TotalDebt         decimal.Decimal `json:"total_debt"`
	NetWorth          decimal.Decimal `json:"net_worth"`
	IsLive            bool            `json:"is_live"`
}

type BalanceSheetSummary struct {
	CashTotal              decimal.Decimal `json:"cash_total"`
	InvestmentTotal        decimal.Decimal `json:"investment_total"`
	ManualAssetsTotal      decimal.Decimal `json:"manual_assets_total"`
	IlliquidAssetsTotal    decimal.Decimal `json:"illiquid_assets_total"`
	CreditCardDebtTotal    decimal.Decimal `json:"credit_card_debt_total"`
	LoanDebtTotal          decimal.Decimal `json:"loan_debt_total"`
	LinkedLoanDebtTotal    decimal.Decimal `json:"linked_loan_debt_total"`
	ManualLiabilitiesTotal decimal.Decimal `json:"manual_liabilities_total"`
	TotalAssets            decimal.Decimal `json:"total_assets"`
	TotalDebt              decimal.Decimal `json:"total_debt"`
	TotalNetWorth          decimal.Decimal `json:"total_net_worth"`
}

type BalanceSheetResponse struct {
	AsOfDate           string                    `json:"as_of_date"`
	Timeframe          TimeframeWindow           `json:"timeframe"`
	Summary            BalanceSheetSummary       `json:"summary"`
	CashAccounts       []AssetAccountRow         `json:"cash_accounts"`
	InvestmentAccounts []AssetAccountRow         `json:"investment_accounts"`
	ManualAssets       []ManualAssetRow          `json:"manual_assets"`
	CreditCards        []DebtAccountRow          `json:"credit_cards"`
	Loans              []DebtAccountRow          `json:"loans"`
	ManualLiabilities  []ManualLiabilityRow      `json:"manual_liabilities"`
	AvailableLoans     []AvailableLoanOption     `json:"available_loans"`
	Trajectory         []NetWorthTrajectoryPoint `json:"trajectory"`
}

type CreateManualItemRequest struct {
	Name                string                `json:"name"`
	Category            ManualBalanceCategory `json:"category"`
	CurrentValue        decimal.Decimal       `json:"current_value"`
	LinkedLoanAccountID *uuid.UUID            `json:"linked_loan_account_id,omitempty"`
}

type UpdateManualItemRequest struct {
	Name                *string                `json:"name,omitempty"`
	Category            *ManualBalanceCategory `json:"category,omitempty"`
	CurrentValue        *decimal.Decimal       `json:"current_value,omitempty"`
	LinkedLoanAccountID *uuid.UUID             `json:"linked_loan_account_id,omitempty"`
	ClearLinkedLoan     bool                   `json:"clear_linked_loan,omitempty"`
	ConfirmValuation    bool                   `json:"confirm_valuation,omitempty"`
}

type PlanDriftCategoryRow struct {
	CategoryID        uuid.UUID       `json:"category_id"`
	CategoryName      string          `json:"category_name"`
	GroupName         string          `json:"group_name"`
	OriginalPlanned   decimal.Decimal `json:"original_planned"`
	ReallocationsIn   decimal.Decimal `json:"reallocations_in"`
	ReallocationsOut  decimal.Decimal `json:"reallocations_out"`
	NetDriftDelta     decimal.Decimal `json:"net_drift_delta"`
	EffectiveTarget   decimal.Decimal `json:"effective_target"`
	ActualSpent       decimal.Decimal `json:"actual_spent"`
	BudgetedMonths    int             `json:"budgeted_months"`
	ExceededMonths    int             `json:"exceeded_months"`
	ExceededPct       decimal.Decimal `json:"exceeded_pct"`
	AvgMonthlyOverage decimal.Decimal `json:"avg_monthly_overage"`
	IsChronicDrift    bool            `json:"is_chronic_drift"`
	IsDonor           bool            `json:"is_donor"`
}

type ChronicDriftCallout struct {
	CategoryID        uuid.UUID       `json:"category_id"`
	CategoryName      string          `json:"category_name"`
	GroupName         string          `json:"group_name"`
	ExceededMonths    int             `json:"exceeded_months"`
	BudgetedMonths    int             `json:"budgeted_months"`
	ExceededPct       decimal.Decimal `json:"exceeded_pct"`
	AvgMonthlyOverage decimal.Decimal `json:"avg_monthly_overage"`
	NetDriftDelta     decimal.Decimal `json:"net_drift_delta"`
}

type PlanDriftSummary struct {
	MonthCount       int                    `json:"month_count"`
	ChronicCount     int                    `json:"chronic_count"`
	DonorCount       int                    `json:"donor_count"`
	TotalReallocated decimal.Decimal        `json:"total_reallocated"`
	Callouts         []ChronicDriftCallout  `json:"callouts"`
	Categories       []PlanDriftCategoryRow `json:"categories"`
}

type MerchantCategorySlice struct {
	CategoryID   *uuid.UUID      `json:"category_id"`
	CategoryName string          `json:"category_name"`
	GroupName    string          `json:"group_name"`
	Amount       decimal.Decimal `json:"amount"`
	SharePct     decimal.Decimal `json:"share_pct"`
}

type TopMerchantRow struct {
	MerchantKey           string                  `json:"merchant_key"`
	MerchantName          string                  `json:"merchant_name"`
	TotalSpend            decimal.Decimal         `json:"total_spend"`
	TransactionCount      int                     `json:"transaction_count"`
	AvgTransactionAmount  decimal.Decimal         `json:"avg_transaction_amount"`
	SplitTransactionCount int                     `json:"split_transaction_count"`
	ReceiptSplitCount     int                     `json:"receipt_split_count"`
	IsExpandable          bool                    `json:"is_expandable"`
	CategoryBreakdown     []MerchantCategorySlice `json:"category_breakdown"`
}

type MerchantSpendSummary struct {
	TotalMerchantCount int              `json:"total_merchant_count"`
	TotalSpend         decimal.Decimal  `json:"total_spend"`
	SplitPurchaseCount int              `json:"split_purchase_count"`
	Merchants          []TopMerchantRow `json:"merchants"`
}

type DriftAndMerchantsResponse struct {
	AsOfDate      string               `json:"as_of_date"`
	Timeframe     TimeframeWindow      `json:"timeframe"`
	PlanDrift     PlanDriftSummary     `json:"plan_drift"`
	MerchantSpend MerchantSpendSummary `json:"merchant_spend"`
}

const (
	PayoffStatusOnTrack          = "ON_TRACK"
	PayoffStatusBelowInterest    = "PAYMENT_BELOW_INTEREST"
	PayoffStatusPaidOff          = "PAID_OFF"
	PayoffStatusNeedsPaymentData = "NEEDS_PAYMENT_DATA"
)

type DebtPaydownMonthPoint struct {
	Month          string          `json:"month"`
	Label          string          `json:"label"`
	BalanceOwed    decimal.Decimal `json:"balance_owed"`
	PlannedPayment decimal.Decimal `json:"planned_payment"`
	ActualPayment  decimal.Decimal `json:"actual_payment"`
	HasSnapshot    bool            `json:"has_snapshot"`
	IsLive         bool            `json:"is_live"`
}

type LinkedDebtPaydownItem struct {
	AccountID             uuid.UUID               `json:"account_id"`
	AccountName           string                  `json:"account_name"`
	AccountType           string                  `json:"account_type"`
	CardMode              string                  `json:"card_mode"`
	SyncProvider          string                  `json:"sync_provider"`
	InstitutionName       string                  `json:"institution_name,omitempty"`
	CategoryID            uuid.UUID               `json:"category_id"`
	CategoryName          string                  `json:"category_name"`
	GroupName             string                  `json:"group_name"`
	APRPercentage         decimal.Decimal         `json:"apr_percentage"`
	CurrentDebt           decimal.Decimal         `json:"current_debt"`
	InitialBaseline       decimal.Decimal         `json:"initial_baseline"`
	PaidOffAmount         decimal.Decimal         `json:"paid_off_amount"`
	PaidOffPct            *float64                `json:"paid_off_pct"`
	PeriodBalanceChange   decimal.Decimal         `json:"period_balance_change"`
	PeriodTotalPlanned    decimal.Decimal         `json:"period_total_planned"`
	PeriodTotalPaid       decimal.Decimal         `json:"period_total_paid"`
	AverageMonthlyPayment decimal.Decimal         `json:"average_monthly_payment"`
	EstimatedPayoffMonths *int                    `json:"estimated_payoff_months"`
	EstimatedPayoffDate   *string                 `json:"estimated_payoff_date"`
	PayoffStatus          string                  `json:"payoff_status"`
	Series                []DebtPaydownMonthPoint `json:"series"`
}

type DebtPaydownResponse struct {
	Timeframe          TimeframeWindow         `json:"timeframe"`
	TotalCurrentDebt   decimal.Decimal         `json:"total_current_debt"`
	TotalPeriodPaid    decimal.Decimal         `json:"total_period_paid"`
	TotalPeriodPlanned decimal.Decimal         `json:"total_period_planned"`
	Items              []LinkedDebtPaydownItem `json:"items"`
}

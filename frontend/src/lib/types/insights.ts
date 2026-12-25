export type TimeframePreset = 'YTD' | '3M' | '6M' | '12M' | 'CUSTOM';

export type RunwayStatus = 'READY' | 'NEEDS_ESSENTIALS' | 'ZERO_BURN';

export interface TimeframeWindow {
	preset: TimeframePreset;
	startDate: string;
	endDate: string;
}

export interface NetWorthMetric {
	totalNetWorth: number;
	totalAssets: number;
	totalDebt: number;
	momAvailable: boolean;
	momChangeAmount: number | null;
	momChangePct: number | null;
	priorMonthNetWorth: number | null;
	priorSnapshotMonth: string | null;
}

export interface LiquidAssetsMetric {
	total: number;
	liquidCash: number;
	investments: number;
	accountCount: number;
}

export interface TotalDebtMetric {
	total: number;
	creditCardDebt: number;
	loanDebt: number;
	manualLiabilitiesDebt: number;
	debtAccountCount: number;
}

export interface SavingsRateMetric {
	available: boolean;
	ratePct: number | null;
	totalSaved: number;
	netSinkingFundAdditions: number;
	investmentContributions: number;
	debtPrincipalPaid: number;
	totalNetIncome: number;
	emptyReason?: string;
}

export interface EmergencyRunwayMetric {
	status: RunwayStatus;
	runwayMonths: number | null;
	emergencyFundBalance: number;
	unallocatedLiquidCash: number;
	totalRunwayCash: number;
	bareBonesMonthlyBurn: number;
	essentialCategoryCount: number;
}

export interface EssentialCategoryOption {
	id: string;
	name: string;
	groupName: string;
	monthlyBudget: number;
	isEssential: boolean;
	rolloverMode?: string;
	excludeFromRunway?: boolean;
}

export interface InsightsPulse {
	timeframe: TimeframeWindow;
	asOfDate: string;
	accountCount: number;
	manualItemCount: number;
	netWorth: NetWorthMetric;
	liquidAssets: LiquidAssetsMetric;
	totalDebt: TotalDebtMetric;
	savingsRate: SavingsRateMetric;
	emergencyRunway: EmergencyRunwayMetric;
	essentialCategories: EssentialCategoryOption[];
}

export interface FetchInsightsPulseParams {
	preset?: TimeframePreset;
	startDate?: string;
	endDate?: string;
}

export type ManualBalanceCategory =
	| 'REAL_ESTATE'
	| 'VEHICLE'
	| 'OTHER_ASSET'
	| 'OTHER_LIABILITY';

export interface LinkedLoanView {
	accountId: string;
	accountName: string;
	syncProvider: string;
	institutionName?: string;
	loanBalance: number;
}

export interface ManualAssetRow {
	id: string;
	name: string;
	category: ManualBalanceCategory;
	currentValue: number;
	linkedLoan: LinkedLoanView | null;
	netEquity: number;
	lastValuedAt: string;
	daysSinceValued: number;
	isStale: boolean;
	updatedAt: string;
}

export interface ManualLiabilityRow {
	id: string;
	name: string;
	category: ManualBalanceCategory;
	currentValue: number;
	lastValuedAt: string;
	daysSinceValued: number;
	isStale: boolean;
	updatedAt: string;
}

export interface AssetAccountRow {
	id: string;
	name: string;
	type: string;
	currentBalance: number;
	syncProvider: string;
	institutionName?: string;
	isOnBudget: boolean;
}

export interface DebtAccountRow {
	id: string;
	name: string;
	type: string;
	balance: number;
	debtAmount: number;
	syncProvider: string;
	institutionName?: string;
	isOnBudget: boolean;
	aprPercentage: number;
	linkedAssetId: string | null;
	linkedAssetName?: string;
	debtPayoffCategoryId?: string | null;
	debtPayoffCategoryName?: string;
}

export interface AvailableLoanOption {
	accountId: string;
	name: string;
	debtAmount: number;
	syncProvider: string;
	institutionName?: string;
	linkedItemId: string | null;
	linkedItemName?: string;
}

export interface NetWorthTrajectoryPoint {
	month: string;
	label: string;
	cashTotal: number;
	investmentTotal: number;
	manualAssetsTotal: number;
	totalAssets: number;
	totalDebt: number;
	netWorth: number;
	isLive: boolean;
}

export interface BalanceSheetSummary {
	cashTotal: number;
	investmentTotal: number;
	manualAssetsTotal: number;
	illiquidAssetsTotal: number;
	creditCardDebtTotal: number;
	loanDebtTotal: number;
	linkedLoanDebtTotal: number;
	manualLiabilitiesTotal: number;
	totalAssets: number;
	totalDebt: number;
	totalNetWorth: number;
}

export interface BalanceSheetResponse {
	asOfDate: string;
	timeframe: TimeframeWindow;
	summary: BalanceSheetSummary;
	cashAccounts: AssetAccountRow[];
	investmentAccounts: AssetAccountRow[];
	manualAssets: ManualAssetRow[];
	creditCards: DebtAccountRow[];
	loans: DebtAccountRow[];
	manualLiabilities: ManualLiabilityRow[];
	availableLoans: AvailableLoanOption[];
	trajectory: NetWorthTrajectoryPoint[];
}

export interface ManualBalanceItem {
	id: string;
	workspaceId: string;
	name: string;
	category: ManualBalanceCategory;
	currentValue: number;
	linkedLoanAccountId: string | null;
	lastValuedAt: string;
	createdAt: string;
	updatedAt: string;
}

export interface CreateManualBalanceItemInput {
	name: string;
	category: ManualBalanceCategory;
	currentValue: number;
	linkedLoanAccountId?: string | null;
}

export interface UpdateManualBalanceItemInput {
	name?: string;
	category?: ManualBalanceCategory;
	currentValue?: number;
	linkedLoanAccountId?: string | null;
	clearLinkedLoan?: boolean;
	confirmValuation?: boolean;
}

export interface PlanDriftCategoryRow {
	categoryId: string;
	categoryName: string;
	groupName: string;
	originalPlanned: number;
	reallocationsIn: number;
	reallocationsOut: number;
	netDriftDelta: number;
	effectiveTarget: number;
	actualSpent: number;
	budgetedMonths: number;
	exceededMonths: number;
	exceededPct: number;
	avgMonthlyOverage: number;
	isChronicDrift: boolean;
	isDonor: boolean;
}

export interface ChronicDriftCallout {
	categoryId: string;
	categoryName: string;
	groupName: string;
	exceededMonths: number;
	budgetedMonths: number;
	exceededPct: number;
	avgMonthlyOverage: number;
	netDriftDelta: number;
}

export interface PlanDriftSummary {
	monthCount: number;
	chronicCount: number;
	donorCount: number;
	totalReallocated: number;
	callouts: ChronicDriftCallout[];
	categories: PlanDriftCategoryRow[];
}

export interface MerchantCategorySlice {
	categoryId: string | null;
	categoryName: string;
	groupName: string;
	amount: number;
	sharePct: number;
}

export interface TopMerchantRow {
	merchantKey: string;
	merchantName: string;
	totalSpend: number;
	transactionCount: number;
	avgTransactionAmount: number;
	splitTransactionCount: number;
	receiptSplitCount: number;
	isExpandable: boolean;
	categoryBreakdown: MerchantCategorySlice[];
}

export interface MerchantSpendSummary {
	totalMerchantCount: number;
	totalSpend: number;
	splitPurchaseCount: number;
	merchants: TopMerchantRow[];
}

export interface DriftAndMerchantsResponse {
	asOfDate: string;
	timeframe: TimeframeWindow;
	planDrift: PlanDriftSummary;
	merchantSpend: MerchantSpendSummary;
}

export type PayoffStatus = 'ON_TRACK' | 'PAYMENT_BELOW_INTEREST' | 'PAID_OFF' | 'NEEDS_PAYMENT_DATA';

export interface DebtPaydownMonthPoint {
	month: string;
	label: string;
	balanceOwed: number;
	plannedPayment: number;
	actualPayment: number;
	hasSnapshot: boolean;
	isLive: boolean;
}

export interface LinkedDebtPaydownItem {
	accountId: string;
	accountName: string;
	accountType: string;
	cardMode: string;
	syncProvider: string;
	institutionName?: string;
	categoryId: string;
	categoryName: string;
	groupName: string;
	aprPercentage: number;
	currentDebt: number;
	initialBaseline: number;
	paidOffAmount: number;
	paidOffPct: number | null;
	periodBalanceChange: number;
	periodTotalPlanned: number;
	periodTotalPaid: number;
	averageMonthlyPayment: number;
	estimatedPayoffMonths: number | null;
	estimatedPayoffDate: string | null;
	payoffStatus: PayoffStatus;
	series: DebtPaydownMonthPoint[];
}

export interface DebtPaydownResponse {
	timeframe: TimeframeWindow;
	totalCurrentDebt: number;
	totalPeriodPaid: number;
	totalPeriodPlanned: number;
	items: LinkedDebtPaydownItem[];
}

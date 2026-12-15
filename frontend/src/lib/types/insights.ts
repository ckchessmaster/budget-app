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
}

export interface InsightsPulse {
	timeframe: TimeframeWindow;
	asOfDate: string;
	accountCount: number;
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

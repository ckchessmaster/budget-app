export type RolloverMode = 'SWEEP' | 'ROLLOVER_BALANCE' | 'TARGET_CAP';
export type TargetCadence = 'NONE' | 'MONTHLY' | 'ANNUAL' | 'TARGET_DATE';

export interface PacingResult {
	monthlyDue: number;
	monthsRemaining: number;
	isMet: boolean;
}

export interface CategoryBudget {
	id: string;
	name: string;
	groupName: string;
	rolloverMode: RolloverMode;
	sweepTargetCategoryId: string | null;
	heldInAccountId?: string | null;
	targetAmount: number | null;
	targetDate: string | null;
	targetCadence: TargetCadence;
	sortOrder: number;
	isEssential?: boolean;
	budgetAlertEnabled?: boolean;
	budgetAlertThresholdPct?: number;
	originalPlanned: number;
	carryoverBalance?: number;
	netTransfer?: number;
	effectiveTarget: number;
	spentCleared: number;
	spentPending: number;
	remaining: number;
	linkedRuleCount?: number;
	pacing?: PacingResult;
}

export type ReallocationSourceType = 'CATEGORY' | 'LEFT_TO_BUDGET' | 'SAVINGS_DRAW';

export interface BudgetReallocation {
	id: string;
	batchId?: string | null;
	yearMonth: string;
	sourceType: ReallocationSourceType;
	fromCategoryId?: string | null;
	fromCategoryName?: string;
	toCategoryId: string;
	toCategoryName: string;
	amount: number;
	reason: string;
	createdAt: string;
}

export type CCInterlockStatus = 'PENDING' | 'RESOLVED_KEEP_DEDUCTION' | 'RESOLVED_CONVERT_TO_DEBT';
export type CCInterlockResolutionAction = 'KEEP_DEDUCTION' | 'CONVERT_TO_DEBT';

export interface CCAccountSpend {
	accountId: string;
	amount: number;
}

export interface CategoryCCDeficitDetail {
	categoryId: string;
	categoryName: string;
	totalDeficit: number;
	ccDeficit: number;
	cashDeficit: number;
	perAccountDeficit: CCAccountSpend[];
}

export interface CCDebtInterlock {
	id: string;
	workspaceId: string;
	accountId: string | null;
	accountName: string;
	sourceMonth: string;
	targetMonth: string;
	deficitAmount: number;
	status: CCInterlockStatus;
	resolvedAt: string | null;
	createdAt: string;
}

export interface ResolveCCDebtInterlockResponse {
	interlock: CCDebtInterlock;
	readyToAssignRestored: number;
	updatedInitialDebtBaseline?: number | null;
}

export interface MonthDeficitPreview {
	totalDeficit: number;
	totalCashDeficit: number;
	totalCCDeficit: number;
	totalAvailableToCover: number;
	trueShortfall: number;
	accountInterlocks?: Array<{ accountId?: string | null; deficitAmount: number }>;
	categoryDetails?: CategoryCCDeficitDetail[];
}

export interface MonthGroupMetadata {
	groupOrder: string[];
	groupColors: Record<string, number>;
	emptyGroups: string[];
}

export interface MonthSummary {
	yearMonth: string;
	totalIncomeExpected: number;
	rolloverAdjustment?: number;
	totalSavingsDraws?: number;
	totalAllocated: number;
	readyToAssign: number;
	totalSpentCleared: number;
	totalSpentPending: number;
	isUnbalanced: boolean;
}

export interface PlannedIncome {
	id: string;
	workspaceId: string;
	yearMonth: string;
	name: string;
	amount: number;
	createdAt: string;
}

export interface MonthBudgetDetails {
	summary: MonthSummary;
	categories: CategoryBudget[];
	incomes: PlannedIncome[];
	reallocations?: BudgetReallocation[];
	isInitialized?: boolean;
	isClosed?: boolean;
	canReopen?: boolean;
	closedAt?: string | null;
	deficitDeferredAt?: string | null;
	deficitDeferredAmount?: number | null;
	deficitPreview?: MonthDeficitPreview | null;
	pendingInterlocks?: CCDebtInterlock[];
	groupMetadata?: MonthGroupMetadata;
	availableCopyMonths?: string[];
	closeablePriorMonth?: string | null;
}

export interface CreateCategoryPayload {
	name: string;
	group_name: string;
	monthly_budget: number;
	rollover_mode: RolloverMode;
	sweep_target_category_id?: string | null;
	held_in_account_id?: string | null;
	target_amount?: number | null;
	target_date?: string | null;
	target_cadence: TargetCadence;
	sort_order?: number;
	is_essential?: boolean;
	starting_balance?: number;
	year_month?: string;
	budget_alert_enabled?: boolean;
	budget_alert_threshold_pct?: number;
}

export interface ReallocatePayload {
	year_month: string;
	from_category_id: string;
	to_category_id: string;
	amount: number;
	reason?: string;
}

export interface ReallocateLegPayload {
	source_type: ReallocationSourceType;
	from_category_id?: string | null;
	amount: number;
}

export interface ReallocateBatchPayload {
	year_month: string;
	to_category_id: string;
	reason?: string;
	transfers: ReallocateLegPayload[];
}

export interface CreateIncomePayload {
	year_month: string;
	name: string;
	amount: number;
}

export interface InlineActivityItem {
	id: string;
	transactionId?: string;
	plannedIncomeId?: string | null;
	date: string; // YYYY-MM-DD
	merchant: string;
	accountName: string;
	amount: number;
	status?: 'PENDING' | 'POSTED';
	pendingDropped?: boolean;
}

export interface SpendRecommendation {
	categoryId: string;
	categoryName: string;
	currentPlanned: number;
	trailingMedianSpend: number;
	percentageDeviation: number;
	shouldPrompt: boolean;
}

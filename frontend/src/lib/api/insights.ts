import { getAppConfig } from '$lib/config';
import { authFetch } from './headers';
import type {
	AssetAccountRow,
	AvailableLoanOption,
	BalanceSheetResponse,
	ChronicDriftCallout,
	CreateManualBalanceItemInput,
	DebtAccountRow,
	DebtPaydownMonthPoint,
	DebtPaydownResponse,
	DriftAndMerchantsResponse,
	EssentialCategoryOption,
	FetchInsightsPulseParams,
	InsightsPulse,
	LinkedDebtPaydownItem,
	ManualAssetRow,
	ManualBalanceCategory,
	ManualBalanceItem,
	ManualLiabilityRow,
	MerchantCategorySlice,
	NetWorthTrajectoryPoint,
	PayoffStatus,
	PlanDriftCategoryRow,
	TimeframePreset,
	TopMerchantRow,
	UpdateManualBalanceItemInput
} from '$lib/types/insights';

function num(val: unknown): number {
	if (typeof val === 'number') return Number.isFinite(val) ? val : 0;
	if (typeof val === 'string') {
		const parsed = Number(val);
		return Number.isFinite(parsed) ? parsed : 0;
	}
	return 0;
}

function nullableNum(val: unknown): number | null {
	if (val === null || val === undefined || val === '') return null;
	if (typeof val === 'number') return Number.isFinite(val) ? val : null;
	if (typeof val === 'string') {
		const parsed = Number(val);
		return Number.isFinite(parsed) ? parsed : null;
	}
	return null;
}

function mapEssentialOption(raw: any): EssentialCategoryOption {
	return {
		id: String(raw.id),
		name: String(raw.name ?? ''),
		groupName: String(raw.group_name ?? ''),
		monthlyBudget: num(raw.monthly_budget),
		isEssential: Boolean(raw.is_essential),
		rolloverMode: raw.rollover_mode ? String(raw.rollover_mode) : undefined,
		excludeFromRunway: Boolean(raw.exclude_from_runway)
	};
}

export function mapInsightsPulse(raw: any): InsightsPulse {
	const tf = raw?.timeframe ?? {};
	const nw = raw?.net_worth ?? {};
	const liq = raw?.liquid_assets ?? {};
	const debt = raw?.total_debt ?? {};
	const sr = raw?.savings_rate ?? {};
	const rw = raw?.emergency_runway ?? {};

	return {
		timeframe: {
			preset: (tf.preset ?? 'YTD') as TimeframePreset,
			startDate: String(tf.start_date ?? ''),
			endDate: String(tf.end_date ?? '')
		},
		asOfDate: String(raw?.as_of_date ?? ''),
		accountCount: num(raw?.account_count),
		manualItemCount: num(raw?.manual_item_count),
		netWorth: {
			totalNetWorth: num(nw.total_net_worth),
			totalAssets: num(nw.total_assets),
			totalDebt: num(nw.total_debt),
			momAvailable: Boolean(nw.mom_available),
			momChangeAmount: nullableNum(nw.mom_change_amount),
			momChangePct: nullableNum(nw.mom_change_pct),
			priorMonthNetWorth: nullableNum(nw.prior_month_net_worth),
			priorSnapshotMonth: nw.prior_snapshot_month ? String(nw.prior_snapshot_month) : null
		},
		liquidAssets: {
			total: num(liq.total),
			liquidCash: num(liq.liquid_cash),
			investments: num(liq.investments),
			accountCount: num(liq.account_count)
		},
		totalDebt: {
			total: num(debt.total),
			creditCardDebt: num(debt.credit_card_debt),
			loanDebt: num(debt.loan_debt),
			manualLiabilitiesDebt: num(debt.manual_liabilities_debt),
			debtAccountCount: num(debt.debt_account_count)
		},
		savingsRate: {
			available: Boolean(sr.available),
			ratePct: nullableNum(sr.rate_pct),
			totalSaved: num(sr.total_saved),
			netSinkingFundAdditions: num(sr.net_sinking_fund_additions),
			investmentContributions: num(sr.investment_contributions),
			debtPrincipalPaid: num(sr.debt_principal_paid),
			totalNetIncome: num(sr.total_net_income),
			emptyReason: sr.empty_reason ? String(sr.empty_reason) : undefined
		},
		emergencyRunway: {
			status: (rw.status ?? 'NEEDS_ESSENTIALS') as InsightsPulse['emergencyRunway']['status'],
			runwayMonths: nullableNum(rw.runway_months),
			emergencyFundBalance: num(rw.emergency_fund_balance),
			unallocatedLiquidCash: num(rw.unallocated_liquid_cash),
			totalRunwayCash: num(rw.total_runway_cash),
			bareBonesMonthlyBurn: num(rw.bare_bones_monthly_burn),
			essentialCategoryCount: num(rw.essential_category_count)
		},
		essentialCategories: Array.isArray(raw?.essential_categories)
			? raw.essential_categories.map(mapEssentialOption)
			: []
	};
}

export async function fetchInsightsPulse(
	params: FetchInsightsPulseParams = {}
): Promise<InsightsPulse> {
	const { apiBaseUrl } = getAppConfig();
	const qs = new URLSearchParams();
	const preset = params.preset ?? 'YTD';
	qs.set('preset', preset);
	if (preset === 'CUSTOM') {
		if (params.startDate) qs.set('start_date', params.startDate);
		if (params.endDate) qs.set('end_date', params.endDate);
	}

	const res = await authFetch(`${apiBaseUrl}/api/v1/insights/pulse?${qs.toString()}`);
	if (!res.ok) {
		const body = await res.json().catch(() => ({}));
		throw new Error(body?.error || `Failed to load insights pulse (${res.status})`);
	}
	return mapInsightsPulse(await res.json());
}

export async function updateEssentialCategories(
	essentialCategoryIds: string[],
	excludedRunwayCategoryIds?: string[]
): Promise<EssentialCategoryOption[]> {
	const { apiBaseUrl } = getAppConfig();
	const payload: Record<string, unknown> = { essential_category_ids: essentialCategoryIds };
	if (excludedRunwayCategoryIds !== undefined) {
		payload.excluded_runway_category_ids = excludedRunwayCategoryIds;
	}
	const res = await authFetch(`${apiBaseUrl}/api/v1/insights/essentials`, {
		method: 'PUT',
		body: JSON.stringify(payload)
	});
	if (!res.ok) {
		const body = await res.json().catch(() => ({}));
		throw new Error(body?.error || `Failed to update essential categories (${res.status})`);
	}
	const data = await res.json();
	return Array.isArray(data?.essential_categories)
		? data.essential_categories.map(mapEssentialOption)
		: [];
}

function mapAssetAccountRow(raw: any): AssetAccountRow {
	return {
		id: String(raw.id),
		name: String(raw.name ?? ''),
		type: String(raw.type ?? ''),
		currentBalance: num(raw.current_balance),
		syncProvider: String(raw.sync_provider ?? 'manual'),
		institutionName: raw.institution_name ? String(raw.institution_name) : undefined,
		isOnBudget: Boolean(raw.is_on_budget)
	};
}

function mapDebtAccountRow(raw: any): DebtAccountRow {
	return {
		id: String(raw.id),
		name: String(raw.name ?? ''),
		type: String(raw.type ?? ''),
		balance: num(raw.balance),
		debtAmount: num(raw.debt_amount),
		syncProvider: String(raw.sync_provider ?? 'manual'),
		institutionName: raw.institution_name ? String(raw.institution_name) : undefined,
		isOnBudget: Boolean(raw.is_on_budget),
		aprPercentage: num(raw.apr_percentage),
		linkedAssetId: raw.linked_asset_id ? String(raw.linked_asset_id) : null,
		linkedAssetName: raw.linked_asset_name ? String(raw.linked_asset_name) : undefined,
		debtPayoffCategoryId: raw.debt_payoff_category_id ? String(raw.debt_payoff_category_id) : null,
		debtPayoffCategoryName: raw.debt_payoff_category_name ? String(raw.debt_payoff_category_name) : undefined
	};
}

function mapManualAssetRow(raw: any): ManualAssetRow {
	const ll = raw?.linked_loan;
	return {
		id: String(raw.id),
		name: String(raw.name ?? ''),
		category: (raw.category ?? 'OTHER_ASSET') as ManualBalanceCategory,
		currentValue: num(raw.current_value),
		linkedLoan: ll
			? {
					accountId: String(ll.account_id),
					accountName: String(ll.account_name ?? ''),
					syncProvider: String(ll.sync_provider ?? 'manual'),
					institutionName: ll.institution_name ? String(ll.institution_name) : undefined,
					loanBalance: num(ll.loan_balance)
				}
			: null,
		netEquity: num(raw.net_equity),
		lastValuedAt: String(raw.last_valued_at ?? ''),
		daysSinceValued: num(raw.days_since_valued),
		isStale: Boolean(raw.is_stale),
		updatedAt: String(raw.updated_at ?? '')
	};
}

function mapManualLiabilityRow(raw: any): ManualLiabilityRow {
	return {
		id: String(raw.id),
		name: String(raw.name ?? ''),
		category: (raw.category ?? 'OTHER_LIABILITY') as ManualBalanceCategory,
		currentValue: num(raw.current_value),
		lastValuedAt: String(raw.last_valued_at ?? ''),
		daysSinceValued: num(raw.days_since_valued),
		isStale: Boolean(raw.is_stale),
		updatedAt: String(raw.updated_at ?? '')
	};
}

function mapAvailableLoanOption(raw: any): AvailableLoanOption {
	return {
		accountId: String(raw.account_id),
		name: String(raw.name ?? ''),
		debtAmount: num(raw.debt_amount),
		syncProvider: String(raw.sync_provider ?? 'manual'),
		institutionName: raw.institution_name ? String(raw.institution_name) : undefined,
		linkedItemId: raw.linked_item_id ? String(raw.linked_item_id) : null,
		linkedItemName: raw.linked_item_name ? String(raw.linked_item_name) : undefined
	};
}

function mapTrajectoryPoint(raw: any): NetWorthTrajectoryPoint {
	return {
		month: String(raw.month ?? ''),
		label: String(raw.label ?? ''),
		cashTotal: num(raw.cash_total),
		investmentTotal: num(raw.investment_total),
		manualAssetsTotal: num(raw.manual_assets_total),
		totalAssets: num(raw.total_assets),
		totalDebt: num(raw.total_debt),
		netWorth: num(raw.net_worth),
		isLive: Boolean(raw.is_live)
	};
}

function mapManualBalanceItem(raw: any): ManualBalanceItem {
	return {
		id: String(raw.id),
		workspaceId: String(raw.workspace_id ?? ''),
		name: String(raw.name ?? ''),
		category: (raw.category ?? 'OTHER_ASSET') as ManualBalanceCategory,
		currentValue: num(raw.current_value),
		linkedLoanAccountId: raw.linked_loan_account_id ? String(raw.linked_loan_account_id) : null,
		lastValuedAt: String(raw.last_valued_at ?? ''),
		createdAt: String(raw.created_at ?? ''),
		updatedAt: String(raw.updated_at ?? '')
	};
}

export function mapBalanceSheetResponse(raw: any): BalanceSheetResponse {
	const tf = raw?.timeframe ?? {};
	const s = raw?.summary ?? {};
	return {
		asOfDate: String(raw?.as_of_date ?? ''),
		timeframe: {
			preset: (tf.preset ?? 'YTD') as TimeframePreset,
			startDate: String(tf.start_date ?? ''),
			endDate: String(tf.end_date ?? '')
		},
		summary: {
			cashTotal: num(s.cash_total),
			investmentTotal: num(s.investment_total),
			manualAssetsTotal: num(s.manual_assets_total),
			illiquidAssetsTotal: num(s.illiquid_assets_total),
			creditCardDebtTotal: num(s.credit_card_debt_total),
			loanDebtTotal: num(s.loan_debt_total),
			linkedLoanDebtTotal: num(s.linked_loan_debt_total),
			manualLiabilitiesTotal: num(s.manual_liabilities_total),
			totalAssets: num(s.total_assets),
			totalDebt: num(s.total_debt),
			totalNetWorth: num(s.total_net_worth)
		},
		cashAccounts: Array.isArray(raw?.cash_accounts)
			? raw.cash_accounts.map(mapAssetAccountRow)
			: [],
		investmentAccounts: Array.isArray(raw?.investment_accounts)
			? raw.investment_accounts.map(mapAssetAccountRow)
			: [],
		manualAssets: Array.isArray(raw?.manual_assets)
			? raw.manual_assets.map(mapManualAssetRow)
			: [],
		creditCards: Array.isArray(raw?.credit_cards)
			? raw.credit_cards.map(mapDebtAccountRow)
			: [],
		loans: Array.isArray(raw?.loans) ? raw.loans.map(mapDebtAccountRow) : [],
		manualLiabilities: Array.isArray(raw?.manual_liabilities)
			? raw.manual_liabilities.map(mapManualLiabilityRow)
			: [],
		availableLoans: Array.isArray(raw?.available_loans)
			? raw.available_loans.map(mapAvailableLoanOption)
			: [],
		trajectory: Array.isArray(raw?.trajectory)
			? raw.trajectory.map(mapTrajectoryPoint)
			: []
	};
}

export async function fetchBalanceSheet(
	params: FetchInsightsPulseParams = {}
): Promise<BalanceSheetResponse> {
	const { apiBaseUrl } = getAppConfig();
	const qs = new URLSearchParams();
	const preset = params.preset ?? 'YTD';
	qs.set('preset', preset);
	if (preset === 'CUSTOM') {
		if (params.startDate) qs.set('start_date', params.startDate);
		if (params.endDate) qs.set('end_date', params.endDate);
	}

	const res = await authFetch(`${apiBaseUrl}/api/v1/insights/balance-sheet?${qs.toString()}`);
	if (!res.ok) {
		const body = await res.json().catch(() => ({}));
		throw new Error(body?.error || `Failed to load balance sheet (${res.status})`);
	}
	return mapBalanceSheetResponse(await res.json());
}

export async function createManualBalanceItem(
	input: CreateManualBalanceItemInput
): Promise<ManualBalanceItem> {
	const { apiBaseUrl } = getAppConfig();
	const payload: Record<string, unknown> = {
		name: input.name,
		category: input.category,
		current_value: input.currentValue.toFixed(2)
	};
	if (input.linkedLoanAccountId) {
		payload.linked_loan_account_id = input.linkedLoanAccountId;
	}

	const res = await authFetch(`${apiBaseUrl}/api/v1/insights/manual-items`, {
		method: 'POST',
		body: JSON.stringify(payload)
	});
	if (!res.ok) {
		const body = await res.json().catch(() => ({}));
		throw new Error(body?.error || `Failed to create manual item (${res.status})`);
	}
	return mapManualBalanceItem(await res.json());
}

export async function updateManualBalanceItem(
	id: string,
	input: UpdateManualBalanceItemInput
): Promise<ManualBalanceItem> {
	const { apiBaseUrl } = getAppConfig();
	const payload: Record<string, unknown> = {};
	if (input.name !== undefined) payload.name = input.name;
	if (input.category !== undefined) payload.category = input.category;
	if (input.currentValue !== undefined) payload.current_value = input.currentValue.toFixed(2);
	if (input.clearLinkedLoan) {
		payload.clear_linked_loan = true;
	} else if (input.linkedLoanAccountId !== undefined && input.linkedLoanAccountId !== null) {
		payload.linked_loan_account_id = input.linkedLoanAccountId;
	}
	if (input.confirmValuation !== undefined) payload.confirm_valuation = input.confirmValuation;

	const res = await authFetch(`${apiBaseUrl}/api/v1/insights/manual-items/${encodeURIComponent(id)}`, {
		method: 'PATCH',
		body: JSON.stringify(payload)
	});
	if (!res.ok) {
		const body = await res.json().catch(() => ({}));
		throw new Error(body?.error || `Failed to update manual item (${res.status})`);
	}
	return mapManualBalanceItem(await res.json());
}

export async function deleteManualBalanceItem(id: string): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/insights/manual-items/${encodeURIComponent(id)}`, {
		method: 'DELETE',
	});
	if (!res.ok) {
		const body = await res.json().catch(() => ({}));
		throw new Error(body?.error || `Failed to delete manual item (${res.status})`);
	}
}

function mapPlanDriftCategoryRow(raw: any): PlanDriftCategoryRow {
	return {
		categoryId: String(raw?.category_id ?? ''),
		categoryName: String(raw?.category_name ?? ''),
		groupName: String(raw?.group_name ?? ''),
		originalPlanned: num(raw?.original_planned),
		reallocationsIn: num(raw?.reallocations_in),
		reallocationsOut: num(raw?.reallocations_out),
		netDriftDelta: num(raw?.net_drift_delta),
		effectiveTarget: num(raw?.effective_target),
		actualSpent: num(raw?.actual_spent),
		budgetedMonths: num(raw?.budgeted_months),
		exceededMonths: num(raw?.exceeded_months),
		exceededPct: num(raw?.exceeded_pct),
		avgMonthlyOverage: num(raw?.avg_monthly_overage),
		isChronicDrift: Boolean(raw?.is_chronic_drift),
		isDonor: Boolean(raw?.is_donor)
	};
}

function mapChronicDriftCallout(raw: any): ChronicDriftCallout {
	return {
		categoryId: String(raw?.category_id ?? ''),
		categoryName: String(raw?.category_name ?? ''),
		groupName: String(raw?.group_name ?? ''),
		exceededMonths: num(raw?.exceeded_months),
		budgetedMonths: num(raw?.budgeted_months),
		exceededPct: num(raw?.exceeded_pct),
		avgMonthlyOverage: num(raw?.avg_monthly_overage),
		netDriftDelta: num(raw?.net_drift_delta)
	};
}

function mapMerchantCategorySlice(raw: any): MerchantCategorySlice {
	return {
		categoryId: raw?.category_id ? String(raw.category_id) : null,
		categoryName: String(raw?.category_name ?? 'Uncategorized'),
		groupName: String(raw?.group_name ?? ''),
		amount: num(raw?.amount),
		sharePct: num(raw?.share_pct)
	};
}

function mapTopMerchantRow(raw: any): TopMerchantRow {
	return {
		merchantKey: String(raw?.merchant_key ?? ''),
		merchantName: String(raw?.merchant_name ?? ''),
		totalSpend: num(raw?.total_spend),
		transactionCount: num(raw?.transaction_count),
		avgTransactionAmount: num(raw?.avg_transaction_amount),
		splitTransactionCount: num(raw?.split_transaction_count),
		receiptSplitCount: num(raw?.receipt_split_count),
		isExpandable: Boolean(raw?.is_expandable),
		categoryBreakdown: Array.isArray(raw?.category_breakdown)
			? raw.category_breakdown.map(mapMerchantCategorySlice)
			: []
	};
}

export function mapDriftAndMerchantsResponse(raw: any): DriftAndMerchantsResponse {
	const tf = raw?.timeframe ?? {};
	const pd = raw?.plan_drift ?? {};
	const ms = raw?.merchant_spend ?? {};

	return {
		asOfDate: String(raw?.as_of_date ?? ''),
		timeframe: {
			preset: (tf.preset ?? 'YTD') as TimeframePreset,
			startDate: String(tf.start_date ?? ''),
			endDate: String(tf.end_date ?? '')
		},
		planDrift: {
			monthCount: num(pd.month_count),
			chronicCount: num(pd.chronic_count),
			donorCount: num(pd.donor_count),
			totalReallocated: num(pd.total_reallocated),
			callouts: Array.isArray(pd.callouts) ? pd.callouts.map(mapChronicDriftCallout) : [],
			categories: Array.isArray(pd.categories)
				? pd.categories.map(mapPlanDriftCategoryRow)
				: []
		},
		merchantSpend: {
			totalMerchantCount: num(ms.total_merchant_count),
			totalSpend: num(ms.total_spend),
			splitPurchaseCount: num(ms.split_purchase_count),
			merchants: Array.isArray(ms.merchants) ? ms.merchants.map(mapTopMerchantRow) : []
		}
	};
}

export async function fetchDriftAndMerchants(
	params: FetchInsightsPulseParams & { merchantLimit?: number } = {}
): Promise<DriftAndMerchantsResponse> {
	const { apiBaseUrl } = getAppConfig();
	const qs = new URLSearchParams();
	const preset = params.preset ?? 'YTD';
	qs.set('preset', preset);
	if (preset === 'CUSTOM') {
		if (params.startDate) qs.set('start_date', params.startDate);
		if (params.endDate) qs.set('end_date', params.endDate);
	}
	if (params.merchantLimit !== undefined) {
		qs.set('merchant_limit', String(params.merchantLimit));
	}

	const res = await authFetch(`${apiBaseUrl}/api/v1/insights/drift-and-merchants?${qs.toString()}`);
	if (!res.ok) {
		const body = await res.json().catch(() => ({}));
		throw new Error(body?.error || `Failed to load drift and merchant insights (${res.status})`);
	}
	return mapDriftAndMerchantsResponse(await res.json());
}

function mapDebtPaydownMonthPoint(raw: any): DebtPaydownMonthPoint {
	return {
		month: String(raw.month ?? ''),
		label: String(raw.label ?? ''),
		balanceOwed: num(raw.balance_owed),
		plannedPayment: num(raw.planned_payment),
		actualPayment: num(raw.actual_payment),
		hasSnapshot: Boolean(raw.has_snapshot),
		isLive: Boolean(raw.is_live)
	};
}

function mapLinkedDebtPaydownItem(raw: any): LinkedDebtPaydownItem {
	return {
		accountId: String(raw.account_id),
		accountName: String(raw.account_name ?? ''),
		accountType: String(raw.account_type ?? ''),
		cardMode: String(raw.card_mode ?? ''),
		syncProvider: String(raw.sync_provider ?? 'manual'),
		institutionName: raw.institution_name ? String(raw.institution_name) : undefined,
		categoryId: String(raw.category_id),
		categoryName: String(raw.category_name ?? ''),
		groupName: String(raw.group_name ?? ''),
		aprPercentage: num(raw.apr_percentage),
		currentDebt: num(raw.current_debt),
		initialBaseline: num(raw.initial_baseline),
		paidOffAmount: num(raw.paid_off_amount),
		paidOffPct: raw.paid_off_pct === null || raw.paid_off_pct === undefined ? null : num(raw.paid_off_pct),
		periodBalanceChange: num(raw.period_balance_change),
		periodTotalPlanned: num(raw.period_total_planned),
		periodTotalPaid: num(raw.period_total_paid),
		averageMonthlyPayment: num(raw.average_monthly_payment),
		estimatedPayoffMonths:
			raw.estimated_payoff_months === null || raw.estimated_payoff_months === undefined
				? null
				: Number(raw.estimated_payoff_months),
		estimatedPayoffDate: raw.estimated_payoff_date ? String(raw.estimated_payoff_date) : null,
		payoffStatus: (raw.payoff_status ?? 'NEEDS_PAYMENT_DATA') as PayoffStatus,
		series: Array.isArray(raw.series) ? raw.series.map(mapDebtPaydownMonthPoint) : []
	};
}

export async function fetchDebtPaydown(
	params: FetchInsightsPulseParams & { accountId?: string; categoryId?: string } = {}
): Promise<DebtPaydownResponse> {
	const { apiBaseUrl } = getAppConfig();
	const qs = new URLSearchParams();
	const preset = params.preset ?? 'YTD';
	qs.set('preset', preset);
	if (preset === 'CUSTOM') {
		if (params.startDate) qs.set('start_date', params.startDate);
		if (params.endDate) qs.set('end_date', params.endDate);
	}
	if (params.accountId) qs.set('account_id', params.accountId);
	if (params.categoryId) qs.set('category_id', params.categoryId);

	const res = await authFetch(`${apiBaseUrl}/api/v1/insights/debt-paydown?${qs.toString()}`);
	if (!res.ok) {
		const body = await res.json().catch(() => ({}));
		throw new Error(body?.error || `Failed to load debt paydown insights (${res.status})`);
	}
	const raw = await res.json();
	const tf = raw?.timeframe ?? {};
	return {
		timeframe: {
			preset: (tf.preset ?? 'YTD') as TimeframePreset,
			startDate: String(tf.start_date ?? ''),
			endDate: String(tf.end_date ?? '')
		},
		totalCurrentDebt: num(raw?.total_current_debt),
		totalPeriodPaid: num(raw?.total_period_paid),
		totalPeriodPlanned: num(raw?.total_period_planned),
		items: Array.isArray(raw?.items) ? raw.items.map(mapLinkedDebtPaydownItem) : []
	};
}

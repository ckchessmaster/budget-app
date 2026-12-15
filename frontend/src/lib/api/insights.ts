import { getAppConfig } from '$lib/config';
import { buildAuthHeaders } from './headers';
import type {
	EssentialCategoryOption,
	FetchInsightsPulseParams,
	InsightsPulse,
	TimeframePreset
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
		isEssential: Boolean(raw.is_essential)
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

	const res = await fetch(`${apiBaseUrl}/api/v1/insights/pulse?${qs.toString()}`, {
		headers: await buildAuthHeaders()
	});
	if (!res.ok) {
		const body = await res.json().catch(() => ({}));
		throw new Error(body?.error || `Failed to load insights pulse (${res.status})`);
	}
	return mapInsightsPulse(await res.json());
}

export async function updateEssentialCategories(
	essentialCategoryIds: string[]
): Promise<EssentialCategoryOption[]> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/insights/essentials`, {
		method: 'PUT',
		headers: await buildAuthHeaders(),
		body: JSON.stringify({ essential_category_ids: essentialCategoryIds })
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

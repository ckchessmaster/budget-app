import { getAppConfig } from '$lib/config';
import { authFetch } from './headers';
import type {
	BudgetReallocation,
	CCDebtInterlock,
	CCInterlockResolutionAction,
	CCInterlockStatus,
	CategoryBudget,
	CreateCategoryPayload,
	CreateIncomePayload,
	MonthBudgetDetails,
	MonthDeficitPreview,
	MonthGroupMetadata,
	MonthSummary,
	PlannedIncome,
	ReallocateBatchPayload,
	ReallocatePayload,
	ResolveCCDebtInterlockResponse,
	SpendRecommendation
} from '$lib/types/budget';

function num(val: unknown): number {
	if (typeof val === 'number') return val;
	if (typeof val === 'string') {
		const parsed = Number(val);
		return Number.isFinite(parsed) ? parsed : 0;
	}
	return 0;
}


function mapCategory(raw: any): CategoryBudget {
	return {
		id: raw.id,
		name: raw.name,
		groupName: raw.group_name,
		rolloverMode: raw.rollover_mode,
		sweepTargetCategoryId: raw.sweep_target_category_id ?? null,
		heldInAccountId: raw.held_in_account_id ?? null,
		targetAmount: raw.target_amount != null ? num(raw.target_amount) : null,
		targetDate: raw.target_date ? String(raw.target_date).slice(0, 10) : null,
		targetCadence: raw.target_cadence ?? 'NONE',
		sortOrder: raw.sort_order ?? 0,
		isEssential: Boolean(raw.is_essential),
		budgetAlertEnabled: raw.budget_alert_enabled ?? true,
		budgetAlertThresholdPct: raw.budget_alert_threshold_pct ?? 80,
		originalPlanned: num(raw.original_planned),
		carryoverBalance: num(raw.carryover_balance),
		netTransfer: raw.net_transfer != null ? num(raw.net_transfer) : num(raw.effective_target) - num(raw.original_planned),
		effectiveTarget: num(raw.effective_target),
		spentCleared: num(raw.spent_cleared),
		spentPending: num(raw.spent_pending),
		remaining: num(raw.remaining),
		linkedRuleCount: raw.linked_rule_count != null ? num(raw.linked_rule_count) : 0,
		pacing: raw.pacing
			? {
					monthlyDue: num(raw.pacing.monthly_due),
					monthsRemaining: raw.pacing.months_remaining,
					isMet: Boolean(raw.pacing.is_met)
				}
			: undefined
	};
}

function mapSummary(raw: any): MonthSummary {
	return {
		yearMonth: String(raw.year_month).slice(0, 10),
		totalIncomeExpected: num(raw.total_income_expected),
		rolloverAdjustment: raw.rollover_adjustment != null ? num(raw.rollover_adjustment) : 0,
		totalSavingsDraws: raw.total_savings_draws != null ? num(raw.total_savings_draws) : 0,
		totalAllocated: num(raw.total_allocated),
		readyToAssign: num(raw.ready_to_assign),
		totalSpentCleared: num(raw.total_spent_cleared),
		totalSpentPending: num(raw.total_spent_pending),
		isUnbalanced: Boolean(raw.is_unbalanced)
	};
}

function mapReallocation(raw: any): BudgetReallocation {
	return {
		id: raw.id,
		batchId: raw.batch_id ?? null,
		yearMonth: String(raw.year_month).slice(0, 10),
		sourceType: raw.source_type ?? 'CATEGORY',
		fromCategoryId: raw.from_category_id ?? null,
		fromCategoryName: raw.from_category_name ?? '',
		toCategoryId: raw.to_category_id,
		toCategoryName: raw.to_category_name ?? '',
		amount: num(raw.amount),
		reason: raw.reason ?? '',
		createdAt: raw.created_at
	};
}

function mapCCInterlock(raw: any): CCDebtInterlock {
	return {
		id: raw.id,
		workspaceId: raw.workspace_id,
		accountId: raw.account_id ?? null,
		accountName: raw.account_name ?? '',
		sourceMonth: raw.source_month ? String(raw.source_month).slice(0, 10) : '',
		targetMonth: raw.target_month ? String(raw.target_month).slice(0, 10) : '',
		deficitAmount: num(raw.deficit_amount),
		status: raw.status,
		resolvedAt: raw.resolved_at ?? null,
		createdAt: raw.created_at ?? ''
	};
}

function mapDeficitPreview(raw: any): MonthDeficitPreview | null {
	if (!raw || typeof raw !== 'object') return null;
	return {
		totalDeficit: num(raw.total_deficit),
		totalCashDeficit: num(raw.total_cash_deficit),
		totalCCDeficit: num(raw.total_cc_deficit),
		totalAvailableToCover: num(raw.total_available_to_cover),
		trueShortfall: num(raw.true_shortfall),
		accountInterlocks: Array.isArray(raw.account_interlocks)
			? raw.account_interlocks.map((a: any) => ({
					accountId: a.account_id ?? null,
					deficitAmount: num(a.deficit_amount)
				}))
			: [],
		categoryDetails: Array.isArray(raw.category_details)
			? raw.category_details.map((d: any) => ({
					categoryId: d.category_id,
					categoryName: d.category_name ?? '',
					totalDeficit: num(d.total_deficit),
					ccDeficit: num(d.cc_deficit),
					cashDeficit: num(d.cash_deficit),
					perAccountDeficit: Array.isArray(d.per_account_deficit)
						? d.per_account_deficit.map((p: any) => ({
								accountId: p.account_id,
								amount: num(p.amount)
							}))
						: []
				}))
			: []
	};
}

function mapIncome(raw: any): PlannedIncome {
	return {
		id: raw.id,
		workspaceId: raw.workspace_id,
		yearMonth: String(raw.year_month).slice(0, 10),
		name: raw.name,
		amount: num(raw.amount),
		createdAt: raw.created_at
	};
}

export async function fetchMonthBudget(month: string): Promise<MonthBudgetDetails> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/budget?month=${encodeURIComponent(month)}`);
	if (!res.ok) {
		throw new Error(`Failed to fetch budget (${res.status})`);
	}
	const data = await res.json();
	const rawMeta = data.group_metadata ?? {};
	return {
		summary: mapSummary(data.summary),
		categories: Array.isArray(data.categories) ? data.categories.map(mapCategory) : [],
		incomes: Array.isArray(data.incomes) ? data.incomes.map(mapIncome) : [],
		reallocations: Array.isArray(data.reallocations) ? data.reallocations.map(mapReallocation) : [],
		isInitialized: data.is_initialized ?? true,
		isClosed: Boolean(data.is_closed),
		canReopen: Boolean(data.can_reopen),
		closedAt: data.closed_at ?? null,
		deficitDeferredAt: data.deficit_deferred_at ?? null,
		deficitDeferredAmount: data.deficit_deferred_amount != null ? num(data.deficit_deferred_amount) : null,
		deficitPreview: mapDeficitPreview(data.deficit_preview),
		pendingInterlocks: Array.isArray(data.pending_interlocks)
			? data.pending_interlocks.map(mapCCInterlock)
			: [],
		groupMetadata: {
			groupOrder: Array.isArray(rawMeta.group_order) ? rawMeta.group_order : [],
			groupColors: rawMeta.group_colors && typeof rawMeta.group_colors === 'object' ? rawMeta.group_colors : {},
			emptyGroups: Array.isArray(rawMeta.empty_groups) ? rawMeta.empty_groups : []
		},
		availableCopyMonths: Array.isArray(data.available_copy_months) ? data.available_copy_months : [],
		closeablePriorMonth: data.closeable_prior_month ?? null
	};
}

export async function fetchCategories(
	month?: string,
	includeLinked = false
): Promise<Array<{ id: string; name: string; groupName: string }>> {
	const { apiBaseUrl } = getAppConfig();
	const qs = new URLSearchParams();
	if (month) qs.set('month', month);
	if (includeLinked) qs.set('include_linked', 'true');
	const query = qs.toString();
	const res = await authFetch(`${apiBaseUrl}/api/v1/categories${query ? `?${query}` : ''}`);
	if (!res.ok) {
		throw new Error(`Failed to fetch categories (${res.status})`);
	}
	const raw = await res.json();
	if (!Array.isArray(raw)) return [];
	return raw.map((c: any) => ({
		id: c.id,
		name: c.name,
		groupName: c.group_name
	}));
}

// Returns the id of the category the server created. POST /api/v1/categories answers
// 201 with the full category row, so callers never have to re-fetch and match by name —
// that pattern silently links a pre-existing same-named category and duplicates on retry.
export async function createCategory(payload: CreateCategoryPayload): Promise<string> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/categories`, {
		method: 'POST',
		body: JSON.stringify(payload)
	});
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to create category (${res.status})`);
	}
	const created = (await res.json().catch(() => null)) as { id?: unknown } | null;
	if (typeof created?.id !== 'string' || !created.id) {
		throw new Error('Category was created, but the server did not return its id.');
	}
	return created.id;
}

export async function updateCategory(id: string, payload: CreateCategoryPayload): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/categories/${id}`, {
		method: 'PUT',
		body: JSON.stringify(payload)
	});
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to update category (${res.status})`);
	}
}

export async function deleteCategory(id: string, yearMonth?: string): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const qs = yearMonth ? `?month=${encodeURIComponent(yearMonth)}` : '';
	const res = await authFetch(`${apiBaseUrl}/api/v1/categories/${id}${qs}`, {
		method: 'DELETE',
	});
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to delete category (${res.status})`);
	}
}

export async function copyMonthBudget(sourceMonth: string, targetMonth: string): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/budget/copy-month`, {
		method: 'POST',
		body: JSON.stringify({ source_month: sourceMonth, target_month: targetMonth })
	});
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to copy month budget (${res.status})`);
	}
}

export async function updateGroupMetadata(
	yearMonth: string,
	metadata: MonthGroupMetadata
): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/budget/group-metadata`, {
		method: 'PUT',
		body: JSON.stringify({
			year_month: yearMonth,
			group_order: metadata.groupOrder,
			group_colors: metadata.groupColors,
			empty_groups: metadata.emptyGroups
		})
	});
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to update group layout (${res.status})`);
	}
}

export async function closeMonthBudget(
	yearMonth: string,
	opts?: { skipRollover?: boolean }
): Promise<{ workflowId: string }> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/budget/close-month`, {
		method: 'POST',
		body: JSON.stringify({
			year_month: yearMonth,
			...(opts?.skipRollover ? { skip_rollover: true } : {})
		})
	});
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to close month (${res.status})`);
	}
	const data = await res.json();
	return { workflowId: String(data.workflow_id ?? '') };
}

export async function reopenMonthBudget(yearMonth: string): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/budget/reopen-month`, {
		method: 'POST',
		body: JSON.stringify({ year_month: yearMonth })
	});
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to reopen month (${res.status})`);
	}
}

export async function reallocateFunds(payload: ReallocatePayload | ReallocateBatchPayload): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/budget/reallocate`, {
		method: 'POST',
		body: JSON.stringify(payload)
	});
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to reallocate funds (${res.status})`);
	}
}

export async function undoReallocation(id: string): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/budget/reallocations/${encodeURIComponent(id)}`, {
		method: 'DELETE',
	});
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to undo budget move (${res.status})`);
	}
}

export async function undoReallocationBatch(batchId: string): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/budget/reallocations/batch/${encodeURIComponent(batchId)}`, {
		method: 'DELETE',
	});
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to undo budget moves (${res.status})`);
	}
}

export async function setDeficitDeferral(yearMonth: string, deferred: boolean): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/budget/deficit-deferral`, {
		method: 'PUT',
		body: JSON.stringify({ year_month: yearMonth, deferred })
	});
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to update deficit deferral (${res.status})`);
	}
}

export async function createPlannedIncome(payload: CreateIncomePayload): Promise<PlannedIncome> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/budget/incomes`, {
		method: 'POST',
		body: JSON.stringify(payload)
	});
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to create planned income (${res.status})`);
	}
	return mapIncome(await res.json());
}

export async function updatePlannedIncome(
	id: string,
	payload: { name: string; amount: number }
): Promise<PlannedIncome> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/budget/incomes/${id}`, {
		method: 'PATCH',
		body: JSON.stringify(payload)
	});
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to update planned income (${res.status})`);
	}
	return mapIncome(await res.json());
}

export async function deletePlannedIncome(id: string): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/budget/incomes/${id}`, {
		method: 'DELETE',
	});
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to delete planned income (${res.status})`);
	}
}

export async function updateMonthlyPlanned(
	categoryId: string,
	yearMonth: string,
	originalPlanned: number
): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/budget/categories/${encodeURIComponent(categoryId)}`, {
		method: 'PUT',
		body: JSON.stringify({
			year_month: yearMonth,
			original_planned: originalPlanned
		})
	});
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to update monthly planned budget (${res.status})`);
	}
}

function mapSpendRecommendation(raw: any): SpendRecommendation {
	return {
		categoryId: raw.category_id,
		categoryName: raw.category_name,
		currentPlanned: num(raw.current_planned),
		trailingMedianSpend: num(raw.trailing_median_spend),
		percentageDeviation: num(raw.percentage_deviation),
		shouldPrompt: Boolean(raw.should_prompt)
	};
}

export async function fetchSpendRecommendations(month: string): Promise<SpendRecommendation[]> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(
		`${apiBaseUrl}/api/v1/budget/recommendations?month=${encodeURIComponent(month)}`, {
		}
	);
	if (!res.ok) {
		throw new Error(`Failed to fetch spend recommendations (${res.status})`);
	}
	const raw = await res.json();
	if (!Array.isArray(raw)) return [];
	return raw.map(mapSpendRecommendation);
}

export async function dismissSpendRecommendation(categoryId: string, yearMonth: string): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/budget/recommendations/dismiss`, {
		method: 'POST',
		body: JSON.stringify({
			category_id: categoryId,
			year_month: yearMonth
		})
	});
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to dismiss recommendation (${res.status})`);
	}
}

export async function deleteFutureMonthBudgets(): Promise<{ status: string; deleted_count: number; deleted_months?: number }> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/budget/future-months`, {
		method: 'DELETE'
	});
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to delete future month budgets (${res.status})`);
	}
	return res.json();
}

export async function fetchCCDebtInterlocks(
	month?: string,
	status?: CCInterlockStatus
): Promise<CCDebtInterlock[]> {
	const { apiBaseUrl } = getAppConfig();
	const qs = new URLSearchParams();
	if (month) qs.set('month', month);
	if (status) qs.set('status', status);
	const query = qs.toString();
	const res = await authFetch(
		`${apiBaseUrl}/api/v1/budget/cc-interlocks${query ? `?${query}` : ''}`
	);
	if (!res.ok) {
		throw new Error(`Failed to fetch credit card interlocks (${res.status})`);
	}
	const raw = await res.json();
	if (!Array.isArray(raw)) return [];
	return raw.map(mapCCInterlock);
}

export async function resolveCCDebtInterlock(
	id: string,
	action: CCInterlockResolutionAction
): Promise<ResolveCCDebtInterlockResponse> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(
		`${apiBaseUrl}/api/v1/budget/cc-interlocks/${encodeURIComponent(id)}/resolve`,
		{
			method: 'POST',
			body: JSON.stringify({ action })
		}
	);
	if (!res.ok) {
		const err = await res.json().catch(() => ({}));
		throw new Error(err.error || `Failed to resolve credit card interlock (${res.status})`);
	}
	const data = await res.json();
	return {
		interlock: mapCCInterlock(data.interlock),
		readyToAssignRestored: num(data.ready_to_assign_restored),
		updatedInitialDebtBaseline:
			data.updated_initial_debt_baseline != null
				? num(data.updated_initial_debt_baseline)
				: null
	};
}

